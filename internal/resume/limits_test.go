package resume

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Hostile files are built here, in code, so no binary fixture is
// committed. Each is small or at most MaxFileSize, yet without the parsing
// limits it made the readers hold hundreds of megabytes.

// hostileHeapBudget is the most extra heap a hostile file may use while it
// is read. The limits in pdf.go, pdfguard.go and docx.go are chosen to keep
// it well under this.
const hostileHeapBudget = 48 << 20

// peakHeap runs f and returns the highest heap in use while it ran, above
// what was in use before. A sampler reads the heap every millisecond, so a
// short spike can be missed, but a parser holding a large structure cannot.
//
// The collector runs often while it measures (GOGC 10), so the reading
// follows what the parser holds rather than garbage the collector has not
// reached yet, which grows with whatever earlier tests left on the heap.
func peakHeap(f func()) uint64 {
	defer debug.SetGCPercent(debug.SetGCPercent(10))
	runtime.GC()
	var base runtime.MemStats
	runtime.ReadMemStats(&base)
	var peak atomic.Uint64
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		var m runtime.MemStats
		for {
			runtime.ReadMemStats(&m)
			if m.HeapAlloc > peak.Load() {
				peak.Store(m.HeapAlloc)
			}
			select {
			case <-stop:
				return
			case <-time.After(time.Millisecond):
			}
		}
	}()
	f()
	close(stop)
	<-done
	if p := peak.Load(); p > base.HeapAlloc {
		return p - base.HeapAlloc
	}
	return 0
}

// checkBounded reads data and fails the test if the read used more than
// hostileHeapBudget of heap, took too long or panicked.
func checkBounded(t *testing.T, name string, data []byte) {
	t.Helper()
	if len(data) > MaxFileSize {
		t.Fatalf("%s: test file is %d bytes, over MaxFileSize", name, len(data))
	}
	var err error
	start := time.Now()
	used := peakHeap(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_, _, err = ExtractText(ctx, name, data)
	})
	took := time.Since(start)
	t.Logf("%s: %d KB file, +%d MiB heap, %s, err %v", name, len(data)>>10, used>>20, took.Round(time.Millisecond), err)
	if used > hostileHeapBudget {
		t.Errorf("%s: used %d MiB of heap, budget %d MiB", name, used>>20, hostileHeapBudget>>20)
	}
}

func deflate(b []byte) []byte {
	var out bytes.Buffer
	w, _ := zlib.NewWriterLevel(&out, zlib.BestSpeed)
	w.Write(b)
	w.Close()
	return out.Bytes()
}

// pdfObjects builds a PDF with a classic cross-reference table from object
// bodies, numbered from 1. Object 1 must be the catalog.
func pdfObjects(objs ...[]byte) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n", i+1)
		b.Write(o)
		b.WriteString("\nendobj\n")
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

// pdfStream is a stream object's body.
func pdfStream(dict string, data []byte) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "<< %s /Length %d >>\nstream\n", dict, len(data))
	b.Write(data)
	b.WriteString("\nendstream")
	return b.Bytes()
}

// onePage builds a one-page PDF whose page draws content with Helvetica.
// pageExtra is added to the page dictionary.
func onePage(content []byte, filter, pageExtra string) []byte {
	return pdfObjects(
		[]byte("<< /Type /Catalog /Pages 2 0 R >>"),
		[]byte("<< /Type /Pages /Kids [4 0 R] /Count 1 >>"),
		[]byte("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>"),
		[]byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents 5 0 R "+pageExtra+" >>"),
		pdfStream(filter, content),
	)
}

// repeatTo repeats unit until the result is about n bytes long.
func repeatTo(unit string, n int) []byte {
	return bytes.Repeat([]byte(unit), n/len(unit))
}

