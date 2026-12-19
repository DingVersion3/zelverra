package services

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

// Phase 7 contract tests: the Local model screen's shapes and the stub's
// install flow.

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

func newLocalStub(t *testing.T) (*LocalModelService, *localEvents) {
	t.Helper()
	ev := &localEvents{}
	s := NewLocalModelService(ev.emit)
	s.tick = time.Millisecond
	t.Cleanup(func() { _ = s.ServiceShutdown() })
	return s, ev
}

// waitState waits until the service reaches state.
func waitState(t *testing.T, s *LocalModelService, state LocalModelState) LocalModelView {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		v, err := s.GetLocalModel(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if v.State == state {
			return v
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("never reached %s", state)
	return LocalModelView{}
}

func TestLocalModelViewNonNull(t *testing.T) {
	ctx := context.Background()
	s, _ := newLocalStub(t)
	for name, get := range map[string]func(context.Context) (LocalModelView, error){
		"get": s.GetLocalModel, "recheck": s.RecheckHardware,
	} {
		v, err := get(ctx)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if v.Hardware.GPUs == nil || v.Shortfalls == nil {
			t.Errorf("%s: null slice in %+v", name, v)
		}
		if v.State != LocalModelOff || v.Tier != LocalTierStandard || v.Model.Name != "qwen3.5:9b" ||
			v.Ollama.Source != OllamaSourceNone || v.Ollama.DownloadBytes == 0 || v.SlotID != 0 {
			t.Errorf("%s: stub view = %+v", name, v)
		}
		if _, err := time.Parse(time.RFC3339, v.Hardware.CheckedAt); err != nil {
			t.Errorf("%s: checkedAt %q: %v", name, v.Hardware.CheckedAt, err)
		}
	}
	// Changing a returned view never changes the service's own.
	v, _ := s.GetLocalModel(ctx)
	v.Hardware.GPUs[0].Name = "changed"
	if w, _ := s.GetLocalModel(ctx); w.Hardware.GPUs[0].Name != "Example GPU" {
		t.Errorf("view shares its GPU slice")
	}
}

func TestLocalModelNeedsApproval(t *testing.T) {
	s, ev := newLocalStub(t)
	v, err := s.TurnOn(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if v.State != LocalModelNeedsApproval || v.Progress != (LocalProgress{}) {
		t.Errorf("TurnOn(false) = %+v", v)
	}
	if got := ev.all(); len(got) != 1 || got[0].State != LocalModelNeedsApproval {
		t.Errorf("events = %+v", got)
	}
}

func TestLocalModelInstallToReady(t *testing.T) {
	ctx := context.Background()
	s, ev := newLocalStub(t)
	v, err := s.TurnOn(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if v.State != LocalModelDownloadingOllama || v.Progress.TotalBytes != v.Ollama.DownloadBytes {
		t.Errorf("TurnOn(true) = %+v", v)
	}
	// A second TurnOn while it runs changes nothing.
	if again, err := s.TurnOn(ctx, true); err != nil || again.State != LocalModelDownloadingOllama {
		t.Errorf("second TurnOn = %+v, %v", again, err)
	}
	ready := waitState(t, s, LocalModelReady)
	if ready.SlotID != 1 || ready.Ollama.Source != OllamaSourcePrivate || !ready.Ollama.Running ||
		ready.Progress != (LocalProgress{}) {
		t.Errorf("ready = %+v", ready)
	}

	// Events go downloading_ollama → downloading_model → ready, with
	// progress that never goes back within a download.
	order := map[LocalModelState]int{LocalModelDownloadingOllama: 0, LocalModelDownloadingModel: 1, LocalModelReady: 2}
	got := ev.all()
	if len(got) < 3 || got[len(got)-1].State != LocalModelReady {
		t.Fatalf("events = %+v", got)
	}
	last, done := -1, int64(-1)
	seen := map[LocalModelState]bool{}
	for _, e := range got {
		o, ok := order[e.State]
		if !ok || o < last {
			t.Fatalf("event state %s after %d", e.State, last)
		}
		if o > last {
			done = -1
		}
		if e.Progress.DoneBytes < done || e.Progress.DoneBytes > e.Progress.TotalBytes {
			t.Errorf("progress %+v after %d", e.Progress, done)
		}
		last, done = o, e.Progress.DoneBytes
		seen[e.State] = true
	}
	for st := range order {
		if !seen[st] {
			t.Errorf("no %s event", st)
		}
	}
	// Turning on when ready changes nothing.
	if again, err := s.TurnOn(ctx, false); err != nil || again.State != LocalModelReady {
		t.Errorf("TurnOn when ready = %+v, %v", again, err)
	}
}

func TestLocalModelExistingOllamaSkipsApproval(t *testing.T) {
	s, _ := newLocalStub(t)
	s.mu.Lock()
	s.view.Ollama = OllamaInfo{Source: OllamaSourceExisting, Version: "0.40.24", Running: true}
	s.mu.Unlock()
	v, err := s.TurnOn(context.Background(), false)
	if err != nil || v.State != LocalModelDownloadingModel || v.Progress.TotalBytes != v.Model.SizeBytes {
		t.Fatalf("TurnOn with existing Ollama = %+v, %v", v, err)
	}
	if r := waitState(t, s, LocalModelReady); r.Ollama.Source != OllamaSourceExisting {
		t.Errorf("ready = %+v", r)
	}
}

func TestLocalModelBelowMinimum(t *testing.T) {
	s, _ := newLocalStub(t)
	s.mu.Lock()
	s.view.Tier = LocalTierBelowMinimum
	s.mu.Unlock()
	if _, err := s.TurnOn(context.Background(), true); err != ErrBelowMinimum {
		t.Errorf("TurnOn below minimum: %v", err)
	}
}

func TestLocalModelCancel(t *testing.T) {
	ctx := context.Background()
	s, ev := newLocalStub(t)
	s.tick = time.Hour // stays downloading until cancelled
	if _, err := s.TurnOn(ctx, true); err != nil {
		t.Fatal(err)
	}
	v, err := s.CancelInstall(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if v.State != LocalModelOff || v.Progress != (LocalProgress{}) || v.Ollama.Source != OllamaSourceNone || v.SlotID != 0 {
		t.Errorf("after cancel = %+v", v)
	}
	if got := ev.all(); got[len(got)-1].State != LocalModelOff {
		t.Errorf("last event = %+v", got[len(got)-1])
	}
	// Cancel from needs_approval also returns to off.
	if _, err := s.TurnOn(ctx, false); err != nil {
		t.Fatal(err)
	}
	if v, err := s.CancelInstall(ctx); err != nil || v.State != LocalModelOff {
		t.Errorf("cancel approval = %+v, %v", v, err)
	}
}

func TestLocalModelRemove(t *testing.T) {
	ctx := context.Background()
	s, ev := newLocalStub(t)
	if _, err := s.TurnOn(ctx, true); err != nil {
		t.Fatal(err)
	}
	waitState(t, s, LocalModelReady)
	before := len(ev.all())
	v, err := s.Remove(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if v.State != LocalModelOff || v.SlotID != 0 || v.Ollama.Source != OllamaSourceNone {
		t.Errorf("after remove = %+v", v)
	}
	got := ev.all()[before:]
	if len(got) != 2 || got[0].State != LocalModelRemoving || got[1].State != LocalModelOff {
		t.Errorf("remove events = %+v", got)
	}
}

func TestLocalModelJSON(t *testing.T) {
	b, err := json.Marshal(stubLocalView())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"hardware":{"os":"linux","arch":"amd64","cpuName":"Example CPU 8-core","cpuCores":8,"ramBytes":`,
		`"gpus":[{"name":"Example GPU","kind":"nvidia","memoryBytes":`,
		`"freeDiskBytes":`, `"checkedAt":"`,
		`"tier":"standard"`, `"shortfalls":[]`,
		`"model":{"name":"qwen3.5:9b","label":"Qwen 3.5, 9B","sizeBytes":6247000000,"onGpu":true}`,
		`"ollama":{"source":"none","version":"","running":false,"downloadBytes":1647000000}`,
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
