package resume

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"
)

// Fuzz tests for each reader on its own: the PDF path, the DOCX path (the
// ZIP container and word/document.xml) and the text decoder. Run one with:
//
//	go test -run='^$' -fuzz='^FuzzExtractPDF$' -fuzztime=60s ./internal/resume/
//
// Every person here is made up, and every fixture is built in code.

// fuzzTimeout bounds one input. A reader that ignores the context shows up
// as an input that takes far longer than this.
const fuzzTimeout = 2 * time.Second

// fuzzSlow is how long an input may take, the timeout included, before it
// counts as a hang. It is generous: fuzzing runs one worker per CPU.
const fuzzSlow = 15 * time.Second

// knownErrors are every message ExtractText may return. An error outside
// this set may quote the file's name or contents, which may hold personal
// data and reach the frontend and the log.
var knownErrors = map[string]bool{
	ErrTooLarge.Error():       true,
	ErrUnsupported.Error():    true,
	errEmpty.Error():          true,
	errUnreadable.Error():     true,
	errPassword.Error():       true,
	errDocxLarge.Error():      true,
	(&timeoutError{}).Error(): true,
}

// checkResult fails t unless (f, text, err) is a well-formed ExtractText
// result: an error from knownErrors with no result, or valid UTF-8 text of
// at most MaxTextLen bytes with no control or invisible format characters
// but line breaks and tabs, already trimmed.
func checkResult(t *testing.T, name string, f Format, text string, err error, took time.Duration) {
	t.Helper()
	if took > fuzzSlow {
		t.Errorf("took %v with a %v timeout", took, fuzzTimeout)
	}
	if err != nil {
		if f != "" || text != "" {
			t.Errorf("error with a result: %q, %d bytes, %v", f, len(text), err)
		}
		if !knownErrors[err.Error()] {
			t.Errorf("unexpected error text %q", err.Error())
		}
		if name != "" && len(name) > 3 && strings.Contains(err.Error(), name) {
			t.Errorf("error quotes the file name: %v", err)
		}
		var te *timeoutError
		if errors.As(err, &te) && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
			t.Errorf("timeout error does not unwrap to the context's: %v", err)
		}
		return
	}
	checkText(t, text)
}

// checkText checks text is what normalize promises.
func checkText(t *testing.T, text string) {
	t.Helper()
	if len(text) > MaxTextLen {
		t.Errorf("text is %d bytes, over MaxTextLen", len(text))
	}
	if !utf8.ValidString(text) {
		t.Errorf("text is not valid UTF-8")
	}
	if text != strings.TrimSpace(text) {
		t.Errorf("text is not trimmed: %q...%q", text[:min(len(text), 10)], text[max(0, len(text)-10):])
	}
	if strings.Contains(text, "\n\n\n") {
		t.Errorf("text has a run of blank lines")
	}
	for _, r := range text {
		switch {
		case r == '\n' || r == '\t':
		case r == utf8.RuneError:
			t.Errorf("text keeps U+FFFD")
			return
		case unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r):
			t.Errorf("text keeps control or format character %U", r)
			return
		case r == '\u2028' || r == '\u2029' || r == '\u0085':
			t.Errorf("text keeps line separator %U", r)
			return
		}
	}
}

// extract runs ExtractText with fuzzTimeout and reports how long it took.
func extract(name string, data []byte) (Format, string, error, time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), fuzzTimeout)
	defer cancel()
	start := time.Now()
	f, text, err := ExtractText(ctx, name, data)
	return f, text, err, time.Since(start)
}

// FuzzExtractPDF feeds the PDF reader. Input that does not start with a PDF
// header gets one, so every input reaches the PDF library.
func FuzzExtractPDF(f *testing.F) {
	f.Add(makePDF([]string{"Avery Quinn", "avery.quinn@example.com"}))
	f.Add(makePDF([]string{}))
	f.Add(makePDF([]string{"Page one"}, []string{"Page two"}))
	f.Add([]byte("%PDF-2.0\n1 0 obj << /Type /Catalog >> endobj\ntrailer << /Root 1 0 R >>\n%%EOF"))
	for _, h := range hostilePDFs(f) {
		if len(h.data) < 64<<10 {
			f.Add(h.data)
		}
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		if !bytes.HasPrefix(data, []byte("%PDF-")) {
			data = append([]byte("%PDF-1.4\n"), data...)
		}
		fm, text, err, took := extract("Avery Quinn.pdf", data)
		checkResult(t, "Avery Quinn.pdf", fm, text, err, took)
		if err == nil && fm != FormatPDF {
			t.Errorf("a %%PDF- file read as %q", fm)
		}
	})
}

