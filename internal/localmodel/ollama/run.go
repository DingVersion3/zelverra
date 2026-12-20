package ollama

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	// errExitedEarly means the program quit before it answered, most
	// likely because another program took its port first.
	errExitedEarly = errors.New("ollama quit while starting")
	// errStopped cancels a Start that Stop interrupted.
	errStopped = errors.New("ollama was stopped while starting")
	// errNotOwner means another program, not the private copy, holds the
	// port the copy was started on (checked on Linux only).
	errNotOwner = errors.New("another program is listening on ollama's port")
	// ErrStopTimeout means the program did not quit within Stop's limit.
	ErrStopTimeout = errors.New("ollama did not stop in time")
)

const (
	startAttempts = 3
	// keepAlive is how long a model stays loaded after its last use.
	keepAlive = "10m"
	// killWait is how long Stop waits after a forced kill.
	killWait = 700 * time.Millisecond
	// logCap caps serve.log; one older copy, serve.log.1, is kept.
	logCap = 4 << 20
)

// process is one running `ollama serve`.
type process struct {
	cmd     *exec.Cmd
	addr    string
	done    chan struct{}
	waitErr error
	plat    platformProc
	log     *cappedLog
}

func (p *process) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

// Start runs the private copy and returns its address, "127.0.0.1:<port>",
// once it answers. If it is already running, Start returns its address.
// ctx bounds only the wait for it to answer; the program keeps running
// until Stop, and dies with Zelverra if Zelverra quits without stopping it.
// A Stop while Start waits cancels the start.
func (m *Manager) Start(ctx context.Context) (string, error) {
	m.startMu.Lock()
	defer m.startMu.Unlock()
	m.mu.Lock()
	if m.changing {
		m.mu.Unlock()
		return "", ErrBusy
	}
	if m.proc != nil && !m.proc.exited() {
		addr := m.proc.addr
		m.mu.Unlock()
		return addr, nil
	}
	m.proc = nil
	ctx, cancel := context.WithCancelCause(ctx)
	m.cancelStart = cancel
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.cancelStart = nil
		m.mu.Unlock()
		cancel(nil)
	}()

	ok, err := m.Installed()
	if err != nil {
		return "", err
	}
	if !ok {
		return "", ErrNotInstalled
	}
	m.stopStale()
	for _, dir := range []string{m.modelsDir(), m.homeDir()} {
		if err := makePrivateDir(dir); err != nil {
			return "", err
		}
	}
	var lastErr error
	for i := range startAttempts {
		port := 0
		if i == 0 {
			port = m.preferredPort()
		}
		if m.forcePort != 0 {
			port = m.forcePort
		}
		if port == 0 {
			if port, err = freePort(); err != nil {
				return "", err
			}
		}
		addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
		p, err := m.spawn(addr)
		if err != nil {
			return "", err
		}
		m.mu.Lock()
		m.starting = p
		m.mu.Unlock()
		err = m.waitReady(ctx, p)
		if err == nil {
			// Whatever answered must be this program, not another one
			// that took the port first (Linux; see checkListener).
			err = checkListener(port, p.cmd.Process.Pid)
		}
		m.mu.Lock()
		m.starting = nil
		if err == nil && p.exited() {
			err = errExitedEarly
		}
		if err == nil && ctx.Err() == nil {
			// Set under mu with p still running, so the exit watch in
			// spawn sees it as the running copy and reports its exit.
			m.proc = p
			m.writePIDFile(p)
			m.mu.Unlock()
			return addr, nil
		}
		m.mu.Unlock()
		_ = p.stop(m.stopGrace)
		if ctx.Err() != nil {
			return "", fmt.Errorf("start private ollama: %w", context.Cause(ctx))
		}
		lastErr = err
		if !errors.Is(err, errExitedEarly) && !errors.Is(err, errNotOwner) {
			break
		}
	}
	return "", fmt.Errorf("start private ollama: %w", lastErr)
}

