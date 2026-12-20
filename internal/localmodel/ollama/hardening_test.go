//go:build linux

package ollama

// Hostile-input tests for the downloader, the download cache, Remove and
// the stale-copy stop on Start. Every server here is a local test server.

import (
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestFetchRedirectNeverReachesDisallowedHost(t *testing.T) {
	data := payload(1000)
	var otherHits atomic.Int64
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		otherHits.Add(1)
		_, _ = w.Write(data)
	}))
	t.Cleanup(other.Close)
	_, port, _ := net.SplitHostPort(other.Listener.Addr().String())
	targets := []string{
		"https://localhost:" + port + "/a",              // same machine, other name
		"https://127.0.0.1.nip.io:" + port + "/a",       // a name that resolves to an allowed IP
		"https://user:pw@127.0.0.1:" + port + "/a",      // user info
		"http://127.0.0.1:" + port + "/a",               // plain http
		"//localhost:" + port + "/a",                    // scheme-relative
		"https://[::1]:" + port + "/a",                  // IPv6 loopback, not on the list
		"https://0x7f000001:" + port + "/a",             // hex IPv4
		"https://127.0.0.1%2f@localhost:" + port + "/a", // encoded tricks
	}
	for _, target := range targets {
		t.Run(target, func(t *testing.T) {
			srv, dl := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, target, http.StatusFound)
			}))
			part := filepath.Join(t.TempDir(), "a.part")
			err := dl.fetch(t.Context(), srv.URL+"/a", assetOf("a", data), part, nil)
			if err == nil {
				t.Fatal("redirect followed")
			}
			if _, serr := os.Stat(part); !os.IsNotExist(serr) {
				t.Fatalf("part kept after %v", err)
			}
		})
	}
	if otherHits.Load() != 0 {
		t.Fatalf("the disallowed server got %d requests", otherHits.Load())
	}
}

func TestFetchBodyNotTheDeclaredSize(t *testing.T) {
	data := payload(10_000)
	a := assetOf("a", data)
	cases := map[string]struct {
		h        http.HandlerFunc
		wantErr  error
		wantKept bool
	}{
		// Content-Length matches, bytes differ.
		"same size, other bytes": {h: func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(bytes.Repeat([]byte{'x'}, len(data)))
		}, wantErr: ErrHashMismatch},
		// Chunked (no Content-Length), longer than the asset.
		"chunked, too long": {h: func(w http.ResponseWriter, _ *http.Request) {
			w.(http.Flusher).Flush()
			_, _ = w.Write(append(append([]byte{}, data...), 'x'))
		}, wantErr: ErrSizeMismatch},
		// Chunked, shorter than the asset.
		"chunked, too short": {h: func(w http.ResponseWriter, _ *http.Request) {
			w.(http.Flusher).Flush()
			_, _ = w.Write(data[:len(data)-1])
		}, wantErr: ErrSizeMismatch},
		// Claims the right length, then hangs up early: a network error,
		// so the part is kept to resume.
		"cut short": {h: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			_, _ = w.Write(data[:100])
			hj, _ := w.(http.Hijacker)
			if hj != nil {
				c, _, _ := hj.Hijack()
				c.Close()
			}
		}, wantKept: true},
		// 206 to a request with no Range.
		"206 without range": {h: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(data)-1, len(data)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(data)
		}, wantKept: true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewUnstartedServer(c.h)
			srv.EnableHTTP2 = false
			srv.StartTLS()
			t.Cleanup(srv.Close)
			cfg := srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
			cfg.MinVersion = tls.VersionTLS12
			dl := newDownloader([]string{"127.0.0.1"}, cfg)
			part := filepath.Join(t.TempDir(), "a.part")
			err := dl.fetch(t.Context(), srv.URL+"/a", a, part, nil)
			if err == nil {
				t.Fatal("fetch succeeded")
			}
			if c.wantErr != nil && !errors.Is(err, c.wantErr) {
				t.Fatalf("err = %v, want %v", err, c.wantErr)
			}
			_, serr := os.Stat(part)
			if kept := serr == nil; kept != c.wantKept {
				t.Fatalf("part kept = %v, want %v (err %v)", kept, c.wantKept, err)
			}
			if c.wantKept {
				if got, _ := os.ReadFile(part); !bytes.Equal(got, data[:len(got)]) {
					t.Fatal("kept part is not a prefix of the asset")
				}
			}
		})
	}
}

