package extract_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DingVersion3/zelverra/internal/ai"
	"github.com/DingVersion3/zelverra/internal/db"
	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/extract"
	"github.com/DingVersion3/zelverra/internal/postings"
	"github.com/DingVersion3/zelverra/internal/rules"
	"github.com/DingVersion3/zelverra/internal/sources"
)

// fakeDoer answers like a router: it tries its replies in order until one
// passes the validator, and fails with an OutputError when none does.
type fakeDoer struct {
	mu      sync.Mutex
	err     error                 // returned instead of a reply when set
	replies func(string) []string // by prompt
	calls   int
	titles  []string
}

func (d *fakeDoer) Do(ctx context.Context, req ai.Request, validate ai.Validator) (ai.Reply, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls++
	d.titles = append(d.titles, titleOf(req.Prompt))
	if d.err != nil {
		return ai.Reply{}, d.err
	}
	var last error
	for _, r := range d.replies(req.Prompt) {
		if last = validate(json.RawMessage(r)); last == nil {
			return ai.Reply{JSON: json.RawMessage(r), SlotID: 42, Model: "tiny-model"}, nil
		}
	}
	return ai.Reply{}, &ai.OutputError{Err: last}
}

func (d *fakeDoer) set(err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.err = err
}

func (d *fakeDoer) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls
}

func titleOf(prompt string) string {
	_, rest, _ := strings.Cut(prompt, "Title: ")
	t, _, _ := strings.Cut(rest, "\n")
	return t
}

// reply is a valid reply for a posting titled title asking for years.
func reply(title string, years int) string {
	return fmt.Sprintf(`{"title": %q, "seniority": "unknown", "years_required": %d, "stack": ["Excel"], "work_modes": [],
"locations": [], "salary": null, "ambiguities": []}`, title, years)
}

type env struct {
	q      *store.Queries
	ps     *postings.Store
	doer   *fakeDoer
	w      *extract.Worker
	counts []int
}

func newEnv(t *testing.T) (*env, func() *store.Queries) {
	t.Helper()
	conn, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	e := &env{ps: postings.New(conn), doer: &fakeDoer{replies: func(p string) []string { return []string{reply(titleOf(p), 2)} }}}
	e.w = extract.NewWorker(conn, e.doer, e.ps.Rejudge)
	e.w.OnFacts = func(n int) { e.counts = append(e.counts, n) }
	e.q = store.New(conn)
	return e, func() *store.Queries { return e.q }
}

func posting(key, title, text string) sources.Posting {
	return sources.Posting{Key: key, Company: "Bolt Grocers", Title: title, Description: text,
		Locations: []string{"Springfield, IL"}, URL: "https://example.com/" + key}
}

func (e *env) ingest(t *testing.T, ps ...sources.Posting) {
	t.Helper()
	if _, err := e.ps.Ingest(context.Background(), 0, sources.Result{Postings: ps}); err != nil {
		t.Fatal(err)
	}
}

// id finds a posting by key, duplicates included.
func (e *env) id(t *testing.T, key string) int64 {
	t.Helper()
	r, err := e.q.GetPostingByKey(context.Background(), key)
	if err != nil {
		t.Fatalf("posting %s: %v", key, err)
	}
	return r.ID
}

