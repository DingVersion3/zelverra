package resume

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"strings"

	"github.com/ledongthuc/pdf"
)

// Limits on reading a PDF.
const (
	// maxPDFPages is the most pages read. A resume or cover letter is a
	// few pages long.
	maxPDFPages = 50
	// maxPageContent caps the decompressed content streams of one page,
	// form XObjects included. A stream over the budget is skipped.
	maxPageContent = 8 << 20
	// maxDocContent caps the decompressed content streams of the document.
	maxDocContent = 40 << 20
	// maxCMap caps a font's decompressed ToUnicode map; a font with a
	// larger one is read without it.
	maxCMap = 1 << 20
	// maxFonts is the most fonts loaded per resource dictionary.
	maxFonts = 256
	// maxStreamParts is the most streams a page's /Contents array may join.
	// The library opens all of them at once, each with a 32 KB window.
	maxStreamParts = 256
	// maxFormDepth and maxFormCalls bound form XObjects drawn within a
	// page, nested and in total.
	maxFormDepth = 8
	maxFormCalls = 200
	// maxStateDepth caps the saved graphics states (q without Q).
	maxStateDepth = 256
	// maxWidths caps the glyph widths read from a CID font's /W array.
	maxWidths = 1 << 16
	// maxDifferences caps a font's /Differences array, which the library
	// searches for every character it decodes. A full one has about 300
	// entries.
	maxDifferences = 512
	// rawTextCap is how much raw text is collected before stopping; the
	// normalised text is cut to MaxTextLen afterwards.
	rawTextCap = 2 * MaxTextLen
	// ctxCheckEvery is how many content operators run between checks of
	// the context.
	ctxCheckEvery = 1024
)

// errStopped is panicked inside the content interpreter to stop it early;
// the value says why.
type errStopped struct{ err error }

// errTextFull stops reading once rawTextCap is reached.
var errTextFull = errors.New("enough text")

// extractPDF returns the text of a PDF, page by page.
//
// The PDF library cannot be interrupted while it parses the file's
// structure and may loop or panic on malformed input, so the parse runs in
// its own goroutine with a recover, and extractPDF returns as soon as ctx
// is done. The goroutine is then abandoned, but not left to run on: every
// read of the file's bytes fails once ctx is done, and the content
// interpreter checks ctx between operators, so the goroutine soon stops
// with an error nobody receives.
//
// Nor can the library be told how much to parse, so the file is checked
// before it gets each part: the raw file (preflightPDF), each compressed
// stream as the library first reads it (guardReaderAt), and each page's
// content and each font's ToUnicode map before they are interpreted
// (interp.affordable, loadFont). See pdfguard.go.
func extractPDF(ctx context.Context, data []byte) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	type result struct {
		text string
		err  error
	}
	done := make(chan result, 1)
	go func() {
		var res result
		defer func() {
			if r := recover(); r != nil {
				res = result{"", errUnreadable}
			}
			done <- res
		}()
		res.text, res.err = readPDF(ctx, data)
	}()

	select {
	case res := <-done:
		return res.text, res.err
	case <-ctx.Done():
		return "", &timeoutError{ctx.Err()}
	}
}

// readPDF opens the PDF and reads up to maxPDFPages pages. A page that
// fails to read is skipped; if every page with content fails, the file
// cannot be read. A PDF with pages but no text returns "".
func readPDF(ctx context.Context, data []byte) (string, error) {
	data = fixHeader(data)
	if err := preflightPDF(ctx, data); err != nil {
		return "", err
	}
	src := newGuardReaderAt(ctx, data)
	r, err := pdf.NewReader(src, int64(len(data)))
	if err != nil {
		if ctx.Err() != nil {
			return "", &timeoutError{ctx.Err()}
		}
		if errors.Is(err, pdf.ErrInvalidPassword) || bytes.Contains(data, []byte("/Encrypt")) {
			return "", errPassword
		}
		return "", errUnreadable
	}

	pages := min(r.NumPage(), maxPDFPages)
	if pages <= 0 {
		return "", errUnreadable
	}
	w := &textWriter{}
	budget, tokens := int64(maxDocContent), int64(maxDocTokens)
	read, failed := 0, 0
	for i := 1; i <= pages; i++ {
		if err := ctx.Err(); err != nil {
			return "", &timeoutError{err}
		}
		p := r.Page(i)
		if p.V.IsNull() {
			continue
		}
		w.pageBreak()
		err := readPage(ctx, p, w, &budget, &tokens)
		switch {
		case err == nil:
			read++
		case errors.Is(err, errTextFull):
			return w.String(), nil
		case ctx.Err() != nil:
			return "", &timeoutError{ctx.Err()}
		default:
			failed++
		}
	}
	if read == 0 && failed > 0 {
		return "", errUnreadable
	}
	return w.String(), nil
}

