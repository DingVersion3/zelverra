package services

import (
	"context"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/DingVersion3/zelverra/internal/db"
	"github.com/DingVersion3/zelverra/internal/postings"
	"github.com/DingVersion3/zelverra/internal/rules"
	"github.com/DingVersion3/zelverra/internal/sources"
)

// Property fuzz targets for the Rules and Companies services against a
// real SQLite database. Every company and posting is made up. Run one with,
// for example:
//
//	go test -run='^$' -fuzz='^FuzzSearchCompanies$' -fuzztime=60s ./internal/services/

// fuzzCompanies are made-up company names with LIKE wildcards, the escape
// character, quotes and non-ASCII letters; twelve, so an empty search hits
// the ten-result cap. No two differ only in ASCII case.
var fuzzCompanies = []string{
	"Acme Robotics", "Bolt Grocers", "100% Organic Farms", "Data_Works", `Path\Finders`, "Émile et Cie",
	"ÉCOLE Supply", "Care [100] Clinic", "O'Brien's Bakery", `Quote "Co"`, "Straße Logistik", "Ünïcode Labs",
}

// fuzzServices opens a database holding one made-up posting per company in
// fuzzCompanies (two for the first) and returns the two services.
func fuzzServices(f *testing.F) (*RulesService, *CompanyService) {
	ctx := context.Background()
	conn, err := db.Open(ctx, ":memory:") // in memory: fuzzing does many small writes
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { conn.Close() })
	ps := postings.New(conn)
	var res sources.Result
	for i, c := range append([]string{fuzzCompanies[0]}, fuzzCompanies...) {
		key := "fuzz:" + string(rune('a'+i))
		res.Postings = append(res.Postings, sources.Posting{
			Key: key, Company: c, Title: "Night Stocker " + key, Description: "Made-up posting for " + c,
			Locations: []string{"Springfield, IL"}, WorkModes: []sources.WorkMode{sources.WorkModeOnsite},
			URL: "https://example.com/" + key,
		})
	}
	if _, err := ps.Ingest(ctx, 0, res); err != nil {
		f.Fatal(err)
	}
	return NewRulesService(conn, ps), NewCompanyService(conn, ps)
}

func FuzzSearchCompanies(f *testing.F) {
	_, cs := fuzzServices(f)
	ctx := context.Background()
	for _, s := range []string{"", " ", "%", "_", `\`, "100%", "data_", `h\f`, "'", `"`, "' OR 1=1 --", "[100]",
		"é", "É", "école", "STRASSE", "straße", "\x00", "a\x00c", "\xff", "\xc3", strings.Repeat("é", 150),
		strings.Repeat("%", 300), strings.Repeat("a", 1<<16)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, query string) {
		got, err := cs.SearchCompanies(ctx, query)
		if err != nil {
			t.Fatalf("SearchCompanies(%q): %v", query, err)
		}
		if got == nil || len(got) > 10 {
			t.Fatalf("SearchCompanies(%q) returned %d matches (nil %v), want at most 10", query, len(got), got == nil)
		}
		// The needle as the service builds it: NUL dropped, trimmed, lower
		// case, at most 200 bytes. It matches as a literal substring.
		needle := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(query, "\x00", "")))
		if len(needle) > 200 {
			needle = needle[:200]
		}
		var want []string
		for _, c := range fuzzCompanies {
			if strings.Contains(strings.ToLower(c), needle) {
				want = append(want, c)
			}
		}
		if len(got) != min(len(want), 10) {
			t.Fatalf("SearchCompanies(%q) = %d matches, want %d of %q", query, len(got), min(len(want), 10), want)
		}
		for _, m := range got {
			if !slices.Contains(want, m.Name) {
				t.Fatalf("SearchCompanies(%q) matched %q, which does not contain %q", query, m.Name, needle)
			}
			if wantN := 1 + btoi(m.Name == fuzzCompanies[0]); m.Postings != wantN {
				t.Fatalf("%q has %d postings, want %d", m.Name, m.Postings, wantN)
			}
			if m.Tier != TierMidsizeSmall && m.Tier != TierBig {
				t.Fatalf("%q has tier %q with no company lists", m.Name, m.Tier)
			}
		}
	})
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// cleanedOK is what cleanName should accept: the value with whitespace
// collapsed, or ok false.
func cleanedOK(s string, max int) (string, bool) {
	c := strings.Join(strings.Fields(s), " ")
	if c == "" || utf8.RuneCountInString(c) > max || !utf8.ValidString(c) {
		return "", false
	}
	for _, r := range c {
		if unicode.IsControl(r) {
			return "", false
		}
	}
	return c, true
}

