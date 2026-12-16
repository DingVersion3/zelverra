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
	maxXMLDepth = 1000
	// documentPart is the part holding the document's body.
	documentPart = "word/document.xml"
)

// XML namespaces used in word/document.xml.
const (
	nsWord       = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
	nsWordStrict = "http://purl.oclc.org/ooxml/wordprocessingml/main"
	nsMarkup     = "http://schemas.openxmlformats.org/markup-compatibility/2006"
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
func readDocumentXML(ctx context.Context, r io.Reader) (string, error) {
	dec := xml.NewDecoder(r)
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
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", errUnreadable
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			if depth > maxXMLDepth {
				return "", errUnreadable
			}
			if skipFrom != 0 {
				continue
			}
			if t.Name.Space == nsMarkup && t.Name.Local == "Fallback" {
				skipFrom = depth
				continue
			}
			if !isWord(t.Name) {
				continue
			}
			switch t.Name.Local {
			case "delText", "instrText", "delInstrText", "tabs":
				// Deleted text, field codes and tab stop definitions.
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
			case isWord(t.Name) && t.Name.Local == "t":
				inText = false
			case isWord(t.Name) && t.Name.Local == "p":
				out.WriteByte('\n')
			}
			depth--
		case xml.CharData:
			if inText && skipFrom == 0 {
				out.Write(t)
			}
		}
	}
	return out.String(), nil
}

// isWord reports whether name is in the WordprocessingML namespace.
func isWord(name xml.Name) bool {
	return name.Space == nsWord || name.Space == nsWordStrict
}
