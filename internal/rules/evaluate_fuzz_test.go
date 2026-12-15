package rules

import (
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// Property fuzz targets for company names and Evaluate. Every company and
// posting is made up. Run one with, for example:
//
//	go test -run='^$' -fuzz='^FuzzEvaluate$' -fuzztime=60s ./internal/rules/

// hasLetterOrDigit reports whether s holds a letter or a decimal digit.
// The modifier letter apostrophe counts as an apostrophe, which
// NormalizeCompany drops on purpose.
func hasLetterOrDigit(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return r != 'ʼ' && (unicode.IsLetter(r) || unicode.IsDigit(r)) }) >= 0
}

func FuzzNormalizeCompanyProperties(f *testing.F) {
	for _, s := range []string{
		"GitLab, Inc.", "The Company", "the", "Inc", "& Co", "The Inc LLC", "...", "Walmart Inc.",
		"Nestlé S.A.", "ﬁ", "Ⅻ", "²", "ـ", "ͅ", "a‍b", "\xff", "Ǆ", "ﷺ", "株式会社",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		out := NormalizeCompany(in)
		if again := NormalizeCompany(out); again != out {
			t.Fatalf("not idempotent: %q -> %q -> %q", in, out, again)
		}
		if !utf8.ValidString(out) {
			t.Fatalf("NormalizeCompany(%q) = %q, invalid UTF-8", in, out)
		}
		if out == "" && hasLetterOrDigit(in) {
			t.Fatalf("NormalizeCompany(%q) is empty, but the name has a letter or digit", in)
		}
		if out != "" && !hasLetterOrDigit(out) {
			t.Fatalf("NormalizeCompany(%q) = %q, with no letter or digit", in, out)
		}
		// IsBig takes any string, normalized or not, and agrees with the
		// list for the normalized form.
		_ = IsBig(in)
		if IsBig(out) != loadBig().names[out] {
			t.Fatalf("IsBig(%q) disagrees with the list", out)
		}
	})
}

// fuzzKinds maps three bits to a rule kind: the user kinds plus answer.
var fuzzKinds = append(slices.Clone(UserKinds), KindAnswer)

var knownCodes = []Code{CodeNone, CodeBlocked, CodeTierBig, CodeTierSmall, CodeTitleExclude, CodeTitleInclude,
	CodeSeniority, CodeWhere, CodeKeywordExclude, CodeKeywordInclude}

var allTiers = []Tier{TierOne, TierBig, TierMidsizeSmall, TierBlocked}

func fuzzLevels(mask byte) []Level {
	var ls []Level
	for i, l := range Levels {
		if mask&(1<<i) != 0 {
			ls = append(ls, l)
		}
	}
	return ls
}

