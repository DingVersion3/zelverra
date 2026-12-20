//go:build !windows && !linux

package ollama

import "syscall"

// sysProcAttr puts the program in its own process group. Zelverra ships for
// Windows and Linux only; this lets the package build elsewhere, where
// Assets reports ErrUnsupportedPlatform.
func sysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}