// PreferPort makes the next Start try port first, when it is free, before
// asking the system for one: the app passes the port of its last run, so
// the AI slot's address usually stays the same. 0 means no preference.
// Ollama's own default port, 11434, is never used: it belongs to a user's
// own Ollama.
func (m *Manager) PreferPort(port int) {
	if port < 1024 || port > 65535 || port == defaultPort {
		port = 0
	}
	m.mu.Lock()
	m.preferPort = port
	m.mu.Unlock()
}

// SetContextLength sets the context window, in tokens, the private copy
// loads models with (OLLAMA_CONTEXT_LENGTH; DefaultContextLength unless
// set). It applies from the next Start; 0 leaves Ollama's own default.
func (m *Manager) SetContextLength(tokens int) {
	m.mu.Lock()
	m.contextLen = max(tokens, 0)
	m.mu.Unlock()
}

// defaultPort is the port of DefaultAddr.
const defaultPort = 11434

// preferredPort returns the preferred port if it is free now, or 0.
func (m *Manager) preferredPort() int {
	m.mu.Lock()
	port := m.preferPort
	m.mu.Unlock()
	if port == 0 {
		return 0
	}
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return 0
	}
	l.Close()
	return port
}

// OnExit sets fn to be called, on a goroutine of its own, when the running
// private copy quits without Stop being called: it crashed or was killed.
// Its address is then no longer the copy's: another program could listen
// there. Addr returns "" from that moment.
func (m *Manager) OnExit(fn func()) {
	m.mu.Lock()
	m.onExit = fn
	m.mu.Unlock()
}

// Addr is the running private copy's address, or "" if it is not running.
func (m *Manager) Addr() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.proc == nil || m.proc.exited() {
		return ""
	}
	return m.proc.addr
}

// PID is the running private copy's process id, or 0 if it is not
// running. The models it loads run as its child processes.
func (m *Manager) PID() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.proc == nil || m.proc.exited() {
		return 0
	}
	return m.proc.cmd.Process.Pid
}

// Running reports whether the private copy is running.
func (m *Manager) Running() bool { return m.Addr() != "" }

// Stop stops the private copy: politely first, then by force. It returns
// within about three seconds, so it fits the app's quit path, and does
// nothing if the copy is not running.
func (m *Manager) Stop() error {
	m.mu.Lock()
	if m.cancelStart != nil {
		m.cancelStart(errStopped)
	}
	p := m.proc
	if p == nil {
		p = m.starting
	}
	m.proc, m.starting = nil, nil
	m.mu.Unlock()
	if p == nil {
		return nil
	}
	err := p.stop(m.stopGrace)
	_ = os.Remove(m.pidFile())
	return err
}

func (m *Manager) spawn(addr string) (*process, error) {
	log, err := openCappedLog(m.LogPath(), logCap)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(m.binary(), "serve")
	cmd.Dir = filepath.Dir(m.binary())
	cmd.Env = append(m.childEnv(addr), m.extraEnv...)
	cmd.Stdin = nil
	cmd.Stdout = log
	cmd.Stderr = log
	// Runners the server starts may hold its output open; don't let them
	// keep Wait from returning.
	cmd.WaitDelay = 500 * time.Millisecond
	cmd.SysProcAttr = sysProcAttr()
	// Start from a fresh goroutine: see sysProcAttr on Linux.
	started := make(chan error, 1)
	go func() { started <- cmd.Start() }()
	if err := <-started; err != nil {
		log.Close()
		return nil, fmt.Errorf("start private ollama: %w", err)
	}
	p := &process{cmd: cmd, addr: addr, done: make(chan struct{}), log: log}
	plat, err := afterStart(cmd)
	p.plat = plat
	go func() {
		p.waitErr = cmd.Wait()
		p.plat.close()
		p.log.Close()
		close(p.done)
		// The exit watch: Stop clears m.proc before it stops the program,
		// so m.proc still being p means nobody asked it to quit.
		m.mu.Lock()
		unexpected, fn := m.proc == p, m.onExit
		m.mu.Unlock()
		if unexpected && fn != nil {
			fn()
		}
	}()
	if err != nil {
		_ = p.stop(0)
		return nil, fmt.Errorf("start private ollama: %w", err)
	}
	return p, nil
}

