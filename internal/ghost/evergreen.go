package ghost

import (
	"strings"
	"unicode"
)

// Phrases is Zelverra's fixed list of evergreen phrases: wording used by
// postings kept open to collect applications rather than to fill a role.
// Words that also turn up in ordinary postings are left out: "talent
// pool" ("a diverse talent pool"), "future opportunities" (keeping a
// resume on file), and "evergreen" alone (places and companies called
// Evergreen); "join our talent" still catches "join our talent pool".
// Each is written in normalized form (lower case, words separated by single
// spaces, no punctuation), so it matches whole words in any case.
var Phrases = []string{
	"always accepting applications",
	"always accepting",
	"talent community",
	"talent network",
	"join our talent",
	"general application",
	"general interest",
	"expression of interest",
	"evergreen role",
	"evergreen position",
	"evergreen requisition",
	"evergreen posting",
	"pipeline role",
	"pipeline requisition",
}

// normWords lower-cases s and keeps only its words: every run of
// characters that are not letters or digits becomes one space, so
// punctuation and line breaks never stop a phrase matching.
func normWords(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	space := true // drop leading separators
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(unicode.ToLower(r))
			space = false
			continue
		}
		if !space {
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSuffix(b.String(), " ")
}

// Match returns the phrases from Phrases found as whole words in a
// posting's title or text, in list order, ignoring case. A phrase found only
// as part of a longer matched phrase ("always accepting" inside "always
// accepting applications") is left out. The result holds the list's own
// wording, never text from the posting, and is never nil.
func Match(title, text string) []string {
	hay := " " + normWords(title) + " \x00 " + normWords(text) + " "
	found := []string{}
	for _, p := range Phrases {
		if strings.Contains(hay, " "+p+" ") {
			found = append(found, p)
		}
	}
	out := found[:0:0]
	for _, p := range found {
		inside := false
		for _, q := range found {
			if q != p && strings.Contains(" "+q+" ", " "+p+" ") {
				inside = true
				break
			}
		}
		if !inside {
			out = append(out, p)
		}
	}
	if out == nil {
		out = []string{}
	}
	return out
}