// zipWith builds a ZIP archive of the given parts, in order, with the given
// compression method.
func zipWith(t testing.TB, method uint16, parts ...[2]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, p := range parts {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: p[0], Method: method})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(p[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// docxXMLSeeds are document.xml bodies that stress the XML reader.
func docxXMLSeeds() []string {
	const head = `<?xml version="1.0"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006"><w:body>`
	const tail = `</w:body></w:document>`
	return []string{
		head + para(run("Avery Quinn")) + tail,
		// A billion-laughs DTD: Go's decoder never expands entities.
		`<?xml version="1.0"?><!DOCTYPE lolz [<!ENTITY lol "lol"><!ENTITY lol2 "&lol;&lol;&lol;&lol;">]>` +
			`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>&lol2;</w:t></w:r></w:p></w:body></w:document>`,
		// An external entity: never fetched.
		`<?xml version="1.0"?><!DOCTYPE x [<!ENTITY xxe SYSTEM "file:///etc/passwd">]><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>&xxe;</w:t></w:r></w:p></w:body></w:document>`,
		head + strings.Repeat("<w:p>", 2000) + tail,
		head + `<w:p a="` + strings.Repeat("x", 4096) + `">` + run("x") + `</w:p>` + tail,
		head + `<mc:AlternateContent><mc:Choice>` + para(run("kept")) + `</mc:Choice><mc:Fallback>` + para(run("skipped")) + `</mc:Fallback></mc:AlternateContent>` + tail,
		head + `<w:p><w:r><w:delText>gone</w:delText><w:t>here&#x202E;&#0;&#xD800;</w:t></w:r></w:p>` + tail,
		head + `<w:p><w:r><w:t>` + strings.Repeat("\u0301", 1000) + `</w:t></w:r></w:p>` + tail,
		`<w:document xmlns:w="http://purl.oclc.org/ooxml/wordprocessingml/main"><w:body>` + para(run("strict")) + tail,
		`<?xml version="1.0" encoding="UTF-16"?><w:document/>`,
		`<a:t xmlns:a="x">` + strings.Repeat("<b>", 50) + `</a:t>`,
	}
}

// FuzzExtractDocxXML feeds the DOCX reader a well-formed archive whose
// word/document.xml is the fuzz input, stored or deflated.
func FuzzExtractDocxXML(f *testing.F) {
	for _, s := range docxXMLSeeds() {
		f.Add(s, false)
		f.Add(s, true)
	}
	f.Fuzz(func(t *testing.T, xml string, deflate bool) {
		method := zip.Store
		if deflate {
			method = zip.Deflate
		}
		data := zipWith(t, method, [2]string{"[Content_Types].xml", "<Types/>"}, [2]string{documentPart, xml})
		fm, text, err, took := extract("Avery Quinn.docx", data)
		checkResult(t, "Avery Quinn.docx", fm, text, err, took)
		if err == nil && fm != FormatDOCX {
			t.Errorf("a DOCX read as %q", fm)
		}
	})
}

// FuzzExtractDocxZip feeds the DOCX reader raw bytes that start like a ZIP
// archive: broken directories, lying sizes, odd entry names.
func FuzzExtractDocxZip(f *testing.F) {
	f.Add(makeDocx(f, para(run("Avery Quinn")), nil))
	f.Add(zipWith(f, zip.Store, [2]string{documentPart, "<w:document/>"}))
	f.Add(zipWith(f, zip.Deflate, [2]string{documentPart, strings.Repeat("<w:p/>", 5000)}))
	f.Add(zipWith(f, zip.Store, [2]string{"../" + documentPart, "x"}, [2]string{documentPart, "<w:document/>"}))
	f.Add(zipWith(f, zip.Store, [2]string{documentPart, "<a/>"}, [2]string{documentPart, "<b/>"}))
	f.Add([]byte("PK\x05\x06" + strings.Repeat("\x00", 18)))
	f.Add([]byte("PK\x05\x06\x00\x00\x00\x00\xff\xff\xff\xff" + strings.Repeat("\x00", 10)))
	f.Fuzz(func(t *testing.T, data []byte) {
		if !bytes.HasPrefix(data, []byte("PK")) {
			data = append([]byte("PK\x03\x04"), data...)
		}
		fm, text, err, took := extract("Avery Quinn.docx", data)
		checkResult(t, "Avery Quinn.docx", fm, text, err, took)
	})
}

// FuzzDecodeText feeds the text decoder: UTF-8 with and without a byte
// order mark, and UTF-16 in both orders with odd lengths and unpaired
// surrogates.
func FuzzDecodeText(f *testing.F) {
	f.Add([]byte("Avery Quinn\r\nSkills"), uint8(0))
	f.Add([]byte{'A', 0}, uint8(1))
	f.Add([]byte{0, 'A', 0}, uint8(2))
	f.Add([]byte{0x00, 0xd8, 'A', 0}, uint8(1)) // an unpaired high surrogate
	f.Add([]byte{0xdc, 0x00}, uint8(2))         // an unpaired low surrogate
	f.Add([]byte{0xff, 0xfe, 0xff, 0xfe}, uint8(3))
	f.Add([]byte("\xef\xbb\xbf\xef\xbb\xbfAvery"), uint8(3))
	f.Add([]byte("A\u202eB\u200bC\u2028D\x85E\u00a0F"), uint8(0))
	f.Add([]byte("o\ufb03ce \ufb00"), uint8(0))
	f.Fuzz(func(t *testing.T, body []byte, bom uint8) {
		var data []byte
		switch bom % 4 {
		case 1:
			data = append([]byte{0xff, 0xfe}, body...)
		case 2:
			data = append([]byte{0xfe, 0xff}, body...)
		case 3:
			data = append([]byte{0xef, 0xbb, 0xbf}, body...)
		default:
			data = body
		}
		raw := decodeText(data)
		if !utf8.ValidString(raw) {
			t.Fatalf("decodeText gives invalid UTF-8")
		}
		if bom%4 == 1 || bom%4 == 2 {
			// Each code unit gives a rune, or half of one for a pair.
			if n, units := utf8.RuneCountInString(raw), len(body)/2; n > units || n < (units+1)/2 {
				t.Errorf("UTF-16 of %d bytes gave %d runes", len(body), n)
			}
		}
		checkText(t, normalize(raw))
		fm, text, err, took := extract("Avery Quinn.txt", data)
		checkResult(t, "Avery Quinn.txt", fm, text, err, took)
		if err == nil && fm == FormatText && text != normalize(decodeText(data)) {
			t.Errorf("ExtractText differs from normalize(decodeText)")
		}
	})
}

// FuzzNormalize: normalize's output is well formed, and normalising it
// again changes nothing.
func FuzzNormalize(f *testing.F) {
	f.Add("Avery\u200b  \t Quinn\x01\n\n\n\n\nSkills")
	f.Add("\r\n\r\n\r\r\n\f\v\u2028\u2029\u0085x")
	f.Add("a\u00a0\u3000\u2002b\t \tc")
	f.Add("\ufb03\ufb04\ufb05")
	f.Add(strings.Repeat("\u00e9", MaxTextLen/2+3))
	f.Add(strings.Repeat("a ", MaxTextLen/2) + "b")
	f.Fuzz(func(t *testing.T, s string) {
		out := normalize(s)
		checkText(t, out)
		if again := normalize(out); again != out {
			t.Errorf("normalize is not idempotent: %q -> %q", out[:min(len(out), 40)], again[:min(len(again), 40)])
		}
	})
}

// FuzzPDFContent feeds the content interpreter directly: a valid one-page
// PDF whose content stream and resources are the fuzz input, so mutations
// reach the operators, fonts and forms instead of failing the file's
// structure.
func FuzzPDFContent(f *testing.F) {
	f.Add("BT /F1 12 Tf 72 720 Td (Avery Quinn) Tj T* [(avery) -250 (quinn)] TJ ET", font)
	f.Add("q 1 0 0 1 10 10 cm /X Do Q", "<< /XObject << /X << /Subtype /Form >> >> >>")
	f.Add("BT /F1 12 Tf <00410042> Tj ET", "<< /Font << /F1 << /Subtype /Type0 /Encoding /Identity-H /DescendantFonts [<< /W [65 [500 600]] /DW 1000 >>] >> >> >>")
	f.Add("BT /F1 1 Tf 0 Tz 1e30 TL (x) ' 1 2 (y) \" ET", "<< /Font << /F1 << /Subtype /Type1 /FirstChar 32 /Widths [250 0 -1] /Encoding << /Differences [65 /B /C] >> >> >> >>")
	f.Add("1 dict begin /Tj { } def end currentdict pop (x) Tj", font)
	f.Fuzz(func(t *testing.T, content, resources string) {
		data := pdfOf(hostileOnePage(stream("", content), resources), "<< /Size 5 /Root 1 0 R >>")
		fm, text, err, took := extract("Avery Quinn.pdf", data)
		checkResult(t, "Avery Quinn.pdf", fm, text, err, took)
	})
}
