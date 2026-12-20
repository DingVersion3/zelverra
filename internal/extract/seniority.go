package extract

import "regexp"

// seniorityEvidence lists, for each level, the words that state it: in the
// title, or in the text as an explicit level phrase. Words that mean other
// things in a posting's body ("lead a team", "senior living", "mentor
// junior staff") count only in the title.
var seniorityEvidence = map[string]struct{ title, text *regexp.Regexp }{
	"intern": {
		title: words(`intern|interns|internship|internships|co-?op`),
		text:  words(`internship|internships|intern program|co-?op program`),
	},
	"entry": {
		title: words(`junior|jr|entry[- ]level|new[- ]grad|new[- ]graduate|graduate`),
		text:  words(`entry[- ]level|new[- ]grads?|new[- ]graduates?|junior[- ]level`),
	},
	"mid": {
		title: words(`mid|mid[- ]level|intermediate`),
		text:  words(`mid[- ]level|mid[- ]senior|intermediate[- ]level`),
	},
	"senior": {
		title: words(`senior|sr`),
		text:  words(`senior[- ]level|mid[- ]senior`),
	},
	"lead": {
		title: words(`lead|leads|leader|staff|principal`),
		text:  words(`lead[- ]level|staff[- ]level|principal[- ]level`),
	},
	"director": {
		title: words(`director|head of|vp|svp|evp|vice president|chief`),
		text:  words(`director[- ]level|executive[- ]level`),
	},
}

// words matches any of the alternatives as whole words, ignoring case.
func words(alts string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)(?:^|[^\pL\pN])(?:` + alts + `)(?:$|[^\pL\pN])`)
}

// statedSeniority keeps level only when the posting states it: its title
// names the level, or its text uses an explicit level phrase. Otherwise
// the level is "unknown". Some models fill in a level the posting never
// gives ("entry" for a job that needs no experience); the prompt asks them
// not to, and this enforces it.
func statedSeniority(level string, in Input) string {
	ev, ok := seniorityEvidence[level]
	if !ok {
		return level // "unknown"
	}
	if ev.title.MatchString(in.Title) || ev.text.MatchString(in.Text) {
		return level
	}
	return "unknown"
}
