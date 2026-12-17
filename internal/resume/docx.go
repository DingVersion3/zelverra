package resume

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"io"
	"strings"
)

// Limits on a .docx file, which is a ZIP archive of XML parts.
const (
	// maxZipEntries is the most entries a .docx may have. Word files have
	// a few dozen; many thousands only serve to use up memory.
	maxZipEntries = 1000
	// maxDocumentXML caps the uncompressed size of word/document.xml, the
	// one part read, against a small file that inflates hugely.
	maxDocumentXML = 20 << 20
	// maxXMLDepth caps element nesting. Real documents nest a few dozen
	// levels deep at most.
	maxXMLDepth = 256
	// maxXMLAttrs caps the attributes of one element, namespace
	// declarations included. Word's root element has about 40.
	maxXMLAttrs = 256
	// maxXMLTag caps one tag, comment, CDATA section or processing
	// instruction, in bytes, and maxXMLText one run of text between tags.
	// The XML decoder holds each of these whole, with its attributes, so
	// without these one tag the size of the file could use hundreds of
	// megabytes.
	maxXMLTag  = 64 << 10
	maxXMLText = 1 << 20
	// documentPart is the part holding the document's body.
	documentPart = "word/document.xml"
)

// openZip opens data as a ZIP archive with at most maxZipEntries entries.
// The count in the archive's end record is checked before the archive is
// parsed, so a directory of millions of entries is never loaded.
func openZip(data []byte) (*zip.Reader, error) {
	if n, ok := zipEntryCount(data); ok && n > maxZipEntries {
		return nil, errUnreadable
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, errUnreadable
	}
	if len(zr.File) > maxZipEntries {
		return nil, errUnreadable
	}
	return zr, nil
}

// zipEntryCount reads the total entry count from a ZIP archive's end of
// central directory record. A ZIP64 archive reports 0xFFFF here, which is
// over the limit anyway. ok is false when no record is found.
func zipEntryCount(data []byte) (n int, ok bool) {
	const recordLen = 22
	start := max(0, len(data)-recordLen-0xFFFF)
	i := bytes.LastIndex(data[start:], []byte("PK\x05\x06"))
	if i < 0 || start+i+recordLen > len(data) {
		return 0, false
	}
	rec := data[start+i:]
	return int(binary.LittleEndian.Uint16(rec[10:12])), true
}

// findDocumentPart returns the archive's word/document.xml, or nil.
func findDocumentPart(zr *zip.Reader) *zip.File {
	for _, f := range zr.File {
		if f.Name == documentPart {
			return f
		}
	}
	return nil
}

// isDocx reports whether data is a ZIP archive holding word/document.xml.
// The error is set when data cannot be read as a ZIP archive at all.
func isDocx(data []byte) (bool, error) {
	zr, err := openZip(data)
	if err != nil {
		return false, err
	}
	return findDocumentPart(zr) != nil, nil
}

// extractDocx returns the text of word/document.xml: one line per
// paragraph, with tabs and breaks kept. No other part is read, so headers,
// footers, footnotes and comments are left out. Deleted tracked changes,
// field codes and the fallback copies of text boxes are skipped.
func extractDocx(ctx context.Context, data []byte) (string, error) {
	zr, err := openZip(data)
	if err != nil {
		return "", err
	}
	f := findDocumentPart(zr)
	if f == nil {
		return "", ErrUnsupported
	}
	if f.UncompressedSize64 > maxDocumentXML {
		return "", errDocxLarge
	}
	rc, err := f.Open()
	if err != nil {
		return "", errUnreadable
	}
	defer rc.Close()
	lr := &io.LimitedReader{R: rc, N: maxDocumentXML + 1}
	text, err := readDocumentXML(ctx, lr)
	if lr.N <= 0 {
		return "", errDocxLarge
	}
	return text, err
}

