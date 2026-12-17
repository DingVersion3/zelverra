package resume

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
)

func TestPDFLexer(t *testing.T) {
	src := `%comment
		1 -2.5 +3 true /Na#6De (a (nested) \) \101 str) <41 42> [ ] << >> R obj Tj { ) >x`
	lex := newPDFLexer(bytes.NewReader([]byte(src)))
	want := []struct {
		kind tokKind
		text string
	}{
		{tokNumber, "1"}, {tokNumber, "-2.5"}, {tokNumber, "+3"}, {tokBool, "true"},
		{tokName, "Name"}, {tokString, ""}, {tokString, ""},
		{tokOpen, "["}, {tokClose, "]"}, {tokOpen, "<<"}, {tokClose, ">>"},
		{tokKeyword, "R"}, {tokKeyword, "obj"}, {tokKeyword, "Tj"}, {tokKeyword, "{"},
		{tokBad, ""}, {tokBad, ""}, {tokKeyword, "x"}, {tokEOF, ""},
	}
	for i, w := range want {
		k := lex.next()
		if k != w.kind || (w.text != "" && !lex.is(w.text)) {
			t.Fatalf("token %d = %v %q, want %v %q", i, k, lex.word(), w.kind, w.text)
		}
	}

	// Strings the library rejects.
	for _, bad := range []string{`(\q)`, `(\777)`, `<4G>`, `<414>`, `/a#4`} {
		if k := newPDFLexer(bytes.NewReader([]byte(bad))).next(); k != tokBad {
			t.Errorf("%q = %v, want tokBad", bad, k)
		}
	}
	// Tokens over their length limits end the input.
	for _, long := range []string{
		"(" + strings.Repeat("a", maxPDFString+1) + ")",
		"<" + strings.Repeat("a", maxPDFString+2) + ">",
		"%" + strings.Repeat("a", maxPDFString+1) + "\n1",
		"/" + strings.Repeat("a", maxPDFToken+1),
		strings.Repeat("a", maxPDFToken+1),
	} {
		lex := newPDFLexer(bytes.NewReader([]byte(long)))
		if k := lex.next(); k != tokEOF || !lex.over {
			t.Errorf("%.10q...: %v, over %v; want the input ended", long, k, lex.over)
		}
	}
}

func TestScanRun(t *testing.T) {
	ctx := context.Background()
	run := func(n int, sep string) string { return strings.Repeat("1"+sep, n) }
	for _, tt := range []struct {
		name string
		data string
		ok   bool
	}{
		{"short runs", run(maxPDFRun, " ") + "Tj " + run(maxPDFRun, " "), true},
		{"references", "[" + strings.Repeat("1 0 R ", maxPDFRun/4) + "]", true},
		{"long run", run(maxPDFRun+1, " "), false},
		{"references do not end a run", "[" + strings.Repeat("1 0 R ", maxPDFRun/2) + "]", false},
		{"null does not end a run", run(maxPDFRun/2+1, " null "), false},
		{"names count", strings.Repeat("/a ", maxPDFRun+1), false},
		{"broken tokens end a run", run(maxPDFRun, " ") + ") " + run(maxPDFRun, " "), true},
		{"long string", "(" + strings.Repeat("a", maxPDFString+1) + ")", false},
	} {
		err := scanRun(ctx, strings.NewReader(tt.data))
		if (err == nil) != tt.ok {
			t.Errorf("%s: err = %v, want ok %v", tt.name, err, tt.ok)
		}
	}
}

