// Package poller runs every enabled source on a schedule. Each source has its
// own clock: a successful run waits the polling interval, and each failure in
// a row doubles the wait, up to six hours, so a broken source is never
// hammered. Every run is recorded, and a source that starts or stops failing
// is reported so the frontend can show or clear its banner.
package poller

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/dbtime"
	"github.com/DingVersion3/zelverra/internal/postings"
	"github.com/DingVersion3/zelverra/internal/secrets"
	"github.com/DingVersion3/zelverra/internal/sources"
)

const (
	// DefaultInterval is how long a healthy source waits between runs.
	DefaultInterval = 60 * time.Minute
	// IntervalSetting holds a custom interval in minutes.
	IntervalSetting = "polling.interval_minutes"
	// PausedSetting is "true" while the user has paused checking.
	PausedSetting = "polling.paused"

	// MoreDelay is the wait before the next run when a source said it has
	// postings left to read.
	MoreDelay    = 2 * time.Minute
	firstBackoff = 5 * time.Minute
	maxBackoff   = 6 * time.Hour
	tick         = time.Minute
	parallel     = 4
)

// SecretName is the credential-store name of one source's credential.
func SecretName(sourceID int64, field string) string {
	return "source." + strconv.FormatInt(sourceID, 10) + "." + field
}

// PrivatePartName is the credential-store name of the private part of a
// source's URL setting (see sources.Info.PrivateURLFields).
func PrivatePartName(sourceID int64, field string) string {
	return SecretName(sourceID, field+".private")
}

// PrivateMarkKey is the settings key that marks a URL field whose private
// part is in the credential store. Its value is random: it keeps two
// sources that differ only in their private parts apart in the settings
// (which must be unique per kind) without saying anything about them.
func PrivateMarkKey(field string) string { return field + ".private" }

// NewPrivateMark returns a fresh random value for PrivateMarkKey.
func NewPrivateMark() string {
	var b [8]byte
	rand.Read(b[:]) // never fails
	return hex.EncodeToString(b[:])
}

// WithPrivateParts returns cfg with the private part of each private URL
// field that carries its mark (PrivateMarkKey) joined back on from the
// credential store, and without the marks.
func WithPrivateParts(ctx context.Context, sec secrets.Store, sourceID int64, info sources.Info, cfg sources.Config) (sources.Config, error) {
	if len(info.PrivateURLFields) == 0 {
		return cfg, nil
	}
	out := make(sources.Config, len(cfg))
	for k, v := range cfg {
		out[k] = v
	}
	for _, f := range info.PrivateURLFields {
		marked := out[PrivateMarkKey(f)] != ""
		delete(out, PrivateMarkKey(f))
		if !marked {
			// A saved part is joined on only when this source's settings
			// say it has one: a part left under a reused id belongs to
			// another address.
			continue
		}
		v, err := sec.Get(ctx, PrivatePartName(sourceID, f))
		if errors.Is(err, secrets.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read the private part of a %s address from the credential store: %w", info.Label, err)
		}
		out[f] = sources.JoinPrivateURL(out[f], v)
	}
	return out, nil
}

// MovePrivateParts moves the private part of every private URL setting
// still saved in plain text (sources added before private parts were kept
// in the credential store) into the credential store, and returns how
// many it moved. When it moves any, it rebuilds the database file so the
// old text doesn't linger in freed pages. Run it at startup, before Run.
func (p *Poller) MovePrivateParts(ctx context.Context) (int, error) {
	rows, err := p.q.ListSources(ctx)
	if err != nil {
		return 0, fmt.Errorf("list sources: %w", err)
	}
	moved := 0
	for _, r := range rows {
		a, ok := p.registry.Get(sources.Kind(r.Kind))
		if !ok || len(a.Info().PrivateURLFields) == 0 {
			continue
		}
		var cfg sources.Config
		if err := json.Unmarshal([]byte(r.Config), &cfg); err != nil {
			return moved, fmt.Errorf("read settings of source %d: %w", r.ID, err)
		}
		changed := false
		for _, f := range a.Info().PrivateURLFields {
			pub, priv := sources.SplitPrivateURL(cfg[f])
			if pub == cfg[f] {
				continue
			}
			if priv != "" {
				if err := p.secrets.Set(ctx, PrivatePartName(r.ID, f), priv); err != nil {
					return moved, fmt.Errorf("save the private part of source %d's address: %w", r.ID, err)
				}
				cfg[PrivateMarkKey(f)] = NewPrivateMark()
			}
			cfg[f], changed = pub, true
		}
		if !changed {
			continue
		}
		raw, err := json.Marshal(cfg)
		if err != nil {
			return moved, fmt.Errorf("encode settings of source %d: %w", r.ID, err)
		}
		if err := p.q.UpdateSourceConfig(ctx, store.UpdateSourceConfigParams{Name: r.Name, Config: string(raw), ID: r.ID}); err != nil {
			return moved, fmt.Errorf("save settings of source %d: %w", r.ID, err)
		}
		moved++
	}
	if moved > 0 {
		for _, stmt := range []string{"VACUUM", "PRAGMA wal_checkpoint(TRUNCATE)"} {
			if _, err := p.db.ExecContext(ctx, stmt); err != nil {
				return moved, fmt.Errorf("clear old settings from the database file: %w", err)
			}
		}
	}
	return moved, nil
}