// withXrefStream builds a PDF 1.5 file whose cross-reference table is a
// stream, so objects can live inside object streams. raw holds the
// objects stored directly, numbered from 1; packed holds objects stored in
// one object stream, numbered after raw and the object stream itself.
// streamFilter is the object stream's /Filter, and encode makes its data.
func withXrefStream(raw [][]byte, packed [][]byte, streamFilter string, encode func([]byte) []byte) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.5\n")
	type entry struct{ typ, a, c int }
	entries := []entry{{0, 0, 65535}}
	for i, o := range raw {
		entries = append(entries, entry{1, b.Len(), 0})
		fmt.Fprintf(&b, "%d 0 obj\n", i+1)
		b.Write(o)
		b.WriteString("\nendobj\n")
	}
	stmID := len(raw) + 1
	if len(packed) > 0 {
		var head, body bytes.Buffer
		for i, o := range packed {
			fmt.Fprintf(&head, "%d %d ", stmID+1+i, body.Len())
			body.Write(o)
			body.WriteByte('\n')
		}
		plain := append(head.Bytes(), body.Bytes()...)
		data := encode(plain)
		entries = append(entries, entry{1, b.Len(), 0})
		fmt.Fprintf(&b, "%d 0 obj\n", stmID)
		b.Write(pdfStream(fmt.Sprintf("/Type /ObjStm /N %d /First %d %s", len(packed), head.Len(), streamFilter), data))
		b.WriteString("\nendobj\n")
		for i := range packed {
			entries = append(entries, entry{2, stmID, i})
		}
	}
	xrefID := len(entries)
	entries = append(entries, entry{1, b.Len(), 0})
	var rows bytes.Buffer
	prev := make([]byte, 7)
	for _, e := range entries {
		row := []byte{byte(e.typ), byte(e.a >> 24), byte(e.a >> 16), byte(e.a >> 8), byte(e.a), byte(e.c >> 8), byte(e.c)}
		// PNG Up predictor, as most writers use for cross-reference streams.
		rows.WriteByte(2)
		for i := range row {
			rows.WriteByte(row[i] - prev[i])
		}
		prev = row
	}
	fmt.Fprintf(&b, "%d 0 obj\n", xrefID)
	b.Write(pdfStream(fmt.Sprintf("/Type /XRef /Size %d /W [1 4 2] /Root 1 0 R /Filter /FlateDecode /DecodeParms << /Predictor 12 /Columns 7 >>", len(entries)), deflate(rows.Bytes())))
	fmt.Fprintf(&b, "\nendobj\nstartxref\n%d\n%%%%EOF\n", entries[xrefID].a)
	return b.Bytes()
}

// bombPDF is a PDF whose page dictionary names object 6, kept in an object
// stream, as its resources; object 6 is a huge array once decoded.
func bombPDF(filter string, encode func([]byte) []byte, elements int) []byte {
	return withXrefStream(
		[][]byte{
			[]byte("<< /Type /Catalog /Pages 2 0 R >>"),
			[]byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
			[]byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources 6 0 R /Contents 4 0 R >>"),
			pdfStream("", []byte("BT /F1 12 Tf 72 720 Td (Avery Quinn) Tj ET")),
		},
		[][]byte{append(append([]byte("["), bytes.Repeat([]byte("1 "), elements)...), ']')},
		filter, encode)
}

