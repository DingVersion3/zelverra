package mailer_test

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/DingVersion3/zelverra/internal/mailer"
	"github.com/DingVersion3/zelverra/internal/mailer/mailtest"
)

// Abuse tests: servers that are broken or hostile. Each send must end
// soon, with a plain error, without the password or the message going
// out, and without reading without bound.

// noLoginSent fails if the server saw a login or a message.
func noLoginSent(t *testing.T, s *mailtest.Server) {
	t.Helper()
	if s.Logins() != 0 || len(s.Messages()) != 0 {
		t.Fatalf("logged in or sent: logins %d, messages %d", s.Logins(), len(s.Messages()))
	}
	for _, c := range s.Commands() {
		if strings.Contains(c, pass) || strings.HasPrefix(strings.ToUpper(c), "AUTH") {
			t.Fatalf("command %q sent", c)
		}
	}
}

func TestSendStartTLSHandshakeFails(t *testing.T) {
	s := mailtest.Start(t, mailtest.BadStartTLS, user, pass)
	c := &mailer.Client{RootCAs: s.Pool, Timeout: 5 * time.Second}
	start := time.Now()
	err := c.Send(context.Background(), account(s, mailer.StartTLS), message(t))
	if !mailer.IsKind(err, mailer.KindTLS) {
		t.Fatalf("err = %v, want a TLS failure", err)
	}
	if d := time.Since(start); d > 4*time.Second {
		t.Errorf("took %s", d)
	}
	noLoginSent(t, s)
}

func TestSendEndlessGreetingAndReply(t *testing.T) {
	for _, mode := range []mailtest.Mode{mailtest.EndlessGreeting, mailtest.EndlessReply} {
		s := mailtest.Start(t, mode, user, pass)
		c := &mailer.Client{RootCAs: s.Pool, Timeout: 20 * time.Second}
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		start := time.Now()
		err := c.Send(context.Background(), account(s, mailer.StartTLS), message(t))
		runtime.ReadMemStats(&after)
		if !mailer.IsKind(err, mailer.KindServer) || err.Error() != "The mail server ran into a problem; try again later." {
			t.Fatalf("mode %d: err = %v", mode, err)
		}
		// Cut off at the cap, not at the timeout.
		if d := time.Since(start); d > 10*time.Second {
			t.Errorf("mode %d: took %s", mode, d)
		}
		// The cap is 1 MiB; textproto copies lines a few times over.
		if got := after.TotalAlloc - before.TotalAlloc; got > 64<<20 {
			t.Errorf("mode %d: allocated %d MiB reading the reply", mode, got>>20)
		}
		noLoginSent(t, s)
	}
}

func TestSendServerNeverAnswers(t *testing.T) {
	for _, tc := range []struct {
		mode mailtest.Mode
		sec  mailer.Security
	}{
		{mailtest.Silent, mailer.StartTLS},
		{mailtest.Silent, mailer.TLS}, // stuck in the TLS handshake
		{mailtest.SilentAfterHello, mailer.StartTLS},
	} {
		s := mailtest.Start(t, tc.mode, user, pass)
		c := &mailer.Client{RootCAs: s.Pool, Timeout: 500 * time.Millisecond}
		start := time.Now()
		err := c.Send(context.Background(), account(s, tc.sec), message(t))
		if !mailer.IsKind(err, mailer.KindTimeout) {
			t.Errorf("mode %d %s: err = %v, want a timeout", tc.mode, tc.sec, err)
		}
		if d := time.Since(start); d < 400*time.Millisecond || d > 3*time.Second {
			t.Errorf("mode %d %s: ended after %s, want about the 500ms timeout", tc.mode, tc.sec, d)
		}
		noLoginSent(t, s)
	}
}

// A server that goes silent is also ended by the caller stopping.
func TestSendSilentServerCanceled(t *testing.T) {
	s := mailtest.Start(t, mailtest.SilentAfterHello, user, pass)
	c := &mailer.Client{RootCAs: s.Pool, Timeout: time.Minute}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	start := time.Now()
	err := c.Send(ctx, account(s, mailer.StartTLS), message(t))
	if !mailer.IsKind(err, mailer.KindCanceled) || time.Since(start) > 3*time.Second {
		t.Fatalf("err = %v after %s", err, time.Since(start))
	}
}

// Addresses with spaces, line breaks or invisible characters of any
// script are refused before anything is built or sent.
func TestValidAddressHiddenCharacters(t *testing.T) {
	for _, a := range []string{"pat\u00a0x@example.com", "pat@x\u2028.com", "pat\u202eexample@example.com",
		"pat\u200b@example.com", "pat@example.com\u0085", "pat\u3000@example.com", "pa\xfft@example.com"} {
		if mailer.ValidAddress(a) {
			t.Errorf("%q accepted", a)
		}
		if _, err := mailer.Build(a, "pat.alerts@example.com", time.Unix(0, 0), mailer.Message{}); err == nil {
			t.Errorf("Build from %q", a)
		}
	}
	for _, a := range []string{"pat.example@example.com", "pat+jobs@example.co.uk", "pat@[192.0.2.1]", "pät@example.com"} {
		if !mailer.ValidAddress(a) {
			t.Errorf("%q refused", a)
		}
	}
}