func TestContentScan(t *testing.T) {
	ctx := context.Background()
	ones := func(n int) string { return strings.Repeat("1 ", n) }
	for _, tt := range []struct {
		name    string
		content string
		ok      bool
	}{
		{"text", "BT /F1 12 Tf 72 720 Td [(Avery) -250 (Quinn)] TJ ET", true},
		{"many operators", strings.Repeat(ones(maxContentOperands)+"Tj ", 10), true},
		{"too many operands", ones(maxContentOperands + 1), false},
		{"values in an array count", "[" + ones(maxContentOperands) + "] TJ", false},
		{"an operator in an array keeps the operands", strings.Repeat(ones(maxContentOperands/4)+"[ Tj ] ", 5), false},
		{"a non-key in a dictionary keeps the operands", strings.Repeat(ones(maxContentOperands/4)+"<< 1 >> ", 5), false},
		{"a closing bracket as a value does not close", "<< /a >> " + strings.Repeat("/k 1 ", maxContentOperands/2) + ">> BDC", false},
		{"nested dictionaries", "/P << /a << /b [1 2] >> /c 3 >> BDC EMC", true},
		{"dictionary operators", "0 dict begin /a 1 def end", false},
		{"a broken token ends the page", ones(10) + ") " + ones(maxContentOperands), true},
	} {
		var s contentScan
		err := s.scan(ctx, strings.NewReader(tt.content), maxPageContent, maxPageTokens)
		if (err == nil) != tt.ok {
			t.Errorf("%s: err = %v, want ok %v", tt.name, err, tt.ok)
		}
	}

	// Budgets, and parts joined as one stream.
	var s contentScan
	content := strings.Repeat("1 0 0 1 0 0 cm ", 100)
	if err := s.scan(ctx, strings.NewReader(content), int64(len(content)), 700); err != nil || s.bytes != int64(len(content)) || s.tokens != 700 {
		t.Errorf("scan = %v, %d bytes, %d tokens", err, s.bytes, s.tokens)
	}
	if err := s.scan(ctx, strings.NewReader(content), int64(len(content))-1, 700); err == nil {
		t.Error("byte budget not enforced")
	}
	if err := (&contentScan{}).scan(ctx, strings.NewReader(content), maxPageContent, 699); err == nil {
		t.Error("token budget not enforced")
	}
}

func TestScanCMap(t *testing.T) {
	ctx := context.Background()
	cmap := "/CIDInit /ProcSet findresource begin 12 dict begin begincmap 1 beginbfchar <03> <0041> endbfchar endcmap end end"
	if err := scanCMap(ctx, strings.NewReader(cmap)); err != nil {
		t.Errorf("a real map: %v", err)
	}
	if err := scanCMap(ctx, strings.NewReader(strings.Repeat("<00> ", maxCMapTokens+1))); err == nil {
		t.Error("token cap not enforced")
	}
	if err := scanCMap(ctx, strings.NewReader(strings.Repeat("<< >> begin ", maxCMapBegins+1))); err == nil {
		t.Error("begin cap not enforced")
	}
}

func TestPreflightPDF(t *testing.T) {
	ctx := context.Background()
	page := makePDF([]string{"Avery Quinn"})
	for _, tt := range []struct {
		name string
		data []byte
		want error
	}{
		{"a real file", page, nil},
		{"large /Size", []byte(fmt.Sprintf("%%PDF-1.5\n<< /Size %d >>", maxXrefEntries+1)), errUnreadable},
		{"escaped /Size", []byte(fmt.Sprintf("%%PDF-1.5\n<< /Si#7Ae %d >>", maxXrefEntries+1)), errUnreadable},
		{"large /Index", []byte(fmt.Sprintf("%%PDF-1.5\n<< /Index [0 10 20 %d] >>", maxXrefEntries+1)), errUnreadable},
		{"large total", []byte(strings.Repeat(fmt.Sprintf("/Size %d ", maxXrefEntries), 3)), errUnreadable},
		{"large xref table", []byte(fmt.Sprintf("xref\n0 %d\n0000000000 65535 f \n", maxXrefEntries+1)), errUnreadable},
		{"xref inside a word", []byte(fmt.Sprintf("startxref\n0 %d\n", maxXrefEntries+1)), errUnreadable},
		{"ASCII85", []byte("%PDF-1.4\n<< /Filter /ASCII85#44ecode >>"), errUnreadable},
		{"encrypted object streams", []byte("%PDF-1.5\n<< /Encrypt 5 0 R >> << /Type /ObjStm >>"), errPassword},
		{"encrypted", []byte("%PDF-1.5\n<< /Encrypt 5 0 R >>"), nil},
		{"long run", append([]byte("%PDF-1.4\n["), repeatTo("1 ", 2*maxPDFRun+4)...), errUnreadable},
	} {
		if err := preflightPDF(ctx, tt.data); !errors.Is(err, tt.want) && err != tt.want {
			t.Errorf("%s: err = %v, want %v", tt.name, err, tt.want)
		}
	}
}

