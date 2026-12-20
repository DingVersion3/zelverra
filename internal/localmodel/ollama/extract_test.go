package ollama

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// unpack writes data to a file named name and extracts it into a fresh
// folder, returning the folder.
func unpack(t *testing.T, name string, data []byte, b *budget) (string, error) {
	t.Helper()
	src := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(src, data, 0o600); err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	if b == nil {
		b = &budget{left: maxUnpacked}
	}
	return dest, extractArchive(t.Context(), src, name, dest, b)
}

var goodEntries = []entry{
	{name: "./", dir: true},
	{name: "bin/", dir: true},
	{name: "bin/ollama", body: "#!/bin/sh\n", mode: 0o755},
	{name: "lib/ollama/cuda/libggml.so.1.0", body: "library"},
	{name: "lib/ollama/cuda/libggml.so.1", symlink: "libggml.so.1.0"},
	{name: "lib/ollama/libup.so", symlink: "cuda/../cuda/libggml.so.1"},
	{name: "LICENSE", body: "MIT", mode: 0o4777}, // setuid and world-write are dropped
}

func checkGood(t *testing.T, dest string, symlinks bool) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dest, "bin", "ollama"))
	if err != nil || string(b) != "#!/bin/sh\n" {
		t.Fatalf("bin/ollama = %q, %v", b, err)
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(filepath.Join(dest, "bin", "ollama"))
		if info.Mode().Perm() != 0o755 {
			t.Errorf("bin/ollama mode = %v, want 0755", info.Mode().Perm())
		}
		info, _ = os.Stat(filepath.Join(dest, "lib", "ollama", "cuda", "libggml.so.1.0"))
		if info.Mode().Perm() != 0o644 {
			t.Errorf("library mode = %v, want 0644", info.Mode().Perm())
		}
		info, _ = os.Stat(filepath.Join(dest, "LICENSE"))
		if info.Mode()&(os.ModeSetuid|0o022) != 0 {
			t.Errorf("LICENSE mode = %v: setuid or group/world write kept", info.Mode())
		}
	}
	if symlinks {
		b, err := os.ReadFile(filepath.Join(dest, "lib", "ollama", "libup.so"))
		if err != nil || string(b) != "library" {
			t.Fatalf("symlink chain = %q, %v", b, err)
		}
	}
}

func TestExtractFormats(t *testing.T) {
	for _, tc := range []struct {
		name string
		data func(*testing.T, []entry) []byte
	}{
		{"x.tar.zst", tarZstBytes},
		{"x.tgz", tgzBytes},
		{"x.zip", zipBytes},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dest, err := unpack(t, tc.name, tc.data(t, goodEntries), nil)
			if err != nil {
				t.Fatalf("extract: %v", err)
			}
			checkGood(t, dest, runtime.GOOS != "windows")
		})
	}
}

func TestExtractHardLink(t *testing.T) {
	dest, err := unpack(t, "x.tgz", tgzBytes(t, []entry{
		{name: "a", body: "data"},
		{name: "b", hardlink: "a"},
	}), nil)
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "b")); string(b) != "data" {
		t.Fatalf("hard link = %q", b)
	}
}

func TestExtractRefusesUnsafeEntries(t *testing.T) {
	cases := map[string][]entry{
		"parent dir":            {{name: "../evil", body: "x"}},
		"nested parent dir":     {{name: "a/../../evil", body: "x"}},
		"absolute":              {{name: "/tmp/evil", body: "x"}},
		"backslash":             {{name: `..\evil`, body: "x"}},
		"drive letter":          {{name: "C:evil", body: "x"}},
		"symlink out":           {{name: "link", symlink: "../outside"}},
		"symlink absolute":      {{name: "link", symlink: "/etc/passwd"}},
		"symlink deep out":      {{name: "a/b/link", symlink: "../../../x"}},
		"write through symlink": {{name: "sub/", dir: true}, {name: "link", symlink: "sub"}, {name: "link/file", body: "x"}},
		"file over symlink":     {{name: "f", body: "a"}, {name: "link", symlink: "f"}, {name: "link", body: "x"}},
		"hard link out":         {{name: "h", hardlink: "../outside"}},
		"hard link missing":     {{name: "h", hardlink: "nothing"}},
		// A chain of links: each target looks inside by name, but a/s
		// is root, so a/s/.. is root's parent.
		"link through link up": {{name: "a/", dir: true}, {name: "a/s", symlink: ".."}, {name: "t", symlink: "a/s/.."}},
		"link through link deep": {
			{name: "a/b/", dir: true}, {name: "a/b/s", symlink: "../.."}, {name: "a/t", symlink: "b/s/../outside"},
		},
		"link through link down": {{name: "d/", dir: true}, {name: "a/", dir: true}, {name: "a/s", symlink: "../d"}, {name: "t", symlink: "a/s/x"}},
	}
	for name, entries := range cases {
		t.Run(name, func(t *testing.T) {
			dest, err := unpack(t, "x.tgz", tgzBytes(t, entries), nil)
			if !errors.Is(err, ErrUnsafeArchive) {
				t.Fatalf("err = %v, want ErrUnsafeArchive", err)
			}
			for _, n := range []string{"evil", "outside"} {
				if _, err := os.Lstat(filepath.Join(filepath.Dir(dest), n)); err == nil {
					t.Fatalf("%s was written outside the folder", n)
				}
			}
		})
	}
}

