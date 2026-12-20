package mailer_test

import (
	"context"
	"errors"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DingVersion3/zelverra/internal/mailer"
	"github.com/DingVersion3/zelverra/internal/mailer/mailtest"
)

const (
	user = "pat.example@example.com"
	pass = "made-up-app-password"
)

func account(s *mailtest.Server, sec mailer.Security) mailer.Account {
	return mailer.Account{Host: s.Host, Port: s.Port, Security: sec, Username: user, Password: pass, To: "pat.alerts@example.com"}
}

func message(t *testing.T) []byte {
	t.Helper()
	b, err := mailer.Build(user, "pat.alerts@example.com", time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC),
		mailer.Message{Subject: "Hello", Body: "One line.\n.\nA dot line."})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSendImplicitTLSAndStartTLS(t *testing.T) {
	for _, tc := range []struct {
		mode mailtest.Mode
		sec  mailer.Security
	}{{mailtest.ImplicitTLS, mailer.TLS}, {mailtest.StartTLS, mailer.StartTLS}} {
		s := mailtest.Start(t, tc.mode, user, pass)
		c := &mailer.Client{RootCAs: s.Pool}
		if err := c.Send(context.Background(), account(s, tc.sec), message(t)); err != nil {
			t.Fatalf("%s: %v", tc.sec, err)
		}
		ms := s.Messages()
		if len(ms) != 1 || ms[0].From != user || ms[0].To != "pat.alerts@example.com" {
			t.Fatalf("%s: messages = %+v", tc.sec, ms)
		}
		if _, _, body := parse(t, []byte(ms[0].Data)); body != "One line.\r\n.\r\nA dot line.\r\n" {
			t.Errorf("%s: body = %q", tc.sec, body)
		}
	}
}

func TestSendWrongPassword(t *testing.T) {
	s := mailtest.Start(t, mailtest.StartTLS, user, "the-right-one")
	c := &mailer.Client{RootCAs: s.Pool}
	err := c.Send(context.Background(), account(s, mailer.StartTLS), message(t))
	if !mailer.IsKind(err, mailer.KindAuth) || err.Error() != "The mail server refused the app password." {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), pass) || len(s.Messages()) != 0 {
		t.Errorf("password in error, or a message went out")
	}
}

func TestSendRefusesWithoutStartTLS(t *testing.T) {
	s := mailtest.Start(t, mailtest.NoStartTLS, user, pass)
	c := &mailer.Client{RootCAs: s.Pool}
	err := c.Send(context.Background(), account(s, mailer.StartTLS), message(t))
	if !mailer.IsKind(err, mailer.KindNoStartTLS) {
		t.Fatalf("err = %v", err)
	}
	if s.Logins() != 0 || len(s.Messages()) != 0 {
		t.Fatalf("logged in or sent over plain text")
	}
	for _, cmd := range s.Commands() {
		if v := strings.ToUpper(cmd); strings.HasPrefix(v, "AUTH") || strings.HasPrefix(v, "MAIL") {
			t.Errorf("sent %q in plain text", cmd)
		}
	}
}

func TestSendChecksTheCertificate(t *testing.T) {
	for _, mode := range []mailtest.Mode{mailtest.ImplicitTLS, mailtest.StartTLS} {
		s := mailtest.Start(t, mode, user, pass)
		sec := mailer.TLS
		if mode == mailtest.StartTLS {
			sec = mailer.StartTLS
		}
		// The system's trusted certificates don't include the test's.
		err := (&mailer.Client{}).Send(context.Background(), account(s, sec), message(t))
		if !mailer.IsKind(err, mailer.KindCertificate) {
			t.Fatalf("mode %d: err = %v", mode, err)
		}
		if s.Logins() != 0 || len(s.Messages()) != 0 {
			t.Fatalf("mode %d: sent to an unverified server", mode)
		}
	}
}

func TestSendWrongHostName(t *testing.T) {
	s := mailtest.Start(t, mailtest.ImplicitTLS, user, pass)
	ln, err := net.Listen("tcp", "127.0.0.2:0")
	if err != nil {
		t.Skip("no 127.0.0.2 here")
	}
	ln.Close()
	// Reach the server through a name its certificate doesn't list.
	a := account(s, mailer.TLS)
	a.Host = "127.0.0.2"
	fwd := forward(t, a.Host, s.Port)
	a.Port = fwd
	err = (&mailer.Client{RootCAs: s.Pool}).Send(context.Background(), a, message(t))
	if !mailer.IsKind(err, mailer.KindCertificate) {
		t.Fatalf("err = %v", err)
	}
}

