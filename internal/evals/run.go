package evals

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/DingVersion3/zelverra/internal/ai"
	"github.com/DingVersion3/zelverra/internal/extract"
)

// Options tune a run.
type Options struct {
	// Model is recorded in the report; it has no other effect.
	Model string
	// CaseTimeout bounds each case; zero leaves only ctx's bound.
	CaseTimeout time.Duration
	// Progress, when set, is called after each case. Log only the result's
	// ID, Overall, Duration and ErrorKind: its Error and Diffs can hold
	// posting text.
	Progress func(done, total int, r CaseResult)
}

// Report is a run's results.
type Report struct {
	Model      string    `json:"model,omitempty"`
	Started    time.Time `json:"started"`
	DurationMS int64     `json:"duration_ms"`
	Cases      int       `json:"cases"`
	Errors     int       `json:"errors"`
	// Overall is the mean of every case's overall score; a case that
	// failed scores 0.
	Overall float64     `json:"overall"`
	Fields  FieldScores `json:"fields"`
	// Occupations holds the means per occupation, by name.
	Occupations []GroupScore `json:"occupations"`
	Ambiguities Ambiguities  `json:"ambiguities"`
	// Redacted reports hold ids, field names and scores only: no posting
	// text, no field values, no error messages.
	Redacted bool         `json:"redacted"`
	Results  []CaseResult `json:"results"`
}

// GroupScore is the mean scores of a group of cases.
type GroupScore struct {
	Occupation string      `json:"occupation"`
	Cases      int         `json:"cases"`
	Errors     int         `json:"errors"`
	Overall    float64     `json:"overall"`
	Fields     FieldScores `json:"fields"`
}

// Ambiguities counts the ambiguities the model raised and the labels hold.
// They are not scored.
type Ambiguities struct {
	Got  int `json:"got"`
	Want int `json:"want"`
}

// CaseResult is one case's outcome.
type CaseResult struct {
	ID          string      `json:"id"`
	Occupation  string      `json:"occupation"`
	Overall     float64     `json:"overall"`
	Scores      FieldScores `json:"scores"`
	DurationMS  int64       `json:"duration_ms"`
	Ambiguities Ambiguities `json:"ambiguities"`
	// ErrorKind is set when extraction failed: limit, auth, unavailable,
	// output, canceled or other.
	ErrorKind string `json:"error_kind,omitempty"`
	// Error is the failure's message; dropped by Redact.
	Error string `json:"error,omitempty"`
	// Diffs lists the fields that scored below 1.
	Diffs []FieldDiff `json:"diffs,omitempty"`

	err error // the extraction error itself, for callers that react to its kind
}

// FieldDiff is one field that did not fully match. Got and Want are the
// field's JSON values; Redact drops them.
type FieldDiff struct {
	Field string          `json:"field"`
	Score float64         `json:"score"`
	Got   json.RawMessage `json:"got,omitempty"`
	Want  json.RawMessage `json:"want,omitempty"`
}

// Run extracts each case's facts through d, one case at a time, and scores
// them against the labels. A case whose extraction fails scores 0 and its
// error is recorded; the run goes on. Once ctx ends, the remaining cases
// are recorded as canceled.
func Run(ctx context.Context, d ai.Doer, cases []Case, opts Options) Report {
	start := time.Now()
	r := Report{Model: opts.Model, Started: start.UTC(), Cases: len(cases)}
	for i, c := range cases {
		res := runCase(ctx, d, c, opts.CaseTimeout)
		r.Results = append(r.Results, res)
		if opts.Progress != nil {
			opts.Progress(i+1, len(cases), res)
		}
	}
	r.DurationMS = time.Since(start).Milliseconds()
	r.aggregate()
	return r
}

