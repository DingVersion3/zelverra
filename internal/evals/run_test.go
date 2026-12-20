package evals

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/DingVersion3/zelverra/internal/ai"
	"github.com/DingVersion3/zelverra/internal/extract"
)

// fakeDoer answers calls in order, like a router with one slot: a reply is
// validated, and a reply that fails validation is an OutputError.
type fakeDoer struct {
	replies []any // extract.Facts, json.RawMessage or error
	calls   int
}

func (f *fakeDoer) Do(_ context.Context, _ ai.Request, validate ai.Validator) (ai.Reply, error) {
	r := f.replies[f.calls%len(f.replies)]
	f.calls++
	var raw json.RawMessage
	switch v := r.(type) {
	case error:
		return ai.Reply{}, v
	case json.RawMessage:
		raw = v
	default:
		raw, _ = json.Marshal(v)
	}
	if validate != nil {
		if err := validate(raw); err != nil {
			return ai.Reply{}, &ai.OutputError{Err: err}
		}
	}
	return ai.Reply{JSON: raw, Model: "fake"}, nil
}

const secretText = "SECRET-POSTING-TEXT"

func testCase(id, occ string, labels extract.Facts) Case {
	return Case{ID: id, Occupation: occ, Input: CaseInput{
		Title: "Cashier", Company: "Made Up Co", Location: "Wichita, KS",
		Text: secretText + " ask about weekend shifts " + id,
	}, Labels: labels}
}

func cashierFacts() extract.Facts {
	return extract.Facts{
		Title: "Cashier", Seniority: "unknown", Stack: []string{"POS system"},
		WorkModes: []string{"onsite"}, Locations: []string{"Wichita, KS"},
		Salary:      sal(fp(13.75), fp(13.75), "USD", "hour"),
		Ambiguities: []extract.Ambiguity{{Field: "other", Phrase: "weekend shifts", Question: "Weekends?"}},
	}
}

func TestRun(t *testing.T) {
	want := cashierFacts()
	wrongTitle := want
	wrongTitle.Title = "LABEL-VALUE-GOT"
	wrongTitle.Ambiguities = nil
	labelled := want
	labelled.Title = "LABEL-VALUE-WANT"
	cases := []Case{
		testCase("a1", "cashiers", want),
		testCase("a2", "cashiers", want),
		testCase("b1", "nurses", labelled),
		testCase("b2", "nurses", want),
	}
	d := &fakeDoer{replies: []any{
		want,
		&ai.AuthError{Err: errors.New("bad key")},
		wrongTitle,
		json.RawMessage(`{"title": 7}`), // fails validation
	}}
	var progress []string
	r := Run(context.Background(), d, cases, Options{Model: "fake-1", Progress: func(done, total int, res CaseResult) {
		progress = append(progress, res.ID)
		if total != 4 || done != len(progress) {
			t.Errorf("progress %d/%d", done, total)
		}
	}})
	if strings.Join(progress, " ") != "a1 a2 b1 b2" {
		t.Errorf("progress = %v", progress)
	}
	if r.Cases != 4 || r.Errors != 2 || r.Model != "fake-1" {
		t.Errorf("cases %d errors %d model %q", r.Cases, r.Errors, r.Model)
	}
	res := r.Results
	if res[0].Overall != 1 || res[0].ErrorKind != "" || len(res[0].Diffs) != 0 {
		t.Errorf("a1 = %+v", res[0])
	}
	if res[1].Overall != 0 || res[1].ErrorKind != "auth" || res[1].Error == "" {
		t.Errorf("a2 = %+v", res[1])
	}
	if !near(res[2].Overall, 6.0/7) || len(res[2].Diffs) != 1 || res[2].Diffs[0].Field != "title" ||
		string(res[2].Diffs[0].Got) != `"LABEL-VALUE-GOT"` || string(res[2].Diffs[0].Want) != `"LABEL-VALUE-WANT"` {
		t.Errorf("b1 = %+v", res[2])
	}
	if res[2].Ambiguities != (Ambiguities{Got: 0, Want: 1}) {
		t.Errorf("b1 ambiguities = %+v", res[2].Ambiguities)
	}
	if res[3].Overall != 0 || res[3].ErrorKind != "output" {
		t.Errorf("b2 = %+v", res[3])
	}

	if !near(r.Overall, (1+6.0/7)/4) {
		t.Errorf("overall = %v", r.Overall)
	}
	if !near(r.Fields.Title, 0.25) || !near(r.Fields.Seniority, 0.5) {
		t.Errorf("fields = %+v", r.Fields)
	}
	if len(r.Occupations) != 2 || r.Occupations[0].Occupation != "cashiers" || r.Occupations[0].Overall != 0.5 ||
		r.Occupations[0].Errors != 1 || !near(r.Occupations[1].Overall, 3.0/7) || r.Occupations[1].Cases != 2 {
		t.Errorf("occupations = %+v", r.Occupations)
	}
	if r.Ambiguities != (Ambiguities{Got: 1, Want: 4}) {
		t.Errorf("ambiguities = %+v", r.Ambiguities)
	}
	if r.ErrorRate() != 0.5 {
		t.Errorf("error rate = %v", r.ErrorRate())
	}

	md := r.Markdown()
	for _, want := range []string{"Overall: **0.464**", "| title | 0.250 |", "| nurses | 2 | 1 | 0.429 |", "LABEL-VALUE-GOT", "failed (auth)"} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown lacks %q:\n%s", want, md)
		}
	}
	// Worst first: the failed cases come before the perfect one.
	if strings.Index(md, "**a2**") > strings.Index(md, "**a1**") {
		t.Errorf("cases are not worst first:\n%s", md)
	}
}

