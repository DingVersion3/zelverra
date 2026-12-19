package ollama

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAssetsFor(t *testing.T) {
	for _, tc := range []struct {
		goos, goarch string
		amd          bool
		want         []string
	}{
		{"linux", "amd64", false, []string{"ollama-linux-amd64.tar.zst"}},
		{"linux", "amd64", true, []string{"ollama-linux-amd64.tar.zst", "ollama-linux-amd64-rocm.tar.zst"}},
		{"linux", "arm64", true, []string{"ollama-linux-arm64.tar.zst"}},
		{"windows", "amd64", false, []string{"ollama-windows-amd64.zip"}},
		{"windows", "amd64", true, []string{"ollama-windows-amd64.zip", "ollama-windows-amd64-rocm.zip"}},
		{"windows", "arm64", false, []string{"ollama-windows-arm64.zip"}},
		{"darwin", "arm64", false, []string{"ollama-darwin.tgz"}},
		{"darwin", "amd64", true, []string{"ollama-darwin.tgz"}},
	} {
		got, err := assetsFor(tc.goos, tc.goarch, InstallOptions{AMD: tc.amd})
		if err != nil {
			t.Fatalf("%s/%s: %v", tc.goos, tc.goarch, err)
		}
		var names []string
		for _, a := range got {
			names = append(names, a.Name)
			if len(a.SHA256) != 64 || a.Size <= 0 {
				t.Errorf("%s: bad pin %+v", a.Name, a)
			}
			if a.URL() != "https://github.com/ollama/ollama/releases/download/v0.40.24/"+a.Name {
				t.Errorf("URL = %s", a.URL())
			}
		}
		if strings.Join(names, ",") != strings.Join(tc.want, ",") {
			t.Errorf("%s/%s amd=%v = %v", tc.goos, tc.goarch, tc.amd, names)
		}
	}
	if _, err := assetsFor("freebsd", "amd64", InstallOptions{}); !errors.Is(err, ErrUnsupportedPlatform) {
		t.Fatalf("freebsd: err = %v", err)
	}
	if n := DiskNeeded([]Asset{{Size: 100}}); n != 300 {
		t.Fatalf("DiskNeeded = %d", n)
	}
}

func TestNewNeedsAbsoluteDir(t *testing.T) {
	for _, d := range []string{"", "relative/dir"} {
		if _, err := New(d); err == nil {
			t.Errorf("New(%q) should fail", d)
		}
	}
}

func TestInstall(t *testing.T) {
	data := fakeRelease(t)
	a := assetOf("ollama-test.tgz", data)
	var hits atomic.Int64
	srv, dl := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write(data)
	}))
	m := testManager(t, dl, srv.URL+"/", []Asset{a})
	if ok, err := m.Installed(); err != nil || ok {
		t.Fatalf("Installed before = %v, %v", ok, err)
	}
	var stages []Stage
	err := m.Install(t.Context(), InstallOptions{}, func(p Progress) {
		if len(stages) == 0 || stages[len(stages)-1] != p.Stage {
			stages = append(stages, p.Stage)
		}
		if p.Done > p.Total {
			t.Errorf("progress %d > %d", p.Done, p.Total)
		}
	})
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if strings.Join([]string{string(stages[0]), string(stages[len(stages)-1])}, ",") != "download,unpack" {
		t.Errorf("stages = %v", stages)
	}
	if ok, err := m.Installed(); err != nil || !ok {
		t.Fatalf("Installed after = %v, %v", ok, err)
	}
	b, err := os.ReadFile(filepath.Join(m.installDir(), markerName))
	if err != nil {
		t.Fatal(err)
	}
	var mk marker
	if err := json.Unmarshal(b, &mk); err != nil || mk.Version != PinnedVersion || mk.Assets[0].SHA256 != a.SHA256 {
		t.Fatalf("marker = %s, %v", b, err)
	}
	if _, err := os.Stat(m.downloadDir()); !os.IsNotExist(err) {
		t.Error("downloads were not deleted")
	}
	leftovers, _ := filepath.Glob(filepath.Join(m.Dir(), "unpack-*"))
	if len(leftovers) != 0 {
		t.Errorf("temp folders left: %v", leftovers)
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(m.Dir())
		if info.Mode().Perm() != 0o700 {
			t.Errorf("folder mode = %v, want 0700", info.Mode().Perm())
		}
	}
	// A second Install has nothing to do.
	if err := m.Install(t.Context(), InstallOptions{}, nil); err != nil || hits.Load() != 1 {
		t.Fatalf("second install: %v, %d downloads", err, hits.Load())
	}
}

