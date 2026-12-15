package rules

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/DingVersion3/zelverra/internal/sources"
)

// ContainsWord reports whether phrase appears in text as a whole word or
// phrase, ignoring case: "java" matches "Java developer" but not
// "JavaScript", and "go" does not match "good".
//
//   - Case is ignored across Unicode (simple case folding, as
//     strings.EqualFold).
//   - Whole word: when the phrase starts with a letter, number or combining
//     mark, the character just before the match must not be one; likewise
//     at the end. An edge that is punctuation is not checked, so "C++",
//     "C#" and ".NET" match in "C++ developer", "C#/.NET" and "ASP.NET".
//   - A run of spaces and dashes (any Unicode space or dash) in the phrase
//     matches any run of spaces and dashes in the text: "entry level"
//     matches "Entry-Level" and "co-op" matches "co op".
//   - Spaces and dashes at the ends of the phrase are ignored; a phrase
//     that is only spaces and dashes matches nothing.
//
// It runs in time linear in len(text)+len(phrase) and does not allocate for
// phrases up to 32 characters.
func ContainsWord(text, phrase string) bool {
	start, _ := findWord(text, 0, phrase, true)
	return start >= 0
}

// sepSym is the symbol for one run of spaces and dashes.
const sepSym rune = -1

// asciiSym is the folded symbol of each ASCII byte.
var asciiSym = func() (t [utf8.RuneSelf]rune) {
	for b := range t {
		r := rune(b)
		switch {
		case isSep(r):
			r = sepSym
		case 'a' <= r && r <= 'z':
			r -= 'a' - 'A'
		}
		t[b] = r
	}
	return t
}()

func isSep(r rune) bool { return unicode.IsSpace(r) || unicode.Is(unicode.Pd, r) }

// isWordRune reports whether r counts as part of a word for the whole-word
// check.
func isWordRune(r rune) bool {
	if r < utf8.RuneSelf {
		return 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9'
	}
	return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r)
}

// symbol maps a rune to what is compared: sepSym for a space or dash, the
// smallest rune of its case-folding orbit when fold is set, else the rune.
func symbol(r rune, fold bool) rune {
	if r < utf8.RuneSelf {
		if fold {
			return asciiSym[r]
		}
		if asciiSym[r] == sepSym {
			return sepSym
		}
		return r
	}
	if isSep(r) {
		return sepSym
	}
	if !fold {
		return r
	}
	m := r
	for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
		if f < m {
			m = f
		}
	}
	return m
}