var fuzzRuleKinds = []RuleKind{RuleTitleInclude, RuleTitleExclude, RuleKeywordInclude, RuleKeywordExclude,
	RuleLocation, RuleRemoteLocation, RuleSkill, RuleAnswer, "", "TITLE_INCLUDE", "title_include "}

func FuzzAddRule(f *testing.F) {
	rs, _ := fuzzServices(f)
	ctx := context.Background()
	for i, s := range []string{"senior", "  Senior   Engineer ", "", " ", "\x00", "a\x00b", "\xff", "c++", "100%",
		"_", "' OR 1=1 --", "Straße", "ſtaff", "İstanbul", "‮gnp.exe", "a​b", " x　",
		strings.Repeat("é", 100), strings.Repeat("é", 101), strings.Repeat("x ", 60)} {
		f.Add(byte(i), s, strings.ToUpper(s))
	}
	f.Fuzz(func(t *testing.T, k byte, value, variant string) {
		kind := fuzzRuleKinds[int(k)%len(fuzzRuleKinds)]
		userKind := slices.Contains(rules.UserKinds, rules.Kind(kind))
		cleaned, ok := cleanedOK(value, maxRuleLength)
		ok = ok && userKind

		v, err := rs.AddRule(ctx, RuleInput{Kind: kind, Value: value})
		if (err == nil) != ok {
			t.Fatalf("AddRule(%q, %q) error %v, want accepted = %v", kind, value, err, ok)
		}
		if err != nil {
			got, err := rs.GetRules(ctx)
			if err != nil || len(got.Rules) != 0 {
				t.Fatalf("a refused rule left %+v (err %v)", got.Rules, err)
			}
			return
		}
		if len(v.Rules) != 1 || v.Rules[0].Kind != kind || v.Rules[0].Value != cleaned {
			t.Fatalf("AddRule(%q, %q) stored %+v, want value %q", kind, value, v.Rules, cleaned)
		}
		id := v.Rules[0].ID

		// The same value again, padded, is a duplicate; so is any variant
		// that normalizes the same. Nothing is stored twice.
		if _, err := rs.AddRule(ctx, RuleInput{Kind: kind, Value: " \t" + value + "\n "}); err == nil {
			t.Fatalf("padded duplicate of %q was accepted", value)
		}
		vc, vok := cleanedOK(variant, maxRuleLength)
		_, err = rs.AddRule(ctx, RuleInput{Kind: kind, Value: variant})
		if vok && rules.NormValue(vc) == rules.NormValue(cleaned) && err == nil {
			t.Fatalf("variant %q of %q (both %q) was accepted", variant, value, rules.NormValue(cleaned))
		}
		if vok && rules.NormValue(vc) != rules.NormValue(cleaned) && err != nil {
			t.Fatalf("distinct variant %q of %q refused: %v", variant, value, err)
		}
		got, err := rs.GetRules(ctx)
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for _, r := range got.Rules {
			n := string(r.Kind) + "\x00" + rules.NormValue(r.Value)
			if seen[n] {
				t.Fatalf("duplicate rules after normalizing: %+v", got.Rules)
			}
			seen[n] = true
		}

		// Clean up so every input starts from no rules.
		for _, r := range got.Rules {
			if _, err := rs.DeleteRule(ctx, r.ID); err != nil {
				t.Fatalf("delete rule %d: %v", r.ID, err)
			}
		}
		if _, err := rs.DeleteRule(ctx, id); err == nil {
			t.Fatalf("rule %d deleted twice", id)
		}
	})
}

