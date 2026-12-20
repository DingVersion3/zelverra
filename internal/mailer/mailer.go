// Package mailer sends email over SMTP, always encrypted: TLS from the
// first byte (usually port 465) or STARTTLS (usually port 587). A server
// that doesn't offer STARTTLS is refused before anything is sent, so the
// login and the message never cross the network in plain text. The
// server's certificate is checked against its host name as any TLS client
// does.
//
// Errors say what went wrong in plain words and never hold the password,
// the message or the server's own reply text.
package mailer

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"net/textproto"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Security is how the connection to the server is encrypted.
type Security string

const (
	// TLS: TLS from the first byte.
	TLS Security = "tls"
	// StartTLS: upgraded with STARTTLS before logging in.
	StartTLS Security = "starttls"
)

// Account is where and how to send.
type Account struct {
	Host     string
	Port     int
	Security Security
	// Username logs in and is the From address.
	Username string
	Password string
	// To is where the message goes.
	To string
}

// MaxServerBytes caps everything read from the server in one send. Its
// replies are a few short lines.
const MaxServerBytes = 1 << 20

// errServerTooLong: the server sent more than MaxServerBytes.
var errServerTooLong = errors.New("the mail server sent too much")

// cappedConn fails reads once left bytes have been read.
type cappedConn struct {
	net.Conn
	left int64
}

func (c *cappedConn) Read(p []byte) (int, error) {
	if c.left <= 0 {
		return 0, errServerTooLong
	}
	if int64(len(p)) > c.left {
		p = p[:c.left]
	}
	n, err := c.Conn.Read(p)
	c.left -= int64(n)
	return n, err
}

// Default timeouts.
const (
	DefaultDialTimeout = 30 * time.Second
	DefaultTimeout     = 30 * time.Second
)

// Client sends messages. The zero value is ready to use.
type Client struct {
	// DialTimeout limits connecting; Timeout limits the whole send,
	// connecting included. Zero means the defaults.
	DialTimeout time.Duration
	Timeout     time.Duration
	// RootCAs, when set, replaces the system's trusted certificates.
	// Only tests set it, to trust their own server.
	RootCAs *x509.CertPool
	// LocalName is the name given in EHLO; "localhost" when empty, so the
	// computer's own name is not sent.
	LocalName string
}

// Kind is what went wrong.
type Kind int

const (
	KindUnreachable Kind = iota + 1
	KindTimeout
	KindNoStartTLS
	KindCertificate
	KindTLS
	KindNoLogin
	KindAuth
	KindRejected
	KindServer
	KindCanceled
	KindAddress
)

// Error is a failed send, in plain words.
type Error struct {
	Kind Kind
	Host string
	err  error
}

func (e *Error) Error() string {
	switch e.Kind {
	case KindUnreachable:
		return "Couldn't reach " + e.Host + "."
	case KindTimeout:
		return e.Host + " took too long to answer."
	case KindNoStartTLS:
		return e.Host + " doesn't offer an encrypted connection (STARTTLS), so nothing was sent."
	case KindCertificate:
		return e.Host + "'s security certificate couldn't be verified, so nothing was sent."
	case KindTLS:
		return "Couldn't make an encrypted connection to " + e.Host + "."
	case KindNoLogin:
		return e.Host + " doesn't accept a password login."
	case KindAuth:
		return "The mail server refused the app password."
	case KindRejected:
		return "The mail server refused to send the message."
	case KindCanceled:
		return "Sending was stopped."
	case KindAddress:
		return "The email address isn't valid."
	default:
		return "The mail server ran into a problem; try again later."
	}
}

// Unwrap returns the cause, for errors.Is. The cause may hold the
// server's reply: show Error, never the cause.
func (e *Error) Unwrap() error { return e.err }

// IsKind reports whether err is a mailer error of kind k.
func IsKind(err error, k Kind) bool {
	var e *Error
	return errors.As(err, &e) && e.Kind == k
}

