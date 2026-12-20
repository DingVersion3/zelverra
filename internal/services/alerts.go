package services

import (
	"context"
	"errors"
	"net/mail"
	"regexp"
	"strings"
	"sync"
)

// Phase 8 contract: email alerts. Zelverra sends alerts from the user's own
// email account to the user, over SMTP with an app password. Alerts carry
// public job information only (title, company, place, salary, link), never
// anything from the fact bank or a resume.
//
// Two kinds of alert:
//   - Instant: a Tier 1 company, passes every rule, nothing waiting in the
//     review queue, not ghost-flagged, and at most one of the posting's
//     skills missing from the user's. Sent as soon as the posting is read.
//   - Daily digest: every other posting that passes the rules, found since
//     the last digest. Sent at DigestTime, or on the next start when
//     Zelverra was closed then.
//
// The stub below keeps its state in memory; the real service replaces it.

// EventAlerts fires with an AlertsView whenever the alert settings or the
// last send result change.
const EventAlerts = "alerts:changed"

// EmailSecurity is how the connection to the mail server is encrypted.
// Plain, unencrypted SMTP is never used.
type EmailSecurity string

const (
	// EmailSecurityTLS: TLS from the first byte (usually port 465).
	EmailSecurityTLS EmailSecurity = "tls"
	// EmailSecurityStartTLS: the connection is upgraded with STARTTLS
	// before logging in (usually port 587). A server that doesn't offer
	// STARTTLS is refused.
	EmailSecurityStartTLS EmailSecurity = "starttls"
)

// EmailPreset is a common email provider's server settings.
type EmailPreset struct {
	ID       string        `json:"id"`   // "gmail", "yahoo", ...; "other" for a server the user types
	Name     string        `json:"name"` // "Gmail"
	Host     string        `json:"host"` // empty for "other"
	Port     int           `json:"port"`
	Security EmailSecurity `json:"security"`
	// HelpURL explains how to make an app password with this provider;
	// open it in the system browser. Empty for "other".
	HelpURL string `json:"helpUrl"`
	// Note is one plain sentence shown under the picker, e.g. "Needs
	// 2-Step Verification turned on."; may be empty.
	Note string `json:"note"`
}

// AlertStatus is the alerts' state as one value.
type AlertStatus string

const (
	AlertStatusNoEmail AlertStatus = "no_email" // no email account saved yet
	AlertStatusOff     AlertStatus = "off"      // account saved, alerts turned off
	AlertStatusOn      AlertStatus = "on"       // sending
	AlertStatusFailing AlertStatus = "failing"  // on, but the last send failed (LastError)
)

// EmailAccount is the saved account, without the password.
type EmailAccount struct {
	PresetID string        `json:"presetId"`
	Host     string        `json:"host"`
	Port     int           `json:"port"`
	Security EmailSecurity `json:"security"`
	// Username logs in to the server and is the From address.
	Username string `json:"username"`
	// To is where alerts go; the same as Username unless the user changed it.
	To string `json:"to"`
	// HasPassword: an app password is saved. It is never returned.
	HasPassword bool `json:"hasPassword"`
}

// AlertsView is the Alerts settings screen.
type AlertsView struct {
	Status AlertStatus `json:"status"`
	// Email is null until an account is saved.
	Email *EmailAccount `json:"email"`
	// DigestTime is the daily digest's local time, "HH:MM" in 24 hours
	// (default "08:00").
	DigestTime string `json:"digestTime"`
	// LastSentAt is when the last alert or test went out (RFC 3339); empty
	// if none has.
	LastSentAt string `json:"lastSentAt"`
	// LastError is the last failed send in plain words, without the
	// password or any message content; empty once a send works again.
	LastError string `json:"lastError"`
	// NextDigestAt is when the next digest is due (RFC 3339).
	NextDigestAt string `json:"nextDigestAt"`
	// WaitingForDigest counts postings that will go in the next digest.
	WaitingForDigest int `json:"waitingForDigest"`
}

