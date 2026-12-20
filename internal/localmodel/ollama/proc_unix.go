//go:build !windows

package ollama

import (
	"os"
	"os/exec"
	"syscall"
)

// platformProc needs nothing on Unix: the program leads its own process
// group, so signals reach the runners it starts too.
type platformProc struct{}

func afterStart(*exec.Cmd) (platformProc, error) { return platformProc{}, nil }

// terminate asks the server to quit; it stops its runners itself.
func (platformProc) terminate(cmd *exec.Cmd) {
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
}

// kill kills the server and everything in its process group.
func (platformProc) kill(cmd *exec.Cmd) {
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	_ = cmd.Process.Kill()
}

func (platformProc) close() {}

// ownProcess reports whether pid is Zelverra itself or its process group.
func ownProcess(pid int) bool {
	return pid == os.Getpid() || pid == syscall.Getpgrp()
}
