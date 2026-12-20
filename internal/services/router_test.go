package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DingVersion3/zelverra/internal/ai"
	"github.com/DingVersion3/zelverra/internal/db"
	"github.com/DingVersion3/zelverra/internal/secrets"
)

// lockedSecrets is memSecrets made safe for the router's goroutines.
type lockedSecrets struct {
	mu sync.Mutex
	m  memSecrets
}

func (s *lockedSecrets) Get(ctx context.Context, n string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m.Get(ctx, n)
}
func (s *lockedSecrets) Set(ctx context.Context, n, v string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m.Set(ctx, n, v)
}
func (s *lockedSecrets) Delete(ctx context.Context, n string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m.Delete(ctx, n)
}
func (s *lockedSecrets) DeleteAll(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m.DeleteAll(ctx)
}
func (s *lockedSecrets) Backend() secrets.Backend { return secrets.BackendKeyring }

// scriptedAI is a provider factory whose replies are set per model: an
// error, or a good reply when none is set.
type scriptedAI struct {
	mu   sync.Mutex
	errs map[string]error
}

func (f *scriptedAI) set(model string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.errs[model] = err
}

func (f *scriptedAI) factory(cfg ai.SlotConfig) (ai.Provider, error) {
	return providerFunc(func(context.Context, ai.Request) (json.RawMessage, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if err := f.errs[cfg.Model]; err != nil {
			return nil, err
		}
		return json.RawMessage(`{"ok":true}`), nil
	}), nil
}

type providerFunc func(context.Context, ai.Request) (json.RawMessage, error)

func (p providerFunc) Complete(ctx context.Context, req ai.Request) (json.RawMessage, error) {
	return p(ctx, req)
}

// fakeChecker asks the slot once and scores it: 1 if it answered, else the
// error. score overrides the result; gate, when set, holds every run until
// it is closed or the run is cancelled.
type fakeChecker struct {
	mu    sync.Mutex
	score *float64
	err   error // returned after the request, when set
	gate  chan struct{}
	runs  int
}

func (c *fakeChecker) Size() int         { return 16 }
func (c *fakeChecker) PassMark() float64 { return 0.8 }

func (c *fakeChecker) Check(ctx context.Context, d ai.Doer) (float64, error) {
	c.mu.Lock()
	c.runs++
	gate, score, cerr := c.gate, c.score, c.err
	c.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
	if _, err := d.Do(ctx, ai.Request{SchemaName: "check"}, nil); err != nil {
		return 0, err
	}
	if cerr != nil {
		return 0, cerr
	}
	if score != nil {
		return *score, nil
	}
	return 1, nil
}

func (c *fakeChecker) runCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.runs
}

type routerTestEnv struct {
	svc     *RouterService
	router  *ai.Router
	sec     *lockedSecrets
	ai      *scriptedAI
	checker *fakeChecker
	events  chan Slot
	now     time.Time
	mu      sync.Mutex
}

// newRouterEnv returns a service over a fresh database. A nil checker
// stands for "no check set".
func newRouterEnv(t *testing.T, checker *fakeChecker) *routerTestEnv {
	t.Helper()
	conn, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	e := &routerTestEnv{
		sec: &lockedSecrets{m: memSecrets{m: map[string]string{}}}, ai: &scriptedAI{errs: map[string]error{}},
		checker: checker, events: make(chan Slot, 10000), now: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC),
	}
	e.router = ai.NewRouter(conn, e.sec, e.ai.factory)
	e.router.SetClock(func() time.Time {
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.now
	})
	emit := func(name string, data any) {
		if name != EventSlotChanged {
			t.Errorf("unexpected event %q", name)
			return
		}
		select {
		case e.events <- data.(SlotChangedEvent).Slot:
		default:
			t.Error("too many events waiting")
		}
	}
	var sc SlotChecker
	if checker != nil {
		sc = checker
	}
	e.svc = NewRouterService(conn, e.sec, emit, e.router, sc)
	t.Cleanup(func() {
		if err := e.svc.ServiceShutdown(); err != nil {
			t.Error(err)
		}
	})
	return e
}

