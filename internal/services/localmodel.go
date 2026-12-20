package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/DingVersion3/zelverra/internal/ai"
	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/desktop"
	"github.com/DingVersion3/zelverra/internal/localmodel"
	"github.com/DingVersion3/zelverra/internal/localmodel/hardware"
	"github.com/DingVersion3/zelverra/internal/localmodel/ollama"
)

// EventLocalModel fires on every change of the local model's state or
// download progress, with the whole LocalModelView as its data. Progress
// fires at most about four times a second.
const EventLocalModel = "localmodel:changed"

// LocalTier is where this computer's hardware falls for local models.
type LocalTier string

const (
	// LocalTierBelowMinimum: under 8 GB of memory, or not enough free disk
	// for Ollama, the model and 2 GB to spare. Local models are off and
	// the router uses free cloud models instead.
	LocalTierBelowMinimum LocalTier = "below_minimum"
	// LocalTierSmall: at or above the minimum, without a big enough GPU.
	// The small model runs on the processor.
	LocalTierSmall LocalTier = "small"
	// LocalTierStandard: a GPU with at least 8 GB. The standard model runs
	// on the GPU.
	LocalTierStandard LocalTier = "standard"
)

// GPUInfo is one graphics card the hardware check found.
type GPUInfo struct {
	Name string `json:"name"`
	// Kind is "nvidia", "amd", "intel" or "other".
	Kind string `json:"kind"`
	// MemoryBytes is the card's own memory; 0 when it could not be read.
	MemoryBytes int64 `json:"memoryBytes"`
}

// Hardware is the result of the hardware check.
type Hardware struct {
	OS       string `json:"os"`
	Arch     string `json:"arch"`
	CPUName  string `json:"cpuName"`
	CPUCores int    `json:"cpuCores"`
	RAMBytes int64  `json:"ramBytes"`
	// GPUs is never null; empty when none was found.
	GPUs []GPUInfo `json:"gpus"`
	// FreeDiskBytes is the free space where Zelverra keeps its data.
	FreeDiskBytes int64 `json:"freeDiskBytes"`
	// CheckedAt is when the check ran, RFC 3339.
	CheckedAt string `json:"checkedAt"`
}

// Shortfall is one part of the hardware below the minimum for local
// models.
type Shortfall struct {
	// Part is "ram", "disk" or "cpu".
	Part string `json:"part"`
	// Message says what fell short in plain words, for example "This
	// computer has 6 GB of memory; local models need 8 GB."
	Message string `json:"message"`
	// Have and Need are in bytes for ram and disk, cores for cpu.
	Have int64 `json:"have"`
	Need int64 `json:"need"`
}

// MatchedModel is the local model matched to the computer's tier.
type MatchedModel struct {
	// Name is the Ollama tag, for example "qwen3.5:9b".
	Name string `json:"name"`
	// Label is the name to show, for example "Qwen 3.5, 9B".
	Label string `json:"label"`
	// SizeBytes is the download size.
	SizeBytes int64 `json:"sizeBytes"`
	// OnGPU is true when the model runs on the GPU, false on the
	// processor.
	OnGPU bool `json:"onGpu"`
}

// OllamaSource is where the Ollama that runs the local model comes from.
type OllamaSource string

const (
	// OllamaSourceNone: Ollama is not installed, or not running.
	OllamaSourceNone OllamaSource = "none"
	// OllamaSourceExisting: the user's own Ollama is installed and
	// running. Zelverra only adds and removes its own models there: the
	// model, if the user didn't have it, and a copy of it set to an
	// 8192-token context, which the slot calls.
	OllamaSourceExisting OllamaSource = "existing"
	// OllamaSourcePrivate: Zelverra's private copy, inside its data
	// folder, run only while Zelverra runs, on localhost and a private
	// port. Removing the local model deletes it.
	OllamaSourcePrivate OllamaSource = "private"
)

// OllamaInfo describes the Ollama that runs the local model.
type OllamaInfo struct {
	Source OllamaSource `json:"source"`
	// Version is the running or pinned version; empty when Source is none
	// and nothing is known yet.
	Version string `json:"version"`
	Running bool   `json:"running"`
	// DownloadBytes is the size of the private copy to download; 0 when
	// Source is existing.
	DownloadBytes int64 `json:"downloadBytes"`
}

// LocalModelState is where the local model is in its life.
type LocalModelState string

const (
	// LocalModelOff: local models are off (never turned on, cancelled,
	// removed, or below the minimum).
	LocalModelOff LocalModelState = "off"
	// LocalModelNeedsApproval: Ollama is missing; waiting for the user to
	// approve downloading the private copy (TurnOn with approveOllama).
	LocalModelNeedsApproval LocalModelState = "needs_approval"
	// LocalModelDownloadingOllama: downloading and checking the private
	// Ollama copy. Progress counts its bytes.
	LocalModelDownloadingOllama LocalModelState = "downloading_ollama"
	// LocalModelDownloadingModel: downloading the model into Ollama.
	// Progress counts its bytes.
	LocalModelDownloadingModel LocalModelState = "downloading_model"
	// LocalModelReady: the model is installed and fills SlotID.
	LocalModelReady LocalModelState = "ready"
	// LocalModelFailed: the install failed; Error says why. TurnOn tries
	// again.
	LocalModelFailed LocalModelState = "failed"
	// LocalModelRemoving: deleting the model, and the private Ollama copy
	// with it.
	LocalModelRemoving LocalModelState = "removing"
)

// LocalProgress is how far the current download is. Both are 0 when no
// download runs.
type LocalProgress struct {
	DoneBytes  int64 `json:"doneBytes"`
	TotalBytes int64 `json:"totalBytes"`
}

// LocalModelView is everything on the Local model screen, and the data of
// EventLocalModel.
type LocalModelView struct {
	Hardware Hardware  `json:"hardware"`
	Tier     LocalTier `json:"tier"`
	// Shortfalls is never null; empty unless Tier is below_minimum.
	Shortfalls []Shortfall `json:"shortfalls"`
	// Model is the zero value when Tier is below_minimum.
	Model    MatchedModel    `json:"model"`
	Ollama   OllamaInfo      `json:"ollama"`
	State    LocalModelState `json:"state"`
	Progress LocalProgress   `json:"progress"`
	// Error says what went wrong in plain words; "" when nothing did.
	Error string `json:"error"`
	// SlotID is the Zelverra-managed AI slot the model fills; 0 when none.
	SlotID int64 `json:"slotId"`
}

// ErrBelowMinimum is returned by TurnOn when the computer is below the
// minimum for local models.
var ErrBelowMinimum = errors.New("this computer is below the minimum for local models")

// LocalContextLength is the context window, in tokens, the local model
// runs with: Ollama's default (4096) is too small for extraction prompts.
// The OpenAI-compatible API the slot uses can't set it per request, so it
// is saved in the model itself: the slot calls localModelName(model), a
// copy of the model made with num_ctx set (it shares the model's files,
// so nothing more downloads). This holds in the user's own Ollama, whose
// default Zelverra can't change, and in the private copy, which also runs
// with it as its default (OLLAMA_CONTEXT_LENGTH).
const LocalContextLength = ollama.DefaultContextLength