// fixHeader lets the library read a PDF 2.0 file: it only accepts headers
// "%PDF-1.0" to "%PDF-1.7". The bytes are copied, never changed in place.
func fixHeader(data []byte) []byte {
	if len(data) > 8 && bytes.HasPrefix(data, []byte("%PDF-2.")) {
		fixed := bytes.Clone(data)
		copy(fixed, "%PDF-1.7")
		return fixed
	}
	return data
}

// readPage writes one page's text to w. Panics from the library are
// turned into errors; errTextFull and ctx errors pass through.
func readPage(ctx context.Context, p pdf.Page, w *textWriter, docBudget, docTokens *int64) (err error) {
	defer func() {
		if r := recover(); r != nil {
			if s, ok := r.(errStopped); ok {
				err = s.err
				return
			}
			err = errUnreadable
		}
	}()
	in := &interp{
		ctx:        ctx,
		w:          w,
		pageBudget: maxPageContent,
		docBudget:  docBudget,
		pageTokens: maxPageTokens,
		docTokens:  docTokens,
	}
	in.run(p.V.Key("Contents"), newScope(ctx, p.Resources()), identity, 0)
	return nil
}

// matrix is a PDF transformation matrix [a b c d e f].
type matrix [6]float64

var identity = matrix{1, 0, 0, 1, 0, 0}

// mul returns m × n.
func (m matrix) mul(n matrix) matrix {
	return matrix{
		m[0]*n[0] + m[1]*n[2],
		m[0]*n[1] + m[1]*n[3],
		m[2]*n[0] + m[3]*n[2],
		m[2]*n[1] + m[3]*n[3],
		m[4]*n[0] + m[5]*n[2] + n[4],
		m[4]*n[1] + m[5]*n[3] + n[5],
	}
}

func translate(tx, ty float64) matrix { return matrix{1, 0, 0, 1, tx, ty} }

// gstate is the part of the graphics and text state that places text.
type gstate struct {
	ctm   matrix
	tc    float64 // character spacing
	tw    float64 // word spacing
	th    float64 // horizontal scaling, 1 = 100%
	tl    float64 // leading
	trise float64
	tfs   float64 // font size
	font  *fontInfo
}

// interp runs a page's content streams, placing each piece of text shown
// and handing it to a textWriter, which decides where lines and spaces go.
type interp struct {
	ctx        context.Context
	w          *textWriter
	pageBudget int64  // content bytes left for the page
	docBudget  *int64 // and for the document
	pageTokens int64  // content tokens left for the page
	docTokens  *int64 // and for the document
	ops        int
	formCalls  int
}

