package poller

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/DingVersion3/zelverra/internal/db"
	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/dbtime"
	"github.com/DingVersion3/zelverra/internal/postings"
	"github.com/DingVersion3/zelverra/internal/secrets"
	"github.com/DingVersion3/zelverra/internal/sources"
)

// fakeAdapter returns whatever the test sets, and records the credentials it
// was given.
type fakeAdapter struct {
	mu        sync.Mutex
	result    sources.Result
	err       error
	gotCreds  sources.Credentials
	calls     int
	block     chan struct{}
	entered   chan struct{} // if set, Fetch signals it before blocking
	needsCred bool
	waitCtx   bool // if set, Fetch blocks until its context ends
}

func (f *fakeAdapter) Info() sources.Info {
	info := sources.Info{Kind: "fake", Label: "Fake", Layer: sources.LayerAggregator}
	if f.needsCred {
		info.CredentialFields = []sources.Field{{Key: "api_key", Label: "API key", Required: true}}
	}
	return info
}

func (f *fakeAdapter) Validate(cfg sources.Config) (sources.Config, string, error) {
	return cfg, "Fake", nil
}

func (f *fakeAdapter) Fetch(ctx context.Context, cfg sources.Config, creds sources.Credentials) (sources.Result, error) {
	if f.entered != nil {
		f.entered <- struct{}{}
	}
	if f.waitCtx {
		<-ctx.Done()
		return sources.Result{}, ctx.Err()
	}
	if f.block != nil {
		<-f.block
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.gotCreds = creds
	return f.result, f.err
}

// memSecrets is an in-memory secrets.Store.
type memSecrets struct{ m map[string]string }

func (s *memSecrets) Get(_ context.Context, name string) (string, error) {
	v, ok := s.m[name]
	if !ok {
		return "", secrets.ErrNotFound
	}
	return v, nil
}
func (s *memSecrets) Set(_ context.Context, name, v string) error { s.m[name] = v; return nil }
func (s *memSecrets) Delete(_ context.Context, name string) error { delete(s.m, name); return nil }
func (s *memSecrets) DeleteAll(context.Context) error             { s.m = map[string]string{}; return nil }
func (s *memSecrets) Backend() secrets.Backend                    { return secrets.BackendKeyring }

type env struct {
	conn    *sql.DB
	p       *Poller
	q       *store.Queries
	fake    *fakeAdapter
	sec     *memSecrets
	now     *time.Time
	health  []HealthChange
	checked []Outcome
	sources int
	newN    []int
}

func setup(t *testing.T) *env {
	t.Helper()
	conn, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	e := &env{conn: conn, fake: &fakeAdapter{}, sec: &memSecrets{m: map[string]string{}}, q: store.New(conn)}
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	e.now = &now
	e.p = New(conn, sources.NewRegistryWith(e.fake), postings.New(conn), e.sec)
	e.p.now = func() time.Time { return *e.now }
	e.p.OnHealth = func(h HealthChange) { e.health = append(e.health, h) }
	e.p.OnNew = func(n int) { e.newN = append(e.newN, n) }
	e.p.OnChecked = func(o Outcome) { e.checked = append(e.checked, o) }
	return e
}

func (e *env) addSource(t *testing.T, enabled bool) store.Source {
	t.Helper()
	en := int64(0)
	if enabled {
		en = 1
	}
	e.sources++
	row, err := e.q.CreateSource(context.Background(), store.CreateSourceParams{
		Kind: "fake", Name: "Fake", Enabled: en, Config: fmt.Sprintf(`{"q":"clerk %d"}`, e.sources), CreatedAt: dbtime.Format(*e.now),
	})
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func posting(key string) sources.Posting {
	return sources.Posting{Key: key, Company: "Acme", Title: "Clerk " + key, URL: "https://example.com/" + key}
}

func TestRunSourceSuccessSchedulesNextInterval(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	src := e.addSource(t, true)
	e.fake.result = sources.Result{Postings: []sources.Posting{posting("1"), posting("2")}}

	out, err := e.p.RunSource(ctx, src.ID)
	if err != nil || !out.OK || out.Fetched != 2 || out.New != 2 {
		t.Fatalf("outcome %+v err %v", out, err)
	}
	row, _ := e.q.GetSource(ctx, src.ID)
	if want := dbtime.Format(e.now.Add(DefaultInterval)); row.NextRunAt.String != want {
		t.Errorf("next run %s, want %s", row.NextRunAt.String, want)
	}
	run, _ := e.q.LatestSourceRun(ctx, src.ID)
	if run.Ok != 1 || run.Fetched != 2 || run.NewPostings != 2 {
		t.Errorf("run = %+v", run)
	}
	if len(e.health) != 0 {
		t.Errorf("a first success is not a health change: %+v", e.health)
	}
	if len(e.newN) != 1 || e.newN[0] != 2 {
		t.Errorf("new postings reported = %v", e.newN)
	}
	if len(e.checked) != 1 || e.checked[0].SourceID != src.ID || !e.checked[0].OK {
		t.Errorf("checked reports = %+v", e.checked)
	}
}

func TestFailuresBackOffAndReportHealth(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	src := e.addSource(t, true)
	e.fake.err = errors.New("feed is gone")

	for i, wantWait := range []time.Duration{5 * time.Minute, 10 * time.Minute, 20 * time.Minute} {
		out, err := e.p.RunSource(ctx, src.ID)
		if err != nil || out.OK || out.Error != "feed is gone" {
			t.Fatalf("run %d: %+v %v", i, out, err)
		}
		row, _ := e.q.GetSource(ctx, src.ID)
		if row.ConsecutiveFailures != int64(i+1) {
			t.Errorf("run %d: failures = %d", i, row.ConsecutiveFailures)
		}
		if want := dbtime.Format(e.now.Add(wantWait)); row.NextRunAt.String != want {
			t.Errorf("run %d: next %s, want %s", i, row.NextRunAt.String, want)
		}
	}
	if len(e.health) != 1 || !e.health[0].Failing || e.health[0].Error != "feed is gone" {
		t.Fatalf("want one failing report, got %+v", e.health)
	}

	e.fake.err = nil
	if out, _ := e.p.RunSource(ctx, src.ID); !out.OK {
		t.Fatal("expected recovery")
	}
	if len(e.health) != 2 || e.health[1].Failing {
		t.Fatalf("want a recovery report, got %+v", e.health)
	}
	row, _ := e.q.GetSource(ctx, src.ID)
	if row.ConsecutiveFailures != 0 {
		t.Errorf("failures not reset: %d", row.ConsecutiveFailures)
	}
}

func TestBackoffCaps(t *testing.T) {
	if Backoff(1) != 5*time.Minute || Backoff(2) != 10*time.Minute {
		t.Errorf("Backoff(1)=%v Backoff(2)=%v", Backoff(1), Backoff(2))
	}
	if Backoff(50) != 6*time.Hour {
		t.Errorf("Backoff(50) = %v, want the 6 hour cap", Backoff(50))
	}
}

func TestCredentialsComeFromSecretStore(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.fake.needsCred = true
	src := e.addSource(t, true)
	e.sec.m[SecretName(src.ID, "api_key")] = "k-123"
	if _, err := e.p.RunSource(ctx, src.ID); err != nil {
		t.Fatal(err)
	}
	if e.fake.gotCreds["api_key"] != "k-123" {
		t.Errorf("adapter got %v", e.fake.gotCreds)
	}
}

func TestRunDueSkipsDisabledAndNotDue(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	due := e.addSource(t, true)
	off := e.addSource(t, false)
	later, _ := e.q.CreateSource(ctx, store.CreateSourceParams{Kind: "fake", Name: "Later", Enabled: 1, Config: `{"q":"later"}`, CreatedAt: dbtime.Format(*e.now)})
	e.q.SetSourceSchedule(ctx, store.SetSourceScheduleParams{NextRunAt: sql.NullString{String: dbtime.Format(e.now.Add(time.Hour)), Valid: true}, ID: later.ID})

	e.p.RunDue(ctx)
	if e.fake.calls != 1 {
		t.Fatalf("ran %d sources, want 1", e.fake.calls)
	}
	if _, err := e.q.LatestSourceRun(ctx, due.ID); err != nil {
		t.Errorf("due source has no run: %v", err)
	}
	for _, id := range []int64{off.ID, later.ID} {
		if _, err := e.q.LatestSourceRun(ctx, id); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("source %d should not have run", id)
		}
	}
}

func TestCheckNowMakesEnabledSourcesDue(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	src := e.addSource(t, true)
	e.q.SetSourceSchedule(ctx, store.SetSourceScheduleParams{NextRunAt: sql.NullString{String: dbtime.Format(e.now.Add(time.Hour)), Valid: true}, ConsecutiveFailures: 2, ID: src.ID})
	if err := e.p.CheckNow(ctx); err != nil {
		t.Fatal(err)
	}
	e.p.RunDue(ctx)
	if e.fake.calls != 1 {
		t.Fatalf("calls = %d, want 1", e.fake.calls)
	}
}

func TestRunSourceRefusesOverlap(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	src := e.addSource(t, true)
	e.fake.block = make(chan struct{})
	done := make(chan struct{})
	go func() {
		e.p.RunSource(ctx, src.ID)
		close(done)
	}()
	// Wait until the first run holds the lock.
	for {
		e.p.mu.Lock()
		busy := e.p.running[src.ID] != nil
		e.p.mu.Unlock()
		if busy {
			break
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := e.p.RunSource(ctx, src.ID); !errors.Is(err, ErrAlreadyRunning) {
		t.Errorf("err = %v, want ErrAlreadyRunning", err)
	}
	close(e.fake.block)
	<-done
}

func TestCancelledRunIsNotRecorded(t *testing.T) {
	e := setup(t)
	src := e.addSource(t, true)
	ctx, cancel := context.WithCancel(context.Background())
	e.fake.block = make(chan struct{})
	go func() { cancel(); close(e.fake.block) }()
	if _, err := e.p.RunSource(ctx, src.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if _, err := e.q.LatestSourceRun(context.Background(), src.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Error("a cancelled run should not be recorded as a failure")
	}
}

func TestHoldCancelsRunningPollsAndBlocksNewOnes(t *testing.T) {
	e := setup(t)
	src := e.addSource(t, true)
	e.fake.entered = make(chan struct{}, 1)
	e.fake.waitCtx = true
	done := make(chan error, 1)
	go func() {
		_, err := e.p.RunSource(context.Background(), src.ID)
		done <- err
	}()
	<-e.fake.entered
	release := e.p.Hold()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("held poll err = %v, want cancelled", err)
	}
	if _, err := e.q.LatestSourceRun(context.Background(), src.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Error("a poll cancelled by Hold recorded a run")
	}

	e.fake.waitCtx = false
	e.fake.entered = nil
	started := make(chan struct{})
	go func() {
		e.p.RunSource(context.Background(), src.ID)
		close(started)
	}()
	select {
	case <-started:
		t.Fatal("a poll ran while polling was held")
	case <-time.After(50 * time.Millisecond):
	}
	release()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the poll did not run after release")
	}
	if _, err := e.q.LatestSourceRun(context.Background(), src.ID); err != nil {
		t.Errorf("the poll after release recorded no run: %v", err)
	}
}

func TestPausedAndInterval(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if p, err := e.p.Paused(ctx); err != nil || p {
		t.Fatalf("paused = %v %v", p, err)
	}
	e.q.UpsertSetting(ctx, store.UpsertSettingParams{Key: PausedSetting, Value: "true"})
	if p, _ := e.p.Paused(ctx); !p {
		t.Error("should be paused")
	}
	for v, want := range map[string]time.Duration{"30": 30 * time.Minute, "5": DefaultInterval, "abc": DefaultInterval} {
		e.q.UpsertSetting(ctx, store.UpsertSettingParams{Key: IntervalSetting, Value: v})
		if got := e.p.interval(ctx); got != want {
			t.Errorf("interval %q = %v, want %v", v, got, want)
		}
	}
}

func TestPruneKeepsFiftyRuns(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	src := e.addSource(t, true)
	for range 55 {
		if _, err := e.p.RunSource(ctx, src.ID); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := e.conn.QueryRow("SELECT count(*) FROM source_runs WHERE source_id = ?", src.ID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 50 {
		t.Errorf("kept %d runs, want 50", n)
	}
}

func TestMoreToReadChecksAgainSoon(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	src := e.addSource(t, true)
	e.fake.result = sources.Result{Postings: []sources.Posting{posting("1")}, More: true}
	if out, err := e.p.RunSource(ctx, src.ID); err != nil || !out.OK {
		t.Fatalf("outcome %+v err %v", out, err)
	}
	row, _ := e.q.GetSource(ctx, src.ID)
	if want := dbtime.Format(e.now.Add(MoreDelay)); row.NextRunAt.String != want {
		t.Errorf("next run %s, want %s", row.NextRunAt.String, want)
	}
}

// incAdapter is an incremental fake: it records what Known says.
type incAdapter struct {
	fakeAdapter
	sawKnown map[string]bool
}

func (a *incAdapter) FetchIncremental(ctx context.Context, cfg sources.Config, creds sources.Credentials, known sources.Known) (sources.Result, error) {
	a.sawKnown = map[string]bool{}
	for _, k := range []string{"1", "2"} {
		_, ok := known(k)
		a.sawKnown[k] = ok
	}
	return a.fakeAdapter.Fetch(ctx, cfg, creds)
}

func TestIncrementalAdapterGetsKnownLookup(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	inc := &incAdapter{}
	e.p = New(e.conn, sources.NewRegistryWith(inc), postings.New(e.conn), e.sec)
	e.p.now = func() time.Time { return *e.now }
	src := e.addSource(t, true)
	inc.result = sources.Result{Postings: []sources.Posting{posting("1")}}
	if _, err := e.p.RunSource(ctx, src.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.p.RunSource(ctx, src.ID); err != nil {
		t.Fatal(err)
	}
	if inc.calls != 2 || !inc.sawKnown["1"] || inc.sawKnown["2"] {
		t.Errorf("calls %d, known %v", inc.calls, inc.sawKnown)
	}
}

// runWhile starts RunSource, calls during while the fetch is held, then lets
// the fetch finish and returns RunSource's result.
func (e *env) runWhile(t *testing.T, id int64, during func()) (Outcome, error) {
	t.Helper()
	e.fake.entered = make(chan struct{})
	e.fake.block = make(chan struct{})
	type result struct {
		out Outcome
		err error
	}
	done := make(chan result)
	go func() {
		out, err := e.p.RunSource(context.Background(), id)
		done <- result{out, err}
	}()
	<-e.fake.entered
	during()
	close(e.fake.block)
	r := <-done
	return r.out, r.err
}

func TestSourceRemovedMidRunIsSkippedQuietly(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	src := e.addSource(t, true)
	e.fake.result = sources.Result{Postings: []sources.Posting{posting("1")}}

	_, err := e.runWhile(t, src.ID, func() {
		if err := e.q.DeleteSource(ctx, src.ID); err != nil {
			t.Fatal(err)
		}
	})
	if err != nil {
		t.Fatalf("a removed source should not be an error: %v", err)
	}
	if _, err := e.q.LatestSourceRun(ctx, src.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("run of a removed source was recorded (err %v)", err)
	}
	if len(e.health) != 0 || len(e.checked) != 0 {
		t.Errorf("removed source reported: health %+v, checked %+v", e.health, e.checked)
	}
}

func TestSourceChangedMidRunKeepsNewSchedule(t *testing.T) {
	cases := map[string]struct {
		change     func(e *env, id int64) error
		wantHealth bool
	}{
		"settings edited": {
			change: func(e *env, id int64) error {
				return e.q.UpdateSourceConfig(context.Background(), store.UpdateSourceConfigParams{Name: "Fake", Config: `{"q":"fixed"}`, ID: id})
			},
		},
		"switched off and on": {
			change: func(e *env, id int64) error {
				ctx := context.Background()
				if err := e.q.SetSourceEnabled(ctx, store.SetSourceEnabledParams{Enabled: 0, ID: id}); err != nil {
					return err
				}
				return e.q.SetSourceEnabled(ctx, store.SetSourceEnabledParams{Enabled: 1, ID: id})
			},
			// Same settings as the run used, so its result still counts.
			wantHealth: true,
		},
		"switched off": {
			change: func(e *env, id int64) error {
				return e.q.SetSourceEnabled(context.Background(), store.SetSourceEnabledParams{Enabled: 0, ID: id})
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			e := setup(t)
			ctx := context.Background()
			src := e.addSource(t, true)
			// The source has been failing and is backed off.
			e.q.SetSourceSchedule(ctx, store.SetSourceScheduleParams{
				NextRunAt: sql.NullString{String: dbtime.Format(e.now.Add(-time.Minute)), Valid: true}, ConsecutiveFailures: 4, ID: src.ID,
			})
			src, _ = e.q.GetSource(ctx, src.ID)
			e.fake.err = errors.New("feed is gone")

			// Mid-run the user changes the source; the service then makes
			// it due now with a clean failure count.
			out, err := e.runWhile(t, src.ID, func() {
				if err := tc.change(e, src.ID); err != nil {
					t.Fatal(err)
				}
				if err := e.q.SetSourceSchedule(ctx, store.SetSourceScheduleParams{NextRunAt: sql.NullString{}, ConsecutiveFailures: 0, ID: src.ID}); err != nil {
					t.Fatal(err)
				}
			})
			if err != nil || out.OK {
				t.Fatalf("outcome %+v err %v", out, err)
			}
			row, _ := e.q.GetSource(ctx, src.ID)
			if row.NextRunAt.Valid || row.ConsecutiveFailures != 0 {
				t.Errorf("stale run overwrote the schedule: next %q failures %d", row.NextRunAt.String, row.ConsecutiveFailures)
			}
			if run, err := e.q.LatestSourceRun(ctx, src.ID); err != nil || run.Ok != 0 {
				t.Errorf("run not recorded: %+v %v", run, err)
			}
			if len(e.checked) != 1 {
				t.Errorf("checked reports = %+v", e.checked)
			}
			if got := len(e.health) == 1; got != tc.wantHealth {
				t.Errorf("health reports = %+v, want reported %v", e.health, tc.wantHealth)
			}
		})
	}
}

// woken reports whether the loop has a wake-up waiting, and takes it.
func (e *env) woken() bool {
	select {
	case <-e.p.wake:
		return true
	default:
		return false
	}
}

func (e *env) calls() int {
	e.fake.mu.Lock()
	defer e.fake.mu.Unlock()
	return e.fake.calls
}

// TestPauseSurvivesRestart: pausing is saved, so a poller opened on the
// same database later (the app started again) is still paused.
func TestPauseSurvivesRestart(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	if err := e.p.SetPaused(ctx, true); err != nil {
		t.Fatal(err)
	}
	if e.woken() {
		t.Error("pausing should not wake the loop")
	}
	again := New(e.conn, sources.NewRegistryWith(e.fake), postings.New(e.conn), e.sec)
	if p, err := again.Paused(ctx); err != nil || !p {
		t.Fatalf("after a restart paused = %v %v, want true", p, err)
	}
	if err := again.SetPaused(ctx, false); err != nil {
		t.Fatal(err)
	}
	if p, err := e.p.Paused(ctx); err != nil || p {
		t.Errorf("after resuming paused = %v %v, want false", p, err)
	}
}

// TestPausedPassSkipsSchedule: while paused, the loop's pass leaves due
// sources alone; resuming wakes the loop and its next pass checks them.
func TestPausedPassSkipsSchedule(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	e.addSource(t, true) // never run, so due
	if err := e.p.SetPaused(ctx, true); err != nil {
		t.Fatal(err)
	}
	e.p.pass(ctx)
	if n := e.calls(); n != 0 {
		t.Fatalf("a paused pass checked %d sources", n)
	}
	if err := e.p.SetPaused(ctx, false); err != nil {
		t.Fatal(err)
	}
	if !e.woken() {
		t.Error("resuming should wake the loop")
	}
	e.p.pass(ctx)
	if n := e.calls(); n != 1 {
		t.Errorf("after resuming the pass made %d checks, want 1", n)
	}
}

// TestCheckNowWhilePaused: "Check now" checks every enabled source once
// even while paused, and the schedule stays paused after it.
func TestCheckNowWhilePaused(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	src := e.addSource(t, true)
	if _, err := e.p.RunSource(ctx, src.ID); err != nil { // not due again for an hour
		t.Fatal(err)
	}
	if err := e.p.SetPaused(ctx, true); err != nil {
		t.Fatal(err)
	}
	if err := e.p.CheckNow(ctx); err != nil {
		t.Fatal(err)
	}
	if !e.woken() {
		t.Error("Check now should wake the loop")
	}
	e.p.pass(ctx)
	if n := e.calls(); n != 2 {
		t.Fatalf("Check now while paused made %d checks in all, want 2", n)
	}
	// The source is due again: the schedule stays paused.
	*e.now = e.now.Add(2 * DefaultInterval)
	e.p.pass(ctx)
	if n := e.calls(); n != 2 {
		t.Errorf("a paused pass after Check now made %d checks in all, want 2", n)
	}
	if p, _ := e.p.Paused(ctx); !p {
		t.Error("Check now should not resume checking")
	}
}