// localModelPrefix is the Ollama namespace of Zelverra's model copies.
const localModelPrefix = "zelverra/"

// localModelName is the name of base's copy with LocalContextLength
// saved in it, the model the slot calls: "qwen3.5:9b" becomes
// "zelverra/qwen3.5:9b". A namespace or host in base is folded into the
// model part, since Ollama names have one namespace. It fails when base
// is not a model name, or its copy's name would not be one (too long).
//
// Folding can give two bases one copy ("a/b:1" and "a-b:1" both become
// "zelverra/a-b:1"). That is safe: Zelverra only ever installs catalog
// models (localmodel.Named), whose copies' names a test keeps distinct,
// and the copy is checked against the model it was made from before use
// (checkCopy).
func localModelName(base string) (string, error) {
	if !ollama.ValidModelName(base) {
		return "", fmt.Errorf("name the copy of %q: %w", base, ollama.ErrBadModelName)
	}
	name, tag := base, "latest"
	if i := strings.LastIndex(base, ":"); i > strings.LastIndex(base, "/") {
		name, tag = base[:i], base[i+1:]
	}
	name = strings.TrimPrefix(name, "library/")
	derived := localModelPrefix + strings.NewReplacer("/", "-", ":", "-").Replace(name) + ":" + tag
	if !ollama.ValidModelName(derived) {
		return "", fmt.Errorf("name the copy of %q: %q: %w", base, derived, ollama.ErrBadModelName)
	}
	return derived, nil
}

// localModelParams are the Modelfile parameters of the slot's copy.
func localModelParams() map[string]any {
	return map[string]any{"num_ctx": LocalContextLength}
}

const (
	// localProgressEvery is the least time between progress-only events.
	localProgressEvery = 250 * time.Millisecond
	// localWarmTimeout bounds the warm-up request: loading a model on a
	// processor takes about a minute.
	localWarmTimeout = 10 * time.Minute
)

// localRecordKey is the settings row that remembers an installed local
// model across runs, as JSON (localRecord).
const localRecordKey = "localmodel.install"

// localRecord is what Zelverra remembers about the installed local model.
// It is saved once the model is ready and deleted when it is removed.
type localRecord struct {
	Enabled bool         `json:"enabled"`
	Source  OllamaSource `json:"source"`
	Model   string       `json:"model"`
	SlotID  int64        `json:"slotId"`
	// Port is the private copy's last port, tried first on the next run so
	// the slot's address usually stays the same.
	Port int `json:"port,omitempty"`
	// KeepModel: the user's own Ollama had the model before Zelverra was
	// turned on, so removing the local model leaves it there.
	KeepModel bool `json:"keepModel,omitempty"`
	// CopyDigest is the digest of the 8192-token copy as Zelverra made it.
	// Any program on this computer can replace a model in Ollama, for one
	// with a hostile system prompt: a copy whose digest differs at start-up
	// is checked and made again (ensureCopy). Empty in records saved
	// before it was kept.
	CopyDigest string `json:"copyDigest,omitempty"`
}

// localOllama is Zelverra's private Ollama copy (*ollama.Manager).
type localOllama interface {
	Install(ctx context.Context, opts ollama.InstallOptions, progress func(ollama.Progress)) error
	Start(ctx context.Context) (string, error)
	Stop() error
	Remove(ctx context.Context) error
	Installed() (bool, error)
	Addr() string
	PreferPort(port int)
	SetContextLength(tokens int)
	// OnExit's callback runs when the copy quits without Stop.
	OnExit(fn func())
}

// localSlots is the part of the router the local model uses: its one
// managed slot (*RouterService).
type localSlots interface {
	putManagedSlot(ctx context.Context, baseURL, model string) (int64, error)
	removeManagedSlot(ctx context.Context) error
	// managedLiveChanged: the slot stopped (or started) being live.
	managedLiveChanged()
}

// localDeps is what the service runs on besides the private copy. Tests
// replace them so nothing real is probed or downloaded.
type localDeps struct {
	detect       func(ctx context.Context, dataDir string) (hardware.Info, error)
	findExisting func(ctx context.Context) ollama.Existing
	assets       func(opts ollama.InstallOptions) ([]ollama.Asset, error)
	pull         func(ctx context.Context, addr, model string, progress func(done, total int64)) error
	create       func(ctx context.Context, addr, model, from string, params map[string]any) error
	has          func(ctx context.Context, addr, model string) (bool, error)
	del          func(ctx context.Context, addr, model string) error
	warm         func(ctx context.Context, addr, model string) error
	show         func(ctx context.Context, addr, model string) (ollama.ModelInfo, error)
	digest       func(ctx context.Context, addr, model string) (string, error)
	version      func(ctx context.Context, addr string) (string, error)
}

func realLocalDeps() localDeps {
	return localDeps{
		detect: hardware.Detect, findExisting: ollama.FindExisting, assets: ollama.Assets,
		pull: ollama.Pull, create: ollama.Create, has: ollama.Has, del: ollama.Delete, warm: ollama.Warm,
		show: ollama.Show, digest: ollama.Digest, version: ollama.ServerVersion,
	}
}

// localProbeEvery is how long a check that the user's own Ollama answers
// at the slot's address counts for (see managedLive).
const localProbeEvery = 10 * time.Second

// errPrivateStopped is the error when Zelverra's Ollama quits while in use.
const errPrivateStopped = "Zelverra's copy of Ollama stopped. Try again."

// localJob is a running install or start-up. The fields after done are
// set as it goes, under the service's mu, for the clean-up after a cancel
// or a failure.
type localJob struct {
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	source OllamaSource // "" until the job knows which Ollama it uses
	model  string
	// pulling: the job started pulling model into the user's own Ollama,
	// which did not have it before.
	pulling bool
	// created: the job started creating model's 8192-token copy
	// (localModelName) in the user's own Ollama.
	created bool
}

// LocalModelService serves the Local model screen: the hardware check, the
// tier and model matched to it, and installing, running and removing the
// model. If the user's own Ollama is running, the model goes into it;
// otherwise, with the user's approval, into Zelverra's private copy,
// which runs only while Zelverra runs. A copy of the installed model set
// to an 8192-token context fills one Zelverra-managed AI slot, first in
// the router's list.
type LocalModelService struct {
	q       *store.Queries
	slots   localSlots
	emit    Emitter
	dataDir string
	mgr     localOllama
	deps    localDeps

	// progressEvery is the least time between progress-only events;
	// shutdownWait bounds ServiceShutdown; cleanupWait bounds the
	// clean-up of a cancel or removal.
	progressEvery time.Duration
	shutdownWait  time.Duration
	cleanupWait   time.Duration

	// base ends at ServiceShutdown; every job and warm-up runs under it.
	base context.Context
	stop context.CancelFunc

	// probeMu serialises checks that the user's own Ollama still answers.
	probeMu sync.Mutex

	// op serialises TurnOn's decision, CancelInstall, Remove, the start-up
	// resume and "Remove all my data". Jobs never take it.
	op sync.Mutex
	// detectMu serialises hardware checks.
	detectMu sync.Mutex
	// emitMu keeps events in the order the view changed.
	emitMu sync.Mutex
	// warms counts running warm-up requests.
	warms sync.WaitGroup

	mu               sync.Mutex // guards the fields below
	info             hardware.Info
	checkedAt        time.Time
	detected         bool
	existing         ollama.Existing
	privateInstalled bool
	rec              localRecord
	state            LocalModelState
	progress         LocalProgress
	errMsg           string
	lastEmit         time.Time
	job              *localJob
	// last is the job that ended most recently, for the clean-up after
	// it failed.
	last *localJob
	// stopWarm cancels the running warm-up; nil when none runs.
	stopWarm context.CancelFunc
	// liveURL is the managed slot's base URL while the local model's
	// Ollama is confirmed running there, from liveSource; "" otherwise:
	// from app start until the resume confirms it, after a failure, a
	// crash, a removal or quitting. See managedLive.
	liveURL    string
	liveAddr   string // liveURL's Ollama, "host:port"
	liveSource OllamaSource
	// probeAt and probeOK are the last check that the user's own Ollama
	// answers at liveURL; probeEvery is how long one counts for
	// (localProbeEvery).
	probeAt    time.Time
	probeOK    bool
	probeEvery time.Duration
}

