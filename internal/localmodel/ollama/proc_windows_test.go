//go:build windows

package ollama

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procIsProcessInJob = windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob")

// TestStartRunsInsideJob: the program is created suspended, put in its Job
// Object and only then resumed, so it answers and is in the job.
func TestStartRunsInsideJob(t *testing.T) {
	if f := sysProcAttr().CreationFlags; f&windows.CREATE_SUSPENDED == 0 || f&windows.CREATE_NO_WINDOW == 0 {
		t.Fatalf("creation flags = %#x, want CREATE_SUSPENDED and CREATE_NO_WINDOW", f)
	}
	if !sysProcAttr().HideWindow {
		t.Fatal("HideWindow is off")
	}
	m := installedManager(t)
	addr, err := m.Start(t.Context())
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if v, err := ServerVersion(t.Context(), addr); err != nil || v != PinnedVersion {
		t.Fatalf("version = %q, %v: the program was not resumed", v, err)
	}
	m.mu.Lock()
	p := m.proc
	m.mu.Unlock()
	ph, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(p.cmd.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(ph)
	var in int32
	r, _, callErr := procIsProcessInJob.Call(uintptr(ph), uintptr(p.plat.j.h), uintptr(unsafe.Pointer(&in)))
	if r == 0 {
		t.Fatalf("IsProcessInJob: %v", callErr)
	}
	if in == 0 {
		t.Fatal("the program is not in its job object")
	}
}

// TestKillStaleChecksTheProgram: killStale stops a process that runs the
// copy's program, leaves alone one that runs another, and never touches
// Zelverra itself.
func TestKillStaleChecksTheProgram(t *testing.T) {
	m := installedManager(t)
	port, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(m.binary(), "serve")
	cmd.Env = []string{"OLLAMA_HOST=127.0.0.1:" + strconv.Itoa(port)}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })

	killStale(os.Getpid(), os.Args[0], "") // refused: Zelverra itself
	killStale(cmd.Process.Pid, filepath.Join(t.TempDir(), "not-ollama.exe"), "")
	select {
	case <-done:
		t.Fatal("killStale stopped a process whose program it could not confirm")
	case <-time.After(300 * time.Millisecond):
	}
	killStale(cmd.Process.Pid, m.binary(), m.installDir())
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("killStale left the copy's own program running")
	}
}
