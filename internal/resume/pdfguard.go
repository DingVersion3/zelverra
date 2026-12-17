package resume

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"io"
)

// Limits on what the PDF library may be made to hold. Each one is far
// above what a real resume needs; together they keep the extra memory used
// to read any file of up to MaxFileSize to a few tens of megabytes.
const (
	// maxXrefEntries caps the entries any one cross-reference section,
	// /Size or /Index may declare, and maxXrefTotal caps them across the
	// file. The library stores about 32 bytes per entry, and a compressed
	// cross-reference stream can declare millions in a few kilobytes.
	// Resumes have hundreds of objects.
	maxXrefEntries = 100_000
	maxXrefTotal   = 200_000

	// maxPDFRun caps how many values in a row may come without an operator
	// or other keyword. Any array or dictionary the library parses ends
	// at the first such keyword (it is an error inside one), so this bounds
	// every array and dictionary, wherever the library starts parsing, to
	// about 2 MB of memory.
	maxPDFRun = 65_536
	// maxPDFString caps a string or comment, in bytes. Parsing from inside
	// one sees its bytes as tokens, so this also bounds what a string can
	// hide from the run count above.
	maxPDFString = 256 << 10
	// maxPDFToken caps a name, number or keyword, in bytes.
	maxPDFToken = 1 << 20

	// maxContentOperands caps the values held for one content operator,
	// counting those inside arrays and dictionaries. A text line's TJ
	// array has a few hundred.
	maxContentOperands = 8192
	// maxPageTokens and maxDocTokens cap the tokens interpreted per page
	// and per document. A resume page has a few thousand.
	maxPageTokens = 1_000_000
	maxDocTokens  = 4_000_000

	// maxCMapTokens caps a ToUnicode map's tokens. The library keeps every
	// operand of a map until it ends, so the cap is on all of them. Large
	// CJK fonts need tens of thousands. maxCMapBegins caps its "begin"
	// operators, each of which the library searches on every keyword.
	maxCMapTokens = 100_000
	maxCMapBegins = 64

	// maxDecoded caps the decompressed size of any stream the library
	// reads; no content stream may be larger anyway (maxPageContent).
	// maxPredicted caps a stream that may go through the PNG predictor,
	// whose output the checks cannot see. maxFilterChain is how many
	// FlateDecode filters in a row are followed.
	maxDecoded     = maxPageContent
	maxPredicted   = 1 << 20
	maxFilterChain = 4

	// ctxCheckTokens is how many tokens a scan reads between checks of
	// the context.
	ctxCheckTokens = 1 << 16
)

// preflightPDF checks the raw file before the library parses it: that its
// cross-reference sections declare a bounded number of entries, that no
// run of values is longer than maxPDFRun anywhere in it, and that it uses
// nothing the later checks cannot see through. It returns errPassword,
// errUnreadable or nil.
func preflightPDF(ctx context.Context, data []byte) error {
	names, err := scanXrefSizes(data)
	if err != nil {
		return errUnreadable
	}
	switch {
	case names.ascii85:
		// The checks on decoded streams do not decode ASCII85, and no
		// current writer uses it.
		return errUnreadable
	case names.encrypt && names.objStm:
		// Object streams in an encrypted file are decrypted inside the
		// library, out of reach of the checks on decoded streams.
		return errPassword
	}
	if err := scanRun(ctx, bytes.NewReader(data)); err != nil {
		if ctx.Err() != nil {
			return &timeoutError{ctx.Err()}
		}
		return errUnreadable
	}
	return nil
}

// pdfNames records names the preflight looks for.
type pdfNames struct {
	ascii85, encrypt, objStm bool
}

