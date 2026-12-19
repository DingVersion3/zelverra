//go:build windows

package ollama

import "golang.org/x/sys/windows"

var errDiskFullForTest = windows.ERROR_DISK_FULL