// waitReady polls /api/version until the server answers with the pinned
// version, it quits, ctx ends, or startTimeout passes.
func (m *Manager) waitReady(ctx context.Context, p *process) error {
	ctx, cancel := context.WithTimeout(ctx, m.startTimeout)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		if p.exited() {
			return errExitedEarly
		}
		rctx, rcancel := context.WithTimeout(ctx, time.Second)
		v, err := ServerVersion(rctx, p.addr)
		rcancel()
		if err == nil {
			if p.exited() {
				return errExitedEarly
			}
			if v != PinnedVersion {
				return fmt.Errorf("the server on %s is ollama %s, not %s", p.addr, v, PinnedVersion)
			}
			return nil
		}
		select {
		case <-ctx.Done():
			if p.exited() {
				return errExitedEarly
			}
			return fmt.Errorf("wait for private ollama: %w", ctx.Err())
		case <-p.done:
			return errExitedEarly
		case <-tick.C:
		}
	}
}

// stop asks the process to quit, waits up to grace, then kills it and its
// children. It returns within grace + killWait.
func (p *process) stop(grace time.Duration) error {
	if p.exited() {
		return nil
	}
	if grace > 0 {
		p.plat.terminate(p.cmd)
		select {
		case <-p.done:
			return nil
		case <-time.After(grace):
		}
	}
	p.plat.kill(p.cmd)
	select {
	case <-p.done:
		return nil
	case <-time.After(killWait):
		return ErrStopTimeout
	}
}

