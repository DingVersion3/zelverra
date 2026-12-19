package postings

import (
	"testing"

	"github.com/DingVersion3/zelverra/internal/rules"
)

func TestStatusAfter(t *testing.T) {
	pass, call, out := rules.Verdict{}, rules.Verdict{NeedsCall: true}, rules.Verdict{Code: rules.CodeAnswer}
	for _, st := range []string{statusFound, statusNeedsYourCall, statusFilteredOut} {
		if got := statusAfter(st, pass); got != statusFound {
			t.Errorf("%s + pass = %s", st, got)
		}
		if got := statusAfter(st, call); got != statusNeedsYourCall {
			t.Errorf("%s + needs call = %s", st, got)
		}
		if got := statusAfter(st, out); got != statusFilteredOut {
			t.Errorf("%s + filtered = %s", st, got)
		}
	}
	for _, st := range []string{"shortlisted", "ready", "applied", "interviewing", "rejected", "offer", "no_response"} {
		for _, v := range []rules.Verdict{pass, call, out} {
			if got := statusAfter(st, v); got != st {
				t.Errorf("tracked %s moved to %s", st, got)
			}
		}
	}
}