func TestFetchResumeWithTamperedPartial(t *testing.T) {
	data := payload(50_000)
	a := assetOf("a", data)
	t.Run("tampered prefix on disk", func(t *testing.T) {
		srv, dl := tlsServer(t, serveBytes(data))
		part := filepath.Join(t.TempDir(), "a.part")
		bad := append([]byte{}, data[:20_000]...)
		bad[5] ^= 0xff
		if err := os.WriteFile(part, bad, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := dl.fetch(t.Context(), srv.URL+"/a", a, part, nil); !errors.Is(err, ErrHashMismatch) {
			t.Fatalf("err = %v, want ErrHashMismatch", err)
		}
		if _, err := os.Stat(part); !os.IsNotExist(err) {
			t.Fatal("tampered file kept")
		}
	})
	t.Run("server sends tampered rest", func(t *testing.T) {
		srv, dl := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			bad := append([]byte{}, data...)
			bad[len(bad)-1] ^= 0xff
			http.ServeContent(w, r, "a", time.Time{}, bytes.NewReader(bad))
		}))
		part := filepath.Join(t.TempDir(), "a.part")
		if err := os.WriteFile(part, data[:20_000], 0o600); err != nil {
			t.Fatal(err)
		}
		if err := dl.fetch(t.Context(), srv.URL+"/a", a, part, nil); !errors.Is(err, ErrHashMismatch) {
			t.Fatalf("err = %v, want ErrHashMismatch", err)
		}
	})
	t.Run("206 from another offset", func(t *testing.T) {
		srv, dl := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 10000-%d/%d", len(data)-1, len(data)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(data[10_000:])
		}))
		part := filepath.Join(t.TempDir(), "a.part")
		if err := os.WriteFile(part, data[:20_000], 0o600); err != nil {
			t.Fatal(err)
		}
		if err := dl.fetch(t.Context(), srv.URL+"/a", a, part, nil); !errors.Is(err, ErrSizeMismatch) {
			t.Fatalf("err = %v, want ErrSizeMismatch", err)
		}
	})
	t.Run("206 that sends too much", func(t *testing.T) {
		srv, dl := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 20000-%d/%d", len(data)-1, len(data)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(append(append([]byte{}, data[20_000:]...), bytes.Repeat([]byte{'x'}, 1<<16)...))
		}))
		part := filepath.Join(t.TempDir(), "a.part")
		if err := os.WriteFile(part, data[:20_000], 0o600); err != nil {
			t.Fatal(err)
		}
		if err := dl.fetch(t.Context(), srv.URL+"/a", a, part, nil); !errors.Is(err, ErrSizeMismatch) {
			t.Fatalf("err = %v, want ErrSizeMismatch", err)
		}
		if info, err := os.Stat(part); err == nil {
			t.Fatalf("part kept with %d bytes", info.Size())
		}
	})
}

