//go:build localmodel_e2e && !windows

package e2e

import (
	"errors"
	"path/filepath"
	"syscall"
)

// longPath resolves symlinks in dir (macOS's /var is /private/var), so it
// matches the paths processes report.
func longPath(dir string) string {
	if p, err := filepath.EvalSymlinks(dir); err == nil {
		return p
	}
	return dir
}

// pidAlive reports whether a process with pid exists.
func pidAlive(pid int) (bool, error) {
	err := syscall.Kill(pid, 0)
	switch {
	case err == nil, errors.Is(err, syscall.EPERM):
		return true, nil
	case errors.Is(err, syscall.ESRCH):
		return false, nil
	}
	return false, err
}
