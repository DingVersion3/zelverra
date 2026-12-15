package paths

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestDataDirTightensExistingFolder(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("sets the config folder through XDG_CONFIG_HOME, which only Linux reads")
	}
	base := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", base)
	old := filepath.Join(base, appDirName)
	if err := os.Mkdir(old, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(old, 0o755); err != nil {
		t.Fatal(err)
	}

	dir, err := DataDir()
	if err != nil {
		t.Fatalf("DataDir: %v", err)
	}
	if dir != old {
		t.Fatalf("DataDir = %q, want %q", dir, old)
	}
	assertMode(t, dir, 0o700)
}

func TestMakePrivateDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no POSIX file modes")
	}
	base := t.TempDir()
	existing := filepath.Join(base, "existing")
	if err := os.Mkdir(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	fresh := filepath.Join(base, "fresh", "nested")

	for _, dir := range []string{existing, fresh} {
		if err := makePrivateDir(dir); err != nil {
			t.Fatalf("makePrivateDir(%s): %v", dir, err)
		}
		assertMode(t, dir, 0o700)
	}
}

func assertMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("%s mode = %o, want %o", path, got, want)
	}
}
