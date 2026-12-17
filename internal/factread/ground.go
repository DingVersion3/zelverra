package factread

import (
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

// ground is the documents' text as the model saw it, made comparable, for
// checking that identity facts were copied rather than invented.
type ground struct {
	text   string          // norm of every document sent
	emails map[string]bool // every email address in it, lower case
	phones []phoneNumber   // digits of every phone-like run of characters
}

var (
	// emailIn finds email addresses in normalised (lower-case) text.
	emailIn = regexp.MustCompile(`[\p{L}\p{N}._%+\-]+@[\p{L}\p{N}\-]+(?:\.[\p{L}\p{N}\-]+)+`)
	// emailShape is what a whole email value must look like.
	emailShape = regexp.MustCompile(`^[\p{L}\p{N}._%+\-]+@[\p{L}\p{N}\-]+(?:\.[\p{L}\p{N}\-]+)+$`)
	// phoneRun is digits with the separators phone numbers are written with.
	phoneRun = regexp.MustCompile(`\+?[0-9][0-9 ().\-/+]*`)
	// rangeDash is a dash of any kind with space on both sides.
	rangeDash = regexp.MustCompile(`\s[-\x{2010}-\x{2015}\x{2212}]\s`)
	// scheme spots a URL scheme such as javascript: or mailto:, but not a
	// host and port such as example.com:8080.
	scheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.\-]*:(?:[^0-9]|$)`)
)

func newGround(docs []Doc) ground {
	parts, _ := prepare(docs)
	texts := make([]string, len(parts))
	for i, p := range parts {
		texts[i] = p.text
	}
	g := ground{text: norm(strings.Join(texts, "\n")), emails: map[string]bool{}}
	for _, e := range emailIn.FindAllString(g.text, -1) {
		g.emails[strings.TrimRight(e, ".-")] = true
	}
	// Phone runs are found line by line in the text as written, and a dash
	// with spaces round it ("2017 - 2019") ends a run, so figures on
	// neighbouring lines or a date range never join into a number.
	for _, line := range strings.Split(strings.Join(texts, "\n"), "\n") {
		for _, piece := range rangeDash.Split(line, -1) {
			for _, run := range phoneRun.FindAllString(piece, -1) {
				if d := digits(run); len(d) >= minPhoneDigits {
					g.phones = append(g.phones, phoneNumber{digits: d, plus: strings.HasPrefix(strings.TrimSpace(run), "+")})
				}
			}
		}
	}
	return g
}

// name keeps a full name only if the documents have it as whole words,
// ignoring case and spacing.
func (g ground) name(s string) string {
	s = clean(s, maxName+1)
	if s == "" || runeLen(s) > maxName {
		return ""
	}
	isWord := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Mn, r) }
	if !g.has(norm(s), isWord, isWord) {
		return ""
	}
	return s
}

// email keeps an email address only if the documents have exactly it,
// ignoring case.
func (g ground) email(s string) string {
	s = clean(s, maxEmail+1)
	if len(s) >= 7 && strings.EqualFold(s[:7], "mailto:") {
		s = s[7:]
	}
	if s == "" || runeLen(s) > maxEmail || !emailShape.MatchString(s) {
		return ""
	}
	// Only ASCII letters change case here: Unicode case folding would let
	// a look-alike (the Kelvin sign for "k") match the real address.
	if !g.emails[asciiLower(s)] {
		return ""
	}
	return s
}

// phone keeps a phone number only if its digits are in a phone-like run of
// the documents, however it is punctuated: "555.010.0142" matches
// "(555) 010-0142".
func (g ground) phone(s string) string {
	s = clean(s, maxPhone+1)
	if s == "" || runeLen(s) > maxPhone {
		return ""
	}
	for _, r := range norm(s) { // dashes of every kind are one
		if !(r >= '0' && r <= '9') && !strings.ContainsRune(" +-.()/ext", r) {
			return "" // letters other than an extension's
		}
	}
	// An extension is not checked: compare the number before it.
	num := s
	if i := extMark.FindStringIndex(strings.ToLower(s)); i != nil {
		num = s[:i[0]]
	}
	d := digits(num)
	if len(d) < minPhoneDigits || len(d) > maxPhoneDigits {
		return ""
	}
	plus := strings.HasPrefix(strings.TrimSpace(num), "+")
	for _, run := range g.phones {
		if samePhone(d, plus, run) {
			return s
		}
	}
	return ""
}

// phoneNumber is a phone-like run of the documents: its digits, and
// whether it starts with + (so it begins with a country code).
type phoneNumber struct {
	digits string
	plus   bool
}

var extMark = regexp.MustCompile(`\s*(?:ext\.?|x|#)\s*[0-9]+\s*$`)

// samePhone reports whether a reply's number is the documents' whole
// number. Only a country code (one to three digits after a +) may be added
// or left out; any other difference, such as a cut-off area code, fails.
func samePhone(d string, plus bool, run phoneNumber) bool {
	if d == run.digits {
		return true
	}
	if plus && len(d) > len(run.digits) && len(d)-len(run.digits) <= 3 && strings.HasSuffix(d, run.digits) {
		return true
	}
	if run.plus && len(run.digits) > len(d) && len(run.digits)-len(d) <= 3 && strings.HasSuffix(run.digits, d) {
		return true
	}
	return false
}

// asciiLower lower-cases ASCII letters only.
func asciiLower(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, s)
}

// url keeps a link only if it is http or https (https:// is added to a
// bare domain) and the documents have it, ignoring case, the scheme, a
// leading www. and a trailing slash. A cut-short link does not match.
func (g ground) url(s string) string {
	s = clean(s, maxURL+1)
	if s == "" || strings.Contains(s, " ") {
		return ""
	}
	lower := strings.ToLower(s)
	switch {
	case strings.HasPrefix(lower, "https://"), strings.HasPrefix(lower, "http://"):
	case strings.Contains(s, "://"), scheme.MatchString(s), strings.HasPrefix(s, "/"):
		return "" // another scheme (javascript:, file:, mailto:, data:) or a path
	default:
		s = "https://" + s
	}
	if runeLen(s) > maxURL {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil ||
		!strings.Contains(strings.Trim(u.Hostname(), "."), ".") {
		return ""
	}
	needle := norm(s)
	needle = needle[strings.Index(needle, "://")+3:]
	needle = strings.TrimPrefix(needle, "www.")
	needle = strings.TrimRight(needle, "/")
	if needle == "" {
		return ""
	}
	inner := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("-_@%+~=&", r)
	}
	if !g.has(needle, inner, inner) {
		return ""
	}
	return s
}

// has reports whether needle is in the text with no inBefore character
// right before it and no inAfter character right after it, so a value cut
// short does not match. A full stop or comma right after counts as the end
// of a sentence unless a word character follows it.
func (g ground) has(needle string, inBefore, inAfter func(rune) bool) bool {
	if needle == "" {
		return false
	}
	for from := 0; from <= len(g.text); {
		i := strings.Index(g.text[from:], needle)
		if i < 0 {
			return false
		}
		i += from
		j := i + len(needle)
		before, after := lastRune(g.text[:i]), []rune(firstRunes(g.text[j:], 2))
		ok := before < 0 || !inBefore(before)
		if ok && len(after) > 0 {
			next := after[0]
			if (next == '.' || next == ',') && (len(after) == 1 || !inAfter(after[1])) {
				next = ' '
			}
			ok = !inAfter(next) && next != '.'
		}
		if ok {
			return true
		}
		from = i + 1
	}
	return false
}

func lastRune(s string) rune {
	r := []rune(s[max(0, len(s)-4):])
	if len(r) == 0 {
		return -1
	}
	return r[len(r)-1]
}

func firstRunes(s string, n int) string {
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}

// digits keeps only the ASCII digits of s.
func digits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// norm makes text comparable: no invisible characters, lower case, one
// kind of quote, dash and space.
func norm(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if invisible(r) || r == '‍' {
			return -1
		}
		return r
	}, s)
	s = normReplacer.Replace(strings.ToLower(s))
	return strings.Join(strings.Fields(s), " ")
}

var normReplacer = strings.NewReplacer(
	"‘", "'", "’", "'", "‚", "'", "‛", "'", "′", "'", "`", "'",
	"“", `"`, "”", `"`, "„", `"`, "‟", `"`, "″", `"`, "«", `"`, "»", `"`,
	"‐", "-", "‑", "-", "‒", "-", "–", "-", "—", "-", "−", "-",
)
