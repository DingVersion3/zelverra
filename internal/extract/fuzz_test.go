package extract

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// FuzzValidate feeds Validate arbitrary replies and posting text. It must
// never panic, and any facts it accepts must keep every rule. Run it with:
//
//	go test -run='^$' -fuzz='^FuzzValidate$' -fuzztime=60s ./internal/extract/
func FuzzValidate(f *testing.F) {
	f.Add(validReply, sampleInput.Text)
	f.Add(string(edit("ambiguities", `[{"field": "other", "phrase": "a\u00a0 b", "question": "?"}]`)), "x a b y")
	f.Add(string(edit("salary", `{"min": 1.5, "max": 1e8, "currency": "eur", "period": "Year"}`)), "")
	f.Add("```json\n{}\n```", "")
	f.Add(`{"title":"\u0000","seniority":"unknown","years_required":null,"stack":null,"work_modes":null,"locations":null,"salary":null,"ambiguities":null}`, "\xff")
	f.Fuzz(func(t *testing.T, raw, text string) {
		in := Input{Title: "Cashier", Company: "Bolt Grocers", Text: text}
		facts, err := Validate(json.RawMessage(raw), in)
		if err != nil {
			return
		}
		if facts.Title == "" || runeLen(facts.Title) > maxTitle || !slices.Contains(Seniorities, facts.Seniority) {
			t.Fatalf("title or seniority: %+v", facts)
		}
		if y := facts.YearsRequired; y != nil && (*y < 0 || *y > maxYears) {
			t.Fatalf("years %d", *y)
		}
		if facts.Stack == nil || facts.WorkModes == nil || facts.Locations == nil || facts.Ambiguities == nil {
			t.Fatalf("a nil list: %+v", facts)
		}
		if len(facts.Stack) > maxStack || len(facts.Locations) > maxLocations || len(facts.Ambiguities) > maxAmbiguities {
			t.Fatalf("too many items: %+v", facts)
		}
		seen := map[string]bool{}
		for _, s := range facts.Stack {
			if s == "" || runeLen(s) > maxStackItem || seen[strings.ToLower(s)] {
				t.Fatalf("stack item %q", s)
			}
			seen[strings.ToLower(s)] = true
		}
		for _, m := range facts.WorkModes {
			if !slices.Contains(WorkModes, m) {
				t.Fatalf("work mode %q", m)
			}
		}
		if s := facts.Salary; s != nil {
			if (s.Min == nil && s.Max == nil) || len(s.Currency) != 3 || !slices.Contains(SalaryPeriods, s.Period) {
				t.Fatalf("salary %+v", s)
			}
			if s.Min != nil && s.Max != nil && *s.Min > *s.Max {
				t.Fatalf("salary min above max")
			}
		}
		hay := normPhrase(in.Title) + "\n" + normPhrase(in.Location) + "\n" + normPhrase(in.Text)
		for _, a := range facts.Ambiguities {
			if !slices.Contains(AmbiguityFields, a.Field) || a.Phrase == "" || a.Question == "" || runeLen(a.Phrase) > maxPhrase {
				t.Fatalf("ambiguity %+v", a)
			}
			if runeLen(a.Phrase) < maxPhrase && !strings.Contains(hay, normPhrase(a.Phrase)) {
				t.Fatalf("phrase %q is not in the text", a.Phrase)
			}
		}
		// Accepted facts survive a round trip through the cache.
		b, err := json.Marshal(facts)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Validate(b, in); err != nil {
			t.Fatalf("stored facts no longer validate: %v", err)
		}
	})
}