// NewLocalModelService returns the service. Its private Ollama copy lives
// in dataDir, Zelverra's data folder; the local model's slot is managed
// through router; emit receives EventLocalModel. Call ResumeLocalModel
// once the app starts.
func NewLocalModelService(ctx context.Context, db *sql.DB, router *RouterService, emit Emitter, dataDir string) (*LocalModelService, error) {
	mgr, err := ollama.New(dataDir)
	if err != nil {
		return nil, fmt.Errorf("local model: %w", err)
	}
	return newLocalModelService(ctx, db, router, emit, dataDir, mgr, realLocalDeps())
}

func newLocalModelService(ctx context.Context, db *sql.DB, slots localSlots, emit Emitter, dataDir string, mgr localOllama, deps localDeps) (*LocalModelService, error) {
	base, stop := context.WithCancel(context.Background())
	s := &LocalModelService{
		q: store.New(db), slots: slots, emit: emit, dataDir: dataDir, mgr: mgr, deps: deps,
		progressEvery: localProgressEvery, shutdownWait: desktop.QuitTimeout, cleanupWait: 30 * time.Second,
		probeEvery: localProbeEvery,
		base:       base, stop: stop, state: LocalModelOff,
	}
	mgr.SetContextLength(LocalContextLength)
	mgr.OnExit(s.privateExited)
	rec, err := s.loadRecord(ctx)
	if err != nil {
		stop()
		return nil, err
	}
	s.rec = rec
	if rec.Enabled {
		s.state = LocalModelReady
	}
	return s, nil
}

// ResumeLocalModel brings an installed local model back when the app
// starts: it starts the private copy in the background and points the
// managed slot at its new address, or checks that the user's own Ollama
// is running; makes the model's 8192-token copy again if it is gone (see
// ensureCopy); then warms the model up. It does
// nothing when local models are off. (A function, not a method, so it is
// not bound to the frontend.)
func ResumeLocalModel(s *LocalModelService) { s.resume() }

// LocalModelLive is the managed slot's liveness gate, for
// ai.Router.SetManagedLive: live(baseURL) reports whether the local model's
// Ollama is confirmed running at baseURL now. The slot's address is a port
// on 127.0.0.1, and the private copy keeps its port from run to run so the
// slot's check result stays valid; that also makes the port predictable,
// and any program on this computer can listen on it whenever Zelverra's
// Ollama is not. This gate is what makes that safe: nothing is sent to the
// address unless the Ollama there is the one Zelverra started or checked.
func LocalModelLive(s *LocalModelService) func(baseURL string) bool { return s.managedLive }

// managedLive: see LocalModelLive. The private copy counts while the
// manager's running copy is at that address (its exit watch clears it the
// moment it quits); the user's own Ollama while it answered with its
// version within localProbeEvery.
func (s *LocalModelService) managedLive(baseURL string) bool {
	s.mu.Lock()
	live, addr, src := s.liveURL, s.liveAddr, s.liveSource
	quitting := s.base.Err() != nil
	s.mu.Unlock()
	if quitting || live == "" || live != baseURL {
		return false
	}
	switch src {
	case OllamaSourcePrivate:
		return s.mgr.Addr() == addr
	case OllamaSourceExisting:
		return s.existingAnswers(live, addr)
	}
	return false
}

// existingAnswers reports whether the user's own Ollama answered at addr
// within localProbeEvery, asking it again if not. This is weaker than the
// private copy's check: Zelverra didn't start it, so all it can know is
// that something answers there as Ollama. It keeps the slot from being
// used while the user's Ollama is down, when its port is free for anyone.
func (s *LocalModelService) existingAnswers(live, addr string) bool {
	s.probeMu.Lock()
	defer s.probeMu.Unlock()
	s.mu.Lock()
	fresh, ok := nowFunc().Sub(s.probeAt) < s.probeEvery, s.probeOK
	s.mu.Unlock()
	if fresh {
		return ok
	}
	ctx, cancel := context.WithTimeout(s.base, 2*time.Second)
	v, err := s.deps.version(ctx, addr)
	cancel()
	now := err == nil && v != ""
	s.mu.Lock()
	if s.liveURL != live {
		s.mu.Unlock()
		return false
	}
	s.probeAt, s.probeOK = nowFunc(), now
	s.existing.Running = now
	s.mu.Unlock()
	if now != ok {
		// Not from here: the router's slot view asks managedLive.
		go func() {
			s.slots.managedLiveChanged()
			s.changed(true)
		}()
	}
	return now
}

// setLive records that source's Ollama is confirmed running at addr, just
// before the managed slot is pointed there. It reports false, leaving the
// slot out of use, when the private copy has quit already.
func (s *LocalModelService) setLive(source OllamaSource, addr string) bool {
	// As putManagedSlot saves it, so it compares equal to the slot's.
	url, err := ai.CheckBaseURL(slotURL(addr))
	if err != nil {
		return false
	}
	s.mu.Lock()
	s.liveURL, s.liveAddr, s.liveSource = url, addr, source
	s.probeAt, s.probeOK = nowFunc(), true
	s.mu.Unlock()
	// Checked after liveURL is set: a copy that quits from here on is
	// seen by privateExited.
	if source == OllamaSourcePrivate && s.mgr.Addr() != addr {
		s.clearLive()
		return false
	}
	return true
}

// clearLive takes the managed slot out of use.
func (s *LocalModelService) clearLive() {
	s.mu.Lock()
	was := s.liveURL != ""
	s.liveURL, s.liveAddr, s.liveSource, s.probeOK = "", "", "", false
	s.mu.Unlock()
	if was {
		s.slots.managedLiveChanged()
	}
}

// privateExited runs when Zelverra's Ollama quits without being stopped:
// it crashed or was killed. Another program could take its port, so the
// slot goes out of use at once, and the state moves to failed.
func (s *LocalModelService) privateExited() {
	s.mu.Lock()
	inUse := s.liveSource == OllamaSourcePrivate && s.liveURL != ""
	quitting := s.base.Err() != nil
	s.mu.Unlock()
	if !inUse || quitting {
		return
	}
	log.Printf("local model: Zelverra's Ollama stopped unexpectedly")
	s.setState(LocalModelFailed, LocalProgress{}, errPrivateStopped)
}

