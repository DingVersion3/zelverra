//go:build linux

package ollama

import (
	"os"
	"path/filepath"
	"strconv"
)

// runsBinary reports whether the process pid runs the program bin. Linux
// names a process's program in /proc/<pid>/exe; comparing the files
// themselves, not their paths, sees through links.
func runsBinary(pid int, bin string) bool {
	exe, err := os.Stat(filepath.Join("/proc", strconv.Itoa(pid), "exe"))
	if err != nil {
		return false
	}
	want, err := os.Stat(bin)
	return err == nil && os.SameFile(exe, want)
}
