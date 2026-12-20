// Package mailtest is a small SMTP server for tests: TLS from the first
// byte or STARTTLS, with a self-signed certificate for 127.0.0.1, PLAIN
// and LOGIN logins with one made-up password, and every accepted message
// kept in memory. Only tests use it.
package mailtest

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"io"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// Mode is how the server encrypts.
type Mode int

const (
	// ImplicitTLS: TLS from the first byte.
	ImplicitTLS Mode = iota
	// StartTLS: plain greeting, STARTTLS offered.
	StartTLS
	// NoStartTLS: plain only, never offers STARTTLS, but offers AUTH in
	// the clear, as a hostile or broken server might.
	NoStartTLS
	// BadStartTLS offers STARTTLS and says go ahead, then sends bytes
	// that aren't a TLS handshake.
	BadStartTLS
	// Silent accepts the connection and never says anything.
	Silent
	// EndlessGreeting sends a greeting line that never ends.
	EndlessGreeting
	// EndlessReply greets normally, then answers EHLO with a many-line
	// reply that never ends.
	EndlessReply
	// SilentAfterHello answers EHLO, then never answers again.
	SilentAfterHello
)

// endless writes the same line, or the same unfinished line, until the
// client goes away, and returns how many bytes it wrote.
func endless(c net.Conn, prefix, line string) int64 {
	n, _ := c.Write([]byte(prefix))
	total := int64(n)
	chunk := []byte(strings.Repeat(line, 4096/len(line)+1))
	for {
		n, err := c.Write(chunk)
		total += int64(n)
		if err != nil {
			return total
		}
	}
}

// Message is one accepted message.
type Message struct {
	From, To string
	Data     string
}

// Server is a running test server.
type Server struct {
	Host string
	Port int
	// Pool trusts the server's certificate.
	Pool *x509.CertPool
	// User and Password are the login it accepts.
	User, Password string

	ln   net.Listener
	cert tls.Certificate
	mode Mode

	mu       sync.Mutex
	messages []Message
	commands []string // every command line received, logins included
	logins   int
	flooded  int64
	failMail bool
	wg       sync.WaitGroup
}

// Start starts a server in mode that accepts user and password, closed
// when the test ends.
func Start(t testing.TB, mode Mode, user, password string) *Server {
	t.Helper()
	cert, pool := selfSigned(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, Pool: pool, User: user, Password: password,
		ln: ln, cert: cert, mode: mode}
	s.wg.Go(s.serve)
	t.Cleanup(func() {
		ln.Close()
		s.wg.Wait()
	})
	return s
}

// SetFailMail makes the server refuse MAIL FROM (or accept it again).
func (s *Server) SetFailMail(fail bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failMail = fail
}

// Messages returns the messages accepted so far.
func (s *Server) Messages() []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Message(nil), s.messages...)
}

// Commands returns every command line received so far.
func (s *Server) Commands() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.commands...)
}

// Flooded is how many bytes the endless modes wrote before the client
// went away.
func (s *Server) Flooded() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.flooded
}

func (s *Server) addFlooded(n int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flooded += n
}

// Logins counts login attempts.
func (s *Server) Logins() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.logins
}

func (s *Server) serve() {
	for {
		c, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.wg.Go(func() {
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(20 * time.Second))
			s.session(c)
		})
	}
}

func (s *Server) tlsConfig() *tls.Config {
	return &tls.Config{Certificates: []tls.Certificate{s.cert}, MinVersion: tls.VersionTLS12}
}

