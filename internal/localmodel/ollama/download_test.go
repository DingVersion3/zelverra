package ollama

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

func payload(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*7 + i/251)
	}
	return b
}

func serveBytes(data []byte) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "asset", time.Time{}, bytes.NewReader(data))
	})
}

func TestFetchGoodFile(t *testing.T) {
	data := payload(300_000)
	srv, dl := tlsServer(t, serveBytes(data))
	part := filepath.Join(t.TempDir(), "a.part")
	var last, calls atomic.Int64
	err := dl.fetch(t.Context(), srv.URL+"/a", assetOf("a", data), part, func(done, total int64) {
		calls.Add(1)
		last.Store(done)
		if total != int64(len(data)) {
			t.Errorf("total = %d", total)
		}
	})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	got, _ := os.ReadFile(part)
	if !bytes.Equal(got, data) {
		t.Fatal("downloaded bytes differ")
	}
	if last.Load() != int64(len(data)) || calls.Load() == 0 {
		t.Fatalf("progress ended at %d after %d calls", last.Load(), calls.Load())
	}
}

func TestFetchSendsUserAgent(t *testing.T) {
	data := payload(10)
	var ua atomic.Value
	srv, dl := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua.Store(r.UserAgent())
		_, _ = w.Write(data)
	}))
	if err := dl.fetch(t.Context(), srv.URL+"/a", assetOf("a", data), filepath.Join(t.TempDir(), "a.part"), nil); err != nil {
		t.Fatal(err)
	}
	if ua.Load() != "Zelverra" {
		t.Fatalf("User-Agent = %v", ua.Load())
	}
}

func TestFetchWrongHashDeletesFile(t *testing.T) {
	data := payload(5000)
	srv, dl := tlsServer(t, serveBytes(data))
	want := assetOf("a", data)
	want.SHA256 = "00" + want.SHA256[2:]
	part := filepath.Join(t.TempDir(), "a.part")
	err := dl.fetch(t.Context(), srv.URL+"/a", want, part, nil)
	if !errors.Is(err, ErrHashMismatch) {
		t.Fatalf("err = %v, want ErrHashMismatch", err)
	}
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Fatal("bad file was kept")
	}
}

func TestFetchWrongSize(t *testing.T) {
	data := payload(5000)
	for _, tc := range []struct {
		name string
		h    http.Handler
	}{
		{"content-length differs", serveBytes(data[:4000])},
		{"body longer than expected", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.(http.Flusher).Flush() // no Content-Length: chunked
			_, _ = w.Write(append(append([]byte{}, data...), 1, 2, 3))
		})},
		{"body shorter than expected", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.(http.Flusher).Flush()
			_, _ = w.Write(data[:100])
		})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, dl := tlsServer(t, tc.h)
			part := filepath.Join(t.TempDir(), "a.part")
			err := dl.fetch(t.Context(), srv.URL+"/a", assetOf("a", data), part, nil)
			if !errors.Is(err, ErrSizeMismatch) {
				t.Fatalf("err = %v, want ErrSizeMismatch", err)
			}
			if _, err := os.Stat(part); !os.IsNotExist(err) {
				t.Fatal("bad file was kept")
			}
		})
	}
}

func TestFetchCancelMidwayDeletesFile(t *testing.T) {
	data := payload(200_000)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	srv, dl := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		_, _ = w.Write(data[:50_000])
		w.(http.Flusher).Flush()
		cancel()
		<-r.Context().Done()
	}))
	part := filepath.Join(t.TempDir(), "a.part")
	err := dl.fetch(ctx, srv.URL+"/a", assetOf("a", data), part, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Fatal("cancelled download was kept")
	}
}

func TestFetchStalls(t *testing.T) {
	data := payload(100_000)
	srv, dl := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		_, _ = w.Write(data[:10_000])
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	dl.idle = 200 * time.Millisecond
	part := filepath.Join(t.TempDir(), "a.part")
	err := dl.fetch(t.Context(), srv.URL+"/a", assetOf("a", data), part, nil)
	if !errors.Is(err, ErrStalled) {
		t.Fatalf("err = %v, want ErrStalled", err)
	}
	// A stall is a network problem: the part stays for a resume.
	if info, err := os.Stat(part); err != nil || info.Size() != 10_000 {
		t.Fatalf("part after stall: %v, %v", info, err)
	}
}

func TestFetchResumes(t *testing.T) {
	data := payload(100_000)
	var ranges atomic.Value
	srv, dl := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ranges.Store(r.Header.Get("Range"))
		serveBytes(data).ServeHTTP(w, r)
	}))
	part := filepath.Join(t.TempDir(), "a.part")
	if err := os.WriteFile(part, data[:40_000], 0o600); err != nil {
		t.Fatal(err)
	}
	var first int64 = -1
	err := dl.fetch(t.Context(), srv.URL+"/a", assetOf("a", data), part, func(done, _ int64) {
		if first < 0 {
			first = done
		}
	})
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if ranges.Load() != "bytes=40000-" {
		t.Fatalf("Range = %v", ranges.Load())
	}
	if got, _ := os.ReadFile(part); !bytes.Equal(got, data) {
		t.Fatal("resumed file differs")
	}
	if first < 40_000 {
		t.Fatalf("first progress = %d, want ≥ 40000", first)
	}
}

