package sources

import (
	"bytes"
	"encoding/json"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// Fuzz targets for the parsers that read untrusted board, feed and link
// input. Every seed is made up. Run one with, for example:
//
//	go test -run='^$' -fuzz='^FuzzHTMLToText$' -fuzztime=30s ./internal/sources/

func FuzzHTMLToText(f *testing.F) {
	for _, s := range []string{
		"",
		"plain text",
		"<p>Wrangle robots.</p><ul><li>Two years of wrangling</li><li>Patience</li></ul>",
		"<div>a<br>b<br/>c</div><h1>T</h1><table><tr><td>x</td></tr></table>",
		"<script>alert(1)</script>visible",
		"<SCRIPT type=text/javascript>document.cookie</SCRIPT>",
		"<style>body{display:none}</style><p>shown</p>",
		"<script><!--<script>x</script>--></script>after",
		"<scr<script>ipt>alert(1)</script>",
		"<<b>script>alert(1)<<b>/script>",
		"<img src=x onerror=alert(1)>",
		"<a href=\"javascript:alert(1)\">click</a>",
		"&lt;script&gt;alert(1)&lt;/script&gt;",
		"&amp;&nbsp;&#x3c;&#60;&NotNestedGreaterGreater;",
		"<!-- <script>hidden</script> -->text",
		"<![CDATA[<b>x</b>]]>",
		"<textarea><b>raw</b></textarea>",
		"<title><i>t</i></title>",
		"<noscript><img src=x></noscript>",
		"<plaintext><p>rest</p>",
		"<li><li><li>",
		"a\x00b<p\x00>c",
		"\xff\xfe<p>bad utf8\xc3</p>",
		strings.Repeat("<li>", 200),
		strings.Repeat("<div>", 300) + "deep" + strings.Repeat("</div>", 300),
	} {
		f.Add(s, "alert(document.cookie)")
	}
	f.Fuzz(func(t *testing.T, s, hidden string) {
		out := HTMLToText(s)

		// Output is never much longer than the input: block tags become at
		// most "\n- " and entities shrink or stay about the same size.
		if len(out) > 3*len(s)+8 {
			t.Fatalf("output grew from %d to %d bytes", len(s), len(out))
		}
		if utf8.ValidString(s) && !utf8.ValidString(out) {
			t.Fatalf("valid UTF-8 input gave invalid output %q", out)
		}
		if out != strings.TrimSpace(out) {
			t.Fatalf("output is not trimmed: %q", out)
		}
		if strings.Contains(out, "\n\n\n") {
			t.Fatalf("output has more than one blank line in a row: %q", out)
		}
		if HTMLToText(s) != out {
			t.Fatal("HTMLToText is not deterministic")
		}

		// Whatever sits in a <script> or <style> element never reaches the
		// output: a document that starts with one reads the same as if the
		// element were empty. hidden must not end the element early; "<!--"
		// switches the tokenizer to the escaped script states, where
		// "</script>" can be text.
		lh := strings.ToLower(hidden)
		if !strings.Contains(lh, "</script") && !strings.Contains(lh, "</style") && !strings.Contains(lh, "<!--") {
			for _, tag := range []string{"script", "style", "SCRIPT", "Style"} {
				open, end := "<"+tag+">", "</"+tag+">"
				got, want := HTMLToText(open+hidden+end+s), HTMLToText(open+end+s)
				if got != want {
					t.Fatalf("<%s> content leaked into the output:\n got %q\nwant %q", tag, got, want)
				}
			}
		}

		// The other skipTags elements drop their content too. The raw-text
		// ones end only at their own end tag; the others at a matching end
		// tag with nothing nested, so hidden is plain text for them.
		for _, tag := range []string{"title", "noscript", "iframe", "noembed", "noframes", "textarea", "xmp", "NoScript"} {
			if strings.Contains(lh, "</"+strings.ToLower(tag)) {
				continue
			}
			open, end := "<"+tag+">", "</"+tag+">"
			got, want := HTMLToText(open+hidden+end+s), HTMLToText(open+end+s)
			if got != want {
				t.Fatalf("<%s> content leaked into the output:\n got %q\nwant %q", tag, got, want)
			}
		}
		if !strings.Contains(hidden, "<") {
			for _, tag := range []string{"template", "object", "svg", "math", "SVG"} {
				open, end := "<"+tag+">", "</"+tag+">"
				got, want := HTMLToText(open+hidden+end+s), HTMLToText(open+end+s)
				if got != want {
					t.Fatalf("<%s> content leaked into the output:\n got %q\nwant %q", tag, got, want)
				}
			}
		}
		// <plaintext> has no end tag: nothing after it is text.
		if got := HTMLToText("<p>shown</p><plaintext>" + hidden + s); got != "shown" {
			t.Fatalf("text after <plaintext> leaked into the output: %q", got)
		}

		// There is deliberately no "no markup in the output" check: the
		// output is plain text, never rendered as HTML, where "<" is an
		// ordinary character. Entities ("&lt;b&gt;") and text joined around a
		// dropped tag ("<<b>script>" gives "<script>") legitimately spell
		// tags in it.
	})
}

func FuzzParseFeed(f *testing.F) {
	for _, s := range []string{
		``,
		`{}`,
		`{"title":"Springfield Jobs: openings","items":[{"id":"a1","url":"https://example.com/a1","title":"Acme: Night Stocker","content_html":"<p>Stock</p>","date_published":"2026-12-01T09:00:00Z","authors":[{"name":"Acme"}]}]}`,
		`{"items":[{"id":42,"title":"t"},{"id":null,"title":"u"},{"title":"v","url":"https://example.com/v"}]}`,
		`{"items":[{"id":1.5e3,"title":"t"},{"id":true},{"id":{"k":1}},{"id":[1,2]}]}`,
		`{"items":[{"id":12345678901234567,"title":"a"},{"id":12345678901234568,"title":"b"}]}`,
		`{"items":[{"ID":"upper"},{"Id":"mixed","id":"lower"}]}`,
		`{"items":"not a list"}`,
		`<?xml version="1.0"?><rss version="2.0"><channel><title> Springfield Jobs </title><item><title>Night Stocker</title><link> https://example.com/1 </link><guid> g1 </guid><description>&lt;p&gt;Stock&lt;/p&gt;</description><pubDate>Mon, 01 Dec 2026 09:00:00 +0000</pubDate></item></channel></rss>`,
		`<rss xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:content="http://purl.org/rss/1.0/modules/content/"><channel><item><dc:creator>Acme</dc:creator><content:encoded><![CDATA[<b>x</b>]]></content:encoded></item></channel></rss>`,
		`<feed xmlns="http://www.w3.org/2005/Atom"><title>Acme</title><entry><id>urn:1</id><title>Clerk</title><link rel="self" href="https://example.com/self"/><link href="https://example.com/1"/><content type="html">&lt;p&gt;x&lt;/p&gt;</content><updated>2026-12-01T09:00:00Z</updated></entry></feed>`,
		`<html><body>not a feed</body></html>`,
		`<!DOCTYPE rss [<!ENTITY a "aaaaaaaaaa"><!ENTITY b "&a;&a;&a;&a;">]><rss><channel><item><title>&b;</title></item></channel></rss>`,
		`<rss><channel><item><guid>` + strings.Repeat("x", 1000) + `</guid></item></channel></rss>`,
		"\xef\xbb\xbf<rss><channel></channel></rss>",
		strings.Repeat("<a>", 500),
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		items, title, err := parseFeed(body)
		if err != nil {
			if len(items) != 0 || title != "" {
				t.Fatalf("error %v came with %d items and title %q", err, len(items), title)
			}
			return
		}
		trimmed := bytes.TrimSpace(body)
		if len(trimmed) > 0 && trimmed[0] == '{' {
			checkJSONFeedIDs(t, trimmed, items)
			return
		}
		// XML feeds: ids, links and the feed title are trimmed, and an item
		// only has an id when the feed sent an element for it.
		if title != strings.TrimSpace(title) {
			t.Fatalf("feed title not trimmed: %q", title)
		}
		idTag := "guid"
		if !bytes.Contains(trimmed, []byte("rss")) {
			idTag = "id"
		}
		for i, it := range items {
			if it.id != strings.TrimSpace(it.id) {
				t.Fatalf("item %d id not trimmed: %q", i, it.id)
			}
			if it.id != "" && !bytes.Contains(trimmed, []byte(idTag)) {
				t.Fatalf("item %d has id %q but the feed has no <%s>", i, it.id, idTag)
			}
		}
	})
}

