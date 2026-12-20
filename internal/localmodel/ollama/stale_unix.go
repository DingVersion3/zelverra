//go:build !windows

package ollama

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// staleGrace is how long a stale copy gets to quit after SIGTERM.
const staleGrace = time.Second

// killStale stops pid, a copy left over from an earlier run, and its
// runners, but only processes that run the copy's own program: pid must
// run bin, and each other member of the process group it leads must run
// bin or a file in dir, the copy's install folder. Every process is
// signalled on its own, never through kill(-pgid), so a process that
// joined the group running something else is left alone.
//
// On Linux each process is held by a pidfd (killStalePidfd), so a pid can't
// change hands between the check and the signal. Elsewhere, and on Linux
// kernels before 5.3, which have no pidfd_open, the program is checked
// again right before each signal (killStaleChecked).
func killStale(pid int, bin, dir string) {
	if !staleCandidate(pid) {
		return
	}
	if killStalePidfd(pid, bin, dir) {
		return
	}
	killStaleChecked(pid, bin, dir)
}

// leadsOwnGroup reports whether pid leads its own process group, one that
// is not Zelverra's.
func leadsOwnGroup(pid int) bool {
	pg, err := syscall.Getpgid(pid)
	return err == nil && pg == pid && pg != syscall.Getpgrp()
}

// runsPrivate reports whether pid runs bin, or (for a member of the
// copy's group, not its leader) a file in dir.
func runsPrivate(pid int, bin, dir string, leader bool) bool {
	if runsBinary(pid, bin) {
		return true
	}
	if leader {
		return false
	}
	exe, ok := exePath(pid)
	return ok && inFolder(exe, dir)
}

// inFolder reports whether path is inside dir, with links in dir resolved
// (the kernel names a process's program by its resolved path).
func inFolder(path, dir string) bool {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// runsBinary reports whether the process pid runs the program bin,
// comparing the files themselves, not their paths.
func runsBinary(pid int, bin string) bool {
	exe, ok := exeInfo(pid)
	if !ok {
		return false
	}
	want, err := os.Stat(bin)
	return err == nil && os.SameFile(exe, want)
}

// killStaleChecked is killStale without pidfds. It checks a process's
// program right before each signal it sends. The gap between that check
// and the signal is microseconds, and a wrong process is signalled only
// if, within it, the checked process exits and the system hands its pid
// to a new process of the same user (no other user's process can be
// signalled at all).
func killStaleChecked(pid int, bin, dir string) {
	if !runsPrivate(pid, bin, dir, true) {
		return
	}
	targets := []int{pid}
	if leadsOwnGroup(pid) {
		for _, p := range groupMembers(pid) {
			if p != pid && staleCandidate(p) {
				targets = append(targets, p)
			}
		}
	}
	signal := func(p int, sig syscall.Signal) {
		if staleCandidate(p) && runsPrivate(p, bin, dir, p == pid) {
			_ = syscall.Kill(p, sig)
		}
	}
	for _, p := range targets {
		signal(p, syscall.SIGTERM)
	}
	alive := func() []int {
		var out []int
		for _, p := range targets {
			if syscall.Kill(p, 0) == nil {
				out = append(out, p)
			}
		}
		return out
	}
	deadline := time.Now().Add(staleGrace)
	for time.Now().Before(deadline) && len(alive()) > 0 {
		time.Sleep(50 * time.Millisecond)
	}
	for _, p := range alive() {
		signal(p, syscall.SIGKILL)
	}
}