// EmailAccountInput saves the account. PresetID "other" uses Host, Port and
// Security as given; any other preset fills them in and ignores them. An
// empty AppPassword keeps the saved one; the first save needs one. An empty
// To means Username.
type EmailAccountInput struct {
	PresetID    string        `json:"presetId"`
	Host        string        `json:"host"`
	Port        int           `json:"port"`
	Security    EmailSecurity `json:"security"`
	Username    string        `json:"username"`
	To          string        `json:"to"`
	AppPassword string        `json:"appPassword"`
}

// Errors the Alerts screen shows next to the field they are about.
var (
	ErrEmailAddress  = errors.New("Enter a full email address, like name@example.com.")
	ErrEmailServer   = errors.New("Enter the mail server's name and a port from 1 to 65535.")
	ErrEmailPassword = errors.New("Enter the app password from your email account.")
	ErrEmailPreset   = errors.New("Pick an email provider, or Other to type the server.")
	ErrNoEmail       = errors.New("Save your email account first.")
	ErrDigestTime    = errors.New("Pick a time like 08:00.")
)

// emailPresets are the providers offered. Host, port and help links are
// checked against each provider's own documentation.
var emailPresets = []EmailPreset{
	{ID: "gmail", Name: "Gmail", Host: "smtp.gmail.com", Port: 587, Security: EmailSecurityStartTLS,
		HelpURL: "https://support.google.com/accounts/answer/185833", Note: "Needs 2-Step Verification turned on."},
	{ID: "yahoo", Name: "Yahoo Mail", Host: "smtp.mail.yahoo.com", Port: 465, Security: EmailSecurityTLS,
		HelpURL: "https://help.yahoo.com/kb/SLN15241.html"},
	{ID: "icloud", Name: "iCloud Mail", Host: "smtp.mail.me.com", Port: 587, Security: EmailSecurityStartTLS,
		HelpURL: "https://support.apple.com/en-us/102654", Note: "Log in with your full iCloud email address."},
	{ID: "other", Name: "Other", Port: 587, Security: EmailSecurityStartTLS},
}

// AlertService is the Alerts settings screen.
type AlertService struct {
	emit Emitter

	mu         sync.Mutex
	on         bool
	account    *EmailAccount
	digestTime string
	lastSent   string
	lastError  string
}

// NewAlertService returns the service; emit may be nil.
func NewAlertService(emit Emitter) *AlertService {
	if emit == nil {
		emit = func(string, any) {}
	}
	return &AlertService{emit: emit, digestTime: "08:00"}
}

// ListEmailPresets returns the email providers to pick from, "other" last.
func (s *AlertService) ListEmailPresets() []EmailPreset {
	return append([]EmailPreset(nil), emailPresets...)
}

// GetAlerts returns the screen's state.
func (s *AlertService) GetAlerts(ctx context.Context) (AlertsView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.viewLocked(), nil
}

// SaveEmail saves the email account. It does not send anything and does not
// turn alerts on.
func (s *AlertService) SaveEmail(ctx context.Context, in EmailAccountInput) (AlertsView, error) {
	acct, err := checkEmailInput(in)
	if err != nil {
		return AlertsView{}, err
	}
	s.mu.Lock()
	if in.AppPassword == "" && (s.account == nil || !s.account.HasPassword) {
		s.mu.Unlock()
		return AlertsView{}, ErrEmailPassword
	}
	acct.HasPassword = true
	s.account = &acct
	v := s.viewLocked()
	s.mu.Unlock()
	s.emit(EventAlerts, v)
	return v, nil
}

// RemoveEmail deletes the account and its password and turns alerts off.
func (s *AlertService) RemoveEmail(ctx context.Context) (AlertsView, error) {
	s.mu.Lock()
	s.account, s.on, s.lastError = nil, false, ""
	v := s.viewLocked()
	s.mu.Unlock()
	s.emit(EventAlerts, v)
	return v, nil
}