// checkJSONFeedIDs compares each item's id with the raw JSON value the feed
// sent, decoded with the same field matching as parseJSONFeed.
func checkJSONFeedIDs(t *testing.T, body []byte, items []feedItem) {
	t.Helper()
	var raw struct {
		Items []struct {
			ID json.RawMessage `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatalf("parseFeed accepted JSON the raw decode rejects: %v", err)
	}
	if len(raw.Items) != len(items) {
		t.Fatalf("parseFeed returned %d items for %d in the feed", len(items), len(raw.Items))
	}
	for i, it := range items {
		v := bytes.TrimSpace(raw.Items[i].ID)
		switch {
		case len(v) == 0 || string(v) == "null":
			if it.id != "" {
				t.Fatalf("item %d has id %q but the feed sent none", i, it.id)
			}
		case v[0] == '"':
			var s string
			if err := json.Unmarshal(v, &s); err != nil {
				t.Fatal(err)
			}
			if it.id != strings.TrimSpace(s) {
				t.Fatalf("item %d id %q, feed sent %q", i, it.id, s)
			}
		case v[0] == '-' || (v[0] >= '0' && v[0] <= '9'):
			if it.id != string(v) {
				t.Fatalf("item %d numeric id %s became %q", i, v, it.id)
			}
		default:
			// Objects, arrays and bools are no id.
			if it.id != "" {
				t.Fatalf("item %d has id %q made up from the JSON value %s", i, it.id, v)
			}
		}
	}
}

var boardHosts = map[string]Kind{
	"boards.greenhouse.io":        KindGreenhouse,
	"job-boards.greenhouse.io":    KindGreenhouse,
	"job-boards.eu.greenhouse.io": KindGreenhouse,
	"jobs.lever.co":               KindLever,
	"jobs.smartrecruiters.com":    KindSmartRecruiters,
	"jobs.ashbyhq.com":            KindAshby,
}

func FuzzLinks(f *testing.F) {
	for _, s := range []string{
		"https://job-boards.greenhouse.io/acmerobotics/jobs/101",
		"https://boards.greenhouse.io/acme/jobs/1?gh_src=x#frag",
		"https://jobs.lever.co/acme/0b5c7e3a-1111-2222-3333-444455556666/apply",
		"https://jobs.smartrecruiters.com/AcmeRobotics/7440000000001-night-stocker",
		"https://jobs.ashbyhq.com/acme/9f0e/application",
		"http://WWW.Jobs.Lever.Co:8080/acme/1",
		"https://jobs.lever.co.example.com/acme/1",
		"https://example.com@jobs.lever.co/acme/1",
		"https://jobs.lever.co@example.com/acme/1",
		"https://example.com/jobs.lever.co/acme/1",
		"javascript://jobs.lever.co/%0aalert(1)",
		"file:///etc/passwd",
		"data:text/html,<script>alert(1)</script>",
		"//jobs.lever.co/acme/1",
		"jobs.lever.co/acme/1",
		"https://jobs.lever.co/%2e%2e/%2e%2e",
		"https://jobs.lever.co/acme/%2E%2E/apply",
		"https://jobs.lever.co/./1",
		"https://jobs.ashbyhq.com/acme/..",
		"https://boards.greenhouse.io/%2e%2e/jobs/1",
		"https://boards.greenhouse.io/acme/jobs/%2e",
		"https://jobs.smartrecruiters.com/acme/..-clerk",
		"https://jobs.lever.co/a%2Fb/c%3Fd",
		"https://[::1]/acme/jobs/1",
		"  https://jobs.ashbyhq.com/acme/1  ",
		"HTTPS://JOBS.ASHBYHQ.COM/acme/1",
		"https://jobs.smartrecruiters.com/acme/-x",
		"",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		u, err := NormalizeLink(raw)
		if err == nil {
			if u.Scheme != "http" && u.Scheme != "https" {
				t.Fatalf("NormalizeLink accepted scheme %q in %q", u.Scheme, raw)
			}
			if u.Host == "" {
				t.Fatalf("NormalizeLink accepted %q with no host", raw)
			}
			if u.Fragment != "" || strings.Contains(u.String(), "#") {
				t.Fatalf("NormalizeLink kept the fragment of %q: %q", raw, u.String())
			}
			checkBoardLink(t, u)
		} else if u != nil {
			t.Fatalf("NormalizeLink returned %v with error %v", u, err)
		}
		// parseBoardLink is also safe on links NormalizeLink would refuse.
		if pu, perr := url.Parse(raw); perr == nil {
			checkBoardLink(t, pu)
		}
	})
}

func checkBoardLink(t *testing.T, u *url.URL) {
	t.Helper()
	bl, ok := parseBoardLink(u)
	if !ok {
		if bl != (boardLink{}) {
			t.Fatalf("parseBoardLink refused %q but returned %+v", u, bl)
		}
		return
	}
	host := strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
	want, known := boardHosts[host]
	if !known {
		t.Fatalf("parseBoardLink accepted host %q in %q", u.Hostname(), u)
	}
	if bl.kind != want {
		t.Fatalf("host %q read as %s, want %s", host, bl.kind, want)
	}
	if bl.board == "" || bl.job == "" {
		t.Fatalf("parseBoardLink returned an empty board or job for %q: %+v", u, bl)
	}
	if strings.Contains(bl.board, "/") || strings.Contains(bl.job, "/") {
		t.Fatalf("board or job of %q holds a slash: %+v", u, bl)
	}
	// "." and ".." survive url.PathEscape and would walk the API path.
	for _, seg := range []string{bl.board, bl.job} {
		if seg == "." || seg == ".." {
			t.Fatalf("board or job of %q is a dot segment: %+v", u, bl)
		}
	}
}

// amountRE is one well-formed amount: grouped whole number or two decimals.
var amountRE = regexp.MustCompile(`^-?(\d{1,3}(,\d{3})*|\d+\.\d{2})$`)

func FuzzFormatRange(f *testing.F) {
	f.Add("USD", 120000.0, 150000.0, "per-year-salary")
	f.Add("", 18.5, 0.0, "Per Hour")
	f.Add("gbp", 30000.0, 30000.0, "PA")
	f.Add("XYZ", 0.0, 0.0, "")
	f.Add("EUR", -922.0, -1.0, "month")
	f.Add("CAD", 1e20, 1e21, "annual")
	f.Add("AUD", math.Inf(1), math.NaN(), "PD")
	f.Add("<script>", 1.0, 2.0, "weekly")
	f.Add("USD", -5000.0, 1e15, "PA")
	f.Add("USD", 100e9, 100e9+1, "PA")
	f.Add("USD", 999999999999999.0, -0.001, "PA")
	f.Fuzz(func(t *testing.T, currency string, lo, hi float64, interval string) {
		out := formatRange(currency, lo, hi, interval)
		// Zero, negative, NaN, infinite and huge amounts are missing; with
		// both missing there is no salary text at all.
		if !usableAmount(lo) && !usableAmount(hi) {
			if out != "" {
				t.Fatalf("no usable amount in %v–%v, yet got %q", lo, hi, out)
			}
		} else {
			if !strings.HasSuffix(out, intervalSuffix(interval)) {
				t.Fatalf("%q lost its interval suffix", out)
			}
			for _, v := range []float64{lo, hi} {
				if usableAmount(v) && !strings.Contains(out, groupThousands(v)) {
					t.Fatalf("%q does not show the amount %v", out, v)
				}
			}
		}
		// Each finite amount up to maxAmount in size is well formed and
		// reads back as the number given; any other gives "".
		for _, v := range []float64{lo, hi} {
			text := groupThousands(v)
			if math.IsNaN(v) || math.Abs(v) > maxAmount {
				if text != "" {
					t.Fatalf("groupThousands(%v) = %q, want \"\"", v, text)
				}
				continue
			}
			if !amountRE.MatchString(text) {
				t.Fatalf("groupThousands(%v) = %q, not a well-formed amount", v, text)
			}
			back, err := strconv.ParseFloat(strings.ReplaceAll(text, ",", ""), 64)
			if err != nil || math.Abs(back-v) > 0.005+math.Abs(v)*1e-12 {
				t.Fatalf("groupThousands(%v) = %q, which reads back as %v", v, text, back)
			}
		}
	})
}

func FuzzParseTime(f *testing.F) {
	f.Add("2026-12-01T09:00:00-05:00", "2026-12-11T09:00:00Z", "Mon, 01 Dec 2026 09:00:00 +0000")
	f.Add("", "not a date", "Mon, 1 Dec 2026 09:00:00 EST")
	f.Add("9999-12-31T23:59:59.999999999+23:59", "0000-01-01T00:00:00Z", "  Tue, 02 Dec 2026 10:00:00 GMT  ")
	f.Add("2026-02-30T00:00:00Z", "2026-12-01T24:00:00Z", "2026-12-01T09:00:00Z")
	f.Fuzz(func(t *testing.T, a, b, rss string) {
		got := parseTimeAny(a, b)
		var want time.Time
		if ta, err := time.Parse(time.RFC3339, a); err == nil {
			want = ta
		} else if tb, err := time.Parse(time.RFC3339, b); err == nil {
			want = tb
		}
		if !got.Equal(want) {
			t.Fatalf("parseTimeAny(%q, %q) = %v, want %v", a, b, got, want)
		}
		if parseTimeAny() != (time.Time{}) {
			t.Fatal("parseTimeAny() is not zero")
		}
		pt := parseRSSTime(rss)
		if !pt.IsZero() && strings.TrimSpace(rss) == "" {
			t.Fatalf("parseRSSTime(%q) = %v from blank input", rss, pt)
		}
		if pt.Year() > 9999 || pt.Year() < 0 {
			t.Fatalf("parseRSSTime(%q) year %d out of range", rss, pt.Year())
		}
	})
}

func FuzzSplitLocations(f *testing.F) {
	for _, s := range []string{"", "Remote, US; Springfield, IL", "a|b;c", ";;|| ;", " Springfield, IL ", " ;　", "a\x00;b"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		parts := splitLocations(s)
		if len(parts) > strings.Count(s, ";")+strings.Count(s, "|")+1 {
			t.Fatalf("%d parts from %q", len(parts), s)
		}
		for _, p := range parts {
			if p == "" || p != strings.TrimSpace(p) {
				t.Fatalf("part %q of %q is blank or untrimmed", p, s)
			}
			if strings.ContainsAny(p, ";|") {
				t.Fatalf("part %q of %q still holds a separator", p, s)
			}
			if !strings.Contains(s, p) {
				t.Fatalf("part %q is not in %q", p, s)
			}
		}
	})
}

func FuzzInferWorkModes(f *testing.F) {
	for _, s := range []string{"", "Remote", "Hybrid - Springfield", "REMOTE or hybrid", "remoteremote", "Re­mote", "\xffremote"} {
		f.Add(s, "Springfield, IL")
	}
	f.Fuzz(func(t *testing.T, a, b string) {
		modes := inferWorkModes(a, b)
		seen := map[WorkMode]bool{}
		for _, m := range modes {
			if m != WorkModeRemote && m != WorkModeHybrid {
				t.Fatalf("inferWorkModes returned %q", m)
			}
			if seen[m] {
				t.Fatalf("inferWorkModes(%q, %q) repeats %q", a, b, m)
			}
			seen[m] = true
		}
		for _, m := range inferWorkModes(a) {
			if !seen[m] {
				t.Fatalf("adding %q dropped mode %q found in %q", b, m, a)
			}
		}
		if strings.Contains(strings.ToLower(a+" "+b), "remote") != seen[WorkModeRemote] {
			t.Fatalf("remote detection wrong for %q, %q: %v", a, b, modes)
		}
	})
}