func TestGuardReaderAt(t *testing.T) {
	ctx := context.Background()
	bomb := append(append([]byte("["), repeatTo("1 ", 2*maxPDFRun+4)...), ']')
	predicted := func(b []byte) []byte {
		var rows bytes.Buffer
		var prev byte
		for _, c := range b {
			rows.Write([]byte{2, c - prev})
			prev = c
		}
		return rows.Bytes()
	}
	for _, tt := range []struct {
		name string
		data []byte
		ok   bool
	}{
		{"content", deflate([]byte("BT (Avery Quinn) Tj ET")), true},
		{"not compressed", bomb, true}, // the raw file's own check covers it
		{"compressed run", deflate(bomb), false},
		{"twice compressed run", deflate(deflate(bomb)), false},
		{"four times compressed run", deflate(deflate(deflate(deflate(bomb)))), false},
		{"five times compressed", deflate(deflate(deflate(deflate(deflate([]byte("q Q")))))), false},
		{"over the size cap", deflate(bytes.Repeat([]byte("q Q "), maxDecoded/4+1)), false},
		{"predicted", deflate(predicted([]byte("1 0 0 1 0 0 cm"))), true},
		{"predicted over its cap", deflate(predicted(bytes.Repeat([]byte(" "), maxPredicted))), false},
		{"predicted zlib stream", deflate(predicted(deflate(bomb))), false},
		{"ASCII85 named", deflate([]byte("<< /Filter /ASCII85Decode >>")), false},
	} {
		data := append([]byte("%PDF-1.4\n"), tt.data...)
		g := newGuardReaderAt(ctx, data)
		buf := make([]byte, 16)
		_, err := g.ReadAt(buf, 9)
		if ok := err == nil; ok != tt.ok {
			t.Errorf("%s: err = %v, want ok %v", tt.name, err, tt.ok)
		}
		// The verdict is kept, and other offsets read as usual.
		if _, err2 := g.ReadAt(buf, 9); (err2 == nil) != (err == nil) {
			t.Errorf("%s: second read = %v, first %v", tt.name, err2, err)
		}
		if n, err := g.ReadAt(buf[:4], 0); n != 4 || err != nil || string(buf[:4]) != "%PDF" {
			t.Errorf("%s: read at 0 = %d, %v", tt.name, n, err)
		}
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := newGuardReaderAt(cancelled, []byte("%PDF-1.4\n")).ReadAt(make([]byte, 4), 0); err == nil {
		t.Error("read after the context ended")
	}
}

// TestPDFLargeBinary checks that a large photo-like stream, which the
// library never parses but the raw check reads as tokens, does not make a
// real file look hostile.
func TestPDFLargeBinary(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for i := range 3 {
		img := make([]byte, 8<<20)
		for j := range img {
			img[j] = byte(rng.Uint32())
		}
		data := pdfObjects(
			[]byte("<< /Type /Catalog /Pages 2 0 R >>"),
			[]byte("<< /Type /Pages /Kids [4 0 R] /Count 1 >>"),
			[]byte("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>"),
			[]byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> /XObject << /Im1 6 0 R >> >> /Contents 5 0 R >>"),
			pdfStream("", []byte("q 100 0 0 100 0 0 cm /Im1 Do Q BT /F1 12 Tf 72 720 Td (Avery Quinn) Tj ET")),
			pdfStream("/Type /XObject /Subtype /Image /Width 1024 /Height 2048 /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /DCTDecode", img),
		)
		_, text, err := ExtractText(context.Background(), "photo.pdf", data)
		if err != nil || text != "Avery Quinn" {
			t.Errorf("seed %d: %q, %v", i, text, err)
		}
	}
}