// HealthChange reports a source starting or stopping failing.
type HealthChange struct {
	SourceID int64
	Name     string
	Failing  bool
	Error    string
}

// Outcome is the result of one run.
type Outcome struct {
	SourceID int64
	OK       bool
	Error    string
	Fetched  int
	postings.IngestResult
}

// Poller schedules and runs sources.
type Poller struct {
	db       *sql.DB
	q        *store.Queries
	registry *sources.Registry
	postings *postings.Store
	secrets  secrets.Store
	now      func() time.Time

	// OnHealth is called when a source starts or stops failing.
	OnHealth func(HealthChange)
	// OnNew is called after a run that found new postings.
	OnNew func(count int)
	// OnChecked is called after every recorded run.
	OnChecked func(Outcome)

	mu sync.Mutex
	// running holds the cancel func of each source being polled.
	running map[int64]context.CancelFunc
	// held is set while Hold keeps polls from running.
	held bool
	// gate is held for reading by every poll and for writing by Hold, so
	// Hold waits for running polls and new ones wait for its release.
	gate sync.RWMutex
	wake chan struct{}
	// forced is set by CheckNow: the next pass of Run polls the due
	// sources even while checking is paused.
	forced atomic.Bool
}

// New returns a poller.
func New(db *sql.DB, registry *sources.Registry, ps *postings.Store, sec secrets.Store) *Poller {
	return &Poller{
		db:       db,
		q:        store.New(db),
		registry: registry,
		postings: ps,
		secrets:  sec,
		now:      time.Now,
		running:  map[int64]context.CancelFunc{},
		wake:     make(chan struct{}, 1),
	}
}

// Run polls due sources every minute until ctx ends.
func (p *Poller) Run(ctx context.Context) {
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		p.pass(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-p.wake:
		}
	}
}

// pass is one turn of Run: it polls the due sources unless checking is
// paused. A "Check now" since the last pass polls them even when paused:
// pausing stops the schedule, not a check the user asks for.
func (p *Poller) pass(ctx context.Context) {
	forced := p.forced.Swap(false)
	paused, err := p.Paused(ctx)
	if err != nil {
		log.Printf("poller: %v", err)
	}
	if forced || (err == nil && !paused) {
		p.RunDue(ctx)
	}
}

// Wake makes Run check for due sources now instead of at the next tick.
func (p *Poller) Wake() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// RunDue runs every enabled source whose next run time has passed, up to four
// at once, and waits for them.
func (p *Poller) RunDue(ctx context.Context) {
	due, err := p.q.ListDueSources(ctx, sql.NullString{String: dbtime.Format(p.now()), Valid: true})
	if err != nil {
		log.Printf("poller: list due sources: %v", err)
		return
	}
	sem := make(chan struct{}, parallel)
	var wg sync.WaitGroup
	for _, src := range due {
		wg.Add(1)
		sem <- struct{}{}
		go func(id int64) {
			defer wg.Done()
			defer func() { <-sem }()
			if _, err := p.RunSource(ctx, id); err != nil && !errors.Is(err, ErrAlreadyRunning) {
				log.Printf("poller: source %d: %v", id, err)
			}
		}(src.ID)
	}
	wg.Wait()
}

// CheckNow makes every enabled source due and wakes the loop, which checks
// them even while checking is paused.
func (p *Poller) CheckNow(ctx context.Context) error {
	srcs, err := p.q.ListSources(ctx)
	if err != nil {
		return fmt.Errorf("list sources: %w", err)
	}
	for _, s := range srcs {
		if s.Enabled == 0 || sources.Kind(s.Kind) == sources.KindLink {
			continue
		}
		if err := p.q.SetSourceSchedule(ctx, store.SetSourceScheduleParams{
			NextRunAt: sql.NullString{}, ConsecutiveFailures: s.ConsecutiveFailures, ID: s.ID,
		}); err != nil {
			return fmt.Errorf("schedule source %d: %w", s.ID, err)
		}
	}
	p.forced.Store(true)
	p.Wake()
	return nil
}