// findWord returns the byte span of the first whole-word match of phrase in
// text that starts at or after from, or -1, -1. Bytes before from still
// count for the whole-word check. fold ignores case.
//
// It is Knuth-Morris-Pratt over symbols (runs of spaces and dashes collapse
// to one symbol). While nothing is matched it skips ahead with
// strings.IndexByte to the next place a rare letter of the phrase's first
// word appears, then steps back to where the match would start.
func findWord(text string, from int, phrase string, fold bool) (int, int) {
	phrase = strings.TrimFunc(phrase, isSep)
	if phrase == "" {
		return -1, -1
	}
	first, _ := utf8.DecodeRuneInString(phrase)
	last, _ := utf8.DecodeLastRuneInString(phrase)
	checkBefore, checkAfter := isWordRune(first), isWordRune(last)

	// The pattern, its failure table and a ring of the byte offsets where
	// the last len(pat) text symbols start.
	var patBuf, failBuf [32]rune
	var startBuf [32]int
	pat := patBuf[:0]
	prevSep := false
	for _, r := range phrase {
		s := symbol(r, fold)
		if s == sepSym {
			if prevSep {
				continue
			}
			prevSep = true
		} else {
			prevSep = false
		}
		pat = append(pat, s)
	}
	m := len(pat)
	fail, starts := failBuf[:], startBuf[:]
	if m > len(patBuf) {
		fail, starts = make([]rune, m), make([]int, m)
	}
	fail[0] = 0
	for i, k := 1, 0; i < m; i++ {
		for k > 0 && pat[i] != pat[k] {
			k = int(fail[k-1])
		}
		if pat[i] == pat[k] {
			k++
		}
		fail[i] = rune(k)
	}

	a := anchorIndex(pat)
	sk := newSkipper(pat[a], fold)
	k, n := 0, 0
	prevSep = false
	for i := from; i < len(text); {
		if k == 0 && sk.ok {
			// No match can start before i. Find the next anchor whose
			// match would start at or after i, and resume there.
			start := -1
			for at := i + a; start < 0; {
				j := sk.next(text, at)
				if j < 0 {
					return -1, -1
				}
				start, at = runesBack(text, j, a, i), j+1
			}
			if start > i {
				i, prevSep = start, false
			}
		}
		r, w := rune(text[i]), 1
		if r >= utf8.RuneSelf {
			r, w = utf8.DecodeRuneInString(text[i:])
		}
		s := symbol(r, fold)
		if s == sepSym {
			if prevSep {
				i += w
				continue
			}
			prevSep = true
		} else {
			prevSep = false
		}
		starts[n%m] = i
		n++
		for k > 0 && pat[k] != s {
			k = int(fail[k-1])
		}
		if pat[k] == s {
			k++
		}
		i += w
		if k < m {
			continue
		}
		start := starts[(n-m)%m]
		if wordEdgeOK(text, start, i, checkBefore, checkAfter) {
			return start, i
		}
		k = int(fail[k-1])
	}
	return -1, -1
}

// wordEdgeOK reports whether text[start:end] is not glued to a word on a
// side that needs checking.
func wordEdgeOK(text string, start, end int, before, after bool) bool {
	if before && start > 0 {
		if r, _ := utf8.DecodeLastRuneInString(text[:start]); isWordRune(r) {
			return false
		}
	}
	if after && end < len(text) {
		if r, _ := utf8.DecodeRuneInString(text[end:]); isWordRune(r) {
			return false
		}
	}
	return true
}

// letterRarity orders letters from most to least common in English text.
const letterRarity = "ETAOINSHRDLCUMWFGYPBVKJXQZ"

// anchorIndex picks the pattern symbol to search for while nothing is
// matched: the rarest letter among the first few symbols before any space,
// so the skip ahead stops less often. Digits and punctuation count as rare.
func anchorIndex(pat []rune) int {
	best, bestRarity := 0, -1
	for i := 0; i < len(pat) && i < maxAnchor && pat[i] != sepSym; i++ {
		rarity := len(letterRarity)
		if pat[i] < utf8.RuneSelf && 'A' <= pat[i] && pat[i] <= 'Z' {
			rarity = strings.IndexByte(letterRarity, byte(pat[i]))
		}
		if pat[i] == utf8.RuneError || pat[i] >= utf8.RuneSelf {
			rarity = -1 // may need more first bytes than the skipper holds
		}
		if rarity > bestRarity {
			best, bestRarity = i, rarity
		}
	}
	return best
}

// maxAnchor bounds how far into the pattern the anchor may be, which bounds
// the walk back from each anchor found.
const maxAnchor = 8

// runesBack returns the offset n runes before j in text, or -1 if that is
// before lo.
func runesBack(text string, j, n, lo int) int {
	for ; n > 0; n-- {
		_, w := utf8.DecodeLastRuneInString(text[:j])
		if j-w < lo {
			return -1
		}
		j -= w
	}
	return j
}

// skipper finds the next byte that can start the anchor symbol: the first
// byte of any rune that folds to it. It keeps the next position of each
// such byte so the whole scan stays linear.
type skipper struct {
	ok    bool
	n     int
	bytes [4]byte
	pos   [4]int
}

