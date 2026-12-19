//go:build localmodel_e2e

package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/DingVersion3/zelverra/internal/ai"
	"github.com/DingVersion3/zelverra/internal/db"
	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/extract"
	"github.com/DingVersion3/zelverra/internal/localmodel/hardware"
	"github.com/DingVersion3/zelverra/internal/localmodel/ollama"
	"github.com/DingVersion3/zelverra/internal/secrets"
)

// defaultModel is the smallest Qwen 3.5. The app's tiers use the 4B and
// 9B models; CI runners have no graphics card and little time, and the
// test checks the install, the run and the removal, not the model's skill.
const defaultModel = "qwen3.5:0.8b"

// modelAllowance is the disk space the model takes (about 1.0 GB for
// qwen3.5:0.8b), rounded up for a larger override and the model cache.
const modelAllowance = 4 * hardware.GiB

// TestLocalModel installs the private Ollama, runs extraction on a small
// model and removes it all again, timing each step.
func TestLocalModel(t *testing.T) {
	// Within go test's -timeout (CI gives 28 minutes), so a slow step
	// fails with a message and the cleanup still runs.
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()
	model := envOr("ZELVERRA_E2E_MODEL", defaultModel)
	steps := &timings{t: t}

	// Every folder the test makes sits under one parent, made before HOME
	// and the temp folder are replaced.
	parent, err := os.MkdirTemp(os.Getenv("ZELVERRA_E2E_DIR"), "zelverra-e2e-")
	if err != nil {
		t.Fatal(err)
	}
	parent = longPath(parent)
	t.Cleanup(func() { _ = os.RemoveAll(parent) })
	dataDir := mkdir(t, parent, "data")
	fakeHome := mkdir(t, parent, "home")
	fakeTmp := mkdir(t, parent, "tmp")
	realOllamaHome := ""
	if h, err := os.UserHomeDir(); err == nil {
		realOllamaHome = filepath.Join(h, ".ollama")
	}
	realHadOllama := exists(realOllamaHome)

	// The test process gets a home and temp folder of its own too, so
	// anything Zelverra's code or Ollama writes there shows up below.
	for _, k := range []string{"HOME", "USERPROFILE"} {
		t.Setenv(k, fakeHome)
	}
	t.Setenv("APPDATA", filepath.Join(fakeHome, "AppData", "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(fakeHome, "AppData", "Local"))
	for _, k := range []string{"XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME"} {
		t.Setenv(k, "")
	}
	for _, k := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(k, fakeTmp)
	}
	// The user's own Ollama settings must not reach the private copy.
	t.Setenv("OLLAMA_HOST", "127.0.0.1:11434")
	t.Setenv("OLLAMA_MODELS", filepath.Join(fakeHome, "wrong-models"))

	// 1. Hardware: facts about the computer only.
	var info hardware.Info
	steps.run("hardware check", func() {
		info, err = hardware.Detect(ctx, dataDir)
		if err != nil {
			t.Fatalf("detect hardware: %v", err)
		}
	})
	logHardware(t, info)

	assets, err := ollama.Assets(ollama.InstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	need := uint64(ollama.DiskNeeded(assets)) + modelAllowance + hardware.DiskHeadroomBytes
	if os.Getenv("ZELVERRA_E2E_DOWNLOAD_CACHE") != "" {
		need += uint64(assets[0].Size) // the cached copy
	}
	switch {
	case !info.DiskKnown:
		t.Logf("free disk space unknown; going ahead (needs about %s)", gb(need))
	case info.DiskFreeBytes < need:
		t.Fatalf("not enough free disk: %s free, the test needs about %s", gb(info.DiskFreeBytes), gb(need))
	}
	tier, shortfalls := hardware.Tier(info, hardware.NeedDiskBytes(uint64(assets[0].Size), 0))
	t.Logf("tier %s %v", tier, shortfalls)

	// 2. Install the pinned release.
	var opts []ollama.Option
	if dir := os.Getenv("ZELVERRA_E2E_DOWNLOAD_CACHE"); dir != "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			t.Fatal(err)
		}
		cached := exists(filepath.Join(abs, assets[0].Name))
		t.Logf("download cache %s (has %s: %v)", abs, assets[0].Name, cached)
		opts = append(opts, ollama.WithDownloadCache(abs))
	}
	m, err := ollama.New(dataDir, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Remove(context.Background()) })
	steps.run("install ollama "+ollama.PinnedVersion, func() {
		var last time.Time
		err := m.Install(ctx, ollama.InstallOptions{}, func(p ollama.Progress) {
			if time.Since(last) > 15*time.Second || p.Done == p.Total {
				last = time.Now()
				t.Logf("  %s %d/%d", p.Stage, p.Done, p.Total)
			}
		})
		if err != nil {
			t.Fatalf("install: %v", err)
		}
		if ok, err := m.Installed(); err != nil || !ok {
			t.Fatalf("Installed() = %v, %v", ok, err)
		}
	})

	// 3. Start it and check it is the pinned version on a private port.
	var addr string
	steps.run("start", func() {
		addr, err = m.Start(ctx)
		if err != nil {
			t.Fatalf("start: %v%s", err, logTail(m))
		}
	})
	if _, port, _ := net.SplitHostPort(addr); port == "11434" {
		t.Fatalf("the private copy took Ollama's usual port: %s", addr)
	}
	pid := m.PID()
	t.Logf("running at %s, pid %d", addr, pid)
	logStartup(t, m)
	if v, err := ollama.ServerVersion(ctx, addr); err != nil || v != ollama.PinnedVersion {
		t.Fatalf("ServerVersion = %q, %v; want %s", v, err, ollama.PinnedVersion)
	}

	// 4. Pull the model, seeded from the model cache when it has it.
	modelCache := os.Getenv("ZELVERRA_E2E_MODEL_CACHE")
	seeded := false
	if modelCache != "" && hasManifest(modelCache, model) {
		steps.run("copy model from cache", func() {
			if err := copyTree(modelCache, m.ModelsDir()); err != nil {
				t.Fatalf("seed models: %v", err)
			}
		})
		seeded = true
	}
	steps.run("pull "+model, func() {
		var last time.Time
		err := ollama.Pull(ctx, addr, model, func(done, total int64) {
			if time.Since(last) > 10*time.Second {
				last = time.Now()
				t.Logf("  pull %d/%d", done, total)
			}
		})
		if err != nil {
			t.Fatalf("pull: %v%s", err, logTail(m))
		}
	})
	if ok, err := ollama.Has(ctx, addr, model); err != nil || !ok {
		t.Fatalf("Has after pull = %v, %v", ok, err)
	}
	t.Logf("model files %s (from cache: %v)", gb(uint64(dirSize(m.ModelsDir()))), seeded)
	if modelCache != "" && !seeded {
		steps.run("save model to cache", func() {
			if err := os.RemoveAll(modelCache); err != nil {
				t.Fatal(err)
			}
			if err := copyTree(m.ModelsDir(), modelCache); err != nil {
				t.Fatalf("save models: %v", err)
			}
		})
	}

	// 5. Read the made-up posting the way the app does: the AI router over
	// a slot for the private copy, and extract.Extract, the function the
	// extraction worker calls.
	in := loadPosting(t)
	conn, err := db.Open(ctx, filepath.Join(dataDir, "zelverra.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	slot, err := store.New(conn).CreateSlot(ctx, store.CreateSlotParams{
		Adapter:   string(ai.AdapterOpenAI),
		BaseUrl:   "http://" + addr + "/v1",
		Model:     model,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !ai.IsLocal(ai.AdapterOpenAI, slot.BaseUrl) {
		t.Fatalf("%s is not a local slot: it would not get thinking off and the local timeout", slot.BaseUrl)
	}
	aiHTTP := ai.NewHTTPClient()
	router := ai.NewRouter(conn, noSecrets{}, func(c ai.SlotConfig) (ai.Provider, error) {
		return ai.NewProvider(c, aiHTTP)
	})
	if err := router.SetCheck(ctx, slot.ID, ai.CheckPassed, nil, time.Now(), ""); err != nil {
		t.Fatal(err)
	}
	runs := 1
	if v := os.Getenv("ZELVERRA_E2E_EXTRACT_RUNS"); v != "" {
		if _, err := fmt.Sscan(v, &runs); err != nil || runs < 1 {
			t.Fatalf("ZELVERRA_E2E_EXTRACT_RUNS = %q", v)
		}
	}
	for i := range runs {
		name := "extract"
		if i > 0 {
			name = fmt.Sprintf("extract again (%d)", i+1)
		}
		steps.run(name, func() {
			facts, reply, err := extract.Extract(ctx, router, in)
			if err != nil {
				t.Fatalf("extract: %v%s", err, logTail(m))
			}
			// Extract has already run the schema checks (Validate); check
			// the reply once more on its own and the facts lightly. A
			// 0.8B model is weak, so only the title is asserted.
			if _, err := extract.Validate(reply.JSON, in); err != nil {
				t.Fatalf("the reply does not pass the schema checks: %v", err)
			}
			if strings.TrimSpace(facts.Title) == "" {
				t.Fatal("the facts have no title")
			}
			if reply.Model != model || reply.SlotID != slot.ID {
				t.Fatalf("reply came from %q (slot %d)", reply.Model, reply.SlotID)
			}
			t.Logf("  facts: title %q, seniority %s, %d stack items, modes %v, salary %v, %d ambiguities",
				facts.Title, facts.Seniority, len(facts.Stack), facts.WorkModes, facts.Salary != nil, len(facts.Ambiguities))
		})
	}
	if s, err := store.New(conn).GetSlot(ctx, slot.ID); err != nil || s.LastError != "" {
		t.Fatalf("slot after extraction: last error %q, %v", s.LastError, err)
	}

	// The server and the runner holding the model run from the private
	// folder; the check below must see them, or its all-clear means nothing.
	procs, err := processesUnder(m.Dir())
	if err != nil {
		t.Fatalf("list processes: %v", err)
	}
	if !procs.has(pid) {
		t.Fatalf("the process list does not show the server (pid %d) under %s: %v", pid, m.Dir(), procs)
	}
	t.Logf("%d processes run from the private folder while the model is loaded", len(procs))

	logCompute(t, m)

	// 6. Delete the model.
	steps.run("delete model", func() {
		if err := ollama.Delete(ctx, addr, model); err != nil {
			t.Fatalf("delete: %v", err)
		}
	})
	if ok, err := ollama.Has(ctx, addr, model); err != nil || ok {
		t.Fatalf("Has after delete = %v, %v", ok, err)
	}
	if n := dirSize(filepath.Join(m.ModelsDir(), "blobs")); n > 1<<20 {
		t.Errorf("%d bytes of model files left after Delete", n)
	}

	// 7. Stop it: no process may be left.
	steps.run("stop", func() {
		if err := m.Stop(); err != nil {
			t.Fatalf("stop: %v", err)
		}
	})
	if m.Running() || m.PID() != 0 {
		t.Fatal("still running after Stop")
	}
	if _, err := ollama.ServerVersion(ctx, addr); err == nil {
		t.Fatal("the server still answers after Stop")
	}
	waitGone(t, m.Dir(), pid, procs)

	// 8. Remove it: the private folder goes, and nothing else changed.
	steps.run("remove", func() {
		if err := m.Remove(ctx); err != nil {
			t.Fatalf("remove: %v", err)
		}
	})
	if exists(m.Dir()) {
		t.Fatalf("the private folder %s is still there", m.Dir())
	}
	conn.Close()
	left, err := os.ReadDir(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range left {
		if !strings.HasPrefix(e.Name(), "zelverra.db") {
			t.Errorf("left in the data folder: %s", e.Name())
		}
	}
	for _, dir := range []string{fakeHome, fakeTmp} {
		if files := listTree(dir); len(files) > 0 {
			t.Errorf("written outside the data folder, in %s: %v", dir, files)
		}
	}
	if exists(realOllamaHome) != realHadOllama {
		t.Errorf("%s appeared or disappeared during the test", realOllamaHome)
	}
	steps.summary(fmt.Sprintf("%s/%s, Ollama %s, %s", runtime.GOOS, runtime.GOARCH, ollama.PinnedVersion, model))
}

// timings times and logs each step.
type timings struct {
	t     *testing.T
	names []string
	took  []time.Duration
}

func (s *timings) run(name string, fn func()) {
	s.t.Helper()
	began := time.Now()
	s.t.Logf("== %s", name)
	defer func() {
		d := time.Since(began)
		s.names, s.took = append(s.names, name), append(s.took, d)
		s.t.Logf("== %s took %s", name, d.Round(10*time.Millisecond))
	}()
	fn()
}

// summary logs every step's time and, on GitHub Actions, writes them to
// the job summary. They are timings and hardware facts only.
func (s *timings) summary(title string) {
	var b strings.Builder
	fmt.Fprintf(&b, "### Local model: %s\n\n| Step | Time |\n| --- | --- |\n", title)
	var total time.Duration
	for i, n := range s.names {
		fmt.Fprintf(&b, "| %s | %s |\n", n, s.took[i].Round(10*time.Millisecond))
		total += s.took[i]
	}
	fmt.Fprintf(&b, "| **total** | %s |\n", total.Round(time.Second))
	s.t.Log("\n" + b.String())
	if path := os.Getenv("GITHUB_STEP_SUMMARY"); path != "" {
		if f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			_, _ = f.WriteString(b.String() + "\n")
			_ = f.Close()
		}
	}
}

func logHardware(t *testing.T, info hardware.Info) {
	t.Helper()
	t.Logf("hardware: %s/%s, %s, %d logical cores, %s memory", info.OS, info.Arch, info.CPUName, info.CPUCores, gb(info.TotalRAMBytes))
	for _, g := range info.GPUs {
		t.Logf("hardware: graphics %s (%s), %s", g.Name, g.Kind, gb(g.MemoryBytes))
	}
	if len(info.GPUs) == 0 {
		t.Log("hardware: no graphics card found")
	}
	if info.DiskKnown {
		t.Logf("hardware: %s free on the data folder's drive", gb(info.DiskFreeBytes))
	}
}

func gb(n uint64) string { return fmt.Sprintf("%.1f GB", float64(n)/float64(hardware.GiB)) }

// noSecrets is a credential store with nothing in it: the private copy
// needs no key, and the test must not touch the computer's real store.
type noSecrets struct{}

func (noSecrets) Get(context.Context, string) (string, error) { return "", secrets.ErrNotFound }
func (noSecrets) Set(context.Context, string, string) error   { return errors.New("read-only") }
func (noSecrets) Delete(context.Context, string) error        { return nil }
func (noSecrets) DeleteAll(context.Context) error             { return nil }
func (noSecrets) Backend() secrets.Backend                    { return secrets.BackendDatabase }

func loadPosting(t *testing.T) extract.Input {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "posting.json"))
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Title, Company, Location, Salary, Text string
	}
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	return extract.Input{Title: p.Title, Company: p.Company, Location: p.Location, Salary: p.Salary, Text: p.Text}
}