func FuzzEvaluate(f *testing.F) {
	f.Add("Acme Widgets", "Senior Backend Engineer", "Build Go services.", "Austin, TX", "Remote - US",
		"senior", "go", "Austin", uint16(0o123), byte(0b11), byte(0), byte(2), byte(1))
	f.Add("Walmart Inc.", "Night Stocker", "Stock shelves overnight.", "Bentonville, AR", "",
		"walmart", "stocker", "remote", uint16(0o456), byte(0b100001), byte(0b111111), byte(1), byte(4))
	f.Add("The Acme Co.", "Intern, Data", "Python", "Remote", "Worldwide",
		"Acme", "data", "python", uint16(0o777), byte(0b001100), byte(1), byte(4), byte(6))
	f.Add("", "", "", "", "", "", "", "", uint16(0), byte(0), byte(0), byte(0), byte(0))
	f.Add("Bolt\x00Grocers", "Cashier\xff", "Run the till.‮", "Springfield, IL", "U.S.",
		"cashier", "\xff", "till", uint16(0o210), byte(0b010110), byte(0b000100), byte(8), byte(7))
	f.Fuzz(func(t *testing.T, company, title, desc, loc1, loc2, w1, w2, w3 string,
		kinds uint16, flags, levels, pmodes, smodes byte) {
		p := Posting{Company: company, Title: title, Description: desc, WorkModes: fuzzModes(pmodes)}
		for _, l := range []string{loc1, loc2} {
			if l != "" {
				p.Locations = append(p.Locations, l)
			}
		}
		var s Set
		for i, w := range []string{w1, w2, w3} {
			s.Rules = append(s.Rules, Rule{ID: int64(i + 1), Kind: fuzzKinds[(kinds>>(3*i))&7], Value: w})
		}
		s.Settings = Settings{Levels: fuzzLevels(levels), WorkModes: fuzzModes(smodes)}
		s.Companies = Companies{Tier1: map[string]bool{}, Blocked: map[string]bool{},
			BigOn: flags&1 != 0, SmallOn: flags&2 != 0, NonprofitOn: flags&16 != 0}
		norm := NormalizeCompany(company)
		if flags&4 != 0 {
			s.Companies.Tier1[norm] = true
		}
		if flags&8 != 0 {
			s.Companies.Blocked[norm] = true
		}
		if flags&16 != 0 {
			s.Companies.Tier1[NormalizeCompany(w1)] = true
		}
		if flags&32 != 0 {
			s.Companies.Blocked[NormalizeCompany(w1)] = true
		}

		v := Evaluate(p, s)
		if again := Evaluate(p, s); again != v {
			t.Fatalf("Evaluate is not deterministic: %+v then %+v", v, again)
		}
		if !slices.Contains(knownCodes, v.Code) {
			t.Fatalf("unknown code %q", v.Code)
		}
		if !slices.Contains(allTiers, v.Tier) {
			t.Fatalf("unknown tier %q", v.Tier)
		}
		if v.Tier != TierOf(company, s.Companies) {
			t.Fatalf("verdict tier %q, TierOf says %q", v.Tier, TierOf(company, s.Companies))
		}

		// The blocklist always wins, even over Tier 1.
		if s.Companies.Blocked[norm] {
			if v.Tier != TierBlocked || v.Code != CodeBlocked {
				t.Fatalf("blocked company %q got %+v", company, v)
			}
		} else if v.Code == CodeBlocked {
			t.Fatalf("company %q is not blocked but got %+v", company, v)
		}

		// The tier switches decide exactly the tier codes, and never touch
		// Tier 1 or blocked companies.
		wantTierCode := CodeNone
		switch {
		case v.Tier == TierBig && !s.Companies.BigOn:
			wantTierCode = CodeTierBig
		case v.Tier == TierNonprofit && !s.Companies.NonprofitOn:
			wantTierCode = CodeTierNonprofit
		case v.Tier == TierMidsizeSmall && !s.Companies.SmallOn:
			wantTierCode = CodeTierSmall
		}
		gotTierCode := CodeNone
		if v.Code == CodeTierBig || v.Code == CodeTierNonprofit || v.Code == CodeTierSmall {
			gotTierCode = v.Code
		}
		if gotTierCode != wantTierCode {
			t.Fatalf("tier %q with switches big=%v nonprofit=%v small=%v got code %q, want %q",
				v.Tier, s.Companies.BigOn, s.Companies.NonprofitOn, s.Companies.SmallOn, v.Code, wantTierCode)
		}
		if v.Tier == TierOne || v.Tier == TierBlocked {
			for sw := 0; sw < 8; sw++ {
				o := s
				o.Companies.BigOn, o.Companies.SmallOn, o.Companies.NonprofitOn = sw&1 != 0, sw&2 != 0, sw&4 != 0
				if ov := Evaluate(p, o); ov != v {
					t.Fatalf("tier %q verdict changed with switches %d: %+v vs %+v", v.Tier, sw, v, ov)
				}
			}
		}

		// RuleID and Detail name the rule that decided, and only for the
		// codes that carry them.
		switch v.Code {
		case CodeTitleExclude, CodeKeywordExclude:
			want := KindTitleExclude
			if v.Code == CodeKeywordExclude {
				want = KindKeywordExclude
			}
			i := slices.IndexFunc(s.Rules, func(r Rule) bool { return r.ID == v.RuleID })
			if i < 0 || s.Rules[i].Kind != want || s.Rules[i].Value != v.Detail {
				t.Fatalf("verdict %+v does not name a %q rule in %+v", v, want, s.Rules)
			}
		case CodeSeniority:
			if v.RuleID != 0 || !slices.Contains(Levels, Level(v.Detail)) || slices.Contains(s.Settings.Levels, Level(v.Detail)) {
				t.Fatalf("seniority verdict %+v with levels %v", v, s.Settings.Levels)
			}
		default:
			if v.RuleID != 0 || v.Detail != "" {
				t.Fatalf("verdict %+v carries a rule or detail", v)
			}
		}

		// Removing an exclude rule never turns a pass into a fail, and the
		// skill and answer rules never decide anything in phase 2.
		if v.Pass() {
			for i, r := range s.Rules {
				if r.Kind != KindTitleExclude && r.Kind != KindKeywordExclude {
					continue
				}
				o := s
				o.Rules = slices.Delete(slices.Clone(s.Rules), i, i+1)
				if ov := Evaluate(p, o); !ov.Pass() {
					t.Fatalf("removing exclude rule %+v failed a passing posting: %+v", r, ov)
				}
			}
		}
		o := s
		o.Rules = slices.DeleteFunc(slices.Clone(s.Rules), func(r Rule) bool { return r.Kind == KindSkill || r.Kind == KindAnswer })
		if ov := Evaluate(p, o); ov != v {
			t.Fatalf("skill or answer rules changed the verdict: %+v vs %+v", v, ov)
		}
	})
}
