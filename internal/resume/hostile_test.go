package resume

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// Hostile files: each must come back within its timeout with an error or
// some text, and must not leave a goroutine running afterwards. Every
// fixture is built here; no binary file is committed.

// pdfOf builds a PDF from object bodies, numbered from 1, and a trailer
// dictionary. "XREF" in the trailer becomes the xref table's offset.
func pdfOf(objs []string, trailer string) []byte {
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
	trailer = strings.ReplaceAll(trailer, "XREF", fmt.Sprint(xref))
	fmt.Fprintf(&b, "trailer\n%s\nstartxref\n%d\n%%%%EOF\n", trailer, xref)
	return b.Bytes()
}

// stream is a stream object body holding data, with extra dictionary
// entries.
func stream(extra, data string) string {
	return fmt.Sprintf("<< /Length %d %s >>\nstream\n%s\nendstream", len(data), extra, data)
}

// flate compresses data with zlib, as PDF's FlateDecode expects.
func flate(_ testing.TB, data []byte) string {
	var b bytes.Buffer
	w, _ := zlib.NewWriterLevel(&b, zlib.BestCompression)
	if _, err := w.Write(data); err != nil {
		panic(err)
	}
	if err := w.Close(); err != nil {
		panic(err)
	}
	return b.String()
}

// hostileOnePage is the catalog, a page tree with one page and the given content
// and resources: objects 1 to 4.
func hostileOnePage(content, resources string) []string {
	return []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources " + resources + " /Contents 4 0 R >>",
		content,
	}
}

const font = "<< /Font << /F1 << /Type /Font /Subtype /Type1 /BaseFont /Helvetica >> >> >>"

type hostile struct {
	name string
	data []byte
}

// hostilePDFs are PDFs built to loop, nest, inflate or flood. They are
// built once: the compression bombs take a while to make.
func hostilePDFs(testing.TB) []hostile { return hostileOnce() }

var hostileOnce = sync.OnceValue(buildHostilePDFs)

