package services

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/DingVersion3/zelverra/internal/mailer"
	"github.com/DingVersion3/zelverra/internal/mailer/mailtest"
	"github.com/DingVersion3/zelverra/internal/secrets"
)

// Every person, server and password here is made up.

// failSetSecrets is a secret store whose Set fails.
type failSetSecrets struct{ secrets.Store }

func (failSetSecrets) Set(context.Context, string, string) error { return errors.New("store locked") }

// A saved app password is never kept for another host, port or username:
// a blank password there is refused, and the old one is deleted before the
// new account is saved, so it can't go to a misspelled or new server.
func TestAlertsPasswordStaysWithItsServer(t *testing.T) {
	ctx := context.Background()
	e := newAlertsEnv(t, mailtest.StartTLS)
	gmail := EmailAccountInput{PresetID: "gmail", Username: alertUser, AppPassword: alertPassword}
	if _, err := e.alerts.SaveEmail(ctx, gmail); err != nil {
		t.Fatal(err)
	}
	// Same server and login: the blank password keeps the saved one.
	keep := gmail
	keep.AppPassword, keep.To = "", "pat.alerts@example.com"
	if _, err := e.alerts.SaveEmail(ctx, keep); err != nil {
		t.Fatalf("same server, blank password: %v", err)
	}

	moves := map[string]EmailAccountInput{
		"misspelled host": {PresetID: "other", Host: "smtp.gmial.com", Port: 587, Security: EmailSecurityStartTLS, Username: alertUser},
		"other provider":  {PresetID: "yahoo", Username: alertUser},
		"other port":      {PresetID: "other", Host: "smtp.gmail.com", Port: 2525, Security: EmailSecurityStartTLS, Username: alertUser},
		"other username":  {PresetID: "gmail", Username: "sam.example@example.com"},
	}
	for name, in := range moves {
		if _, err := e.alerts.SaveEmail(ctx, in); !errors.Is(err, ErrEmailPassword) {
			t.Errorf("%s with a blank password: %v, want ErrEmailPassword", name, err)
		}
	}
	v := e.view(t)
	if v.Email == nil || v.Email.Host != "smtp.gmail.com" || v.Email.Port != 587 || !v.Email.HasPassword {
		t.Fatalf("refused moves changed the account: %+v", v.Email)
	}
	if pw, _ := e.sec.Get(ctx, AlertPasswordName); pw != alertPassword {
		t.Fatal("refused moves changed the saved password")
	}

	// Moving with a new password: if saving the new one fails, the old one
	// is already gone, never left for the new server.
	moved := moves["misspelled host"]
	moved.AppPassword = "made-up-" + "other-password"
	real := e.alerts.sec
	e.alerts.sec = failSetSecrets{real}
	if _, err := e.alerts.SaveEmail(ctx, moved); err == nil {
		t.Fatal("saved with a failing credential store")
	}
	e.alerts.sec = real
	if _, err := e.sec.Get(ctx, AlertPasswordName); !errors.Is(err, secrets.ErrNotFound) {
		t.Fatalf("old password left after moving the account: %v", err)
	}
	if v := e.view(t); v.Email == nil || v.Email.Host != "smtp.gmail.com" || v.Email.HasPassword {
		t.Fatalf("after the failed move = %+v", v.Email)
	}
	if _, err := e.alerts.SaveEmail(ctx, keep); !errors.Is(err, ErrEmailPassword) {
		t.Fatalf("blank password after the old one was removed: %v", err)
	}

	// With the new password typed, the move saves.
	if _, err := e.alerts.SaveEmail(ctx, moved); err != nil {
		t.Fatal(err)
	}
	if pw, _ := e.sec.Get(ctx, AlertPasswordName); pw != moved.AppPassword {
		t.Fatal("new password not saved")
	}
}

