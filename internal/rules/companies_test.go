package rules

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func TestNormalizeCompany(t *testing.T) {
	cases := []struct{ in, want string }{
		// suffix variants
		{"GitLab Inc.", "gitlab"},
		{"GitLab, Inc", "gitlab"},
		{"gitlab", "gitlab"},
		{"GITLAB INCORPORATED", "gitlab"},
		{"Acme Widgets LLC", "acme widgets"},
		{"Acme Widgets, L.L.C.", "acme widgets"},
		{"Acme Widgets Ltd.", "acme widgets"},
		{"Acme Widgets Limited", "acme widgets"},
		{"Acme Widgets Corp.", "acme widgets"},
		{"Acme Widgets Corporation", "acme widgets"},
		{"Acme Widgets Co.", "acme widgets"},
		{"Acme Widgets Company", "acme widgets"},
		{"Acme Widgets & Co.", "acme widgets"},
		{"Acme Widgets plc", "acme widgets"},
		{"Acme Widgets GmbH", "acme widgets"},
		{"Acme Widgets AG", "acme widgets"},
		{"Acme Widgets S.A.", "acme widgets"},
		{"Acme Widgets N.V.", "acme widgets"},
		{"Acme Widgets B.V.", "acme widgets"},
		{"Acme Widgets Pty Ltd", "acme widgets"},
		{"Acme Widgets Pte. Ltd.", "acme widgets"},
		{"Acme Widgets S.r.l.", "acme widgets"},
		{"Acme Widgets S.p.A.", "acme widgets"},
		{"Acme Widgets K.K.", "acme widgets"},
		{"Acme Widgets Oy", "acme widgets"},
		{"Acme Widgets AB", "acme widgets"},
		{"Acme Widgets LP", "acme widgets"},
		{"Acme Widgets LLP", "acme widgets"},
		{"Acme Widgets Holdings, Inc.", "acme widgets"},
		{"Acme Widgets SE", "acme widgets"},
		{"Acme Widgets Holdings Co., Ltd.", "acme widgets"},
		// suffix words in the middle stay
		{"Inc Acme", "inc acme"},
		{"Acme Co Works", "acme co works"},
		// punctuation and spacing
		{"  Acme   -  Widgets!! ", "acme widgets"},
		{"Acme/Widgets", "acme widgets"},
		{"Acme\tWidgets\n", "acme widgets"},
		{"Zed's Diner", "zeds diner"},
		{"Zed’s Diner", "zeds diner"},
		{"U.S. Gizmo", "us gizmo"},
		{"US Gizmo", "us gizmo"},
		{"Q.R.S. Labs", "qrs labs"},
		{"7-Eleven", "7 eleven"},
		{"3M Company", "3m"},
		// ampersand
		{"Fern & Fig", "fern and fig"},
		{"Fern and Fig", "fern and fig"},
		{"AT&T", "at and t"},
		// accents and non-ASCII
		{"Nestlé", "nestle"},
		{"NESTLÉ S.A.", "nestle"},
		{"Café Émile", "cafe emile"},
		{"Straße Werke GmbH", "strasse werke"},
		{"Ørsted", "orsted"},
		{"Łódź Tools", "lodz tools"},
		{"ﬁne Foods", "fine foods"},
		{"ＡＢＣ Ｔｏｏｌｓ", "abc tools"},
		{"Ελληνική Εταιρεία", "ελληνικη εταιρεια"},
		{"株式会社 テスト", "株式会社 テスト"},
		{"Zero\u200bWidth", "zerowidth"},
		{"Bad\xffByte Café", "bad byte cafe"},
		// leading "the"
		{"The Acme Group", "acme group"},
		{"the the Acme", "acme"},
		{"Theory Works", "theory works"},
		// never empty
		{"The Company", "company"},
		{"Inc.", "inc"},
		{"The", "the"},
		{"Co. Ltd.", "co"},
		{"& Co.", "and"},
		{"The Inc", "inc"},
		// no letters or digits
		{"...", ""},
		{"", ""},
		{"  &  ", "and"},
		{"!@#$%", ""},
	}
	for _, c := range cases {
		if got := NormalizeCompany(c.in); got != c.want {
			t.Errorf("NormalizeCompany(%q) = %q, want %q", c.in, got, c.want)
		}
		if got := NormalizeCompany(c.want); got != c.want {
			t.Errorf("NormalizeCompany(%q) is not a fixed point: got %q", c.want, got)
		}
	}
}

