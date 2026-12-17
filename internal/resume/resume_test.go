package resume

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"
)

// Every person in these tests is made up. Fixtures are built here, so no
// binary file is committed.

// makePDF builds a small valid PDF whose pages draw the given lines with
// Helvetica. A page with no lines draws only a line, like a scan.
func makePDF(pages ...[]string) []byte {
	var objs []string
	kids := []string{}
	n := len(pages)
	// 1 catalog, 2 pages, 3 font, then a page and a content stream each.
	for i, lines := range pages {
		pageID, contentID := 4+2*i, 5+2*i
		kids = append(kids, fmt.Sprintf("%d 0 R", pageID))
		var c strings.Builder
		if len(lines) == 0 {
			c.WriteString("0 0 m 100 100 l S")
		} else {
			c.WriteString("BT /F1 12 Tf 72 720 Td 14 TL")
			for j, l := range lines {
				if j > 0 {
					c.WriteString(" T*")
				}
				fmt.Fprintf(&c, " (%s) Tj", strings.NewReplacer(`\`, `\\`, "(", `\(`, ")", `\)`).Replace(l))
			}
			c.WriteString(" ET")
		}
		objs = append(objs,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", contentID),
			fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", c.Len(), c.String()))
	}
	objs = append([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), n),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>",
	}, objs...)

	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

// makeDocx builds a .docx whose document.xml holds the given body XML.
func makeDocx(t testing.TB, body string, extra map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	files := map[string]string{
		"[Content_Types].xml": `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"/>`,
		"word/document.xml": `<?xml version="1.0" encoding="UTF-8"?>` +
			`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` + body + `</w:body></w:document>`,
	}
	for k, v := range extra {
		files[k] = v
	}
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(content))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func para(runs ...string) string {
	return "<w:p>" + strings.Join(runs, "") + "</w:p>"
}

func run(text string) string { return "<w:r><w:t xml:space=\"preserve\">" + text + "</w:t></w:r>" }

func TestExtractPDF(t *testing.T) {
	ctx := context.Background()
	data := makePDF([]string{"Avery Quinn", "avery.quinn@example.com", "Backend Developer (2022 - Present)"}, []string{"Skills: Go, SQL"})
	f, text, err := ExtractText(ctx, "cv.pdf", data)
	if err != nil || f != FormatPDF {
		t.Fatalf("ExtractText = %q, %q, %v", f, text, err)
	}
	for _, want := range []string{"Avery Quinn", "avery.quinn@example.com", "Backend Developer (2022 - Present)", "Skills: Go, SQL"} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
	// Lines stay lines, not one word per line or one long line.
	if !strings.Contains(text, "Avery Quinn\navery.quinn@example.com") {
		t.Errorf("lines not kept:\n%q", text)
	}

	// A scan: a valid PDF with no text.
	if f, text, err := ExtractText(ctx, "scan.pdf", makePDF([]string{})); err != nil || f != FormatPDF || text != "" {
		t.Errorf("scan = %q, %q, %v", f, text, err)
	}
}

func TestExtractPDFPageCap(t *testing.T) {
	pages := make([][]string, 60)
	for i := range pages {
		pages[i] = []string{fmt.Sprintf("Page %d", i+1)}
	}
	_, text, err := ExtractText(context.Background(), "long.pdf", makePDF(pages...))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "Page 50") || strings.Contains(text, "Page 51") {
		t.Errorf("page cap not 50:\n%s", text[max(0, len(text)-80):])
	}
}

func TestExtractDocx(t *testing.T) {
	body := para(run("Avery Quinn")) +
		para(run("avery.quinn@example.com"), "<w:r><w:tab/></w:r>", run("(555) 010-0142")) +
		para(run("Line one"), "<w:r><w:br/></w:r>", run("Line two")) +
		para(run("A &amp; B"))
	f, text, err := ExtractText(context.Background(), "Avery Quinn.docx", makeDocx(t, body, nil))
	if err != nil || f != FormatDOCX {
		t.Fatalf("ExtractText = %q, %q, %v", f, text, err)
	}
	want := "Avery Quinn\navery.quinn@example.com\t(555) 010-0142\nLine one\nLine two\nA & B"
	if text != want {
		t.Errorf("text = %q\nwant  %q", text, want)
	}
}

func TestExtractText(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name string
		data []byte
		want string
	}{
		{"plain.txt", []byte("Avery Quinn\r\nGo developer\r\n"), "Avery Quinn\nGo developer"},
		{"bom.md", []byte("\xef\xbb\xbf# Avery Quinn"), "# Avery Quinn"},
		{"cleanup.txt", []byte("Avery\u200b  \t Quinn\x01\n\n\n\n\nSkills"), "Avery\tQuinn\n\nSkills"},
		{"bad-bytes.txt", []byte("Avery \xff Quinn"), "Avery Quinn"},
	}
	for _, tt := range tests {
		f, text, err := ExtractText(ctx, tt.name, tt.data)
		if err != nil || f != FormatText || text != tt.want {
			t.Errorf("%s = %q, %q, %v; want %q", tt.name, f, text, err, tt.want)
		}
	}
	// UTF-16 with a byte order mark, both orders.
	u := utf16.Encode([]rune("Avery Quinn ✓"))
	le, be := []byte{0xff, 0xfe}, []byte{0xfe, 0xff}
	for _, c := range u {
		le = append(le, byte(c), byte(c>>8))
		be = append(be, byte(c>>8), byte(c))
	}
	for _, data := range [][]byte{le, be} {
		if _, text, err := ExtractText(ctx, "u16.txt", data); err != nil || text != "Avery Quinn ✓" {
			t.Errorf("UTF-16 = %q, %v", text, err)
		}
	}
}

func TestExtractTextCap(t *testing.T) {
	data := []byte(strings.Repeat("é", MaxTextLen)) // twice MaxTextLen bytes
	_, text, err := ExtractText(context.Background(), "long.txt", data)
	if err != nil || len(text) > MaxTextLen || !utf8.ValidString(text) || len(text) < MaxTextLen-2 {
		t.Errorf("capped text: %d bytes, valid %v, err %v", len(text), utf8.ValidString(text), err)
	}
}

func TestExtractRejects(t *testing.T) {
	ctx := context.Background()
	zipOf := func(files map[string]string) []byte {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for k, v := range files {
			w, _ := zw.Create(k)
			w.Write([]byte(v))
		}
		zw.Close()
		return buf.Bytes()
	}
	many := map[string]string{"word/document.xml": "<w:document/>"}
	for i := range 1001 {
		many[fmt.Sprintf("f%d", i)] = ""
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()

	tests := []struct {
		name string
		ctx  context.Context
		data []byte
		is   error // nil: any error
	}{
		{"empty.txt", ctx, nil, nil},
		{"big.txt", ctx, make([]byte, MaxFileSize+1), ErrTooLarge},
		{"old.doc", ctx, []byte("\xd0\xcf\x11\xe0\xa1\xb1\x1a\xe1rest of an old Word file"), ErrUnsupported},
		{"photo.png", ctx, []byte("\x89PNG\r\n\x1a\nxxxx"), ErrUnsupported},
		{"notes.zip", ctx, zipOf(map[string]string{"a.txt": "hello"}), ErrUnsupported},
		{"binary.txt", ctx, []byte("Avery\x00\x00\x00Quinn"), ErrUnsupported},
		{"resume", ctx, []byte("Avery Quinn"), ErrUnsupported},
		{"bomb.docx", ctx, zipOf(many), nil},
		{"huge.docx", ctx, makeDocx(t, para(run(strings.Repeat("a", 21<<20))), nil), nil},
		{"broken.docx", ctx, makeDocx(t, para(run("x")), nil)[:60], nil},
		{"broken.pdf", ctx, makePDF([]string{"Avery Quinn"})[:120], nil},
		{"junk.pdf", ctx, []byte("%PDF-1.4\nnot really a pdf at all"), nil},
		{"cv.pdf", cancelled, makePDF([]string{"Avery Quinn"}), nil},
	}
	for _, tt := range tests {
		f, text, err := ExtractText(tt.ctx, tt.name, tt.data)
		if err == nil {
			t.Errorf("%s: accepted as %q, %q", tt.name, f, text)
			continue
		}
		if tt.is != nil && !errors.Is(err, tt.is) {
			t.Errorf("%s: err = %v, want %v", tt.name, err, tt.is)
		}
		if strings.Contains(err.Error(), tt.name) || strings.Contains(err.Error(), "Avery") {
			t.Errorf("%s: error quotes the file: %v", tt.name, err)
		}
	}
}

func TestDetectFormat(t *testing.T) {
	for _, tt := range []struct {
		name string
		data []byte
		want Format
	}{
		{"cv.PDF", makePDF([]string{"x"}), FormatPDF},
		{"no-extension", makePDF([]string{"x"}), FormatPDF},
		{"cv.docx", makeDocx(t, para(run("x")), nil), FormatDOCX},
		{"renamed.txt", makeDocx(t, para(run("x")), nil), FormatDOCX},
		{"notes.markdown", []byte("# hi"), FormatText},
	} {
		if got, err := DetectFormat(tt.name, tt.data); err != nil || got != tt.want {
			t.Errorf("%s = %q, %v; want %q", tt.name, got, err, tt.want)
		}
	}
}

func FuzzExtractText(f *testing.F) {
	f.Add("cv.pdf", makePDF([]string{"Avery Quinn", "avery.quinn@example.com"}))
	f.Add("scan.pdf", makePDF([]string{}))
	f.Add("packed.pdf", withXrefStream(
		[][]byte{[]byte("<< /Type /Catalog /Pages 2 0 R >>"), []byte("<< /Type /Pages /Kids [4 0 R] /Count 1 >>")},
		[][]byte{[]byte("<< /Type /Page /Parent 2 0 R /Contents [] >>")}, "/Filter /FlateDecode", deflate))
	f.Add("cv.docx", makeDocx(f, para(run("Avery Quinn"))+para(run("Go")), nil))
	f.Add("cv.txt", []byte("Avery Quinn\r\n"))
	f.Add("u16.txt", []byte{0xff, 0xfe, 'A', 0})
	f.Fuzz(func(t *testing.T, name string, data []byte) {
		f, text, err := ExtractText(context.Background(), name, data)
		if err != nil {
			if f != "" || text != "" {
				t.Errorf("error with a result: %q, %q, %v", f, text, err)
			}
			return
		}
		if len(text) > MaxTextLen || !utf8.ValidString(text) {
			t.Errorf("bad text: %d bytes, valid %v", len(text), utf8.ValidString(text))
		}
	})
}