// scanXrefSizes reads every name in data, starting at every "/" byte
// whatever surrounds it, since the library may start parsing anywhere a
// cross-reference offset points. It checks each /Size and /Index, and
// each plain cross-reference table at every "xref" in data, against
// maxXrefEntries and maxXrefTotal.
func scanXrefSizes(data []byte) (pdfNames, error) {
	var names pdfNames
	src := bytes.NewReader(nil)
	lex := newPDFLexer(src)
	total := int64(0)
	add := func(n int64) error {
		if n < 0 || n > maxXrefEntries {
			return errTooComplex
		}
		if total += n; total > maxXrefTotal {
			return errTooComplex
		}
		return nil
	}
	for i := bytes.IndexByte(data, '/'); i >= 0; {
		src.Reset(data[i+1:])
		lex.textLen = 0
		if lex.name() == tokName && lex.textLen <= keepText {
			switch lex.word() {
			case "ASCII85Decode":
				names.ascii85 = true
			case "Encrypt":
				names.encrypt = true
			case "ObjStm":
				names.objStm = true
			case "Size":
				if lex.next() == tokNumber {
					if n, ok := lex.integer(); ok {
						if err := add(n); err != nil {
							return names, err
						}
					}
				}
			case "Index":
				if err := addIndex(lex, add); err != nil {
					return names, err
				}
			}
		}
		j := bytes.IndexByte(data[i+1:], '/')
		if j < 0 {
			break
		}
		i += 1 + j
	}
	for i := 0; ; {
		j := bytes.Index(data[i:], []byte("xref"))
		if j < 0 {
			break
		}
		i += j + len("xref")
		if i < len(data) && !isPDFSpace(data[i]) && !isPDFDelim(data[i]) {
			continue
		}
		src.Reset(data[i:])
		if err := addXrefTable(lex, add); err != nil {
			return names, err
		}
	}
	return names, nil
}

// addIndex reads an /Index array, [first count first count ...], and adds
// its counts. The library ignores an /Index that is not a direct array of
// integers.
func addIndex(lex *pdfLexer, add func(int64) error) error {
	if lex.next() != tokOpen || !lex.is("[") {
		return nil
	}
	for i := 0; i < maxPDFRun; i++ {
		if lex.next() != tokNumber {
			return nil
		}
		n, ok := lex.integer()
		if !ok {
			return nil
		}
		if i%2 == 1 {
			if err := add(n); err != nil {
				return err
			}
		}
	}
	return errTooComplex
}

// addXrefTable reads the subsections of a plain cross-reference table the
// way the library does, adding each one's entry count, until "trailer" or
// anything the library would reject.
func addXrefTable(lex *pdfLexer, add func(int64) error) error {
	for {
		if lex.next() != tokNumber {
			return nil
		}
		if _, ok := lex.integer(); !ok {
			return nil
		}
		if lex.next() != tokNumber {
			return nil
		}
		n, ok := lex.integer()
		if !ok || n < 0 {
			return nil
		}
		if err := add(n); err != nil {
			return err
		}
		for range n {
			if lex.next() != tokNumber || lex.next() != tokNumber || lex.next() != tokKeyword || !(lex.is("n") || lex.is("f")) {
				return nil
			}
		}
	}
}

// scanRun reads r as PDF tokens and fails if more than maxPDFRun values
// come in a row without a keyword, or a token is over its length limit.
//
// The library parses objects wherever the file's offsets point, so this
// does not follow its grammar. It relies on this: inside an array or
// dictionary, any keyword other than null, R, obj, endobj or stream makes
// the library fail, so no array or dictionary, wherever it starts, holds
// more than one run. A parse that starts inside a string or comment sees
// other tokens there, but no more than maxPDFString bytes of them.
func scanRun(ctx context.Context, r io.Reader) error {
	lex := newPDFLexer(bufio.NewReader(r))
	run := 0
	for n := 1; ; n++ {
		if n%ctxCheckTokens == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		switch lex.next() {
		case tokEOF:
			if lex.over {
				return errTooComplex
			}
			return nil
		case tokKeyword:
			if lex.is("null") || lex.is("R") || lex.is("obj") || lex.is("endobj") || lex.is("stream") {
				run++
			} else {
				run = 0
			}
		case tokBad:
			run = 0
		default:
			run++
		}
		if run > maxPDFRun {
			return errTooComplex
		}
	}
}

// contentScan counts what the content interpreter (pdf.Interpret, as run
// by interp) would hold for a page's content, following its grammar: the
// operands of each operator, values inside arrays and dictionaries
// included. An operator pops every operand (see popArgs), but a keyword
// inside an array or dictionary only makes that one operand fail to
// parse, so the operands before it stay.
type contentScan struct {
	bytes, tokens int64
}

// frame is an array or dictionary being parsed.
type frame struct {
	dict    bool
	wantKey bool // in a dictionary: the next token is a key
}