// TestNormalizeCompanyEveryRune checks the output rules and idempotence for
// every single code point, alone and between words.
func TestNormalizeCompanyEveryRune(t *testing.T) {
	if testing.Short() {
		t.Skip("walks every code point")
	}
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if r >= 0xd800 && r <= 0xdfff {
			continue
		}
		for _, in := range []string{string(r), "a" + string(r) + "b inc"} {
			if msg := checkNormalized(in); msg != "" {
				t.Fatalf("rune %U: %s", r, msg)
			}
		}
	}
}

func TestIsBig(t *testing.T) {
	big := []string{
		"Walmart", "Walmart Inc.", "WALMART", "Wal-Mart Stores, Inc.",
		"Amazon", "Amazon.com, Inc.", "Apple Inc.", "Apple",
		"Google LLC", "Google", "Alphabet Inc.", "Meta Platforms, Inc.", "Facebook",
		"UnitedHealth Group", "CVS Health", "CVS", "The Kroger Co.", "Costco Wholesale",
		"Johnson & Johnson", "Johnson and Johnson", "AT&T Inc.", "The Home Depot",
		"Procter & Gamble Co.", "P&G", "J.P. Morgan", "JPMorgan Chase & Co.",
		"Deere & Company", "Target Corporation", "IBM", "United Parcel Service", "UPS",
		"PNC Financial Services", "Truist Financial", "Nordstrom", // by employees
		"Southern Company", "US Foods", "PG&E", // added by hand
		"Century 21", "Coldwell Banker", // Anywhere Real Estate's brands
	}
	for _, name := range big {
		if !IsBig(NormalizeCompany(name)) {
			t.Errorf("IsBig(%q) = false, want true (normalized %q)", name, NormalizeCompany(name))
		}
	}
	notBig := []string{
		"Metal Works LLC", "Target Logistics", "Amazonia Cafe", "Apple Valley Dental",
		"Googleplex Cleaning", "Walmartian", "Acme Widgets", "", "inc",
	}
	for _, name := range notBig {
		if IsBig(NormalizeCompany(name)) {
			t.Errorf("IsBig(%q) = true, want false", name)
		}
	}
	if IsBig("Walmart") {
		t.Error("IsBig takes a normalized name; an unnormalized one should not match")
	}
}

func TestBigListIntegrity(t *testing.T) {
	l, err := parseCompanyList(bigCompaniesFile)
	if err != nil {
		t.Fatalf("parse embedded list: %v", err)
	}
	// Wikidata gives about 400 US businesses over the list's floors (US$5
	// billion revenue, or 20,000 employees); a refresh that falls far short
	// of that means the query or the data broke.
	if l.size < 300 || l.size > 500 {
		t.Errorf("list has %d companies, want 300 to 500", l.size)
	}
	if BigListSize() != l.size {
		t.Errorf("BigListSize() = %d, want %d", BigListSize(), l.size)
	}
	if len(l.names) < l.size {
		t.Errorf("%d names for %d companies", len(l.names), l.size)
	}
	for n := range l.names {
		if NormalizeCompany(n) != n {
			t.Errorf("list name %q is not normalized", n)
		}
	}
}

func TestParseBigList(t *testing.T) {
	good := "# comment\n\nAcme Widgets | Acme\r\nZed Tools # trailing comment\n"
	l, err := parseCompanyList(good)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if l.size != 2 || !l.names["acme widgets"] || !l.names["acme"] || !l.names["zed tools"] {
		t.Errorf("parse = %+v, want 2 companies with acme widgets, acme, zed tools", l)
	}
	bad := map[string]string{
		"empty alias":          "Acme Widgets | \n",
		"punctuation only":     "...\n",
		"duplicate on two":     "Acme Widgets\nAcme Widgets, Inc.\n",
		"duplicate on one":     "Acme | Acme Inc\n",
		"alias of another one": "Acme Widgets | Acme\nAcme Corp\n",
	}
	for name, text := range bad {
		if _, err := parseCompanyList(text); err == nil {
			t.Errorf("%s: parse succeeded, want an error", name)
		}
	}
}

// checkNormalized returns what is wrong with NormalizeCompany(in), or "".
func checkNormalized(in string) string {
	out := NormalizeCompany(in)
	if again := NormalizeCompany(out); again != out {
		return "not idempotent: " + quote(in) + " -> " + quote(out) + " -> " + quote(again)
	}
	if !utf8.ValidString(out) {
		return "invalid UTF-8 from " + quote(in)
	}
	if strings.HasPrefix(out, " ") || strings.HasSuffix(out, " ") || strings.Contains(out, "  ") {
		return "bad spacing in " + quote(out)
	}
	for _, r := range out {
		if r != ' ' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return "rune " + quote(string(r)) + " in " + quote(out)
		}
	}
	return ""
}

