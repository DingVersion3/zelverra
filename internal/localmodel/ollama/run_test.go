package ollama

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestStartStop(t *testing.T) {
	m := installedManager(t)
	envOut := filepath.Join(t.TempDir(), "env")
	m.extraEnv = []string{"FAKE_ENV_OUT=" + envOut}
	t.Setenv("ZELVERRA_TEST_SECRET", "do-not-pass")
	t.Setenv("OLLAMA_ORIGINS", "*")
	t.Setenv("OLLAMA_MODELS", "/somewhere/else")

	addr, err := m.Start(t.Context())
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	host, port, _ := net.SplitHostPort(addr)
	if host != "127.0.0.1" || port == "11434" {
		t.Fatalf("addr = %s, want 127.0.0.1 and a private port", addr)
	}
	if v, err := ServerVersion(t.Context(), addr); err != nil || v != PinnedVersion {
		t.Fatalf("version = %q, %v", v, err)
	}
	if m.Addr() != addr || !m.Running() {
		t.Fatal("Addr/Running disagree with Start")
	}
	pid := m.PID()
	if pid <= 0 || pid != m.proc.cmd.Process.Pid {
		t.Fatalf("PID() = %d, want the server's pid", pid)
	}
	if m.ModelsDir() != filepath.Join(m.Dir(), "models") {
		t.Fatalf("ModelsDir() = %q", m.ModelsDir())
	}
	// Start again returns the same server.
	if again, err := m.Start(t.Context()); err != nil || again != addr {
		t.Fatalf("second start = %q, %v", again, err)
	}

	b, err := os.ReadFile(envOut)
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		k, v, _ := strings.Cut(line, "=")
		env[k] = v
	}
	want := map[string]string{
		"ARGS":              "serve",
		"OLLAMA_HOST":       addr,
		"OLLAMA_MODELS":     m.modelsDir(),
		"OLLAMA_KEEP_ALIVE": keepAlive,
		"OLLAMA_NO_CLOUD":   "1",
		"HOME":              m.homeDir(),
	}
	for k, v := range want {
		if env[k] != v {
			t.Errorf("%s = %q, want %q", k, env[k], v)
		}
	}
	for _, k := range []string{"ZELVERRA_TEST_SECRET", "OLLAMA_ORIGINS", "OLLAMA_NOPRUNE"} {
		if _, ok := env[k]; ok {
			t.Errorf("%s was passed to ollama", k)
		}
	}
	if !strings.HasPrefix(env["CWD"], m.installDir()) {
		t.Errorf("working folder = %q", env["CWD"])
	}

	began := time.Now()
	if err := m.Stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if time.Since(began) > time.Second {
		t.Errorf("a polite stop took %s", time.Since(began))
	}
	if m.Running() || m.Addr() != "" || m.PID() != 0 {
		t.Fatal("still running after Stop")
	}
	if _, err := ServerVersion(t.Context(), addr); err == nil {
		t.Fatal("server still answers after Stop")
	}
	if err := m.Stop(); err != nil {
		t.Fatalf("second stop: %v", err)
	}
	log, _ := os.ReadFile(m.LogPath())
	if !strings.Contains(string(log), "Listening on") {
		t.Fatalf("log = %q", log)
	}
	if _, err := os.Stat(m.pidFile()); !os.IsNotExist(err) {
		t.Fatal("pid file left after Stop")
	}
}

func TestStopIsBoundedWhenSIGTERMIsIgnored(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no SIGTERM; Stop ends the job object")
	}
	m := installedManager(t)
	m.extraEnv = []string{"FAKE_MODE=ignore-term"}
	addr, err := m.Start(t.Context())
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	began := time.Now()
	if err := m.Stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	took := time.Since(began)
	if took < m.stopGrace || took > 3*time.Second {
		t.Fatalf("stop took %s, want between the grace period and 3s", took)
	}
	if _, err := ServerVersion(t.Context(), addr); err == nil {
		t.Fatal("server still answers after a forced stop")
	}
}

func TestStartNotInstalled(t *testing.T) {
	m := testManager(t, nil, "", []Asset{{Name: "x.tar.zst"}})
	if _, err := m.Start(t.Context()); !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("err = %v, want ErrNotInstalled", err)
	}
}

func TestStartRetriesWhenProgramQuits(t *testing.T) {
	m := installedManager(t)
	m.extraEnv = []string{"FAKE_MODE=exit"}
	began := time.Now()
	_, err := m.Start(t.Context())
	if !errors.Is(err, errExitedEarly) {
		t.Fatalf("err = %v, want errExitedEarly", err)
	}
	if time.Since(began) > 5*time.Second {
		t.Fatalf("three failed starts took %s", time.Since(began))
	}
	log, _ := os.ReadFile(m.LogPath())
	if strings.Count(string(log), "address already in use") != startAttempts {
		t.Fatalf("want %d attempts in the log, got %q", startAttempts, log)
	}
}

