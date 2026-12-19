package rules

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Answers saved from the review queue. When AI extraction finds a phrase
// it cannot read for sure (an ambiguity, such as "flexible location" for
// work mode), the posting waits for the user's call. The user's answer is
// a rule of kind KindAnswer: Field is the fact, Value the phrase as quoted
// and Answer fine or rules_out. It holds for every posting that uses the
// same phrase (normalized as NormValue does) for the same fact.

// Answer is the user's answer to an unclear phrase.
type Answer string

const (
	AnswerFine     Answer = "fine"      // postings using the phrase pass on it
	AnswerRulesOut Answer = "rules_out" // postings using the phrase are filtered out
)

// MaxPhrase is the longest phrase, in characters after trimming, that can
// become a question: the same limit extraction stores, so no phrase it
// keeps is dropped here. Phrases come from posting text through the AI, so anything
// longer is ignored rather than stored or shown.
const MaxPhrase = 300

// Ambiguity is a phrase in a posting that AI extraction found unclear.
type Ambiguity struct {
	Field  string // the fact it is about: seniority, years_required, stack ...
	Phrase string // the words from the posting
	// Skipped is true when the user skipped this question for the
	// posting's current text: it no longer waits, and passes as fine.
	Skipped bool
}

// AnswerKey is how an ambiguity and an answer rule are matched:
// "<field>:<normalized phrase>", the answer rule's norm_value. ok is false
// for a phrase that cannot become a question (empty, or longer than
// MaxPhrase).
func AnswerKey(field, phrase string) (key string, ok bool) {
	p := strings.TrimSpace(phrase)
	if p == "" || utf8.RuneCountInString(p) > MaxPhrase || field == "" {
		return "", false
	}
	return field + ":" + NormValue(p), true
}

// answerIndex maps answer keys to their rules.
func answerIndex(rs []Rule) map[string]Rule {
	m := make(map[string]Rule, len(rs))
	for _, r := range rs {
		if k, ok := AnswerKey(r.Field, r.Value); ok {
			m[k] = r
		}
	}
	return m
}

// OpenAmbiguities returns the ambiguities of p that still wait for the
// user: usable, not skipped and with no answer rule in rs, the first of
// each key only.
func OpenAmbiguities(p Posting, rs []Rule) []Ambiguity {
	if len(p.Ambiguities) == 0 {
		return nil
	}
	var answers []Rule
	for _, r := range rs {
		if r.Kind == KindAnswer {
			answers = append(answers, r)
		}
	}
	return openAmbiguities(p.Ambiguities, answerIndex(answers))
}

func openAmbiguities(as []Ambiguity, answers map[string]Rule) []Ambiguity {
	var out []Ambiguity
	seen := map[string]bool{}
	for _, a := range as {
		k, ok := AnswerKey(a.Field, a.Phrase)
		if !ok || a.Skipped || seen[k] {
			continue
		}
		seen[k] = true
		if _, answered := answers[k]; !answered {
			out = append(out, a)
		}
	}
	return out
}

// firstRuledOut returns the first ambiguity of as with a rules_out answer.
func firstRuledOut(as []Ambiguity, answers map[string]Rule) (Rule, Ambiguity, bool) {
	for _, a := range as {
		k, ok := AnswerKey(a.Field, a.Phrase)
		if !ok {
			continue
		}
		if r, found := answers[k]; found && r.Answer == AnswerRulesOut {
			return r, a, true
		}
	}
	return Rule{}, Ambiguity{}, false
}

// SkillKey is how a posting's stack item and the user's skill are
// compared: lower-cased, with spaces and punctuation dropped, so "Node.js",
// "nodejs" and "node js" are the same skill. "+" and "#" are kept, so
// "C++" and "C#" stay apart from "C".
func SkillKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '+' || r == '#' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// CompareSkills splits stack into the items the user has among skills and
// the rest, both in stack's order and never nil.
func CompareSkills(stack, skills []string) (matched, missing []string) {
	have := make(map[string]bool, len(skills))
	for _, s := range skills {
		if k := SkillKey(s); k != "" {
			have[k] = true
		}
	}
	matched, missing = []string{}, []string{}
	for _, item := range stack {
		if k := SkillKey(item); k != "" && have[k] {
			matched = append(matched, item)
		} else {
			missing = append(missing, item)
		}
	}
	return matched, missing
}