// waitGone checks that pid and every process from dir have gone. Stop
// waits for the server itself; its runners may take a moment longer to be
// reaped by the system.
func waitGone(t *testing.T, dir string, pid int, before procList) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		procs, err := processesUnder(dir)
		if err != nil {
			t.Fatalf("list processes: %v", err)
		}
		alive, err := pidAlive(pid)
		if err != nil {
			t.Fatalf("check pid %d: %v", pid, err)
		}
		if len(procs) == 0 && !alive {
			t.Logf("all %d processes from the private folder have gone (server pid %d)", len(before), pid)
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("still running after Stop: server alive %v, from the private folder %v", alive, procs)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// logTail returns the last lines of the private copy's log, for a failure
// message. The test's prompts are made up, so the log holds nothing
// personal.
func logTail(m *ollama.Manager) string {
	b, err := os.ReadFile(m.LogPath())
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) > 40 {
		lines = lines[len(lines)-40:]
	}
	return "\nollama log:\n" + strings.Join(lines, "\n")
}

// logStartup logs the private copy's log up to the point it answered:
// its settings, the graphics card search and the address. Nothing has
// been asked of it yet, so the lines hold no prompts.
func logStartup(t *testing.T, m *ollama.Manager) {
	t.Helper()
	b, err := os.ReadFile(m.LogPath())
	if err != nil {
		return
	}
	for i, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if i >= 60 {
			t.Log("ollama: (more)")
			return
		}
		t.Logf("ollama: %s", strings.TrimSpace(line))
	}
}

