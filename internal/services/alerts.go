package services

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/dbtime"
	"github.com/DingVersion3/zelverra/internal/mailer"
	"github.com/DingVersion3/zelverra/internal/postings"
	"github.com/DingVersion3/zelverra/internal/secrets"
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
// Settings live in the alert_settings table, the app password in the
// credential store, and alerts_sent records every posting an alert went
// out for, so none is sent twice. RunAlerts sends the alerts in the
// background (alerts_send.go), and WakeAlerts tells it postings changed.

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
// empty AppPassword keeps the saved one while the host, port and Username
// stay the same; the first save, and a new host, port or Username, need one
// (ErrEmailPassword), and the old one is deleted. An empty To means Username.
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

// AlertPasswordName is the credential-store name of the email account's
// app password.
const AlertPasswordName = "alerts.email.app_password"

// maxAppPassword is the longest app password accepted.
const maxAppPassword = 256

// AlertService is the Alerts settings screen.
type AlertService struct {
	db    *sql.DB
	q     *store.Queries
	sec   secrets.Store
	emit  Emitter
	posts *postings.Store

	// Rescore, when set, brings every ghost score up to date. It runs
	// before instant alerts go out, so none goes out for a posting about
	// to be flagged.
	Rescore func(ctx context.Context) error

	mail mailSender
	now  func() time.Time
	loc  *time.Location

	// sendMu is held while anything is sent (a pass of RunAlerts or a
	// test email), so one send runs at a time; it is taken before mu.
	sendMu sync.Mutex
	// mu is held while the settings row is read and written back.
	mu sync.Mutex
	// wake asks RunAlerts for a pass; retry asks that pass to try failed
	// alerts again.
	wake  chan struct{}
	retry atomic.Bool
}

// mailSender sends a built message; *mailer.Client, or a fake in tests.
type mailSender interface {
	Send(ctx context.Context, a mailer.Account, msg []byte) error
}

// NewAlertService returns the service; emit may be nil.
func NewAlertService(conn *sql.DB, sec secrets.Store, emit Emitter) *AlertService {
	if emit == nil {
		emit = func(string, any) {}
	}
	return &AlertService{
		db: conn, q: store.New(conn), sec: sec, emit: emit, posts: postings.New(conn),
		mail: &mailer.Client{}, now: func() time.Time { return nowFunc() }, loc: time.Local,
		wake: make(chan struct{}, 1),
	}
}

// ListEmailPresets returns the email providers to pick from, "other" last.
func (s *AlertService) ListEmailPresets() []EmailPreset {
	return append([]EmailPreset(nil), emailPresets...)
}

// GetAlerts returns the screen's state.
func (s *AlertService) GetAlerts(ctx context.Context) (AlertsView, error) {
	st, err := s.load(ctx)
	if err != nil {
		return AlertsView{}, err
	}
	return s.view(ctx, st)
}

// SaveEmail saves the email account. It does not send anything and does not
// turn alerts on.
func (s *AlertService) SaveEmail(ctx context.Context, in EmailAccountInput) (AlertsView, error) {
	acct, err := checkEmailInput(in)
	if err != nil {
		return AlertsView{}, err
	}
	pw, err := cleanAppPassword(in.AppPassword, acct.PresetID)
	if err != nil {
		return AlertsView{}, err
	}
	s.mu.Lock()
	st, err := s.load(ctx)
	if err != nil {
		s.mu.Unlock()
		return AlertsView{}, err
	}
	// The saved password belongs to one login on one server, as a slot's
	// API key belongs to its address (UpdateSlot): moving the account to
	// another host, port or username needs it typed again, so it is never
	// sent anywhere it wasn't saved for.
	moved := st.Host != acct.Host || st.Port != int64(acct.Port) || st.Username != acct.Username
	if pw == "" && (st.HasPassword == 0 || moved) {
		s.mu.Unlock()
		return AlertsView{}, ErrEmailPassword
	}
	if moved && st.HasPassword == 1 {
		// The old password goes first, so it can't outlive its account
		// even if saving the new one fails.
		if err := s.sec.Delete(ctx, AlertPasswordName); err != nil && !errors.Is(err, secrets.ErrNotFound) {
			s.mu.Unlock()
			return AlertsView{}, errors.New("couldn't remove the old app password from your system's credential store")
		}
		st.HasPassword = 0
		if err := s.save(ctx, st); err != nil {
			s.mu.Unlock()
			return AlertsView{}, err
		}
	}
	if pw != "" {
		if err := s.sec.Set(ctx, AlertPasswordName, pw); err != nil {
			s.mu.Unlock()
			return AlertsView{}, errors.New("couldn't save the app password in your system's credential store")
		}
	}
	changed := pw != "" || st.Host != acct.Host || st.Port != int64(acct.Port) || st.Username != acct.Username || st.ToAddress != acct.To
	st.PresetID, st.Host, st.Port, st.Security = acct.PresetID, acct.Host, int64(acct.Port), string(acct.Security)
	st.Username, st.ToAddress, st.HasPassword = acct.Username, acct.To, 1
	err = s.save(ctx, st)
	s.mu.Unlock()
	if err != nil {
		return AlertsView{}, err
	}
	if changed {
		// Failed alerts may go through with the new settings.
		s.retryAlerts()
	}
	return s.changed(ctx, st)
}