func TestPDFHostileFilesStayBounded(t *testing.T) {
	flood := deflate(repeatTo("1 ", maxPageContent-64))
	tests := []struct {
		name  string
		build func() []byte
	}{
		{"operand flood.pdf", func() []byte {
			// A content stream of numbers with no operator: every one
			// stays on the interpreter's stack.
			return onePage(flood, "/Filter /FlateDecode", "")
		}},
		{"operand flood on 50 pages.pdf", func() []byte {
			objs := [][]byte{
				[]byte("<< /Type /Catalog /Pages 2 0 R >>"),
				nil,
				pdfStream("/Filter /FlateDecode", flood),
			}
			var kids []string
			for i := range 50 {
				kids = append(kids, fmt.Sprintf("%d 0 R", 4+i))
				objs = append(objs, []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 3 0 R >>"))
			}
			objs[1] = fmt.Appendf(nil, "<< /Type /Pages /Kids [%s] /Count 50 >>", strings.Join(kids, " "))
			return pdfObjects(objs...)
		}},
		{"operand flood split over 250 parts.pdf", func() []byte {
			// Each part is small; joined they are one long run.
			part := pdfStream("", repeatTo("1 ", 16000))
			refs := strings.Repeat("4 0 R ", 250)
			return pdfObjects(
				[]byte("<< /Type /Catalog /Pages 2 0 R >>"),
				[]byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
				[]byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents ["+refs+"] >>"),
				part,
			)
		}},
		{"operand flood behind broken arrays.pdf", func() []byte {
			// An operator inside an array only breaks the array; the
			// numbers before it stay on the stack.
			return onePage(deflate(repeatTo(strings.Repeat("1 ", 2000)+"[ Tj ] ", maxPageContent-64)), "/Filter /FlateDecode", "")
		}},
		{"string flood.pdf", func() []byte {
			return onePage(deflate(append(append([]byte("("), repeatTo("a", maxPageContent-64)...), ')')), "/Filter /FlateDecode", "")
		}},
		{"dictionary flood.pdf", func() []byte {
			// "def" fills a dictionary that the interpreter keeps.
			c := []byte("0 dict begin ")
			for i := 0; len(c) < maxPageContent-64; i++ {
				c = append(strconv.AppendInt(append(c, "/k"...), int64(i), 10), " 1 def "...)
			}
			return onePage(deflate(c), "/Filter /FlateDecode", "")
		}},
		{"huge xref stream.pdf", func() []byte {
			// The cross-reference stream claims 8 million entries.
			const n = 1<<23 - 2
			z := deflate(make([]byte, 5*n))
			var b bytes.Buffer
			b.WriteString("%PDF-1.5\n")
			off := b.Len()
			fmt.Fprintf(&b, "1 0 obj\n<< /Type /XRef /Size %d /W [1 2 2] /Root 1 0 R /Filter /FlateDecode /Length %d >>\nstream\n", n, len(z))
			b.Write(z)
			fmt.Fprintf(&b, "\nendstream\nendobj\nstartxref\n%d\n%%%%EOF\n", off)
			return b.Bytes()
		}},
		{"huge xref stream index.pdf", func() []byte {
			// A small /Size, but /Index asks for 8 million entries.
			const n = 1<<23 - 2
			z := deflate(make([]byte, 5*n))
			var b bytes.Buffer
			b.WriteString("%PDF-1.5\n")
			off := b.Len()
			fmt.Fprintf(&b, "1 0 obj\n<< /Type /XRef /Size 2 /Index [0 %d] /W [1 2 2] /Root 1 0 R /Filter /FlateDecode /Length %d >>\nstream\n", n, len(z))
			b.Write(z)
			fmt.Fprintf(&b, "\nendstream\nendobj\nstartxref\n%d\n%%%%EOF\n", off)
			return b.Bytes()
		}},
		{"huge xref table.pdf", func() []byte {
			// A plain cross-reference table of 1.5 million short entries.
			const n = 1_500_000
			var b bytes.Buffer
			b.WriteString("%PDF-1.4\n")
			xref := b.Len()
			fmt.Fprintf(&b, "xref\n0 %d\n", n)
			b.Write(bytes.Repeat([]byte("0 0 n\n"), n))
			fmt.Fprintf(&b, "trailer\n<< /Size 1 >>\nstartxref\n%d\n%%%%EOF\n", xref)
			return b.Bytes()
		}},
		{"huge xref stream and operand flood.pdf", func() []byte {
			objs := [][]byte{
				[]byte("<< /Type /Catalog /Pages 2 0 R >>"),
				[]byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
				[]byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R >>"),
				pdfStream("/Filter /FlateDecode", flood),
			}
			var b bytes.Buffer
			b.WriteString("%PDF-1.5\n")
			var offs []int
			for i, o := range objs {
				offs = append(offs, b.Len())
				fmt.Fprintf(&b, "%d 0 obj\n", i+1)
				b.Write(o)
				b.WriteString("\nendobj\n")
			}
			xrefID, xrefOff := len(objs)+1, b.Len()
			const n = 1<<23 - 2
			var xr bytes.Buffer
			put := func(typ byte, off int) {
				xr.Write([]byte{typ, byte(off >> 24), byte(off >> 16), byte(off >> 8), byte(off), 0, 0})
			}
			put(0, 0)
			for _, o := range offs {
				put(1, o)
			}
			put(1, xrefOff)
			for i := xrefID + 1; i < n; i++ {
				put(0, 0)
			}
			z := deflate(xr.Bytes())
			fmt.Fprintf(&b, "%d 0 obj\n<< /Type /XRef /Size %d /W [1 4 2] /Root 1 0 R /Filter /FlateDecode /Length %d >>\nstream\n", xrefID, n, len(z))
			b.Write(z)
			fmt.Fprintf(&b, "\nendstream\nendobj\nstartxref\n%d\n%%%%EOF\n", xrefOff)
			return b.Bytes()
		}},
		{"huge array.pdf", func() []byte {
			// No compression: an array as large as the file allows.
			junk := append(append([]byte("/Junk ["), repeatTo("1 ", MaxFileSize-4096)...), ']')
			return onePage([]byte("BT /F1 12 Tf 72 720 Td (Avery Quinn) Tj ET"), "", string(junk))
		}},
		{"huge dictionary.pdf", func() []byte {
			d := []byte("/Junk << ")
			for i := 0; len(d) < MaxFileSize-4096; i++ {
				d = append(strconv.AppendInt(append(d, "/k"...), int64(i), 10), " 1 "...)
			}
			return onePage([]byte("BT /F1 12 Tf 72 720 Td (Avery Quinn) Tj ET"), "", string(d)+">>")
		}},
		{"string hidden in a comment.pdf", func() []byte {
			// Read in order, this is a comment and then keywords. But
			// object 3's offset points inside the comment, where a string
			// starts that runs to the end of the file.
			data := pdfObjects(
				[]byte("<< /Type /Catalog /Pages 2 0 R >>"),
				[]byte("<< /Type /Pages /Kids [4 0 R] /Count 1 >>"),
				[]byte("null"),
				[]byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources 3 0 R >>"),
				append([]byte("null %("), repeatTo("\na ", MaxFileSize-4096)...),
			)
			at := bytes.Index(data, []byte("%(")) + 1
			obj3 := bytes.Index(data, []byte("3 0 obj"))
			return bytes.Replace(data, fmt.Appendf(nil, "%010d 00000 n \n", obj3), fmt.Appendf(nil, "%010d 00000 n \n", at), 1)
		}},
		{"object stream bomb.pdf", func() []byte {
			// 20 KB on disk, 32 MB of array once decompressed.
			return bombPDF("/Filter /FlateDecode", deflate, 16<<20)
		}},
		{"double compressed object stream bomb.pdf", func() []byte {
			return bombPDF("/Filter [/FlateDecode /FlateDecode]", func(b []byte) []byte { return deflate(deflate(b)) }, 8<<20)
		}},
		{"object stream bomb behind a predictor.pdf", func() []byte {
			// The PNG Up predictor turns rows of small differences into
			// the array, so the decompressed bytes do not look like it.
			return bombPDF("/Filter /FlateDecode /DecodeParms << /Predictor 12 /Columns 1 >>", func(b []byte) []byte {
				var rows bytes.Buffer
				var prev byte
				for _, c := range b {
					rows.WriteByte(2)
					rows.WriteByte(c - prev)
					prev = c
				}
				return deflate(rows.Bytes())
			}, 4<<20)
		}},
		{"cmap flood.pdf", func() []byte {
			cmap := deflate(repeatTo("<00> ", maxCMap-64))
			return pdfObjects(
				[]byte("<< /Type /Catalog /Pages 2 0 R >>"),
				[]byte("<< /Type /Pages /Kids [4 0 R] /Count 1 >>"),
				[]byte("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /ToUnicode 6 0 R >>"),
				[]byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents 5 0 R >>"),
				pdfStream("", []byte("BT /F1 12 Tf 72 720 Td (Avery Quinn) Tj ET")),
				pdfStream("/Filter /FlateDecode", cmap),
			)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { checkBounded(t, tt.name, tt.build()) })
	}
}

// TestPDFObjectStreams reads a PDF laid out the way most current writers
// save one: a compressed cross-reference stream with a predictor, and
// objects packed into an object stream. The limits must not get in its way.
func TestPDFObjectStreams(t *testing.T) {
	content := deflate([]byte("BT /F1 12 Tf 72 720 Td 14 TL (Avery Quinn) Tj T* (avery.quinn@example.com) Tj T* [(Go, ) -250 (SQL)] TJ ET"))
	// Objects 1 to 3 are stored directly, 4 is the object stream, and the
	// page (5) and its font (6) are packed inside it.
	data := withXrefStream(
		[][]byte{
			[]byte("<< /Type /Catalog /Pages 2 0 R >>"),
			[]byte("<< /Type /Pages /Kids [5 0 R] /Count 1 >>"),
			pdfStream("/Filter /FlateDecode", content),
		},
		[][]byte{
			[]byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 6 0 R >> >> /Contents 3 0 R >>"),
			[]byte("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>"),
		},
		"/Filter /FlateDecode", deflate)
	f, text, err := ExtractText(context.Background(), "cv.pdf", data)
	if err != nil || f != FormatPDF {
		t.Fatalf("ExtractText = %q, %q, %v", f, text, err)
	}
	want := "Avery Quinn\navery.quinn@example.com\nGo, SQL"
	if text != want {
		t.Errorf("text = %q, want %q", text, want)
	}
}