// logCompute logs what the private copy ran the model on: the log's
// device lines only.
func logCompute(t *testing.T, m *ollama.Manager) {
	t.Helper()
	b, err := os.ReadFile(m.LogPath())
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(b), "\n") {
		for _, k := range []string{"inference compute", "no compatible GPUs", "offloaded", "entering low vram mode"} {
			if strings.Contains(line, k) {
				t.Logf("ollama: %s", strings.TrimSpace(line))
				break
			}
		}
	}
}

func hasManifest(modelsDir, model string) bool {
	name, tag, ok := strings.Cut(model, ":")
	if !ok {
		tag = "latest"
	}
	if !strings.Contains(name, "/") {
		name = "library/" + name
	}
	return exists(filepath.Join(modelsDir, "manifests", "registry.ollama.ai", filepath.FromSlash(name), tag))
}

// copyTree copies the regular files under src into dst.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o600)
	})
}

func dirSize(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}

// listTree lists what dir holds, as relative paths.
func listTree(dir string) []string {
	var out []string
	_ = filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
		if err == nil && path != dir {
			rel, _ := filepath.Rel(dir, path)
			out = append(out, rel)
		}
		return nil
	})
	return out
}

func exists(path string) bool {
	if path == "" {
		return false
	}
	_, err := os.Lstat(path)
	return err == nil
}

func mkdir(t *testing.T, parent, name string) string {
	t.Helper()
	dir := filepath.Join(parent, name)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// procList is processes by pid, each with its program path or command.
type procList map[int]string

func (p procList) has(pid int) bool {
	_, ok := p[pid]
	return ok
}

func (p procList) String() string {
	var parts []string
	for pid, cmd := range p {
		parts = append(parts, fmt.Sprintf("%d %s", pid, cmd))
	}
	return strings.Join(parts, "; ")
}