// scan reads r, a page's content streams joined as Interpret joins them,
// and fails when the content is longer than maxBytes, has more than
// maxTokens tokens, or holds more than maxContentOperands values for one
// operator. It also refuses the PostScript dictionary operators, which
// make Interpret keep values without bound and have no place in a page.
// s.bytes and s.tokens are what the content used.
func (s *contentScan) scan(ctx context.Context, r io.Reader, maxBytes, maxTokens int64) error {
	cr := &countReader{r: r, max: maxBytes}
	lex := newPDFLexer(bufio.NewReader(cr))
	operands := 0
	var stack []frame
	for {
		if s.tokens%ctxCheckTokens == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		k := lex.next()
		switch {
		case cr.over || lex.over:
			return errTooComplex
		case cr.err != nil:
			return errUnreadable // a broken stream
		case k == tokEOF:
			s.bytes = cr.n
			return nil
		}
		if s.tokens++; s.tokens > maxTokens {
			return errTooComplex
		}
		if len(stack) == 0 {
			switch {
			case k == tokBad:
				// Interpret panics here, which ends the page.
				s.bytes = cr.n
				return nil
			case k == tokKeyword && !lex.is("null"):
				switch lex.word() {
				case "dict", "currentdict", "begin", "end", "def", "pop":
					return errTooComplex
				}
				operands = 0 // an operator
				continue
			case k == tokOpen:
				stack = append(stack, frame{dict: lex.is("<<"), wantKey: lex.is("<<")})
			}
			// Anything else, a stray closing bracket too, is one operand.
		} else {
			top := &stack[len(stack)-1]
			switch {
			case top.dict && top.wantKey:
				switch {
				case k == tokClose && lex.is(">>"):
					stack = stack[:len(stack)-1]
					continue
				case k == tokName:
					top.wantKey = false
				default:
					stack = stack[:0] // not a key: the operand fails
					continue
				}
			case !top.dict && k == tokClose && lex.is("]"):
				stack = stack[:len(stack)-1]
				continue
			case k == tokBad, k == tokKeyword && !lex.is("null"):
				stack = stack[:0] // the operand fails
				continue
			default:
				// A value. A closing bracket that closes nothing here is
				// read as null.
				top.wantKey = top.dict
				if k == tokOpen {
					stack = append(stack, frame{dict: lex.is("<<"), wantKey: lex.is("<<")})
				}
			}
		}
		if operands++; operands > maxContentOperands {
			return errTooComplex
		}
	}
}

// scanCMap checks a ToUnicode map, read through r, before the library
// interprets it: at most maxCMap bytes, maxCMapTokens tokens and
// maxCMapBegins "begin" operators.
func scanCMap(ctx context.Context, r io.Reader) error {
	cr := &countReader{r: r, max: maxCMap}
	lex := newPDFLexer(bufio.NewReader(cr))
	begins := 0
	for n := 0; ; n++ {
		if n%ctxCheckTokens == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		k := lex.next()
		switch {
		case cr.over || lex.over || n > maxCMapTokens:
			return errTooComplex
		case cr.err != nil:
			return errUnreadable
		case k == tokEOF:
			return nil
		case k == tokKeyword && lex.is("begin"):
			if begins++; begins > maxCMapBegins {
				return errTooComplex
			}
		}
	}
}

// countReader counts the bytes read through it and fails past max.
type countReader struct {
	r    io.Reader
	n    int64
	max  int64
	over bool
	err  error // a read error other than io.EOF
}

func (c *countReader) Read(p []byte) (int, error) {
	if c.over {
		return 0, errTooComplex
	}
	n, err := c.r.Read(p)
	c.n += int64(n)
	if c.n > c.max {
		c.over = true
		return n, errTooComplex
	}
	if err != nil && !errors.Is(err, io.EOF) {
		c.err = err
	}
	return n, err
}

// guardReaderAt is the file as the library sees it. Every read fails once
// ctx is done, so an abandoned parse stops soon after the caller has given
// up on it. And before the library first reads at an offset that starts
// a compressed stream, the stream is decompressed here and checked: the
// library parses object streams, at offsets of the file's choosing, from
// data that is never in the file itself.
type guardReaderAt struct {
	ctx     context.Context
	data    []byte
	checked map[int64]error
}

func newGuardReaderAt(ctx context.Context, data []byte) *guardReaderAt {
	return &guardReaderAt{ctx: ctx, data: data, checked: map[int64]error{}}
}