func TestExtractZipRefusesUnsafeEntries(t *testing.T) {
	cases := map[string][]entry{
		"parent dir":  {{name: "../evil", body: "x"}},
		"absolute":    {{name: "/evil", body: "x"}},
		"symlink out": {{name: "link", symlink: "../../x"}},
	}
	if runtime.GOOS != "windows" { // links need extra rights there
		cases["link through link up"] = []entry{{name: "a/", dir: true}, {name: "a/s", symlink: ".."}, {name: "t", symlink: "a/s/.."}}
	}
	for name, entries := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := unpack(t, "x.zip", zipBytes(t, entries), nil); !errors.Is(err, ErrUnsafeArchive) {
				t.Fatalf("err = %v, want ErrUnsafeArchive", err)
			}
		})
	}
}

func TestExtractSizeCap(t *testing.T) {
	big := strings.Repeat("x", 10_000)
	entries := []entry{{name: "a", body: big}, {name: "b", body: big}}
	for _, name := range []string{"x.tgz", "x.zip", "x.tar.zst"} {
		var data []byte
		switch name {
		case "x.tgz":
			data = tgzBytes(t, entries)
		case "x.zip":
			data = zipBytes(t, entries)
		default:
			data = tarZstBytes(t, entries)
		}
		if _, err := unpack(t, name, data, &budget{left: 15_000}); !errors.Is(err, ErrArchiveTooLarge) {
			t.Errorf("%s: err = %v, want ErrArchiveTooLarge", name, err)
		}
		if _, err := unpack(t, name, data, &budget{left: 20_000}); err != nil {
			t.Errorf("%s at exactly the cap: %v", name, err)
		}
	}
}

func TestExtractReplacesFileFromSecondArchive(t *testing.T) {
	dest := t.TempDir()
	b := &budget{left: maxUnpacked}
	for i, body := range []string{"first", "second"} {
		src := filepath.Join(t.TempDir(), "x.tgz")
		if err := os.WriteFile(src, tgzBytes(t, []entry{{name: "lib/a", body: body}}), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := extractArchive(t.Context(), src, "x.tgz", dest, b); err != nil {
			t.Fatalf("archive %d: %v", i, err)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "lib", "a")); string(got) != "second" {
		t.Fatalf("lib/a = %q", got)
	}
}

func TestExtractCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	src := filepath.Join(t.TempDir(), "x.tgz")
	if err := os.WriteFile(src, tgzBytes(t, goodEntries), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := extractArchive(ctx, src, "x.tgz", t.TempDir(), &budget{left: maxUnpacked}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestExtractCorruptArchive(t *testing.T) {
	for _, name := range []string{"x.tgz", "x.zip", "x.tar.zst"} {
		if _, err := unpack(t, name, []byte("not an archive at all"), nil); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if _, err := unpack(t, "x.rar", []byte("x"), nil); err == nil {
		t.Error("unknown type: want an error")
	}
}

func TestLocalName(t *testing.T) {
	for _, ok := range []string{"a", "a/b", "./a/b", "a/b/", "lib/ollama/cuda_v13/libcublas.so.13"} {
		if _, err := localName(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"", ".", "..", "../a", "a/../../b", "/a", `a\b`, "c:/a", "a//b", "a/./b", "a\x00b"} {
		if _, err := localName(bad); err == nil {
			t.Errorf("%q allowed", bad)
		}
	}
}

// TestCheckLinksCatchesLaterLinks: a link whose target goes through a name
// that becomes a link only later passes the check made as it is created;
// checkLinks, run once everything is unpacked, refuses it.
func TestCheckLinksCatchesLaterLinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need extra rights on Windows")
	}
	for name, entries := range map[string][]entry{
		// t is checked while a/q does not exist yet; a/q -> .. is root.
		"made later": {{name: "a/", dir: true}, {name: "t", symlink: "a/q/../.."}, {name: "a/q", symlink: ".."}},
		"dangling":   {{name: "t", symlink: "nothing/here"}},
	} {
		t.Run(name, func(t *testing.T) {
			dest, err := unpack(t, "x.tgz", tgzBytes(t, entries), nil)
			if err != nil {
				t.Fatalf("extract: %v", err)
			}
			if err := checkLinks(dest); !errors.Is(err, ErrUnsafeArchive) {
				t.Fatalf("checkLinks = %v, want ErrUnsafeArchive", err)
			}
		})
	}
	dest, err := unpack(t, "x.tgz", tgzBytes(t, goodEntries), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := checkLinks(dest); err != nil {
		t.Fatalf("checkLinks on a good release = %v", err)
	}
}

// TestInstallRefusesLinkChain: Install runs checkLinks and keeps nothing
// of a release whose links resolve outside its folder.
func TestInstallRefusesLinkChain(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need extra rights on Windows")
	}
	bin, err := os.ReadFile(fakeBinary)
	if err != nil {
		t.Fatal(err)
	}
	data := tgzBytes(t, []entry{
		{name: binaryRel(runtime.GOOS), body: string(bin), mode: 0o755},
		{name: "a/", dir: true},
		{name: "t", symlink: "a/q/../.."},
		{name: "a/q", symlink: ".."},
	})
	a := assetOf("ollama-test.tgz", data)
	srv, dl := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(data) }))
	m := testManager(t, dl, srv.URL+"/", []Asset{a})
	if err := m.Install(t.Context(), InstallOptions{}, nil); !errors.Is(err, ErrUnsafeArchive) {
		t.Fatalf("install = %v, want ErrUnsafeArchive", err)
	}
	if ok, _ := m.Installed(); ok {
		t.Fatal("the release was installed")
	}
	if _, err := os.Lstat(m.installDir()); err == nil {
		t.Fatal("the release folder was kept")
	}
}
