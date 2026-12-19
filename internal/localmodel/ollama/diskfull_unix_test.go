//go:build !windows

package ollama

import "syscall"

var errDiskFullForTest = syscall.ENOSPC