// forward listens on host and copies each connection to 127.0.0.1:port.
func forward(t *testing.T, host string, port int) int {
	t.Helper()
	ln, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				d, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
				if err != nil {
					return
				}
				defer d.Close()
				go io.Copy(d, c)
				io.Copy(c, d)
			}()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestSendUnreachableAndTimeout(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	a := mailer.Account{Host: "127.0.0.1", Port: port, Security: mailer.TLS, Username: user, Password: pass, To: user}
	err = (&mailer.Client{}).Send(context.Background(), a, message(t))
	if !mailer.IsKind(err, mailer.KindUnreachable) || err.Error() != "Couldn't reach 127.0.0.1." {
		t.Fatalf("closed port: %v", err)
	}

	// A server that never answers.
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	go func() {
		for {
			c, err := silent.Accept()
			if err != nil {
				return
			}
			defer c.Close()
		}
	}()
	a.Port = silent.Addr().(*net.TCPAddr).Port
	a.Security = mailer.StartTLS
	start := time.Now()
	err = (&mailer.Client{Timeout: 300 * time.Millisecond}).Send(context.Background(), a, message(t))
	if !mailer.IsKind(err, mailer.KindTimeout) || time.Since(start) > 5*time.Second {
		t.Fatalf("silent server: %v after %v", err, time.Since(start))
	}

	// Stopping ctx stops the send.
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	start = time.Now()
	err = (&mailer.Client{}).Send(ctx, a, message(t))
	if !mailer.IsKind(err, mailer.KindCanceled) || time.Since(start) > 5*time.Second {
		t.Fatalf("canceled: %v after %v", err, time.Since(start))
	}
}

func TestSendRejected(t *testing.T) {
	s := mailtest.Start(t, mailtest.ImplicitTLS, user, pass)
	s.SetFailMail(true)
	err := (&mailer.Client{RootCAs: s.Pool}).Send(context.Background(), account(s, mailer.TLS), message(t))
	if !mailer.IsKind(err, mailer.KindRejected) || strings.Contains(err.Error(), "Sending refused") {
		t.Fatalf("err = %v", err)
	}
}

func TestSendBadAddresses(t *testing.T) {
	a := mailer.Account{Host: "127.0.0.1", Port: 1, Security: mailer.TLS, Username: user, Password: pass, To: "x@y.z\r\nBcc: a@b.c"}
	if err := (&mailer.Client{}).Send(context.Background(), a, nil); !mailer.IsKind(err, mailer.KindAddress) {
		t.Fatalf("err = %v", err)
	}
	if _, err := mailer.Build(user, "Pat <pat@example.com>", time.Now(), mailer.Message{}); !errors.Is(err, mailer.ErrAddress) {
		t.Fatalf("build = %v", err)
	}
}

