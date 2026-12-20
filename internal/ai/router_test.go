package ai

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DingVersion3/zelverra/internal/db"
	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/dbtime"
	"github.com/DingVersion3/zelverra/internal/secrets"
)

// errBadJSON makes the fake provider answer with text that is not JSON.
var errBadJSON = errors.New("bad json")

// fakeAI answers by model name: queued errors first, then a good reply.
type fakeAI struct {
	mu    sync.Mutex
	calls map[string]int
	keys  map[string]string
	errs  map[string][]error
	// during runs inside Complete, before the reply; for edits mid-request.
	during func(model string)
}

func newFakeAI() *fakeAI {
	return &fakeAI{calls: map[string]int{}, keys: map[string]string{}, errs: map[string][]error{}}
}

func (f *fakeAI) factory(cfg SlotConfig) (Provider, error) { return fakeProvider{f: f, cfg: cfg}, nil }

func (f *fakeAI) fail(model string, errs ...error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.errs[model] = append(f.errs[model], errs...)
}

func (f *fakeAI) count(model string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[model]
}

type fakeProvider struct {
	f   *fakeAI
	cfg SlotConfig
}

func (p fakeProvider) Complete(ctx context.Context, req Request) (json.RawMessage, error) {
	f, model := p.f, p.cfg.Model
	f.mu.Lock()
	f.calls[model]++
	f.keys[model] = p.cfg.APIKey
	var err error
	if q := f.errs[model]; len(q) > 0 {
		err, f.errs[model] = q[0], q[1:]
	}
	during := f.during
	f.mu.Unlock()
	if during != nil {
		during(model)
	}
	switch {
	case errors.Is(err, errBadJSON):
		return json.RawMessage("not json"), nil
	case err != nil:
		return nil, err
	}
	return json.RawMessage(`{"model":"` + model + `"}`), nil
}

// syncSecrets is an in-memory credential store safe for concurrent use.
type syncSecrets struct {
	mu sync.Mutex
	m  map[string]string
}

func (s *syncSecrets) Get(_ context.Context, n string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[n]
	if !ok {
		return "", secrets.ErrNotFound
	}
	return v, nil
}
func (s *syncSecrets) Set(_ context.Context, n, v string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[n] = v
	return nil
}
func (s *syncSecrets) Delete(_ context.Context, n string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, n)
	return nil
}
func (s *syncSecrets) DeleteAll(context.Context) error { return nil }
func (s *syncSecrets) Backend() secrets.Backend        { return secrets.BackendKeyring }

type routerEnv struct {
	conn    *sql.DB
	r       *Router
	q       *store.Queries
	ai      *fakeAI
	sec     *syncSecrets
	now     time.Time
	mu      sync.Mutex
	changes []int64
}

func newRouterEnv(t *testing.T) *routerEnv {
	t.Helper()
	conn, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	e := &routerEnv{conn: conn, q: store.New(conn), ai: newFakeAI(), sec: &syncSecrets{m: map[string]string{}},
		now: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)}
	e.r = NewRouter(conn, e.sec, e.ai.factory)
	e.r.SetClock(func() time.Time {
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.now
	})
	e.r.SetOnChange(func(id int64) {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.changes = append(e.changes, id)
	})
	return e
}

func (e *routerEnv) advance(d time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.now = e.now.Add(d)
}

func (e *routerEnv) changed(id int64) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, c := range e.changes {
		if c == id {
			return true
		}
	}
	return false
}

// slot adds a slot that passed the check set.
func (e *routerEnv) slot(t *testing.T, adapter Adapter, baseURL, model string) int64 {
	t.Helper()
	ctx := context.Background()
	row, err := e.q.CreateSlot(ctx, store.CreateSlotParams{Adapter: string(adapter), BaseUrl: baseURL, Model: model, CreatedAt: dbtime.Format(e.now)})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.q.SetSlotCheck(ctx, store.SetSlotCheckParams{CheckState: CheckPassed, ID: row.ID}); err != nil {
		t.Fatal(err)
	}
	return row.ID
}

