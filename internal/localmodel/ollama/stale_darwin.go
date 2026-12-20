//go:build darwin

package ollama

import (
	"bytes"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// macOS has no pidfd: killStale checks each process's program right
// before signalling it (killStaleChecked).
func killStalePidfd(int, string, string) bool { return false }

// exePath is the path the process pid was started from. macOS gives it in
// sysctl kern.procargs2: the argument count (4 bytes), then that path,
// NUL-terminated. Zelverra starts its copy by its absolute path.
func exePath(pid int) (string, bool) {
	b, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil || len(b) < 5 {
		return "", false
	}
	path, _, ok := bytes.Cut(b[4:], []byte{0})
	if !ok || !filepath.IsAbs(string(path)) {
		return "", false
	}
	return string(path), true
}

// exeInfo is the program the process pid runs.
func exeInfo(pid int) (os.FileInfo, bool) {
	p, ok := exePath(pid)
	if !ok {
		return nil, false
	}
	info, err := os.Stat(p)
	return info, err == nil
}

// groupMembers lists the processes in process group pgid.
func groupMembers(pgid int) []int {
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", pgid)
	if err != nil {
		return nil
	}
	var out []int
	for _, p := range procs {
		out = append(out, int(p.Proc.P_pid))
	}
	return out
}