// Paused reports whether the user paused checking.
func (p *Poller) Paused(ctx context.Context) (bool, error) {
	v, err := p.q.GetSetting(ctx, PausedSetting)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read paused setting: %w", err)
	}
	return v == "true", nil
}

// SetPaused pauses or resumes the background schedule. The choice is saved,
// so it holds after a restart. A check already running finishes; resuming
// wakes the loop, so sources that fell due while paused are checked at once.
func (p *Poller) SetPaused(ctx context.Context, paused bool) error {
	if err := p.q.UpsertSetting(ctx, store.UpsertSettingParams{
		Key: PausedSetting, Value: strconv.FormatBool(paused),
	}); err != nil {
		return fmt.Errorf("save paused setting: %w", err)
	}
	if !paused {
		p.Wake()
	}
	return nil
}

// Hold stops polling for "Remove all my data": it cancels every running
// poll (a cancelled poll records nothing), waits for them to end, and makes
// new polls wait until release is called.
func (p *Poller) Hold() (release func()) {
	p.mu.Lock()
	p.held = true
	for _, cancel := range p.running {
		cancel()
	}
	p.mu.Unlock()
	p.gate.Lock()
	p.mu.Lock()
	p.held = false
	p.mu.Unlock()
	return p.gate.Unlock
}

// ErrAlreadyRunning means the source is being polled right now.
var ErrAlreadyRunning = errors.New("this source is already being checked")

// RunSource polls one source now, whatever its schedule, and records the run.
// A failed fetch is returned in the Outcome, not as an error; the error is
// for problems with Zelverra's own storage. A source removed during the run
// is skipped quietly, and one edited during the run keeps the schedule the
// edit gave it.
func (p *Poller) RunSource(ctx context.Context, id int64) (Outcome, error) {
	p.gate.RLock()
	defer p.gate.RUnlock()
	p.mu.Lock()
	if p.running[id] != nil {
		p.mu.Unlock()
		return Outcome{}, ErrAlreadyRunning
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if p.held {
		// Hold is waiting for running polls: this one records nothing.
		cancel()
	}
	p.running[id] = cancel
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.running, id)
		p.mu.Unlock()
	}()

	src, err := p.q.GetSource(ctx, id)
	if err != nil {
		return Outcome{}, fmt.Errorf("read source %d: %w", id, err)
	}
	prev, err := p.q.LatestSourceRun(ctx, id)
	hadRun := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Outcome{}, fmt.Errorf("read last run of source %d: %w", id, err)
	}

	started := p.now()
	out := Outcome{SourceID: id}
	res, fetchErr := p.fetch(ctx, src)
	if fetchErr == nil {
		out.Fetched = len(res.Postings)
		ing, err := p.postings.Ingest(ctx, id, res)
		if err != nil {
			fetchErr = fmt.Errorf("save postings: %w", err)
		} else {
			out.IngestResult = ing
		}
	}
	out.OK = fetchErr == nil
	if fetchErr != nil {
		out.Error = fetchErr.Error()
	}
	if ctx.Err() != nil {
		// Shutting down: don't record a cancelled run as a failure.
		return out, ctx.Err()
	}

	finished := p.now()
	failures := int64(0)
	next := finished.Add(p.interval(ctx))
	if out.OK && res.More {
		next = finished.Add(min(MoreDelay, p.interval(ctx)))
	}
	if !out.OK {
		failures = src.ConsecutiveFailures + 1
		next = finished.Add(Backoff(int(failures)))
	}
	stale, err := p.record(ctx, src, out, started, finished, next, failures)
	if errors.Is(err, errSourceGone) {
		// Removed while it was being checked: nothing left to record or report.
		return out, nil
	}
	if err != nil {
		return out, err
	}

	// Report a change only: ok (or never run) to failing, or failing to ok.
	// A run of settings the user has since changed says nothing about the
	// source's health now.
	wasFailing := hadRun && prev.Ok == 0
	if p.OnHealth != nil && !stale && wasFailing == out.OK {
		p.OnHealth(HealthChange{SourceID: id, Name: src.Name, Failing: !out.OK, Error: out.Error})
	}
	if p.OnNew != nil && out.New > 0 {
		p.OnNew(out.New)
	}
	if p.OnChecked != nil {
		p.OnChecked(out)
	}
	return out, nil
}