func (e *routerEnv) row(t *testing.T, id int64) store.ProviderSlot {
	t.Helper()
	r, err := e.q.GetSlot(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (e *routerEnv) do(t *testing.T, req Request) (Reply, error) {
	t.Helper()
	return e.r.Do(context.Background(), req, nil)
}

const cloudURL = "https://api.example.com/v1"

func TestRouterFailover(t *testing.T) {
	e := newRouterEnv(t)
	a := e.slot(t, AdapterOpenAI, cloudURL, "first")
	b := e.slot(t, AdapterOpenAI, cloudURL, "second")
	c := e.slot(t, AdapterAnthropic, "", "third")
	if err := e.sec.Set(context.Background(), SlotKeyName(c), "sk-test-3"); err != nil {
		t.Fatal(err)
	}

	rep, err := e.do(t, Request{})
	if err != nil || rep.SlotID != a || rep.Model != "first" || string(rep.JSON) != `{"model":"first"}` {
		t.Fatalf("Do = %+v, %v", rep, err)
	}

	e.ai.fail("first", &UnavailableError{Err: errors.New("connection refused")})
	e.ai.fail("second", &UnavailableError{Err: errors.New("503")})
	rep, err = e.do(t, Request{})
	if err != nil || rep.SlotID != c {
		t.Fatalf("Do after two failures = %+v, %v", rep, err)
	}
	if e.ai.keys["third"] != "sk-test-3" || e.ai.keys["first"] != "" {
		t.Errorf("keys passed to providers = %v", e.ai.keys)
	}
	if !e.changed(a) || !e.changed(b) || e.changed(c) {
		t.Errorf("OnChange calls = %v", e.changes)
	}

	// Both are cooling down now: straight to the third.
	before := e.ai.count("first")
	if rep, err = e.do(t, Request{}); err != nil || rep.SlotID != c || e.ai.count("first") != before {
		t.Errorf("Do while cooling down = %+v, %v (first called %d times)", rep, err, e.ai.count("first")-before)
	}
}

func TestRouterCooldowns(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want time.Duration
	}{
		{"limit, no wait given", &LimitError{Err: errors.New("429")}, time.Hour},
		{"limit, wait given", &LimitError{RetryAfter: 10 * time.Minute, Err: errors.New("429")}, 10 * time.Minute},
		{"limit, capped", &LimitError{RetryAfter: 100 * time.Hour, Err: errors.New("quota")}, 48 * time.Hour},
		{"unavailable", &UnavailableError{Err: errors.New("timeout")}, 5 * time.Minute},
		{"config", &ConfigError{Err: errors.New("404 model not found")}, 24 * time.Hour},
		{"unknown kind", errors.New("something odd"), 5 * time.Minute},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newRouterEnv(t)
			id := e.slot(t, AdapterOpenAI, cloudURL, "m")
			e.ai.fail("m", tc.err)
			if _, err := e.do(t, Request{}); !errors.Is(err, ErrNoSlot) {
				t.Fatalf("Do = %v, want ErrNoSlot", err)
			}
			r := e.row(t, id)
			until, cooling := CoolingUntil(r, e.r.Now())
			if !cooling || !until.Equal(e.now.Add(tc.want)) {
				t.Errorf("cooldown until %v, want %v", until, e.now.Add(tc.want))
			}
			if r.LastError == "" || r.KeyRefused != 0 || StateOf(r, e.r.Now()) != StateCoolingDown {
				t.Errorf("slot = %+v", r)
			}
			if !e.changed(id) {
				t.Error("OnChange not called")
			}

			// Still cooling a second before the end, available after.
			e.advance(tc.want - time.Second)
			if _, err := e.do(t, Request{}); !errors.Is(err, ErrNoSlot) || e.ai.count("m") != 1 {
				t.Errorf("Do before the cooldown ended = %v, %d calls", err, e.ai.count("m"))
			}
			e.advance(2 * time.Second)
			rep, err := e.do(t, Request{})
			if err != nil || rep.SlotID != id {
				t.Fatalf("Do after the cooldown = %+v, %v", rep, err)
			}
			if r := e.row(t, id); r.LastError != "" || r.CooldownUntil.Valid {
				t.Errorf("success did not clear the error: %+v", r)
			}
		})
	}
}

