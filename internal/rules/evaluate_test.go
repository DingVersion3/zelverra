package rules

import (
	"testing"

	"github.com/DingVersion3/zelverra/internal/sources"
)

func TestEvaluate(t *testing.T) {
	on := Companies{Tier1: map[string]bool{}, Blocked: map[string]bool{}, BigOn: true, SmallOn: true}
	base := Posting{
		Company:     "Acme Widgets",
		Title:       "Senior Backend Engineer",
		Description: "Build Go services. Security-Clearance not needed. On-call rotation.",
		Locations:   []string{"Austin, TX, United States"},
		WorkModes:   []sources.WorkMode{sources.WorkModeHybrid},
	}
	with := func(f func(p *Posting)) Posting {
		p := base
		f(&p)
		return p
	}
	rules := func(rs ...Rule) []Rule { return rs }
	tests := []struct {
		name string
		p    Posting
		s    Set
		want Verdict
	}{
		{"no rules", base, Set{Companies: on}, Verdict{Tier: TierMidsizeSmall}},
		{"blocked", base, Set{Companies: Companies{Blocked: map[string]bool{NormalizeCompany("Acme Widgets"): true}, BigOn: true, SmallOn: true}},
			Verdict{Tier: TierBlocked, Code: CodeBlocked}},
		{"small switched off", base, Set{Companies: Companies{BigOn: true}}, Verdict{Tier: TierMidsizeSmall, Code: CodeTierSmall}},
		{"tier 1 ignores switches", base, Set{Companies: Companies{Tier1: map[string]bool{NormalizeCompany("Acme Widgets"): true}}},
			Verdict{Tier: TierOne}},
		{"title exclude", base, Set{Companies: on, Rules: rules(Rule{ID: 1, Kind: KindTitleExclude, Value: "backend"})},
			Verdict{Tier: TierMidsizeSmall, Code: CodeTitleExclude, RuleID: 1, Detail: "backend"}},
		{"title exclude is whole word", with(func(p *Posting) { p.Title = "JavaScript Engineer" }),
			Set{Companies: on, Rules: rules(Rule{ID: 1, Kind: KindTitleExclude, Value: "java"})}, Verdict{Tier: TierMidsizeSmall}},
		{"title include met", base, Set{Companies: on, Rules: rules(Rule{ID: 2, Kind: KindTitleInclude, Value: "frontend"}, Rule{ID: 3, Kind: KindTitleInclude, Value: "BACKEND engineer"})},
			Verdict{Tier: TierMidsizeSmall}},
		{"title include missed", base, Set{Companies: on, Rules: rules(Rule{ID: 2, Kind: KindTitleInclude, Value: "frontend"})},
			Verdict{Tier: TierMidsizeSmall, Code: CodeTitleInclude}},
		{"title exclude before include", base, Set{Companies: on, Rules: rules(Rule{ID: 2, Kind: KindTitleInclude, Value: "engineer"}, Rule{ID: 4, Kind: KindTitleExclude, Value: "senior"})},
			Verdict{Tier: TierMidsizeSmall, Code: CodeTitleExclude, RuleID: 4, Detail: "senior"}},
		{"seniority not wanted", base, Set{Companies: on, Settings: Settings{Levels: []Level{LevelEntry, LevelMid}}},
			Verdict{Tier: TierMidsizeSmall, Code: CodeSeniority, Detail: "senior"}},
		{"seniority wanted", base, Set{Companies: on, Settings: Settings{Levels: []Level{LevelSenior}}}, Verdict{Tier: TierMidsizeSmall}},
		{"intern beats senior", with(func(p *Posting) { p.Title = "Senior Software Engineer Intern" }),
			Set{Companies: on, Settings: Settings{Levels: []Level{LevelSenior}}}, Verdict{Tier: TierMidsizeSmall, Code: CodeSeniority, Detail: "intern"}},
		{"unknown level passes", with(func(p *Posting) { p.Title = "Product Manager" }),
			Set{Companies: on, Settings: Settings{Levels: []Level{LevelEntry}}}, Verdict{Tier: TierMidsizeSmall}},
		{"place matches", base, Set{Companies: on, Rules: rules(Rule{ID: 5, Kind: KindLocation, Value: "Austin"})}, Verdict{Tier: TierMidsizeSmall}},
		{"place misses", base, Set{Companies: on, Rules: rules(Rule{ID: 5, Kind: KindLocation, Value: "Berlin"})},
			Verdict{Tier: TierMidsizeSmall, Code: CodeWhere}},
		{"mode not accepted", base, Set{Companies: on, Settings: Settings{WorkModes: []sources.WorkMode{sources.WorkModeRemote}}},
			Verdict{Tier: TierMidsizeSmall, Code: CodeWhere}},
		{"remote from alias", with(func(p *Posting) {
			p.Locations, p.WorkModes = []string{"Remote - USA"}, []sources.WorkMode{sources.WorkModeRemote}
		}), Set{Companies: on, Rules: rules(Rule{ID: 6, Kind: KindRemoteLocation, Value: "United States"}, Rule{ID: 5, Kind: KindLocation, Value: "Berlin"})},
			Verdict{Tier: TierMidsizeSmall}},
		{"keyword exclude in description", base, Set{Companies: on, Rules: rules(Rule{ID: 7, Kind: KindKeywordExclude, Value: "on call"})},
			Verdict{Tier: TierMidsizeSmall, Code: CodeKeywordExclude, RuleID: 7, Detail: "on call"}},
		{"keyword exclude is whole word", base, Set{Companies: on, Rules: rules(Rule{ID: 7, Kind: KindKeywordExclude, Value: "serv"})},
			Verdict{Tier: TierMidsizeSmall}},
		{"keyword include in title", base, Set{Companies: on, Rules: rules(Rule{ID: 8, Kind: KindKeywordInclude, Value: "backend"})}, Verdict{Tier: TierMidsizeSmall}},
		{"keyword include in description", base, Set{Companies: on, Rules: rules(Rule{ID: 8, Kind: KindKeywordInclude, Value: "go"})}, Verdict{Tier: TierMidsizeSmall}},
		{"keyword include missed", base, Set{Companies: on, Rules: rules(Rule{ID: 8, Kind: KindKeywordInclude, Value: "rust"})},
			Verdict{Tier: TierMidsizeSmall, Code: CodeKeywordInclude}},
		{"a phrase does not span the title and the text", with(func(p *Posting) { p.Title, p.Description = "Engineer", "Go" }),
			Set{Companies: on, Rules: rules(Rule{ID: 8, Kind: KindKeywordInclude, Value: "engineer go"})}, Verdict{Tier: TierMidsizeSmall, Code: CodeKeywordInclude}},
		{"keyword include found in the title alone", with(func(p *Posting) { p.Title, p.Description = "Go Engineer", "" }),
			Set{Companies: on, Rules: rules(Rule{ID: 8, Kind: KindKeywordInclude, Value: "go"})}, Verdict{Tier: TierMidsizeSmall}},
		{"where checked before keywords", with(func(p *Posting) { p.WorkModes = []sources.WorkMode{sources.WorkModeOnsite} }),
			Set{Companies: on, Settings: Settings{WorkModes: []sources.WorkMode{sources.WorkModeRemote}}, Rules: rules(Rule{ID: 7, Kind: KindKeywordExclude, Value: "go"})},
			Verdict{Tier: TierMidsizeSmall, Code: CodeWhere}},
		{"seniority checked before where", base,
			Set{Companies: on, Settings: Settings{Levels: []Level{LevelLead}, WorkModes: []sources.WorkMode{sources.WorkModeRemote}}},
			Verdict{Tier: TierMidsizeSmall, Code: CodeSeniority, Detail: "senior"}},
		{"years over the maximum", with(func(p *Posting) { p.YearsRequired = fp(6) }),
			Set{Companies: on, Settings: Settings{MaxYearsRequired: intp(5)}}, Verdict{Tier: TierMidsizeSmall, Code: CodeYears, Detail: "6"}},
		{"years at the maximum", with(func(p *Posting) { p.YearsRequired = fp(5) }),
			Set{Companies: on, Settings: Settings{MaxYearsRequired: intp(5)}}, Verdict{Tier: TierMidsizeSmall}},
		{"half a year over a maximum of 0", with(func(p *Posting) { p.YearsRequired = fp(0.5) }),
			Set{Companies: on, Settings: Settings{MaxYearsRequired: intp(0)}}, Verdict{Tier: TierMidsizeSmall, Code: CodeYears, Detail: "0.5"}},
		{"zero maximum allows zero years", with(func(p *Posting) { p.YearsRequired = fp(0) }),
			Set{Companies: on, Settings: Settings{MaxYearsRequired: intp(0)}}, Verdict{Tier: TierMidsizeSmall}},
		{"unknown years pass", base, Set{Companies: on, Settings: Settings{MaxYearsRequired: intp(0)}}, Verdict{Tier: TierMidsizeSmall}},
		{"no maximum accepts any years", with(func(p *Posting) { p.YearsRequired = fp(50) }), Set{Companies: on}, Verdict{Tier: TierMidsizeSmall}},
		{"seniority checked before years", with(func(p *Posting) { p.YearsRequired = fp(9) }),
			Set{Companies: on, Settings: Settings{Levels: []Level{LevelEntry}, MaxYearsRequired: intp(2)}},
			Verdict{Tier: TierMidsizeSmall, Code: CodeSeniority, Detail: "senior"}},
		{"years checked before where", with(func(p *Posting) { p.YearsRequired = fp(9) }),
			Set{Companies: on, Settings: Settings{MaxYearsRequired: intp(2), WorkModes: []sources.WorkMode{sources.WorkModeRemote}}},
			Verdict{Tier: TierMidsizeSmall, Code: CodeYears, Detail: "9"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Evaluate(tt.p, tt.s)
			if got != tt.want {
				t.Errorf("Evaluate = %+v, want %+v", got, tt.want)
			}
			if got.Pass() != (tt.want.Code == CodeNone) {
				t.Errorf("Pass() = %v", got.Pass())
			}
		})
	}
}

func intp(n int) *int { return &n }

func fp(f float64) *float64 { return &f }
