//go:build linux

package ollama

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

// pidfdOpen is unix.PidfdOpen. Tests replace it to act as a kernel
// without pidfds.
var pidfdOpen = unix.PidfdOpen

// exeInfo is the program the process pid runs. /proc/<pid>/exe is a link
// to it, which stat follows even when the file has been replaced.
func exeInfo(pid int) (os.FileInfo, bool) {
	info, err := os.Stat(filepath.Join("/proc", strconv.Itoa(pid), "exe"))
	return info, err == nil
}

// exePath is the path of the program the process pid runs.
func exePath(pid int) (string, bool) {
	p, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "exe"))
	return p, err == nil && filepath.IsAbs(p)
}

// groupMembers lists the processes in process group pgid, from /proc.
func groupMembers(pgid int) []int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var out []int
	for _, e := range entries {
		p, err := strconv.Atoi(e.Name())
		if err != nil || p <= 1 {
			continue
		}
		if pg, err := unix.Getpgid(p); err == nil && pg == pgid {
			out = append(out, p)
		}
	}
	return out
}

// pidfdProc is a process held by a pidfd: while the process lives, its
// pid can't be given to another, and once it exits the pidfd signals
// nothing.
type pidfdProc struct {
	pid, fd int
}

// openChecked opens a pidfd for pid and checks, through /proc, that the
// process runs the copy's program (and, for a member, is still in the
// group pgid). The check is about the pidfd's process: the pidfd is
// opened first, and the process is confirmed still alive after the check,
// so its pid was not reused in between.
func openChecked(pid, pgid int, bin, dir string) (pidfdProc, error) {
	fd, err := pidfdOpen(pid, 0)
	if err != nil {
		return pidfdProc{}, err
	}
	p := pidfdProc{pid: pid, fd: fd}
	ok := runsPrivate(pid, bin, dir, pid == pgid)
	if ok && pid != pgid {
		pg, err := unix.Getpgid(pid)
		ok = err == nil && pg == pgid
	}
	if !ok || !p.alive() {
		p.close()
		return pidfdProc{}, errors.New("not the private copy")
	}
	return p, nil
}

func (p pidfdProc) signal(sig unix.Signal) error { return unix.PidfdSendSignal(p.fd, sig, nil, 0) }
func (p pidfdProc) alive() bool                  { return p.signal(0) == nil }
func (p pidfdProc) close()                       { _ = unix.Close(p.fd) }

// killStalePidfd is killStale through pidfds. It reports false, having
// done nothing, when the kernel has no pidfd_open, so the caller falls
// back to killStaleChecked.
func killStalePidfd(pid int, bin, dir string) bool {
	leader, err := openChecked(pid, pid, bin, dir)
	if errors.Is(err, unix.ENOSYS) {
		return false
	}
	if err != nil {
		return true // gone, or not the copy: nothing to stop
	}
	targets := []pidfdProc{leader}
	defer func() {
		for _, t := range targets {
			t.close()
		}
	}()
	if leadsOwnGroup(pid) {
		for _, m := range groupMembers(pid) {
			if m == pid || !staleCandidate(m) {
				continue
			}
			if t, err := openChecked(m, pid, bin, dir); err == nil {
				targets = append(targets, t)
			}
		}
	}
	for _, t := range targets {
		_ = t.signal(unix.SIGTERM)
	}
	alive := func() []pidfdProc {
		var out []pidfdProc
		for _, t := range targets {
			if t.alive() {
				out = append(out, t)
			}
		}
		return out
	}
	deadline := time.Now().Add(staleGrace)
	for time.Now().Before(deadline) && len(alive()) > 0 {
		time.Sleep(50 * time.Millisecond)
	}
	for _, t := range alive() {
		// The pidfd still holds the same process; check its program again
		// in case it ran another since.
		if runsPrivate(t.pid, bin, dir, t.pid == pid) && t.alive() {
			_ = t.signal(unix.SIGKILL)
		}
	}
	return true
}