func newSkipper(sym rune, fold bool) skipper {
	var sk skipper
	if sym == utf8.RuneError {
		return sk // invalid bytes also read as RuneError
	}
	add := func(r rune) bool {
		var buf [utf8.UTFMax]byte
		utf8.EncodeRune(buf[:], r)
		for i := 0; i < sk.n; i++ {
			if sk.bytes[i] == buf[0] {
				return true
			}
		}
		if sk.n == len(sk.bytes) {
			return false
		}
		sk.bytes[sk.n], sk.pos[sk.n] = buf[0], -1
		sk.n++
		return true
	}
	if !fold {
		sk.ok = add(sym)
		return sk
	}
	for r := sym; ; {
		if !add(r) {
			return sk
		}
		if r = unicode.SimpleFold(r); r == sym {
			break
		}
	}
	sk.ok = true
	return sk
}

// next returns the first candidate offset at or after i, or -1. Offsets it
// has passed over are never candidates again, so a later call may start
// before an earlier one ended.
func (sk *skipper) next(text string, i int) int {
	if i >= len(text) {
		return -1
	}
	best := len(text)
	for c := 0; c < sk.n; c++ {
		if sk.pos[c] < i {
			if j := strings.IndexByte(text[i:], sk.bytes[c]); j >= 0 {
				sk.pos[c] = i + j
			} else {
				sk.pos[c] = len(text)
			}
		}
		best = min(best, sk.pos[c])
	}
	if best == len(text) {
		return -1
	}
	return best
}

// levelWords are the title words for each level. Roman numerals are read
// separately by romanLevel.
var levelWords = []struct {
	level Level
	words []string
}{
	{LevelEntry, []string{"entry level", "junior", "jr", "graduate", "new grad", "trainee", "apprentice"}},
	{LevelMid, []string{"mid level", "intermediate"}},
	{LevelSenior, []string{"senior", "sr"}},
	{LevelLead, []string{"lead", "staff", "principal", "distinguished", "supervisor"}},
	{LevelDirector, []string{"director", "head of", "vice president", "vp", "svp", "evp", "chief", "cto", "cfo", "coo", "cio", "ceo"}},
}

var internWords = []string{"intern", "internship", "co-op", "summer student"}

var romanLevels = map[string]Level{"I": LevelEntry, "II": LevelMid, "III": LevelSenior, "IV": LevelLead, "V": LevelLead}

// LevelOf reads a seniority level from a title's words ("Senior", "Jr.",
// "Engineer II"). known is false when the title names no level.
//
// Words match as ContainsWord does. Plain "manager" is not a level:
// Product Manager and Case Manager are roles. Roman numerals I to V count
// only in upper case, not as the title's first word, and only as the last
// word or before a comma, dash, slash, bar, colon, semicolon, parenthesis
// or bracket ("Engineer II, Payments"), so "IV Nurse" and "Phase I Trials"
// name no level. When several levels appear the most senior wins ("Senior
// Staff Engineer" is lead), except that intern beats everything ("Senior
// Software Engineer Intern" is intern).
func LevelOf(title string) (level Level, known bool) {
	for _, w := range internWords {
		if ContainsWord(title, w) {
			return LevelIntern, true
		}
	}
	best := -1
	if l, ok := romanLevel(title); ok {
		best = levelRank(l)
	}
	for i := len(levelWords) - 1; i >= 0; i-- {
		lw := levelWords[i]
		if levelRank(lw.level) <= best {
			break
		}
		for _, w := range lw.words {
			if ContainsWord(title, w) {
				best = levelRank(lw.level)
				break
			}
		}
	}
	if best < 0 {
		return "", false
	}
	return Levels[best], true
}

func levelRank(l Level) int {
	for i, x := range Levels {
		if x == l {
			return i
		}
	}
	return -1
}

// romanLevel returns the most senior roman-numeral level in a title.
func romanLevel(title string) (Level, bool) {
	best, seenWord := -1, false
	for i := 0; i < len(title); {
		r, w := utf8.DecodeRuneInString(title[i:])
		if !isWordRune(r) {
			i += w
			continue
		}
		j := i + w
		for j < len(title) {
			r, w := utf8.DecodeRuneInString(title[j:])
			if !isWordRune(r) {
				break
			}
			j += w
		}
		if l, ok := romanLevels[title[i:j]]; ok && seenWord && romanEnds(title[j:]) {
			best = max(best, levelRank(l))
		}
		seenWord, i = true, j
	}
	if best < 0 {
		return "", false
	}
	return Levels[best], true
}