func TestLimitCooldown(t *testing.T) {
	for in, want := range map[time.Duration]time.Duration{
		-time.Second: time.Hour, 0: time.Hour, time.Minute: time.Minute,
		48 * time.Hour: 48 * time.Hour, 49 * time.Hour: 48 * time.Hour,
	} {
		if got := LimitCooldown(in); got != want {
			t.Errorf("LimitCooldown(%v) = %v, want %v", in, got, want)
		}
	}
}

func TestRouterKeyRefused(t *testing.T) {
	e := newRouterEnv(t)
	ctx := context.Background()
	a := e.slot(t, AdapterAnthropic, "", "claude-test")
	b := e.slot(t, AdapterOpenAI, "http://localhost:11434/v1", "local")
	if err := e.sec.Set(ctx, SlotKeyName(a), "sk-test-1"); err != nil {
		t.Fatal(err)
	}
	e.ai.fail("claude-test", &AuthError{Err: errors.New("401: invalid x-api-key sk-test-1")})
	rep, err := e.do(t, Request{})
	if err != nil || rep.SlotID != b {
		t.Fatalf("Do = %+v, %v", rep, err)
	}
	r := e.row(t, a)
	if r.KeyRefused != 1 || StateOf(r, e.r.Now()) != StateKeyRefused || r.CooldownUntil.Valid {
		t.Errorf("slot after AuthError = %+v", r)
	}
	if strings.Contains(r.LastError, "sk-test-1") || !strings.Contains(r.LastError, "[key]") {
		t.Errorf("last error shows the key: %q", r.LastError)
	}

	// Refused stays refused, whatever the time.
	e.advance(100 * time.Hour)
	if _, err := e.do(t, Request{}); err != nil || e.ai.count("claude-test") != 1 {
		t.Errorf("refused slot tried again: %d calls", e.ai.count("claude-test"))
	}
	// An edit gives it a fresh start.
	if err := e.r.ResetSlot(ctx, a); err != nil {
		t.Fatal(err)
	}
	if r := e.row(t, a); r.KeyRefused != 0 || r.LastError != "" {
		t.Errorf("slot after ResetSlot = %+v", r)
	}
	if rep, err := e.do(t, Request{}); err != nil || rep.SlotID != a {
		t.Errorf("Do after the edit = %+v, %v", rep, err)
	}
}

func TestRouterOutputRetriedOnce(t *testing.T) {
	e := newRouterEnv(t)
	a := e.slot(t, AdapterOpenAI, cloudURL, "flaky")
	b := e.slot(t, AdapterOpenAI, cloudURL, "steady")

	// One bad reply, then a good one: the retry answers.
	e.ai.fail("flaky", errBadJSON)
	rep, err := e.do(t, Request{})
	if err != nil || rep.SlotID != a || e.ai.count("flaky") != 2 {
		t.Fatalf("Do = %+v, %v after %d calls", rep, err, e.ai.count("flaky"))
	}

	// Two bad replies: on to the next slot, with no cooldown.
	e.ai.fail("flaky", errBadJSON, &OutputError{Err: errors.New("missing field")}, errBadJSON)
	rep, err = e.do(t, Request{})
	if err != nil || rep.SlotID != b || e.ai.count("flaky") != 4 {
		t.Fatalf("Do = %+v, %v after %d calls", rep, err, e.ai.count("flaky"))
	}
	r := e.row(t, a)
	// Bad output is about the posting: the slot stays available, with no
	// error on its card.
	if r.CooldownUntil.Valid || r.LastError != "" || StateOf(r, e.r.Now()) != StateAvailable {
		t.Errorf("slot after bad output = %+v", r)
	}

	// A validator's error counts as bad output.
	calls := e.ai.count("flaky")
	rep, err = e.r.Do(context.Background(), Request{}, func(out json.RawMessage) error {
		if strings.Contains(string(out), "flaky") {
			return errors.New("wrong answer")
		}
		return nil
	})
	if err != nil || rep.SlotID != b || e.ai.count("flaky")-calls != 2 {
		t.Errorf("Do with a validator = %+v, %v after %d calls", rep, err, e.ai.count("flaky")-calls)
	}
	// Every slot answers badly: the posting is likely the problem, so Do
	// returns an OutputError (callers count a failed attempt), not
	// ErrNoSlot (which would make extraction wait on it forever).
	_, err = e.r.Do(context.Background(), Request{}, func(json.RawMessage) error { return errors.New("wrong answer") })
	var oe *OutputError
	if !errors.As(err, &oe) || errors.Is(err, ErrNoSlot) {
		t.Errorf("all slots gave bad output: err = %v", err)
	}
}