func TestDownloadCacheOddEntries(t *testing.T) {
	data := fakeRelease(t)
	t.Run("link to another file of the right size", func(t *testing.T) {
		cache := t.TempDir()
		m, a, hits := cacheManager(t, data, cache)
		elsewhere := filepath.Join(t.TempDir(), "private.txt")
		if err := os.WriteFile(elsewhere, bytes.Repeat([]byte{'p'}, len(data)), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(elsewhere, filepath.Join(cache, a.Name)); err != nil {
			t.Fatal(err)
		}
		if err := m.Install(t.Context(), InstallOptions{}, nil); err != nil {
			t.Fatalf("install: %v", err)
		}
		if hits.Load() != 1 {
			t.Fatalf("%d requests, want 1", hits.Load())
		}
		if got, _ := os.ReadFile(elsewhere); !bytes.Equal(got, bytes.Repeat([]byte{'p'}, len(data))) {
			t.Fatal("the file the link pointed to changed")
		}
		if info, err := os.Lstat(filepath.Join(cache, a.Name)); err != nil || !info.Mode().IsRegular() {
			t.Fatalf("cache entry is %v, %v; want the fresh regular file", info.Mode(), err)
		}
	})
	t.Run("a folder", func(t *testing.T) {
		cache := t.TempDir()
		m, a, hits := cacheManager(t, data, cache)
		if err := os.MkdirAll(filepath.Join(cache, a.Name, "x"), 0o700); err != nil {
			t.Fatal(err)
		}
		// A damaged cache entry is replaced, whatever it is.
		if err := m.Install(t.Context(), InstallOptions{}, nil); err != nil {
			t.Fatalf("install with a folder in the cache (%d requests): %v", hits.Load(), err)
		}
		if info, err := os.Lstat(filepath.Join(cache, a.Name)); err != nil || !info.Mode().IsRegular() {
			t.Fatalf("cache entry is %v, %v; want the fresh regular file", info.Mode(), err)
		}
	})
	t.Run("a cache that can't be written", func(t *testing.T) {
		// The cache folder's path is a file: nothing can be cached, and
		// the install still succeeds.
		cache := filepath.Join(t.TempDir(), "cache")
		if err := os.WriteFile(cache, []byte("not a folder"), 0o600); err != nil {
			t.Fatal(err)
		}
		m, _, hits := cacheManager(t, data, cache)
		if err := m.Install(t.Context(), InstallOptions{}, nil); err != nil {
			t.Fatalf("install with an unusable cache: %v", err)
		}
		if hits.Load() != 1 {
			t.Fatalf("%d requests, want 1", hits.Load())
		}
		if b, _ := os.ReadFile(cache); string(b) != "not a folder" {
			t.Fatal("the file in the cache's place changed")
		}
	})
	t.Run("an asset name that isn't a file name", func(t *testing.T) {
		m, err := New(t.TempDir(), WithDownloadCache(t.TempDir()))
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"", ".", "..", "../x", "a/b"} {
			if p, ok := m.cacheEntry(Asset{Name: name}); ok {
				t.Errorf("cache entry for %q = %q", name, p)
			}
		}
	})
}

func TestRemoveWhenFolderIsALink(t *testing.T) {
	data := t.TempDir()
	elsewhere := t.TempDir()
	keep := filepath.Join(elsewhere, "keep.txt")
	if err := os.WriteFile(keep, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(data, folderName)); err != nil {
		t.Fatal(err)
	}
	m, err := New(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(t.Context()); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if b, err := os.ReadFile(keep); err != nil || string(b) != "keep" {
		t.Fatalf("Remove reached through the link: %q, %v", b, err)
	}
	if _, err := os.Lstat(filepath.Join(data, folderName)); !os.IsNotExist(err) {
		t.Fatalf("link still there: %v", err)
	}
}

func TestInstallWhenFolderIsALink(t *testing.T) {
	data := t.TempDir()
	elsewhere := t.TempDir()
	if err := os.Chmod(elsewhere, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(data, folderName)); err != nil {
		t.Fatal(err)
	}
	rel := fakeRelease(t)
	a := assetOf("ollama-test.tar.zst", rel)
	srv, dl := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(rel) }))
	m, err := New(data)
	if err != nil {
		t.Fatal(err)
	}
	m.dl, m.baseURL, m.assets = dl, srv.URL+"/", []Asset{a}
	err = m.Install(t.Context(), InstallOptions{}, nil)
	info, _ := os.Stat(elsewhere)
	ents, _ := os.ReadDir(elsewhere)
	var names []string
	for _, e := range ents {
		names = append(names, e.Name())
	}
	if err == nil || info.Mode().Perm() != 0o755 || len(ents) != 0 {
		t.Fatalf("Install through a linked folder: err %v; the folder it points to is now %v holding %v", err, info.Mode().Perm(), names)
	}
}