func (g *guardReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if err := g.ctx.Err(); err != nil {
		return 0, err
	}
	if off < 0 || off >= int64(len(g.data)) {
		return 0, io.EOF
	}
	err, ok := g.checked[off]
	if !ok {
		err = g.checkStream(off)
		g.checked[off] = err
	}
	if err != nil {
		return 0, err
	}
	n := copy(p, g.data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// checkStream checks the data at off if it starts a zlib stream. Every
// stream the library decompresses starts with one, wherever it is, and
// the library reads a stream from its start. FlateDecode filters may be
// chained, so the output is checked again while it too starts a zlib
// stream, and a chain longer than maxFilterChain is refused. Each output
// must pass the same run check as the raw file, and must not name
// ASCII85Decode.
func (g *guardReaderAt) checkStream(off int64) error {
	src := g.data[off:]
	for depth := 1; depth <= maxFilterChain; depth++ {
		r := inflateChain(src, depth)
		if r == nil {
			return nil
		}
		if err := checkDecoded(g.ctx, r); err != nil {
			return err
		}
	}
	if inflateChain(src, maxFilterChain+1) != nil {
		return errTooComplex
	}
	return nil
}

// inflateChain returns src inflated depth times, or nil if src, or one of
// the outputs before the last, does not start with a zlib header.
func inflateChain(src []byte, depth int) io.Reader {
	var r io.Reader = bytes.NewReader(src)
	for range depth {
		br := bufio.NewReader(r)
		h, err := br.Peek(2)
		if err != nil || !zlibHeader(h[0], h[1]) {
			return nil
		}
		zr, err := zlib.NewReader(br)
		if err != nil {
			return nil
		}
		r = zr
	}
	return r
}

// zlibHeader reports whether a and b start a zlib stream that the zlib
// package will read: deflate with a window of at most 32 KB, a valid check
// value, and no preset dictionary.
func zlibHeader(a, b byte) bool {
	return a&0x0f == 8 && a>>4 <= 7 && (uint16(a)<<8|uint16(b))%31 == 0 && b&0x20 == 0
}

// checkDecoded checks one decompressed stream. A stream that may be
// PNG-predicted (its first row's tag byte is 2) is decoded further by the
// library in a way that cannot be undone here without knowing its width,
// so its size alone bounds it, and it may not hide yet another zlib stream.
// A stream that cannot be decompressed is left to the library to fail on.
func checkDecoded(ctx context.Context, r io.Reader) error {
	br := bufio.NewReader(r)
	limit := int64(maxDecoded)
	if h, _ := br.Peek(4); len(h) > 0 && h[0] == 2 {
		limit = maxPredicted
		// The first two bytes after the predictor: the row's own bytes,
		// or, one column wide, the first byte and its sum with the next.
		if len(h) >= 3 && zlibHeader(h[1], h[2]) || len(h) >= 4 && zlibHeader(h[1], h[1]+h[3]) {
			return errTooComplex
		}
	}
	cr := &countReader{r: br, max: limit}
	w := &nameWatch{}
	err := scanRun(ctx, io.TeeReader(cr, w))
	w.end()
	switch {
	case cr.over, w.found, errors.Is(err, errTooComplex):
		return errTooComplex
	case err != nil:
		return err
	}
	return nil
}

// nameWatch reads bytes and records whether any name, starting at any "/"
// byte, is /ASCII85Decode.
type nameWatch struct {
	in    bool // inside a name
	hex   int  // hex digits of a #xx escape still to come
	hexv  int
	buf   [len("ASCII85Decode")]byte
	n     int
	found bool
}

func (w *nameWatch) Write(p []byte) (int, error) {
	for _, c := range p {
		w.feed(c)
	}
	return len(p), nil
}

func (w *nameWatch) feed(c byte) {
	if c == '/' {
		w.end()
		w.in, w.n, w.hex = true, 0, 0
		return
	}
	if !w.in {
		return
	}
	if w.hex > 0 {
		d := unhexPDF(c)
		if d < 0 {
			w.in = false // the library rejects the name
			return
		}
		w.hexv = w.hexv<<4 | d
		if w.hex--; w.hex > 0 {
			return
		}
		c = byte(w.hexv)
	} else {
		if isPDFDelim(c) || isPDFSpace(c) {
			w.end()
			return
		}
		if c == '#' {
			w.hex, w.hexv = 2, 0
			return
		}
	}
	if w.n < len(w.buf) {
		w.buf[w.n] = c
	}
	w.n++
}

func (w *nameWatch) end() {
	if w.in && w.n == len(w.buf) && string(w.buf[:]) == "ASCII85Decode" {
		w.found = true
	}
	w.in = false
}