// run interprets strm, a content stream or an array of them, with the
// given resources and starting transformation.
func (in *interp) run(strm pdf.Value, sc *scope, ctm matrix, depth int) {
	if !in.affordable(strm) {
		return
	}
	g := gstate{ctm: ctm, th: 1, font: nopFont}
	var saved []gstate
	extraSaves := 0 // q operators past maxStateDepth, matched by Q
	tm, tlm := identity, identity

	// show places raw, a string operand, and advances the text matrix.
	show := func(raw string) {
		f := g.font
		trm := matrix{g.tfs * g.th, 0, 0, g.tfs, 0, g.trise}.mul(tm).mul(g.ctm)
		x0, y0 := trm[4], trm[5]
		size := math.Hypot(trm[2], trm[3])
		var tx float64
		step := 1
		if f.twoByte {
			step = 2
		}
		for i := 0; i+step <= len(raw); i += step {
			code := int(raw[i])
			if step == 2 {
				code = code<<8 | int(raw[i+1])
			}
			adv := f.width(code)/1000*g.tfs + g.tc
			if step == 1 && code == ' ' {
				adv += g.tw
			}
			tx += adv * g.th
		}
		tm = translate(tx, 0).mul(tm)
		end := matrix{g.tfs * g.th, 0, 0, g.tfs, 0, g.trise}.mul(tm).mul(g.ctm)
		in.w.add(f.decode(raw), x0, y0, end[4], end[5], size)
		if in.w.Len() > rawTextCap {
			panic(errStopped{errTextFull})
		}
	}
	nextLine := func() {
		tlm = translate(0, -g.tl).mul(tlm)
		tm = tlm
	}

	pdf.Interpret(strm, func(stk *pdf.Stack, op string) {
		args := popArgs(stk)
		in.ops++
		if in.ops%ctxCheckEvery == 0 {
			if err := in.ctx.Err(); err != nil {
				panic(errStopped{err})
			}
		}
		num := func(i int) float64 {
			if i < len(args) {
				return args[i].Float64()
			}
			return 0
		}
		switch op {
		case "q":
			if len(saved) >= maxStateDepth {
				extraSaves++
				return
			}
			saved = append(saved, g)
		case "Q":
			if extraSaves > 0 {
				extraSaves--
				return
			}
			if n := len(saved); n > 0 {
				g = saved[n-1]
				saved = saved[:n-1]
			}
		case "cm":
			if len(args) == 6 {
				g.ctm = argMatrix(args).mul(g.ctm)
			}
		case "BT":
			tm, tlm = identity, identity
		case "Tc":
			g.tc = num(0)
		case "Tw":
			g.tw = num(0)
		case "Tz":
			g.th = num(0) / 100
		case "TL":
			g.tl = num(0)
		case "Ts":
			g.trise = num(0)
		case "Tf":
			if len(args) == 2 {
				g.font = sc.font(args[0].Name())
				g.tfs = num(1)
			}
		case "Td", "TD":
			if len(args) == 2 {
				if op == "TD" {
					g.tl = -num(1)
				}
				tlm = translate(num(0), num(1)).mul(tlm)
				tm = tlm
			}
		case "Tm":
			if len(args) == 6 {
				tm = argMatrix(args)
				tlm = tm
			}
		case "T*":
			nextLine()
		case "Tj":
			if len(args) == 1 {
				show(args[0].RawString())
			}
		case "'":
			if len(args) == 1 {
				nextLine()
				show(args[0].RawString())
			}
		case "\"":
			if len(args) == 3 {
				g.tw, g.tc = num(0), num(1)
				nextLine()
				show(args[2].RawString())
			}
		case "TJ":
			if len(args) != 1 {
				return
			}
			arr := args[0]
			for i := 0; i < arr.Len(); i++ {
				v := arr.Index(i)
				if v.Kind() == pdf.String {
					show(v.RawString())
				} else {
					tm = translate(-v.Float64()/1000*g.tfs*g.th, 0).mul(tm)
				}
			}
		case "Do":
			if len(args) == 1 {
				in.form(sc, args[0].Name(), g.ctm, depth)
			}
		}
	})
}

// form draws the form XObject called name, if there is one: forms hold
// text in some PDFs. Image XObjects are ignored.
func (in *interp) form(sc *scope, name string, ctm matrix, depth int) {
	if depth >= maxFormDepth || in.formCalls >= maxFormCalls {
		return
	}
	xo := sc.res.Key("XObject").Key(name)
	if xo.Kind() != pdf.Stream || xo.Key("Subtype").Name() != "Form" {
		return
	}
	in.formCalls++
	m := identity
	if mv := xo.Key("Matrix"); mv.Len() == 6 {
		for i := range m {
			m[i] = mv.Index(i).Float64()
		}
	}
	inner := sc
	if res := xo.Key("Resources"); res.Kind() == pdf.Dict {
		inner = newScope(in.ctx, res)
	}
	in.run(xo, inner, m.mul(ctm), depth+1)
}

