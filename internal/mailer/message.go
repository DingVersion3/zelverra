package mailer

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"mime/quotedprintable"
	"net/mail"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Message is a plain text email.
type Message struct {
	Subject string
	Body    string
}

// MaxSubject is the most characters a subject keeps; longer ones are cut.
const MaxSubject = 120

// ErrAddress means a From or To address is not a plain email address.
var ErrAddress = errors.New("not a plain email address")

// Build returns the message as it goes on the wire, with CRLF line ends:
// From, To, Subject, Date, Message-ID and MIME headers, then the body as
// UTF-8 quoted-printable text. Nothing in the subject or body can add a
// header: line breaks and other control characters in the subject become
// spaces, and the body is encoded. from and to must be plain addresses.
func Build(from, to string, date time.Time, m Message) ([]byte, error) {
	if !ValidAddress(from) || !ValidAddress(to) {
		return nil, ErrAddress
	}
	id, err := messageID(from)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	header := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	header("From", (&mail.Address{Address: from}).String())
	header("To", (&mail.Address{Address: to}).String())
	header("Subject", encodeSubject(HeaderText(m.Subject, MaxSubject)))
	header("Date", date.Format(time.RFC1123Z))
	header("Message-ID", id)
	header("MIME-Version", "1.0")
	header("Content-Type", "text/plain; charset=UTF-8")
	header("Content-Transfer-Encoding", "quoted-printable")
	// Asks the receiving side not to send out-of-office replies.
	header("Auto-Submitted", "auto-generated")
	b.WriteString("\r\n")

	w := quotedprintable.NewWriter(&b)
	if _, err := w.Write([]byte(BodyText(m.Body))); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// HeaderText makes s safe for one header line: invalid UTF-8 and every
// control or line-separator character become spaces, runs of spaces
// become one, and it is cut to max characters.
func HeaderText(s string, max int) string {
	s = strings.ToValidUTF8(s, " ")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || unicode.Is(unicode.Zs, r) {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > max {
		s = strings.TrimSpace(string([]rune(s)[:max-1])) + "\u2026"
	}
	return s
}

// BodyText makes s a safe plain text body: invalid UTF-8 becomes U+FFFD,
// line ends become "\n", and control characters other than line ends and
// tabs are dropped.
func BodyText(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r == '\u2028' || r == '\u2029':
			return '\n'
		case unicode.IsControl(r):
			return -1
		}
		return r
	}, s)
}

// encodeSubject writes a subject that is not plain ASCII, or that holds
// "=?" and so could read as an encoded word, as UTF-8 encoded words of at
// most 45 bytes each, one per folded line, so it reads back exactly as
// given and no line grows past the limit.
func encodeSubject(s string) string {
	plain := !strings.Contains(s, "=?")
	for i := 0; plain && i < len(s); i++ {
		plain = s[i] >= ' ' && s[i] <= '~'
	}
	if plain {
		return s
	}
	var words []string
	for len(s) > 0 {
		n := 0
		for _, r := range s {
			if l := utf8.RuneLen(r); n+l <= 45 {
				n += l
				continue
			}
			break
		}
		words = append(words, "=?UTF-8?B?"+base64.StdEncoding.EncodeToString([]byte(s[:n]))+"?=")
		s = s[n:]
	}
	return strings.Join(words, "\r\n ")
}

var hostRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*$`)

// messageID is a new random id at the sender's domain.
func messageID(from string) (string, error) {
	var r [16]byte
	if _, err := rand.Read(r[:]); err != nil {
		return "", err
	}
	domain := from[strings.LastIndexByte(from, '@')+1:]
	if !hostRe.MatchString(domain) {
		domain = "zelverra.invalid"
	}
	return "<" + hex.EncodeToString(r[:]) + ".zelverra@" + domain + ">", nil
}

// ValidAddress reports whether s is a bare address with no display name
// and no spaces, line breaks, control or invisible formatting characters
// of any script (net/mail on its own accepts a no-break space or U+2028),
// at most 254 bytes long.
func ValidAddress(s string) bool {
	if s == "" || len(s) > 254 || !utf8.ValidString(s) || strings.IndexFunc(s, oddAddressRune) >= 0 {
		return false
	}
	a, err := mail.ParseAddress(s)
	return err == nil && a.Name == "" && a.Address == s
}

// oddAddressRune is a rune no address may hold: a space or line break of
// any kind, a control character, or an invisible format character such
// as a right-to-left override.
func oddAddressRune(r rune) bool {
	return r <= ' ' || r == 0x7f || unicode.IsSpace(r) || unicode.IsControl(r) ||
		unicode.In(r, unicode.Zs, unicode.Zl, unicode.Zp, unicode.Cf)
}
