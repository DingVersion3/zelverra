package services

import (
	"context"
	"errors"
	"sync"
	"time"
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
	// LocalTierStandard: a GPU with at least 8 GB, or Apple silicon with
	// at least 16 GB. The standard model runs on the GPU.
	LocalTierStandard LocalTier = "standard"
)

// GPUInfo is one graphics card the hardware check found.
type GPUInfo struct {
	Name string `json:"name"`
	// Kind is "nvidia", "amd", "apple", "intel" or "other".
	Kind string `json:"kind"`
	// MemoryBytes is the card's own memory; for Apple silicon, the memory
	// it shares with the processor. 0 when it could not be read.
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
	// running. Zelverra only adds and removes its own model there.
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

const mb = 1000 * 1000

// LocalModelService serves the Local model screen: the hardware check, the
// tier and model matched to it, and installing and removing the model.
//
// This is the contract stub: made-up hardware, and an install that only
// pretends to download. The real logic replaces it later in phase 7.
type LocalModelService struct {
	emit Emitter
	// tick is the pause between stub progress steps.
	tick time.Duration

	mu   sync.Mutex
	view LocalModelView
	// cancel stops the running install; nil when none runs.
	cancel context.CancelFunc
	// wg counts running installs, for ServiceShutdown.
	wg sync.WaitGroup
}

// NewLocalModelService returns the stub service. emit receives
// EventLocalModel.
func NewLocalModelService(emit Emitter) *LocalModelService {
	s := &LocalModelService{emit: emit, tick: 200 * time.Millisecond}
	s.view = stubLocalView()
	return s
}

func stubLocalView() LocalModelView {
	return LocalModelView{
		Hardware: Hardware{
			OS:            "linux",
			Arch:          "amd64",
			CPUName:       "Example CPU 8-core",
			CPUCores:      8,
			RAMBytes:      16 << 30,
			GPUs:          []GPUInfo{{Name: "Example GPU", Kind: "nvidia", MemoryBytes: 8 << 30}},
			FreeDiskBytes: 200 << 30,
			CheckedAt:     time.Now().UTC().Format(time.RFC3339),
		},
		Tier:       LocalTierStandard,
		Shortfalls: []Shortfall{},
		Model:      MatchedModel{Name: "qwen3.5:9b", Label: "Qwen 3.5, 9B", SizeBytes: 6247 * mb, OnGPU: true},
		Ollama:     OllamaInfo{Source: OllamaSourceNone, DownloadBytes: 1647 * mb},
		State:      LocalModelOff,
	}
}

// copyView returns s.view with its slices copied, so callers and events
// never share them. s.mu must be held.
func (s *LocalModelService) copyView() LocalModelView {
	v := s.view
	v.Hardware.GPUs = append([]GPUInfo{}, v.Hardware.GPUs...)
	v.Shortfalls = append([]Shortfall{}, v.Shortfalls...)
	return v
}

// set changes the view with f under the lock and fires EventLocalModel.
func (s *LocalModelService) set(f func(v *LocalModelView)) LocalModelView {
	s.mu.Lock()
	f(&s.view)
	v := s.copyView()
	s.mu.Unlock()
	if s.emit != nil {
		s.emit(EventLocalModel, v)
	}
	return v
}

// GetLocalModel returns the Local model screen's view.
func (s *LocalModelService) GetLocalModel(ctx context.Context) (LocalModelView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.copyView(), nil
}

// RecheckHardware runs the hardware check again (after adding memory or
// freeing disk space) and returns the view with the new tier and model.
func (s *LocalModelService) RecheckHardware(ctx context.Context) (LocalModelView, error) {
	return s.set(func(v *LocalModelView) {
		v.Hardware.CheckedAt = time.Now().UTC().Format(time.RFC3339)
	}), nil
}

// TurnOn turns local models on. When Ollama is missing and approveOllama
// is false, nothing downloads: the view comes back in needs_approval, for
// the screen to ask. Otherwise the install starts in the background and
// the view comes back in downloading_ollama (private copy) or
// downloading_model (existing Ollama); EventLocalModel follows it to
// ready or failed. While an install runs, or once ready, TurnOn returns
// the view unchanged. Below the minimum it returns ErrBelowMinimum.
func (s *LocalModelService) TurnOn(ctx context.Context, approveOllama bool) (LocalModelView, error) {
	s.mu.Lock()
	if s.view.Tier == LocalTierBelowMinimum {
		s.mu.Unlock()
		return LocalModelView{}, ErrBelowMinimum
	}
	switch s.view.State {
	case LocalModelDownloadingOllama, LocalModelDownloadingModel, LocalModelReady, LocalModelRemoving:
		v := s.copyView()
		s.mu.Unlock()
		return v, nil
	}
	needOllama := s.view.Ollama.Source == OllamaSourceNone
	if needOllama && !approveOllama {
		s.mu.Unlock()
		return s.set(func(v *LocalModelView) {
			v.State = LocalModelNeedsApproval
			v.Error = ""
		}), nil
	}
	// The state changes under the same lock that checked it, so two calls
	// never start two installs.
	run, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.wg.Add(1)
	s.view.Error = ""
	if needOllama {
		s.view.State = LocalModelDownloadingOllama
		s.view.Progress = LocalProgress{TotalBytes: s.view.Ollama.DownloadBytes}
	} else {
		s.view.State = LocalModelDownloadingModel
		s.view.Progress = LocalProgress{TotalBytes: s.view.Model.SizeBytes}
	}
	v := s.copyView()
	s.mu.Unlock()
	if s.emit != nil {
		s.emit(EventLocalModel, v)
	}
	go s.fakeInstall(run, needOllama)
	return v, nil
}

// stubSteps is how many progress events each stub download sends.
const stubSteps = 5

// fakeInstall pretends to download Ollama (when needOllama) and then the
// model, until ready or cancelled.
func (s *LocalModelService) fakeInstall(ctx context.Context, needOllama bool) {
	defer s.wg.Done()
	download := func(total int64) bool {
		for i := 1; i <= stubSteps; i++ {
			select {
			case <-ctx.Done():
				return false
			case <-time.After(s.tick):
			}
			done := total * int64(i) / stubSteps
			s.set(func(v *LocalModelView) { v.Progress = LocalProgress{DoneBytes: done, TotalBytes: total} })
		}
		return true
	}
	if needOllama {
		if !download(s.view0().Ollama.DownloadBytes) {
			return
		}
		s.set(func(v *LocalModelView) {
			v.Ollama = OllamaInfo{Source: OllamaSourcePrivate, Version: "0.40.24", Running: true}
			v.State = LocalModelDownloadingModel
			v.Progress = LocalProgress{TotalBytes: v.Model.SizeBytes}
		})
	}
	if !download(s.view0().Model.SizeBytes) {
		return
	}
	s.mu.Lock()
	if ctx.Err() != nil {
		s.mu.Unlock()
		return
	}
	s.cancel = nil
	s.mu.Unlock()
	s.set(func(v *LocalModelView) {
		v.State = LocalModelReady
		v.Progress = LocalProgress{}
		v.SlotID = 1
	})
}

// view0 returns a copy of the view under the lock.
func (s *LocalModelService) view0() LocalModelView {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.copyView()
}

// stopInstall cancels a running install and waits for it to end.
func (s *LocalModelService) stopInstall() {
	s.mu.Lock()
	cancel := s.cancel
	s.cancel = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.wg.Wait()
}

// CancelInstall stops a running install, deletes what it downloaded, and
// returns to off. From needs_approval or failed it also returns to off.
// It does nothing once the model is ready (use Remove).
func (s *LocalModelService) CancelInstall(ctx context.Context) (LocalModelView, error) {
	s.stopInstall()
	s.mu.Lock()
	state := s.view.State
	s.mu.Unlock()
	if state == LocalModelReady || state == LocalModelOff {
		return s.view0(), nil
	}
	return s.set(func(v *LocalModelView) {
		v.State = LocalModelOff
		v.Progress = LocalProgress{}
		v.Error = ""
		v.Ollama = stubLocalView().Ollama
	}), nil
}

// Remove deletes the local model, and the private Ollama copy with it
// (the user's own Ollama stays; only Zelverra's model leaves it), drops
// its AI slot, and returns to off. It fires removing, then off.
func (s *LocalModelService) Remove(ctx context.Context) (LocalModelView, error) {
	s.stopInstall()
	s.set(func(v *LocalModelView) {
		v.State = LocalModelRemoving
		v.Progress = LocalProgress{}
	})
	return s.set(func(v *LocalModelView) {
		v.State = LocalModelOff
		v.Error = ""
		v.SlotID = 0
		if v.Ollama.Source == OllamaSourcePrivate {
			v.Ollama = stubLocalView().Ollama
		}
	}), nil
}

// ServiceShutdown stops a running install when the app quits.
func (s *LocalModelService) ServiceShutdown() error {
	s.stopInstall()
	return nil
}