func (s *Server) session(c net.Conn) {
	secure := false
	if s.mode == ImplicitTLS {
		tc := tls.Server(c, s.tlsConfig())
		if err := tc.Handshake(); err != nil {
			return
		}
		c, secure = tc, true
	}
	switch s.mode {
	case Silent:
		_, _ = io.Copy(io.Discard, c)
		return
	case EndlessGreeting:
		s.addFlooded(endless(c, "220 ", "x"))
		return
	}
	r := bufio.NewReader(c)
	w := bufio.NewWriter(c)
	reply := func(lines ...string) bool {
		for _, l := range lines {
			w.WriteString(l + "\r\n")
		}
		return w.Flush() == nil
	}
	readLine := func() (string, bool) {
		l, err := r.ReadString('\n')
		if err != nil {
			return "", false
		}
		l = strings.TrimRight(l, "\r\n")
		s.mu.Lock()
		s.commands = append(s.commands, l)
		s.mu.Unlock()
		return l, true
	}
	if !reply("220 mailtest ESMTP") {
		return
	}
	var from, to string
	for {
		line, ok := readLine()
		if !ok {
			return
		}
		verb := strings.ToUpper(strings.SplitN(line, " ", 2)[0])
		arg := ""
		if i := strings.IndexByte(line, ' '); i >= 0 {
			arg = line[i+1:]
		}
		switch verb {
		case "EHLO", "HELO":
			switch s.mode {
			case EndlessReply:
				s.addFlooded(endless(c, "", "250-mailtest says hello again\r\n"))
				return
			case SilentAfterHello:
				defer func() { _, _ = io.Copy(io.Discard, c) }()
			}
			lines := []string{"250-mailtest"}
			if (s.mode == StartTLS || s.mode == BadStartTLS || s.mode == SilentAfterHello) && !secure {
				lines = append(lines, "250-STARTTLS")
			}
			if secure || s.mode == NoStartTLS {
				lines = append(lines, "250-AUTH PLAIN LOGIN")
			}
			lines = append(lines, "250 8BITMIME")
			reply(lines...)
		case "STARTTLS":
			if s.mode == SilentAfterHello {
				return // the deferred copy keeps the line open, silent
			}
			if s.mode == BadStartTLS {
				reply("220 go ahead")
				_, _ = c.Write([]byte("this is not a TLS handshake\r\n"))
				return
			}
			if s.mode != StartTLS || secure {
				reply("502 not offered")
				continue
			}
			reply("220 go ahead")
			tc := tls.Server(c, s.tlsConfig())
			if err := tc.Handshake(); err != nil {
				return
			}
			c, secure = tc, true
			r, w = bufio.NewReader(c), bufio.NewWriter(c)
		case "AUTH":
			s.mu.Lock()
			s.logins++
			s.mu.Unlock()
			parts := strings.Fields(arg)
			var user, pass string
			switch {
			case len(parts) >= 1 && strings.EqualFold(parts[0], "PLAIN"):
				enc := ""
				if len(parts) == 2 {
					enc = parts[1]
				} else {
					reply("334 ")
					if enc, ok = readLine(); !ok {
						return
					}
				}
				raw, _ := base64.StdEncoding.DecodeString(enc)
				f := strings.Split(string(raw), "\x00")
				if len(f) == 3 {
					user, pass = f[1], f[2]
				}
			case len(parts) >= 1 && strings.EqualFold(parts[0], "LOGIN"):
				reply("334 " + base64.StdEncoding.EncodeToString([]byte("Username:")))
				u, ok := readLine()
				if !ok {
					return
				}
				reply("334 " + base64.StdEncoding.EncodeToString([]byte("Password:")))
				p, ok := readLine()
				if !ok {
					return
				}
				ub, _ := base64.StdEncoding.DecodeString(u)
				pb, _ := base64.StdEncoding.DecodeString(p)
				user, pass = string(ub), string(pb)
			}
			if user == s.User && pass == s.Password {
				reply("235 2.7.0 Accepted")
			} else {
				reply("535 5.7.8 Username and Password not accepted")
			}
		case "MAIL":
			s.mu.Lock()
			fail := s.failMail
			s.mu.Unlock()
			if fail {
				reply("550 5.7.1 Sending refused")
				continue
			}
			from = addr(arg)
			reply("250 OK")
		case "RCPT":
			to = addr(arg)
			reply("250 OK")
		case "DATA":
			reply("354 go ahead")
			var b strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				l = strings.TrimPrefix(l, ".")
				b.WriteString(l)
			}
			s.mu.Lock()
			s.messages = append(s.messages, Message{From: from, To: to, Data: b.String()})
			s.mu.Unlock()
			reply("250 OK queued")
		case "RSET", "NOOP":
			reply("250 OK")
		case "QUIT":
			reply("221 bye")
			return
		default:
			reply("502 unknown")
		}
	}
}

func addr(arg string) string {
	i, j := strings.IndexByte(arg, '<'), strings.IndexByte(arg, '>')
	if i < 0 || j < i {
		return ""
	}
	return arg[i+1 : j]
}

// selfSigned makes a certificate for 127.0.0.1 and a pool that trusts it.
func selfSigned(t testing.TB) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "mailtest"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:              []string{"localhost"},
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, pool
}
