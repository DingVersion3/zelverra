package ollama

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestRealOllama downloads the real pinned release (about 1.7 GB on
// linux/amd64), installs it, runs it, pulls and deletes a small model,
// and removes it. It runs only with ZELVERRA_REAL_OLLAMA=1, and
// ZELVERRA_REAL_OLLAMA_DIR may name the parent folder for its data.
func TestRealOllama(t *testing.T) {
	if os.Getenv("ZELVERRA_REAL_OLLAMA") != "1" {
		t.Skip("set ZELVERRA_REAL_OLLAMA=1 to download and run the real Ollama")
	}
	parent := os.Getenv("ZELVERRA_REAL_OLLAMA_DIR")
	dataDir, err := os.MkdirTemp(parent, "zelverra-real-ollama-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dataDir) })
	m, err := New(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
	defer cancel()

	assets, err := Assets(InstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("assets %v, disk needed %d MB", assets, DiskNeeded(assets)>>20)
	began := time.Now()
	var lastLog time.Time
	err = m.Install(ctx, InstallOptions{}, func(p Progress) {
		if time.Since(lastLog) > 10*time.Second || p.Done == p.Total {
			lastLog = time.Now()
			t.Logf("%s %d/%d", p.Stage, p.Done, p.Total)
		}
	})
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	t.Logf("install took %s", time.Since(began).Round(time.Second))
	var unpacked int64
	_ = filepath.Walk(m.installDir(), func(_ string, info os.FileInfo, err error) error {
		if err == nil && info.Mode().IsRegular() {
			unpacked += info.Size()
		}
		return nil
	})
	t.Logf("unpacked %d MB (%.2f× the download)", unpacked>>20, float64(unpacked)/float64(assets[0].Size))
	if ok, err := m.Installed(); err != nil || !ok {
		t.Fatalf("Installed() = %v, %v", ok, err)
	}

	began = time.Now()
	addr, err := m.Start(ctx)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Logf("start took %s, at %s", time.Since(began).Round(time.Millisecond), addr)
	v, err := ServerVersion(ctx, addr)
	if err != nil || v != PinnedVersion {
		t.Fatalf("version = %q, %v", v, err)
	}

	const model = "qwen3.5:0.8b"
	began = time.Now()
	lastLog = time.Time{}
	if err := Pull(ctx, addr, model, func(done, total int64) {
		if time.Since(lastLog) > 5*time.Second {
			lastLog = time.Now()
			t.Logf("pull %d/%d", done, total)
		}
	}); err != nil {
		t.Fatalf("pull: %v", err)
	}
	t.Logf("pull took %s", time.Since(began).Round(time.Second))
	if ok, err := Has(ctx, addr, model); err != nil || !ok {
		t.Fatalf("Has after pull = %v, %v", ok, err)
	}
	if err := Delete(ctx, addr, model); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if ok, err := Has(ctx, addr, model); err != nil || ok {
		t.Fatalf("Has after delete = %v, %v", ok, err)
	}

	began = time.Now()
	if err := m.Stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	t.Logf("stop took %s", time.Since(began).Round(time.Millisecond))
	if log, err := os.ReadFile(m.LogPath()); err == nil {
		for _, line := range strings.Split(string(log), "\n") {
			if strings.Contains(line, "inference compute") || strings.Contains(line, "no compatible GPUs") ||
				strings.Contains(line, "OLLAMA_NO_CLOUD") || strings.Contains(line, "Listening on") {
				t.Logf("log: %s", strings.TrimSpace(line))
			}
		}
	}
	if err := m.Remove(ctx); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := os.Stat(m.Dir()); !os.IsNotExist(err) {
		t.Fatalf("private folder still there: %v", err)
	}
	t.Logf("done on %s/%s", runtime.GOOS, runtime.GOARCH)
}