func buildHostilePDFs() []hostile {
	var t testing.TB // flate ignores it
	const trailer = "<< /Size 99 /Root 1 0 R >>"
	text := stream("", "BT /F1 12 Tf 72 720 Td (Avery Quinn) Tj ET")
	var out []hostile
	add := func(name string, data []byte) { out = append(out, hostile{name, data}) }

	add("page tree that holds itself", pdfOf([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [2 0 R 2 0 R] /Count 1000000 >>",
	}, trailer))
	add("page tree loop through two nodes", pdfOf([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1000 >>",
		"<< /Type /Pages /Kids [2 0 R] /Count 1000 /Parent 2 0 R >>",
	}, trailer))
	add("reference loop", pdfOf([]string{"2 0 R", "1 0 R"}, trailer))
	add("page that inherits from itself", pdfOf([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 3 0 R /Contents 4 0 R >>",
		text,
	}, trailer))
	add("deep dictionary nesting", pdfOf([]string{
		"<< /Type /Catalog /Pages 2 0 R /X " + strings.Repeat("<< /A ", 200_000) + ">>",
	}, trailer))
	add("deep array nesting in content", pdfOf(hostileOnePage(stream("", strings.Repeat("[", 3_000_000)+" Tj"), font), trailer))
	add("deep dictionary nesting in content", pdfOf(hostileOnePage(stream("", strings.Repeat("<< /a ", 500_000)), font), trailer))
	add("huge stream length", pdfOf(hostileOnePage("<< /Length 9999999999 >>\nstream\nBT (x) Tj ET\nendstream", font), trailer))
	add("negative stream length", pdfOf(hostileOnePage("<< /Length -5 >>\nstream\nBT (x) Tj ET\nendstream", font), trailer))
	add("indirect stream length loop", pdfOf(append(hostileOnePage("<< /Length 5 0 R >>\nstream\nBT (x) Tj ET\nendstream", font), "5 0 R"), trailer))
	add("page count of two billion", pdfOf([]string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 2147483647 >>",
		"<< /Type /Page /Parent 2 0 R /Resources " + font + " /Contents 4 0 R >>",
		text,
	}, trailer))
	{
		// 3000 real pages; only 50 are read.
		objs := []string{"<< /Type /Catalog /Pages 2 0 R >>", "", text}
		var kids []string
		for i := range 3000 {
			kids = append(kids, fmt.Sprintf("%d 0 R", 4+i))
			objs = append(objs, "<< /Type /Page /Parent 2 0 R /Resources "+font+" /Contents 3 0 R >>")
		}
		objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(kids))
		add("3000 pages", pdfOf(objs, trailer))
	}
	add("form that draws itself", pdfOf(append(hostileOnePage(stream("", "/X Do /X Do /X Do"), "5 0 R"),
		"<< /XObject << /X 6 0 R >> /Font << /F1 << /Type /Font /Subtype /Type1 /BaseFont /Helvetica >> >> >>",
		stream("/Type /XObject /Subtype /Form /Resources 5 0 R", strings.Repeat("BT /F1 9 Tf (loop) Tj ET /X Do ", 50))), trailer))
	add("xref that points back to itself", pdfOf(hostileOnePage(text, font), "<< /Size 5 /Root 1 0 R /Prev XREF >>"))
	add("xref stream offset loop", pdfOf(hostileOnePage(text, font), "<< /Size 5 /Root 1 0 R /XRefStm XREF >>"))
	add("xref claiming 8 million objects", []byte(strings.Replace(string(pdfOf(hostileOnePage(text, font), trailer)), "xref\n0 5\n", "xref\n0 8388607\n", 1)))
	add("object stream that extends itself", pdfOf(append(hostileOnePage(text, font),
		stream("/Type /ObjStm /N 1000000 /First 4 /Extends 5 0 R", "6 0 << >>")), trailer))
	add("flate bomb content", pdfOf(hostileOnePage(stream("/Filter /FlateDecode", flate(t, make([]byte, 24<<20))), font), trailer))
	add("flate bomb to-unicode map", pdfOf(append(hostileOnePage(text,
		"<< /Font << /F1 << /Type /Font /Subtype /Type1 /BaseFont /Helvetica /ToUnicode 5 0 R >> >> >>"),
		stream("/Filter /FlateDecode", flate(t, bytes.Repeat([]byte("<00> <0041>\n"), 400_000)))), trailer))
	add("filter chain of fifty", pdfOf(hostileOnePage(stream("/Filter ["+strings.Repeat("/ASCIIHexDecode ", 50)+"]", "41>"), font), trailer))
	add("unknown filter", pdfOf(hostileOnePage(stream("/Filter /JBIG2Decode", "xx"), font), trailer))
	add("bad flate data", pdfOf(hostileOnePage(stream("/Filter /FlateDecode", "\x78\x9c not zlib"), font), trailer))
	add("predictor with a huge row", pdfOf(hostileOnePage(stream("/Filter /FlateDecode /DecodeParms << /Predictor 12 /Columns 2147483647 /Colors 255 /BitsPerComponent 16 >>",
		flate(t, []byte("BT (x) Tj ET"))), font), trailer))
	add("operand flood", pdfOf(hostileOnePage(stream("", strings.Repeat("1 ", 3_000_000)+"Tj"), font), trailer))
	add("string flood", pdfOf(hostileOnePage(stream("", "BT /F1 1 Tf "+strings.Repeat("(Avery Quinn ) Tj ", 400_000)+"ET"), font), trailer))
	add("graphics state flood", pdfOf(hostileOnePage(stream("", strings.Repeat("q ", 2_000_000)+strings.Repeat("Q ", 1_000_000)), font), trailer))
	add("dictionary stack flood", pdfOf(hostileOnePage(stream("", strings.Repeat("0 dict begin ", 300_000)+strings.Repeat("q Q ", 900_000)), font), trailer))
	add("postscript operators without a dictionary", pdfOf(hostileOnePage(stream("", "end end currentdict begin def pop"), font), trailer))
	add("CID font with a huge width range", pdfOf(hostileOnePage(stream("", "BT /F1 12 Tf <00410042> Tj ET"),
		"<< /Font << /F1 << /Type /Font /Subtype /Type0 /BaseFont /X /Encoding /Identity-H /DescendantFonts [<< /Type /Font /Subtype /CIDFontType2 /W [0 9223372036854775807 500 -9223372036854775808 [1 2 3]] /DW 1e308 >>] >> >> >>"), trailer))
	add("CID font with a long width list", pdfOf(hostileOnePage(stream("", "BT /F1 12 Tf <0041> Tj ET"),
		"<< /Font << /F1 << /Type /Font /Subtype /Type0 /Encoding /Identity-H /DescendantFonts [<< /W [0 ["+strings.Repeat("1 ", 1_000_000)+"]] >>] >> >> >>"), trailer))
	{
		var fonts strings.Builder
		var draw strings.Builder
		for i := range 5000 {
			fmt.Fprintf(&fonts, "/F%d << /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding << /Differences [0 %s] >> >> ", i, strings.Repeat("/a ", 200))
			fmt.Fprintf(&draw, "/F%d 1 Tf (x) Tj ", i)
		}
		add("five thousand fonts", pdfOf(hostileOnePage(stream("", "BT "+draw.String()+"ET"), "<< /Font << "+fonts.String()+">> >>"), trailer))
	}
	add("matrix of infinities", pdfOf(hostileOnePage(stream("", "1e308 1e308 1e308 1e308 1e308 1e308 cm BT /F1 1e308 Tf 1e308 Tz 1e308 TL (x) ' T* (y) Tj ET"), font), trailer))
	add("encrypted with odd parameters", pdfOf(append(hostileOnePage(text, font),
		"<< /Filter /Standard /V 99 /R 99 /Length 4096 /O <00> /U <00> /P -1 >>"), "<< /Size 6 /Root 1 0 R /Encrypt 5 0 R /ID [<00> <00>] >>"))
	add("no root", pdfOf([]string{"<< >>"}, "<< /Size 2 >>"))
	add("startxref past the end", []byte("%PDF-1.4\nstartxref\n99999999999\n%%EOF"))
	add("startxref negative", []byte("%PDF-1.4\nstartxref\n-1\n%%EOF"))
	return out
}