// romanEnds reports whether what follows a roman numeral ends a title part.
func romanEnds(rest string) bool {
	rest = strings.TrimLeftFunc(rest, unicode.IsSpace)
	if rest == "" {
		return true
	}
	r, _ := utf8.DecodeRuneInString(rest)
	return strings.ContainsRune(",/|:;()[]", r) || unicode.Is(unicode.Pd, r)
}

// Fits reports whether a posting has a work mode and location the user
// accepts. modes are the accepted work modes (empty: any); places are where
// the user can work onsite or hybrid (empty: anywhere); remoteFrom limits
// where a remote job may be based (empty: anywhere). A posting fits if any
// one of its work modes and locations does. A posting that gives no work
// mode or no location is not filtered on what it leaves out.
//
// In detail:
//
//   - A location is remote-ish when it has the word remote, anywhere or
//     worldwide. The posting is remote when its work modes say so or any
//     location is remote-ish. Blank locations, places and remoteFrom
//     entries are ignored; unrecognized work modes are ignored.
//   - A posting with no work mode at all (and nothing remote-ish) has an
//     unknown mode, accepted when modes accepts onsite, hybrid or remote.
//   - It fits onsite or hybrid when it is onsite or hybrid (or unknown),
//     that mode is accepted, and places is empty, or the posting has no
//     location that is not remote-ish, or some location (remote-ish ones
//     included) matches some place.
//   - It fits remote when it is remote, remote is accepted, and remoteFrom
//     is empty, or the posting has no locations, or every location is only
//     remote words with no region ("Remote", "Fully Remote (Worldwide)",
//     "Remote - Global"), or some location matches some remoteFrom entry.
//   - A place matches a location as ContainsWord does, after both are
//     rewritten through a small alias table: US, U.S., USA, United States
//     (of America); UK, U.K., United Kingdom, Great Britain, GB; UAE,
//     United Arab Emirates. So "USA" matches "Austin, TX, United States".
//   - A place that is a two-letter US state or territory code matches only
//     in upper case, so "IN" matches "Indianapolis, IN" but not "Remote in
//     Canada", and "TX" does not match "Texarkana". State names are not
//     expanded: "TX" does not match "Austin, Texas".
func Fits(p Posting, modes []sources.WorkMode, places, remoteFrom []string) bool {
	locs := nonBlank(p.Locations)
	places, remoteFrom = nonBlank(places), nonBlank(remoteFrom)
	remote := hasMode(p.WorkModes, sources.WorkModeRemote)
	onsite := hasMode(p.WorkModes, sources.WorkModeOnsite)
	hybrid := hasMode(p.WorkModes, sources.WorkModeHybrid)
	regional := false
	for _, l := range locs {
		if remoteish(l) {
			remote = true
		} else {
			regional = true
		}
	}
	unknown := !remote && !onsite && !hybrid
	accept := func(m sources.WorkMode) bool { return len(modes) == 0 || hasMode(modes, m) }

	var canon []string // locations through the alias table, made on first use
	matchAny := func(want []string) bool {
		if canon == nil {
			canon = make([]string, len(locs))
			for i, l := range locs {
				canon[i] = canonPlace(l)
			}
		}
		for _, w := range want {
			if placeMatches(locs, canon, w) {
				return true
			}
		}
		return false
	}

	if (onsite && accept(sources.WorkModeOnsite)) || (hybrid && accept(sources.WorkModeHybrid)) ||
		(unknown && (accept(sources.WorkModeOnsite) || accept(sources.WorkModeHybrid) || accept(sources.WorkModeRemote))) {
		if len(places) == 0 || !regional || matchAny(places) {
			return true
		}
	}
	if remote && accept(sources.WorkModeRemote) {
		if len(remoteFrom) == 0 || len(locs) == 0 || allBareRemote(locs) || matchAny(remoteFrom) {
			return true
		}
	}
	return false
}

