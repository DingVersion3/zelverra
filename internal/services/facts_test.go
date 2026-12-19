package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/DingVersion3/zelverra/internal/ai"
	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/extract"
	"github.com/DingVersion3/zelverra/internal/rules"
)

// cannedDoer answers every request with one reply, checked like the router
// checks it, or fails with err.
type cannedDoer struct {
	reply string
	err   error
	calls int
}

func (d *cannedDoer) Do(_ context.Context, _ ai.Request, validate ai.Validator) (ai.Reply, error) {
	d.calls++
	if d.err != nil {
		return ai.Reply{}, d.err
	}
	if err := validate(json.RawMessage(d.reply)); err != nil {
		return ai.Reply{}, &ai.OutputError{Err: err}
	}
	return ai.Reply{JSON: json.RawMessage(d.reply), Model: "tiny-model"}, nil
}

const clerkFacts = `{"title": "Office Clerk", "seniority": "unknown", "years_required": 2, "stack": ["Excel", "Filing"],
"work_modes": ["onsite"], "locations": ["Springfield, IL"], "salary": {"min": 24, "max": 31.5, "currency": "USD", "period": "hour"},
"ambiguities": [{"field": "other", "phrase": "File things", "question": "Which things?"}]}`

// withWorker gives the env's posting service an extraction worker over d.
func (e *testEnv) withWorker(d ai.Doer) *extract.Worker {
	w := extract.NewWorker(e.conn, d, e.postings.store.Rejudge)
	e.postings.worker = w
	return w
}

func (e *testEnv) clerk(t *testing.T) int64 {
	t.Helper()
	ctx := context.Background()
	src := e.addBoard(t)
	if _, err := e.sources.CheckSource(ctx, src.ID); err != nil {
		t.Fatal(err)
	}
	page, err := e.postings.ListPostings(ctx, PostingQuery{Search: "Clerk"})
	if err != nil || len(page.Postings) != 1 {
		t.Fatalf("clerk = %+v, %v", page, err)
	}
	return page.Postings[0].ID
}

