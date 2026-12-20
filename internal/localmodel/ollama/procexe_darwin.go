//go:build darwin

package ollama

import (
	"bytes"
	"os"

	"golang.org/x/sys/unix"
)

// runsBinary reports whether the process pid runs the program bin. macOS
// gives a process's program path in sysctl kern.procargs2: the argument
// count (4 bytes), then the path it was started from, NUL-terminated.
// Zelverra starts its copy by its absolute path, so that path is bin.
func runsBinary(pid int, bin string) bool {
	b, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil || len(b) < 5 {
		return false
	}
	path, _, ok := bytes.Cut(b[4:], []byte{0})
	if !ok || len(path) == 0 || path[0] != '/' {
		return false
	}
	exe, err := os.Stat(string(path))
	if err != nil {
		return false
	}
	want, err := os.Stat(bin)
	return err == nil && os.SameFile(exe, want)
}