func (s *LocalModelService) loadRecord(ctx context.Context) (localRecord, error) {
	v, err := s.q.GetSetting(ctx, localRecordKey)
	if errors.Is(err, sql.ErrNoRows) {
		return localRecord{}, nil
	}
	if err != nil {
		return localRecord{}, fmt.Errorf("read the local model setting: %w", err)
	}
	var rec localRecord
	if err := json.Unmarshal([]byte(v), &rec); err != nil {
		log.Printf("local model: the saved setting is unreadable; local models start off: %v", err)
		return localRecord{}, nil
	}
	if !rec.Enabled || rec.Model == "" || (rec.Source != OllamaSourceExisting && rec.Source != OllamaSourcePrivate) {
		return localRecord{}, nil
	}
	if _, err := localModelName(rec.Model); err != nil {
		// Only Zelverra writes it, so a bad name means it was tampered
		// with: never pass it on to Ollama.
		log.Printf("local model: the saved setting names no valid model; local models start off")
		return localRecord{}, nil
	}
	return rec, nil
}

func (s *LocalModelService) saveRecord(ctx context.Context, rec localRecord) error {
	b, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("save the local model setting: %w", err)
	}
	if err := s.q.UpsertSetting(ctx, store.UpsertSettingParams{Key: localRecordKey, Value: string(b)}); err != nil {
		return fmt.Errorf("save the local model setting: %w", err)
	}
	s.mu.Lock()
	s.rec = rec
	s.mu.Unlock()
	return nil
}

func (s *LocalModelService) clearRecord(ctx context.Context) error {
	if err := s.q.DeleteSetting(ctx, localRecordKey); err != nil {
		return fmt.Errorf("clear the local model setting: %w", err)
	}
	s.mu.Lock()
	s.rec = localRecord{}
	s.mu.Unlock()
	return nil
}

// refresh runs the hardware check and looks for Ollama when force is set
// or nothing has been checked yet.
func (s *LocalModelService) refresh(ctx context.Context, force bool) error {
	s.detectMu.Lock()
	defer s.detectMu.Unlock()
	s.mu.Lock()
	need := force || !s.detected
	s.mu.Unlock()
	if !need {
		return nil
	}
	info, err := s.deps.detect(ctx, s.dataDir)
	if err != nil {
		return fmt.Errorf("check the hardware: %w", err)
	}
	existing := s.deps.findExisting(ctx)
	installed := s.privateCopyInstalled()
	s.mu.Lock()
	s.info, s.checkedAt, s.detected = info, nowFunc(), true
	s.existing, s.privateInstalled = existing, installed
	s.mu.Unlock()
	return nil
}

func (s *LocalModelService) privateCopyInstalled() bool {
	ok, err := s.mgr.Installed()
	if err != nil {
		if !errors.Is(err, ollama.ErrUnsupportedPlatform) {
			log.Printf("local model: check the private Ollama: %s", s.scrub(err))
		}
		return false
	}
	return ok
}