func TestRunRedact(t *testing.T) {
	want := cashierFacts()
	got := want
	got.Title = "LABEL-VALUE-GOT"
	got.Stack = []string{"LABEL-VALUE-STACK"}
	cases := []Case{testCase("a1", "cashiers", want), testCase("a2", "cashiers", want)}
	d := &fakeDoer{replies: []any{got, &ai.OutputError{Err: errors.New("reply quoted " + secretText)}}}
	full := Run(context.Background(), d, cases, Options{})
	r := full.Redact()
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	out := string(b) + r.Markdown()
	for _, leak := range []string{secretText, "LABEL-VALUE", "Wichita", "POS system", "Cashier", "weekend"} {
		if strings.Contains(out, leak) {
			t.Errorf("redacted report holds %q:\n%s", leak, out)
		}
	}
	if !r.Redacted || r.Results[0].Diffs[0].Field != "title" || r.Results[1].ErrorKind != "output" || r.Overall != full.Overall {
		t.Errorf("redaction dropped scores: %+v", r)
	}
	if strings.Contains(r.Markdown(), "a1") {
		t.Error("a redacted summary should hold aggregates only")
	}
	// The original keeps its details.
	if full.Results[1].Error == "" || full.Results[0].Diffs[0].Got == nil {
		t.Error("Redact changed the original report")
	}
}

func TestRunCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	d := &fakeDoer{replies: []any{cashierFacts()}}
	r := Run(ctx, d, []Case{testCase("a1", "cashiers", cashierFacts())}, Options{})
	if d.calls != 0 || r.Errors != 1 || r.Results[0].ErrorKind != "canceled" {
		t.Errorf("calls %d, report %+v", d.calls, r)
	}
}

func TestErrorKind(t *testing.T) {
	for want, err := range map[string]error{
		"limit":       &ai.LimitError{Err: errors.New("x")},
		"auth":        &ai.AuthError{Err: errors.New("x")},
		"unavailable": &ai.UnavailableError{Err: errors.New("x")},
		"output":      &ai.OutputError{Err: errors.New("x")},
		"canceled":    context.DeadlineExceeded,
		"other":       errors.New("x"),
	} {
		if got := errorKind(errors.Join(errors.New("wrapped"), err)); got != want {
			t.Errorf("errorKind(%v) = %q, want %q", err, got, want)
		}
	}
}
