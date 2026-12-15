package postings

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCapField(t *testing.T) {
	if got := capField("  Acme  ", 10); got != "Acme" {
		t.Errorf("capField trims: got %q", got)
	}
	// The limit counts characters, as the Companies screen does.
	got := capField(strings.Repeat("é", 300), maxCompany)
	if utf8.RuneCountInString(got) != maxCompany || !utf8.ValidString(got) {
		t.Errorf("capField = %d characters, valid %v", utf8.RuneCountInString(got), utf8.ValidString(got))
	}
	if got := capField(strings.Repeat("é", maxCompany), maxCompany); utf8.RuneCountInString(got) != maxCompany {
		t.Errorf("a name at the limit lost characters: %d", utf8.RuneCountInString(got))
	}
}

func TestCapLocations(t *testing.T) {
	if capLocations(nil) != nil {
		t.Error("nil stays nil")
	}
	many := make([]string, 300)
	for i := range many {
		many[i] = strings.Repeat("U.S. ", 100)
	}
	many[0] = "  "
	got := capLocations(many)
	if len(got) != maxLocations {
		t.Fatalf("kept %d locations, want %d", len(got), maxLocations)
	}
	for _, l := range got {
		if l == "" || len(l) > maxLocation {
			t.Fatalf("location %q not capped", l)
		}
	}
}