// sendHook is a mail sender that records each account it is given and runs
// a hook before answering.
type sendHook struct {
	mu    sync.Mutex
	got   []mailer.Account
	hook  func(n int, ctx context.Context)
	reply error
}

func (s *sendHook) Send(ctx context.Context, a mailer.Account, _ []byte) error {
	s.mu.Lock()
	s.got = append(s.got, a)
	n := len(s.got)
	s.mu.Unlock()
	if s.hook != nil {
		s.hook(n, ctx)
	}
	return s.reply
}

// The account is read with its password for every send, so a change made
// during a pass is seen at once: the new password only goes to the new
// server, and turning alerts off stops the rest of the pass.
func TestAlertsSendReadsAccountFresh(t *testing.T) {
	ctx := context.Background()
	e := newAlertsEnv(t, mailtest.StartTLS)
	e.on(t)
	e.job(t, "t:1", "Acme Robotics", "Backend Engineer", "Go")
	e.job(t, "t:2", "Acme Robotics", "Platform Engineer", "Go")
	e.job(t, "t:3", "Acme Robotics", "Data Engineer", "Go")
	newPassword := "made-up-" + "new-password"
	h := &sendHook{}
	h.hook = func(n int, _ context.Context) {
		switch n {
		case 1:
			if _, err := e.alerts.SaveEmail(ctx, EmailAccountInput{PresetID: "other", Host: "mail.example.net", Port: 465,
				Security: EmailSecurityTLS, Username: alertUser, AppPassword: newPassword}); err != nil {
				t.Error(err)
			}
		case 2:
			if _, err := e.alerts.SetAlertsOn(ctx, false); err != nil {
				t.Error(err)
			}
		}
	}
	e.alerts.mail = h
	e.pass(t, false)
	if len(h.got) != 2 {
		t.Fatalf("sent %d alerts, want 2 (the third after alerts went off)", len(h.got))
	}
	if h.got[0].Host != e.srv.Host || h.got[0].Password != alertPassword {
		t.Errorf("first send went to %s with the wrong password", h.got[0].Host)
	}
	if h.got[1].Host != "mail.example.net" || h.got[1].Password != newPassword {
		t.Errorf("second send went to %s; the password must match its server", h.got[1].Host)
	}
	var n int
	if err := e.conn.QueryRow(`SELECT count(*) FROM alerts_sent`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("alerts recorded = %d, %v; want 2", n, err)
	}
}

// An alert the server accepted is recorded even when the app stops right
// after, so the next start doesn't send it again.
func TestAlertsSentJustBeforeStopNotSentAgain(t *testing.T) {
	e := newAlertsEnv(t, mailtest.StartTLS)
	e.on(t)
	e.job(t, "t:1", "Acme Robotics", "Backend Engineer", "Go")
	ctx, cancel := context.WithCancel(context.Background())
	h := &sendHook{hook: func(int, context.Context) { cancel() }}
	e.alerts.mail = h
	if err := e.alerts.pass(ctx, false); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	var state string
	if err := e.conn.QueryRow(`SELECT state FROM alerts_sent`).Scan(&state); err != nil || state != alertSent {
		t.Fatalf("alert record = %q, %v; want sent", state, err)
	}
	e.pass(t, true)
	if len(h.got) != 1 {
		t.Fatalf("sent %d times, want once", len(h.got))
	}
	if v := e.view(t); v.LastSentAt == "" {
		t.Fatalf("send not saved: %+v", v)
	}

	// The same for the digest.
	e.job(t, "t:2", "Other Robotics", "Support Engineer", "Go")
	e.setClock(e.now().Add(26 * time.Hour))
	ctx, cancel = context.WithCancel(context.Background())
	h.hook = func(int, context.Context) { cancel() }
	if err := e.alerts.pass(ctx, false); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	h.hook = nil
	e.pass(t, true)
	if len(h.got) != 2 {
		t.Fatalf("sent %d emails, want 2 (the digest once)", len(h.got))
	}
}