func (e *env) row(t *testing.T, key string) postings.Row {
	t.Helper()
	r, err := e.ps.Get(context.Background(), e.id(t, key))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (e *env) facts(t *testing.T, q *store.Queries, key string) (store.PostingFact, bool) {
	t.Helper()
	f, err := q.GetPostingFacts(context.Background(), store.GetPostingFactsParams{ContentHash: e.row(t, key).ContentHash, SchemaVersion: extract.SchemaVersion})
	return f, err == nil
}

func waiting(t *testing.T, w *extract.Worker) int {
	t.Helper()
	n, err := w.Waiting(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestWorkerReadsAndCaches(t *testing.T) {
	e, q := newEnv(t)
	ctx := context.Background()
	e.ingest(t, posting("rss:a:1", "Cashier", "Run the till."), posting("rss:a:2", "Night Stocker", "Stock shelves."))
	if n := waiting(t, e.w); n != 2 {
		t.Fatalf("waiting = %d", n)
	}
	n, err := e.w.ReadWaiting(ctx)
	if err != nil || n != 2 || e.doer.count() != 2 {
		t.Fatalf("read %d, %v, %d calls", n, err, e.doer.count())
	}
	if len(e.counts) != 1 || e.counts[0] != 2 {
		t.Errorf("OnFacts = %v", e.counts)
	}
	// Newest first: the second posting was stored last, with the same
	// time, so the higher id goes first.
	if e.doer.titles[0] != "Night Stocker" {
		t.Errorf("order = %v", e.doer.titles)
	}
	f, ok := e.facts(t, q(), "rss:a:1")
	if !ok || f.State != extract.StateDone || f.Model != "tiny-model" || f.SlotID.Valid || f.Attempts != 1 {
		t.Errorf("stored = %+v (a slot that is not set up is not linked)", f)
	}
	var facts extract.Facts
	if err := json.Unmarshal([]byte(f.Facts), &facts); err != nil || facts.Title != "Cashier" || *facts.YearsRequired != 2 {
		t.Errorf("facts = %+v, %v", facts, err)
	}
	if waiting(t, e.w) != 0 || e.w.NoModel() {
		t.Error("nothing should be waiting")
	}

	// Nothing is sent again, for the same posting or for another posting
	// with the same text: a company board's copy of a feed posting.
	if n, _ := e.w.ReadWaiting(ctx); n != 0 || e.doer.count() != 2 {
		t.Errorf("second pass read %d, %d calls", n, e.doer.count())
	}
	e.ingest(t, posting("greenhouse:bolt:1", "Cashier", "Run the till."))
	if e.row(t, "greenhouse:bolt:1").ContentHash != e.row(t, "rss:a:1").ContentHash {
		t.Fatal("the copies should share a text")
	}
	if n, _ := e.w.ReadWaiting(ctx); n != 0 || e.doer.count() != 2 {
		t.Errorf("the same text was sent again: %d calls", e.doer.count())
	}

	// An edit is a new text and is read; editing back is a cache hit.
	e.ingest(t, posting("rss:a:2", "Night Stocker", "Stock shelves at night."))
	if waiting(t, e.w) != 1 {
		t.Error("an edited posting waits")
	}
	e.w.ReadWaiting(ctx)
	e.ingest(t, posting("rss:a:2", "Night Stocker", "Stock shelves."))
	if n, _ := e.w.ReadWaiting(ctx); n != 0 || e.doer.count() != 3 {
		t.Errorf("edit back read %d, %d calls", n, e.doer.count())
	}
}

// Only open, listed postings the rules let through are read.
func TestWorkerSkipsFilteredClosedAndDuplicates(t *testing.T) {
	e, q := newEnv(t)
	ctx := context.Background()
	if _, err := q().CreateRule(ctx, store.CreateRuleParams{Kind: string(rules.KindTitleExclude), Value: "manager", NormValue: "manager"}); err != nil {
		t.Fatal(err)
	}
	e.ingest(t, posting("rss:a:1", "Store Manager", "Manage."), posting("rss:a:2", "Cashier", "Till."), posting("rss:b:2", "Cashier", "Till."))
	if _, err := e.ps.Ingest(ctx, 0, sources.Result{Postings: []sources.Posting{posting("rss:a:3", "Clerk", "File.")}}); err != nil {
		t.Fatal(err)
	}
	if err := q().ClosePosting(ctx, store.ClosePostingParams{ClosedAt: sqlNow(), ID: e.id(t, "rss:a:3")}); err != nil {
		t.Fatal(err)
	}
	if n := waiting(t, e.w); n != 1 {
		t.Fatalf("waiting = %d, want only the cashier", n)
	}
	e.w.ReadWaiting(ctx)
	if e.doer.count() != 1 || e.doer.titles[0] != "Cashier" {
		t.Errorf("sent %v", e.doer.titles)
	}
}

func TestWorkerFailuresAndAttemptCap(t *testing.T) {
	e, q := newEnv(t)
	ctx := context.Background()
	e.doer.replies = func(string) []string { return []string{`{"title": "x"}`, `not json`} }
	e.ingest(t, posting("rss:a:1", "Cashier", "Run the till."))
	for pass := 1; pass <= extract.MaxAttempts; pass++ {
		n, err := e.w.ReadWaiting(ctx)
		if err != nil || n != 1 {
			t.Fatalf("pass %d: read %d, %v", pass, n, err)
		}
		f, _ := e.facts(t, q(), "rss:a:1")
		if f.State != extract.StateFailed || f.Attempts != int64(pass) || f.Facts != "{}" {
			t.Fatalf("pass %d stored %+v", pass, f)
		}
		if f.Error != "Every AI model failed to read this posting: the model's reply was not valid." {
			t.Errorf("error = %q", f.Error)
		}
	}
	if e.doer.count() != extract.MaxAttempts {
		t.Errorf("one try per pass: %d calls", e.doer.count())
	}
	if n, _ := e.w.ReadWaiting(ctx); n != 0 || waiting(t, e.w) != 0 || e.doer.count() != extract.MaxAttempts {
		t.Error("a text that failed every attempt is left alone")
	}
	if e.w.NoModel() {
		t.Error("a model answered, so there is one")
	}

	// Reset, and it is read again; success replaces the failure.
	if _, err := q().ResetFactsAttempts(ctx, store.ResetFactsAttemptsParams{ContentHash: e.row(t, "rss:a:1").ContentHash, SchemaVersion: extract.SchemaVersion}); err != nil {
		t.Fatal(err)
	}
	e.doer.replies = func(p string) []string { return []string{`nope`, reply(titleOf(p), 1)} }
	if n, _ := e.w.ReadWaiting(ctx); n != 1 {
		t.Error("a reset posting is read again")
	}
	if f, _ := e.facts(t, q(), "rss:a:1"); f.State != extract.StateDone || f.Error != "" {
		t.Errorf("stored %+v", f)
	}
}

func TestWorkerErrorsInPlainWords(t *testing.T) {
	for _, tt := range []struct {
		err  error
		want string
	}{
		{&ai.AuthError{Err: errors.New("401 SECRET-KEY")}, "refused the API key"},
		{&ai.LimitError{Err: errors.New("429")}, "usage limit"},
		{fmt.Errorf("all slots: %w", &ai.UnavailableError{Err: errors.New("dial tcp")}), "could not be reached"},
		{context.DeadlineExceeded, "too long"},
		{errors.New("posting text: SECRET-TEXT"), "Every AI model failed to read this posting."},
	} {
		got := extract.PlainError(tt.err)
		if !strings.Contains(got, tt.want) || strings.Contains(got, "SECRET") {
			t.Errorf("PlainError(%v) = %q", tt.err, got)
		}
	}
}

func TestWorkerPausesWithoutAModel(t *testing.T) {
	e, q := newEnv(t)
	ctx := context.Background()
	e.doer.set(fmt.Errorf("router: %w", ai.ErrNoSlot))
	e.ingest(t, posting("rss:a:1", "Cashier", "Till."), posting("rss:a:2", "Clerk", "File."))
	n, err := e.w.ReadWaiting(ctx)
	if err != nil || n != 0 || e.doer.count() != 1 {
		t.Fatalf("read %d, %v, %d calls: the batch should stop at the first ErrNoSlot", n, err, e.doer.count())
	}
	if !e.w.NoModel() || waiting(t, e.w) != 2 || len(e.counts) != 0 {
		t.Errorf("no model %v, waiting %d, OnFacts %v", e.w.NoModel(), waiting(t, e.w), e.counts)
	}
	if _, ok := e.facts(t, q(), "rss:a:1"); ok {
		t.Error("no try is counted without a model")
	}
	// Forget ("Remove all my data") clears it.
	e.w.Forget()
	if e.w.NoModel() {
		t.Error("NoModel still set after Forget")
	}
	e.doer.set(nil)
	if n, _ := e.w.ReadWaiting(ctx); n != 2 || e.w.NoModel() {
		t.Errorf("read %d once a model is there", n)
	}
}

// Facts stored under an older schema version are stale: the text is read
// again.
func TestWorkerRereadsAfterSchemaBump(t *testing.T) {
	e, q := newEnv(t)
	ctx := context.Background()
	e.ingest(t, posting("rss:a:1", "Cashier", "Till."))
	if err := q().SaveFactsDone(ctx, store.SaveFactsDoneParams{
		ContentHash: e.row(t, "rss:a:1").ContentHash, SchemaVersion: extract.SchemaVersion - 1, Facts: reply("Cashier", 9),
		Model: "old-model", ExtractedAt: "2026-01-01T00:00:00.000Z",
	}); err != nil {
		t.Fatal(err)
	}
	if waiting(t, e.w) != 1 {
		t.Fatal("old facts should not count")
	}
	if n, _ := e.w.ReadWaiting(ctx); n != 1 || e.doer.count() != 1 {
		t.Errorf("read %d, %d calls", n, e.doer.count())
	}
}

// The years extraction reads feed the rules: over the maximum filters a
// posting out, and the stored facts keep counting when the rules re-run.
func TestWorkerAppliesYearsRule(t *testing.T) {
	e, q := newEnv(t)
	ctx := context.Background()
	two := 2
	if err := rules.SaveSettings(ctx, q(), rules.Settings{MaxYearsRequired: &two}); err != nil {
		t.Fatal(err)
	}
	e.doer.replies = func(p string) []string {
		if titleOf(p) == "Senior Clerk" {
			return []string{reply("Senior Clerk", 5)}
		}
		return []string{reply(titleOf(p), 1)}
	}
	e.ingest(t, posting("rss:a:1", "Cashier", "Till."), posting("rss:a:2", "Senior Clerk", "File."))
	e.w.ReadWaiting(ctx)
	if r := e.row(t, "rss:a:2"); r.Status != "filtered_out" || r.FilterCode != string(rules.CodeYears) || r.FilterDetail != "5" {
		t.Errorf("senior clerk = %s %s %s", r.Status, r.FilterCode, r.FilterDetail)
	}
	if r := e.row(t, "rss:a:1"); r.Status != "found" || r.FilterCode != "" {
		t.Errorf("cashier = %s %s", r.Status, r.FilterCode)
	}

	// A company board's copy of the same text is judged with the cached
	// years as it is stored, with no AI call.
	e.ingest(t, posting("greenhouse:bolt:2", "Senior Clerk", "File."))
	if r := e.row(t, "greenhouse:bolt:2"); r.FilterCode != string(rules.CodeYears) || e.doer.count() != 2 {
		t.Errorf("copy = %s, %d calls", r.FilterCode, e.doer.count())
	}

	// Raising the maximum brings it back when the rules re-run.
	ten := 10
	if err := rules.SaveSettings(ctx, q(), rules.Settings{MaxYearsRequired: &ten}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ps.Refilter(ctx); err != nil {
		t.Fatal(err)
	}
	if r := e.row(t, "rss:a:2"); r.Status != "found" {
		t.Errorf("after raising the maximum = %s %s", r.Status, r.FilterCode)
	}
	one := 1
	rules.SaveSettings(ctx, q(), rules.Settings{MaxYearsRequired: &one})
	e.ps.Refilter(ctx)
	if r := e.row(t, "greenhouse:bolt:2"); r.Status != "filtered_out" || r.FilterDetail != "5" {
		t.Errorf("refilter should use stored years: %s %s", r.Status, r.FilterCode)
	}
	if r := e.row(t, "rss:a:1"); r.Status != "found" {
		t.Error("years at the maximum pass")
	}
}

func TestWorkerRunWakes(t *testing.T) {
	e, _ := newEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan int, 4)
	e.w.OnFacts = func(n int) { got <- n }
	e.ps.OnChange = e.w.Wake
	done := make(chan struct{})
	go func() { e.w.Run(ctx); close(done) }()
	e.ingest(t, posting("rss:a:1", "Cashier", "Till.")) // OnChange wakes it
	select {
	case n := <-got:
		if n != 1 {
			t.Errorf("OnFacts(%d)", n)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the worker did not wake")
	}
	cancel()
	<-done
}

func sqlNow() sql.NullString {
	return sql.NullString{String: "2026-12-15T00:00:00.000Z", Valid: true}
}

// TestWorkerSurvivesPanic: a posting that trips a bug counts a failed try
// instead of crashing the app (and again at every start).
func TestWorkerSurvivesPanic(t *testing.T) {
	e, q := newEnv(t)
	ctx := context.Background()
	e.doer.replies = func(string) []string { panic("a bug") }
	e.ingest(t, posting("rss:a:1", "Cashier", "Run the till."))
	if n, err := e.w.ReadWaiting(ctx); err != nil || n != 1 {
		t.Fatalf("read %d, %v", n, err)
	}
	f, _ := e.facts(t, q(), "rss:a:1")
	if f.State != extract.StateFailed || f.Attempts != 1 || f.Error == "" {
		t.Errorf("stored %+v", f)
	}
}