func (e *testEnv) factsOf(t *testing.T, id int64) PostingFacts {
	t.Helper()
	d, err := e.postings.GetPosting(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if f := d.Facts; f.Stack == nil || f.WorkModes == nil || f.Locations == nil || f.Ambiguities == nil {
		t.Errorf("facts have a nil list: %+v", f)
	}
	return d.Facts
}

func TestFactsDone(t *testing.T) {
	e := newEnv(t)
	id := e.clerk(t)
	if f := e.factsOf(t, id); f.State != ExtractionPending {
		t.Errorf("before extraction = %+v", f)
	}
	w := e.withWorker(&cannedDoer{reply: clerkFacts})
	if _, err := w.ReadWaiting(context.Background()); err != nil {
		t.Fatal(err)
	}
	f := e.factsOf(t, id)
	lo, hi, two := 24.0, 31.5, 2.0
	want := PostingFacts{
		State: ExtractionDone, Seniority: "", YearsRequired: &two, YearsText: "2 years", Stack: []string{"Excel", "Filing"},
		WorkModes: []WorkMode{WorkModeOnsite}, Locations: []string{"Springfield, IL"},
		Salary:      &SalaryFacts{Min: &lo, Max: &hi, Currency: "USD", Period: SalaryHour, Text: "$24–$31.50 an hour"},
		Ambiguities: []Ambiguity{{Field: FactOther, Phrase: "File things", Question: "Is this fine for you?", Waiting: true}}, // the app writes the question, not the model; it waits in the queue
		Model:       "tiny-model", ExtractedAt: f.ExtractedAt,
	}
	if !reflect.DeepEqual(f, want) || f.ExtractedAt == "" {
		t.Errorf("facts = %+v\nwant    %+v", f, want)
	}
}

func TestFactsFailedAndReadAgain(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := e.clerk(t)
	d := &cannedDoer{reply: `{"title": ""}`}
	w := e.withWorker(d)
	for i := 1; i <= extract.MaxAttempts; i++ {
		w.ReadWaiting(ctx)
		f := e.factsOf(t, id)
		if i < extract.MaxAttempts && f.State != ExtractionPending {
			t.Errorf("after %d tries = %+v, want pending while tries are left", i, f)
		}
		if i == extract.MaxAttempts && (f.State != ExtractionFailed || f.Error == "") {
			t.Errorf("after every try = %+v", f)
		}
	}
	calls := d.calls

	again, err := e.postings.ReadPostingAgain(ctx, id)
	if err != nil || again.Facts.State != ExtractionPending || again.Summary.ID != id {
		t.Fatalf("ReadPostingAgain = %+v, %v", again.Facts, err)
	}
	d.reply = clerkFacts
	w.ReadWaiting(ctx)
	if d.calls != calls+1 || e.factsOf(t, id).State != ExtractionDone {
		t.Errorf("read again: %d calls, facts %+v", d.calls-calls, e.factsOf(t, id))
	}
	if again, _ := e.postings.ReadPostingAgain(ctx, id); again.Facts.State != ExtractionDone {
		t.Errorf("reading a done posting again keeps its facts: %+v", again.Facts)
	}
	if _, err := e.postings.ReadPostingAgain(ctx, 9999); err == nil {
		t.Error("missing posting should fail")
	}
}

func TestFactsNoModelAndSkipped(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := e.clerk(t)
	w := e.withWorker(&cannedDoer{err: ai.ErrNoSlot})
	w.ReadWaiting(ctx)
	if f := e.factsOf(t, id); f.State != ExtractionNoModel {
		t.Errorf("no model = %+v", f)
	}
	// ReadPostingAgain says pending: it has just woken the worker.
	if again, _ := e.postings.ReadPostingAgain(ctx, id); again.Facts.State != ExtractionPending {
		t.Errorf("read again = %+v", again.Facts)
	}

	// Filtered out by the rules: never read.
	q := store.New(e.conn)
	if _, err := q.CreateRule(ctx, store.CreateRuleParams{Kind: string(rules.KindTitleExclude), Value: "clerk", NormValue: "clerk"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.postings.store.Refilter(ctx); err != nil {
		t.Fatal(err)
	}
	if f := e.factsOf(t, id); f.State != ExtractionSkipped {
		t.Errorf("filtered out = %+v", f)
	}

	// Closed before it was read: skipped too.
	page, _ := e.postings.ListPostings(ctx, PostingQuery{Search: "Wrangler"})
	wrangler := page.Postings[0].ID
	if err := q.ClosePosting(ctx, store.ClosePostingParams{ClosedAt: sqlString("2026-12-15T00:00:00.000Z"), ID: wrangler}); err != nil {
		t.Fatal(err)
	}
	if f := e.factsOf(t, wrangler); f.State != ExtractionSkipped {
		t.Errorf("closed = %+v", f)
	}
}

// Years over the user's maximum hide a posting, in plain words, under the
// Rules screen and the seniority count.
func TestYearsRuleReason(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	id := e.clerk(t)
	one := 1
	if err := rules.SaveSettings(ctx, store.New(e.conn), rules.Settings{MaxYearsRequired: &one}); err != nil {
		t.Fatal(err)
	}
	e.withWorker(&cannedDoer{reply: clerkFacts}).ReadWaiting(ctx)
	d, err := e.postings.GetPosting(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	s := d.Summary
	if s.Status != StatusFilteredOut || s.FilterReason != "It asks for 2 years of experience, more than your maximum" ||
		s.FilterSettings != FilterSettingsRules || d.Facts.State != ExtractionDone {
		t.Errorf("summary = %+v, facts %s", s, d.Facts.State)
	}
	if got := filterReason(string(rules.CodeYears), "1", "Acme"); got != "It asks for 1 year of experience, more than your maximum" {
		t.Errorf("one year = %q", got)
	}
	c, err := e.postings.store.Counts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Both of the board's postings get the canned reply asking for 2
	// years (its ambiguity quotes only the clerk's text and is dropped
	// from the other), so both are hidden under seniority.
	if sum := summarize(c); sum.BySeniority != 2 || sum.FilteredOut != 2 {
		t.Errorf("summary = %+v", sum)
	}
}

func TestSalaryText(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	tests := []struct {
		lo, hi           *float64
		currency, period string
		want             string
	}{
		{f(24), f(31.5), "USD", "hour", "$24–$31.50 an hour"},
		{nil, f(90000), "USD", "year", "Up to $90,000 a year"},
		{f(40000), f(40000), "EUR", "year", "€40,000 a year"},
		{f(20), nil, "GBP", "hour", "From £20 an hour"},
		{f(1234567.891), f(2000000), "CHF", "month", "CHF 1,234,567.89–CHF 2,000,000 a month"},
		{f(150), f(150), "INR", "day", "₹150 a day"},
		{f(999.999), f(999.999), "USD", "week", "$1,000 a week"},
		{f(0.5), f(0.5), "JPY", "hour", "¥0.50 an hour"},
		{nil, nil, "USD", "hour", ""},
	}
	for _, tt := range tests {
		if got := salaryText(tt.lo, tt.hi, tt.currency, tt.period); got != tt.want {
			t.Errorf("salaryText = %q, want %q", got, tt.want)
		}
	}
}

func sqlString(s string) sql.NullString { return sql.NullString{String: s, Valid: true} }

func TestYearsText(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	for _, tc := range []struct {
		in   *float64
		want string
	}{
		{nil, "Not stated"},
		{f(0), "No experience required"},
		{f(0.5), "6 months"},
		{f(0.08), "1 month"},
		{f(1), "1 year"},
		{f(2.5), "2.5 years"},
		{f(10), "10 years"},
	} {
		if got := yearsText(tc.in); got != tc.want {
			t.Errorf("yearsText(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