// affordable checks strm, a stream or an array of streams, before it is
// interpreted, and charges its size and tokens to the page and document
// budgets. It reports false when the content is over a budget or would
// make the interpreter hold too much (see contentScan), and should be
// skipped: the interpreter itself cannot be stopped from filling memory
// with operands.
func (in *interp) affordable(strm pdf.Value) bool {
	var parts []pdf.Value
	switch strm.Kind() {
	case pdf.Stream:
		parts = []pdf.Value{strm}
	case pdf.Array:
		if strm.Len() > maxStreamParts {
			return false
		}
		for i := 0; i < strm.Len(); i++ {
			parts = append(parts, strm.Index(i))
		}
	default:
		return false
	}
	// Join the parts as pdf.Interpret does, so a run of operands split
	// across them is counted whole.
	readers := make([]io.Reader, 0, len(parts))
	for _, part := range parts {
		if part.Kind() != pdf.Stream {
			return false
		}
		rc := part.Reader()
		defer rc.Close()
		readers = append(readers, rc)
	}
	var s contentScan
	err := s.scan(in.ctx, io.MultiReader(readers...),
		min(in.pageBudget, *in.docBudget), min(in.pageTokens, *in.docTokens))
	if err != nil {
		if ctxErr := in.ctx.Err(); ctxErr != nil {
			panic(errStopped{ctxErr})
		}
		return false
	}
	in.pageBudget -= s.bytes
	*in.docBudget -= s.bytes
	in.pageTokens -= s.tokens
	*in.docTokens -= s.tokens
	return true
}

// cmapReadable reports whether v is a ToUnicode map the library may
// interpret: a stream that passes scanCMap.
func cmapReadable(ctx context.Context, v pdf.Value) bool {
	if v.Kind() != pdf.Stream {
		return false
	}
	rc := v.Reader()
	defer rc.Close()
	return scanCMap(ctx, rc) == nil
}

// popArgs pops an operator's operands, first operand first.
func popArgs(stk *pdf.Stack) []pdf.Value {
	args := make([]pdf.Value, stk.Len())
	for i := len(args) - 1; i >= 0; i-- {
		args[i] = stk.Pop()
	}
	return args
}

func argMatrix(args []pdf.Value) matrix {
	var m matrix
	for i := range m {
		m[i] = args[i].Float64()
	}
	return m
}

// scope is a resource dictionary with its fonts loaded on first use.
type scope struct {
	ctx   context.Context
	res   pdf.Value
	fonts map[string]*fontInfo
}

func newScope(ctx context.Context, res pdf.Value) *scope {
	return &scope{ctx: ctx, res: res, fonts: map[string]*fontInfo{}}
}

// font returns the named font, or a stand-in that reads bytes as Latin-1
// if it is missing, broken, or past maxFonts.
func (s *scope) font(name string) *fontInfo {
	if f, ok := s.fonts[name]; ok {
		return f
	}
	if len(s.fonts) >= maxFonts {
		return nopFont
	}
	f := loadFont(s.ctx, s.res.Key("Font").Key(name))
	s.fonts[name] = f
	return f
}

// fontInfo is what text extraction needs from a font: how to decode its
// codes and roughly how wide each glyph is, in 1/1000 of the font size.
type fontInfo struct {
	enc          pdf.TextEncoding
	twoByte      bool
	firstChar    int
	widths       []float64
	cidWidths    map[int]float64
	defaultWidth float64
}

// fallbackWidth is the glyph width assumed when a font gives none: about
// an average Latin glyph.
const fallbackWidth = 500

var nopFont = &fontInfo{defaultWidth: fallbackWidth}

// loadFont reads a font dictionary. Any panic leaves the stand-in font.
func loadFont(ctx context.Context, v pdf.Value) (f *fontInfo) {
	defer func() {
		if r := recover(); r != nil {
			f = nopFont
		}
	}()
	if v.Kind() != pdf.Dict {
		return nopFont
	}
	f = &fontInfo{defaultWidth: fallbackWidth}
	if v.Key("Subtype").Name() == "Type0" {
		f.twoByte = true
		f.loadCIDWidths(v.Key("DescendantFonts").Index(0))
	} else {
		f.firstChar = int(v.Key("FirstChar").Int64())
		ws := v.Key("Widths")
		for i := 0; i < min(ws.Len(), 256); i++ {
			f.widths = append(f.widths, ws.Index(i).Float64())
		}
	}
	if tu := v.Key("ToUnicode"); tu.Kind() != pdf.Null && !cmapReadable(ctx, tu) {
		return f // decode as Latin-1 rather than parse a huge map
	}
	if v.Key("Encoding").Key("Differences").Len() > maxDifferences {
		return f
	}
	font := pdf.Font{V: v}
	f.enc = font.Encoder()
	return f
}