func TestFetchRestartsWhenServerIgnoresRange(t *testing.T) {
	data := payload(50_000)
	srv, dl := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(data) // 200 with the whole file
	}))
	part := filepath.Join(t.TempDir(), "a.part")
	if err := os.WriteFile(part, data[:20_000], 0o600); err != nil {
		t.Fatal(err)
	}
	if err := dl.fetch(t.Context(), srv.URL+"/a", assetOf("a", data), part, nil); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if got, _ := os.ReadFile(part); !bytes.Equal(got, data) {
		t.Fatal("restarted file differs")
	}
}

func TestFetchCompletePartIsCheckedNotRefetched(t *testing.T) {
	data := payload(1000)
	var hits atomic.Int64
	srv, dl := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write(data)
	}))
	part := filepath.Join(t.TempDir(), "a.part")
	if err := os.WriteFile(part, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := dl.fetch(t.Context(), srv.URL+"/a", assetOf("a", data), part, nil); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != 0 {
		t.Fatal("a complete download was fetched again")
	}
	// A complete but tampered file fails its check and is deleted.
	bad := append([]byte{}, data...)
	bad[10] ^= 1
	if err := os.WriteFile(part, bad, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := dl.fetch(t.Context(), srv.URL+"/a", assetOf("a", data), part, nil); !errors.Is(err, ErrHashMismatch) {
		t.Fatalf("err = %v, want ErrHashMismatch", err)
	}
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Fatal("tampered file was kept")
	}
}

func TestFetchRefusesDisallowedRedirect(t *testing.T) {
	data := payload(100)
	srv, dl := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/to-other-host":
			// localhost is the same machine but not an allowed host.
			http.Redirect(w, r, "https://localhost:1/a", http.StatusFound)
		case "/to-http":
			http.Redirect(w, r, "http://127.0.0.1:1/a", http.StatusFound)
		default:
			_, _ = w.Write(data)
		}
	}))
	for _, path := range []string{"/to-other-host", "/to-http"} {
		part := filepath.Join(t.TempDir(), "a.part")
		err := dl.fetch(t.Context(), srv.URL+path, assetOf("a", data), part, nil)
		if !errors.Is(err, ErrDisallowedHost) {
			t.Fatalf("%s: err = %v, want ErrDisallowedHost", path, err)
		}
		if _, err := os.Stat(part); !os.IsNotExist(err) {
			t.Fatalf("%s: file kept", path)
		}
	}
}

func TestFetchFollowsAllowedRedirects(t *testing.T) {
	data := payload(100)
	srv, dl := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		if n < maxRedirects {
			http.Redirect(w, r, "/a?n="+strconv.Itoa(n+1), http.StatusFound)
			return
		}
		_, _ = w.Write(data)
	}))
	if err := dl.fetch(t.Context(), srv.URL+"/a?n=0", assetOf("a", data), filepath.Join(t.TempDir(), "a.part"), nil); err != nil {
		t.Fatalf("%d redirects should be allowed: %v", maxRedirects, err)
	}
}

func TestFetchTooManyRedirects(t *testing.T) {
	srv, dl := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/loop", http.StatusFound)
	}))
	err := dl.fetch(t.Context(), srv.URL+"/loop", assetOf("a", []byte("x")), filepath.Join(t.TempDir(), "a.part"), nil)
	if !errors.Is(err, ErrTooManyRedirects) {
		t.Fatalf("err = %v, want ErrTooManyRedirects", err)
	}
}

func TestFetchRefusesPlainHTTPAndOtherHosts(t *testing.T) {
	dl := newDownloader(releaseHosts, nil)
	for _, u := range []string{
		"http://github.com/ollama/ollama/releases/download/v0.40.24/x",
		"https://example.com/x",
		"https://user@github.com/x",
	} {
		err := dl.fetch(t.Context(), u, Asset{Name: "x", Size: 1}, filepath.Join(t.TempDir(), "x.part"), nil)
		if !errors.Is(err, ErrDisallowedHost) {
			t.Errorf("%s: err = %v, want ErrDisallowedHost", u, err)
		}
	}
}

func TestFetchServerError(t *testing.T) {
	srv, dl := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "nope", http.StatusNotFound)
	}))
	err := dl.fetch(t.Context(), srv.URL+"/a", assetOf("a", []byte("x")), filepath.Join(t.TempDir(), "a.part"), nil)
	if err == nil {
		t.Fatal("want an error for a 404")
	}
}

func TestParseContentRange(t *testing.T) {
	for _, tc := range []struct {
		in           string
		start, total int64
		ok           bool
	}{
		{"bytes 100-199/200", 100, 200, true},
		{"bytes */200", 0, 0, false},
		{"items 1-2/3", 0, 0, false},
		{"", 0, 0, false},
	} {
		s, n, ok := parseContentRange(tc.in)
		if s != tc.start || n != tc.total || ok != tc.ok {
			t.Errorf("%q = %d, %d, %v", tc.in, s, n, ok)
		}
	}
}

func TestDiskErrMarksDiskFull(t *testing.T) {
	if !errors.Is(diskErr(&os.PathError{Op: "write", Path: "x", Err: errDiskFullForTest}), ErrDiskFull) {
		t.Fatal("a disk-full error should become ErrDiskFull")
	}
	if errors.Is(diskErr(os.ErrPermission), ErrDiskFull) {
		t.Fatal("a permission error is not disk full")
	}
}