// GetLocalModel returns the Local model screen's view. The first call runs
// the hardware check.
func (s *LocalModelService) GetLocalModel(ctx context.Context) (LocalModelView, error) {
	if err := s.refresh(ctx, false); err != nil {
		return LocalModelView{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.viewLocked(), nil
}

// RecheckHardware runs the hardware check again (after adding memory or
// freeing disk space), looks for Ollama again, and returns the view with
// the new tier and model.
func (s *LocalModelService) RecheckHardware(ctx context.Context) (LocalModelView, error) {
	if err := s.refresh(ctx, true); err != nil {
		return LocalModelView{}, err
	}
	return s.changed(true), nil
}

// installOptionsLocked picks the release files for this computer's GPUs.
// s.mu must be held.
func (s *LocalModelService) installOptionsLocked() ollama.InstallOptions {
	var opts ollama.InstallOptions
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		return opts
	}
	for _, g := range s.info.GPUs {
		if g.Kind == hardware.GPUAMD {
			opts.AMD = true
		}
	}
	return opts
}

// ollamaDownloadLocked is the size of the private copy's download and
// the disk it needs; 0 when an Ollama is there to use. s.mu must be held.
func (s *LocalModelService) ollamaDownloadLocked() (download, disk int64) {
	if s.sourceLocked() != OllamaSourceNone {
		return 0, 0
	}
	assets, err := s.deps.assets(s.installOptionsLocked())
	if err != nil {
		return 0, 0
	}
	for _, a := range assets {
		download += a.Size
	}
	return download, ollama.DiskNeeded(assets)
}

// sourceLocked says which Ollama runs, or would run, the local model.
// s.mu must be held.
func (s *LocalModelService) sourceLocked() OllamaSource {
	switch {
	case s.job != nil && s.job.source != "":
		return s.job.source
	case s.rec.Enabled:
		return s.rec.Source
	case s.privateInstalled:
		// Approved and downloaded earlier: used before the user's own.
		return OllamaSourcePrivate
	case s.existing.Running:
		return OllamaSourceExisting
	}
	return OllamaSourceNone
}

// tierLocked works out the tier and the model: the installed one, or the
// one matched to the tier. The disk check counts only what is still to
// download. s.mu must be held.
func (s *LocalModelService) tierLocked() (hardware.TierName, []hardware.Shortfall, localmodel.Model) {
	if s.rec.Enabled {
		model, ok := localmodel.Named(s.rec.Model)
		if !ok {
			model = localmodel.Model{Name: s.rec.Model, Label: s.rec.Model}
		}
		tier, short := hardware.Tier(s.info, hardware.NeedDiskBytes(0, 0))
		// One tag can serve two tiers (Standard runs Qwen 3.5 4B on the
		// GPU, Small on the processor), so the tag alone cannot say where
		// it runs: the tier's own model does, when it is the one installed.
		if m, ok := localmodel.ForTier(tier); ok && m.Name == model.Name {
			model = m
		}
		return tier, short, model
	}
	// The tier picks the model, and the model's size decides the disk
	// check: match by memory and GPU first, then check the disk for that
	// model (the small one when memory falls short, to list every
	// shortfall).
	first, _ := hardware.Tier(s.info, 0)
	model, ok := localmodel.ForTier(first)
	if !ok {
		model, _ = localmodel.ForTier(hardware.TierSmall)
	}
	_, ollamaDisk := s.ollamaDownloadLocked()
	tier, short := hardware.Tier(s.info, hardware.NeedDiskBytes(uint64(ollamaDisk), uint64(model.SizeBytes)))
	if tier == hardware.TierBelowMinimum {
		return tier, short, localmodel.Model{}
	}
	return tier, short, model
}

// viewBytes converts a size for the view, whose sizes are int64: one
// past math.MaxInt64 would turn negative, so it stops there.
func viewBytes(n uint64) int64 {
	if n > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(n)
}

// viewLocked builds the view. s.mu must be held.
func (s *LocalModelService) viewLocked() LocalModelView {
	tier, short, model := s.tierLocked()
	v := LocalModelView{
		Hardware: Hardware{
			OS: s.info.OS, Arch: s.info.Arch, CPUName: s.info.CPUName, CPUCores: s.info.CPUCores,
			RAMBytes: viewBytes(s.info.TotalRAMBytes), GPUs: []GPUInfo{},
		},
		Tier:       LocalTier(tier),
		Shortfalls: []Shortfall{},
		Model:      MatchedModel{Name: model.Name, Label: model.Label, SizeBytes: model.SizeBytes, OnGPU: model.OnGPU},
		State:      s.state,
		Progress:   s.progress,
		Error:      s.errMsg,
	}
	if !s.checkedAt.IsZero() {
		v.Hardware.CheckedAt = s.checkedAt.UTC().Format(time.RFC3339)
	}
	if s.info.DiskKnown {
		v.Hardware.FreeDiskBytes = viewBytes(s.info.DiskFreeBytes)
	}
	for _, g := range s.info.GPUs {
		v.Hardware.GPUs = append(v.Hardware.GPUs, GPUInfo{Name: g.Name, Kind: string(g.Kind), MemoryBytes: viewBytes(g.MemoryBytes)})
	}
	for _, sf := range short {
		v.Shortfalls = append(v.Shortfalls, Shortfall{Part: sf.Part, Message: sf.Message, Have: viewBytes(sf.Have), Need: viewBytes(sf.Need)})
	}
	switch src := s.sourceLocked(); src {
	case OllamaSourcePrivate:
		v.Ollama = OllamaInfo{Source: src, Version: ollama.PinnedVersion, Running: s.mgr.Addr() != ""}
	case OllamaSourceExisting:
		v.Ollama = OllamaInfo{Source: src, Version: s.existing.Version, Running: s.existing.Running}
	default:
		download, _ := s.ollamaDownloadLocked()
		v.Ollama = OllamaInfo{Source: OllamaSourceNone, DownloadBytes: download}
	}
	if s.rec.Enabled {
		v.SlotID = s.rec.SlotID
	}
	return v
}

// changed fires EventLocalModel with the view as it is now and returns
// it. A progress-only change (force false) fires at most once per
// progressEvery.
func (s *LocalModelService) changed(force bool) LocalModelView {
	s.emitMu.Lock()
	defer s.emitMu.Unlock()
	s.mu.Lock()
	v := s.viewLocked()
	now := time.Now()
	send := force || now.Sub(s.lastEmit) >= s.progressEvery
	if send {
		s.lastEmit = now
	}
	s.mu.Unlock()
	if send && s.emit != nil {
		s.emit(EventLocalModel, v)
	}
	return v
}

// setState changes the state and fires the event. Any state but ready
// takes the managed slot out of use.
func (s *LocalModelService) setState(state LocalModelState, progress LocalProgress, errMsg string) LocalModelView {
	if state != LocalModelReady {
		s.clearLive()
	}
	s.mu.Lock()
	s.state, s.progress, s.errMsg = state, progress, errMsg
	s.mu.Unlock()
	return s.changed(true)
}

// readyIfLive moves to ready, unless the managed slot went out of use
// meanwhile (Zelverra's Ollama quit): then the state is failed already.
func (s *LocalModelService) readyIfLive() bool {
	s.mu.Lock()
	live := s.liveURL != ""
	if live {
		s.state, s.progress, s.errMsg = LocalModelReady, LocalProgress{}, ""
	}
	s.mu.Unlock()
	s.changed(true)
	return live
}

// settled reports whether TurnOn leaves the state alone.
func settled(state LocalModelState) bool {
	switch state {
	case LocalModelDownloadingOllama, LocalModelDownloadingModel, LocalModelReady, LocalModelRemoving:
		return true
	}
	return false
}

// localPlan is what an install does.
type localPlan struct {
	model   localmodel.Model
	private bool   // run the model in the private copy
	install bool   // download the private copy first
	addr    string // the user's own Ollama, when not private
	opts    ollama.InstallOptions
}

// TurnOn turns local models on. When Ollama is missing and approveOllama
// is false, nothing downloads: the view comes back in needs_approval, for
// the screen to ask. Otherwise the install starts in the background and
// the view comes back in downloading_ollama (private copy) or
// downloading_model (existing Ollama); EventLocalModel follows it to
// ready or failed. While an install runs, or once ready, TurnOn returns
// the view unchanged. Below the minimum it returns ErrBelowMinimum.
func (s *LocalModelService) TurnOn(ctx context.Context, approveOllama bool) (LocalModelView, error) {
	if err := s.refresh(ctx, false); err != nil {
		return LocalModelView{}, err
	}
	s.op.Lock()
	defer s.op.Unlock()
	s.mu.Lock()
	if settled(s.state) {
		v := s.viewLocked()
		s.mu.Unlock()
		return v, nil
	}
	s.mu.Unlock()

	// Look again: the user's Ollama may have started or stopped since.
	existing := s.deps.findExisting(ctx)
	installed := s.privateCopyInstalled()

	s.mu.Lock()
	s.existing, s.privateInstalled = existing, installed
	tier, _, model := s.tierLocked()
	if tier == hardware.TierBelowMinimum {
		s.mu.Unlock()
		return LocalModelView{}, ErrBelowMinimum
	}
	plan := localPlan{model: model, opts: s.installOptionsLocked()}
	switch {
	case installed:
		plan.private = true
	case existing.Running:
		plan.addr = existing.Addr
	case !approveOllama:
		s.mu.Unlock()
		return s.setState(LocalModelNeedsApproval, LocalProgress{}, ""), nil
	default:
		plan.private, plan.install = true, true
	}
	if plan.install {
		download, _ := s.ollamaDownloadLocked()
		s.state, s.progress = LocalModelDownloadingOllama, LocalProgress{TotalBytes: download}
	} else {
		s.state, s.progress = LocalModelDownloadingModel, LocalProgress{TotalBytes: model.SizeBytes}
	}
	s.errMsg = ""
	job := s.newJobLocked(model.Name)
	s.mu.Unlock()
	v := s.changed(true)
	go s.install(job, plan)
	return v, nil
}

// newJobLocked starts tracking a job. s.mu must be held.
func (s *LocalModelService) newJobLocked(model string) *localJob {
	ctx, cancel := context.WithCancel(s.base)
	job := &localJob{ctx: ctx, cancel: cancel, done: make(chan struct{}), model: model}
	s.job = job
	return job
}

// finishJob ends a job's tracking.
func (s *LocalModelService) finishJob(job *localJob) {
	s.mu.Lock()
	if s.job == job {
		s.job = nil
	}
	s.last = job
	s.mu.Unlock()
	job.cancel()
	close(job.done)
}

// stopJob cancels the running job, if any, and waits for it to end.
func (s *LocalModelService) stopJob() {
	s.mu.Lock()
	job := s.job
	s.mu.Unlock()
	if job == nil {
		return
	}
	job.cancel()
	<-job.done
}

// warmUp loads the model in the background, so the first real request
// is not the one that waits for it. It is best-effort: nothing waits for
// it, a failure is only logged, and quitting or removing cancels it.
func (s *LocalModelService) warmUp(addr, model string) {
	s.mu.Lock()
	if s.stopWarm != nil {
		s.stopWarm()
	}
	if s.base.Err() != nil || s.deps.warm == nil {
		s.stopWarm = nil
		s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithTimeout(s.base, localWarmTimeout)
	s.stopWarm = cancel
	s.warms.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.warms.Done()
		defer cancel()
		if err := s.deps.warm(ctx, addr, model); err != nil && ctx.Err() == nil {
			log.Printf("local model: warm up the model: %s", s.scrub(err))
		}
	}()
}

// cancelWarm cancels a running warm-up and waits for it to end.
func (s *LocalModelService) cancelWarm() {
	s.mu.Lock()
	if s.stopWarm != nil {
		s.stopWarm()
		s.stopWarm = nil
	}
	s.mu.Unlock()
	s.warms.Wait()
}

// progressFor returns a progress callback for a download in state.
func (s *LocalModelService) progressFor(state LocalModelState) func(done, total int64) {
	return func(done, total int64) {
		s.mu.Lock()
		if s.state != state {
			s.mu.Unlock()
			return
		}
		s.progress = LocalProgress{DoneBytes: min(done, total), TotalBytes: total}
		s.mu.Unlock()
		s.changed(false)
	}
}

// install runs a TurnOn in the background.
func (s *LocalModelService) install(job *localJob, plan localPlan) {
	defer s.finishJob(job)
	ctx := job.ctx
	addr := plan.addr
	if plan.private {
		if plan.install {
			progress := s.progressFor(LocalModelDownloadingOllama)
			err := s.mgr.Install(ctx, plan.opts, func(p ollama.Progress) {
				if p.Stage == ollama.StageDownload {
					progress(p.Done, p.Total)
				}
			})
			if err != nil {
				s.fail(ctx, installError(err), "install the private Ollama", err)
				return
			}
		}
		s.mu.Lock()
		s.privateInstalled = true
		job.source = OllamaSourcePrivate
		s.state, s.progress = LocalModelDownloadingModel, LocalProgress{TotalBytes: plan.model.SizeBytes}
		port := s.rec.Port
		s.mu.Unlock()
		s.changed(true)
		s.mgr.PreferPort(port)
		var err error
		if addr, err = s.mgr.Start(ctx); err != nil {
			s.fail(ctx, "Zelverra's copy of Ollama didn't start. Try again.", "start the private Ollama", err)
			return
		}
	} else {
		s.mu.Lock()
		job.source = OllamaSourceExisting
		s.mu.Unlock()
	}
	s.changed(true) // the Ollama in use, and running

	had, err := s.deps.has(ctx, addr, plan.model.Name)
	if err != nil {
		s.fail(ctx, "Zelverra couldn't reach Ollama. Try again.", "list the models in Ollama", err)
		return
	}
	s.mu.Lock()
	job.pulling = !plan.private && !had
	old := s.rec
	s.mu.Unlock()
	if err := s.deps.pull(ctx, addr, plan.model.Name, s.progressFor(LocalModelDownloadingModel)); err != nil {
		s.fail(ctx, pullError(err), "download the model", err)
		return
	}
	if ctx.Err() != nil {
		return
	}
	derived, err := localModelName(plan.model.Name)
	if err != nil {
		s.fail(ctx, errCreateModel, "name the local model's copy", err)
		return
	}
	s.mu.Lock()
	job.created = !plan.private
	s.mu.Unlock()
	if err := s.deps.create(ctx, addr, derived, plan.model.Name, localModelParams()); err != nil {
		s.fail(ctx, errCreateModel, "create the local model's copy in Ollama", err)
		return
	}
	digest, err := s.checkCopy(ctx, addr, plan.model.Name, "")
	if err != nil {
		s.fail(ctx, errCreateModel, "check the local model's copy in Ollama", err)
		return
	}
	source := OllamaSourceExisting
	if plan.private {
		source = OllamaSourcePrivate
	}
	if !s.setLive(source, addr) {
		s.fail(ctx, errPrivateStopped, "start the private Ollama", errors.New("it quit"))
		return
	}
	id, err := s.slots.putManagedSlot(ctx, slotURL(addr), derived)
	if err != nil {
		s.fail(ctx, "The model is downloaded, but its AI slot couldn't be saved. Try again.", "save the local model slot", err)
		return
	}

	rec := localRecord{Enabled: true, Source: OllamaSourceExisting, Model: plan.model.Name, SlotID: id, CopyDigest: digest}
	if plan.private {
		rec.Source, rec.Port = OllamaSourcePrivate, portOf(addr)
	} else {
		rec.KeepModel = had
		if old.Enabled && old.Source == OllamaSourceExisting && old.Model == plan.model.Name {
			// had is true because an earlier turn-on pulled it.
			rec.KeepModel = old.KeepModel
		}
	}
	if err := s.saveRecord(context.WithoutCancel(ctx), rec); err != nil {
		s.fail(ctx, "The model is downloaded, but Zelverra couldn't save that it is on. Try again.", "save the local model setting", err)
		return
	}
	s.mu.Lock()
	job.pulling, job.created = false, false // the record has the models now
	s.mu.Unlock()
	if ctx.Err() != nil {
		return // CancelInstall removes it all again
	}
	if !s.readyIfLive() {
		return // Zelverra's Ollama quit: privateExited set failed
	}
	s.warmUp(addr, derived)
}

// fail moves to failed with msg for the user, and logs what went wrong
// without personal data. A cancelled job (CancelInstall, Remove, quitting)
// fails quietly: its canceller sets the state.
func (s *LocalModelService) fail(ctx context.Context, msg, step string, err error) {
	if ctx.Err() != nil {
		return
	}
	log.Printf("local model: %s: %s", step, s.scrub(err))
	s.setState(LocalModelFailed, LocalProgress{}, msg)
}

// scrub turns an error into log text without the user's folder names:
// paths under the home folder hold their user name.
func (s *LocalModelService) scrub(err error) string {
	msg := err.Error()
	if s.dataDir != "" {
		msg = strings.ReplaceAll(msg, s.dataDir, "<data folder>")
	}
	if home, herr := os.UserHomeDir(); herr == nil && len(home) > 1 {
		msg = strings.ReplaceAll(msg, home, "~")
	}
	return msg
}

// installError says in plain words why the private copy didn't install.
func installError(err error) string {
	switch {
	case errors.Is(err, ollama.ErrDiskFull):
		return "The disk filled up while downloading Ollama. Free some space and try again."
	case errors.Is(err, ollama.ErrHashMismatch), errors.Is(err, ollama.ErrSizeMismatch):
		return "The Ollama download didn't pass its safety check, so it was deleted. Try again."
	case errors.Is(err, ollama.ErrUnsafeArchive), errors.Is(err, ollama.ErrArchiveTooLarge):
		return "The Ollama download looked unsafe, so it was deleted. Try again later."
	case errors.Is(err, ollama.ErrUnsupportedPlatform):
		return "Ollama has no version for this kind of computer."
	case errors.Is(err, ollama.ErrBusy), errors.Is(err, ollama.ErrRunning):
		return "Zelverra's copy of Ollama is busy. Try again in a moment."
	case errors.Is(err, ollama.ErrUnsafeFolder):
		return "Zelverra's folder for Ollama is a link or a file, not a normal folder, so nothing was installed into it."
	}
	return "Ollama couldn't be downloaded. Check your internet connection and try again."
}

// pullError says in plain words why the model didn't download.
func pullError(err error) string {
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "no space") || strings.Contains(msg, "disk full") || strings.Contains(msg, "not enough space") {
		return "There isn't enough free disk space for the model. Free some space and try again."
	}
	return "The model couldn't be downloaded. Check your internet connection and try again."
}

