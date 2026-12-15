// Package evals measures how well an AI model extracts posting facts: it
// scores extracted facts against human-checked labels, runs a set of labelled
// postings through a model, and reports the results.
//
// Two sets use it. The eval set (about 110 real postings) lives in a private
// repository and runs in CI through tools/evals. The check set (made-up
// postings, embedded here) is what a user's AI slot must pass before the
// router will use it.
package evals

import (
	"math"
	"slices"
	"strings"
	"unicode"

	"github.com/DingVersion3/zelverra/internal/extract"
)

// Fields names the scored fields, in report order. Ambiguities are counted,
// not scored.
var Fields = []string{"title", "seniority", "years_required", "work_modes", "locations", "stack", "salary"}

// FieldScores holds one score from 0 to 1 per scored field.
type FieldScores struct {
	Title         float64 `json:"title"`
	Seniority     float64 `json:"seniority"`
	YearsRequired float64 `json:"years_required"`
	WorkModes     float64 `json:"work_modes"`
	Locations     float64 `json:"locations"`
	Stack         float64 `json:"stack"`
	Salary        float64 `json:"salary"`
}

// Get returns the score of the field named as in Fields.
func (s FieldScores) Get(field string) float64 {
	return *s.ptr(field)
}

func (s *FieldScores) ptr(field string) *float64 {
	switch field {
	case "title":
		return &s.Title
	case "seniority":
		return &s.Seniority
	case "years_required":
		return &s.YearsRequired
	case "work_modes":
		return &s.WorkModes
	case "locations":
		return &s.Locations
	case "stack":
		return &s.Stack
	case "salary":
		return &s.Salary
	}
	panic("evals: unknown field " + field)
}

// Overall is the mean of the field scores.
func (s FieldScores) Overall() float64 {
	var sum float64
	for _, f := range Fields {
		sum += s.Get(f)
	}
	return sum / float64(len(Fields))
}

// Score compares extracted facts with the labelled ones, field by field.
func Score(got, want extract.Facts) FieldScores {
	return FieldScores{
		Title:         boolScore(normalizeText(got.Title) == normalizeText(want.Title)),
		Seniority:     boolScore(strings.EqualFold(strings.TrimSpace(got.Seniority), strings.TrimSpace(want.Seniority))),
		YearsRequired: scoreYears(got.YearsRequired, want.YearsRequired),
		WorkModes:     jaccard(normalizeSet(got.WorkModes, normalizeText), normalizeSet(want.WorkModes, normalizeText)),
		Locations:     f1Exact(normalizeSet(got.Locations, normalizeLocation), normalizeSet(want.Locations, normalizeLocation)),
		Stack:         scoreStack(got.Stack, want.Stack),
		Salary:        scoreSalary(got.Salary, want.Salary),
	}
}

func boolScore(ok bool) float64 {
	if ok {
		return 1
	}
	return 0
}

func scoreYears(got, want *float64) float64 {
	if got == nil || want == nil {
		return boolScore(got == nil && want == nil)
	}
	return boolScore(*got == *want)
}

// jaccard is |a∩b| / |a∪b|; two empty sets match fully.
func jaccard(a, b []string) float64 {
	if len(a) == 0 && len(b) == 0 {
		return 1
	}
	inter := 0
	for _, x := range a {
		if slices.Contains(b, x) {
			inter++
		}
	}
	return float64(inter) / float64(len(a)+len(b)-inter)
}

// f1Exact is the F1 score of got against want, items matching when equal.
func f1Exact(got, want []string) float64 {
	tp := 0
	for _, g := range got {
		if slices.Contains(want, g) {
			tp++
		}
	}
	return f1(tp, len(got), len(want))
}

// f1 from true positives and the two set sizes; two empty sets match fully.
func f1(tp, nGot, nWant int) float64 {
	if nGot == 0 && nWant == 0 {
		return 1
	}
	if tp == 0 {
		return 0
	}
	p := float64(tp) / float64(nGot)
	r := float64(tp) / float64(nWant)
	return 2 * p * r / (p + r)
}

// normalizeSet normalizes each item and drops empty and repeated ones.
func normalizeSet(items []string, norm func(string) string) []string {
	var out []string
	for _, it := range items {
		n := norm(it)
		if n != "" && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// words lowercases s and splits it into words of letters and digits; keep
// lists extra runes that stay inside a word (such as + and # for C++, C#).
func words(s string, keep string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune(keep, r)
	})
}

// normalizeText ignores case, punctuation and extra spaces.
func normalizeText(s string) string {
	return strings.Join(words(strings.ReplaceAll(s, "'", ""), ""), " ")
}

// normalizeLocation ignores case and punctuation, writes the United States
// as "us" and state names as their two-letter codes, and drops a trailing
// country of "us" after a city or state ("Austin, Texas, USA" -> "austin tx").
func normalizeLocation(s string) string {
	ws := words(strings.ReplaceAll(s, ".", ""), "")
	var out []string
	for i := 0; i < len(ws); {
		if n, code := matchPlace(ws[i:]); n > 0 {
			out = append(out, code)
			i += n
			continue
		}
		out = append(out, ws[i])
		i++
	}
	if len(out) > 1 && out[len(out)-1] == "us" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, " ")
}