// Send sends msg, built with Build, from a.Username to a.To.
func (c *Client) Send(ctx context.Context, a Account, msg []byte) (err error) {
	fail := func(k Kind, cause error) error { return &Error{Kind: k, Host: a.Host, err: cause} }
	if !ValidAddress(a.Username) || !ValidAddress(a.To) {
		return fail(KindAddress, nil)
	}
	if a.Host == "" || strings.ContainsAny(a.Host, " \t\r\n/@") || a.Port < 1 || a.Port > 65535 {
		return fail(KindUnreachable, nil)
	}
	if a.Security != TLS && a.Security != StartTLS {
		return fail(KindTLS, errors.New("unknown security"))
	}

	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	dialTimeout := c.DialTimeout
	if dialTimeout <= 0 {
		dialTimeout = DefaultDialTimeout
	}

	addr := net.JoinHostPort(a.Host, strconv.Itoa(a.Port))
	d := net.Dialer{Timeout: dialTimeout}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return c.classify(ctx, a, KindUnreachable, err)
	}
	defer conn.Close()
	// A server (or anyone between it and STARTTLS) can't fill memory with
	// an endless reply before the deadline.
	conn = &cappedConn{Conn: conn, left: MaxServerBytes}
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return fail(KindServer, err)
	}
	// Ending ctx ends the conversation at once.
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()

	cfg := &tls.Config{ServerName: a.Host, RootCAs: c.RootCAs, MinVersion: tls.VersionTLS12}
	if a.Security == TLS {
		tc := tls.Client(conn, cfg)
		if err := tc.HandshakeContext(ctx); err != nil {
			return c.classify(ctx, a, KindTLS, err)
		}
		conn = tc
	}

	sc, err := smtp.NewClient(conn, a.Host)
	if err != nil {
		return c.classify(ctx, a, KindServer, err)
	}
	defer sc.Close()
	name := c.LocalName
	if name == "" {
		name = "localhost"
	}
	if err := sc.Hello(name); err != nil {
		return c.classify(ctx, a, KindServer, err)
	}
	if a.Security == StartTLS {
		if ok, _ := sc.Extension("STARTTLS"); !ok {
			return fail(KindNoStartTLS, nil)
		}
		if err := sc.StartTLS(cfg); err != nil {
			return c.classify(ctx, a, KindTLS, err)
		}
	}
	// Only past this point is the connection encrypted.
	if st, ok := sc.TLSConnectionState(); !ok || !st.HandshakeComplete {
		return fail(KindTLS, errors.New("connection not encrypted"))
	}

	ok, mechs := sc.Extension("AUTH")
	if !ok {
		return fail(KindNoLogin, nil)
	}
	var auth smtp.Auth
	switch m := strings.Fields(strings.ToUpper(mechs)); {
	case slices.Contains(m, "PLAIN"):
		auth = smtp.PlainAuth("", a.Username, a.Password, a.Host)
	case slices.Contains(m, "LOGIN"):
		auth = &loginAuth{user: a.Username, pass: a.Password, host: a.Host}
	default:
		return fail(KindNoLogin, nil)
	}
	if err := sc.Auth(auth); err != nil {
		return c.classify(ctx, a, KindAuth, err)
	}
	if err := sc.Mail(a.Username); err != nil {
		return c.classify(ctx, a, KindRejected, err)
	}
	if err := sc.Rcpt(a.To); err != nil {
		return c.classify(ctx, a, KindRejected, err)
	}
	w, err := sc.Data()
	if err != nil {
		return c.classify(ctx, a, KindRejected, err)
	}
	if _, err := w.Write(msg); err != nil {
		return c.classify(ctx, a, KindServer, err)
	}
	if err := w.Close(); err != nil {
		return c.classify(ctx, a, KindRejected, err)
	}
	// The message is accepted; a failed goodbye changes nothing.
	_ = sc.Quit()
	return nil
}

// classify turns err into an Error, with kind def unless the cause says
// more (a timeout, a stop, a bad certificate, a server error code).
func (c *Client) classify(ctx context.Context, a Account, def Kind, err error) error {
	k := def
	var certErr *tls.CertificateVerificationError
	var hostErr x509.HostnameError
	var authErr x509.UnknownAuthorityError
	var invalidErr x509.CertificateInvalidError
	var tpErr *textproto.Error
	var netErr net.Error
	switch {
	case errors.Is(err, errServerTooLong):
		k = KindServer
	case errors.Is(ctx.Err(), context.Canceled):
		k = KindCanceled
	case errors.Is(ctx.Err(), context.DeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
		k = KindTimeout
	case errors.As(err, &certErr), errors.As(err, &hostErr), errors.As(err, &authErr), errors.As(err, &invalidErr):
		k = KindCertificate
	case errors.As(err, &netErr) && netErr.Timeout():
		k = KindTimeout
	case errors.As(err, &tpErr):
		switch {
		case def == KindAuth && (tpErr.Code == 535 || tpErr.Code == 534 || tpErr.Code == 530):
			k = KindAuth
		case def == KindAuth && tpErr.Code == 504:
			k = KindNoLogin
		case tpErr.Code >= 500:
			if def == KindAuth {
				k = KindAuth
			} else {
				k = KindRejected
			}
		default:
			k = KindServer
		}
	case def == KindAuth:
		// net/smtp's own refusals (no TLS, wrong host) and unexpected
		// replies: not the password's fault.
		k = KindServer
	}
	return &Error{Kind: k, Host: a.Host, err: fmt.Errorf("send through %s: %w", a.Host, err)}
}

// loginAuth is the LOGIN mechanism, for servers without PLAIN. Like
// smtp.PlainAuth it refuses to send the password unencrypted.
type loginAuth struct {
	user, pass, host string
	step             int
}

func (l *loginAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if !server.TLS {
		return "", nil, errors.New("unencrypted connection")
	}
	if server.Name != l.host {
		return "", nil, errors.New("wrong host name")
	}
	return "LOGIN", nil, nil
}

func (l *loginAuth) Next(_ []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	l.step++
	switch l.step {
	case 1:
		return []byte(l.user), nil
	case 2:
		return []byte(l.pass), nil
	}
	return nil, errors.New("unexpected login challenge")
}
