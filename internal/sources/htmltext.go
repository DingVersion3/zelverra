package sources

import (
	"strings"

	"golang.org/x/net/html"
)

// blockTags start a new line in plain text.
var blockTags = map[string]bool{
	"p": true, "div": true, "br": true, "li": true, "ul": true, "ol": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"tr": true, "table": true, "section": true, "article": true, "blockquote": true,
	"hr": true, "pre": true,
}

// skipTags hold no readable text: scripts, styles, the document title,
// fallback content (noscript, noembed, noframes, iframe, object), inert
// templates, form fields and foreign SVG or MathML markup. The tokenizer reads
// most of them as one raw text token, tags and all, so copying that text out
// would turn "<noscript><img src=x></noscript>" into "<img src=x>".
var skipTags = map[string]bool{
	"script": true, "style": true, "title": true, "noscript": true,
	"iframe": true, "noembed": true, "noframes": true, "template": true,
	"textarea": true, "xmp": true, "object": true, "svg": true, "math": true,
}

// foreignTags are SVG and MathML roots: unlike HTML elements, "<svg/>" is
// really empty, so a self-closing one starts nothing to skip.
var foreignTags = map[string]bool{"svg": true, "math": true}

// HTMLToText turns posting HTML into readable plain text: paragraphs and list
// items on their own lines, the contents of skipTags dropped, whitespace
// tidied.
//
// The result is plain text, not HTML, and must never be rendered as HTML. "<"
// is an ordinary character in it ("pay < $50k"), and entities and text around
// dropped tags can spell markup: "&lt;b&gt;" and "<<b>script>" both give text
// that looks like a tag.
func HTMLToText(s string) string {
	z := html.NewTokenizer(strings.NewReader(s))
	var b strings.Builder
	open := map[string]int{} // open skipTags elements, by tag
	skip := 0                // total of open
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			return tidy(b.String())
		case html.TextToken:
			if skip == 0 {
				b.WriteString(string(z.Text()))
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			name, _ := z.TagName()
			tag := string(name)
			switch {
			case tag == "plaintext":
				// <plaintext> has no end tag: everything after it is its
				// raw content.
				return tidy(b.String())
			case skipTags[tag]:
				// The tokenizer reads a self-closing raw-text tag such as
				// "<script/>" as a start tag too, so count it.
				if tt == html.StartTagToken || !foreignTags[tag] {
					open[tag]++
					skip++
				}
			case skip > 0:
			case tag == "li":
				b.WriteString("\n- ")
			case blockTags[tag]:
				b.WriteString("\n")
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			tag := string(name)
			switch {
			case skipTags[tag]:
				if open[tag] > 0 {
					open[tag]--
					skip--
				}
			case skip > 0:
			case tag == "li":
				// The next <li> starts its own line; a newline here would
				// put a blank line between items.
			case blockTags[tag]:
				b.WriteString("\n")
			}
		}
	}
}

// tidy collapses runs of spaces within lines and keeps at most one blank
// line between paragraphs.
func tidy(s string) string {
	s = strings.ReplaceAll(s, " ", " ")
	var out []string
	blank := false
	for _, line := range strings.Split(s, "\n") {
		line = strings.Join(strings.Fields(line), " ")
		if line == "" || line == "-" {
			if !blank && len(out) > 0 {
				out = append(out, "")
			}
			blank = true
			continue
		}
		out = append(out, line)
		blank = false
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
