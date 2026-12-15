package rules

import (
	"strings"
	"testing"
	"time"
)

// Matching must stay linear in the input: a posting's company and location
// come from third parties, and the rules read them on every check.
func TestLongInputsStayFast(t *testing.T) {
	if testing.Short() {
		t.Skip("timing test")
	}
	cases := []struct {
		name string
		run  func()
	}{
		{"NormalizeCompany on a long run of initials", func() { NormalizeCompany(strings.Repeat("a ", 1<<20)) }},
		{"canonPlace on a long location", func() { canonPlace(strings.Repeat("U.S. ", 200_000)) }},
	}
	for _, c := range cases {
		start := time.Now()
		c.run()
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("%s took %v", c.name, d)
		}
	}
	if got := NormalizeCompany("U. S. Bank"); got != "us bank" {
		t.Errorf("NormalizeCompany(U. S. Bank) = %q", got)
	}
	if got := canonPlace("U.S.A. or United States, near U.S."); got != "US or US, near US" {
		t.Errorf("canonPlace = %q", got)
	}
}