// SendTestEmail sends one short test message to the account's To address
// and returns the result in LastSentAt or LastError. It works whether
// alerts are on or off.
func (s *AlertService) SendTestEmail(ctx context.Context) (AlertsView, error) {
	s.mu.Lock()
	if s.account == nil {
		s.mu.Unlock()
		return AlertsView{}, ErrNoEmail
	}
	s.lastSent, s.lastError = nowFunc().UTC().Format("2006-01-02T15:04:05Z"), ""
	v := s.viewLocked()
	s.mu.Unlock()
	s.emit(EventAlerts, v)
	return v, nil
}

// SetAlertsOn turns alerts on or off. Turning them on needs a saved account;
// the screen confirms with the user first.
func (s *AlertService) SetAlertsOn(ctx context.Context, on bool) (AlertsView, error) {
	s.mu.Lock()
	if on && s.account == nil {
		s.mu.Unlock()
		return AlertsView{}, ErrNoEmail
	}
	s.on = on
	v := s.viewLocked()
	s.mu.Unlock()
	s.emit(EventAlerts, v)
	return v, nil
}

var digestTimeRe = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// SetDigestTime sets the daily digest's local time, "HH:MM" in 24 hours.
func (s *AlertService) SetDigestTime(ctx context.Context, hhmm string) (AlertsView, error) {
	if !digestTimeRe.MatchString(hhmm) {
		return AlertsView{}, ErrDigestTime
	}
	s.mu.Lock()
	s.digestTime = hhmm
	v := s.viewLocked()
	s.mu.Unlock()
	s.emit(EventAlerts, v)
	return v, nil
}

func (s *AlertService) viewLocked() AlertsView {
	v := AlertsView{DigestTime: s.digestTime, LastSentAt: s.lastSent, LastError: s.lastError,
		NextDigestAt: "2026-12-21T16:00:00Z", WaitingForDigest: 3}
	switch {
	case s.account == nil:
		v.Status = AlertStatusNoEmail
	case !s.on:
		v.Status = AlertStatusOff
	case s.lastError != "":
		v.Status = AlertStatusFailing
	default:
		v.Status = AlertStatusOn
	}
	if s.account != nil {
		a := *s.account
		v.Email = &a
	}
	return v
}

// checkEmailInput validates the input and fills in the preset's server.
func checkEmailInput(in EmailAccountInput) (EmailAccount, error) {
	var p *EmailPreset
	for i := range emailPresets {
		if emailPresets[i].ID == in.PresetID {
			p = &emailPresets[i]
		}
	}
	if p == nil {
		return EmailAccount{}, ErrEmailPreset
	}
	user, err := plainAddress(in.Username)
	if err != nil {
		return EmailAccount{}, err
	}
	to := user
	if strings.TrimSpace(in.To) != "" {
		if to, err = plainAddress(in.To); err != nil {
			return EmailAccount{}, err
		}
	}
	a := EmailAccount{PresetID: p.ID, Host: p.Host, Port: p.Port, Security: p.Security, Username: user, To: to}
	if p.ID == "other" {
		host := strings.TrimSpace(in.Host)
		if host == "" || strings.ContainsAny(host, " /:@") || in.Port < 1 || in.Port > 65535 {
			return EmailAccount{}, ErrEmailServer
		}
		if in.Security != EmailSecurityTLS && in.Security != EmailSecurityStartTLS {
			return EmailAccount{}, ErrEmailServer
		}
		a.Host, a.Port, a.Security = strings.ToLower(host), in.Port, in.Security
	}
	return a, nil
}

// plainAddress accepts a bare address (no display name, no line breaks).
func plainAddress(s string) (string, error) {
	s = strings.TrimSpace(s)
	addr, err := mail.ParseAddress(s)
	if err != nil || addr.Name != "" || addr.Address != s || strings.ContainsAny(s, "\r\n") {
		return "", ErrEmailAddress
	}
	return s, nil
}