// loadCIDWidths reads a CID font's /DW and /W entries.
func (f *fontInfo) loadCIDWidths(desc pdf.Value) {
	if dw := desc.Key("DW"); dw.Kind() == pdf.Integer || dw.Kind() == pdf.Real {
		f.defaultWidth = dw.Float64()
	} else {
		f.defaultWidth = 1000
	}
	w := desc.Key("W")
	f.cidWidths = map[int]float64{}
	for i := 0; i < w.Len() && len(f.cidWidths) < maxWidths; {
		first := int(w.Index(i).Int64())
		next := w.Index(i + 1)
		if next.Kind() == pdf.Array {
			// c [w1 w2 ...]
			for j := 0; j < next.Len() && len(f.cidWidths) < maxWidths; j++ {
				f.cidWidths[first+j] = next.Index(j).Float64()
			}
			i += 2
			continue
		}
		// cFirst cLast w
		last := int(next.Int64())
		width := w.Index(i + 2).Float64()
		for c := first; c <= last && len(f.cidWidths) < maxWidths; c++ {
			f.cidWidths[c] = width
		}
		i += 3
	}
}

// width returns the width of a glyph in 1/1000 of the font size. With an
// Identity encoding a CID font's codes are its glyph ids.
func (f *fontInfo) width(code int) float64 {
	if f.twoByte {
		if w, ok := f.cidWidths[code]; ok {
			return w
		}
		return f.defaultWidth
	}
	if i := code - f.firstChar; i >= 0 && i < len(f.widths) && f.widths[i] > 0 {
		return f.widths[i]
	}
	return f.defaultWidth
}

// decode turns a string operand into text.
func (f *fontInfo) decode(raw string) string {
	if f.enc != nil {
		return f.enc.Decode(raw)
	}
	runes := make([]rune, len(raw))
	for i := 0; i < len(raw); i++ {
		runes[i] = rune(raw[i])
	}
	return string(runes)
}

// textWriter joins placed pieces of text into lines. Pieces come in the
// order the page draws them, which for resumes is nearly always reading
// order. A piece that starts well above or below the previous one starts
// a new line, and a much bigger jump leaves a blank line; a piece that
// starts a little right of where the previous one ended gets a space.
type textWriter struct {
	strings.Builder
	has          bool
	endX, endY   float64
	lastSize     float64
	pendingBreak bool
}

// pageBreak separates pages with a blank line.
func (w *textWriter) pageBreak() {
	if w.Len() > 0 {
		w.pendingBreak = true
	}
	w.has = false
}

func (w *textWriter) add(text string, x0, y0, x1, y1, size float64) {
	if text == "" {
		return
	}
	if size <= 0 || math.IsNaN(size) || math.IsInf(size, 0) {
		size = 1
	}
	switch {
	case w.pendingBreak:
		w.WriteString("\n\n")
		w.pendingBreak = false
	case w.has:
		em := max(size, w.lastSize)
		dy := math.Abs(y0 - w.endY)
		gap := x0 - w.endX
		switch {
		case dy > 2*em:
			w.WriteString("\n\n")
		case dy > em/2:
			w.WriteByte('\n')
		case gap > em*0.15 || gap < -em:
			// A clear gap, or a jump back along the same line.
			if !w.endsWithSpace() && !startsWithSpace(text) {
				w.WriteByte(' ')
			}
		}
	}
	w.WriteString(text)
	w.has = true
	w.endX, w.endY, w.lastSize = x1, y1, size
}

func (w *textWriter) endsWithSpace() bool {
	s := w.String()
	return s == "" || strings.HasSuffix(s, " ") || strings.HasSuffix(s, "\n") || strings.HasSuffix(s, "\t")
}

func startsWithSpace(s string) bool {
	return strings.HasPrefix(s, " ") || strings.HasPrefix(s, "\t")
}
