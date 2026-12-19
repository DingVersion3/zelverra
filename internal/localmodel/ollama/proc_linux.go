//go:build linux

package ollama

import "syscall"

// sysProcAttr puts the program in its own process group and has Linux send
// it SIGTERM if Zelverra dies without stopping it. Linux sends that signal
// when the thread that started the child exits, so spawn starts it from a
// fresh goroutine, which never runs on a thread Go may end.
func sysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
}