// readDocumentXML streams the document's XML and collects its text. It
// stops early once it has more than enough text for MaxTextLen.
//
// Elements are matched by local name only, whatever their prefix: the
// decoder's RawToken keeps no namespace bindings, which Token would keep
// for every declaration in the file. The names read are Word's own, plus
// markup compatibility's Fallback; elements of other namespaces with the
// same local names (such as DrawingML's a:t) hold text too, if any.
func readDocumentXML(ctx context.Context, r io.Reader) (string, error) {
	lim := &xmlLimiter{r: r}
	dec := xml.NewDecoder(lim)
	var out strings.Builder
	depth := 0
	skipFrom := 0 // depth of an element whose content is skipped, or 0
	inText := false
	for n := 0; ; n++ {
		if n%4096 == 0 {
			if err := ctx.Err(); err != nil {
				return "", &timeoutError{err}
			}
		}
		if out.Len() > 2*MaxTextLen {
			break
		}
		tok, err := dec.RawToken()
		if lim.err != nil {
			return "", lim.err
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", errUnreadable
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth > maxXMLDepth || len(t.Attr) > maxXMLAttrs {
				return "", errUnreadable
			}
			if skipFrom != 0 {
				continue
			}
			switch t.Name.Local {
			case "Fallback", "delText", "instrText", "delInstrText", "tabs":
				// A copy of content for older readers (mc:Fallback),
				// deleted text, field codes and tab stop definitions.
				skipFrom = depth
			case "t":
				inText = true
			case "tab", "ptab":
				out.WriteByte('\t')
			case "br", "cr":
				out.WriteByte('\n')
			case "noBreakHyphen":
				out.WriteByte('-')
			}
		case xml.EndElement:
			switch {
			case skipFrom == depth:
				skipFrom = 0
			case skipFrom != 0:
			case t.Name.Local == "t":
				inText = false
			case t.Name.Local == "p":
				out.WriteByte('\n')
			}
			depth = max(depth-1, 0)
		case xml.CharData:
			if inText && skipFrom == 0 {
				out.Write(t[:min(len(t), 2*MaxTextLen+1-out.Len())])
			}
		}
	}
	return out.String(), nil
}

// xmlLimiter passes XML through, failing once a tag, comment, CDATA
// section or processing instruction is longer than maxXMLTag, or a run of
// text longer than maxXMLText, before the decoder has buffered it. It
// follows quotes in tags, so a ">" in an attribute value does not end the
// tag, and refuses DOCTYPE and other declarations, which Word never
// writes.
type xmlLimiter struct {
	r     io.Reader
	state xmlState
	n     int    // bytes in the current tag, comment or text run
	quote byte   // the quote an attribute value in a tag is open with
	mark  []byte // what comes after "<!", while it is being read
	last  [2]byte
	err   error
}

type xmlState uint8

const (
	xmlText    xmlState = iota
	xmlOpen             // after "<"
	xmlTag              // in a start or end tag
	xmlBang             // after "<!"
	xmlComment          // in "<!-- ... -->"
	xmlCDATA            // in "<![CDATA[ ... ]]>"
	xmlPI               // in "<? ... ?>"
)

func (l *xmlLimiter) Read(p []byte) (int, error) {
	if l.err != nil {
		return 0, l.err
	}
	n, err := l.r.Read(p)
	for i := 0; i < n; i++ {
		if l.err = l.step(p[i]); l.err != nil {
			return 0, l.err
		}
	}
	return n, err
}

func (l *xmlLimiter) step(c byte) error {
	l.n++
	prev := l.last
	l.last = [2]byte{prev[1], c}
	switch l.state {
	case xmlText:
		if c == '<' {
			l.state, l.n = xmlOpen, 1
		} else if l.n > maxXMLText {
			return errDocxLarge
		}
		return nil
	case xmlOpen:
		switch c {
		case '!':
			l.state, l.mark = xmlBang, l.mark[:0]
		case '?':
			l.state = xmlPI
		default:
			l.state, l.quote = xmlTag, 0
			return l.tag(c)
		}
	case xmlTag:
		return l.tag(c)
	case xmlBang:
		l.mark = append(l.mark, c)
		switch m := string(l.mark); {
		case m == "--":
			l.state, l.last = xmlComment, [2]byte{}
		case m == "[CDATA[":
			l.state, l.last = xmlCDATA, [2]byte{}
		case !strings.HasPrefix("--", m) && !strings.HasPrefix("[CDATA[", m):
			return errUnreadable
		}
	case xmlComment:
		if prev == [2]byte{'-', '-'} && c == '>' {
			l.state, l.n = xmlText, 0
		}
	case xmlCDATA:
		if prev == [2]byte{']', ']'} && c == '>' {
			l.state, l.n = xmlText, 0
		}
	case xmlPI:
		if prev[1] == '?' && c == '>' {
			l.state, l.n = xmlText, 0
		}
	}
	if l.n > maxXMLTag {
		return errUnreadable
	}
	return nil
}

// tag reads one byte of a start or end tag.
func (l *xmlLimiter) tag(c byte) error {
	switch {
	case l.quote != 0:
		if c == l.quote {
			l.quote = 0
		}
	case c == '"' || c == '\'':
		l.quote = c
	case c == '>':
		l.state, l.n = xmlText, 0
		return nil
	}
	if l.n > maxXMLTag {
		return errUnreadable
	}
	return nil
}
