//go:build windows

package ollama

import (
	"testing"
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