// goroutinesSettle waits up to wait for the goroutine count to fall to
// base, and returns the last count seen.
func goroutinesSettle(base int, wait time.Duration) int {
	deadline := time.Now().Add(wait)
	n := runtime.NumGoroutine()
	for n > base && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		runtime.GC()
		n = runtime.NumGoroutine()
	}
	return n
}

// TestHostilePDFs: every hostile PDF returns within its timeout plus a
// little, with a known error or well-formed text, and once all have run no
// reading goroutine is left behind.
func TestHostilePDFs(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	const timeout = 2 * time.Second
	base := runtime.NumGoroutine()
	for _, h := range hostilePDFs(t) {
		t.Run(h.name, func(t *testing.T) {
			if len(h.data) > MaxFileSize {
				t.Fatalf("fixture is %d bytes, over MaxFileSize", len(h.data))
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			start := time.Now()
			f, text, err := ExtractText(ctx, "Avery Quinn.pdf", h.data)
			took := time.Since(start)
			if took > timeout+time.Second {
				t.Errorf("returned after %v with a %v timeout", took, timeout)
			}
			checkResult(t, "Avery Quinn.pdf", f, text, err, took)
			t.Logf("%v in %v, %d bytes of text", err, took.Round(time.Millisecond), len(text))
		})
	}
	if n := goroutinesSettle(base, 10*time.Second); n > base {
		buf := make([]byte, 1<<20)
		buf = buf[:runtime.Stack(buf, true)]
		t.Errorf("%d goroutines left running after the hostile PDFs (%d before):\n%s", n-base, base, buf)
	}
}

// TestHostilePDFStopsAfterTimeout: once ExtractText gives up on a PDF, the
// goroutine reading it stops soon after, even mid-way through a slow page.
func TestHostilePDFStopsAfterTimeout(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	for _, h := range hostilePDFs(t) {
		switch h.name {
		case "dictionary stack flood", "operand flood", "flate bomb content", "page tree that holds itself", "3000 pages":
		default:
			continue
		}
		t.Run(h.name, func(t *testing.T) {
			base := runtime.NumGoroutine()
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			_, _, _ = ExtractText(ctx, "cv.pdf", h.data)
			start := time.Now()
			if n := goroutinesSettle(base, 10*time.Second); n > base {
				t.Errorf("reading goroutine still running %v after the timeout", time.Since(start))
			} else {
				t.Logf("stopped %v after the timeout", time.Since(start).Round(time.Millisecond))
			}
		})
	}
}

// TestHostileDocx: ZIP and XML tricks in a .docx return quickly with an
// error or well-formed text.
func TestHostileDocx(t *testing.T) {
	const head = `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`
	deep := head + strings.Repeat("<w:p>", 1001) + strings.Repeat("</w:p>", 1001) + "</w:body></w:document>"
	deeper := head + strings.Repeat("<x>", 1_000_000)
	wide := head + "<w:p " + strings.Repeat(`a="1" `, 1) + `b="` + strings.Repeat("x", 5<<20) + `">` + "</w:p></w:body></w:document>"
	manyAttrs := head + "<w:p " + func() string {
		var b strings.Builder
		for i := range 100_000 {
			fmt.Fprintf(&b, "a%d=\"\" ", i)
		}
		return b.String()
	}() + "/></w:body></w:document>"
	nsFlood := head + strings.Repeat(`<w:r xmlns:a="x" xmlns:b="y" xmlns:c="z">`, 900) + "</w:body></w:document>"
	laughs := `<?xml version="1.0"?><!DOCTYPE l [<!ENTITY a "aaaaaaaaaa"><!ENTITY b "&a;&a;&a;&a;&a;&a;&a;&a;&a;&a;"><!ENTITY c "&b;&b;&b;&b;&b;&b;&b;&b;&b;&b;">]>` +
		head + "<w:p><w:r><w:t>&c;&c;&c;&c;</w:t></w:r></w:p></w:body></w:document>"
	textFlood := head + strings.Repeat("<w:p><w:r><w:t>Avery Quinn </w:t><w:tab/><w:br/></w:r></w:p>", 300_000) + "</w:body></w:document>"
	bomb := zipWith(t, zip.Deflate, [2]string{documentPart, head + "<w:p><w:r><w:t>" + strings.Repeat(" ", 24<<20)})

	tests := []struct {
		name string
		data []byte
	}{
		{"nesting past the cap", zipWith(t, zip.Deflate, [2]string{documentPart, deep})},
		{"a million open elements", zipWith(t, zip.Deflate, [2]string{documentPart, deeper})},
		{"5 MB attribute", zipWith(t, zip.Deflate, [2]string{documentPart, wide})},
		{"100k attributes", zipWith(t, zip.Deflate, [2]string{documentPart, manyAttrs})},
		{"namespace flood", zipWith(t, zip.Deflate, [2]string{documentPart, nsFlood})},
		{"billion laughs", zipWith(t, zip.Deflate, [2]string{documentPart, laughs})},
		{"text flood", zipWith(t, zip.Deflate, [2]string{documentPart, textFlood})},
		{"24 MB of spaces", bomb},
		{"size that lies", lieAboutSize(t, bomb)},
		{"document.xml is a directory", zipWith(t, zip.Store, [2]string{documentPart + "/", ""})},
		{"encrypted entry flag", setFlag(zipWith(t, zip.Store, [2]string{documentPart, head + "</w:body></w:document>"}), 0x1)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if len(tt.data) > MaxFileSize {
				t.Skipf("fixture is %d bytes, over MaxFileSize", len(tt.data))
			}
			f, text, err, took := extract("Avery Quinn.docx", tt.data)
			checkResult(t, "Avery Quinn.docx", f, text, err, took)
			if took > fuzzTimeout+time.Second {
				t.Errorf("took %v", took)
			}
			t.Logf("%v in %v, %d bytes of text", err, took.Round(time.Millisecond), len(text))
		})
	}
}

