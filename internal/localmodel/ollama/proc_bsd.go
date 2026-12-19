//go:build !windows && !linux

package ollama

import "syscall"

// sysProcAttr puts the program in its own process group. macOS cannot tie
// a child's life to its parent; a copy left by a crash is stopped on the
// next Start (see stopStale).
func sysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}