// slotURL is the OpenAI-compatible base URL of the Ollama at addr.
func slotURL(addr string) string { return "http://" + addr + "/v1" }

// portOf returns addr's port, or 0.
func portOf(addr string) int {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(p)
	return n
}

// errCreateModel is the error when Ollama won't make the model's copy with
// the bigger context.
const errCreateModel = "The model is downloaded, but Ollama couldn't set it up for Zelverra. Try again."

// errOwnOllamaDown is the start-up error when the local model lives in the
// user's own Ollama and it isn't running.
const errOwnOllamaDown = "Your Ollama isn't running. Start it, or remove the local model and turn it on again to use Zelverra's own copy."

// resume starts the installed model's Ollama at app start; see
// ResumeLocalModel.
func (s *LocalModelService) resume() {
	s.op.Lock()
	defer s.op.Unlock()
	s.mu.Lock()
	rec := s.rec
	if !rec.Enabled || s.job != nil || s.base.Err() != nil {
		s.mu.Unlock()
		return
	}
	job := s.newJobLocked(rec.Model)
	job.source = rec.Source
	s.mu.Unlock()
	go s.resumeJob(job, rec)
}

func (s *LocalModelService) resumeJob(job *localJob, rec localRecord) {
	defer s.finishJob(job)
	ctx := job.ctx
	var addr string
	switch rec.Source {
	case OllamaSourcePrivate:
		s.mgr.PreferPort(rec.Port)
		var err error
		addr, err = s.mgr.Start(ctx)
		s.mu.Lock()
		s.privateInstalled = !errors.Is(err, ollama.ErrNotInstalled)
		s.mu.Unlock()
		if errors.Is(err, ollama.ErrNotInstalled) {
			s.fail(ctx, "Zelverra's copy of Ollama is missing. Try again to download it.", "start the private Ollama", err)
			return
		}
		if err != nil {
			s.fail(ctx, "Zelverra's copy of Ollama didn't start. Try again.", "start the private Ollama", err)
			return
		}
	default:
		e := s.deps.findExisting(ctx)
		s.mu.Lock()
		s.existing = e
		s.mu.Unlock()
		if !e.Running {
			s.fail(ctx, errOwnOllamaDown, "find the user's Ollama", errors.New("it is not running"))
			return
		}
		addr = e.Addr
	}
	digest, ok := s.ensureCopy(ctx, addr, rec)
	if !ok {
		return
	}
	derived, err := localModelName(rec.Model)
	if err != nil {
		s.fail(ctx, errCreateModel, "name the local model's copy", err)
		return
	}
	if !s.setLive(rec.Source, addr) {
		s.fail(ctx, errPrivateStopped, "start the private Ollama", errors.New("it quit"))
		return
	}
	id, err := s.slots.putManagedSlot(ctx, slotURL(addr), derived)
	if err != nil {
		s.fail(ctx, "The local model's AI slot couldn't be saved. Try again.", "save the local model slot", err)
		return
	}
	next := rec
	next.SlotID, next.CopyDigest = id, digest
	if rec.Source == OllamaSourcePrivate {
		next.Port = portOf(addr)
	}
	if next != rec {
		if err := s.saveRecord(context.WithoutCancel(ctx), next); err != nil {
			log.Printf("local model: %v", err)
		}
	}
	if ctx.Err() != nil {
		return
	}
	if !s.readyIfLive() {
		return // Zelverra's Ollama quit: privateExited set failed
	}
	s.warmUp(addr, derived)
}