// RemoveEmail deletes the account and its password and turns alerts off.
func (s *AlertService) RemoveEmail(ctx context.Context) (AlertsView, error) {
	s.mu.Lock()
	st, err := s.load(ctx)
	if err != nil {
		s.mu.Unlock()
		return AlertsView{}, err
	}
	if err := s.sec.Delete(ctx, AlertPasswordName); err != nil && !errors.Is(err, secrets.ErrNotFound) {
		s.mu.Unlock()
		return AlertsView{}, errors.New("couldn't remove the app password from your system's credential store")
	}
	st = store.AlertSetting{ID: 1, DigestTime: st.DigestTime}
	err = s.save(ctx, st)
	s.mu.Unlock()
	if err != nil {
		return AlertsView{}, err
	}
	return s.changed(ctx, st)
}

// SendTestEmail sends one short test message to the account's To address
// and returns the result in LastSentAt or LastError. It works whether
// alerts are on or off.
func (s *AlertService) SendTestEmail(ctx context.Context) (AlertsView, error) {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	st, err := s.load(ctx)
	if err != nil {
		return AlertsView{}, err
	}
	if !hasAccount(st) {
		return AlertsView{}, ErrNoEmail
	}
	sendErr := s.send(ctx, false, testMessage())
	if errors.Is(sendErr, errAlertsStopped) {
		// Removed while the password was being read.
		return AlertsView{}, ErrNoEmail
	}
	st, err = s.recordSend(context.WithoutCancel(ctx), sendErr)
	if err != nil {
		return AlertsView{}, err
	}
	if sendErr == nil {
		s.retryAlerts()
	}
	return s.changed(ctx, st)
}

// SetAlertsOn turns alerts on or off. Turning them on needs a saved account;
// the screen confirms with the user first.
func (s *AlertService) SetAlertsOn(ctx context.Context, on bool) (AlertsView, error) {
	s.mu.Lock()
	st, err := s.load(ctx)
	if err != nil {
		s.mu.Unlock()
		return AlertsView{}, err
	}
	if on && !hasAccount(st) {
		s.mu.Unlock()
		return AlertsView{}, ErrNoEmail
	}
	switch {
	case on && st.Enabled == 0:
		// Nothing found before now is sent, and the first digest is the
		// next one due after now.
		now := s.now()
		st.Enabled = 1
		st.OnSince = dbtime.Null(now)
		st.DigestSince = dbtime.Null(now)
		st.DigestSlot = dbtime.Null(digestSlot(now, st.DigestTime, s.loc))
		st.DigestFailed = 0
	case !on:
		st.Enabled = 0
	}
	err = s.save(ctx, st)
	s.mu.Unlock()
	if err != nil {
		return AlertsView{}, err
	}
	if on {
		s.retryAlerts()
	}
	return s.changed(ctx, st)
}

var digestTimeRe = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

// SetDigestTime sets the daily digest's local time, "HH:MM" in 24 hours.
func (s *AlertService) SetDigestTime(ctx context.Context, hhmm string) (AlertsView, error) {
	if !digestTimeRe.MatchString(hhmm) {
		return AlertsView{}, ErrDigestTime
	}
	s.mu.Lock()
	st, err := s.load(ctx)
	if err == nil {
		st.DigestTime = hhmm
		err = s.save(ctx, st)
	}
	s.mu.Unlock()
	if err != nil {
		return AlertsView{}, err
	}
	WakeAlerts(s)
	return s.changed(ctx, st)
}

// changed returns the view of st and sends it to the screen.
func (s *AlertService) changed(ctx context.Context, st store.AlertSetting) (AlertsView, error) {
	v, err := s.view(ctx, st)
	if err != nil {
		return AlertsView{}, err
	}
	s.emit(EventAlerts, v)
	return v, nil
}

// load reads the settings row, or the defaults before the first save.
func (s *AlertService) load(ctx context.Context) (store.AlertSetting, error) {
	st, err := s.q.GetAlertSettings(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return store.AlertSetting{ID: 1, DigestTime: "08:00"}, nil
	}
	if err != nil {
		return store.AlertSetting{}, fmt.Errorf("read email alert settings: %w", err)
	}
	return st, nil
}