func TestRouterPersonal(t *testing.T) {
	e := newRouterEnv(t)
	cloud := e.slot(t, AdapterOpenAI, cloudURL, "cloud")
	if _, err := e.do(t, Request{Personal: true}); !errors.Is(err, ErrNoSlot) || e.ai.count("cloud") != 0 {
		t.Fatalf("personal request with only a cloud slot = %v", err)
	}
	local := e.slot(t, AdapterOpenAI, "http://192.168.1.20:11434/v1", "home")
	if rep, err := e.do(t, Request{Personal: true}); err != nil || rep.SlotID != local {
		t.Errorf("personal request = %+v, %v", rep, err)
	}
	if rep, err := e.do(t, Request{}); err != nil || rep.SlotID != cloud {
		t.Errorf("other request = %+v, %v", rep, err)
	}
	// Consent covers one slot's adapter, origin and model, not every cloud
	// slot.
	other := e.slot(t, AdapterOpenAI, "https://other.example.com/v1", "other")
	e.r.SetCloudConsent(func(_ context.Context, c SlotConfig) bool {
		return Fingerprint(c) == "openai|https://other.example.com/v1|other"
	})
	if err := e.q.DeleteSlot(context.Background(), local); err != nil {
		t.Fatal(err)
	}
	before := e.ai.count("cloud")
	if rep, err := e.do(t, Request{Personal: true}); err != nil || rep.SlotID != other || e.ai.count("cloud") != before {
		t.Errorf("personal request with consent for one slot = %+v, %v (cloud asked %d more times)", rep, err, e.ai.count("cloud")-before)
	}
}

