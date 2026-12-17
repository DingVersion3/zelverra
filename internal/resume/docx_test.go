package resume

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func TestDocxHostileFilesStayBounded(t *testing.T) {
	// Each body stays under maxDocumentXML, so the size check passes.
	const size = maxDocumentXML - 4096
	attrs := func(attr string) string { return string(repeatTo(attr, size)) }
	tests := []struct {
		name string
		body func() string
	}{
		{"attribute flood.docx", func() string { return "<w:p" + attrs(` a=""`) + ">" + run("Avery Quinn") + "</w:p>" }},
		{"namespace flood.docx", func() string { return "<w:p" + attrs(` xmlns:n="u"`) + ">" + run("Avery Quinn") + "</w:p>" }},
		{"quoted brackets.docx", func() string { return "<w:p" + attrs(` a=">"`) + ">" + run("Avery Quinn") + "</w:p>" }},
		{"deep nesting.docx", func() string { return strings.Repeat("<w:p>", size/5) + run("Avery Quinn") }},
		{"element flood.docx", func() string { return strings.Repeat("<w:p/>", size/6) }},
		{"comment flood.docx", func() string { return "<!--" + strings.Repeat("a", size) + "-->" + para(run("Avery Quinn")) }},
		{"text flood.docx", func() string { return para(run(strings.Repeat("a", size))) }},
		{"untagged text flood.docx", func() string { return para(strings.Repeat("a", size)) }},
		{"long name.docx", func() string { return "<w:" + strings.Repeat("a", size) + "/>" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { checkBounded(t, tt.name, makeDocx(t, tt.body(), nil)) })
	}
}

func TestXMLLimiter(t *testing.T) {
	for _, tt := range []struct {
		name string
		xml  string
		want error
	}{
		{"tags and text", `<?xml version="1.0"?><a b="1>2" c='3'>text<!-- note --><![CDATA[x>y]]></a>`, nil},
		{"long tag", "<a" + strings.Repeat(` b="c"`, maxXMLTag/6+1) + ">", errUnreadable},
		{"brackets in values", "<a" + strings.Repeat(` b=">"`, maxXMLTag/6+1) + ">", errUnreadable},
		{"long comment", "<!--" + strings.Repeat("a", maxXMLTag) + "-->", errUnreadable},
		{"long CDATA", "<![CDATA[" + strings.Repeat("a", maxXMLTag) + "]]>", errUnreadable},
		{"long instruction", "<?a" + strings.Repeat("a", maxXMLTag) + "?>", errUnreadable},
		{"long text", "<a>" + strings.Repeat("a", maxXMLText+1) + "</a>", errDocxLarge},
		{"doctype", `<!DOCTYPE a><a/>`, errUnreadable},
	} {
		// One byte at a time, so state carries across reads.
		lim := &xmlLimiter{r: iotest.OneByteReader(strings.NewReader(tt.xml))}
		var err error
		for err == nil {
			_, err = lim.Read(make([]byte, 1))
		}
		if tt.want == nil && !errors.Is(err, io.EOF) || tt.want != nil && !errors.Is(err, tt.want) {
			t.Errorf("%s: err = %v, want %v", tt.name, err, tt.want)
		}
	}
}

func TestExtractDocxLimits(t *testing.T) {
	ctx := context.Background()
	const main = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
	// Any prefix for Word's namespace, and markup compatibility's
	// fallback copy skipped.
	data := makeDocx(t, "", map[string]string{"word/document.xml": `<?xml version="1.0"?>` +
		`<x:document xmlns:x="` + main + `" xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006"><x:body>` +
		`<x:p><x:r><x:t>Avery Quinn</x:t></x:r></x:p>` +
		`<x:p><mc:AlternateContent><mc:Choice><x:r><x:t>Box</x:t></x:r></mc:Choice><mc:Fallback><x:r><x:t>Old box</x:t></x:r></mc:Fallback></mc:AlternateContent></x:p>` +
		`<x:p><x:r><x:t><![CDATA[Go & SQL]]></x:t></x:r><!-- c --></x:p>` +
		`</x:body></x:document>`})
	if _, text, err := ExtractText(ctx, "cv.docx", data); err != nil || text != "Avery Quinn\nBox\nGo & SQL" {
		t.Errorf("text = %q, %v", text, err)
	}

	attrs := func(n int) string { return strings.Repeat(` a="1"`, n) }
	for _, tt := range []struct {
		name string
		body string
		ok   bool
	}{
		{"attributes over the cap", "<w:p" + attrs(maxXMLAttrs+1) + ">" + run("x") + "</w:p>", false},
		{"attributes at the cap", "<w:p" + attrs(maxXMLAttrs) + ">" + run("x") + "</w:p>", true},
		// w:document and w:body above, w:r and w:t below.
		{"depth at the cap", strings.Repeat("<w:p>", maxXMLDepth-4) + run("x") + strings.Repeat("</w:p>", maxXMLDepth-4), true},
		{"depth over the cap", strings.Repeat("<w:p>", maxXMLDepth) + run("x"), false},
	} {
		_, _, err := ExtractText(ctx, "cv.docx", makeDocx(t, tt.body, nil))
		if (err == nil) != tt.ok {
			t.Errorf("%s: err = %v, want ok %v", tt.name, err, tt.ok)
		}
	}
}
