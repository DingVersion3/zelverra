package rules

import (
	_ "embed"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// legalSuffixes are the words dropped from the end of a company name, as
// they read after punctuation is gone and single letters are joined
// ("L.L.C." becomes "llc", "S.A." becomes "sa").
var legalSuffixes = map[string]bool{
	"inc": true, "incorporated": true, "llc": true, "ltd": true, "limited": true,
	"corp": true, "corporation": true, "co": true, "company": true, "plc": true,
	"gmbh": true, "ag": true, "sa": true, "nv": true, "bv": true, "pty": true,
	"pte": true, "srl": true, "spa": true, "kk": true, "oy": true, "ab": true,
	"lp": true, "llp": true, "holdings": true, "se": true, "kgaa": true,
	"oyj": true, "asa": true, "sas": true, "sarl": true, "ltda": true, "pvt": true,
}

// foldRunes are letters with no accent to strip that still have a plain
// Latin spelling. Keys are lower case.
var foldRunes = map[rune]string{
	'ß': "ss", 'æ': "ae", 'œ': "oe", 'ø': "o", 'ł': "l", 'đ': "d",
	'ð': "d", 'þ': "th", 'ı': "i", 'ħ': "h", 'ŧ': "t",
}

// NormalizeCompany turns a company name into the form names are compared
// in, so "GitLab Inc.", "GitLab, Inc" and "gitlab" are the same company:
//
//   - lower case, accents folded ("Nestlé" is "nestle", "ß" is "ss");
//   - "&" reads "and"; apostrophes go ("Macy's" is "macys");
//   - any other character that is not a letter or digit splits words, and
//     runs of one-letter words join up ("U.S." is "us", "L.L.C." is "llc");
//   - a leading "the" goes, and legal suffixes ("Inc", "LLC", "GmbH", "& Co")
//     go from the end, one after another.
//
// Dropping words never empties the name: "The Company" is "company". A name
// with no letters or digits gives "". The result is a fixed point:
// normalizing it again changes nothing.
func NormalizeCompany(name string) string {
	ascii := true
	for i := 0; i < len(name); i++ {
		if name[i] >= utf8.RuneSelf {
			ascii = false
			break
		}
	}
	if !ascii {
		name = decompose(strings.ToValidUTF8(name, " "))
	}
	var b strings.Builder
	b.Grow(len(name) + 8)
	for _, r := range name {
		switch {
		case r == '&':
			b.WriteString(" and ")
		case r == '\'' || r == '’' || r == '‘' || r == 'ʼ' || r == '`':
			// apostrophes join: "Lowe's" is "lowes"
		case r >= utf8.RuneSelf && (unicode.Is(unicode.M, r) || unicode.Is(unicode.Cf, r)):
			// accents and invisible format characters go
		default:
			r = unicode.ToLower(r)
			if r >= utf8.RuneSelf {
				if f, ok := foldRunes[r]; ok {
					b.WriteString(f)
					continue
				}
			}
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				b.WriteRune(r)
			} else {
				b.WriteByte(' ')
			}
		}
	}
	words := joinSingles(strings.Fields(b.String()))
	for len(words) > 1 && words[0] == "the" {
		words = words[1:]
	}
	for len(words) > 1 && legalSuffixes[words[len(words)-1]] {
		words = words[:len(words)-1]
		if len(words) > 1 && words[len(words)-1] == "and" {
			words = words[:len(words)-1] // "& Co"
		}
	}
	return strings.Join(words, " ")
}

// decompose splits accents off their letters and turns compatibility forms
// (ligatures, full-width letters) into plain ones, with NFKD. A letter or
// digit whose decomposition holds no letter or digit (U+037A, a spacing
// mark, is a space and a combining mark) stays as it is, so a name made of
// such letters never normalizes to nothing.
func decompose(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 8)
	for _, r := range s {
		if r < utf8.RuneSelf {
			b.WriteRune(r)
			continue
		}
		d := norm.NFKD.String(string(r))
		if !holdsLetterOrDigit(d) && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			d = string(r)
		}
		b.WriteString(d)
	}
	return b.String()
}

func holdsLetterOrDigit(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

// joinSingles joins each run of two or more one-character words into one
// word, so "u s bank" becomes "us bank". It reuses words' backing array and
// takes time linear in the input, however long a run is.
func joinSingles(words []string) []string {
	out := words[:0]
	for i := 0; i < len(words); {
		j := i
		for j < len(words) && utf8.RuneCountInString(words[j]) == 1 {
			j++
		}
		if j-i < 2 {
			out = append(out, words[i])
			i++
			continue
		}
		out = append(out, strings.Join(words[i:j], ""))
		i = j
	}
	return out
}

//go:embed bigcompanies.txt
var bigCompaniesFile string

// bigList is the parsed big-company list.
type bigList struct {
	names map[string]bool // normalized names and aliases
	size  int             // companies (lines), not aliases
}

// loadBig parses the embedded list once. The list ships inside the binary
// and its test parses it too, so a broken list never reaches a build.
var loadBig = sync.OnceValue(func() bigList {
	l, err := parseBigList(bigCompaniesFile)
	if err != nil {
		panic(fmt.Errorf("embedded big-company list: %w", err))
	}
	return l
})

// parseBigList reads the big-company list format: one company per line,
// aliases on the same line separated by "|", "#" comments and blank lines
// allowed. Every name must normalize to something and appear only once.
func parseBigList(text string) (bigList, error) {
	l := bigList{names: map[string]bool{}}
	firstLine := map[string]int{}
	var errs []error
	for i, line := range strings.Split(text, "\n") {
		if c := strings.IndexByte(line, '#'); c >= 0 {
			line = line[:c]
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		for _, alias := range strings.Split(line, "|") {
			n := NormalizeCompany(alias)
			if n == "" {
				errs = append(errs, fmt.Errorf("line %d: empty name in %q", i+1, strings.TrimSpace(line)))
				continue
			}
			if prev, dup := firstLine[n]; dup {
				errs = append(errs, fmt.Errorf("line %d: %q is already on line %d", i+1, strings.TrimSpace(alias), prev))
				continue
			}
			firstLine[n] = i + 1
			l.names[n] = true
		}
		l.size++
	}
	if len(errs) > 0 {
		return bigList{}, errors.Join(errs...)
	}
	return l, nil
}

// IsBig reports whether a normalized company name is on the big-company
// list that ships with the app. The match is exact: "target" is big,
// "target logistics" is not.
func IsBig(norm string) bool { return loadBig().names[norm] }

// BigListSize is how many companies the big-company list holds.
func BigListSize() int { return loadBig().size }
