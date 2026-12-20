//go:build windows

package ollama

import (
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// sysProcAttr starts the program without a console window, and suspended:
// afterStart puts it in its Job Object before it runs a single
// instruction, so it can never start a runner outside the job, and then
// resumes it.
func sysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_SUSPENDED}
}

// os/exec does not hand out the main thread's handle, so the process is
// resumed as a whole with NtResumeProcess.
var procNtResumeProcess = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess")

// resumeProcess resumes every thread of the suspended process h.
func resumeProcess(h windows.Handle) error {
	if err := procNtResumeProcess.Find(); err != nil {
		return fmt.Errorf("find NtResumeProcess: %w", err)
	}
	r, _, _ := procNtResumeProcess.Call(uintptr(h))
	if status := windows.NTStatus(r); status != windows.STATUS_SUCCESS {
		return fmt.Errorf("resume ollama: %w", status)
	}
	return nil
}

// platformProc holds the Job Object the program runs in. The job kills
// everything in it when its last handle closes, so the program and its
// runners die with Zelverra however Zelverra ends.
type platformProc struct{ j *job }

type job struct {
	mu     sync.Mutex
	h      windows.Handle
	closed bool
}

// afterStart puts the suspended program in a Job Object, then resumes it.
// On an error the program is still suspended; spawn kills it.
func afterStart(cmd *exec.Cmd) (platformProc, error) {
	h, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return platformProc{}, fmt.Errorf("create job object: %w", err)
	}
	j := &job{h: h}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(h, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		j.close()
		return platformProc{}, fmt.Errorf("set up job object: %w", err)
	}
	ph, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_SUSPEND_RESUME, false, uint32(cmd.Process.Pid))
	if err != nil {
		j.close()
		return platformProc{}, fmt.Errorf("open ollama process: %w", err)
	}
	defer windows.CloseHandle(ph)
	if err := windows.AssignProcessToJobObject(h, ph); err != nil {
		j.close()
		return platformProc{}, fmt.Errorf("add ollama to job object: %w", err)
	}
	if err := resumeProcess(ph); err != nil {
		// In the job now: kill ends it through the job.
		return platformProc{j: j}, err
	}
	return platformProc{j: j}, nil
}

// terminate ends the job at once: a program with no console cannot be
// sent Ctrl+Break, and Ollama keeps nothing that a hard stop loses.
func (p platformProc) terminate(cmd *exec.Cmd) { p.kill(cmd) }

func (p platformProc) kill(cmd *exec.Cmd) {
	if p.j != nil {
		p.j.mu.Lock()
		if !p.j.closed {
			_ = windows.TerminateJobObject(p.j.h, 1)
		}
		p.j.mu.Unlock()
	}
	_ = cmd.Process.Kill()
}

func (p platformProc) close() {
	if p.j != nil {
		p.j.close()
	}
}

func (j *job) close() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if !j.closed {
		_ = windows.CloseHandle(j.h)
		j.closed = true
	}
}

// ownProcess reports whether pid is Zelverra itself.
func ownProcess(pid int) bool { return pid == os.Getpid() }

// killStale stops pid, a copy left over from an earlier run, but only when
// it runs bin, the copy's own program. The check and the kill use one
// handle, so the pid can't change hands in between.
func killStale(pid int, bin, _ string) {
	if !staleCandidate(pid) {
		return
	}
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	if !imageIs(h, bin) {
		return
	}
	_ = windows.TerminateProcess(h, 1)
}

// imageIs reports whether the process h runs the program bin, comparing
// the files themselves, not their paths.
func imageIs(h windows.Handle, bin string) bool {
	buf := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil {
		return false
	}
	exe, err := os.Stat(windows.UTF16ToString(buf[:size]))
	if err != nil {
		return false
	}
	want, err := os.Stat(bin)
	return err == nil && os.SameFile(exe, want)
}
