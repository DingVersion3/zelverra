//go:build !windows && !linux

package ollama

import "os"

// Zelverra ships for Windows and Linux only. Elsewhere it can't tell which
// program a process runs, so it says no: a stale copy is left running rather
// than risk stopping another program.

func killStalePidfd(int, string, string) bool { return false }
func exePath(int) (string, bool)              { return "", false }
func exeInfo(int) (os.FileInfo, bool)         { return nil, false }
func groupMembers(int) []int                  { return nil }