// ensureCopy checks at start-up that the Ollama at addr has the model's
// 8192-token copy as Zelverra made it (checkCopy), and makes it again from
// the model if it is gone (the user deleted it, or an older Zelverra
// installed only the model) or was changed (any program on this computer
// can replace it, say with a hostile system prompt). It never pulls: with
// the model gone too, it fails and TurnOn downloads it again. It returns
// the copy's digest and whether the copy is there and sound; if not, the
// state is failed.
func (s *LocalModelService) ensureCopy(ctx context.Context, addr string, rec localRecord) (string, bool) {
	reach, gone := "Zelverra couldn't reach your Ollama. Try again.", "Your Ollama no longer has the local model. Try again to download it."
	if rec.Source == OllamaSourcePrivate {
		reach, gone = "Zelverra couldn't reach its copy of Ollama. Try again.", "Zelverra's copy of Ollama no longer has the local model. Try again to download it."
	}
	derived, err := localModelName(rec.Model)
	if err != nil {
		s.fail(ctx, errCreateModel, "name the local model's copy", err)
		return "", false
	}
	have, err := s.deps.has(ctx, addr, derived)
	if err != nil {
		s.fail(ctx, reach, "list the models in Ollama", err)
		return "", false
	}
	had, err := s.deps.has(ctx, addr, rec.Model)
	if err != nil {
		s.fail(ctx, reach, "list the models in Ollama", err)
		return "", false
	}
	switch {
	case have && had:
		digest, err := s.checkCopy(ctx, addr, rec.Model, rec.CopyDigest)
		if err == nil {
			return digest, true
		}
		if ctx.Err() != nil {
			return "", false
		}
		log.Printf("local model: the local model's copy in Ollama was changed; making it again: %s", s.scrub(err))
	case have && rec.CopyDigest != "":
		// The model itself was deleted, but its copy (which shares its
		// files) is there: with nothing to compare it to, only its
		// digest can say it is still the one Zelverra made.
		if digest, err := s.deps.digest(ctx, addr, derived); err == nil && digest == rec.CopyDigest {
			return digest, true
		}
	}
	if !had {
		s.fail(ctx, gone, "find the model in Ollama", errors.New("the model is gone"))
		return "", false
	}
	if err := s.deps.create(ctx, addr, derived, rec.Model, localModelParams()); err != nil {
		s.fail(ctx, errCreateModel, "create the local model's copy in Ollama", err)
		return "", false
	}
	digest, err := s.checkCopy(ctx, addr, rec.Model, "")
	if err != nil {
		s.fail(ctx, errCreateModel, "check the local model's copy in Ollama", err)
		return "", false
	}
	return digest, true
}

// checkCopy checks that base's 8192-token copy in the Ollama at addr is
// what Zelverra makes: its digest is want (when want is set), and it
// answers as base does, with num_ctx 8192 on top: the same template,
// system prompt, saved messages, adapters and other parameters. It
// returns the copy's digest.
func (s *LocalModelService) checkCopy(ctx context.Context, addr, base, want string) (string, error) {
	derived, err := localModelName(base)
	if err != nil {
		return "", err
	}
	digest, err := s.deps.digest(ctx, addr, derived)
	if err != nil {
		return "", fmt.Errorf("read the copy's digest: %w", err)
	}
	if want != "" && digest != want {
		return "", errors.New("the copy's digest is not the one Zelverra made")
	}
	baseInfo, err := s.deps.show(ctx, addr, base)
	if err != nil {
		return "", fmt.Errorf("read the model's settings: %w", err)
	}
	copyInfo, err := s.deps.show(ctx, addr, derived)
	if err != nil {
		return "", fmt.Errorf("read the copy's settings: %w", err)
	}
	if why := copyDiffers(baseInfo, copyInfo); why != "" {
		return "", fmt.Errorf("the copy %s", why)
	}
	return digest, nil
}

