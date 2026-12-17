package services

import (
	"reflect"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// Fuzz and hostile-Unicode tests for the fact bank's cleaning: cleanField
// and cleanDraft, which every value from the frontend or a model reading
// passes through before it is sealed and stored. Every person here is made
// up.

// checkClean fails t unless out is what cleanField promises for max and
// multiline.
func checkClean(t *testing.T, out string, max int, multiline bool) {
	t.Helper()
	if !utf8.ValidString(out) {
		t.Fatalf("not valid UTF-8: %q", out)
	}
	if n := utf8.RuneCountInString(out); n > max {
		t.Errorf("%d characters, over %d", n, max)
	}
	if out != strings.TrimSpace(out) {
		t.Errorf("not trimmed: %q", out)
	}
	for _, r := range out {
		switch {
		case r == '\n':
			if !multiline {
				t.Errorf("line break in a one-line field: %q", out)
				return
			}
		case unicode.IsControl(r):
			t.Errorf("keeps control character %U", r)
			return
		case unicode.Is(unicode.Cf, r) && r != '\u200d':
			t.Errorf("keeps format character %U", r)
			return
		case blankLetter(r):
			t.Errorf("keeps blank letter %U", r)
			return
		case !multiline && unicode.IsSpace(r) && r != ' ':
			t.Errorf("keeps space %U in a one-line field", r)
			return
		}
	}
	if !multiline && strings.Contains(out, "  ") {
		t.Errorf("run of spaces in a one-line field: %q", out)
	}
}

// FuzzCleanField: any input gives a clean value, and cleaning it again
// changes nothing.
func FuzzCleanField(f *testing.F) {
	for _, s := range []string{
		"Avery Quinn", "  Avery\t\tQuinn \r\n", "Avery\u202eniuQ", "A\u200bv\u200ce\u200dr\u2060y\ufeff",
		"\u2066Avery\u2069 \u061c\u200e\u200f", "\U000e0041\U000e0062tag", "a\u0301\u0301\u0301\u0301",
		"line one\nline two\r\nline three\rfour", "\u2028\u2029\u0085\u00a0\u3000", "\xff\xfeAvery\xc3",
		"\u3164\u115f\u2800", strings.Repeat("\u0301", 5000), strings.Repeat("\u00e9", 400) + " ",
	} {
		f.Add(s, uint16(maxShortField), false)
		f.Add(s, uint16(maxLongField), true)
	}
	f.Fuzz(func(t *testing.T, s string, max uint16, multiline bool) {
		m := int(max)
		out := cleanField(s, m, multiline)
		checkClean(t, out, m, multiline)
		if again := cleanField(out, m, multiline); again != out {
			t.Errorf("cleanField is not idempotent: %q -> %q", out, again)
		}
	})
}

// FuzzCleanDraft: a draft built from any strings comes out within every
// cap, with no IDs, and cleaning it again changes nothing.
func FuzzCleanDraft(f *testing.F) {
	f.Add("Avery Quinn", "avery.quinn@example.com", "https://github.com/averyquinn", "Shift Lead", "Lead a team.\n\nTrained hires.", "Go", uint8(3))
	f.Add("\u202e", "\u200b", "", "\u200d", "\u0301", "\U000e0041", uint8(255))
	f.Add(" ", "\n", "\t", "\r", "\x00", "\u2028", uint8(60))
	f.Fuzz(func(t *testing.T, name, email, link, title, summary, skill string, n uint8) {
		fb := FactBank{
			Contact: Contact{FullName: name, Email: email, Phone: email, Location: title, Links: []ContactLink{}},
		}
		for i := range int(n) {
			fb.Contact.Links = append(fb.Contact.Links, ContactLink{Label: title, URL: link})
			fb.Experience = append(fb.Experience, Experience{ID: int64(i + 1), Title: title, Company: name, Summary: summary})
			fb.Education = append(fb.Education, Education{ID: int64(i + 1), School: name, Degree: title})
			fb.Projects = append(fb.Projects, Project{ID: int64(i + 1), Name: title, URL: link, Summary: summary, Stack: []string{skill, skill, skill}})
			fb.Skills = append(fb.Skills, Skill{ID: int64(i + 1), Name: skill})
		}
		out := cleanDraft(fb)
		c := out.Contact
		for _, s := range []string{c.FullName, c.Email, c.Phone, c.Location} {
			checkClean(t, s, maxShortField, false)
		}
		if len(c.Links) > maxLinks {
			t.Errorf("%d links", len(c.Links))
		}
		for _, l := range c.Links {
			checkClean(t, l.Label, maxShortField, false)
			checkClean(t, l.URL, maxShortField, false)
			if l.URL == "" || l.Label == "" {
				t.Errorf("link with an empty part kept: %+v", l)
			}
		}
		for _, e := range out.Experience {
			if e.ID != 0 {
				t.Errorf("draft keeps an ID")
			}
			checkClean(t, e.Title, maxShortField, false)
			checkClean(t, e.Summary, maxLongField, true)
			if e.Title == "" && e.Company == "" && e.Summary == "" {
				t.Errorf("empty job kept")
			}
		}
		for _, p := range out.Projects {
			if p.ID != 0 || len(p.Stack) > maxStack {
				t.Errorf("project has an ID or %d stack items", len(p.Stack))
			}
			checkClean(t, p.Summary, maxLongField, true)
			for _, s := range p.Stack {
				checkClean(t, s, maxShortField, false)
				if s == "" {
					t.Errorf("empty stack item kept")
				}
			}
		}
		for _, sk := range out.Skills {
			if sk.ID != 0 || sk.Name == "" {
				t.Errorf("skill has an ID or no name: %+v", sk)
			}
			checkClean(t, sk.Name, maxShortField, false)
		}
		if again := cleanDraft(out); !reflect.DeepEqual(again, out) {
			t.Errorf("cleanDraft is not idempotent")
		}
	})
}

// TestCleanFieldHostileUnicode: text-direction overrides and isolates,
// zero-width characters, tag characters and byte order marks are removed;
// a flood of combining marks is capped by characters; line breaks survive
// only in long text.
func TestCleanFieldHostileUnicode(t *testing.T) {
	tests := []struct {
		in, want  string
		multiline bool
	}{
		{"Avery\u202eniuQ\u202c", "AveryniuQ", false},                         // right-to-left override
		{"\u2066Avery\u2069 \u2067Quinn\u2069", "Avery Quinn", false},         // isolates
		{"\u200eAvery\u200f \u061cQuinn", "Avery Quinn", false},               // marks
		{"A\u200bv\u200ce\u2060r\ufeffy", "Avery", false},                     // zero-width
		{"Avery\U000e0049\U000e0047\U000e004e\U000e004fRE", "AveryRE", false}, // tag characters
		{"Avery\u00adQuinn", "AveryQuinn", false},                             // soft hyphen
		{"a\nb\r\nc\rd", "a b c d", false},
		{"a\nb\r\nc\rd", "a\nb \nc d", true},
		{"a\u2028b\u2029c\u0085d", "a b cd", false}, // NEL is a control character: removed, not a space
		{"a\u2028b", "a\u2028b", true},
		{"\u3164", "", false},                     // Hangul filler: a letter (Lo) that draws nothing
		{"Avery\u2800Quinn", "AveryQuinn", false}, // blank braille pattern
	}
	for _, tt := range tests {
		if got := cleanField(tt.in, maxShortField, tt.multiline); got != tt.want {
			t.Errorf("cleanField(%+q, %t) = %+q, want %+q", tt.in, tt.multiline, got, tt.want)
		}
	}
	// A combining flood is cut by characters, so stays small in bytes.
	flood := "A" + strings.Repeat("\u0301", 100_000)
	if got := cleanField(flood, maxShortField, false); utf8.RuneCountInString(got) != maxShortField || len(got) > 3*maxShortField {
		t.Errorf("combining flood = %d characters, %d bytes", utf8.RuneCountInString(got), len(got))
	}
	if got := cleanField(flood, maxLongField, true); utf8.RuneCountInString(got) != maxLongField {
		t.Errorf("combining flood in long text = %d characters", utf8.RuneCountInString(got))
	}
}