// parse reads a built message back, failing on anything unexpected.
func parse(t testing.TB, raw []byte) (*mail.Message, string, string) {
	t.Helper()
	m, err := mail.ReadMessage(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatalf("read message: %v\n%q", err, raw)
	}
	want := map[string]bool{"From": true, "To": true, "Subject": true, "Date": true, "Message-Id": true,
		"Mime-Version": true, "Content-Type": true, "Content-Transfer-Encoding": true, "Auto-Submitted": true}
	for k, v := range m.Header {
		if !want[k] || len(v) != 1 {
			t.Fatalf("header %q = %q", k, v)
		}
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(m.Header.Get("Subject"))
	if err != nil {
		t.Fatalf("decode subject: %v", err)
	}
	body, err := io.ReadAll(quotedprintable.NewReader(m.Body))
	if err != nil {
		t.Fatalf("decode body: %v", err)
	}
	for _, line := range strings.Split(string(raw), "\r\n") {
		if len(line) > 998 {
			t.Fatalf("line of %d bytes", len(line))
		}
	}
	if strings.Contains(strings.ReplaceAll(string(raw), "\r\n", ""), "\n") || strings.Contains(strings.ReplaceAll(string(raw), "\r\n", ""), "\r") {
		t.Fatalf("bare line break in %q", raw)
	}
	return m, subject, string(body)
}

func TestBuildHeaderInjection(t *testing.T) {
	subject := "Engineer\r\nBcc: victim@example.com\r\n\r\nInjected body\u2028X-Evil: 1"
	raw, err := mailer.Build(user, user, time.Now(), mailer.Message{Subject: subject, Body: "Hi\rthere\x00\n"})
	if err != nil {
		t.Fatal(err)
	}
	m, s, body := parse(t, raw)
	if m.Header.Get("Bcc") != "" || m.Header.Get("X-Evil") != "" {
		t.Fatalf("injected header: %v", m.Header)
	}
	if s != "Engineer Bcc: victim@example.com Injected body X-Evil: 1" {
		t.Errorf("subject = %q", s)
	}
	if body != "Hi\r\nthere\r\n" {
		t.Errorf("body = %q", body)
	}
	if !strings.HasPrefix(m.Header.Get("Message-Id"), "<") || !strings.HasSuffix(m.Header.Get("Message-Id"), "@example.com>") {
		t.Errorf("message id = %q", m.Header.Get("Message-Id"))
	}
	if _, err := m.Header.Date(); err != nil {
		t.Errorf("date: %v", err)
	}
}

func TestBuildLongUnicodeSubject(t *testing.T) {
	raw, err := mailer.Build(user, user, time.Now(), mailer.Message{Subject: strings.Repeat("工程师 🚀 ", 100), Body: strings.Repeat("é", 5000)})
	if err != nil {
		t.Fatal(err)
	}
	_, s, body := parse(t, raw)
	if n := len([]rune(s)); n != mailer.MaxSubject || !strings.HasSuffix(s, "\u2026") {
		t.Errorf("subject %d runes: %q", n, s)
	}
	if body != strings.Repeat("é", 5000) {
		t.Errorf("body changed")
	}
}

// FuzzBuild checks that no subject or body adds a header, breaks a line
// outside CRLF, or fails to read back as what was meant.
func FuzzBuild(f *testing.F) {
	f.Add("Engineer\r\nBcc: x@y.z", "body\r\n.\r\nmore")
	f.Add("=?UTF-8?B?QmNjOiB4QHkueg==?=", "\x00\x1b[31m")
	f.Add("工程师\u2028\u0085", "line\u2029break")
	f.Add(strings.Repeat("a", 2000), strings.Repeat("=", 1000))
	f.Fuzz(func(t *testing.T, subject, body string) {
		raw, err := mailer.Build(user, "pat.alerts@example.com", time.Unix(1_800_000_000, 0), mailer.Message{Subject: subject, Body: body})
		if err != nil {
			t.Fatal(err)
		}
		m, s, got := parse(t, raw)
		if want := mailer.HeaderText(subject, mailer.MaxSubject); s != want {
			t.Fatalf("subject %q, want %q", s, want)
		}
		if m.Header.Get("To") != "<pat.alerts@example.com>" || m.Header.Get("From") != "<"+user+">" {
			t.Fatalf("addresses changed: %v", m.Header)
		}
		want := strings.ReplaceAll(mailer.BodyText(body), "\n", "\r\n")
		if got != want {
			t.Fatalf("body %q, want %q", got, want)
		}
	})
}

// A server that sends an endless reply is cut off at MaxServerBytes, long
// before the timeout, instead of filling memory.
func TestSendCapsServerReply(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	sent := make(chan int64, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		n, _ := c.Write([]byte("220 "))
		total := int64(n)
		chunk := []byte(strings.Repeat("a", 64<<10))
		for total < 64*mailer.MaxServerBytes {
			m, err := c.Write(chunk)
			total += int64(m)
			if err != nil {
				break
			}
		}
		sent <- total
	}()
	a := mailer.Account{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, Security: mailer.StartTLS, Username: user, Password: pass, To: user}
	start := time.Now()
	err = (&mailer.Client{Timeout: 20 * time.Second}).Send(context.Background(), a, message(t))
	if !mailer.IsKind(err, mailer.KindServer) || time.Since(start) > 10*time.Second {
		t.Fatalf("endless reply: %v after %v", err, time.Since(start))
	}
	if strings.Contains(err.Error(), "aaaa") {
		t.Fatalf("error holds the server's reply: %v", err)
	}
	if n := <-sent; n >= 64*mailer.MaxServerBytes {
		t.Fatalf("client read all %d bytes", n)
	}
}
