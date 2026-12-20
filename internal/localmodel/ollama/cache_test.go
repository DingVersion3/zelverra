package ollama

import (
	"bytes"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

// cacheManager returns a Manager with a download cache in cache whose
// downloads come from a server that counts its requests.
func cacheManager(t *testing.T, data []byte, cache string) (*Manager, Asset, *atomic.Int64) {
	t.Helper()
	a := assetOf("ollama-test.tar.zst", data)
	var hits atomic.Int64
	srv, dl := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write(data)
	}))
	m, err := New(t.TempDir(), WithDownloadCache(cache))
	if err != nil {
		t.Fatal(err)
	}
	m.dl, m.baseURL, m.assets = dl, srv.URL+"/", []Asset{a}
	return m, a, &hits
}

func TestDownloadCache(t *testing.T) {
	data := fakeRelease(t)
	cache := filepath.Join(t.TempDir(), "cache")

	// The first install downloads and fills the cache.
	m, a, hits := cacheManager(t, data, cache)
	if err := m.Install(t.Context(), InstallOptions{}, nil); err != nil {
		t.Fatalf("first install: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("first install made %d requests, want 1", hits.Load())
	}
	got, err := os.ReadFile(filepath.Join(cache, a.Name))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("cache holds %d bytes, %v; want the download", len(got), err)
	}
	if left, _ := filepath.Glob(filepath.Join(cache, "*.tmp")); len(left) != 0 {
		t.Fatalf("temporary files left in the cache: %v", left)
	}

	// Another install, in a new data folder, uses the cache only.
	m2, _, hits2 := cacheManager(t, data, cache)
	if err := m2.Install(t.Context(), InstallOptions{}, nil); err != nil {
		t.Fatalf("cached install: %v", err)
	}
	if hits2.Load() != 0 {
		t.Fatalf("cached install made %d requests, want 0", hits2.Load())
	}
	if ok, err := m2.Installed(); err != nil || !ok {
		t.Fatalf("Installed after a cached install = %v, %v", ok, err)
	}

	// Remove leaves the cache alone.
	if err := m2.Remove(t.Context()); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cache, a.Name)); err != nil {
		t.Fatalf("Remove touched the cache: %v", err)
	}
}

func TestDownloadCacheReplacesADamagedFile(t *testing.T) {
	data := fakeRelease(t)
	for name, cached := range map[string][]byte{
		"wrong bytes": bytes.Repeat([]byte{'x'}, len(data)),
		"wrong size":  []byte("short"),
	} {
		t.Run(name, func(t *testing.T) {
			cache := t.TempDir()
			m, a, hits := cacheManager(t, data, cache)
			if err := os.WriteFile(filepath.Join(cache, a.Name), cached, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := m.Install(t.Context(), InstallOptions{}, nil); err != nil {
				t.Fatalf("install: %v", err)
			}
			if hits.Load() != 1 {
				t.Fatalf("install made %d requests, want 1 to replace the damaged file", hits.Load())
			}
			got, err := os.ReadFile(filepath.Join(cache, a.Name))
			if err != nil || !bytes.Equal(got, data) {
				t.Fatalf("cache holds %d bytes, %v; want the fresh download", len(got), err)
			}
		})
	}
}

func TestDownloadCacheFailedDownloadCachesNothing(t *testing.T) {
	data := fakeRelease(t)
	cache := filepath.Join(t.TempDir(), "cache")
	m, a, _ := cacheManager(t, data, cache)
	a.SHA256 = "00" + a.SHA256[2:]
	m.assets = []Asset{a}
	if err := m.Install(t.Context(), InstallOptions{}, nil); !errors.Is(err, ErrHashMismatch) {
		t.Fatalf("err = %v, want ErrHashMismatch", err)
	}
	if entries, _ := os.ReadDir(cache); len(entries) != 0 {
		t.Fatalf("cache holds %d files after a failed download", len(entries))
	}
}

func TestWithDownloadCacheNeedsAbsolutePath(t *testing.T) {
	for _, d := range []string{"", "relative/cache"} {
		if _, err := New(t.TempDir(), WithDownloadCache(d)); err == nil {
			t.Errorf("WithDownloadCache(%q) should fail", d)
		}
	}
	m, err := New(t.TempDir())
	if err != nil || m.cacheDir != "" {
		t.Fatalf("default Manager has a download cache %q, %v", m.cacheDir, err)
	}
}