func quote(s string) string { return "\"" + s + "\"" }

func FuzzNormalizeCompany(f *testing.F) {
	for _, s := range []string{
		"GitLab, Inc.", "The Company", "...", "Nestlé S.A.", "AT&T", "U.S. Bank",
		"the the x & co", "Straße", "ﬁ", "株式会社", "a b c d", "\xff\xfe", "Ǆ İ ẞ",
		"00000000000\xf4ċ", // invalid UTF-8 once stopped NFKD folding what followed
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		if msg := checkNormalized(in); msg != "" {
			t.Error(msg)
		}
	})
}

func BenchmarkNormalizeCompany(b *testing.B) {
	for i := 0; i < b.N; i++ {
		NormalizeCompany("Acme Widgets Holdings, Inc.")
		NormalizeCompany("Nestlé S.A.")
	}
}

func TestNonprofitList(t *testing.T) {
	l, err := parseCompanyList(nonprofitsFile)
	if err != nil {
		t.Fatalf("parse embedded nonprofit list: %v", err)
	}
	// Wikidata gives about 60 US nonprofits over the list's floors (US$5
	// billion revenue or 20,000 employees); a refresh far outside this range
	// means the query or the data broke.
	if l.size < 40 || l.size > 300 {
		t.Errorf("list has %d employers, want 40 to 300", l.size)
	}
	if NonprofitListSize() != l.size {
		t.Errorf("NonprofitListSize() = %d, want %d", NonprofitListSize(), l.size)
	}
	for n := range l.names {
		if NormalizeCompany(n) != n {
			t.Errorf("list name %q is not normalized", n)
		}
	}
	// A name on both lists would make its tier depend on check order.
	big := loadBig()
	for n := range l.names {
		if big.names[n] {
			t.Errorf("%q is on both the big-company and the nonprofit list", n)
		}
	}
}

func TestIsNonprofit(t *testing.T) {
	for _, name := range []string{
		"Kaiser Permanente", "Kaiser Foundation Health Plan, Inc.", "Ascension",
		"CommonSpirit Health", "Dignity Health", "Mayo Clinic", "Catholic Charities USA",
		"Providence", "Providence St. Joseph Health", "Baylor Scott & White Health",
		"World Vision United States", "Cleveland Clinic", "Mass General Brigham",
		"Trinity Health", "Northwell Health", "AdventHealth", "Mount Sinai Health System",
		"Atrium Health", "Advocate Health", "Sutter Health", "Stanford Health Care",
	} {
		n := NormalizeCompany(name)
		if !IsNonprofit(n) || IsBig(n) {
			t.Errorf("%q: IsNonprofit = %v, IsBig = %v; want a nonprofit, not big", name, IsNonprofit(n), IsBig(n))
		}
	}
	for _, name := range []string{"Walmart", "OpenAI"} {
		n := NormalizeCompany(name)
		if IsNonprofit(n) || !IsBig(n) {
			t.Errorf("%q: IsNonprofit = %v, IsBig = %v; want big, not a nonprofit", name, IsNonprofit(n), IsBig(n))
		}
	}
	for _, name := range []string{
		"World Vision International", "Gates Foundation Trust", "Harvard University",
		"Veterans Health Administration", "Catholic Charities of Acme County",
		"Stanford Health Care 227", // a tax filer's name, left out
	} {
		if IsNonprofit(NormalizeCompany(name)) {
			t.Errorf("IsNonprofit(%q) = true, want false", name)
		}
	}
}

func TestNonprofitTier(t *testing.T) {
	on := Companies{Tier1: map[string]bool{}, Blocked: map[string]bool{}, BigOn: true, NonprofitOn: true, SmallOn: true}
	p := Posting{Company: "Mayo Clinic", Title: "Nurse"}
	if v := Evaluate(p, Set{Companies: on}); v.Tier != TierNonprofit || !v.Pass() {
		t.Errorf("switched on: %+v", v)
	}
	off := on
	off.NonprofitOn = false
	if v := Evaluate(p, Set{Companies: off}); v.Code != CodeTierNonprofit {
		t.Errorf("switched off: %+v", v)
	}
	off.Tier1 = map[string]bool{NormalizeCompany("Mayo Clinic"): true}
	if v := Evaluate(p, Set{Companies: off}); v.Tier != TierOne || !v.Pass() {
		t.Errorf("Tier 1 passes with nonprofits off: %+v", v)
	}
}
