package rules

import (
	"math/rand"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/DingVersion3/zelverra/internal/sources"
)

// refItem is one symbol of the reference matcher: a rune, or a run of
// spaces and dashes covering runes[lo:hi].
type refItem struct {
	sep    bool
	r      rune
	lo, hi int
}

func refIsSep(r rune) bool  { return unicode.IsSpace(r) || unicode.Is(unicode.Pd, r) }
func refIsWord(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) }

func refItems(rs []rune) []refItem {
	var out []refItem
	for i, r := range rs {
		if refIsSep(r) {
			if len(out) > 0 && out[len(out)-1].sep {
				out[len(out)-1].hi = i + 1
				continue
			}
			out = append(out, refItem{sep: true, lo: i, hi: i + 1})
			continue
		}
		out = append(out, refItem{r: r, lo: i, hi: i + 1})
	}
	return out
}

// refContainsWord is a slow, obviously quadratic ContainsWord to check the
// fast one against.
func refContainsWord(text, phrase string) bool {
	pr := []rune(phrase)
	for len(pr) > 0 && refIsSep(pr[0]) {
		pr = pr[1:]
	}
	for len(pr) > 0 && refIsSep(pr[len(pr)-1]) {
		pr = pr[:len(pr)-1]
	}
	if len(pr) == 0 {
		return false
	}
	pi := refItems(pr)
	tr := []rune(text)
	ti := refItems(tr)
	for s := 0; s+len(pi) <= len(ti); s++ {
		ok := true
		for j, p := range pi {
			t := ti[s+j]
			if t.sep != p.sep || !t.sep && !strings.EqualFold(string(t.r), string(p.r)) {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		if lo := ti[s].lo; refIsWord(pr[0]) && lo > 0 && refIsWord(tr[lo-1]) {
			continue
		}
		if hi := ti[s+len(pi)-1].hi; refIsWord(pr[len(pr)-1]) && hi < len(tr) && refIsWord(tr[hi]) {
			continue
		}
		return true
	}
	return false
}

func FuzzContainsWord(f *testing.F) {
	for _, s := range [][2]string{
		{"Java developer", "java"}, {"JavaScript", "java"}, {"good", "go"}, {"C++ developer", "c++"},
		{"ASP.NET", ".net"}, {"Entry-Level", "entry level"}, {"co  -  op", "co-op"}, {"", ""},
		{"aaab aab", "aab"}, {"ΣΊΣΥΦΟΣ", "σίσυφος"}, {"K8s", "k8s"}, {"a\xffb", "\xff"},
		{"\xe2\x82 \xac", "€"}, {"ſtaff", "STAFF"}, {"café", "cafe"}, {"xͅ", "Ι"},
	} {
		f.Add(s[0], s[1])
	}
	f.Fuzz(func(t *testing.T, text, phrase string) {
		got := ContainsWord(text, phrase)
		if want := refContainsWord(text, phrase); got != want {
			t.Fatalf("ContainsWord(%q, %q) = %v, reference says %v", text, phrase, got, want)
		}
		if strings.TrimFunc(phrase, refIsSep) != "" && !ContainsWord(phrase, phrase) {
			t.Fatalf("ContainsWord(%q, itself) = false", phrase)
		}
		ut, up := strings.ToUpper(text), strings.ToUpper(phrase)
		if strings.EqualFold(ut, text) && strings.EqualFold(up, phrase) {
			if g := ContainsWord(ut, up); g != got {
				t.Fatalf("ContainsWord(%q, %q) = %v but upper case gives %v", text, phrase, got, g)
			}
		}
		if s, _ := findWord(text, 0, phrase, false); s >= 0 && !got {
			t.Fatalf("findWord(%q, %q) matched with case but ContainsWord did not", text, phrase)
		}
	})
}

func FuzzLevelOf(f *testing.F) {
	for _, s := range []string{"Senior Staff Engineer", "Software Engineer II, Payments", "IV Nurse",
		"Senior Software Engineer Intern", "Product Manager", "", "Engineer I", "Jr.", "Développeur Sr."} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, title string) {
		l, known := LevelOf(title)
		if known != (l != "") {
			t.Fatalf("LevelOf(%q) = %q, %v", title, l, known)
		}
		if known && !slices.Contains(Levels, l) {
			t.Fatalf("LevelOf(%q) = %q, not a level", title, l)
		}
	})
}

func fuzzModes(mask byte) []sources.WorkMode {
	var ms []sources.WorkMode
	for i, m := range []sources.WorkMode{sources.WorkModeOnsite, sources.WorkModeHybrid, sources.WorkModeRemote, "contract"} {
		if mask&(1<<i) != 0 {
			ms = append(ms, m)
		}
	}
	return ms
}

func FuzzFits(f *testing.F) {
	f.Add(byte(1), "Austin, TX", "Remote - US", byte(3), "TX", "USA")
	f.Add(byte(4), "Remote", "", byte(4), "Berlin", "UK")
	f.Add(byte(0), "", "", byte(2), "", "")
	f.Add(byte(8), "Berlin, Germany", "Worldwide", byte(7), "united states", "U.S.")
	f.Fuzz(func(t *testing.T, pmask byte, loc1, loc2 string, mmask byte, place, from string) {
		p := Posting{WorkModes: fuzzModes(pmask)}
		for _, l := range []string{loc1, loc2} {
			if l != "" {
				p.Locations = append(p.Locations, l)
			}
		}
		modes := fuzzModes(mmask)
		places, remoteFrom := []string{place}, []string{from}
		if !Fits(p, nil, nil, nil) {
			t.Fatalf("Fits(%+v) with no filters = false", p)
		}
		if !Fits(p, modes, places, remoteFrom) {
			return
		}
		if !Fits(p, modes, nil, remoteFrom) || !Fits(p, modes, places, nil) || !Fits(p, nil, places, remoteFrom) {
			t.Fatalf("Fits(%+v, %v, %q, %q) = true, but false with a filter removed", p, modes, places, remoteFrom)
		}
	})
}

// TestContainsWordRandom checks the fast matcher against the reference on
// many random strings from a small alphabet, which repeat often enough to
// exercise partial matches, case folding, dash runs and bad UTF-8.
func TestContainsWordRandom(t *testing.T) {
	alphabet := []string{"a", "A", "b", "s", "S", "ſ", "k", "K", "é", "É", " ", "-", "–", "+", ".", "\xff", "́", "1"}
	r := rand.New(rand.NewSource(7))
	gen := func(n int) string {
		var b strings.Builder
		for range r.Intn(n + 1) {
			b.WriteString(alphabet[r.Intn(len(alphabet))])
		}
		return b.String()
	}
	for range 200000 {
		text, phrase := gen(40), gen(12)
		if r.Intn(3) == 0 && len(text) > 0 {
			i, j := r.Intn(len(text)), r.Intn(len(text))
			phrase = text[min(i, j):max(i, j)]
		}
		if got, want := ContainsWord(text, phrase), refContainsWord(text, phrase); got != want {
			t.Fatalf("ContainsWord(%q, %q) = %v, reference says %v", text, phrase, got, want)
		}
	}
}