func (e *routerTestEnv) advance(d time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.now = e.now.Add(d)
}

// waitFor waits for a slot event that matches.
func (e *routerTestEnv) waitFor(t *testing.T, id int64, state CheckState) Slot {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case sl := <-e.events:
			if sl.ID == id && sl.Check.State == state {
				return sl
			}
		case <-timeout:
			t.Fatalf("no event for slot %d with check state %s", id, state)
		}
	}
}

func (e *routerTestEnv) key(id int64) (string, bool) {
	v, err := e.sec.Get(context.Background(), ai.SlotKeyName(id))
	return v, err == nil
}

var (
	localInput  = SlotInput{Adapter: SlotAdapterOpenAI, BaseURL: "http://localhost:11434/v1/", Model: " local-model "}
	cloudInput  = SlotInput{Adapter: SlotAdapterOpenAI, BaseURL: "https://api.example.com/v1", Model: "cloud-model", APIKey: "sk-test-1"}
	claudeInput = SlotInput{Adapter: SlotAdapterAnthropic, Model: "claude-test", APIKey: " sk-test-2 "}
)

// addPassed adds a slot and waits for its check set to pass.
func (e *routerTestEnv) addPassed(t *testing.T, in SlotInput) Slot {
	t.Helper()
	sl, err := e.svc.AddSlot(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	return e.waitFor(t, sl.ID, CheckPassed)
}

func TestRouterServiceAddAndView(t *testing.T) {
	ctx := context.Background()
	e := newRouterEnv(t, &fakeChecker{})
	e.svc.Waiting = func(context.Context) (int, error) { return 7, nil }
	var ready atomic.Int32
	e.svc.SlotReady = func() { ready.Add(1) }

	v, err := e.svc.GetRouter(ctx)
	if err != nil || len(v.Slots) != 0 || v.ActiveSlotID != nil || v.CheckSetSize != 16 || v.PassMark != 0.8 || v.Waiting != 7 {
		t.Fatalf("empty GetRouter = %+v, %v", v, err)
	}

	local, err := e.svc.AddSlot(ctx, localInput)
	if err != nil {
		t.Fatal(err)
	}
	if local.BaseURL != "http://localhost:11434/v1" || local.Model != "local-model" || !local.Local || local.HasKey ||
		local.Rank != 1 || local.Check.State != CheckRunning || local.Status != SlotNotChecked {
		t.Errorf("AddSlot = %+v", local)
	}
	if running := e.waitFor(t, local.ID, CheckRunning); running.Check.Score != nil {
		t.Errorf("running slot has a score: %+v", running)
	}
	passed := e.waitFor(t, local.ID, CheckPassed)
	if passed.Check.Score == nil || *passed.Check.Score != 1 || passed.Check.CheckedAt == "" || passed.Status != SlotAvailable {
		t.Errorf("checked slot = %+v", passed)
	}
	if ready.Load() == 0 {
		t.Error("passing the check set did not call SlotReady")
	}

	claude := e.addPassed(t, claudeInput)
	if claude.Rank != 2 || !claude.HasKey || claude.Local || claude.BaseURL != "" {
		t.Errorf("Anthropic slot = %+v", claude)
	}
	if k, _ := e.key(claude.ID); k != "sk-test-2" {
		t.Errorf("saved key = %q", k)
	}
	if k, ok := e.key(local.ID); ok {
		t.Errorf("a slot added without a key has one: %q", k)
	}

	v, err = e.svc.GetRouter(ctx)
	if err != nil || len(v.Slots) != 2 || v.ActiveSlotID == nil || *v.ActiveSlotID != local.ID {
		t.Fatalf("GetRouter = %+v, %v", v, err)
	}
	raw, _ := json.Marshal(v)
	if strings.Contains(string(raw), "sk-test") {
		t.Errorf("GetRouter returned a key: %s", raw)
	}

	e.svc.Waiting = func(context.Context) (int, error) { return 0, errors.New("disk on fire") }
	if _, err := e.svc.GetRouter(ctx); err == nil {
		t.Error("GetRouter hid the waiting count's error")
	}
}

func TestRouterServiceBadInput(t *testing.T) {
	ctx := context.Background()
	e := newRouterEnv(t, nil)
	for _, bad := range []SlotInput{
		{Adapter: SlotAdapterOpenAI, BaseURL: "http://192.168.1.9:11434/v1", Model: "m"},
		{Adapter: SlotAdapterOpenAI, BaseURL: "https://api.example.com/v1", Model: " "},
		{Adapter: SlotAdapterAnthropic, Model: "claude-test"},
		{Adapter: "gemini", Model: "m"},
		{Adapter: SlotAdapterOpenAI, BaseURL: "https://api.example.com/v1", Model: strings.Repeat("m", 201)},
		{Adapter: SlotAdapterOpenAI, BaseURL: "https://api.example.com/v1", Model: "m", APIKey: strings.Repeat("k", 4097)},
	} {
		if _, err := e.svc.AddSlot(ctx, bad); err == nil {
			t.Errorf("AddSlot(%+v) accepted", bad)
		}
	}
	if v, _ := e.svc.GetRouter(ctx); len(v.Slots) != 0 {
		t.Errorf("bad input saved slots: %+v", v.Slots)
	}
}

func TestRouterServiceNoChecker(t *testing.T) {
	ctx := context.Background()
	e := newRouterEnv(t, nil)
	sl, err := e.svc.AddSlot(ctx, localInput)
	if err != nil || sl.Check.State != CheckUntested || sl.Status != SlotNotChecked {
		t.Fatalf("AddSlot without a checker = %+v, %v", sl, err)
	}
	if sl, err = e.svc.CheckSlot(ctx, sl.ID); err != nil || sl.Check.State != CheckUntested {
		t.Errorf("CheckSlot without a checker = %+v, %v", sl, err)
	}
	v, err := e.svc.GetRouter(ctx)
	if err != nil || v.CheckSetSize != 0 || v.PassMark != 0 || v.ActiveSlotID != nil || v.Waiting != 0 {
		t.Errorf("GetRouter without a checker = %+v, %v", v, err)
	}
	if len(e.events) != 0 {
		t.Errorf("events without a check run: %d", len(e.events))
	}
}

func TestRouterServiceUpdateKeys(t *testing.T) {
	ctx := context.Background()
	e := newRouterEnv(t, &fakeChecker{})
	claude := e.addPassed(t, claudeInput)

	// A blank key keeps the saved one; the model changes; a new run starts.
	upd, err := e.svc.UpdateSlot(ctx, claude.ID, SlotInput{Adapter: SlotAdapterAnthropic, Model: "claude-other"})
	if err != nil || !upd.HasKey || upd.Model != "claude-other" || upd.Rank != 1 || upd.Check.State != CheckRunning {
		t.Fatalf("UpdateSlot keeping the key = %+v, %v", upd, err)
	}
	e.waitFor(t, claude.ID, CheckPassed)
	if k, _ := e.key(claude.ID); k != "sk-test-2" {
		t.Errorf("key after a blank edit = %q", k)
	}

	// A new key replaces it.
	if _, err := e.svc.UpdateSlot(ctx, claude.ID, SlotInput{Adapter: SlotAdapterAnthropic, Model: "claude-other", APIKey: "sk-test-3"}); err != nil {
		t.Fatal(err)
	}
	e.waitFor(t, claude.ID, CheckPassed)
	if k, _ := e.key(claude.ID); k != "sk-test-3" {
		t.Errorf("key after replacing = %q", k)
	}

	// Sending a slot somewhere else drops the saved key instead of sending
	// it there; an Anthropic slot then needs a new one.
	if _, err := e.svc.UpdateSlot(ctx, claude.ID, SlotInput{Adapter: SlotAdapterOpenAI, BaseURL: "https://elsewhere.example/v1", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	if k, _ := e.key(claude.ID); k != "" {
		t.Errorf("key after moving to another host = %q, want none", k)
	}
	cloud := e.addPassed(t, SlotInput{Adapter: SlotAdapterOpenAI, BaseURL: "https://one.example/v1", Model: "m", APIKey: "sk-test-5"})
	// The same host with another path keeps the key.
	if _, err := e.svc.UpdateSlot(ctx, cloud.ID, SlotInput{Adapter: SlotAdapterOpenAI, BaseURL: "https://ONE.example/api/v1", Model: "m"}); err != nil {
		t.Fatal(err)
	}
	e.waitFor(t, cloud.ID, CheckPassed)
	if k, _ := e.key(cloud.ID); k != "sk-test-5" {
		t.Errorf("key after a path change = %q", k)
	}
	for _, in := range []SlotInput{
		{Adapter: SlotAdapterOpenAI, BaseURL: "https://one.example:8443/api/v1", Model: "m"},
		{Adapter: SlotAdapterOpenAI, BaseURL: "https://two.example/api/v1", Model: "m"},
	} {
		if _, err := e.svc.UpdateSlot(ctx, cloud.ID, in); err != nil {
			t.Fatal(err)
		}
		e.waitFor(t, cloud.ID, CheckPassed)
		if k, _ := e.key(cloud.ID); k != "" {
			t.Errorf("key after moving to %s = %q, want none", in.BaseURL, k)
		}
		if err := e.svc.secrets.Set(ctx, ai.SlotKeyName(cloud.ID), "sk-test-6"); err != nil {
			t.Fatal(err)
		}
	}
	// To Anthropic with a blank key: refused, and the old key stays put.
	if _, err := e.svc.UpdateSlot(ctx, cloud.ID, SlotInput{Adapter: SlotAdapterAnthropic, Model: "claude-test"}); err == nil {
		t.Error("UpdateSlot to Anthropic reusing another address's key succeeded")
	}
	if k, _ := e.key(cloud.ID); k != "sk-test-6" {
		t.Errorf("key after a refused move = %q", k)
	}

	// A keyless slot can't become Anthropic without a key.
	local := e.addPassed(t, localInput)
	if _, err := e.svc.UpdateSlot(ctx, local.ID, SlotInput{Adapter: SlotAdapterAnthropic, Model: "claude-test"}); err == nil {
		t.Error("UpdateSlot to Anthropic without a key succeeded")
	}
	if _, err := e.svc.UpdateSlot(ctx, 999, claudeInput); err == nil {
		t.Error("UpdateSlot on a missing slot succeeded")
	}
	if _, err := e.svc.CheckSlot(ctx, 999); err == nil {
		t.Error("CheckSlot on a missing slot succeeded")
	}
}

func TestRouterServiceRemove(t *testing.T) {
	ctx := context.Background()
	e := newRouterEnv(t, &fakeChecker{})
	a := e.addPassed(t, cloudInput)
	b := e.addPassed(t, claudeInput)
	c := e.addPassed(t, localInput)

	if err := e.svc.RemoveSlot(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if k, ok := e.key(b.ID); ok {
		t.Errorf("removed slot's key is still saved: %q", k)
	}
	if k, _ := e.key(a.ID); k != "sk-test-1" {
		t.Errorf("another slot's key went: %q", k)
	}
	v, err := e.svc.GetRouter(ctx)
	if err != nil || len(v.Slots) != 2 || v.Slots[0].ID != a.ID || v.Slots[1].ID != c.ID || v.Slots[1].Rank != 2 {
		t.Fatalf("after RemoveSlot: %+v, %v", v.Slots, err)
	}
	if err := e.svc.RemoveSlot(ctx, b.ID); err == nil {
		t.Error("removing a slot twice succeeded")
	}

	// New slots go to the bottom, even with a reused id.
	if err := e.svc.RemoveSlot(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	d, err := e.svc.AddSlot(ctx, localInput)
	if err != nil || d.Rank != 2 || d.HasKey {
		t.Errorf("AddSlot after removals = %+v, %v", d, err)
	}
}

func TestRouterServiceReorder(t *testing.T) {
	ctx := context.Background()
	e := newRouterEnv(t, &fakeChecker{})
	a := e.addPassed(t, cloudInput)
	b := e.addPassed(t, claudeInput)
	c := e.addPassed(t, localInput)

	v, err := e.svc.ReorderSlots(ctx, []int64{c.ID, a.ID, b.ID})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []int64{c.ID, a.ID, b.ID} {
		if v.Slots[i].ID != want || v.Slots[i].Rank != i+1 {
			t.Errorf("after ReorderSlots: %+v", v.Slots)
		}
	}
	if v.ActiveSlotID == nil || *v.ActiveSlotID != c.ID {
		t.Errorf("active slot after reorder = %v", v.ActiveSlotID)
	}
	for _, bad := range [][]int64{
		{c.ID, a.ID},
		{c.ID, a.ID, a.ID},
		{c.ID, a.ID, b.ID, 999},
		{c.ID, a.ID, 999},
		nil,
	} {
		if _, err := e.svc.ReorderSlots(ctx, bad); err == nil {
			t.Errorf("ReorderSlots(%v) succeeded", bad)
		}
	}
	if v, _ := e.svc.GetRouter(ctx); v.Slots[0].ID != c.ID || v.Slots[2].ID != b.ID {
		t.Errorf("a refused reorder changed the order: %+v", v.Slots)
	}
}

func TestRouterServiceCheckResults(t *testing.T) {
	ctx := context.Background()
	low := 0.5
	checker := &fakeChecker{score: &low}
	e := newRouterEnv(t, checker)

	sl, err := e.svc.AddSlot(ctx, cloudInput)
	if err != nil {
		t.Fatal(err)
	}
	failed := e.waitFor(t, sl.ID, CheckFailed)
	if failed.Check.Score == nil || *failed.Check.Score != 0.5 || failed.Status != SlotNotChecked || failed.LastError != "" {
		t.Errorf("slot below the pass mark = %+v", failed)
	}

	// The check can't reach the model: failed, no score, and why.
	checker.mu.Lock()
	checker.score = nil
	checker.mu.Unlock()
	e.ai.set("cloud-model", &ai.AuthError{Err: errors.New("401 for key sk-test-1")})
	if _, err := e.svc.CheckSlot(ctx, sl.ID); err != nil {
		t.Fatal(err)
	}
	failed = e.waitFor(t, sl.ID, CheckFailed)
	if failed.Check.Score != nil || !strings.Contains(failed.LastError, "refused the key") || strings.Contains(failed.LastError, "sk-test-1") {
		t.Errorf("slot whose check could not run = %+v", failed)
	}

	// Not one check-set posting got a usable reply: failed, no score, and
	// the provider's own error, not a silent 0%.
	e.ai.set("cloud-model", nil)
	checker.mu.Lock()
	checker.err = &ai.NoReplyError{Err: &ai.ConfigError{Err: errors.New("HTTP 404: model sk-test-1 not found")}}
	checker.mu.Unlock()
	if _, err := e.svc.CheckSlot(ctx, sl.ID); err != nil {
		t.Fatal(err)
	}
	failed = e.waitFor(t, sl.ID, CheckFailed)
	if failed.Check.Score != nil || !strings.HasPrefix(failed.LastError, "No check-set posting got a usable reply. The first error: ") ||
		!strings.Contains(failed.LastError, "not found") || strings.Contains(failed.LastError, "sk-test-1") {
		t.Errorf("slot with no usable reply = %+v", failed)
	}
	checker.mu.Lock()
	checker.err = nil
	checker.mu.Unlock()

	e.ai.set("cloud-model", nil)
	if _, err := e.svc.CheckSlot(ctx, sl.ID); err != nil {
		t.Fatal(err)
	}
	if passed := e.waitFor(t, sl.ID, CheckPassed); passed.Status != SlotAvailable {
		t.Errorf("passed slot = %+v", passed)
	}
}

func TestRouterServiceOneCheckAtATime(t *testing.T) {
	ctx := context.Background()
	checker := &fakeChecker{gate: make(chan struct{})}
	e := newRouterEnv(t, checker)
	sl, err := e.svc.AddSlot(ctx, localInput)
	if err != nil {
		t.Fatal(err)
	}
	again, err := e.svc.CheckSlot(ctx, sl.ID)
	if err != nil || again.Check.State != CheckRunning {
		t.Fatalf("CheckSlot while running = %+v, %v", again, err)
	}
	if n := checker.runCount(); n > 1 {
		t.Errorf("%d runs at once", n)
	}
	close(checker.gate)
	e.waitFor(t, sl.ID, CheckPassed)
	if n := checker.runCount(); n != 1 {
		t.Errorf("check set ran %d times", n)
	}
}

func TestRouterServiceEditReplacesRun(t *testing.T) {
	ctx := context.Background()
	checker := &fakeChecker{gate: make(chan struct{})}
	e := newRouterEnv(t, checker)
	sl, err := e.svc.AddSlot(ctx, localInput)
	if err != nil {
		t.Fatal(err)
	}
	e.waitFor(t, sl.ID, CheckRunning)
	// The edit cancels the run on the old settings and starts another.
	if _, err := e.svc.UpdateSlot(ctx, sl.ID, cloudInput); err != nil {
		t.Fatal(err)
	}
	e.waitFor(t, sl.ID, CheckRunning)
	close(checker.gate)
	if passed := e.waitFor(t, sl.ID, CheckPassed); passed.Model != "cloud-model" {
		t.Errorf("passed slot = %+v", passed)
	}
	if n := checker.runCount(); n != 2 {
		t.Errorf("check set ran %d times, want 2", n)
	}
}

func TestRouterServiceShutdown(t *testing.T) {
	ctx := context.Background()
	checker := &fakeChecker{gate: make(chan struct{})}
	e := newRouterEnv(t, checker)
	sl, err := e.svc.AddSlot(ctx, localInput)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	got, err := e.svc.slot(ctx, sl.ID)
	if err != nil || got.Check.State != CheckUntested {
		t.Errorf("slot after shutdown = %+v, %v", got, err)
	}
	// No new runs once quitting.
	if got, err := e.svc.CheckSlot(ctx, sl.ID); err != nil || got.Check.State != CheckUntested {
		t.Errorf("CheckSlot after shutdown = %+v, %v", got, err)
	}
}

func TestRouterServiceStatuses(t *testing.T) {
	ctx := context.Background()
	e := newRouterEnv(t, &fakeChecker{})
	claude := e.addPassed(t, claudeInput)
	cloud := e.addPassed(t, cloudInput)
	local := e.addPassed(t, localInput)

	// The first slot's key is refused, the second hits a limit.
	e.ai.set("claude-test", &ai.AuthError{Err: errors.New("401")})
	e.ai.set("cloud-model", &ai.LimitError{RetryAfter: 2 * time.Hour, Err: errors.New("429")})
	rep, err := e.router.Do(ctx, ai.Request{}, nil)
	if err != nil || rep.SlotID != local.ID {
		t.Fatalf("Do = %+v, %v", rep, err)
	}
	refused := e.waitForStatus(t, claude.ID, SlotKeyRefused)
	if refused.LastError == "" {
		t.Errorf("refused slot = %+v", refused)
	}
	cooling := e.waitForStatus(t, cloud.ID, SlotCoolingDown)
	if cooling.CooldownUntil != "2026-12-15T11:00:00Z" || cooling.LastError == "" {
		t.Errorf("cooling slot = %+v", cooling)
	}
	v, err := e.svc.GetRouter(ctx)
	if err != nil || *v.ActiveSlotID != local.ID || v.Slots[0].Status != SlotKeyRefused || v.Slots[1].Status != SlotCoolingDown {
		t.Fatalf("GetRouter = %+v, %v", v, err)
	}

	// The cooldown runs out with time alone.
	e.advance(2*time.Hour + time.Second)
	if v, _ := e.svc.GetRouter(ctx); v.Slots[1].Status != SlotAvailable || v.Slots[1].CooldownUntil != "" || *v.ActiveSlotID != cloud.ID {
		t.Errorf("after the cooldown: %+v", v)
	}

	// An edit clears the refused key.
	e.ai.set("claude-test", nil)
	upd, err := e.svc.UpdateSlot(ctx, claude.ID, SlotInput{Adapter: SlotAdapterAnthropic, Model: "claude-test", APIKey: "sk-test-4"})
	if err != nil || upd.Status == SlotKeyRefused || upd.LastError != "" {
		t.Fatalf("UpdateSlot after a refused key = %+v, %v", upd, err)
	}
	if passed := e.waitFor(t, claude.ID, CheckPassed); passed.Status != SlotAvailable {
		t.Errorf("edited slot = %+v", passed)
	}
}

func (e *routerTestEnv) waitForStatus(t *testing.T, id int64, status SlotStatus) Slot {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case sl := <-e.events:
			if sl.ID == id && sl.Status == status {
				return sl
			}
		case <-timeout:
			t.Fatalf("no event for slot %d with status %s", id, status)
		}
	}
}

func TestRouterServiceConcurrent(t *testing.T) {
	ctx := context.Background()
	e := newRouterEnv(t, &fakeChecker{})
	a := e.addPassed(t, cloudInput)
	b := e.addPassed(t, localInput)
	e.ai.set("cloud-model", &ai.UnavailableError{Err: errors.New("503")})

	var wg sync.WaitGroup
	for w := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 30 {
				_, err := e.router.Do(ctx, ai.Request{Personal: (w+i)%2 == 0}, nil)
				if err != nil && !errors.Is(err, ai.ErrNoSlot) {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range 10 {
			in := cloudInput
			in.Model = fmt.Sprintf("cloud-model-%d", i)
			if _, err := e.svc.UpdateSlot(ctx, a.ID, in); err != nil {
				t.Error(err)
			}
			order := []int64{a.ID, b.ID}
			if i%2 == 0 {
				order = []int64{b.ID, a.ID}
			}
			if _, err := e.svc.ReorderSlots(ctx, order); err != nil {
				t.Error(err)
			}
			if _, err := e.svc.CheckSlot(ctx, b.ID); err != nil {
				t.Error(err)
			}
			if _, err := e.svc.GetRouter(ctx); err != nil {
				t.Error(err)
			}
		}
	}()
	wg.Wait()
}

func TestOrigin(t *testing.T) {
	for a, b := range map[string]string{
		"https://API.example.com/v1": "https://api.example.com:443/other",
		"http://localhost:11434/v1":  "http://LOCALHOST:11434",
		"http://[::1]:8080/v1":       "http://[::1]:8080/x",
		"https://example.com":        "https://example.com/",
	} {
		if ai.Origin(a) != ai.Origin(b) {
			t.Errorf("ai.Origin(%q) = %q, ai.Origin(%q) = %q", a, ai.Origin(a), b, ai.Origin(b))
		}
	}
	for _, p := range [][2]string{
		{"https://example.com", "http://example.com"},
		{"https://example.com", "https://example.com:8443"},
		{"https://one.example.com", "https://two.example.com"},
		{"http://localhost:11434/v1", "http://localhost:11435/v1"},
	} {
		if a, b := p[0], p[1]; ai.Origin(a) == ai.Origin(b) {
			t.Errorf("ai.Origin(%q) == ai.Origin(%q)", a, b)
		}
	}
}