func TestInstallBadHashLeavesNothing(t *testing.T) {
	data := fakeRelease(t)
	a := assetOf("ollama-test.tgz", data)
	a.SHA256 = strings.Repeat("0", 64)
	srv, dl := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(data) }))
	m := testManager(t, dl, srv.URL+"/", []Asset{a})
	if err := m.Install(t.Context(), InstallOptions{}, nil); !errors.Is(err, ErrHashMismatch) {
		t.Fatalf("err = %v, want ErrHashMismatch", err)
	}
	if _, err := os.Stat(m.installDir()); !os.IsNotExist(err) {
		t.Fatal("an install folder exists after a failed check")
	}
	if parts, _ := filepath.Glob(filepath.Join(m.downloadDir(), "*")); len(parts) != 0 {
		t.Fatalf("bad download kept: %v", parts)
	}
}

func TestInstallUnsafeArchiveLeavesNothing(t *testing.T) {
	data := tgzBytes(t, []entry{{name: binaryRel(runtime.GOOS), body: "x", mode: 0o755}, {name: "../escape", body: "x"}})
	a := assetOf("ollama-test.tgz", data)
	srv, dl := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(data) }))
	m := testManager(t, dl, srv.URL+"/", []Asset{a})
	if err := m.Install(t.Context(), InstallOptions{}, nil); !errors.Is(err, ErrUnsafeArchive) {
		t.Fatalf("err = %v, want ErrUnsafeArchive", err)
	}
	if _, err := os.Stat(m.installDir()); !os.IsNotExist(err) {
		t.Fatal("install folder exists")
	}
	if leftovers, _ := filepath.Glob(filepath.Join(m.Dir(), "unpack-*")); len(leftovers) != 0 {
		t.Fatalf("temp folders left: %v", leftovers)
	}
	if _, err := os.Stat(filepath.Join(m.Dir(), "escape")); err == nil {
		t.Fatal("an entry escaped")
	}
}

func TestInstallKeepsDownloadAfterNetworkFailure(t *testing.T) {
	data := fakeRelease(t)
	a := assetOf("ollama-test.tgz", data)
	var fail atomic.Bool
	fail.Store(true)
	srv, dl := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			// Send half, then drop the connection.
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			_, _ = w.Write(data[:len(data)/2])
			w.(http.Flusher).Flush()
			conn, _, _ := http.NewResponseController(w).Hijack()
			_ = conn.Close()
			return
		}
		http.ServeContent(w, r, "a", time.Time{}, bytes.NewReader(data))
	}))
	m := testManager(t, dl, srv.URL+"/", []Asset{a})
	if err := m.Install(t.Context(), InstallOptions{}, nil); err == nil {
		t.Fatal("want a network error")
	}
	part := filepath.Join(m.downloadDir(), a.Name+".part")
	if info, err := os.Stat(part); err != nil || info.Size() == 0 {
		t.Fatalf("partial download not kept: %v", err)
	}
	fail.Store(false)
	if err := m.Install(t.Context(), InstallOptions{}, nil); err != nil {
		t.Fatalf("resumed install: %v", err)
	}
	if ok, _ := m.Installed(); !ok {
		t.Fatal("not installed after resume")
	}
}