// matchPlace matches the longest country or state name at the start of ws
// and returns how many words it used and its short form.
func matchPlace(ws []string) (int, string) {
	best, code := 0, ""
	for name, c := range placeNames {
		nw := strings.Fields(name)
		if len(nw) > best && len(nw) <= len(ws) && slices.Equal(nw, ws[:len(nw)]) {
			best, code = len(nw), c
		}
	}
	return best, code
}

// placeNames maps names, after dots are dropped and words split, to the short
// forms locations are compared in.
var placeNames = map[string]string{
	"us": "us", "usa": "us", "united states": "us", "united states of america": "us",
	"alabama": "al", "alaska": "ak", "arizona": "az", "arkansas": "ar", "california": "ca",
	"colorado": "co", "connecticut": "ct", "delaware": "de", "florida": "fl", "georgia": "ga",
	"hawaii": "hi", "idaho": "id", "illinois": "il", "indiana": "in", "iowa": "ia",
	"kansas": "ks", "kentucky": "ky", "louisiana": "la", "maine": "me", "maryland": "md",
	"massachusetts": "ma", "michigan": "mi", "minnesota": "mn", "mississippi": "ms", "missouri": "mo",
	"montana": "mt", "nebraska": "ne", "nevada": "nv", "new hampshire": "nh", "new jersey": "nj",
	"new mexico": "nm", "new york": "ny", "north carolina": "nc", "north dakota": "nd", "ohio": "oh",
	"oklahoma": "ok", "oregon": "or", "pennsylvania": "pa", "rhode island": "ri", "south carolina": "sc",
	"south dakota": "sd", "tennessee": "tn", "texas": "tx", "utah": "ut", "vermont": "vt",
	"virginia": "va", "washington": "wa", "west virginia": "wv", "wisconsin": "wi", "wyoming": "wy",
	"district of columbia": "dc", "puerto rico": "pr",
}

// scoreStack is the F1 score of the stack lists, where a got item matches a
// want item when either holds the other as whole words ("CNA" matches "CNA
// license"). Each item matches at most one item on the other side.
func scoreStack(got, want []string) float64 {
	g := stackItems(got)
	w := stackItems(want)
	return f1(maxMatching(len(g), len(w), func(i, j int) bool {
		return containsWords(g[i], w[j]) || containsWords(w[j], g[i])
	}), len(g), len(w))
}

func stackItems(items []string) [][]string {
	var out [][]string
	var seen []string
	for _, it := range items {
		ws := words(strings.ReplaceAll(it, "'", ""), "+#")
		key := strings.Join(ws, " ")
		if key != "" && !slices.Contains(seen, key) {
			seen = append(seen, key)
			out = append(out, ws)
		}
	}
	return out
}

// containsWords reports whether sub appears in ws as a run of whole words.
func containsWords(ws, sub []string) bool {
	for i := 0; i+len(sub) <= len(ws); i++ {
		if slices.Equal(ws[i:i+len(sub)], sub) {
			return true
		}
	}
	return false
}

// maxMatching returns the size of a maximum one-to-one matching between n
// left and m right items (Kuhn's augmenting paths; the lists are short).
func maxMatching(n, m int, ok func(i, j int) bool) int {
	matchR := make([]int, m)
	for j := range matchR {
		matchR[j] = -1
	}
	var try func(i int, seen []bool) bool
	try = func(i int, seen []bool) bool {
		for j := 0; j < m; j++ {
			if seen[j] || !ok(i, j) {
				continue
			}
			seen[j] = true
			if matchR[j] < 0 || try(matchR[j], seen) {
				matchR[j] = i
				return true
			}
		}
		return false
	}
	size := 0
	for i := 0; i < n; i++ {
		if try(i, make([]bool, m)) {
			size++
		}
	}
	return size
}

// scoreSalary: both missing is a match. Otherwise 1 when period and currency
// match and both bounds are within 1%, 0.5 when the period and one bound
// match, else 0.
func scoreSalary(got, want *extract.Salary) float64 {
	if got == nil || want == nil {
		return boolScore(got == nil && want == nil)
	}
	if !strings.EqualFold(strings.TrimSpace(got.Period), strings.TrimSpace(want.Period)) {
		return 0
	}
	minOK := closeTo(got.Min, want.Min)
	maxOK := closeTo(got.Max, want.Max)
	switch {
	case minOK && maxOK && strings.EqualFold(strings.TrimSpace(got.Currency), strings.TrimSpace(want.Currency)):
		return 1
	case minOK || maxOK:
		return 0.5
	}
	return 0
}

// closeTo reports whether two amounts are within 1% of each other; two
// missing amounts match.
func closeTo(a, b *float64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return math.Abs(*a-*b) <= 0.01*math.Max(math.Abs(*a), math.Abs(*b))
}
