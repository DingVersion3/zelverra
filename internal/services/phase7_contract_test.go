package services

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DingVersion3/zelverra/internal/ai"
	"github.com/DingVersion3/zelverra/internal/localmodel"
	"github.com/DingVersion3/zelverra/internal/localmodel/hardware"
	"github.com/DingVersion3/zelverra/internal/localmodel/ollama"
)

// Phase 7: the Local model service, run against a fake private Ollama
// manager, a fake Ollama HTTP API (httptest, spoken to by the real
// ollama package) and a fake hardware check. Nothing is downloaded and
// no real Ollama is touched.

// localEvents records every EventLocalModel the service fires.
type localEvents struct {
	mu  sync.Mutex
	got []LocalModelView
}

func (e *localEvents) emit(name string, data any) {
	if name != EventLocalModel {
		return
	}
	e.mu.Lock()
	e.got = append(e.got, data.(LocalModelView))
	e.mu.Unlock()
}

func (e *localEvents) all() []LocalModelView {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]LocalModelView{}, e.got...)
}

// fakeAPI is an Ollama HTTP API with models in memory.
type fakeAPI struct {
	srv  *httptest.Server
	addr string

	mu      sync.Mutex
	models  map[string]bool
	deleted []string
	warmed  []string
	// pullBlock, when set, holds a pull after its first progress line
	// until it is closed or the request ends; pullStarted is closed then.
	pullBlock   chan struct{}
	pullStarted chan struct{}
	// pullError makes a pull fail with this Ollama error.
	pullError string
	// created records each create request; createError makes a create
	// fail with this Ollama error.
	created     []fakeCreate
	createError string
	// info is each model's settings, as /api/show gives them; its digest
	// is worked out from them.
	info map[string]fakeModel
	// down makes /api/version fail, as when nothing runs there.
	down bool
}

// fakeModel is a model's settings in the fake.
type fakeModel struct {
	Params   map[string][]string
	Template string
	System   string
}

// baseModel is what a pulled model looks like in the fake.
func baseModel() fakeModel {
	return fakeModel{Params: map[string][]string{"stop": {`"<|im_end|>"`}}, Template: "{{ .Prompt }}"}
}

func (m fakeModel) digest() string {
	b, _ := json.Marshal(m)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// fakeCreate is one POST /api/create.
type fakeCreate struct {
	Model, From string
	NumCtx      int
}

func newFakeAPI(t *testing.T) *fakeAPI {
	t.Helper()
	f := &fakeAPI{models: map[string]bool{}, info: map[string]fakeModel{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/version", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		down := f.down
		f.mu.Unlock()
		if down {
			http.Error(w, "nothing here", http.StatusNotFound)
			return
		}
		fmt.Fprint(w, `{"version":"0.40.1"}`)
	})
	mux.HandleFunc("GET /api/tags", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		type m struct {
			Name   string `json:"name"`
			Digest string `json:"digest"`
		}
		out := struct {
			Models []m `json:"models"`
		}{Models: []m{}}
		for name := range f.models {
			out.Models = append(out.Models, m{name, f.modelInfo(name).digest()})
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("POST /api/show", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Model string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		defer f.mu.Unlock()
		if !f.models[req.Model] {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprintf(w, `{"error":"model '%s' not found"}`, req.Model)
			return
		}
		info := f.modelInfo(req.Model)
		var params []string
		for name, values := range info.Params {
			for _, v := range values {
				params = append(params, fmt.Sprintf("%-30s %s", name, v))
			}
		}
		slices.Sort(params)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"parameters": strings.Join(params, "\n"), "template": info.Template, "system": info.System,
		})
	})
	mux.HandleFunc("POST /api/pull", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Model string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		block, started, pullErr := f.pullBlock, f.pullStarted, f.pullError
		f.mu.Unlock()
		fl := w.(http.Flusher)
		for i := 1; i <= 40; i++ {
			fmt.Fprintf(w, `{"status":"pulling","digest":"sha256:aaa","total":4000,"completed":%d}`+"\n", i*100)
			fl.Flush()
			if i == 1 && block != nil {
				close(started)
				select {
				case <-block:
				case <-r.Context().Done():
					return
				}
			}
		}
		if pullErr != "" {
			fmt.Fprintf(w, `{"error":%q}`+"\n", pullErr)
			return
		}
		f.mu.Lock()
		f.models[req.Model] = true
		f.mu.Unlock()
		fmt.Fprintln(w, `{"status":"success"}`)
	})
	mux.HandleFunc("POST /api/create", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model, From string
			Parameters  struct {
				NumCtx int `json:"num_ctx"`
			}
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.created = append(f.created, fakeCreate{req.Model, req.From, req.Parameters.NumCtx})
		switch {
		case f.createError != "":
			fmt.Fprintln(w, `{"status":"using existing layer sha256:aaa"}`)
			fmt.Fprintf(w, `{"error":%q}`+"\n", f.createError)
		case !f.models[req.From]:
			// The real Ollama would pull it: Zelverra must never ask.
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprintf(w, `{"error":"model '%s' not found"}`, req.From)
		default:
			f.models[req.Model] = true
			from := f.modelInfo(req.From)
			made := fakeModel{Params: map[string][]string{}, Template: from.Template, System: from.System}
			for k, v := range from.Params {
				made.Params[k] = v
			}
			if req.Parameters.NumCtx != 0 {
				made.Params["num_ctx"] = []string{strconv.Itoa(req.Parameters.NumCtx)}
			}
			f.info[req.Model] = made
			fmt.Fprintln(w, `{"status":"using existing layer sha256:aaa"}`)
			fmt.Fprintln(w, `{"status":"success"}`)
		}
	})
	mux.HandleFunc("DELETE /api/delete", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Model string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		delete(f.models, req.Model)
		delete(f.info, req.Model)
		f.deleted = append(f.deleted, req.Model)
		f.mu.Unlock()
	})
	mux.HandleFunc("POST /api/generate", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Model string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		f.warmed = append(f.warmed, req.Model)
		f.mu.Unlock()
		fmt.Fprint(w, `{"done":true}`)
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	f.addr = strings.TrimPrefix(f.srv.URL, "http://")
	return f
}

// modelInfo is name's settings: a pulled model's unless set. f.mu must be
// held.
func (f *fakeAPI) modelInfo(name string) fakeModel {
	if m, ok := f.info[name]; ok {
		return m
	}
	return baseModel()
}

// tamper replaces model's settings, as another program on the computer
// could with /api/create.
func (f *fakeAPI) tamper(model string, m fakeModel) {
	f.mu.Lock()
	f.info[model] = m
	f.mu.Unlock()
}

func (f *fakeAPI) settings(model string) fakeModel {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.modelInfo(model)
}

func (f *fakeAPI) setDown(down bool) {
	f.mu.Lock()
	f.down = down
	f.mu.Unlock()
}

func (f *fakeAPI) blockPulls() {
	f.mu.Lock()
	f.pullBlock, f.pullStarted = make(chan struct{}), make(chan struct{})
	f.mu.Unlock()
}

func (f *fakeAPI) setPullError(msg string) {
	f.mu.Lock()
	f.pullError = msg
	f.mu.Unlock()
}

func (f *fakeAPI) setCreateError(msg string) {
	f.mu.Lock()
	f.createError = msg
	f.mu.Unlock()
}