func runCase(ctx context.Context, d ai.Doer, c Case, timeout time.Duration) CaseResult {
	res := CaseResult{ID: c.ID, Occupation: c.Occupation, Ambiguities: Ambiguities{Want: len(c.Labels.Ambiguities)}}
	if err := ctx.Err(); err != nil {
		res.ErrorKind, res.Error, res.err = "canceled", err.Error(), err
		return res
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	start := time.Now()
	got, _, err := extract.Extract(ctx, d, c.Input.Extract())
	res.DurationMS = time.Since(start).Milliseconds()
	if err != nil {
		res.ErrorKind, res.Error, res.err = errorKind(err), err.Error(), err
		return res
	}
	res.Scores = Score(got, c.Labels)
	res.Overall = res.Scores.Overall()
	res.Ambiguities.Got = len(got.Ambiguities)
	res.Diffs = diffs(res.Scores, got, c.Labels)
	return res
}

func errorKind(err error) string {
	var (
		limit *ai.LimitError
		auth  *ai.AuthError
		unav  *ai.UnavailableError
		out   *ai.OutputError
	)
	switch {
	case errors.As(err, &limit):
		return "limit"
	case errors.As(err, &auth):
		return "auth"
	case errors.As(err, &unav):
		return "unavailable"
	case errors.As(err, &out):
		return "output"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "canceled"
	}
	return "other"
}

func diffs(s FieldScores, got, want extract.Facts) []FieldDiff {
	g, w := fieldValues(got), fieldValues(want)
	var out []FieldDiff
	for _, f := range Fields {
		if sc := s.Get(f); sc < 1 {
			out = append(out, FieldDiff{Field: f, Score: sc, Got: g[f], Want: w[f]})
		}
	}
	return out
}

func fieldValues(f extract.Facts) map[string]json.RawMessage {
	b, err := json.Marshal(f)
	if err != nil {
		return nil
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(b, &m) != nil {
		return nil
	}
	return m
}

// aggregate fills the report's means from its results.
func (r *Report) aggregate() {
	r.Errors, r.Overall, r.Fields, r.Ambiguities = 0, 0, FieldScores{}, Ambiguities{}
	groups := map[string]*GroupScore{}
	for _, res := range r.Results {
		g := groups[res.Occupation]
		if g == nil {
			g = &GroupScore{Occupation: res.Occupation}
			groups[res.Occupation] = g
		}
		g.Cases++
		if res.ErrorKind != "" {
			r.Errors++
			g.Errors++
		}
		r.Overall += res.Overall
		g.Overall += res.Overall
		for _, f := range Fields {
			*r.Fields.ptr(f) += res.Scores.Get(f)
			*g.Fields.ptr(f) += res.Scores.Get(f)
		}
		r.Ambiguities.Got += res.Ambiguities.Got
		r.Ambiguities.Want += res.Ambiguities.Want
	}
	divide(&r.Overall, &r.Fields, len(r.Results))
	r.Occupations = nil
	for _, g := range groups {
		divide(&g.Overall, &g.Fields, g.Cases)
		r.Occupations = append(r.Occupations, *g)
	}
	sort.Slice(r.Occupations, func(i, j int) bool { return r.Occupations[i].Occupation < r.Occupations[j].Occupation })
}

func divide(overall *float64, fields *FieldScores, n int) {
	if n == 0 {
		return
	}
	*overall /= float64(n)
	for _, f := range Fields {
		*fields.ptr(f) /= float64(n)
	}
}

// ErrorRate is the share of cases that failed.
func (r Report) ErrorRate() float64 {
	if r.Cases == 0 {
		return 0
	}
	return float64(r.Errors) / float64(r.Cases)
}

// Redact returns a copy holding only ids, field names and scores: no error
// messages and no field values, so it is safe to publish.
func (r Report) Redact() Report {
	out := r
	out.Redacted = true
	out.Results = make([]CaseResult, len(r.Results))
	for i, res := range r.Results {
		res.Error, res.err = "", nil
		if res.Diffs != nil {
			ds := make([]FieldDiff, len(res.Diffs))
			for j, d := range res.Diffs {
				ds[j] = FieldDiff{Field: d.Field, Score: d.Score}
			}
			res.Diffs = ds
		}
		out.Results[i] = res
	}
	return out
}
