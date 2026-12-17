package resume

import (
	"errors"
	"io"
	"strconv"
)

// The PDF library builds every array, dictionary and operand stack it
// parses in full, with no limit on how many values they hold, and a few
// kilobytes of compressed data can hold millions of values. It cannot be
// told to stop, so the readers here check the bytes first: pdfLexer reads
// PDF tokens exactly as the library does, but keeps none of them, and the
// scans in pdfguard.go count what the library would hold.

// errTooComplex is returned when a check finds the file would make the
// library hold too much. It never reaches the user: callers turn it into
// errUnreadable.
var errTooComplex = errors.New("pdf: structure over the parsing limits")

// tokKind is the kind of a PDF token.
type tokKind uint8

const (
	tokEOF     tokKind = iota
	tokNumber          // an integer or a real
	tokBool            // true or false
	tokName            // /Name
	tokString          // (literal) or <hex>
	tokOpen            // [ or <<
	tokClose           // ] or >>
	tokKeyword         // anything else, such as an operator, "R" or "obj"
	tokBad             // bytes the library rejects by panicking
)

// keepText is how much of a name, number or keyword the lexer keeps; the
// words the checks compare against are all shorter.
const keepText = 32

// pdfLexer reads PDF tokens the way github.com/ledongthuc/pdf's buffer
// does: the same white space, delimiters, comments, string escapes and
// number syntax. It keeps no token, only its kind, the first keepText
// bytes of a name, number or keyword, and their full length.
type pdfLexer struct {
	src       io.ByteScanner
	maxToken  int // longest name, number or keyword, in bytes
	maxString int // longest string or comment, in bytes
	over      bool
	text      [keepText]byte
	textLen   int
}

func newPDFLexer(src io.ByteScanner) *pdfLexer {
	return &pdfLexer{src: src, maxToken: maxPDFToken, maxString: maxPDFString}
}

// byte reads one byte; ok is false at the end of the input or on a read
// error, either of which ends the token stream.
func (l *pdfLexer) byte() (byte, bool) {
	c, err := l.src.ReadByte()
	return c, err == nil
}

func (l *pdfLexer) unread() { l.src.UnreadByte() }

// tooLong marks the input as over a length limit and ends it.
func (l *pdfLexer) tooLong() tokKind {
	l.over = true
	return tokEOF
}

// word returns the kept text of the last name, number, keyword or bracket.
// It is cut to keepText bytes; compare textLen first.
func (l *pdfLexer) word() string { return string(l.text[:min(l.textLen, keepText)]) }

// is reports whether the last name, number or keyword is exactly w.
func (l *pdfLexer) is(w string) bool {
	return l.textLen == len(w) && string(l.text[:l.textLen]) == w
}

// integer returns the last token's value if it is an integer.
func (l *pdfLexer) integer() (int64, bool) {
	if l.textLen > keepText {
		return 0, false
	}
	n, err := strconv.ParseInt(l.word(), 10, 64)
	return n, err == nil
}

func (l *pdfLexer) keep(c byte) bool {
	if l.textLen < keepText {
		l.text[l.textLen] = c
	}
	l.textLen++
	return l.textLen <= l.maxToken
}

// next reads the next token. At the end of the input, or once over a
// length limit (l.over), it returns tokEOF.
func (l *pdfLexer) next() tokKind {
	l.textLen = 0
	c, ok := l.byte()
	for {
		if !ok {
			return tokEOF
		}
		if isPDFSpace(c) {
			c, ok = l.byte()
			continue
		}
		if c == '%' {
			for n := 0; ok && c != '\r' && c != '\n'; n++ {
				if n > l.maxString {
					return l.tooLong()
				}
				c, ok = l.byte()
			}
			continue
		}
		break
	}
	switch c {
	case '<':
		if c2, ok := l.byte(); ok {
			if c2 == '<' {
				l.keep('<')
				l.keep('<')
				return tokOpen
			}
			l.unread()
		}
		return l.hexString()
	case '(':
		return l.literalString()
	case '[':
		l.keep('[')
		return tokOpen
	case ']':
		l.keep(']')
		return tokClose
	case '{', '}':
		l.keep(c)
		return tokKeyword
	case '/':
		return l.name()
	case '>':
		if c2, ok := l.byte(); ok {
			if c2 == '>' {
				l.keep('>')
				l.keep('>')
				return tokClose
			}
			l.unread()
		}
		return tokBad
	}
	if isPDFDelim(c) {
		return tokBad
	}
	l.unread()
	return l.keyword()
}

