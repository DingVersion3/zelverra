package ollama

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

// fakeBinary is the test stand-in for ollama, built once by TestMain.
var fakeBinary string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "fakeollama-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	name := "ollama"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	fakeBinary = filepath.Join(dir, name)
	build := exec.Command("go", "build", "-o", fakeBinary, "./testdata/fakeollama")
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "build fake ollama:", err)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// entry is one file in a test archive.
type entry struct {
	name     string
	body     string
	mode     fs.FileMode // 0 means 0644
	dir      bool
	symlink  string // link target, for a symlink
	hardlink string // earlier entry, for a hard link (tar only)
}

func tarBytes(t *testing.T, entries []entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Mode: int64(e.perm())}
		switch {
		case e.dir:
			hdr.Typeflag, hdr.Mode = tar.TypeDir, 0o755
		case e.symlink != "":
			hdr.Typeflag, hdr.Linkname = tar.TypeSymlink, e.symlink
		case e.hardlink != "":
			hdr.Typeflag, hdr.Linkname = tar.TypeLink, e.hardlink
		default:
			hdr.Typeflag, hdr.Size = tar.TypeReg, int64(len(e.body))
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if hdr.Typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func (e entry) perm() fs.FileMode {
	if e.mode == 0 {
		return 0o644
	}
	return e.mode
}

func tarZstBytes(t *testing.T, entries []entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw, err := zstd.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := zw.Write(tarBytes(t, entries)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func tgzBytes(t *testing.T, entries []entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write(tarBytes(t, entries)); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func zipBytes(t *testing.T, entries []entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		body := e.body
		switch {
		case e.dir:
			h.SetMode(fs.ModeDir | 0o755)
		case e.symlink != "":
			h.SetMode(fs.ModeSymlink | 0o777)
			body = e.symlink
		default:
			h.SetMode(e.perm())
		}
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if !e.dir {
			if _, err := w.Write([]byte(body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func assetOf(name string, data []byte) Asset {
	sum := sha256.Sum256(data)
	return Asset{Name: name, Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}
}

// tlsServer serves h over https on 127.0.0.1 and returns a downloader that
// trusts it and allows 127.0.0.1.
func tlsServer(t *testing.T, h http.Handler) (*httptest.Server, *downloader) {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	cfg := srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	cfg.MinVersion = tls.VersionTLS12
	return srv, newDownloader([]string{"127.0.0.1"}, cfg)
}

// fakeRelease is an archive holding the fake ollama where the real
// release keeps it, for this computer's layout.
func fakeRelease(t *testing.T) []byte {
	t.Helper()
	bin, err := os.ReadFile(fakeBinary)
	if err != nil {
		t.Fatal(err)
	}
	return tgzBytes(t, []entry{
		{name: "lib/ollama/libfake.so", body: "lib"},
		{name: binaryRel(runtime.GOOS), body: string(bin), mode: 0o755},
	})
}

// testManager returns a Manager in a temp data folder whose downloads come
// from srv.
func testManager(t *testing.T, dl *downloader, baseURL string, assets []Asset) *Manager {
	t.Helper()
	m, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m.dl, m.baseURL, m.assets = dl, baseURL, assets
	m.startTimeout = 10 * time.Second
	t.Cleanup(func() { _ = m.Stop() })
	return m
}

// installedManager returns a Manager with the fake ollama installed.
func installedManager(t *testing.T) *Manager {
	t.Helper()
	data := fakeRelease(t)
	a := assetOf("ollama-test.tgz", data)
	srv, dl := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(data) }))
	m := testManager(t, dl, srv.URL+"/", []Asset{a})
	if err := m.Install(t.Context(), InstallOptions{}, nil); err != nil {
		t.Fatalf("install fake: %v", err)
	}
	return m
}
