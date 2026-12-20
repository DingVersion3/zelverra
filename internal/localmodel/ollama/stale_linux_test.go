//go:build linux

package ollama

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// staleGroup starts a stale copy leading its own process group, with
// three more processes in that group: a runner (a program in the copy's
// install folder), a second copy of the program, and an unrelated program
// that joined the group. It returns a channel per process that closes
// when the process exits.
func staleGroup(t *testing.T, m *Manager) (leader int, copyDone, runnerDone, twinDone, otherDone chan struct{}) {
	t.Helper()
	start := func(name string, args []string, pgid int) (*exec.Cmd, chan struct{}) {
		cmd := exec.Command(name, args...)
		if name == m.binary() {
			port, err := freePort()
			if err != nil {
				t.Fatal(err)
			}
			cmd.Env = []string{"OLLAMA_HOST=127.0.0.1:" + strconv.Itoa(port)}
		}
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: pgid}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		t.Cleanup(func() { _ = cmd.Process.Kill() })
		return cmd, done
	}
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep program")
	}
	// The runner: a copy of sleep inside the install folder.
	runnerBin := filepath.Join(m.installDir(), "lib", "ollama", "runner")
	copyFileForTest(t, sleep, runnerBin)

	cp, copyDone := start(m.binary(), []string{"serve"}, 0)
	leader = cp.Process.Pid
	_, runnerDone = start(runnerBin, []string{"30"}, leader)
	_, twinDone = start(m.binary(), []string{"serve"}, leader)
	_, otherDone = start(sleep, []string{"30"}, leader)
	// Wait until every process has its program (exec has happened).
	time.Sleep(200 * time.Millisecond)
	return leader, copyDone, runnerDone, twinDone, otherDone
}

func copyFileForTest(t *testing.T, src, dst string) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

func wantExit(t *testing.T, what string, done chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Errorf("%s still running", what)
	}
}

func wantRunning(t *testing.T, what string, done chan struct{}) {
	t.Helper()
	select {
	case <-done:
		t.Errorf("%s was stopped: it is in the copy's group but runs another program", what)
	default:
	}
}

// TestKillStaleSignalsOnlyTheCopysGroupMembers: killStale stops the stale
// copy and the members of its group that run its program or a file in
// its install folder, and leaves alone a member running anything else.
// It runs with pidfds and, as on a kernel before 5.3, without them.
func TestKillStaleSignalsOnlyTheCopysGroupMembers(t *testing.T) {
	for _, pidfds := range []bool{true, false} {
		t.Run("pidfds="+strconv.FormatBool(pidfds), func(t *testing.T) {
			if !pidfds {
				old := pidfdOpen
				pidfdOpen = func(int, int) (int, error) { return -1, unix.ENOSYS }
				t.Cleanup(func() { pidfdOpen = old })
			} else if fd, err := unix.PidfdOpen(os.Getpid(), 0); err != nil {
				t.Skipf("no pidfds here: %v", err)
			} else {
				unix.Close(fd)
			}
			m := installedManager(t)
			leader, copyDone, runnerDone, twinDone, otherDone := staleGroup(t, m)
			killStale(leader, m.binary(), m.installDir())
			wantExit(t, "the stale copy", copyDone)
			wantExit(t, "its runner", runnerDone)
			wantExit(t, "a second copy in its group", twinDone)
			time.Sleep(staleGrace + 200*time.Millisecond) // past the SIGKILL round
			wantRunning(t, "an unrelated program", otherDone)
		})
	}
}

// TestOpenCheckedRefusesAnotherProgram: a pidfd is kept only for a
// process that runs the copy's program and is in the copy's group.
func TestOpenCheckedRefusesAnotherProgram(t *testing.T) {
	if fd, err := unix.PidfdOpen(os.Getpid(), 0); err != nil {
		t.Skipf("no pidfds here: %v", err)
	} else {
		unix.Close(fd)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// The test binary runs exe, but is not in a group led by pid 2.
	if p, err := openChecked(os.Getpid(), 2, exe, filepath.Dir(exe)); err == nil {
		p.close()
		t.Fatal("kept a process outside the copy's group")
	}
	// As a leader it runs exe, so the check passes.
	p, err := openChecked(os.Getpid(), os.Getpid(), exe, "")
	if err != nil {
		t.Fatalf("openChecked on a process running the program: %v", err)
	}
	p.close()
	if _, err := openChecked(os.Getpid(), os.Getpid(), filepath.Join(t.TempDir(), "x"), ""); err == nil {
		t.Fatal("kept a process running another program")
	}
}