func (f *fakeAPI) creates() []fakeCreate {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeCreate{}, f.created...)
}

func (f *fakeAPI) removeModel(name string) {
	f.mu.Lock()
	delete(f.models, name)
	delete(f.info, name)
	f.mu.Unlock()
}

func (f *fakeAPI) addModel(name string) {
	f.mu.Lock()
	f.models[name] = true
	f.mu.Unlock()
}

func (f *fakeAPI) has(model string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.models[model]
}

func (f *fakeAPI) deletes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.deleted...)
}

func (f *fakeAPI) warms() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.warmed...)
}

// fakeMgr stands in for the private Ollama manager.
type fakeMgr struct {
	mu        sync.Mutex
	installed bool
	addr      string // running address; "" when stopped
	startAddr string // what Start runs on
	startErr  error
	// install replaces the default install, which reports 200 progress
	// steps and succeeds.
	install                          func(ctx context.Context, progress func(ollama.Progress)) error
	installs, starts, stops, removes int
	preferred                        []int
	ctxLen                           int
	onExit                           func()
}

func (m *fakeMgr) OnExit(fn func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onExit = fn
}

// crash stops the copy without Stop, as when it crashes, and reports it.
func (m *fakeMgr) crash() {
	m.mu.Lock()
	m.addr = ""
	fn := m.onExit
	m.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (m *fakeMgr) setInstall(fn func(ctx context.Context, progress func(ollama.Progress)) error) {
	m.mu.Lock()
	m.install = fn
	m.mu.Unlock()
}

func (m *fakeMgr) Install(ctx context.Context, _ ollama.InstallOptions, progress func(ollama.Progress)) error {
	m.mu.Lock()
	m.installs++
	fn := m.install
	m.mu.Unlock()
	var err error
	if fn != nil {
		err = fn(ctx, progress)
	} else {
		for i := int64(1); i <= 200; i++ {
			progress(ollama.Progress{Stage: ollama.StageDownload, Done: i * 5, Total: 1000})
		}
		progress(ollama.Progress{Stage: ollama.StageUnpack, Done: 1, Total: 1})
	}
	if err == nil {
		m.mu.Lock()
		m.installed = true
		m.mu.Unlock()
	}
	return err
}

func (m *fakeMgr) Start(context.Context) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.starts++
	if !m.installed {
		return "", ollama.ErrNotInstalled
	}
	if m.startErr != nil {
		return "", m.startErr
	}
	m.addr = m.startAddr
	return m.addr, nil
}

func (m *fakeMgr) Stop() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stops++
	m.addr = ""
	return nil
}

func (m *fakeMgr) Remove(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.removes++
	m.installed, m.addr = false, ""
	return nil
}

func (m *fakeMgr) Installed() (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.installed, nil
}

func (m *fakeMgr) Addr() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.addr
}

func (m *fakeMgr) PreferPort(p int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.preferred = append(m.preferred, p)
}

func (m *fakeMgr) SetContextLength(n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ctxLen = n
}

func (m *fakeMgr) counts() (installs, starts, stops, removes int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.installs, m.starts, m.stops, m.removes
}

// Made-up computers.
var (
	gpuComputer = hardware.Info{
		OS: "linux", Arch: "amd64", CPUName: "Example CPU 8-core", CPUCores: 8, TotalRAMBytes: 32 << 30,
		GPUs:          []hardware.GPU{{Name: "Example GPU", Kind: hardware.GPUNvidia, MemoryBytes: 12 << 30}},
		DiskFreeBytes: 500 << 30, DiskKnown: true,
	}
	cpuComputer = hardware.Info{
		OS: "linux", Arch: "amd64", CPUName: "Example CPU 4-core", CPUCores: 4, TotalRAMBytes: 16 << 30,
		GPUs: []hardware.GPU{}, DiskFreeBytes: 500 << 30, DiskKnown: true,
	}
	smallComputer = hardware.Info{
		OS: "linux", Arch: "amd64", CPUName: "Example CPU 2-core", CPUCores: 2, TotalRAMBytes: 4 << 30,
		DiskFreeBytes: 1 << 30, DiskKnown: true,
	}
)

// testOllamaBytes is the fake private copy's download size.
const testOllamaBytes = 1000

// localEnv is a Local model service on a real database and router.
type localEnv struct {
	t   *testing.T
	e   *testEnv
	rs  *RouterService
	mgr *fakeMgr
	api *fakeAPI // the private copy's API
	own *fakeAPI // the user's own Ollama
	ev  *localEvents
	s   *LocalModelService

	mu       sync.Mutex
	info     hardware.Info
	existing bool // the user's own Ollama is running
}

func newLocalEnv(t *testing.T, info hardware.Info) *localEnv {
	t.Helper()
	e := newEnv(t)
	le := &localEnv{t: t, e: e, info: info, api: newFakeAPI(t), own: newFakeAPI(t)}
	le.rs = NewRouterService(e.conn, e.sec, func(string, any) {}, ai.NewRouter(e.conn, e.sec, nil), nil)
	t.Cleanup(func() { _ = le.rs.ServiceShutdown() })
	le.mgr = &fakeMgr{startAddr: le.api.addr}
	le.s, le.ev = le.newService(le.mgr)
	return le
}

// newService returns another service on the same database and router, as
// after a restart.
func (le *localEnv) newService(mgr *fakeMgr) (*LocalModelService, *localEvents) {
	le.t.Helper()
	ev := &localEvents{}
	deps := localDeps{
		detect: func(context.Context, string) (hardware.Info, error) {
			le.mu.Lock()
			defer le.mu.Unlock()
			return le.info, nil
		},
		findExisting: func(context.Context) ollama.Existing {
			le.mu.Lock()
			defer le.mu.Unlock()
			if !le.existing {
				return ollama.Existing{}
			}
			return ollama.Existing{Running: true, Addr: le.own.addr, Version: "0.40.1"}
		},
		assets: func(ollama.InstallOptions) ([]ollama.Asset, error) {
			return []ollama.Asset{{Name: "ollama-test.tgz", Size: testOllamaBytes}}, nil
		},
		pull: ollama.Pull, create: ollama.Create, has: ollama.Has, del: ollama.Delete, warm: ollama.Warm,
		show: ollama.Show, digest: ollama.Digest, version: ollama.ServerVersion,
	}
	s, err := newLocalModelService(context.Background(), le.e.conn, le.rs, ev.emit, le.t.TempDir(), mgr, deps)
	if err != nil {
		le.t.Fatal(err)
	}
	le.rs.router.SetManagedLive(LocalModelLive(s))
	le.t.Cleanup(func() { _ = s.ServiceShutdown() })
	return s, ev
}

func (le *localEnv) setExisting(running bool) {
	le.mu.Lock()
	le.existing = running
	le.mu.Unlock()
}