func FuzzAddCompany(f *testing.F) {
	_, cs := fuzzServices(f)
	ctx := context.Background()
	for _, s := range [][2]string{
		{"Acme Robotics", "ACME ROBOTICS, Inc."}, {"GitLab, Inc.", "gitlab"}, {"The Company", "company"},
		{"...", "x"}, {"", " "}, {"\x00", "a\x00b"}, {"\xff", "\xfe"}, {"Nestlé S.A.", "Nestle"},
		{"AT&T", "AT and T"}, {"Walmart", "Wal-Mart Stores"}, {"ﬁ", "fi"}, {"‮Acme", "Acme"},
		{strings.Repeat("a", 200), strings.Repeat("A", 201)}, {"100% Organic Farms", "100 organic farms"},
	} {
		f.Add(s[0], s[1], false)
		f.Add(s[0], s[1], true)
	}
	f.Fuzz(func(t *testing.T, name, other string, blocked bool) {
		list, otherList := CompanyListTier1, CompanyListBlocked
		if blocked {
			list, otherList = otherList, list
		}
		cleaned, ok := cleanedOK(name, 200)
		norm := rules.NormalizeCompany(cleaned)
		ok = ok && norm != ""

		v, err := cs.AddCompany(ctx, CompanyInput{Name: name, List: list})
		if (err == nil) != ok {
			t.Fatalf("AddCompany(%q) error %v, want accepted = %v", name, err, ok)
		}
		if err != nil {
			got, err := cs.GetCompanies(ctx)
			if err != nil || len(got.Tier1)+len(got.Blocked) != 0 {
				t.Fatalf("a refused company left %+v (err %v)", got, err)
			}
			return
		}
		on, off := v.Tier1, v.Blocked
		if blocked {
			on, off = off, on
		}
		if len(on) != 1 || len(off) != 0 || on[0].Name != cleaned || on[0].List != list {
			t.Fatalf("AddCompany(%q) stored %+v, want %q on %q", name, v, cleaned, list)
		}
		id := on[0].ID

		// The stored choice decides the tier of any name that normalizes
		// the same.
		c, err := rules.LoadCompanies(ctx, cs.q)
		if err != nil {
			t.Fatal(err)
		}
		if tier, want := rules.TierOf(name, c), map[bool]rules.Tier{false: rules.TierOne, true: rules.TierBlocked}[blocked]; tier != want {
			t.Fatalf("TierOf(%q) = %q after adding it to %q", name, tier, list)
		}

		// Another spelling of the same company is a duplicate on the same
		// list and moves it to the other one; it never makes a second row.
		oc, ook := cleanedOK(other, 200)
		same := ook && rules.NormalizeCompany(oc) == norm
		_, err = cs.AddCompany(ctx, CompanyInput{Name: other, List: list})
		if same && err == nil {
			t.Fatalf("%q was added again as %q", name, other)
		}
		if same {
			v, err = cs.AddCompany(ctx, CompanyInput{Name: other, List: otherList})
			if err != nil {
				t.Fatalf("moving %q to %q as %q: %v", name, otherList, other, err)
			}
			if len(v.Tier1)+len(v.Blocked) != 1 {
				t.Fatalf("moving %q as %q made %+v", name, other, v)
			}
		}
		got, err := cs.GetCompanies(ctx)
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for _, co := range append(got.Tier1, got.Blocked...) {
			n := rules.NormalizeCompany(co.Name)
			if seen[n] {
				t.Fatalf("two companies normalize to %q: %+v", n, got)
			}
			seen[n] = true
		}

		// Clean up so every input starts from empty lists.
		for _, co := range append(got.Tier1, got.Blocked...) {
			if _, err := cs.RemoveCompany(ctx, co.ID); err != nil {
				t.Fatalf("remove company %d: %v", co.ID, err)
			}
		}
		if _, err := cs.RemoveCompany(ctx, id); err == nil {
			t.Fatalf("company %d removed twice", id)
		}
	})
}
