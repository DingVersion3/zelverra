package resume

import (
	"bytes"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

var (
	bomUTF8    = []byte{0xEF, 0xBB, 0xBF}
	bomUTF16LE = []byte{0xFF, 0xFE}
	bomUTF16BE = []byte{0xFE, 0xFF}
)

// looksLikeText reports whether data reads as text rather than a binary
// file given a text extension. UTF-16 needs a byte order mark. Otherwise a
// NUL byte, or more than one byte in ten not being valid UTF-8, means
// binary.
func looksLikeText(data []byte) bool {
	if bytes.HasPrefix(data, bomUTF16LE) || bytes.HasPrefix(data, bomUTF16BE) {
		return true
	}
	data = bytes.TrimPrefix(data, bomUTF8)
	if bytes.IndexByte(data, 0) >= 0 {
		return false
	}
	total, invalid := len(data), 0
	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		if r == utf8.RuneError && size == 1 {
			invalid++
		}
		data = data[size:]
	}
	return invalid*10 <= total
}

// decodeText turns text file bytes into a string: a UTF-8 byte order mark
// is dropped, UTF-16 with a byte order mark is converted, and bytes that
// are not valid UTF-8 become U+FFFD, which normalize then removes.
func decodeText(data []byte) string {
	switch {
	case bytes.HasPrefix(data, bomUTF16LE):
		return decodeUTF16(data[2:], false)
	case bytes.HasPrefix(data, bomUTF16BE):
		return decodeUTF16(data[2:], true)
	}
	data = bytes.TrimPrefix(data, bomUTF8)
	return strings.ToValidUTF8(string(data), "�")
}

// decodeUTF16 converts UTF-16 bytes; an odd last byte is dropped and
// unpaired surrogates become U+FFFD.
func decodeUTF16(data []byte, bigEndian bool) string {
	units := make([]uint16, len(data)/2)
	for i := range units {
		a, b := uint16(data[2*i]), uint16(data[2*i+1])
		if bigEndian {
			units[i] = a<<8 | b
		} else {
			units[i] = b<<8 | a
		}
	}
	return string(utf16.Decode(units))
}

// ligatures spells out the Latin ligatures PDFs often use, so a search for
// "office" finds "oﬃce".
var ligatures = map[rune]string{
	'ﬀ': "ff", 'ﬁ': "fi", 'ﬂ': "fl", 'ﬃ': "ffi",
	'ﬄ': "ffl", 'ﬅ': "st", 'ﬆ': "st",
}

// normalize tidies extracted text:
//   - CRLF, CR, form feed, vertical tab and the Unicode line and paragraph
//     separators become line breaks;
//   - other control characters (Unicode Cc but \n and \t), invisible format
//     characters (Cf, such as zero-width spaces and byte order marks) and
//     U+FFFD are removed;
//   - each run of spaces and tabs becomes one space, or one tab if it held
//     a tab, and lines are trimmed;
//   - runs of blank lines become one blank line;
//   - the result is trimmed and cut to MaxTextLen bytes at a rune boundary.
func normalize(s string) string {
	var out strings.Builder
	out.Grow(min(len(s), MaxTextLen))
	space := byte(0) // pending space run: 0, ' ' or '\t'
	breaks := 0      // pending line breaks
	prevCR := false
	write := func(text string) bool {
		var lead string
		switch {
		case out.Len() == 0:
		case breaks > 0:
			lead = "\n\n"[:min(breaks, 2)]
		case space != 0:
			lead = string(space)
		}
		if out.Len()+len(lead)+len(text) > MaxTextLen {
			return false
		}
		out.WriteString(lead)
		out.WriteString(text)
		space, breaks = 0, 0
		return true
	}
	for _, r := range s {
		cr := r == '\r'
		switch {
		case r == '\n' && prevCR:
			// the second half of a CRLF
		case cr || r == '\n' || r == '\f' || r == '\v' || r == ' ' || r == ' ' || r == '\u0085':
			breaks++
			space = 0
		case r == '\t':
			space = '\t'
		case r == ' ' || unicode.Is(unicode.Zs, r):
			if space == 0 {
				space = ' '
			}
		case r == utf8.RuneError || unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r):
			// removed
		default:
			text, ok := ligatures[r]
			if !ok {
				text = string(r)
			}
			if !write(text) {
				return out.String()
			}
		}
		prevCR = cr
	}
	return out.String()
}
