//go:build !linux

package ollama

// checkListener does nothing outside Linux. macOS and Windows have no
// /proc to match a listening socket to its process without extra system
// calls (Windows' GetExtendedTcpTable, macOS' private proc_pidinfo), so
// the private copy is trusted at its address on two grounds instead: it
// answered /api/version with the pinned version while still running
// (waitReady), and the exit watch takes its address out of use the moment
// it quits (Manager.OnExit), so a program that takes the port afterwards
// is never sent anything.
func checkListener(port, pid int) error { return nil }