// childEnv is the program's whole environment: just enough to run and
// find the graphics card, and nothing from the user's own Ollama setup
// (no OLLAMA_* variables, and a home folder of its own).
func (m *Manager) childEnv(addr string) []string {
	env := []string{
		"OLLAMA_HOST=" + addr,
		"OLLAMA_MODELS=" + m.modelsDir(),
		"OLLAMA_KEEP_ALIVE=" + keepAlive,
		"OLLAMA_NO_CLOUD=1",
	}
	m.mu.Lock()
	ctxLen := m.contextLen
	m.mu.Unlock()
	if ctxLen > 0 {
		env = append(env, "OLLAMA_CONTEXT_LENGTH="+strconv.Itoa(ctxLen))
	}
	home := m.homeDir()
	if m.goos == "windows" {
		env = append(env,
			"USERPROFILE="+home,
			"HOME="+home,
			"APPDATA="+filepath.Join(home, "AppData", "Roaming"),
			"LOCALAPPDATA="+filepath.Join(home, "AppData", "Local"),
		)
	} else {
		env = append(env, "HOME="+home)
	}
	for _, k := range passEnv(m.goos) {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// passEnv lists the variables the program inherits: system paths, the
// temp folder, locale, and the settings that choose a graphics card. None
// hold personal data.
func passEnv(goos string) []string {
	gpu := []string{
		"CUDA_VISIBLE_DEVICES", "HIP_VISIBLE_DEVICES", "ROCR_VISIBLE_DEVICES",
		"GPU_DEVICE_ORDINAL", "HSA_OVERRIDE_GFX_VERSION", "GGML_VK_VISIBLE_DEVICES",
	}
	switch goos {
	case "windows":
		return append([]string{
			"PATH", "PATHEXT", "SystemRoot", "SystemDrive", "windir", "ComSpec",
			"TEMP", "TMP", "ProgramFiles", "ProgramFiles(x86)", "ProgramW6432",
			"CommonProgramFiles", "ProgramData", "NUMBER_OF_PROCESSORS",
			"PROCESSOR_ARCHITECTURE", "PROCESSOR_IDENTIFIER", "OS",
		}, gpu...)
	}
	// LD_LIBRARY_PATH is passed only because some systems point it at the
	// graphics driver; the program finds its own bundled libraries next to
	// itself (lib/ollama).
	return append([]string{"PATH", "TMPDIR", "LANG", "LD_LIBRARY_PATH"}, gpu...)
}

// freePort asks the system for a free port on 127.0.0.1. Another program
// could take it before Ollama binds it; Start then tries another.
func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("find a free port: %w", err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// The pid file names the running copy, so a copy left behind when
// Zelverra crashed is stopped on the next Start. Linux and Windows already
// tie the copy's life to Zelverra's (a parent-death signal, a Job Object);
// this is the safety net for a copy that outlives it anyway, such as one
// that does not finish quitting on Linux's SIGTERM.
func (m *Manager) pidFile() string { return filepath.Join(m.root, "serve.pid") }

func (m *Manager) writePIDFile(p *process) {
	line := strconv.Itoa(p.cmd.Process.Pid) + " " + p.addr + "\n"
	_ = os.WriteFile(m.pidFile(), []byte(line), 0o600)
}

// stopStale stops a copy an earlier run of Zelverra left running. The pid
// file can be stale or tampered with, so it acts only when all of these
// hold: the pid is not 1 (on Unix, kill(-1) signals every process the
// user owns), nor Zelverra itself or its process group; the pid file's
// address still answers as the pinned version; and the process runs this
// copy's own program (checked by killStale). An unrelated program that
// reused the pid is never signalled.
func (m *Manager) stopStale() {
	b, err := os.ReadFile(m.pidFile())
	if err != nil {
		return
	}
	defer os.Remove(m.pidFile())
	pidStr, addr, ok := strings.Cut(strings.TrimSpace(string(b)), " ")
	pid, err := strconv.Atoi(pidStr)
	if !ok || err != nil || !staleCandidate(pid) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if v, err := ServerVersion(ctx, addr); err != nil || v != PinnedVersion {
		return
	}
	stopStaleCopy(pid, m.binary(), m.installDir())
}

// stopStaleCopy is killStale. Tests replace it to see whether stopStale
// would signal a pid it must never signal, such as 1.
var stopStaleCopy = killStale

// staleCandidate reports whether a pid file's pid may name a stale copy:
// not 0, 1 or a negative pid (each a whole group of processes to kill on
// Unix), and not Zelverra itself or its process group.
func staleCandidate(pid int) bool {
	return pid > 1 && !ownProcess(pid)
}

// cappedLog writes the program's output to a file of at most capBytes,
// moving a full file to <path>.1. Write never fails: an error writing the
// log must not break the program's output pipe.
type cappedLog struct {
	mu       sync.Mutex
	path     string
	capBytes int64
	f        *os.File
	size     int64
}

func openCappedLog(path string, capBytes int64) (*cappedLog, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open ollama log: %w", err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("open ollama log: %w", err)
	}
	return &cappedLog{path: path, capBytes: capBytes, f: f, size: info.Size()}, nil
}

func (l *cappedLog) Write(p []byte) (int, error) {
	n := len(p)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return n, nil
	}
	if l.size+int64(len(p)) > l.capBytes {
		l.rotate()
	}
	if int64(len(p)) > l.capBytes {
		p = p[len(p)-int(l.capBytes):]
	}
	if l.f != nil {
		w, _ := l.f.Write(p)
		l.size += int64(w)
	}
	return n, nil
}

func (l *cappedLog) rotate() {
	l.f.Close()
	l.f = nil
	_ = os.Remove(l.path + ".1")
	_ = os.Rename(l.path, l.path+".1")
	f, err := os.OpenFile(l.path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return
	}
	l.f, l.size = f, 0
}

func (l *cappedLog) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}
