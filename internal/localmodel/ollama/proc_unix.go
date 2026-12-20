//go:build !windows

package ollama

import (
	"os"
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

// ownProcess reports whether pid is Zelverra itself or its process group.
func ownProcess(pid int) bool {
	return pid == os.Getpid() || pid == syscall.Getpgrp()
}

// killStale stops pid, a copy left over from an earlier run, and its
// runners, but only when pid runs bin, the copy's own program. The runners
// are in the copy's process group, which it leads (spawn starts it with
// Setpgid), so the group is signalled only when pid leads its own group,
// not Zelverra's; otherwise only pid is.
func killStale(pid int, bin string) {
	if !staleCandidate(pid) || !runsBinary(pid, bin) {
		return
	}
	target := pid
	if pg, err := syscall.Getpgid(pid); err == nil && pg == pid && pg != syscall.Getpgrp() {
		target = -pid
	}
	_ = syscall.Kill(target, syscall.SIGTERM)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if syscall.Kill(pid, 0) != nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	if runsBinary(pid, bin) { // still the copy, not a program that took its pid
		_ = syscall.Kill(target, syscall.SIGKILL)
	}
}