func hasMode(ms []sources.WorkMode, m sources.WorkMode) bool {
	for _, x := range ms {
		if x == m {
			return true
		}
	}
	return false
}

func nonBlank(ss []string) []string {
	var out []string
	for _, s := range ss {
		if strings.TrimFunc(s, isSep) != "" {
			out = append(out, s)
		}
	}
	return out
}

func remoteish(loc string) bool {
	return ContainsWord(loc, "remote") || ContainsWord(loc, "anywhere") || ContainsWord(loc, "worldwide")
}

// remoteFiller are the words a remote location may have without naming a
// region.
var remoteFiller = map[string]bool{"remote": true, "anywhere": true, "worldwide": true, "global": true, "fully": true, "work": true, "from": true}

// allBareRemote reports whether every location is remote words only.
func allBareRemote(locs []string) bool {
	for _, l := range locs {
		if !remoteish(l) {
			return false
		}
		for _, tok := range strings.FieldsFunc(l, func(r rune) bool { return !isWordRune(r) }) {
			if !remoteFiller[strings.ToLower(tok)] && strings.IndexFunc(tok, unicode.IsLetter) >= 0 {
				return false
			}
		}
	}
	return true
}

// placeMatches reports whether place matches any location; canon holds the
// locations through the alias table.
func placeMatches(locs, canon []string, place string) bool {
	place = strings.TrimFunc(place, isSep)
	if up := strings.ToUpper(place); usStates[up] {
		for _, l := range locs {
			if s, _ := findWord(l, 0, up, false); s >= 0 {
				return true
			}
		}
		return false
	}
	place = canonPlace(place)
	for _, l := range canon {
		if ContainsWord(l, place) {
			return true
		}
	}
	return false
}

type placeAlias struct{ from, to string }

// placeAliases rewrite country names to one form, longest first so "United
// States of America" is rewritten before "United States".
var placeAliases = func() []placeAlias {
	groups := map[string][]string{
		"US":  {"United States of America", "United States", "U.S.A.", "U.S.A", "USA", "U.S.", "U.S"},
		"UK":  {"United Kingdom", "Great Britain", "U.K.", "U.K", "GB"},
		"UAE": {"United Arab Emirates", "U.A.E.", "U.A.E"},
	}
	var out []placeAlias
	for to, froms := range groups {
		for _, f := range froms {
			out = append(out, placeAlias{f, to})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i].from) != len(out[j].from) {
			return len(out[i].from) > len(out[j].from)
		}
		return out[i].from < out[j].from
	})
	return out
}()

// canonPlace rewrites every alias in s to its group's short form.
// Each alias is one pass over s that copies it once, however many times the
// alias appears.
func canonPlace(s string) string {
	for _, a := range placeAliases {
		start, end := findWord(s, 0, a.from, true)
		if start < 0 {
			continue
		}
		var b strings.Builder
		b.Grow(len(s))
		prev := 0
		for start >= 0 {
			b.WriteString(s[prev:start])
			b.WriteString(a.to)
			prev = end
			start, end = findWord(s, end, a.from, true)
		}
		b.WriteString(s[prev:])
		s = b.String()
	}
	return s
}

// usStates are the two-letter US state, district and territory codes.
var usStates = func() map[string]bool {
	m := map[string]bool{}
	for _, c := range strings.Fields(`AL AK AZ AR CA CO CT DE FL GA HI ID IL IN IA KS KY LA ME MD
		MA MI MN MS MO MT NE NV NH NJ NM NY NC ND OH OK OR PA RI SC SD TN TX UT VT VA WA WV WI WY
		DC PR GU VI AS MP`) {
		m[c] = true
	}
	return m
}()
