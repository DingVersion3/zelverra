package rules

import (
	"strings"
	"testing"

	"github.com/DingVersion3/zelverra/internal/sources"
)

func TestAnswerKey(t *testing.T) {
	if k, ok := AnswerKey("salary", "  Competitive   PAY "); !ok || k != "salary:competitive pay" {
		t.Errorf("key = %q, %v", k, ok)
	}
	for _, p := range []string{"", "   ", strings.Repeat("x", MaxPhrase+1)} {
		if _, ok := AnswerKey("salary", p); ok {
			t.Errorf("phrase of %d bytes became a question", len(p))
		}
	}
	if _, ok := AnswerKey("salary", strings.Repeat("x", MaxPhrase)); !ok {
		t.Error("a phrase at the limit was dropped")
	}
	// The limit counts characters, as extraction's does: a phrase of
	// three-byte characters within it still becomes a question.
	if _, ok := AnswerKey("work_modes", strings.Repeat("远", MaxPhrase)); !ok {
		t.Error("a non-Latin phrase within the limit was dropped")
	}
	if _, ok := AnswerKey("work_modes", strings.Repeat("远", MaxPhrase+1)); ok {
		t.Error("a non-Latin phrase over the limit became a question")
	}
}

func TestEvaluateAnswers(t *testing.T) {
	p := Posting{Company: "Acme Robotics", Title: "Backend Engineer", Ambiguities: []Ambiguity{
		{Field: "work_modes", Phrase: "flexible location"}, {Field: "salary", Phrase: "Competitive pay"},
	}}
	set := Set{Companies: Companies{SmallOn: true}}
	if v := Evaluate(p, set); !v.Pass() || !v.NeedsCall {
		t.Errorf("unanswered = %+v", v)
	}
	set.Rules = []Rule{{ID: 7, Kind: KindAnswer, Field: "work_modes", Value: "Flexible Location", Answer: AnswerFine}}
	if v := Evaluate(p, set); !v.Pass() || !v.NeedsCall {
		t.Errorf("one answered = %+v", v)
	}
	p.Ambiguities[1].Skipped = true
	if v := Evaluate(p, set); !v.Pass() || v.NeedsCall {
		t.Errorf("answered and skipped = %+v", v)
	}
	// The same phrase for another fact is another question.
	set.Rules = append(set.Rules, Rule{ID: 8, Kind: KindAnswer, Field: "locations", Value: "competitive pay", Answer: AnswerRulesOut})
	if v := Evaluate(p, set); !v.Pass() {
		t.Errorf("answer for another fact = %+v", v)
	}
	set.Rules = append(set.Rules, Rule{ID: 9, Kind: KindAnswer, Field: "salary", Value: "competitive  pay", Answer: AnswerRulesOut})
	if v := Evaluate(p, set); v.Code != CodeAnswer || v.RuleID != 9 || v.Detail != "salary:Competitive pay" || v.NeedsCall {
		t.Errorf("ruled out = %+v", v)
	}
	// Another rule failing first decides the reason.
	set.Rules = append(set.Rules, Rule{ID: 10, Kind: KindTitleExclude, Value: "backend"})
	if v := Evaluate(p, set); v.Code != CodeTitleExclude {
		t.Errorf("title first = %+v", v)
	}
	// An overlong phrase is never a question.
	long := Posting{Company: "Globex", Title: "Clerk", Ambiguities: []Ambiguity{{Field: "other", Phrase: strings.Repeat("y", MaxPhrase+1)}}}
	if v := Evaluate(long, Set{Companies: Companies{SmallOn: true}}); !v.Pass() || v.NeedsCall {
		t.Errorf("long phrase = %+v", v)
	}
}

func TestEvaluateFactsFillIn(t *testing.T) {
	set := Set{Companies: Companies{SmallOn: true}, Settings: Settings{
		Levels: []Level{LevelEntry}, WorkModes: []sources.WorkMode{sources.WorkModeRemote},
	}}
	bare := Posting{Company: "Acme Robotics", Title: "Robot Wrangler"}
	if v := Evaluate(bare, set); !v.Pass() {
		t.Errorf("bare = %+v", v)
	}
	withFacts := bare
	withFacts.FactWorkModes = []sources.WorkMode{sources.WorkModeOnsite}
	if v := Evaluate(withFacts, set); v.Code != CodeWhere {
		t.Errorf("onsite facts = %+v", v)
	}
	withFacts.FactWorkModes = []sources.WorkMode{sources.WorkModeRemote}
	withFacts.FactLevel = LevelSenior
	if v := Evaluate(withFacts, set); v.Code != CodeSeniority || v.Detail != "senior" {
		t.Errorf("senior facts = %+v", v)
	}
	withFacts.FactLevel = "unknown"
	if v := Evaluate(withFacts, set); !v.Pass() {
		t.Errorf("unknown level = %+v", v)
	}
	// What the source and title say wins over the facts.
	given := Posting{Company: "Globex", Title: "Junior Robot Wrangler", Locations: []string{"Remote, US"},
		FactLevel: LevelSenior, FactWorkModes: []sources.WorkMode{sources.WorkModeOnsite}, FactLocations: []string{"Springfield, IL"}}
	if v := Evaluate(given, set); !v.Pass() {
		t.Errorf("given = %+v", v)
	}
	given.Locations, given.WorkModes = nil, []sources.WorkMode{sources.WorkModeOnsite}
	given.FactWorkModes = []sources.WorkMode{sources.WorkModeRemote}
	if v := Evaluate(given, set); v.Code != CodeWhere {
		t.Errorf("source said onsite = %+v", v)
	}
}

func TestCompareSkills(t *testing.T) {
	m, x := CompareSkills([]string{"Node.js", "C++", "C#", "PostgreSQL", "—"}, []string{"node js", "c", "C#", "Go"})
	if strings.Join(m, "|") != "Node.js|C#" || strings.Join(x, "|") != "C++|PostgreSQL|—" {
		t.Errorf("matched %q missing %q", m, x)
	}
	m, x = CompareSkills(nil, nil)
	if m == nil || x == nil {
		t.Error("nil lists")
	}
	if SkillKey("Node.JS") != "nodejs" || SkillKey("node js") != "nodejs" || SkillKey("C++") == SkillKey("C") {
		t.Error("skill keys")
	}
}
