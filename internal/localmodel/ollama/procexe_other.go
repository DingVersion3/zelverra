//go:build !windows && !linux && !darwin

package ollama

// runsBinary cannot tell which program a process runs on this system, so
// it says no: a stale copy is left running rather than risk stopping
// another program.
func runsBinary(int, string) bool { return false }
