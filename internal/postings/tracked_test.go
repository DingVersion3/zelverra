package postings

import (
	"testing"

	"github.com/DingVersion3/zelverra/internal/rules"
)

// The rules move postings only between found and filtered out: a status
// the user set in the tracker survives every verdict.
func TestRulesNeverMoveTrackedStatuses(t *testing.T) {
	pass := rules.Verdict{Tier: rules.TierMidsizeSmall}
	fail := rules.Verdict{Tier: rules.TierMidsizeSmall, Code: rules.CodeTitleExclude, Detail: "engineer"}
	for _, st := range []string{"shortlisted", "ready", "applied", "interviewing", "rejected", "offer", "no_response"} {
		for _, v := range []rules.Verdict{pass, fail} {
			if got := statusAfter(st, v); got != st {
				t.Errorf("statusAfter(%s, %+v) = %s", st, v, got)
			}
		}
	}
	if statusAfter(statusFound, fail) != statusFilteredOut || statusAfter(statusFilteredOut, pass) != statusFound {
		t.Error("found and filtered out no longer follow the verdict")
	}
}