func TestInstallWithoutProgram(t *testing.T) {
	data := tgzBytes(t, []entry{{name: "README", body: "x"}})
	a := assetOf("ollama-test.tgz", data)
	srv, dl := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(data) }))
	m := testManager(t, dl, srv.URL+"/", []Asset{a})
	if err := m.Install(t.Context(), InstallOptions{}, nil); !errors.Is(err, ErrUnsafeArchive) {
		t.Fatalf("err = %v", err)
	}
	if ok, _ := m.Installed(); ok {
		t.Fatal("installed without a program")
	}
}

func TestInstallCancelled(t *testing.T) {
	data := fakeRelease(t)
	a := assetOf("ollama-test.tgz", data)
	ctx, cancel := context.WithCancel(t.Context())
	srv, dl := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		cancel()
		_, _ = w.Write(data)
	}))
	m := testManager(t, dl, srv.URL+"/", []Asset{a})
	if err := m.Install(ctx, InstallOptions{}, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if ok, _ := m.Installed(); ok {
		t.Fatal("installed after cancel")
	}
	if parts, _ := filepath.Glob(filepath.Join(m.downloadDir(), "*")); len(parts) != 0 {
		t.Fatalf("cancelled download kept: %v", parts)
	}
}

func TestInstallBusy(t *testing.T) {
	m := testManager(t, nil, "", []Asset{{Name: "x.tgz"}})
	m.busy.Lock()
	defer m.busy.Unlock()
	if err := m.Install(t.Context(), InstallOptions{}, nil); !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v, want ErrBusy", err)
	}
	if err := m.Remove(t.Context()); !errors.Is(err, ErrBusy) {
		t.Fatalf("Remove err = %v, want ErrBusy", err)
	}
}

func TestInstalledRejectsOtherVersion(t *testing.T) {
	m := installedManager(t)
	b, _ := json.Marshal(marker{Version: "0.1.0", Assets: markerFor(m.assets).Assets})
	if err := os.WriteFile(filepath.Join(m.installDir(), markerName), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, _ := m.Installed(); ok {
		t.Fatal("a marker for another version counts as installed")
	}
}

func TestRemove(t *testing.T) {
	m := installedManager(t)
	if _, err := m.Start(t.Context()); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := os.WriteFile(filepath.Join(m.modelsDir(), "blob"), []byte("model"), 0o600); err != nil {
		t.Fatal(err)
	}
	sibling := filepath.Join(filepath.Dir(m.Dir()), "zelverra.db")
	if err := os.WriteFile(sibling, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(t.Context()); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if m.Running() {
		t.Fatal("still running after Remove")
	}
	if _, err := os.Stat(m.Dir()); !os.IsNotExist(err) {
		t.Fatal("folder still there")
	}
	if _, err := os.Stat(sibling); err != nil {
		t.Fatal("Remove deleted something outside its folder")
	}
	// Removing again is fine.
	if err := m.Remove(t.Context()); err != nil {
		t.Fatalf("second remove: %v", err)
	}
}

func TestCheckRemovable(t *testing.T) {
	base := t.TempDir()
	if err := checkRemovable(base, filepath.Join(base, "ollama")); err != nil {
		t.Fatalf("good path refused: %v", err)
	}
	root := "/"
	if runtime.GOOS == "windows" {
		root = `C:\`
	}
	for _, tc := range []struct{ data, dir string }{
		{base, base},
		{base, filepath.Join(base, "other")},
		{base, filepath.Join(base, "sub", "ollama")},
		{base, filepath.Join(filepath.Dir(base), "ollama")},
		{base, filepath.Join(base, "ollama", "..", "..", "ollama")},
		{root, filepath.Join(root, "ollama")},
		{"relative", filepath.Join("relative", "ollama")},
	} {
		if err := checkRemovable(tc.data, tc.dir); err == nil {
			t.Errorf("checkRemovable(%q, %q) allowed", tc.data, tc.dir)
		}
	}
}