// waitState waits until s reaches state.
func waitState(t *testing.T, s *LocalModelService, state LocalModelState) LocalModelView {
	t.Helper()
	var v LocalModelView
	waitUntil(t, string(state), func() bool {
		var err error
		if v, err = s.GetLocalModel(context.Background()); err != nil {
			t.Fatal(err)
		}
		return v.State == state
	})
	return v
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// managed returns the router's managed slots.
func (le *localEnv) managed() []Slot {
	le.t.Helper()
	v, err := le.rs.GetRouter(context.Background())
	if err != nil {
		le.t.Fatal(err)
	}
	var out []Slot
	for _, sl := range v.Slots {
		if sl.Managed {
			out = append(out, sl)
		}
	}
	return out
}

// record is the saved local model setting, or "".
func (le *localEnv) record() string {
	le.t.Helper()
	v, err := le.s.q.GetSetting(context.Background(), localRecordKey)
	if err != nil {
		return ""
	}
	return v
}

func TestLocalModelViewFromHardware(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		info  hardware.Info
		tier  LocalTier
		model localmodel.Model
	}{
		{"gpu", gpuComputer, LocalTierStandard, localmodel.Standard},
		{"cpu", cpuComputer, LocalTierSmall, localmodel.Qwen35_4B},
	} {
		t.Run(tc.name, func(t *testing.T) {
			le := newLocalEnv(t, tc.info)
			v, err := le.s.GetLocalModel(ctx)
			if err != nil {
				t.Fatal(err)
			}
			want := MatchedModel{Name: tc.model.Name, Label: tc.model.Label, SizeBytes: tc.model.SizeBytes, OnGPU: tc.model.OnGPU}
			if v.Tier != tc.tier || v.Model != want || v.State != LocalModelOff || v.SlotID != 0 {
				t.Errorf("view = %+v", v)
			}
			if v.Hardware.GPUs == nil || v.Shortfalls == nil || len(v.Shortfalls) != 0 {
				t.Errorf("gpus %v, shortfalls %v", v.Hardware.GPUs, v.Shortfalls)
			}
			if v.Hardware.RAMBytes != int64(tc.info.TotalRAMBytes) || v.Hardware.FreeDiskBytes != 500<<30 || v.Hardware.CPUCores != tc.info.CPUCores {
				t.Errorf("hardware = %+v", v.Hardware)
			}
			if _, err := time.Parse(time.RFC3339, v.Hardware.CheckedAt); err != nil {
				t.Errorf("checkedAt %q: %v", v.Hardware.CheckedAt, err)
			}
			if v.Ollama != (OllamaInfo{Source: OllamaSourceNone, DownloadBytes: testOllamaBytes}) {
				t.Errorf("ollama = %+v", v.Ollama)
			}
			// With the user's own Ollama running, nothing downloads.
			le.setExisting(true)
			v, err = le.s.RecheckHardware(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if v.Ollama != (OllamaInfo{Source: OllamaSourceExisting, Version: "0.40.1", Running: true}) {
				t.Errorf("ollama with the user's own = %+v", v.Ollama)
			}
		})
	}
	// Changing a returned view never changes the service's own.
	le := newLocalEnv(t, gpuComputer)
	v, _ := le.s.GetLocalModel(ctx)
	v.Hardware.GPUs[0].Name = "changed"
	if w, _ := le.s.GetLocalModel(ctx); w.Hardware.GPUs[0].Name != "Example GPU" {
		t.Errorf("view shares its GPU slice")
	}
}

func TestLocalModelBelowMinimum(t *testing.T) {
	ctx := context.Background()
	le := newLocalEnv(t, smallComputer)
	v, err := le.s.GetLocalModel(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if v.Tier != LocalTierBelowMinimum || v.Model != (MatchedModel{}) {
		t.Errorf("view = %+v", v)
	}
	parts := []string{}
	for _, sf := range v.Shortfalls {
		parts = append(parts, sf.Part)
		if sf.Message == "" || sf.Have >= sf.Need {
			t.Errorf("shortfall = %+v", sf)
		}
	}
	if !slices.Equal(parts, []string{"ram", "disk"}) {
		t.Errorf("shortfalls = %+v", v.Shortfalls)
	}
	if _, err := le.s.TurnOn(ctx, true); !errors.Is(err, ErrBelowMinimum) {
		t.Errorf("TurnOn below minimum: %v", err)
	}
	if installs, _, _, _ := le.mgr.counts(); installs != 0 || len(le.managed()) != 0 {
		t.Error("something was installed below the minimum")
	}

	// A disk too small for the 4B model, though big enough for the rest,
	// is below the minimum too.
	info := gpuComputer
	info.DiskFreeBytes = 3 << 30
	le = newLocalEnv(t, info)
	v, _ = le.s.GetLocalModel(ctx)
	need := int64(hardware.NeedDiskBytes(uint64(ollama.DiskNeeded([]ollama.Asset{{Size: testOllamaBytes}})), uint64(localmodel.Standard.SizeBytes)))
	if v.Tier != LocalTierBelowMinimum || len(v.Shortfalls) != 1 || v.Shortfalls[0].Part != "disk" || v.Shortfalls[0].Need != need {
		t.Errorf("disk-short view = %+v", v)
	}
}

func TestLocalModelNeedsApproval(t *testing.T) {
	le := newLocalEnv(t, gpuComputer)
	v, err := le.s.TurnOn(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if v.State != LocalModelNeedsApproval || v.Progress != (LocalProgress{}) || v.Ollama.DownloadBytes != testOllamaBytes {
		t.Errorf("TurnOn(false) = %+v", v)
	}
	if got := le.ev.all(); len(got) != 1 || got[0].State != LocalModelNeedsApproval {
		t.Errorf("events = %+v", got)
	}
	if installs, _, _, _ := le.mgr.counts(); installs != 0 {
		t.Error("Ollama was installed without approval")
	}
}

func TestLocalModelPrivateInstall(t *testing.T) {
	ctx := context.Background()
	le := newLocalEnv(t, gpuComputer)
	// A cloud slot already there: the local slot goes above it.
	cloud, err := le.rs.AddSlot(ctx, SlotInput{Adapter: SlotAdapterOpenAI, BaseURL: "https://api.example.com/v1", Model: "made-up-cloud", APIKey: "made-up-key"})
	if err != nil {
		t.Fatal(err)
	}

	v, err := le.s.TurnOn(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if v.State != LocalModelDownloadingOllama || v.Progress != (LocalProgress{TotalBytes: testOllamaBytes}) {
		t.Errorf("TurnOn(true) = %+v", v)
	}
	ready := waitState(t, le.s, LocalModelReady)
	if again, err := le.s.TurnOn(ctx, true); err != nil || again.State != LocalModelReady {
		t.Errorf("TurnOn when ready = %+v, %v", again, err)
	}
	if ready.Ollama != (OllamaInfo{Source: OllamaSourcePrivate, Version: ollama.PinnedVersion, Running: true}) ||
		ready.Progress != (LocalProgress{}) || ready.Error != "" || ready.SlotID == 0 || ready.Model.Name != "qwen3.5:4b" {
		t.Errorf("ready = %+v", ready)
	}
	// Installed on a GPU computer, the view still says it runs on the GPU.
	if !ready.Model.OnGPU {
		t.Errorf("ready model = %+v, want OnGPU", ready.Model)
	}
	if got, err := le.s.GetLocalModel(ctx); err != nil || got.Model != ready.Model {
		t.Errorf("GetLocalModel model = %+v, %v; want %+v", got.Model, err, ready.Model)
	}
	if le.mgr.ctxLen != 8192 {
		t.Errorf("context length = %d, want 8192", le.mgr.ctxLen)
	}
	if !le.api.has("qwen3.5:4b") {
		t.Error("the model was not pulled into the private copy")
	}
	// The private copy gets the 8192-token copy of the model too, so the
	// context doesn't rest on OLLAMA_CONTEXT_LENGTH alone.
	if c := le.api.creates(); !slices.Equal(c, []fakeCreate{{"zelverra/qwen3.5:4b", "qwen3.5:4b", 8192}}) || !le.api.has("zelverra/qwen3.5:4b") {
		t.Errorf("creates = %+v", c)
	}

	// The managed slot comes first, pointed at the private copy.
	rv, err := le.rs.GetRouter(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rv.Slots) != 2 {
		t.Fatalf("slots = %+v", rv.Slots)
	}
	sl := rv.Slots[0]
	if sl.ID != ready.SlotID || !sl.Managed || sl.Rank != 1 || sl.Adapter != SlotAdapterOpenAI ||
		sl.BaseURL != "http://"+le.api.addr+"/v1" || sl.Model != "zelverra/qwen3.5:4b" || !sl.Local || sl.HasKey {
		t.Errorf("managed slot = %+v", sl)
	}
	if rv.Slots[1].ID != cloud.ID || rv.Slots[1].Managed || rv.Slots[1].Rank != 2 {
		t.Errorf("cloud slot = %+v", rv.Slots[1])
	}
	var rec localRecord
	if err := json.Unmarshal([]byte(le.record()), &rec); err != nil {
		t.Fatal(err)
	}
	if rec != (localRecord{Enabled: true, Source: OllamaSourcePrivate, Model: "qwen3.5:4b", SlotID: sl.ID, Port: portOf(le.api.addr),
		CopyDigest: le.api.settings("zelverra/qwen3.5:4b").digest()}) {
		t.Errorf("record = %+v", rec)
	}
	waitUntil(t, "the warm-up", func() bool { return slices.Equal(le.api.warms(), []string{"zelverra/qwen3.5:4b"}) })

	// Events: downloading_ollama, downloading_model, ready, in order, with
	// progress that never goes back within a download.
	order := map[LocalModelState]int{LocalModelDownloadingOllama: 0, LocalModelDownloadingModel: 1, LocalModelReady: 2}
	got := le.ev.all()
	last, done := -1, int64(-1)
	perState := map[LocalModelState]int{}
	for _, e := range got {
		o, ok := order[e.State]
		if !ok || o < last {
			t.Fatalf("event state %s after %d: %+v", e.State, last, got)
		}
		if o > last {
			done = -1
		}
		if e.Progress.DoneBytes < done || e.Progress.DoneBytes > e.Progress.TotalBytes {
			t.Errorf("progress %+v after %d", e.Progress, done)
		}
		last, done = o, e.Progress.DoneBytes
		perState[e.State]++
	}
	if got[len(got)-1].State != LocalModelReady || perState[LocalModelDownloadingOllama] == 0 || perState[LocalModelDownloadingModel] == 0 {
		t.Errorf("events = %+v", got)
	}
	// Throttled to one progress event per 250 ms: the fake install
	// reports 200 steps and the pull 40, in far less time.
	// downloading_ollama: the TurnOn event plus at most one progress one.
	// downloading_model: the stage change, Ollama running, at most one
	// progress one.
	if perState[LocalModelDownloadingOllama] > 2 || perState[LocalModelDownloadingModel] > 3 {
		t.Errorf("progress not throttled: %v", perState)
	}
}

func TestLocalModelProgressThrottle(t *testing.T) {
	le := newLocalEnv(t, gpuComputer)
	le.s.progressEvery = 50 * time.Millisecond
	release := make(chan struct{})
	le.mgr.setInstall(func(ctx context.Context, progress func(ollama.Progress)) error {
		for i := int64(1); i <= 20; i++ {
			progress(ollama.Progress{Stage: ollama.StageDownload, Done: i * 50, Total: 1000})
			time.Sleep(10 * time.Millisecond)
		}
		<-release
		return nil
	})
	if _, err := le.s.TurnOn(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "progress to finish", func() bool {
		v, _ := le.s.GetLocalModel(context.Background())
		return v.Progress.DoneBytes == 1000
	})
	n := len(le.ev.all())
	close(release)
	// 20 steps over about 200 ms at one per 50 ms: a handful, never 20.
	if n < 2 || n > 8 {
		t.Errorf("%d events for 20 progress steps over 200ms", n)
	}
	waitState(t, le.s, LocalModelReady)
}

func TestLocalModelExistingOllama(t *testing.T) {
	ctx := context.Background()
	le := newLocalEnv(t, cpuComputer)
	le.setExisting(true)
	v, err := le.s.TurnOn(ctx, false)
	if err != nil || v.State != LocalModelDownloadingModel || v.Progress.TotalBytes != localmodel.Qwen35_4B.SizeBytes {
		t.Fatalf("TurnOn with the user's Ollama = %+v, %v", v, err)
	}
	r := waitState(t, le.s, LocalModelReady)
	if r.Ollama.Source != OllamaSourceExisting || !r.Ollama.Running || r.Model.Name != "qwen3.5:4b" {
		t.Errorf("ready = %+v", r)
	}
	if installs, starts, _, _ := le.mgr.counts(); installs != 0 || starts != 0 {
		t.Error("the private copy was used with the user's Ollama running")
	}
	// The user's Ollama runs models at its own context (4096 unless they
	// changed it), so Zelverra makes an 8192-token copy and the slot
	// calls that.
	if c := le.own.creates(); !slices.Equal(c, []fakeCreate{{"zelverra/qwen3.5:4b", "qwen3.5:4b", 8192}}) {
		t.Errorf("creates = %+v", c)
	}
	if sl := le.managed(); len(sl) != 1 || sl[0].BaseURL != "http://"+le.own.addr+"/v1" || sl[0].Model != "zelverra/qwen3.5:4b" {
		t.Errorf("managed slot = %+v", sl)
	}
	if r.Model.Name != "qwen3.5:4b" {
		t.Errorf("the screen shows %q, want the model's own name", r.Model.Name)
	}
	waitUntil(t, "the warm-up", func() bool { return slices.Equal(le.own.warms(), []string{"zelverra/qwen3.5:4b"}) })

	// Remove deletes only Zelverra's models, the copy first, and never
	// stops the user's Ollama or touches a private copy.
	v, err = le.s.Remove(ctx)
	if err != nil || v.State != LocalModelOff || v.SlotID != 0 {
		t.Fatalf("remove = %+v, %v", v, err)
	}
	if !slices.Equal(le.own.deletes(), []string{"zelverra/qwen3.5:4b", "qwen3.5:4b"}) {
		t.Errorf("deleted = %v", le.own.deletes())
	}
	if _, _, stops, removes := le.mgr.counts(); stops != 0 || removes != 0 {
		t.Errorf("private copy stopped %d, removed %d times", stops, removes)
	}
	if len(le.managed()) != 0 || le.record() != "" {
		t.Error("slot or record left after remove")
	}
}

func TestLocalModelExistingKeepsUsersModel(t *testing.T) {
	ctx := context.Background()
	le := newLocalEnv(t, cpuComputer)
	le.setExisting(true)
	le.own.addModel("qwen3.5:4b") // the user pulled it themselves
	if _, err := le.s.TurnOn(ctx, false); err != nil {
		t.Fatal(err)
	}
	waitState(t, le.s, LocalModelReady)
	if _, err := le.s.Remove(ctx); err != nil {
		t.Fatal(err)
	}
	// Zelverra's copy goes; the user's model stays.
	if d := le.own.deletes(); !slices.Equal(d, []string{"zelverra/qwen3.5:4b"}) || !le.own.has("qwen3.5:4b") || le.own.has("zelverra/qwen3.5:4b") {
		t.Errorf("deleted = %v", d)
	}
}

func TestLocalModelCreateFails(t *testing.T) {
	ctx := context.Background()
	le := newLocalEnv(t, cpuComputer)
	le.setExisting(true)
	le.own.setCreateError("write /home/example-person/.ollama/models/manifests/x: permission denied")
	if _, err := le.s.TurnOn(ctx, false); err != nil {
		t.Fatal(err)
	}
	v := waitState(t, le.s, LocalModelFailed)
	if v.Error != errCreateModel || v.SlotID != 0 || strings.Contains(v.Error, "example-person") {
		t.Errorf("failed = %+v", v)
	}
	if len(le.managed()) != 0 || le.record() != "" {
		t.Error("slot or record saved after the create failed")
	}
	// Cancel deletes what the try added: the copy, if any of it was
	// written, and the model Zelverra pulled.
	if v, err := le.s.CancelInstall(ctx); err != nil || v.State != LocalModelOff {
		t.Fatalf("cancel = %+v, %v", v, err)
	}
	if d := le.own.deletes(); !slices.Equal(d, []string{"zelverra/qwen3.5:4b", "qwen3.5:4b"}) {
		t.Errorf("deleted = %v", d)
	}

	// Trying again works once Ollama does.
	le.own.setCreateError("")
	if _, err := le.s.TurnOn(ctx, false); err != nil {
		t.Fatal(err)
	}
	if r := waitState(t, le.s, LocalModelReady); r.Error != "" {
		t.Errorf("ready = %+v", r)
	}
}

func TestLocalModelResumeRecreatesCopy(t *testing.T) {
	ctx := context.Background()
	le := newLocalEnv(t, cpuComputer)
	le.setExisting(true)
	le.own.addModel("qwen3.5:4b") // the user's own
	if _, err := le.s.TurnOn(ctx, false); err != nil {
		t.Fatal(err)
	}
	waitState(t, le.s, LocalModelReady)
	// The warm-up runs after ready; a shutdown before it reaches Ollama
	// cancels it, and the counts below would be off by one.
	waitUntil(t, "the warm-up", func() bool { return len(le.own.warms()) == 1 })
	_ = le.s.ServiceShutdown()

	// The copy is gone (the user deleted it): the next start makes it
	// again from the model, without a download, and the slot calls it.
	le.own.removeModel("zelverra/qwen3.5:4b")
	s2, _ := le.newService(&fakeMgr{})
	ResumeLocalModel(s2)
	waitUntil(t, "the copy", func() bool { return len(le.own.creates()) == 2 })
	v := waitState(t, s2, LocalModelReady)
	if !le.own.has("zelverra/qwen3.5:4b") || v.Error != "" {
		t.Errorf("after resume = %+v", v)
	}
	if c := le.own.creates()[1]; c != (fakeCreate{"zelverra/qwen3.5:4b", "qwen3.5:4b", 8192}) {
		t.Errorf("create = %+v", c)
	}
	if sl := le.managed(); len(sl) != 1 || sl[0].Model != "zelverra/qwen3.5:4b" {
		t.Errorf("managed slot = %+v", sl)
	}
	waitUntil(t, "the warm-up", func() bool { return len(le.own.warms()) == 2 })
	_ = s2.ServiceShutdown()

	// With the copy there, the next start makes nothing.
	// Warm-ups are best-effort: s2's shutdown may cancel its own before it
	// is sent, so count from here rather than from the start.
	warmed := len(le.own.warms())
	s3, _ := le.newService(&fakeMgr{})
	ResumeLocalModel(s3)
	waitUntil(t, "the warm-up", func() bool { return len(le.own.warms()) > warmed })
	if n := len(le.own.creates()); n != 2 {
		t.Errorf("%d creates, want 2", n)
	}
	_ = s3.ServiceShutdown()

	// Both gone: failed, in plain words; nothing is made or pulled.
	le.own.removeModel("zelverra/qwen3.5:4b")
	le.own.removeModel("qwen3.5:4b")
	s4, _ := le.newService(&fakeMgr{})
	ResumeLocalModel(s4)
	if v := waitState(t, s4, LocalModelFailed); v.Error != "Your Ollama no longer has the local model. Try again to download it." {
		t.Errorf("both gone = %+v", v)
	}
	if n := len(le.own.creates()); n != 2 {
		t.Errorf("%d creates, want 2", n)
	}
	_ = s4.ServiceShutdown()

	// A create that fails at start-up is a plain error too.
	le.own.addModel("qwen3.5:4b")
	le.own.setCreateError("something broke")
	s5, _ := le.newService(&fakeMgr{})
	ResumeLocalModel(s5)
	if v := waitState(t, s5, LocalModelFailed); v.Error != errCreateModel {
		t.Errorf("create fails = %+v", v)
	}
}

func TestLocalModelName(t *testing.T) {
	for base, want := range map[string]string{
		"qwen3.5:4b":              "zelverra/qwen3.5:4b",
		"qwen3.5":                 "zelverra/qwen3.5:latest",
		"library/llama3:8b":       "zelverra/llama3:8b",
		"someone/model:q4":        "zelverra/someone-model:q4",
		"localhost:5000/x/y:tag1": "zelverra/localhost-5000-x-y:tag1",
	} {
		if got, err := localModelName(base); err != nil || got != want {
			t.Errorf("localModelName(%q) = %q, %v; want %q", base, got, err, want)
		}
	}
	// A name whose copy's name would not be a model name fails instead
	// of giving one: an empty name or tag, or a copy name past the
	// 200-character limit.
	for _, base := range []string{"", "a:", "a/", "library/:x", "a/:b", "a:b:c", "../x", strings.Repeat("a", 192) + ":x", strings.Repeat("a", 194)} {
		if got, err := localModelName(base); err == nil {
			t.Errorf("localModelName(%q) = %q, want an error", base, got)
		}
	}
	// Folding can give two names one copy; the catalog's never do.
	seen := map[string]string{}
	for _, m := range localmodel.Known() {
		derived, err := localModelName(m.Name)
		if err != nil {
			t.Fatalf("catalog model %s: %v", m.Name, err)
		}
		if other, ok := seen[derived]; ok {
			t.Errorf("catalog models %s and %s share the copy %s", other, m.Name, derived)
		}
		seen[derived] = m.Name
	}
}

// TestLocalModelViewHugeSizes: a size past math.MaxInt64 reaches the view
// as math.MaxInt64, never as a negative number.
func TestLocalModelViewHugeSizes(t *testing.T) {
	info := gpuComputer
	info.TotalRAMBytes, info.DiskFreeBytes = 1<<63, math.MaxUint64
	info.GPUs = []hardware.GPU{{Name: "Example GPU", Kind: hardware.GPUNvidia, MemoryBytes: 1<<63 + 5}}
	le := newLocalEnv(t, info)
	v, err := le.s.GetLocalModel(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if v.Hardware.RAMBytes != math.MaxInt64 || v.Hardware.FreeDiskBytes != math.MaxInt64 || v.Hardware.GPUs[0].MemoryBytes != math.MaxInt64 {
		t.Errorf("hardware = %+v", v.Hardware)
	}
	if got := viewBytes(12); got != 12 {
		t.Errorf("viewBytes(12) = %d", got)
	}
}

func TestLocalModelCancel(t *testing.T) {
	ctx := context.Background()

	t.Run("downloading ollama", func(t *testing.T) {
		le := newLocalEnv(t, gpuComputer)
		started := make(chan struct{})
		le.mgr.setInstall(func(ctx context.Context, _ func(ollama.Progress)) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		})
		if _, err := le.s.TurnOn(ctx, true); err != nil {
			t.Fatal(err)
		}
		<-started
		v, err := le.s.CancelInstall(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if v.State != LocalModelOff || v.Progress != (LocalProgress{}) || v.Ollama.Source != OllamaSourceNone || v.SlotID != 0 {
			t.Errorf("after cancel = %+v", v)
		}
		if got := le.ev.all(); got[len(got)-1].State != LocalModelOff {
			t.Errorf("last event = %+v", got[len(got)-1])
		}
	})

	t.Run("downloading model, private", func(t *testing.T) {
		le := newLocalEnv(t, gpuComputer)
		le.api.blockPulls()
		if _, err := le.s.TurnOn(ctx, true); err != nil {
			t.Fatal(err)
		}
		<-le.api.pullStarted
		v, err := le.s.CancelInstall(ctx)
		if err != nil || v.State != LocalModelOff || v.Ollama.Source != OllamaSourceNone {
			t.Fatalf("after cancel = %+v, %v", v, err)
		}
		// The private copy goes, models and all.
		if _, _, stops, removes := le.mgr.counts(); stops == 0 || removes != 1 || le.mgr.Addr() != "" {
			t.Errorf("private copy stopped %d, removed %d times", stops, removes)
		}
		if len(le.managed()) != 0 || le.record() != "" {
			t.Error("slot or record left after cancel")
		}
	})

	t.Run("downloading model, user's ollama", func(t *testing.T) {
		le := newLocalEnv(t, cpuComputer)
		le.setExisting(true)
		le.own.blockPulls()
		if _, err := le.s.TurnOn(ctx, false); err != nil {
			t.Fatal(err)
		}
		<-le.own.pullStarted
		v, err := le.s.CancelInstall(ctx)
		if err != nil || v.State != LocalModelOff {
			t.Fatalf("after cancel = %+v, %v", v, err)
		}
		if !slices.Equal(le.own.deletes(), []string{"qwen3.5:4b"}) {
			t.Errorf("partial model not deleted: %v", le.own.deletes())
		}
		if _, _, stops, removes := le.mgr.counts(); stops != 0 || removes != 0 {
			t.Error("the private copy was touched")
		}
	})

	t.Run("needs approval", func(t *testing.T) {
		le := newLocalEnv(t, gpuComputer)
		if _, err := le.s.TurnOn(ctx, false); err != nil {
			t.Fatal(err)
		}
		if v, err := le.s.CancelInstall(ctx); err != nil || v.State != LocalModelOff {
			t.Errorf("cancel approval = %+v, %v", v, err)
		}
	})

	t.Run("ready does nothing", func(t *testing.T) {
		le := newLocalEnv(t, gpuComputer)
		if _, err := le.s.TurnOn(ctx, true); err != nil {
			t.Fatal(err)
		}
		waitState(t, le.s, LocalModelReady)
		if v, err := le.s.CancelInstall(ctx); err != nil || v.State != LocalModelReady || len(le.managed()) != 1 {
			t.Errorf("cancel when ready = %+v, %v", v, err)
		}
	})
}

func TestLocalModelFailure(t *testing.T) {
	ctx := context.Background()
	le := newLocalEnv(t, gpuComputer)
	le.mgr.setInstall(func(context.Context, func(ollama.Progress)) error {
		return fmt.Errorf("download %s: %w", "/home/example-person/.config/Zelverra/ollama/x.part", ollama.ErrHashMismatch)
	})
	if _, err := le.s.TurnOn(ctx, true); err != nil {
		t.Fatal(err)
	}
	v := waitState(t, le.s, LocalModelFailed)
	if v.Error != "The Ollama download didn't pass its safety check, so it was deleted. Try again." || v.Progress != (LocalProgress{}) {
		t.Errorf("failed = %+v", v)
	}

	// Trying again gets past the install; the pull fails on a full disk.
	le.mgr.setInstall(nil)
	le.api.setPullError("write /home/example-person/.config/Zelverra/ollama/models/blob: no space left on device")
	if _, err := le.s.TurnOn(ctx, true); err != nil {
		t.Fatal(err)
	}
	v = waitState(t, le.s, LocalModelFailed)
	if v.Error != "There isn't enough free disk space for the model. Free some space and try again." {
		t.Errorf("failed = %+v", v)
	}
	if v.Ollama.Source != OllamaSourcePrivate {
		t.Errorf("the installed private copy is not shown: %+v", v.Ollama)
	}

	// Try again (the screen's button calls TurnOn(false)): the private
	// copy is there, so no approval is needed.
	le.api.setPullError("")
	v, err := le.s.TurnOn(ctx, false)
	if err != nil || v.State != LocalModelDownloadingModel {
		t.Fatalf("try again = %+v, %v", v, err)
	}
	if r := waitState(t, le.s, LocalModelReady); r.Error != "" {
		t.Errorf("ready = %+v", r)
	}
	if installs, _, _, _ := le.mgr.counts(); installs != 2 {
		t.Errorf("installs = %d, want 2 (the last retry reuses the copy)", installs)
	}

	// A start that fails is a plain error too.
	le2 := newLocalEnv(t, gpuComputer)
	le2.mgr.startErr = errors.New("start private ollama: ollama quit while starting")
	if _, err := le2.s.TurnOn(ctx, true); err != nil {
		t.Fatal(err)
	}
	if v := waitState(t, le2.s, LocalModelFailed); v.Error != "Zelverra's copy of Ollama didn't start. Try again." {
		t.Errorf("failed start = %+v", v)
	}
	// Cancel from failed deletes what the try left.
	if v, err := le2.s.CancelInstall(ctx); err != nil || v.State != LocalModelOff || v.Ollama.Source != OllamaSourceNone {
		t.Errorf("cancel from failed = %+v, %v", v, err)
	}
}

func TestLocalModelRemovePrivate(t *testing.T) {
	ctx := context.Background()
	le := newLocalEnv(t, gpuComputer)
	if _, err := le.s.TurnOn(ctx, true); err != nil {
		t.Fatal(err)
	}
	waitState(t, le.s, LocalModelReady)
	before := len(le.ev.all())
	v, err := le.s.Remove(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if v.State != LocalModelOff || v.SlotID != 0 || v.Ollama.Source != OllamaSourceNone || v.Ollama.DownloadBytes != testOllamaBytes {
		t.Errorf("after remove = %+v", v)
	}
	got := le.ev.all()[before:]
	if len(got) != 2 || got[0].State != LocalModelRemoving || got[1].State != LocalModelOff {
		t.Errorf("remove events = %+v", got)
	}
	if _, _, stops, removes := le.mgr.counts(); stops == 0 || removes != 1 {
		t.Errorf("private copy stopped %d, removed %d times", stops, removes)
	}
	if len(le.managed()) != 0 || le.record() != "" {
		t.Error("slot or record left after remove")
	}
}

func TestLocalModelResumePrivate(t *testing.T) {
	ctx := context.Background()
	le := newLocalEnv(t, gpuComputer)
	if _, err := le.s.TurnOn(ctx, true); err != nil {
		t.Fatal(err)
	}
	first := waitState(t, le.s, LocalModelReady)
	if err := le.s.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	if le.mgr.Addr() != "" {
		t.Error("shutdown left the private copy running")
	}

	// The next run: the old port is taken, so the copy runs elsewhere.
	other := newFakeAPI(t)
	other.addModel("qwen3.5:4b")
	mgr2 := &fakeMgr{installed: true, startAddr: other.addr}
	s2, ev2 := le.newService(mgr2)
	if v, _ := s2.GetLocalModel(ctx); v.State != LocalModelReady || v.SlotID != first.SlotID || v.Ollama.Running {
		t.Errorf("before resume = %+v", v)
	}
	ResumeLocalModel(s2)
	waitUntil(t, "the slot to move", func() bool {
		sl := le.managed()
		return len(sl) == 1 && sl[0].BaseURL == "http://"+other.addr+"/v1"
	})
	waitUntil(t, "the warm-up", func() bool { return len(other.warms()) == 1 })
	mgr2.mu.Lock()
	preferred := append([]int{}, mgr2.preferred...)
	mgr2.mu.Unlock()
	if !slices.Equal(preferred, []int{portOf(le.api.addr)}) {
		t.Errorf("preferred ports = %v, want the last run's", preferred)
	}
	v := waitState(t, s2, LocalModelReady)
	if !v.Ollama.Running || v.SlotID != first.SlotID {
		t.Errorf("after resume = %+v", v)
	}
	var rec localRecord
	_ = json.Unmarshal([]byte(le.record()), &rec)
	if rec.Port != portOf(other.addr) {
		t.Errorf("record port = %d, want %d", rec.Port, portOf(other.addr))
	}
	if got := ev2.all(); len(got) == 0 || got[len(got)-1].State != LocalModelReady {
		t.Errorf("resume events = %+v", got)
	}
	_ = s2.ServiceShutdown()

	// The private copy gone missing: failed, in plain words.
	s3, _ := le.newService(&fakeMgr{startAddr: other.addr})
	ResumeLocalModel(s3)
	if v := waitState(t, s3, LocalModelFailed); v.Error != "Zelverra's copy of Ollama is missing. Try again to download it." {
		t.Errorf("missing copy = %+v", v)
	}
}

func TestLocalModelResumeExisting(t *testing.T) {
	ctx := context.Background()
	le := newLocalEnv(t, cpuComputer)
	le.setExisting(true)
	if _, err := le.s.TurnOn(ctx, false); err != nil {
		t.Fatal(err)
	}
	waitState(t, le.s, LocalModelReady)
	waitUntil(t, "the first warm-up", func() bool { return len(le.own.warms()) == 1 })
	_ = le.s.ServiceShutdown()

	// Still running with the model: ready, and warmed up.
	s2, _ := le.newService(&fakeMgr{})
	ResumeLocalModel(s2)
	waitUntil(t, "the warm-up", func() bool { return len(le.own.warms()) == 2 })
	if v := waitState(t, s2, LocalModelReady); v.Ollama.Source != OllamaSourceExisting {
		t.Errorf("resumed = %+v", v)
	}
	_ = s2.ServiceShutdown()

	// Not running: failed, in plain words.
	le.setExisting(false)
	s3, _ := le.newService(&fakeMgr{})
	ResumeLocalModel(s3)
	if v := waitState(t, s3, LocalModelFailed); v.Error != errOwnOllamaDown {
		t.Errorf("not running = %+v", v)
	}
	// Remove still works, leaving the model in the user's Ollama.
	if v, err := s3.Remove(ctx); err != nil || v.State != LocalModelOff {
		t.Errorf("remove = %+v, %v", v, err)
	}
	if len(le.managed()) != 0 {
		t.Error("slot left after remove")
	}
}

func TestManagedSlotRules(t *testing.T) {
	ctx := context.Background()
	le := newLocalEnv(t, gpuComputer)
	a, err := le.rs.AddSlot(ctx, SlotInput{Adapter: SlotAdapterOpenAI, BaseURL: "https://api.example.com/v1", Model: "made-up-a", APIKey: "made-up-key"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := le.rs.putManagedSlot(ctx, "http://127.0.0.1:45678/v1", "qwen3.5:9b")
	if err != nil {
		t.Fatal(err)
	}
	rv, _ := le.rs.GetRouter(ctx)
	if rv.Slots[0].ID != id || !rv.Slots[0].Managed || rv.Slots[1].ID != a.ID || rv.Slots[1].Managed {
		t.Fatalf("slots = %+v", rv.Slots)
	}
	if _, err := le.rs.UpdateSlot(ctx, id, SlotInput{Adapter: SlotAdapterOpenAI, BaseURL: "http://127.0.0.1:1/v1", Model: "other"}); !errors.Is(err, ErrManagedSlot) {
		t.Errorf("UpdateSlot on the managed slot: %v", err)
	}
	if err := le.rs.RemoveSlot(ctx, id); !errors.Is(err, ErrManagedSlot) {
		t.Errorf("RemoveSlot on the managed slot: %v", err)
	}
	if ErrManagedSlot.Error() != "This slot belongs to the local model. Turn it off on the Local model screen." {
		t.Errorf("message = %q", ErrManagedSlot)
	}
	// Reordering still works, and the user may put it lower.
	rv, err = le.rs.ReorderSlots(ctx, []int64{a.ID, id})
	if err != nil || rv.Slots[0].ID != a.ID || rv.Slots[1].ID != id {
		t.Errorf("reorder = %+v, %v", rv.Slots, err)
	}

	// A new address keeps the check result; a new model starts again.
	if err := le.rs.router.SetCheck(ctx, id, ai.CheckPassed, nil, time.Now(), ""); err != nil {
		t.Fatal(err)
	}
	if again, err := le.rs.putManagedSlot(ctx, "http://127.0.0.1:45679/v1", "qwen3.5:9b"); err != nil || again != id {
		t.Fatalf("move = %d, %v", again, err)
	}
	sl, _ := le.rs.slot(ctx, id)
	if sl.BaseURL != "http://127.0.0.1:45679/v1" || sl.Check.State != CheckPassed || sl.Rank != 2 {
		t.Errorf("moved slot = %+v", sl)
	}
	if _, err := le.rs.putManagedSlot(ctx, "http://127.0.0.1:45679/v1", "qwen3.5:4b"); err != nil {
		t.Fatal(err)
	}
	if sl, _ = le.rs.slot(ctx, id); sl.Model != "qwen3.5:4b" || sl.Check.State != CheckUntested {
		t.Errorf("new model slot = %+v", sl)
	}
	// Plain http goes only to this computer.
	if _, err := le.rs.putManagedSlot(ctx, "http://192.0.2.1:11434/v1", "qwen3.5:4b"); err == nil {
		t.Error("a remote http address was accepted")
	}

	if err := le.rs.removeManagedSlot(ctx); err != nil {
		t.Fatal(err)
	}
	rv, _ = le.rs.GetRouter(ctx)
	if len(rv.Slots) != 1 || rv.Slots[0].ID != a.ID || rv.Slots[0].Rank != 1 {
		t.Errorf("after removing the managed slot = %+v", rv.Slots)
	}
}

func TestManagedSlotJSON(t *testing.T) {
	b, err := json.Marshal(Slot{Managed: true})
	if err != nil || !strings.Contains(string(b), `"managed":true`) {
		t.Errorf("slot JSON = %s, %v", b, err)
	}
}

func TestLocalModelShutdownBounded(t *testing.T) {
	le := newLocalEnv(t, gpuComputer)
	never := make(chan struct{})
	defer close(never)
	started := make(chan struct{})
	le.mgr.setInstall(func(context.Context, func(ollama.Progress)) error {
		close(started)
		<-never // ignores the cancel
		return nil
	})
	le.s.shutdownWait = 200 * time.Millisecond
	if _, err := le.s.TurnOn(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	<-started
	began := time.Now()
	if err := le.s.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(began); d > 2*time.Second {
		t.Errorf("shutdown took %v with a 200ms limit", d)
	}
	if _, _, stops, _ := le.mgr.counts(); stops == 0 {
		t.Error("shutdown did not stop the private copy")
	}
	if le.s.base.Err() == nil {
		t.Error("shutdown did not cancel the install")
	}
}

func TestLocalModelEraseHook(t *testing.T) {
	ctx := context.Background()
	le := newLocalEnv(t, gpuComputer)
	if _, err := le.s.TurnOn(ctx, true); err != nil {
		t.Fatal(err)
	}
	waitState(t, le.s, LocalModelReady)
	h := LocalModelEraseHook(le.s)
	release := h.Hold(ctx)
	// "Remove all my data" empties the database meanwhile.
	if _, err := le.e.conn.ExecContext(ctx, `DELETE FROM provider_slots; DELETE FROM settings`); err != nil {
		t.Fatal(err)
	}
	if err := h.Reset(ctx); err != nil {
		t.Fatal(err)
	}
	release()
	v, err := le.s.GetLocalModel(ctx)
	if err != nil || v.State != LocalModelOff || v.SlotID != 0 || v.Ollama.Source != OllamaSourceNone {
		t.Errorf("after erase = %+v, %v", v, err)
	}
	if _, _, _, removes := le.mgr.counts(); removes != 1 {
		t.Error("the private copy was not deleted")
	}
}

func TestLocalModelPlainErrors(t *testing.T) {
	for _, err := range []error{
		ollama.ErrDiskFull, ollama.ErrHashMismatch, ollama.ErrSizeMismatch, ollama.ErrUnsafeArchive,
		ollama.ErrUnsupportedPlatform, ollama.ErrBusy, ollama.ErrUnsafeFolder, errors.New("dial tcp: lookup github.com: no such host"),
	} {
		msg := installError(fmt.Errorf("download /home/example-person/x: %w", err))
		if msg == "" || strings.Contains(msg, "/") || strings.Contains(msg, "example-person") {
			t.Errorf("installError(%v) = %q", err, msg)
		}
	}
	s := &LocalModelService{dataDir: "/data/made-up-folder"}
	if got := s.scrub(errors.New("open /data/made-up-folder/ollama/serve.log: denied")); strings.Contains(got, "made-up-folder") {
		t.Errorf("scrub kept the data folder: %q", got)
	}
}

func TestLocalModelJSON(t *testing.T) {
	v := LocalModelView{
		Hardware: Hardware{OS: "linux", Arch: "amd64", CPUName: "Example CPU 8-core", CPUCores: 8, RAMBytes: 16 << 30,
			GPUs: []GPUInfo{{Name: "Example GPU", Kind: "nvidia", MemoryBytes: 8 << 30}}, FreeDiskBytes: 200 << 30, CheckedAt: "2026-12-19T00:00:00Z"},
		Tier: LocalTierStandard, Shortfalls: []Shortfall{},
		Model:  MatchedModel{Name: "qwen3.5:4b", Label: "Qwen 3.5, 4B", SizeBytes: 3324173757, OnGPU: true},
		Ollama: OllamaInfo{Source: OllamaSourceNone, DownloadBytes: 1727167319},
		State:  LocalModelOff,
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"hardware":{"os":"linux","arch":"amd64","cpuName":"Example CPU 8-core","cpuCores":8,"ramBytes":`,
		`"gpus":[{"name":"Example GPU","kind":"nvidia","memoryBytes":`,
		`"freeDiskBytes":`, `"checkedAt":"`,
		`"tier":"standard"`, `"shortfalls":[]`,
		`"model":{"name":"qwen3.5:4b","label":"Qwen 3.5, 4B","sizeBytes":3324173757,"onGpu":true}`,
		`"ollama":{"source":"none","version":"","running":false,"downloadBytes":1727167319}`,
		`"state":"off"`, `"progress":{"doneBytes":0,"totalBytes":0}`, `"error":""`, `"slotId":0`,
	} {
		if !strings.Contains(string(b), want) {
			t.Errorf("view JSON lacks %s: %s", want, b)
		}
	}
	b, err = json.Marshal(Shortfall{Part: "ram", Message: "m", Have: 6, Need: 8})
	if err != nil || string(b) != `{"part":"ram","message":"m","have":6,"need":8}` {
		t.Errorf("shortfall JSON = %s, %v", b, err)
	}
}

// TestManagedSlotChecks: a new managed slot runs the check set; a new
// address after it passed does not run it again; a run cut short by a
// quit starts again.
func TestManagedSlotChecks(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	var mu sync.Mutex
	runs := 0
	c := checkerFunc(func(context.Context, ai.Doer) (float64, error) {
		mu.Lock()
		runs++
		mu.Unlock()
		return 0.9, nil
	})
	rs := NewRouterService(e.conn, e.sec, func(string, any) {}, ai.NewRouter(e.conn, e.sec, nil), c)
	t.Cleanup(func() { _ = rs.ServiceShutdown() })
	rs.router.SetManagedLive(func(string) bool { return true })
	count := func() int { mu.Lock(); defer mu.Unlock(); return runs }

	id, err := rs.putManagedSlot(ctx, "http://127.0.0.1:45678/v1", "qwen3.5:4b")
	if err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the check to pass", func() bool {
		sl, _ := rs.slot(ctx, id)
		return sl.Check.State == CheckPassed && sl.Status == SlotAvailable
	})
	if _, err := rs.putManagedSlot(ctx, "http://127.0.0.1:45679/v1", "qwen3.5:4b"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if n := count(); n != 1 {
		t.Errorf("check runs after a move = %d, want 1", n)
	}
	// A run the app quit during is left as running in the database.
	if err := rs.router.SetCheck(ctx, id, ai.CheckRunning, nil, time.Time{}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := rs.putManagedSlot(ctx, "http://127.0.0.1:45679/v1", "qwen3.5:4b"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the check to run again", func() bool { return count() == 2 })
}