func TestStartRefusesWrongVersion(t *testing.T) {
	m := installedManager(t)
	m.extraEnv = []string{"FAKE_VERSION=0.1.0"}
	if _, err := m.Start(t.Context()); err == nil || !strings.Contains(err.Error(), "not 0.40.24") {
		t.Fatalf("err = %v", err)
	}
	if m.Running() {
		t.Fatal("a wrong-version server was kept")
	}
}

func TestStartTimesOut(t *testing.T) {
	m := installedManager(t)
	m.extraEnv = []string{"FAKE_MODE=slow", "FAKE_DELAY=10s"}
	m.startTimeout = 300 * time.Millisecond
	began := time.Now()
	if _, err := m.Start(t.Context()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want a deadline error", err)
	}
	if time.Since(began) > 4*time.Second {
		t.Fatalf("timed-out start took %s", time.Since(began))
	}
}

func TestStopCancelsStart(t *testing.T) {
	m := installedManager(t)
	m.extraEnv = []string{"FAKE_MODE=slow", "FAKE_DELAY=10s"}
	errc := make(chan error, 1)
	go func() {
		_, err := m.Start(context.Background())
		errc <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		m.mu.Lock()
		starting := m.starting != nil
		m.mu.Unlock()
		if starting || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	began := time.Now()
	if err := m.Stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	select {
	case err := <-errc:
		if !errors.Is(err, errStopped) {
			t.Fatalf("Start err = %v, want errStopped", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Start kept waiting after Stop")
	}
	if took := time.Since(began); took > 3*time.Second {
		t.Fatalf("stop during start took %s", took)
	}
	if m.Running() {
		t.Fatal("running after Stop")
	}
}

func TestStartRefusedWhileRemoving(t *testing.T) {
	m := installedManager(t)
	if err := m.beginChange(true); err != nil {
		t.Fatal(err)
	}
	defer m.endChange()
	if _, err := m.Start(t.Context()); !errors.Is(err, ErrBusy) {
		t.Fatalf("err = %v, want ErrBusy", err)
	}
}

func TestInstallRefusedWhileRunning(t *testing.T) {
	m := installedManager(t)
	if _, err := m.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := m.Install(t.Context(), InstallOptions{}, nil); !errors.Is(err, ErrRunning) {
		t.Fatalf("err = %v, want ErrRunning", err)
	}
}

func TestStartStopsStaleCopy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the job object already kills a stale copy on Windows")
	}
	m := installedManager(t)
	// A copy left behind by a crashed run: started directly, its pid file
	// written as Start writes it.
	port, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	staleAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	cmd := exec.Command(m.binary(), "serve")
	cmd.Env = []string{"OLLAMA_HOST=" + staleAddr}
	cmd.SysProcAttr = sysProcAttr()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	if err := waitFor(func() bool { _, err := ServerVersion(t.Context(), staleAddr); return err == nil }); err != nil {
		t.Fatal("stale copy never answered")
	}
	line := strconv.Itoa(cmd.Process.Pid) + " " + staleAddr + "\n"
	if err := os.WriteFile(m.pidFile(), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Start(t.Context()); err != nil {
		t.Fatalf("start: %v", err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("stale copy still running")
	}
}

func TestStaleFileForAnotherProgramIsIgnored(t *testing.T) {
	m := installedManager(t)
	// The pid is ours (the test), but nothing answers at the address, so
	// stopStale must not signal it.
	line := strconv.Itoa(os.Getpid()) + " 127.0.0.1:1\n"
	if err := os.WriteFile(m.pidFile(), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	m.stopStale()
	if _, err := os.Stat(m.pidFile()); !os.IsNotExist(err) {
		t.Fatal("stale pid file kept")
	}
}

func TestFreePort(t *testing.T) {
	for range 5 {
		p, err := freePort()
		if err != nil {
			t.Fatal(err)
		}
		if p <= 0 || p > 65535 {
			t.Fatalf("port %d", p)
		}
		l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p)))
		if err != nil {
			t.Fatalf("port %d is not free: %v", p, err)
		}
		l.Close()
	}
}

func TestCappedLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "serve.log")
	l, err := openCappedLog(path, 100)
	if err != nil {
		t.Fatal(err)
	}
	for range 30 {
		if n, err := l.Write([]byte("0123456789")); n != 10 || err != nil {
			t.Fatalf("write = %d, %v", n, err)
		}
	}
	// A write bigger than the cap keeps only its end.
	if n, _ := l.Write([]byte(strings.Repeat("a", 150) + "END")); n != 153 {
		t.Fatalf("big write = %d", n)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path, path + ".1"} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Size() > 100 {
			t.Errorf("%s is %d bytes, over the cap", filepath.Base(p), info.Size())
		}
	}
	b, _ := os.ReadFile(path)
	if !strings.HasSuffix(string(b), "END") {
		t.Errorf("log = %q", b)
	}
	// Writes after Close are dropped, not errors.
	if n, err := l.Write([]byte("x")); n != 1 || err != nil {
		t.Fatalf("write after close = %d, %v", n, err)
	}
}