// save writes the settings row.
func (s *AlertService) save(ctx context.Context, st store.AlertSetting) error {
	if err := s.q.SaveAlertSettings(ctx, store.SaveAlertSettingsParams{
		Enabled: st.Enabled, PresetID: st.PresetID, Host: st.Host, Port: st.Port, Security: st.Security,
		Username: st.Username, ToAddress: st.ToAddress, HasPassword: st.HasPassword, DigestTime: st.DigestTime,
		OnSince: st.OnSince, LastSentAt: st.LastSentAt, LastError: st.LastError, DigestSince: st.DigestSince,
		DigestSlot: st.DigestSlot, DigestFailed: st.DigestFailed,
	}); err != nil {
		return fmt.Errorf("save email alert settings: %w", err)
	}
	return nil
}

// update changes the settings row under mu with fn and returns it.
func (s *AlertService) update(ctx context.Context, fn func(st *store.AlertSetting)) (store.AlertSetting, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load(ctx)
	if err != nil {
		return st, err
	}
	fn(&st)
	return st, s.save(ctx, st)
}

func hasAccount(st store.AlertSetting) bool { return st.PresetID != "" }

func (s *AlertService) view(ctx context.Context, st store.AlertSetting) (AlertsView, error) {
	now := s.now()
	v := AlertsView{DigestTime: st.DigestTime, LastError: st.LastError,
		NextDigestAt: nextDigestAt(st, now, s.loc).UTC().Format(time.RFC3339)}
	if st.LastSentAt.Valid {
		v.LastSentAt = rfc3339(st.LastSentAt.String)
	}
	switch {
	case !hasAccount(st):
		v.Status = AlertStatusNoEmail
	case st.Enabled == 0:
		v.Status = AlertStatusOff
	case st.LastError != "":
		v.Status = AlertStatusFailing
	default:
		v.Status = AlertStatusOn
	}
	if hasAccount(st) {
		v.Email = &EmailAccount{PresetID: st.PresetID, Host: st.Host, Port: int(st.Port), Security: EmailSecurity(st.Security),
			Username: st.Username, To: st.ToAddress, HasPassword: st.HasPassword == 1}
	}
	if hasAccount(st) && st.Enabled == 1 {
		n, err := s.q.CountDigestPostings(ctx, digestSince(st))
		if err != nil {
			return AlertsView{}, fmt.Errorf("count postings waiting for the digest: %w", err)
		}
		v.WaitingForDigest = int(n)
	}
	return v, nil
}

// cleanAppPassword trims the password; Gmail's are shown in groups of
// four with spaces, which are not part of it. A password with a line
// break or a NUL, or over maxAppPassword bytes, is refused.
func cleanAppPassword(pw, preset string) (string, error) {
	pw = strings.TrimSpace(pw)
	if preset == "gmail" {
		pw = strings.ReplaceAll(pw, " ", "")
	}
	if len(pw) > maxAppPassword || strings.ContainsAny(pw, "\r\n\x00") {
		return "", ErrEmailPassword
	}
	return pw, nil
}

// mailHostRe is a host name or IPv4 address: letters, digits, hyphens
// and dots.
var mailHostRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*$`)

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
		if !plainMailHost(host) || in.Port < 1 || in.Port > 65535 {
			return EmailAccount{}, ErrEmailServer
		}
		if in.Security != EmailSecurityTLS && in.Security != EmailSecurityStartTLS {
			return EmailAccount{}, ErrEmailServer
		}
		a.Host, a.Port, a.Security = strings.ToLower(host), in.Port, in.Security
	}
	return a, nil
}

// plainMailHost reports whether host is a plain host name (labels of 1 to
// 63 letters, digits and inner hyphens, 253 bytes at most) or an IPv4
// address. A name that ends in a number must be a whole IPv4 address, so
// "999.1.1.1" or "1.2.3" is refused rather than looked up as a name.
func plainMailHost(host string) bool {
	if len(host) > 253 || !mailHostRe.MatchString(host) {
		return false
	}
	labels := strings.Split(host, ".")
	for _, l := range labels {
		if len(l) > 63 {
			return false
		}
	}
	last := labels[len(labels)-1]
	if strings.Trim(last, "0123456789") != "" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Is4() && ip.String() == host
}

// plainAddress accepts a bare address (no display name, no spaces, line
// breaks or control characters): the same addresses the mailer sends to.
func plainAddress(s string) (string, error) {
	s = strings.TrimSpace(s)
	if !mailer.ValidAddress(s) {
		return "", ErrEmailAddress
	}
	return s, nil
}