// TestStopStaleKillsOnlyItsOwnCopy: a pid file left by a crash names a pid
// that now belongs to an unrelated program, while an Ollama of the pinned
// version answers at its address (Zelverra's own copy restarted elsewhere,
// or a second Zelverra). stopStale must not signal the unrelated program.
func TestStopStaleKillsOnlyItsOwnCopy(t *testing.T) {
	ver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"version":%q}`, PinnedVersion)
	}))
	t.Cleanup(ver.Close)
	addr := strings.TrimPrefix(ver.URL, "http://")

	unrelated := exec.Command("sleep", "30")
	unrelated.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := unrelated.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- unrelated.Wait() }()
	t.Cleanup(func() { _ = unrelated.Process.Kill() })

	m, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(m.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	line := strconv.Itoa(unrelated.Process.Pid) + " " + addr + "\n"
	if err := os.WriteFile(m.pidFile(), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	m.stopStale()
	select {
	case err := <-done:
		t.Fatalf("stopStale killed an unrelated program (pid %d, %v): it trusts the pid file's pid once the address answers", unrelated.Process.Pid, err)
	case <-time.After(300 * time.Millisecond):
	}
}

// TestExtractRefusesLinkThroughLink: a link whose target is inside the
// folder when read as text, but goes through an earlier link, must not
// resolve outside the folder.
func TestExtractRefusesLinkThroughLink(t *testing.T) {
	for name, entries := range map[string][]entry{
		"y -> ., a -> y/..": {
			{name: "y", symlink: "."},
			{name: "a", symlink: "y/.."},
		},
		"d/y -> .., x -> d/y/..": {
			{name: "d/", dir: true},
			{name: "d/y", symlink: ".."},
			{name: "x", symlink: "d/y/.."},
		},
	} {
		t.Run(name, func(t *testing.T) {
			dest, err := unpack(t, "a.tar.zst", tarZstBytes(t, entries), nil)
			if err == nil {
				last := entries[len(entries)-1].name
				resolved, rerr := filepath.EvalSymlinks(filepath.Join(dest, last))
				if rerr == nil && !strings.HasPrefix(resolved, dest+string(filepath.Separator)) && resolved != dest {
					t.Fatalf("link %s unpacked and resolves to %s, outside %s", last, resolved, dest)
				}
			} else if !errors.Is(err, ErrUnsafeArchive) {
				t.Fatalf("err = %v, want ErrUnsafeArchive", err)
			}
		})
	}
}

// TestStopStaleRefusesDangerousPIDs: a pid file naming pid 1 (kill(-1)
// would signal every process the user owns), 0, a negative pid, Zelverra
// itself or its process group is refused before anything is signalled,
// even with the pinned version answering at its address.
func TestStopStaleRefusesDangerousPIDs(t *testing.T) {
	ver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"version":%q}`, PinnedVersion)
	}))
	t.Cleanup(ver.Close)
	addr := strings.TrimPrefix(ver.URL, "http://")
	var signalled []int
	old := stopStaleCopy
	stopStaleCopy = func(pid int, _, _ string) { signalled = append(signalled, pid) }
	t.Cleanup(func() { stopStaleCopy = old })

	m, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(m.Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, pid := range []int{1, 0, -1, -os.Getpid(), os.Getpid(), syscall.Getpgrp()} {
		line := strconv.Itoa(pid) + " " + addr + "\n"
		if err := os.WriteFile(m.pidFile(), []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
		m.stopStale()
		if len(signalled) != 0 {
			t.Fatalf("pid file naming %d: stopStale would signal %v", pid, signalled)
		}
	}
	// The check itself still lets a real candidate through to killStale.
	other := os.Getpid() + 1
	if other == syscall.Getpgrp() {
		other++
	}
	if err := os.WriteFile(m.pidFile(), []byte(strconv.Itoa(other)+" "+addr+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.stopStale()
	if len(signalled) != 1 || signalled[0] != other {
		t.Fatalf("signalled %v, want [%d]", signalled, other)
	}
	// killStale refuses them too, whoever calls it.
	for _, pid := range []int{1, 0, -1, os.Getpid(), syscall.Getpgrp()} {
		killStale(pid, os.Args[0], filepath.Dir(os.Args[0])) // the test binary: would pass the program check
	}
}

// TestKillStaleChecksTheProgram: killStale stops a process that runs the
// copy's program, and leaves alone one that runs another.
func TestKillStaleChecksTheProgram(t *testing.T) {
	m := installedManager(t)
	start := func() (*exec.Cmd, chan struct{}) {
		port, err := freePort()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(m.binary(), "serve")
		cmd.Env = []string{"OLLAMA_HOST=127.0.0.1:" + strconv.Itoa(port)}
		cmd.SysProcAttr = sysProcAttr()
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		t.Cleanup(func() { _ = cmd.Process.Kill() })
		return cmd, done
	}
	cmd, done := start()
	killStale(cmd.Process.Pid, filepath.Join(t.TempDir(), "not-ollama"), t.TempDir())
	select {
	case <-done:
		t.Fatal("killStale stopped a process whose program it could not confirm")
	case <-time.After(300 * time.Millisecond):
	}
	killStale(cmd.Process.Pid, m.binary(), m.installDir())
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("killStale left the copy's own program running")
	}
}
