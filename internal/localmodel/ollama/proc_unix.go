//go:build !windows

package ollama

import (
	"os/exec"
	"syscall"
	"time"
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

// killStale stops a copy left over from an earlier run, and its runners.
func killStale(pid int) {
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if syscall.Kill(pid, 0) != nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
}
