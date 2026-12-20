package evals

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"sync"

	"github.com/DingVersion3/zelverra/internal/ai"
)

// CheckPassMark is the overall check-set score an AI slot needs before the
// router uses it.
const CheckPassMark = 0.75

//go:embed checkset/*.json
var checkSetFiles embed.FS

var loadCheckSet = sync.OnceValue(func() []Case {
	sub, err := fs.Sub(checkSetFiles, "checkset")
	if err != nil {
		panic(fmt.Sprintf("evals: check set: %v", err))
	}
	cases, err := loadFS(sub, false)
	if err != nil {
		panic(fmt.Sprintf("evals: check set: %v", err))
	}
	return cases
})

// CheckSet returns the built-in check set: made-up postings, labelled, that
// a user's AI slot must score well on to be used.
func CheckSet() []Case {
	return append([]Case{}, loadCheckSet()...)
}

// CheckSetChecker runs the check set through a slot. It is the router's
// SlotChecker.
type CheckSetChecker struct {
	// Options tune the run; Progress is ignored unless set.
	Options Options
}

// Size is how many postings the check set has.
func (CheckSetChecker) Size() int { return len(loadCheckSet()) }

// PassMark is the score a slot needs to pass.
func (CheckSetChecker) PassMark() float64 { return CheckPassMark }

// Check runs the check set through d and returns its overall score, 0 to 1.
// A reply the model got wrong or that failed validation scores 0 for that
// posting. The check returns an error instead of a score when it could not
// be judged: ctx ended, or the provider refused the key, hit a limit or was
// unavailable.
func (c CheckSetChecker) Check(ctx context.Context, d ai.Doer) (float64, error) {
	r := Run(ctx, d, CheckSet(), c.Options)
	if err := ctx.Err(); err != nil {
		return 0, fmt.Errorf("check set: %w", err)
	}
	for _, res := range r.Results {
		switch res.ErrorKind {
		case "auth", "limit", "unavailable", "canceled":
			return 0, fmt.Errorf("check set: posting %s: %w", res.ID, res.err)
		}
	}
	// Not one posting got a usable reply: the requests themselves failed
	// (a model name the provider doesn't know, a request it rejects, or
	// replies Zelverra can't read), which says nothing about how well the
	// model reads postings. Say why instead of scoring 0 in silence.
	var first *CaseResult
	for i := range r.Results {
		if r.Results[i].ErrorKind == "" {
			return r.Overall, nil
		}
		if first == nil {
			first = &r.Results[i]
		}
	}
	if first != nil {
		return 0, &ai.NoReplyError{Err: first.err}
	}
	return r.Overall, nil
}