func (l *pdfLexer) hexString() tokKind {
	for n := 0; ; n++ {
		if n > l.maxString {
			return l.tooLong()
		}
		c, ok := l.byte()
		if !ok || c == '>' {
			return tokString
		}
		if isPDFSpace(c) {
			continue
		}
		c2, ok := l.byte()
		for ok && isPDFSpace(c2) {
			n++
			c2, ok = l.byte()
		}
		if !ok {
			return tokString
		}
		if unhexPDF(c) < 0 || unhexPDF(c2) < 0 {
			return tokBad
		}
		n++
	}
}

func (l *pdfLexer) literalString() tokKind {
	depth := 1
	for n := 0; ; n++ {
		if n > l.maxString {
			return l.tooLong()
		}
		c, ok := l.byte()
		if !ok {
			return tokString
		}
		switch c {
		case '(':
			depth++
		case ')':
			if depth--; depth == 0 {
				return tokString
			}
		case '\\':
			c, ok = l.byte()
			if !ok {
				return tokString
			}
			n++
			switch c {
			case 'n', 'r', 'b', 't', 'f', '(', ')', '\\', '\n':
			case '\r':
				if c, ok := l.byte(); ok && c != '\n' {
					l.unread()
				}
			case '0', '1', '2', '3', '4', '5', '6', '7':
				x := int(c - '0')
				for range 2 {
					c, ok := l.byte()
					if !ok {
						break
					}
					if c < '0' || c > '7' {
						l.unread()
						break
					}
					x = x*8 + int(c-'0')
				}
				if x > 255 {
					return tokBad
				}
			default:
				return tokBad
			}
		}
	}
}

func (l *pdfLexer) name() tokKind {
	for {
		c, ok := l.byte()
		if !ok {
			return tokName
		}
		if isPDFDelim(c) || isPDFSpace(c) {
			l.unread()
			return tokName
		}
		if c == '#' {
			h, ok1 := l.byte()
			lo, ok2 := l.byte()
			if !ok1 || !ok2 || unhexPDF(h) < 0 || unhexPDF(lo) < 0 {
				return tokBad
			}
			c = byte(unhexPDF(h)<<4 | unhexPDF(lo))
		}
		if !l.keep(c) {
			return l.tooLong()
		}
	}
}

func (l *pdfLexer) keyword() tokKind {
	for {
		c, ok := l.byte()
		if !ok {
			break
		}
		if isPDFDelim(c) || isPDFSpace(c) {
			l.unread()
			break
		}
		if !l.keep(c) {
			return l.tooLong()
		}
	}
	switch {
	case l.is("true"), l.is("false"):
		return tokBool
	case l.textLen <= keepText && (isPDFInteger(l.word()) || isPDFReal(l.word())):
		return tokNumber
	case l.textLen > keepText && isPDFDigits(l.text[:]):
		// A long run of digits is still a number (or, past int64, a
		// token the library rejects); either way not an operator.
		return tokNumber
	}
	return tokKeyword
}

func isPDFSpace(c byte) bool {
	switch c {
	case 0, '\t', '\n', '\f', '\r', ' ':
		return true
	}
	return false
}

func isPDFDelim(c byte) bool {
	switch c {
	case '<', '>', '(', ')', '[', ']', '{', '}', '/', '%':
		return true
	}
	return false
}

func unhexPDF(c byte) int {
	switch {
	case '0' <= c && c <= '9':
		return int(c - '0')
	case 'a' <= c && c <= 'f':
		return int(c-'a') + 10
	case 'A' <= c && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

func isPDFInteger(s string) bool {
	if len(s) > 0 && (s[0] == '+' || s[0] == '-') {
		s = s[1:]
	}
	return s != "" && isPDFDigits([]byte(s))
}

func isPDFReal(s string) bool {
	if len(s) > 0 && (s[0] == '+' || s[0] == '-') {
		s = s[1:]
	}
	dots := 0
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '.':
			dots++
		case s[i] < '0' || s[i] > '9':
			return false
		}
	}
	return dots == 1
}

func isPDFDigits(b []byte) bool {
	for _, c := range b {
		if c < '0' || c > '9' {
			return false
		}
	}
	return len(b) > 0
}