// errSourceGone means the source was removed while it was being checked.
var errSourceGone = errors.New("source was removed")

// record saves a finished run and the source's next run time in one
// transaction. The source is read again first, because the user may have
// changed it while it was being fetched:
//   - removed: nothing is saved and errSourceGone is returned;
//   - settings changed, switched on or off, or scheduled again (an edit
//     makes it due now): the run is saved but the schedule is left alone,
//     so the newer schedule stands, and stale reports whether the run used
//     settings that are no longer current.
func (p *Poller) record(ctx context.Context, src store.Source, out Outcome, started, finished time.Time, next time.Time, failures int64) (stale bool, err error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("start saving run of source %d: %w", src.ID, err)
	}
	defer tx.Rollback()
	q := p.q.WithTx(tx)

	cur, err := q.GetSource(ctx, src.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, errSourceGone
	}
	if err != nil {
		return false, fmt.Errorf("read source %d again: %w", src.ID, err)
	}
	stale = cur.Config != src.Config || cur.Enabled != src.Enabled
	rescheduled := cur.NextRunAt != src.NextRunAt || cur.ConsecutiveFailures != src.ConsecutiveFailures

	if err := q.CreateSourceRun(ctx, store.CreateSourceRunParams{
		SourceID: src.ID, StartedAt: dbtime.Format(started), FinishedAt: dbtime.Format(finished),
		Ok: boolInt(out.OK), Error: out.Error, Fetched: int64(out.Fetched),
		NewPostings: int64(out.New), ChangedPostings: int64(out.Changed),
	}); err != nil {
		return false, fmt.Errorf("record run of source %d: %w", src.ID, err)
	}
	if err := q.PruneSourceRuns(ctx, store.PruneSourceRunsParams{SourceID: src.ID, SourceID_2: src.ID}); err != nil {
		return false, fmt.Errorf("prune runs of source %d: %w", src.ID, err)
	}
	if !stale && !rescheduled {
		if err := q.SetSourceSchedule(ctx, store.SetSourceScheduleParams{
			NextRunAt: sql.NullString{String: dbtime.Format(next), Valid: true}, ConsecutiveFailures: failures, ID: src.ID,
		}); err != nil {
			return false, fmt.Errorf("schedule source %d: %w", src.ID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("save run of source %d: %w", src.ID, err)
	}
	return stale, nil
}

func (p *Poller) fetch(ctx context.Context, src store.Source) (sources.Result, error) {
	a, ok := p.registry.Get(sources.Kind(src.Kind))
	if !ok {
		return sources.Result{}, fmt.Errorf("no adapter for source kind %q", src.Kind)
	}
	var cfg sources.Config
	if err := json.Unmarshal([]byte(src.Config), &cfg); err != nil {
		return sources.Result{}, fmt.Errorf("read settings of %s: %w", src.Name, err)
	}
	cfg, err := WithPrivateParts(ctx, p.secrets, src.ID, a.Info(), cfg)
	if err != nil {
		return sources.Result{}, err
	}
	creds := sources.Credentials{}
	for _, f := range a.Info().CredentialFields {
		v, err := p.secrets.Get(ctx, SecretName(src.ID, f.Key))
		if errors.Is(err, secrets.ErrNotFound) {
			continue
		}
		if err != nil {
			return sources.Result{}, fmt.Errorf("read %s from the credential store: %w", f.Label, err)
		}
		creds[f.Key] = v
	}
	if inc, ok := a.(sources.Incremental); ok {
		return inc.FetchIncremental(ctx, cfg, creds, p.postings.Known(ctx))
	}
	return a.Fetch(ctx, cfg, creds)
}

func (p *Poller) interval(ctx context.Context) time.Duration {
	v, err := p.q.GetSetting(ctx, IntervalSetting)
	if err != nil {
		return DefaultInterval
	}
	m, err := strconv.Atoi(v)
	if err != nil || m < 15 || m > 24*60 {
		return DefaultInterval
	}
	return time.Duration(m) * time.Minute
}

// Backoff is the wait after n failures in a row: 5 minutes, doubling, at
// most 6 hours.
func Backoff(n int) time.Duration {
	d := firstBackoff
	for i := 1; i < n && d < maxBackoff; i++ {
		d *= 2
	}
	return min(d, maxBackoff)
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