func waitFor(cond func() bool) error {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return errors.New("timed out")
}

// TestStartPrefersPort: Start uses the preferred port when it is free and
// another one when it is taken; 11434 is never preferred.
func TestStartPrefersPort(t *testing.T) {
	m := installedManager(t)
	want, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	m.PreferPort(want)
	addr, err := m.Start(t.Context())
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, port, _ := net.SplitHostPort(addr); port != strconv.Itoa(want) {
		t.Fatalf("addr = %s, want port %d", addr, want)
	}
	if err := m.Stop(); err != nil {
		t.Fatal(err)
	}

	// Taken by another program: Start picks another port.
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(want)))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	addr, err = m.Start(t.Context())
	if err != nil {
		t.Fatalf("start with the port taken: %v", err)
	}
	if _, port, _ := net.SplitHostPort(addr); port == strconv.Itoa(want) || port == "11434" {
		t.Fatalf("addr = %s with port %d taken", addr, want)
	}

	for _, bad := range []int{11434, 80, -1, 70000} {
		m.PreferPort(bad)
		if got := m.preferredPort(); got != 0 {
			t.Errorf("PreferPort(%d) kept %d", bad, got)
		}
	}
}

// TestStartContextLength: the program gets OLLAMA_CONTEXT_LENGTH=8192 by
// default, SetContextLength changes it, and 0 leaves it out.
func TestStartContextLength(t *testing.T) {
	m := installedManager(t)
	envOut := filepath.Join(t.TempDir(), "env")
	m.extraEnv = []string{"FAKE_ENV_OUT=" + envOut}
	readEnv := func() string {
		t.Helper()
		b, err := os.ReadFile(envOut)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for _, tc := range []struct {
		set  int // -1: leave the default
		want string
	}{
		{-1, "\nOLLAMA_CONTEXT_LENGTH=8192\n"},
		{16384, "\nOLLAMA_CONTEXT_LENGTH=16384\n"},
		{0, ""},
	} {
		if tc.set >= 0 {
			m.SetContextLength(tc.set)
		}
		if _, err := m.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		env := readEnv()
		if tc.want == "" && strings.Contains(env, "OLLAMA_CONTEXT_LENGTH") {
			t.Errorf("context length passed when set to 0: %q", env)
		}
		if tc.want != "" && !strings.Contains(env, tc.want) {
			t.Errorf("set %d: env = %q, want %q", tc.set, env, tc.want)
		}
		if err := m.Stop(); err != nil {
			t.Fatal(err)
		}
	}
}

// TestOnExitReportsCrash: a copy that dies without Stop is reported once,
// and its address is no longer handed out; a Stop is not reported.
func TestOnExitReportsCrash(t *testing.T) {
	m := installedManager(t)
	exits := make(chan struct{}, 4)
	m.OnExit(func() { exits <- struct{}{} })
	if _, err := m.Start(t.Context()); err != nil {
		t.Fatalf("start: %v", err)
	}
	m.mu.Lock()
	p := m.proc
	m.mu.Unlock()
	if err := p.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-exits:
	case <-time.After(5 * time.Second):
		t.Fatal("the crash was not reported")
	}
	if m.Addr() != "" || m.Running() {
		t.Fatal("a dead copy still has an address")
	}

	if _, err := m.Start(t.Context()); err != nil {
		t.Fatalf("start again: %v", err)
	}
	if err := m.Stop(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-exits:
		t.Fatal("a Stop was reported as a crash")
	case <-time.After(300 * time.Millisecond):
	}
}

// TestStartRefusesPortSquatter: another program (this test) listens on
// the copy's port and answers as the pinned Ollama before the copy can.
// On Linux, Start sees the socket is not the copy's and refuses it.
func TestStartRefusesPortSquatter(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the socket owner check needs /proc")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"version":"` + PinnedVersion + `"}`))
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })

	m := installedManager(t)
	m.extraEnv = []string{"FAKE_MODE=no-listen"}
	m.forcePort = l.Addr().(*net.TCPAddr).Port
	if _, err := m.Start(t.Context()); !errors.Is(err, errNotOwner) {
		t.Fatalf("start = %v, want errNotOwner", err)
	}
	if m.Running() || m.Addr() != "" {
		t.Fatal("Start kept a copy whose port another program holds")
	}
}

func TestCheckListener(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the socket owner check needs /proc")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	if err := checkListener(port, os.Getpid()); err != nil {
		t.Fatalf("our own listener: %v", err)
	}
	// Another process (a different pid) does not hold it.
	other := exec.Command("sleep", "5")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Process.Kill(); _ = other.Wait() }()
	if err := checkListener(port, other.Process.Pid); !errors.Is(err, errNotOwner) {
		t.Fatalf("someone else's listener = %v, want errNotOwner", err)
	}
	l.Close()
	if err := checkListener(port, os.Getpid()); !errors.Is(err, errNotOwner) {
		t.Fatalf("no listener = %v, want errNotOwner", err)
	}
}