// copyDiffers says how cp is not base with LocalContextLength on top, or
// "" when it is.
func copyDiffers(base, cp ollama.ModelInfo) string {
	if got := cp.Parameters["num_ctx"]; len(got) != 1 || got[0] != strconv.Itoa(LocalContextLength) {
		return fmt.Sprintf("has num_ctx %q, not %d", got, LocalContextLength)
	}
	for name, values := range cp.Parameters {
		if name != "num_ctx" && !slices.Equal(values, base.Parameters[name]) {
			return "has parameter " + name + " set differently"
		}
	}
	for name := range base.Parameters {
		if _, ok := cp.Parameters[name]; !ok && name != "num_ctx" {
			return "lacks parameter " + name
		}
	}
	switch {
	case cp.Template != base.Template:
		return "has another template"
	case cp.System != base.System:
		return "has another system prompt"
	case !slices.Equal(cp.Messages, base.Messages):
		return "has other saved messages"
	case !slices.Equal(cp.Adapters, base.Adapters):
		return "has other adapters"
	}
	return ""
}

// CancelInstall stops a running install, deletes what it added (the
// partly downloaded model, Zelverra's private Ollama copy, the AI slot)
// and returns to off. From needs_approval or failed it also returns to
// off, deleting what an earlier try left. It does nothing once the model
// is ready (use Remove).
func (s *LocalModelService) CancelInstall(ctx context.Context) (LocalModelView, error) {
	s.op.Lock()
	defer s.op.Unlock()
	s.mu.Lock()
	state := s.state
	s.mu.Unlock()
	switch state {
	case LocalModelReady, LocalModelOff, LocalModelRemoving:
		return s.changed(true), nil
	}
	s.stopJob()
	err := s.cleanUp(ctx, true)
	return s.setState(LocalModelOff, LocalProgress{}, ""), err
}

// Remove deletes the local model, and the private Ollama copy with it
// (the user's own Ollama stays; Zelverra's 8192-token copy of the model
// always leaves it, and the model itself only if Zelverra added it),
// drops its AI slot, and returns to off. It fires removing, then off. If
// the user's own Ollama isn't running, the models stay in it.
func (s *LocalModelService) Remove(ctx context.Context) (LocalModelView, error) {
	s.op.Lock()
	defer s.op.Unlock()
	s.stopJob()
	s.setState(LocalModelRemoving, LocalProgress{}, "")
	err := s.cleanUp(ctx, true)
	return s.setState(LocalModelOff, LocalProgress{}, ""), err
}

// cleanUp deletes everything the local model added: the managed slot and
// the saved setting (withDB), Zelverra's models in the user's own Ollama
// (the 8192-token copy, and the model only if Zelverra pulled it), and
// the private copy. It runs every step
// and returns the first failure in plain words. s.op must be held and no
// job running.
func (s *LocalModelService) cleanUp(ctx context.Context, withDB bool) error {
	s.clearLive()
	s.cancelWarm()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.cleanupWait)
	defer cancel()
	s.mu.Lock()
	rec, last := s.rec, s.last
	s.mu.Unlock()

	var first error
	failed := func(msg, step string, err error) {
		log.Printf("local model: %s: %s", step, s.scrub(err))
		if first == nil {
			first = errors.New(msg)
		}
	}
	if withDB {
		if err := s.slots.removeManagedSlot(ctx); err != nil {
			failed("The local model's AI slot couldn't be removed. Try again.", "remove the local model slot", err)
		}
	}

	// Models Zelverra added to the user's own Ollama, each copy before
	// the model it was made from.
	var models []string
	add := func(m string) {
		if !slices.Contains(models, m) {
			models = append(models, m)
		}
	}
	if rec.Enabled && rec.Source == OllamaSourceExisting {
		if derived, err := localModelName(rec.Model); err == nil {
			add(derived)
		}
		if !rec.KeepModel {
			add(rec.Model)
		}
	}
	if last != nil && last.source == OllamaSourceExisting {
		if last.created {
			if derived, err := localModelName(last.model); err == nil {
				add(derived)
			}
		}
		if last.pulling {
			add(last.model)
		}
	}
	if len(models) > 0 {
		e := s.deps.findExisting(ctx)
		s.mu.Lock()
		s.existing = e
		s.mu.Unlock()
		if !e.Running {
			log.Printf("local model: the user's Ollama isn't running; Zelverra's model stays in it")
		}
		for _, m := range models {
			if !e.Running {
				break
			}
			if err := s.deps.del(ctx, e.Addr, m); err != nil {
				failed("The model couldn't be deleted from your Ollama. Try again.", "delete the model from Ollama", err)
			}
		}
	}

	if s.privateCopyInstalled() || rec.Source == OllamaSourcePrivate || s.mgr.Addr() != "" {
		if err := s.mgr.Stop(); err != nil {
			log.Printf("local model: stop the private Ollama: %s", s.scrub(err))
		}
		if err := s.mgr.Remove(ctx); err != nil {
			failed("Zelverra's copy of Ollama couldn't be deleted. Try again.", "delete the private Ollama", err)
		}
	}
	installed := s.privateCopyInstalled()

	if withDB {
		if err := s.clearRecord(ctx); err != nil {
			failed("Zelverra couldn't save that the local model is off. Try again.", "clear the local model setting", err)
		}
	}
	s.mu.Lock()
	if !withDB {
		s.rec = localRecord{}
	}
	s.privateInstalled = installed
	s.last = nil
	s.mu.Unlock()
	return first
}

// ServiceShutdown stops a running install, a warm-up and Zelverra's
// private Ollama when the app quits, within shutdownWait. It is safe to
// call twice.
func (s *LocalModelService) ServiceShutdown() error {
	s.stop()
	s.clearLive()
	s.mu.Lock()
	job := s.job
	// warmUp checks base under mu, so no warm-up starts after this.
	s.mu.Unlock()
	desktop.Stop(s.shutdownWait,
		desktop.Step{Name: "local model install", Stop: func() {
			if job != nil {
				<-job.done
			}
			s.warms.Wait()
		}},
		desktop.Step{Name: "Zelverra's Ollama", Stop: func() {
			if err := s.mgr.Stop(); err != nil {
				log.Printf("local model: stop the private Ollama: %s", s.scrub(err))
			}
		}},
	)
	return nil
}

// LocalModelEraseHook takes part in "Remove all my data": it stops a
// running install and, once the data is gone, deletes the local model and
// Zelverra's private Ollama too, so the app is as on first run. It must
// come before the router's hook, since an install may be saving its slot.
func LocalModelEraseHook(s *LocalModelService) EraseHook {
	return EraseHook{
		Name: "local model",
		Hold: func(context.Context) func() {
			s.op.Lock()
			s.stopJob()
			return s.op.Unlock
		},
		Reset: func(ctx context.Context) error {
			// The slot and the setting went with the database.
			err := s.cleanUp(ctx, false)
			s.setState(LocalModelOff, LocalProgress{}, "")
			return err
		},
	}
}