func TestRouterNoSlot(t *testing.T) {
	e := newRouterEnv(t)
	ctx := context.Background()
	if _, err := e.do(t, Request{}); !errors.Is(err, ErrNoSlot) {
		t.Fatalf("Do with no slots = %v", err)
	}
	row, err := e.q.CreateSlot(ctx, store.CreateSlotParams{Adapter: "openai", BaseUrl: cloudURL, Model: "untested", CreatedAt: dbtime.Format(e.now)})
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.do(t, Request{})
	if !errors.Is(err, ErrNoSlot) || !strings.Contains(err.Error(), "check set") || e.ai.count("untested") != 0 {
		t.Errorf("Do with an untested slot = %v", err)
	}
	if err := e.q.SetSlotCheck(ctx, store.SetSlotCheckParams{CheckState: CheckFailed, ID: row.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.do(t, Request{}); !errors.Is(err, ErrNoSlot) {
		t.Errorf("Do with a failed slot = %v", err)
	}
}

func TestRouterCancelledRecordsNothing(t *testing.T) {
	e := newRouterEnv(t)
	id := e.slot(t, AdapterOpenAI, cloudURL, "m")
	ctx, cancel := context.WithCancel(context.Background())
	e.ai.during = func(string) { cancel() }
	e.ai.fail("m", &UnavailableError{Err: context.Canceled})
	if _, err := e.r.Do(ctx, Request{}, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("Do = %v, want context.Canceled", err)
	}
	if r := e.row(t, id); r.CooldownUntil.Valid || r.LastError != "" {
		t.Errorf("cancelled request recorded: %+v", r)
	}
}

func TestRouterEditDuringRequest(t *testing.T) {
	e := newRouterEnv(t)
	id := e.slot(t, AdapterOpenAI, cloudURL, "m")
	e.ai.during = func(string) {
		if err := e.r.ResetSlot(context.Background(), id); err != nil {
			t.Error(err)
		}
	}
	e.ai.fail("m", &AuthError{Err: errors.New("401")})
	if _, err := e.do(t, Request{}); !errors.Is(err, ErrNoSlot) {
		t.Errorf("Do = %v", err)
	}
	if r := e.row(t, id); r.KeyRefused != 0 || r.LastError != "" {
		t.Errorf("failure of the old settings recorded on the edited slot: %+v", r)
	}
}

func TestRouterForgetDuringRequest(t *testing.T) {
	ctx := context.Background()
	e := newRouterEnv(t)
	id := e.slot(t, AdapterOpenAI, cloudURL, "m")
	// All data removed mid-request: the failure is not recorded.
	e.ai.during = func(string) { e.r.Forget() }
	e.ai.fail("m", &LimitError{Err: errors.New("429")})
	if _, err := e.do(t, Request{}); !errors.Is(err, ErrNoSlot) {
		t.Errorf("Do = %v", err)
	}
	if r := e.row(t, id); r.CooldownUntil.Valid || r.LastError != "" {
		t.Errorf("failure from before Forget recorded: %+v", r)
	}
	// Nor is a success clearing a slot's error.
	if err := e.r.coolDown(ctx, id, time.Time{}, "made-up trouble"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.do(t, Request{}); err != nil {
		t.Fatal(err)
	}
	if r := e.row(t, id); r.LastError != "made-up trouble" {
		t.Errorf("success from before Forget recorded: %+v", r)
	}
	// Requests after Forget record as usual.
	e.ai.during = nil
	e.ai.fail("m", &LimitError{Err: errors.New("429")})
	e.do(t, Request{})
	if r := e.row(t, id); !r.CooldownUntil.Valid {
		t.Errorf("failure after Forget not recorded: %+v", r)
	}
}

func TestRouterForSlot(t *testing.T) {
	e := newRouterEnv(t)
	ctx := context.Background()
	row, err := e.q.CreateSlot(ctx, store.CreateSlotParams{Adapter: "openai", BaseUrl: cloudURL, Model: "new", CreatedAt: dbtime.Format(e.now)})
	if err != nil {
		t.Fatal(err)
	}
	e.slot(t, AdapterOpenAI, cloudURL, "other")
	if err := e.sec.Set(ctx, SlotKeyName(row.ID), "sk-test-2"); err != nil {
		t.Fatal(err)
	}
	d := e.r.ForSlot(row.ID)
	rep, err := d.Do(ctx, Request{}, nil)
	if err != nil || rep.SlotID != row.ID || e.ai.keys["new"] != "sk-test-2" {
		t.Fatalf("ForSlot on an untested slot = %+v, %v", rep, err)
	}
	e.ai.fail("new", &LimitError{Err: errors.New("429")})
	_, err = d.Do(ctx, Request{}, nil)
	var le *LimitError
	if !errors.As(err, &le) || e.ai.count("other") != 0 {
		t.Errorf("ForSlot failure = %v, other slot called %d times", err, e.ai.count("other"))
	}
	if r := e.row(t, row.ID); r.CooldownUntil.Valid || r.LastError != "" || e.changed(row.ID) {
		t.Errorf("ForSlot recorded its failure: %+v", r)
	}
	e.ai.fail("new", errBadJSON)
	if _, err := d.Do(ctx, Request{}, nil); err != nil || e.ai.count("new") != 4 {
		t.Errorf("ForSlot retry = %v after %d calls", err, e.ai.count("new"))
	}
	if _, err := e.r.ForSlot(999).Do(ctx, Request{}, nil); !errors.Is(err, ErrNoSlot) {
		t.Errorf("ForSlot on a missing slot = %v", err)
	}
}

func TestRouterSetCheck(t *testing.T) {
	e := newRouterEnv(t)
	ctx := context.Background()
	id := e.slot(t, AdapterOpenAI, cloudURL, "m")
	score := 0.5
	if err := e.r.SetCheck(ctx, id, CheckFailed, &score, e.now, "Scored too low"); err != nil {
		t.Fatal(err)
	}
	r := e.row(t, id)
	if r.CheckState != CheckFailed || !r.CheckScore.Valid || r.CheckScore.Float64 != 0.5 || !r.CheckedAt.Valid ||
		r.LastError != "Scored too low" || !e.changed(id) {
		t.Errorf("slot after SetCheck = %+v", r)
	}
	if err := e.r.SetCheck(ctx, id, CheckRunning, nil, time.Time{}, ""); err != nil {
		t.Fatal(err)
	}
	if r := e.row(t, id); r.CheckScore.Valid || r.CheckedAt.Valid || r.LastError != "Scored too low" {
		t.Errorf("slot after SetCheck running = %+v", r)
	}
}

// TestRouterRefusedRequest: a request a provider refuses (a hostile or
// very long posting) is blamed on the request: the slot stays available
// and the caller gets an OutputError, so it counts a failed try. A slot
// that refuses a different request too, before answering any, has bad
// settings and cools down for a day.
func TestRouterRefusedRequest(t *testing.T) {
	e := newRouterEnv(t)
	a := e.slot(t, AdapterOpenAI, cloudURL, "a")
	b := e.slot(t, AdapterOpenAI, "http://localhost:11434/v1", "b")
	refuse := func() error { return &RejectedError{Err: errors.New("HTTP 400: content filter")} }
	poison := Request{Prompt: "poison"}

	for range 3 { // the same posting, three passes
		e.ai.fail("a", refuse())
		e.ai.fail("b", refuse())
		_, err := e.do(t, poison)
		var oe *OutputError
		if !errors.As(err, &oe) || errors.Is(err, ErrNoSlot) {
			t.Fatalf("Do on a refused posting = %v, want an OutputError", err)
		}
		for _, id := range []int64{a, b} {
			if r := e.row(t, id); r.CooldownUntil.Valid || r.LastError != "" {
				t.Errorf("slot %d after a refused posting = %+v, want available with no error", id, r)
			}
		}
	}
	// Other postings still get read, and an answer clears the memory.
	if rep, err := e.do(t, Request{Prompt: "ordinary"}); err != nil || rep.SlotID != a {
		t.Fatalf("Do on an ordinary posting = %+v, %v", rep, err)
	}

	// RecheckAfter different refusals in a row, with no answer between:
	// without a recheck hook the slot cools down for a day...
	for n := range RecheckAfter {
		e.ai.fail("a", refuse())
		e.ai.fail("b", refuse())
		_, _ = e.do(t, Request{Prompt: fmt.Sprint("hostile ", n)})
		if r := e.row(t, a); r.CooldownUntil.Valid != (n == RecheckAfter-1) {
			t.Fatalf("after %d refusals: cooling %v", n+1, r.CooldownUntil.Valid)
		}
	}
	if until, _ := CoolingUntil(e.row(t, a), e.r.Now()); !until.Equal(e.now.Add(ConfigCooldown)) {
		t.Errorf("slot a cools until %v", until)
	}

	// ...and with one, its check set runs again instead.
	e2 := newRouterEnv(t)
	c := e2.slot(t, AdapterOpenAI, cloudURL, "c")
	var rechecked []int64
	e2.r.OnRefusals(func(id int64) { rechecked = append(rechecked, id) })
	for n := range RecheckAfter + 1 {
		e2.ai.fail("c", refuse())
		_, _ = e2.do(t, Request{Prompt: fmt.Sprint("hostile ", n)})
	}
	if len(rechecked) != 1 || rechecked[0] != c || e2.row(t, c).CooldownUntil.Valid {
		t.Errorf("rechecked %v, slot %+v", rechecked, e2.row(t, c))
	}
}

func TestRedactKey(t *testing.T) {
	const key = "sk-or-v1-" + "0123456789" + "abcdefghij" // made up
	for _, text := range []string{
		"bad key " + key + " given",
		"bad key " + strings.ToUpper(key) + " given",
		"bad key sk-or-v1-0123456789ab... given",
		"bad key sk-or-v1-01234\u200b56789abcdefghij given",
	} {
		got := redactKey(text, key, "[key]")
		if strings.Contains(strings.ToLower(got), "0123456789") || !strings.HasPrefix(got, "bad key ") || !strings.HasSuffix(got, " given") {
			t.Errorf("redactKey(%q) = %q", text, got)
		}
	}
	if got := redactKey("abcdef and ABCDEF", "abcdef", "[k]"); got != "[k] and [k]" {
		t.Errorf("short key: %q", got)
	}
	if got := redactKey("nothing to hide here", key, "[key]"); got != "nothing to hide here" {
		t.Errorf("no key: %q", got)
	}
	if got := quote("key gsk_abcdefghijklmnop", ""); strings.Contains(got, "abcdefgh") {
		t.Errorf("keyLike missed an underscore key: %q", got)
	}
}

func TestPlainError(t *testing.T) {
	got := PlainError(errors.New("the key sk-test-9 was refused"), "sk-test-9")
	if got != "The key [key] was refused" {
		t.Errorf("PlainError = %q", got)
	}
	if got := PlainError(errors.New(strings.Repeat("é", 400)), ""); len([]rune(got)) != 301 {
		t.Errorf("PlainError did not shorten a long message: %d runes", len([]rune(got)))
	}
}

func TestRouterNilFactory(t *testing.T) {
	e := newRouterEnv(t)
	r := NewRouter(e.conn, e.sec, nil)
	id := e.slot(t, AdapterOpenAI, cloudURL, "m")
	var ce *ConfigError
	if _, err := r.ForSlot(id).Do(context.Background(), Request{}, nil); !errors.As(err, &ce) {
		t.Errorf("nil factory = %v, want ConfigError", err)
	}
}

// TestRouterPersonalResolvesNames: a host that is local only by its name
// must resolve to local addresses before personal data goes to it.
func TestRouterPersonalResolvesNames(t *testing.T) {
	e := newRouterEnv(t)
	funnel := e.slot(t, AdapterOpenAI, "https://box.tail1234.ts.net/v1", "funnel")
	resolved := []netip.Addr{netip.MustParseAddr("203.0.113.7")} // public, as Funnel resolves
	e.r.lookup = func(context.Context, string) ([]netip.Addr, error) { return resolved, nil }
	if _, err := e.do(t, Request{Personal: true}); !errors.Is(err, ErrNoSlot) || e.ai.count("funnel") != 0 {
		t.Fatalf("personal request to a public .ts.net host = %v", err)
	}
	// Mixed answers count as public too.
	resolved = []netip.Addr{netip.MustParseAddr("100.101.1.2"), netip.MustParseAddr("203.0.113.7")}
	if _, err := e.do(t, Request{Personal: true}); !errors.Is(err, ErrNoSlot) {
		t.Errorf("mixed answers = %v", err)
	}
	e.r.lookup = func(context.Context, string) ([]netip.Addr, error) { return nil, errors.New("no such host") }
	if _, err := e.do(t, Request{Personal: true}); !errors.Is(err, ErrNoSlot) {
		t.Errorf("unresolvable = %v", err)
	}
	// On the tailnet it resolves to Tailscale's range: used.
	resolved = []netip.Addr{netip.MustParseAddr("100.101.1.2"), netip.MustParseAddr("fd7a:115c:a1e0::1")}
	e.r.lookup = func(context.Context, string) ([]netip.Addr, error) { return resolved, nil }
	if rep, err := e.do(t, Request{Personal: true}); err != nil || rep.SlotID != funnel {
		t.Errorf("tailnet host = %+v, %v", rep, err)
	}
	// Other requests are unaffected.
	resolved = []netip.Addr{netip.MustParseAddr("203.0.113.7")}
	if rep, err := e.do(t, Request{}); err != nil || rep.SlotID != funnel {
		t.Errorf("other request = %+v, %v", rep, err)
	}
}

func TestPlainForPersonal(t *testing.T) {
	echo := errors.New("bad request: Robin Vale, robin.vale@example.com, Baker at Made-up Bakery")
	for _, err := range []error{
		&RejectedError{Err: echo}, &ConfigError{Err: echo}, &AuthError{Err: echo},
		&LimitError{Err: echo}, &UnavailableError{Err: echo}, echo,
	} {
		if got := plainFor(Request{Personal: true}, err, ""); strings.Contains(got, "Robin") {
			t.Errorf("%T: personal message quotes the provider: %q", err, got)
		}
		if got := plainFor(Request{}, err, ""); !strings.Contains(got, "Robin") {
			t.Errorf("%T: other message lost the provider's words: %q", err, got)
		}
	}
	if got := plainFor(Request{Personal: true}, &OutputError{Err: errors.New("skills: too many")}, ""); !strings.Contains(got, "too many") {
		t.Errorf("own validator message dropped: %q", got)
	}
}

// TestFingerprintPath: a gateway that picks the provider by path needs a
// new opt-in when the path changes; a trailing slash does not count.
func TestFingerprintPath(t *testing.T) {
	fp := func(base string) string {
		return Fingerprint(SlotConfig{Adapter: AdapterOpenAI, BaseURL: base, Model: "m"})
	}
	if fp("https://gw.example.com/v1/acct/gw/openai") == fp("https://gw.example.com/v1/acct/gw/workers-ai") {
		t.Error("two gateway routes share an opt-in")
	}
	if fp("https://API.example.com:443/v1/") != fp("https://api.example.com/v1") {
		t.Error("the same address written two ways needs two opt-ins")
	}
	if fp("https://api.example.com/V1") == fp("https://api.example.com/v1") {
		t.Error("paths are case-sensitive")
	}
}

// TestRouterSkipsManagedSlotNotLive: the managed slot points at a loopback
// port that only counts as the local model while the gate says its Ollama
// runs there. Otherwise the router skips it like a slot cooling down, for
// every request, personal or not, and never dials its address.
func TestRouterSkipsManagedSlotNotLive(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		http.Error(w, "an impostor", http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	managedURL := srv.URL + "/v1"

	e := newRouterEnv(t)
	real := e.ai.factory
	e.r.factory = func(c SlotConfig) (Provider, error) {
		if c.BaseURL == managedURL {
			return NewProvider(c, nil)
		}
		return real(c)
	}
	ctx := context.Background()
	row, err := e.q.CreateManagedSlot(ctx, store.CreateManagedSlotParams{BaseUrl: managedURL, Model: "zelverra/m:1b", CreatedAt: dbtime.Format(e.now)})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.q.SetSlotCheck(ctx, store.SetSlotCheckParams{CheckState: CheckPassed, ID: row.ID}); err != nil {
		t.Fatal(err)
	}
	if err := e.q.ParkSlotRanks(ctx); err != nil {
		t.Fatal(err)
	}
	if err := e.q.SetSlotRank(ctx, store.SetSlotRankParams{Rank: 1, ID: row.ID}); err != nil {
		t.Fatal(err)
	}
	fallback := e.slot(t, AdapterOpenAI, "http://192.168.1.20:11434/v1", "home")
	if err := e.q.SetSlotRank(ctx, store.SetSlotRankParams{Rank: 2, ID: fallback}); err != nil {
		t.Fatal(err)
	}

	var live atomic.Value // the base URL the gate calls live
	live.Store("")
	var asked atomic.Int64
	gate := func(baseURL string) bool { asked.Add(1); return baseURL == live.Load().(string) }

	for name, set := range map[string]func(){
		"no gate":       func() {},
		"gate says no":  func() { e.r.SetManagedLive(gate) },
		"other address": func() { live.Store("http://127.0.0.1:1/v1") },
	} {
		set()
		for _, personal := range []bool{false, true} {
			rep, err := e.do(t, Request{Personal: personal})
			if err != nil || rep.SlotID != fallback {
				t.Fatalf("%s, personal %v: Do = %+v, %v; want the fallback slot", name, personal, rep, err)
			}
		}
		if _, err := e.r.ForSlot(row.ID).Do(ctx, Request{}, nil); !errors.Is(err, ErrNotLive) {
			t.Fatalf("%s: ForSlot = %v, want ErrNotLive", name, err)
		}
		if n := hits.Load(); n != 0 {
			t.Fatalf("%s: the managed slot's address was dialled %d times", name, n)
		}
	}
	if asked.Load() == 0 {
		t.Fatal("the gate was never asked")
	}
	if r := e.row(t, row.ID); r.CooldownUntil.Valid || r.LastError != "" {
		t.Errorf("a slot that was skipped recorded a failure: %+v", r)
	}
	if !e.r.Live(e.row(t, fallback)) {
		t.Error("a slot the user added is not live")
	}

	// Live: the router uses it (the fake answers 503, so it fails over).
	live.Store(managedURL)
	if !e.r.Live(e.row(t, row.ID)) {
		t.Fatal("Live = false with the gate open")
	}
	if rep, err := e.do(t, Request{}); err != nil || rep.SlotID != fallback || hits.Load() == 0 {
		t.Fatalf("live: Do = %+v, %v after %d hits", rep, err, hits.Load())
	}
}
