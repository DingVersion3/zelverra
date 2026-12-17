// Package resume pulls plain text out of a resume or cover letter the user
// imports: a PDF, a Word (.docx) file, or a .txt or .md file. It uses no AI.
//
// Files are untrusted input. Every reader here caps what it reads, stops
// when the context is done, and turns a panic into an error, so a broken or
// hostile file cannot crash the app, hang it or use up its memory. Errors
// never quote the file's name or contents, which may hold personal data,
// and nothing is logged.
package resume

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
)

// Format is how a file was read.
type Format string

// The formats a file can be read as.
const (
	FormatPDF  Format = "pdf"
	FormatDOCX Format = "docx"
	FormatText Format = "text"
)

// MaxFileSize is the largest file Import accepts: 10 MiB.
const MaxFileSize = 10 << 20

// MaxTextLen caps the text returned, in bytes, cut at a rune boundary.
const MaxTextLen = 200_000

// Errors a caller can match with errors.Is. Each message is plain words a
// user can act on.
var (
	ErrTooLarge    = errors.New("the file is larger than 10 MB")
	ErrUnsupported = errors.New("only PDF, Word (.docx), .txt and .md files can be imported")
)

// Other errors. Their messages are shown to the user as they are.
var (
	errEmpty      = errors.New("the file is empty")
	errUnreadable = errors.New("the file could not be read")
	errPassword   = errors.New("the PDF is password-protected")
	errDocxLarge  = errors.New("the Word file holds too much text to read")
)

// timeoutError is returned when the context ends before the file is read.
// It unwraps to the context's error, so errors.Is(err,
// context.DeadlineExceeded) works.
type timeoutError struct{ err error }

func (e *timeoutError) Error() string { return "reading the file took too long" }
func (e *timeoutError) Unwrap() error { return e.err }

// textExtensions are the extensions read as plain text.
var textExtensions = map[string]bool{".txt": true, ".md": true, ".markdown": true}

// DetectFormat picks the format from the file's content first: PDF by its
// "%PDF-" header, DOCX as a ZIP archive holding word/document.xml. A file
// counts as text only when its extension is .txt, .md or .markdown and its
// content does not look binary. Anything else, such as an old binary .doc,
// an image or another kind of ZIP, is ErrUnsupported.
func DetectFormat(name string, data []byte) (Format, error) {
	if len(data) > MaxFileSize {
		return "", ErrTooLarge
	}
	if len(data) == 0 {
		return "", errEmpty
	}
	ext := strings.ToLower(filepath.Ext(name))
	switch {
	case bytes.HasPrefix(data, []byte("%PDF-")):
		return FormatPDF, nil
	case bytes.HasPrefix(data, []byte("PK\x03\x04")), bytes.HasPrefix(data, []byte("PK\x05\x06")):
		ok, err := isDocx(data)
		if err != nil {
			if ext == ".docx" {
				return "", err
			}
			return "", ErrUnsupported
		}
		if !ok {
			return "", ErrUnsupported
		}
		return FormatDOCX, nil
	case textExtensions[ext] && looksLikeText(data):
		return FormatText, nil
	}
	return "", ErrUnsupported
}

// ExtractText returns the file's plain text, normalised: line endings made
// \n, control and invisible format characters removed, runs of spaces and
// tabs collapsed, blank-line runs collapsed to one blank line, and the whole
// trimmed. It returns ("", nil) when the file is valid but holds no text,
// as a scanned PDF does: the caller reports that no text was found.
//
// The text is at most MaxTextLen bytes. A PDF is read for at most 50 pages.
// The context bounds the time spent; see extractPDF for how a PDF that
// cannot be interrupted is handled.
func ExtractText(ctx context.Context, name string, data []byte) (f Format, text string, err error) {
	defer func() {
		if r := recover(); r != nil {
			f, text, err = "", "", errUnreadable
		}
	}()
	if len(data) > MaxFileSize {
		return "", "", ErrTooLarge
	}
	if err := ctx.Err(); err != nil {
		return "", "", &timeoutError{err}
	}
	f, err = DetectFormat(name, data)
	if err != nil {
		return "", "", err
	}
	var raw string
	switch f {
	case FormatPDF:
		raw, err = extractPDF(ctx, data)
	case FormatDOCX:
		raw, err = extractDocx(ctx, data)
	default:
		raw = decodeText(data)
	}
	if err != nil {
		return "", "", err
	}
	return f, normalize(raw), nil
}