// lieAboutSize rewrites every uncompressed size in a ZIP archive's central
// directory and local headers to 100 bytes, so the size check passes and
// only the read limit stops the inflation.
func lieAboutSize(t testing.TB, data []byte) []byte {
	t.Helper()
	out := bytes.Clone(data)
	for _, sig := range []struct {
		magic string
		at    int
	}{{"PK\x01\x02", 24}, {"PK\x03\x04", 22}} {
		for i := 0; ; {
			j := bytes.Index(out[i:], []byte(sig.magic))
			if j < 0 {
				break
			}
			p := i + j + sig.at
			if p+4 <= len(out) {
				copy(out[p:], []byte{100, 0, 0, 0})
			}
			i += j + 4
		}
	}
	return out
}

// setFlag sets a general-purpose flag bit on every central directory entry.
func setFlag(data []byte, bit byte) []byte {
	out := bytes.Clone(data)
	for i := 0; ; {
		j := bytes.Index(out[i:], []byte("PK\x01\x02"))
		if j < 0 {
			break
		}
		out[i+j+8] |= bit
		i += j + 4
	}
	return out
}

// hostilePeakHeap runs fn and returns roughly the most heap it had in use above
// what was in use before, sampling every 2 ms.
func hostilePeakHeap(fn func()) uint64 {
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	base, peak := ms.HeapInuse, ms.HeapInuse
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			peak = max(peak, m.HeapInuse)
			select {
			case <-stop:
				return
			case <-time.After(2 * time.Millisecond):
			}
		}
	}()
	fn()
	close(stop)
	<-done
	return peak - base
}

// TestPDFOperandFloodMemory: a tiny PDF must not make the reader hold
// hundreds of MiB.
//
// BUG: pdf.Interpret (github.com/ledongthuc/pdf) pushes every operand onto
// its stack before calling the operator callback, and interp.run
// (pdf.go) cannot cap that stack. A page whose content stream is 8 MiB of
// "[]" (under maxPageContent) deflates to an 8 KiB file and makes the
// reader hold about 640 MiB at once; "1 " or "()" floods reach about
// 480 MiB. Fix: lower maxPageContent to about 1 MiB (real resume pages use
// a few KiB to a few hundred KiB of content), and/or, in affordable, scan
// each stream once and skip it when a run of operands between two
// operators is longer than a few thousand.
func TestPDFOperandFloodMemory(t *testing.T) {
	data := pdfOf(hostileOnePage(stream("/Filter /FlateDecode", flate(t, bytes.Repeat([]byte("[]"), (8<<20)/2-1))), font), "<< /Size 5 /Root 1 0 R >>")
	if len(data) > 64<<10 {
		t.Fatalf("fixture is %d bytes", len(data))
	}
	peak := hostilePeakHeap(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, _, _ = ExtractText(ctx, "cv.pdf", data)
	})
	if peak > 256<<20 {
		t.Errorf("a %d KiB PDF made the reader hold %d MiB", len(data)>>10, peak>>20)
	}
}
