package services

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/dbtime"
	"github.com/DingVersion3/zelverra/internal/extract"
	"github.com/DingVersion3/zelverra/internal/mailer"
	"github.com/DingVersion3/zelverra/internal/mailer/mailtest"
	"github.com/DingVersion3/zelverra/internal/sources"
)

// Every person, company and password here is made up.

// acceptAllMail accepts every message without sending it.
type acceptAllMail struct{}

func (acceptAllMail) Send(context.Context, mailer.Account, []byte) error { return nil }

const (
	alertUser     = "pat.example@example.com"
	alertPassword = "made-up-" + "app-password"
)

// alertsEnv is the review env with alerts sending to a test mail server,
// on a clock the test moves.
type alertsEnv struct {
	*reviewEnv
	alerts    *AlertService
	companies *CompanyService
	srv       *mailtest.Server
	loc       *time.Location

	mu     sync.Mutex
	clock  time.Time
	events []AlertsView
}

func newAlertsEnv(t *testing.T, mode mailtest.Mode) *alertsEnv {
	t.Helper()
	ctx := context.Background()
	e := &alertsEnv{reviewEnv: newReviewEnv(t), loc: time.FixedZone("Made-up Time", -5*3600)}
	e.companies = NewCompanyService(e.conn, e.postings.store)
	e.srv = mailtest.Start(t, mode, alertUser, alertPassword)
	// Postings are found at the clock's time (see found).
	e.clock = time.Date(2026, 12, 20, 6, 0, 0, 0, e.loc)
	e.alerts = NewAlertService(e.conn, e.sec, func(name string, data any) {
		if name == EventAlerts {
			e.mu.Lock()
			e.events = append(e.events, data.(AlertsView))
			e.mu.Unlock()
		}
	})
	e.alerts.mail = &mailer.Client{RootCAs: e.srv.Pool, Timeout: 5 * time.Second}
	e.alerts.now = e.now
	e.alerts.loc = e.loc
	sec := EmailSecurityStartTLS
	if mode == mailtest.ImplicitTLS {
		sec = EmailSecurityTLS
	}
	if _, err := e.alerts.SaveEmail(ctx, EmailAccountInput{PresetID: "other", Host: e.srv.Host, Port: e.srv.Port, Security: sec,
		Username: alertUser, To: "pat.alerts@example.com", AppPassword: alertPassword}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.companies.AddCompany(ctx, CompanyInput{Name: "Acme Robotics", List: CompanyListTier1}); err != nil {
		t.Fatal(err)
	}
	for _, sk := range []string{"Go", "SQL", "Docker"} {
		if _, err := e.rules.AddRule(ctx, RuleInput{Kind: RuleSkill, Value: sk}); err != nil {
			t.Fatal(err)
		}
	}
	return e
}

func (e *alertsEnv) now() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.clock
}

func (e *alertsEnv) setClock(t time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.clock = t
}

func (e *alertsEnv) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := e.conn.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func (e *alertsEnv) on(t *testing.T) {
	t.Helper()
	if v, err := e.alerts.SetAlertsOn(context.Background(), true); err != nil || v.Status != AlertStatusOn {
		t.Fatalf("turn on = %+v, %v", v, err)
	}
}

func (e *alertsEnv) pass(t *testing.T, start bool) {
	t.Helper()
	if err := e.alerts.pass(context.Background(), start); err != nil {
		t.Fatal(err)
	}
}

func (e *alertsEnv) view(t *testing.T) AlertsView {
	t.Helper()
	v, err := e.alerts.GetAlerts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// found stores a posting as found at the test clock's time.
func (e *alertsEnv) found(t *testing.T, p sources.Posting) int64 {
	t.Helper()
	id := e.post(t, p)
	e.exec(t, `UPDATE postings SET first_seen_at = ? WHERE id = ?`, dbtime.Format(e.now()), id)
	return id
}

// job stores a posting and reads facts for it with this stack.
func (e *alertsEnv) job(t *testing.T, key, company, title string, stack ...string) int64 {
	t.Helper()
	id := e.found(t, onsite(key, company, title))
	e.read(t, id, extract.Facts{Stack: stack})
	return id
}

// passLoop runs RunAlerts briefly: it starts, makes its start pass, and
// stops when ctx ends.
func (e *alertsEnv) passLoop(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		RunAlerts(ctx, e.alerts)
		close(done)
	}()
	time.Sleep(200 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("RunAlerts did not stop")
	}
}

// sentMail is a received message, read back.
type sentMail struct {
	To, Subject, Body string
	Header            mail.Header
}

func (e *alertsEnv) mails(t *testing.T) []sentMail {
	t.Helper()
	var out []sentMail
	for _, m := range e.srv.Messages() {
		msg, err := mail.ReadMessage(strings.NewReader(m.Data))
		if err != nil {
			t.Fatalf("read message: %v", err)
		}
		subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(quotedprintable.NewReader(msg.Body))
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, sentMail{To: m.To, Subject: subject, Body: strings.ReplaceAll(string(body), "\r\n", "\n"), Header: msg.Header})
	}
	return out
}

func subjects(ms []sentMail) []string {
	var out []string
	for _, m := range ms {
		out = append(out, m.Subject)
	}
	return out
}

// hhmm is t's time in loc as "HH:MM".
func hhmm(t time.Time, loc *time.Location) string { return t.In(loc).Format("15:04") }

func TestAlertsTestEmail(t *testing.T) {
	for _, mode := range []mailtest.Mode{mailtest.StartTLS, mailtest.ImplicitTLS} {
		e := newAlertsEnv(t, mode)
		v, err := e.alerts.SendTestEmail(context.Background())
		if err != nil || v.LastError != "" || v.LastSentAt == "" || v.Status != AlertStatusOff {
			t.Fatalf("mode %d: test = %+v, %v", mode, v, err)
		}
		ms := e.mails(t)
		if len(ms) != 1 || ms[0].To != "pat.alerts@example.com" || ms[0].Subject != "Zelverra test email" ||
			!strings.Contains(ms[0].Body, "This is a test email") {
			t.Fatalf("mode %d: mail = %+v", mode, ms)
		}
		if ms[0].Header.Get("From") != "<"+alertUser+">" || ms[0].Header.Get("Message-Id") == "" || ms[0].Header.Get("Date") == "" {
			t.Errorf("mode %d: headers = %v", mode, ms[0].Header)
		}
	}
}

func TestAlertsWrongPasswordNeverShown(t *testing.T) {
	ctx := context.Background()
	var logs bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(old) })

	e := newAlertsEnv(t, mailtest.StartTLS)
	wrong := "made-up-" + "wrong-password"
	if _, err := e.alerts.SaveEmail(ctx, EmailAccountInput{PresetID: "other", Host: e.srv.Host, Port: e.srv.Port,
		Security: EmailSecurityStartTLS, Username: alertUser, AppPassword: wrong}); err != nil {
		t.Fatal(err)
	}
	e.on(t)
	v, err := e.alerts.SendTestEmail(ctx)
	if err != nil || v.LastError != "The mail server refused the app password." || v.Status != AlertStatusFailing {
		t.Fatalf("wrong password = %+v, %v", v, err)
	}
	// Failing instant alerts, through the background loop, show nothing
	// of the password either.
	e.job(t, "t:1", "Acme Robotics", "Backend Engineer", "Go", "SQL")
	e.passLoop(t)
	if n := len(e.srv.Messages()); n != 0 {
		t.Fatalf("%d messages with a wrong password", n)
	}
	if e.srv.Logins() < 2 {
		t.Fatalf("the start pass did not try the server: %d logins", e.srv.Logins())
	}

	// A good password clears the error.
	if _, err := e.alerts.SaveEmail(ctx, EmailAccountInput{PresetID: "other", Host: e.srv.Host, Port: e.srv.Port,
		Security: EmailSecurityStartTLS, Username: alertUser, AppPassword: alertPassword}); err != nil {
		t.Fatal(err)
	}
	if v, err = e.alerts.SendTestEmail(ctx); err != nil || v.LastError != "" || v.Status != AlertStatusOn {
		t.Fatalf("right password = %+v, %v", v, err)
	}

	e.mu.Lock()
	all, _ := json.Marshal(e.events)
	e.mu.Unlock()
	vj, _ := json.Marshal(e.view(t))
	for _, pw := range []string{wrong, alertPassword} {
		for name, text := range map[string]string{"events": string(all), "view": string(vj), "logs": logs.String()} {
			if strings.Contains(text, pw) {
				t.Errorf("a password is in the %s", name)
			}
		}
	}
	var row string
	if err := e.conn.QueryRow(`SELECT preset_id || host || security || username || to_address || last_error FROM alert_settings`).Scan(&row); err != nil || strings.Contains(row, alertPassword) {
		t.Errorf("the password is in the database, or %v", err)
	}
	if e.sec.m[AlertPasswordName] != alertPassword {
		t.Error("the password is not in the credential store")
	}
}

func TestAlertsRefuseServerWithoutStartTLS(t *testing.T) {
	e := newAlertsEnv(t, mailtest.NoStartTLS)
	v, err := e.alerts.SendTestEmail(context.Background())
	if err != nil || !strings.Contains(v.LastError, "doesn't offer an encrypted connection") {
		t.Fatalf("test = %+v, %v", v, err)
	}
	if e.srv.Logins() != 0 || len(e.srv.Messages()) != 0 {
		t.Fatal("logged in or sent without encryption")
	}
}

func TestAlertsInstantRule(t *testing.T) {
	ctx := context.Background()
	e := newAlertsEnv(t, mailtest.StartTLS)

	// Found before alerts went on: never sent.
	e.job(t, "t:0", "Acme Robotics", "Early Engineer", "Go")
	e.pass(t, false)
	e.setClock(e.now().Add(time.Minute))
	e.on(t)

	good := e.job(t, "t:1", "Acme Robotics", "Backend Engineer", "Go", "SQL", "Docker")
	oneMissing := e.job(t, "t:2", "Acme Robotics", "Platform Engineer", "Go", "SQL", "Kubernetes")
	e.job(t, "t:3", "Acme Robotics", "Data Engineer", "Go", "Kafka", "Spark") // two missing
	e.job(t, "t:4", "Other Robotics", "Backend Engineer II", "Go", "SQL")     // not Tier 1
	e.job(t, "t:5", "Acme Robotics", "Senior Clerk", "Go")                    // filtered out below
	needsCall := e.found(t, onsite("t:6", "Acme Robotics", "Site Engineer"))  // waits in review
	e.read(t, needsCall, extract.Facts{Stack: []string{"Go"}, Ambiguities: []extract.Ambiguity{amb("work_modes", "flexible location")}})
	ghosted := e.job(t, "t:7", "Acme Robotics", "Ghost Engineer", "Go")
	closed := e.job(t, "t:8", "Acme Robotics", "Closed Engineer", "Go")
	e.found(t, onsite("t:9", "Acme Robotics", "Unread Engineer")) // facts not read yet
	if _, err := e.rules.AddRule(ctx, RuleInput{Kind: RuleTitleExclude, Value: "Clerk"}); err != nil {
		t.Fatal(err)
	}
	e.exec(t, `UPDATE postings SET ghost_flagged_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, ghosted)
	e.exec(t, `UPDATE postings SET closed_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, closed)
	if s := e.summaryOf(t, needsCall).Status; s != StatusNeedsYourCall {
		t.Fatalf("needs-call posting is %s", s)
	}

	e.pass(t, false)
	ms := e.mails(t)
	got := subjects(ms)
	want := []string{"Job match: Backend Engineer at Acme Robotics", "Job match: Platform Engineer at Acme Robotics"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("instant alerts = %q, want %q", got, want)
	}
	if b := ms[0].Body; !strings.Contains(b, "Acme Robotics is on your Tier 1 list") || !strings.Contains(b, "You have all 3 skills it lists") ||
		!strings.Contains(b, "Link: https://example.com/t:1") || !strings.Contains(b, "Where: Springfield, IL \u00b7 On-site") {
		t.Errorf("instant body = %s", b)
	}
	if b := ms[1].Body; !strings.Contains(b, "You have 2 of the 3 skills it lists; the one missing is Kubernetes.") {
		t.Errorf("one-missing body = %s", b)
	}

	// No double sends: another pass leaves them out.
	e.pass(t, false)
	if n := len(e.srv.Messages()); n != 2 {
		t.Fatalf("%d messages after a second pass", n)
	}
	rows, err := e.conn.Query(`SELECT posting_id, kind, state FROM alerts_sent ORDER BY posting_id`)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for rows.Next() {
		var id int64
		var k, s string
		if err := rows.Scan(&id, &k, &s); err != nil {
			t.Fatal(err)
		}
		if id != good && id != oneMissing {
			t.Errorf("posting %d recorded", id)
		}
		kinds = append(kinds, k+"/"+s)
	}
	rows.Close()
	if strings.Join(kinds, ",") != "instant/sent,instant/sent" {
		t.Errorf("records = %v", kinds)
	}

	// Answering the review question makes the posting qualify.
	if _, err := e.answerFine(ctx, needsCall); err != nil {
		t.Fatal(err)
	}
	e.pass(t, false)
	if got := subjects(e.mails(t)); len(got) != 3 || got[2] != "Job match: Site Engineer at Acme Robotics" {
		t.Errorf("after answering = %q", got)
	}

	// Alerts off: nothing is sent.
	if _, err := e.alerts.SetAlertsOn(ctx, false); err != nil {
		t.Fatal(err)
	}
	e.job(t, "t:10", "Acme Robotics", "Off Engineer", "Go")
	e.pass(t, true)
	if n := len(e.srv.Messages()); n != 3 {
		t.Errorf("%d messages with alerts off", n)
	}
}

// answerFine answers the posting's review question as fine.
func (e *alertsEnv) answerFine(ctx context.Context, id int64) (any, error) {
	qs, err := e.review.ListQuestions(ctx)
	if err != nil {
		return nil, err
	}
	for _, q := range qs {
		for _, p := range q.Postings {
			if p.ID == id {
				return e.review.AnswerQuestion(ctx, q.Key, AnswerFine)
			}
		}
	}
	return nil, errors.New("no question for the posting")
}

func TestAlertsNoSkillsNotNearPerfect(t *testing.T) {
	ctx := context.Background()
	e := newAlertsEnv(t, mailtest.StartTLS)
	v, err := e.rules.GetRules(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range v.Rules {
		if r.Kind == RuleSkill {
			if _, err := e.rules.DeleteRule(ctx, r.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	e.on(t)
	e.job(t, "t:1", "Acme Robotics", "Backend Engineer", "Go")
	e.pass(t, false)
	if n := len(e.srv.Messages()); n != 0 {
		t.Errorf("%d instant alerts with no skills saved", n)
	}
}

func TestAlertsInstantWaitsForGhostScores(t *testing.T) {
	e := newAlertsEnv(t, mailtest.StartTLS)
	e.on(t)
	id := e.job(t, "t:1", "Acme Robotics", "Backend Engineer", "Go")
	e.alerts.Rescore = func(context.Context) error {
		e.exec(t, `UPDATE postings SET ghost_flagged_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, id)
		return nil
	}
	e.pass(t, false)
	if n := len(e.srv.Messages()); n != 0 {
		t.Fatalf("%d alerts for a posting flagged by the rescore", n)
	}
	e.alerts.Rescore = func(context.Context) error { return errors.New("made-up failure") }
	e.exec(t, `UPDATE postings SET ghost_flagged_at = NULL WHERE id = ?`, id)
	if err := e.alerts.pass(context.Background(), false); err == nil {
		t.Fatal("a failed rescore was not reported")
	}
	if n := len(e.srv.Messages()); n != 0 {
		t.Fatal("sent without fresh ghost scores")
	}
}

func TestAlertsHeaderInjectionInTitle(t *testing.T) {
	e := newAlertsEnv(t, mailtest.StartTLS)
	e.on(t)
	id := e.job(t, "t:1", "Acme Robotics", "Backend Engineer", "Go")
	e.exec(t, `UPDATE postings SET title = ?, url = ? WHERE id = ?`,
		"Engineer\r\nBcc: victim@example.com\r\n\r\nFake body", "javascript:alert(1)", id)
	e.pass(t, false)
	ms := e.mails(t)
	if len(ms) != 1 {
		t.Fatalf("%d mails", len(ms))
	}
	if ms[0].Header.Get("Bcc") != "" || ms[0].Subject != "Job match: Engineer Bcc: victim@example.com Fake body at Acme Robotics" {
		t.Errorf("injected: subject %q, headers %v", ms[0].Subject, ms[0].Header)
	}
	if strings.Contains(ms[0].Body, "javascript:") || strings.Contains(ms[0].Body, "Link:") {
		t.Errorf("unsafe link in body: %s", ms[0].Body)
	}
	if strings.Contains(ms[0].Body, "\nBcc:") {
		t.Errorf("title broke a line: %s", ms[0].Body)
	}
}

// At most maxInstantPerHour instant alerts an hour; the rest are held for
// the digest, never sent on their own later.
func TestAlertsInstantCap(t *testing.T) {
	ctx := context.Background()
	e := newAlertsEnv(t, mailtest.StartTLS)
	t0 := e.now()
	digestAt := t0.Add(5 * time.Hour)
	if _, err := e.alerts.SetDigestTime(ctx, hhmm(digestAt, e.loc)); err != nil {
		t.Fatal(err)
	}
	e.on(t)
	for i := range maxInstantPerHour + 2 {
		e.job(t, fmt.Sprintf("t:%d", i), "Acme Robotics", fmt.Sprintf("Backend Engineer %d", i), "Go", "SQL")
	}
	e.pass(t, false)
	if n := len(e.mails(t)); n != maxInstantPerHour {
		t.Fatalf("%d instant alerts, want %d", n, maxInstantPerHour)
	}
	if v := e.view(t); v.WaitingForDigest != 2 {
		t.Fatalf("waiting = %d, want the 2 held", v.WaitingForDigest)
	}

	// An hour on there is room again: a new match goes at once, but the
	// held ones stay for the digest.
	e.setClock(t0.Add(61 * time.Minute))
	e.job(t, "t:new", "Acme Robotics", "Platform Engineer", "Go", "SQL")
	e.pass(t, false)
	got := subjects(e.mails(t))
	if len(got) != maxInstantPerHour+1 || !strings.Contains(got[len(got)-1], "Platform Engineer") {
		t.Fatalf("after an hour = %q", got)
	}

	e.setClock(digestAt.Add(time.Minute))
	e.pass(t, false)
	ms := e.mails(t)
	last := ms[len(ms)-1]
	if len(ms) != maxInstantPerHour+2 || last.Subject != "Zelverra daily digest: 2 new jobs" ||
		!strings.Contains(last.Body, "Backend Engineer 5") || !strings.Contains(last.Body, "Backend Engineer 6") {
		t.Fatalf("digest = %q\n%s", subjects(ms), last.Body)
	}
	if v := e.view(t); v.WaitingForDigest != 0 {
		t.Errorf("waiting after the digest = %d", v.WaitingForDigest)
	}
}

func TestAlertsDigest(t *testing.T) {
	ctx := context.Background()
	e := newAlertsEnv(t, mailtest.StartTLS)
	t0 := e.now()
	digestAt := t0.Add(30 * time.Minute)
	if _, err := e.alerts.SetDigestTime(ctx, hhmm(digestAt, e.loc)); err != nil {
		t.Fatal(err)
	}
	e.on(t)
	if v := e.view(t); v.NextDigestAt != digestAt.UTC().Format(time.RFC3339) || v.WaitingForDigest != 0 {
		t.Fatalf("view = %+v, want next %s", v, digestAt.UTC().Format(time.RFC3339))
	}

	// Nothing new: no digest, and the day's digest is done.
	e.setClock(digestAt.Add(time.Minute))
	e.pass(t, false)
	if n := len(e.srv.Messages()); n != 0 {
		t.Fatalf("%d mails for an empty digest", n)
	}
	tomorrow := digestAt.Add(24 * time.Hour)
	if v := e.view(t); v.NextDigestAt != tomorrow.UTC().Format(time.RFC3339) {
		t.Fatalf("next after an empty digest = %s", v.NextDigestAt)
	}

	e.job(t, "t:1", "Acme Robotics", "Backend Engineer", "Go", "SQL")         // instant
	e.job(t, "t:2", "Other Robotics", "Support Engineer", "Go", "Rust", "C")  // two missing
	e.job(t, "t:3", "Acme Robotics", "Data Engineer", "Go", "Kafka", "Spark") // Tier 1, two missing
	e.found(t, onsite("t:4", "Other Robotics", "Field Engineer"))             // facts not read
	e.found(t, onsite("t:5", "Acme Robotics", "Senior Clerk"))
	if _, err := e.rules.AddRule(ctx, RuleInput{Kind: RuleTitleExclude, Value: "Clerk"}); err != nil {
		t.Fatal(err)
	}
	// The instant alert goes now; the rest wait for the digest.
	e.pass(t, false)
	if got := subjects(e.mails(t)); len(got) != 1 || !strings.Contains(got[0], "Backend Engineer") {
		t.Fatalf("before the digest = %q", got)
	}
	if v := e.view(t); v.WaitingForDigest != 3 {
		t.Fatalf("waiting = %d, want 3", v.WaitingForDigest)
	}

	// A minute before the time: not yet.
	e.setClock(tomorrow.Add(-time.Minute))
	e.pass(t, false)
	if n := len(e.srv.Messages()); n != 1 {
		t.Fatalf("digest went early: %d mails", n)
	}
	e.setClock(tomorrow.Add(time.Minute))
	e.pass(t, false)
	ms := e.mails(t)
	if len(ms) != 2 || ms[1].Subject != "Zelverra daily digest: 3 new jobs" {
		t.Fatalf("digest = %q", subjects(ms))
	}
	body := ms[1].Body
	// Best first: Tier 1, then fewer skills missing, then unknown.
	i1, i2, i3 := strings.Index(body, "1. Data Engineer"), strings.Index(body, "2. Support Engineer"), strings.Index(body, "3. Field Engineer")
	if i1 < 0 || i2 < i1 || i3 < i2 || strings.Contains(body, "Backend Engineer") || strings.Contains(body, "Clerk") {
		t.Errorf("digest body = %s", body)
	}
	if v := e.view(t); v.WaitingForDigest != 0 || v.LastError != "" || v.NextDigestAt != tomorrow.Add(24*time.Hour).UTC().Format(time.RFC3339) {
		t.Errorf("after the digest = %+v", v)
	}

	// One a day: a new posting the same day waits for tomorrow.
	e.job(t, "t:6", "Other Robotics", "Night Engineer", "Go", "Rust", "C")
	e.setClock(tomorrow.Add(2 * time.Hour))
	e.pass(t, false)
	if n := len(e.srv.Messages()); n != 2 {
		t.Fatalf("a second digest the same day: %d mails", n)
	}
	e.setClock(tomorrow.Add(24*time.Hour + time.Minute))
	e.pass(t, false)
	if got := subjects(e.mails(t)); len(got) != 3 || got[2] != "Zelverra daily digest: 1 new job" {
		t.Fatalf("next day = %q", got)
	}
}

func TestAlertsMissedDigestOnStart(t *testing.T) {
	ctx := context.Background()
	e := newAlertsEnv(t, mailtest.StartTLS)
	t0 := e.now()
	if _, err := e.alerts.SetDigestTime(ctx, hhmm(t0.Add(10*time.Minute), e.loc)); err != nil {
		t.Fatal(err)
	}
	e.on(t)
	e.job(t, "t:1", "Other Robotics", "Support Engineer", "Go")
	// Zelverra was closed at the digest time and starts two hours later.
	e.setClock(t0.Add(2 * time.Hour))
	e.passLoop(t)
	if got := subjects(e.mails(t)); len(got) != 1 || got[0] != "Zelverra daily digest: 1 new job" {
		t.Fatalf("on start = %q", got)
	}
	// Started again the same day: nothing more.
	e.job(t, "t:2", "Other Robotics", "Field Engineer", "Go")
	e.passLoop(t)
	if n := len(e.srv.Messages()); n != 1 {
		t.Fatalf("%d mails after a second start", n)
	}
}

func TestAlertsFailedSendsRetried(t *testing.T) {
	ctx := context.Background()
	e := newAlertsEnv(t, mailtest.StartTLS)
	t0 := e.now()
	if _, err := e.alerts.SetDigestTime(ctx, hhmm(t0.Add(30*time.Minute), e.loc)); err != nil {
		t.Fatal(err)
	}
	e.on(t)
	e.srv.SetFailMail(true)
	e.job(t, "t:1", "Acme Robotics", "Backend Engineer", "Go")
	e.pass(t, false)
	v := e.view(t)
	if v.Status != AlertStatusFailing || v.LastError != "The mail server refused to send the message." {
		t.Fatalf("after a failed send = %+v", v)
	}
	mailsTried := func() int {
		n := 0
		for _, c := range e.srv.Commands() {
			if strings.HasPrefix(c, "MAIL") {
				n++
			}
		}
		return n
	}
	// While failing, a new match waits without trying the server.
	e.job(t, "t:2", "Acme Robotics", "Platform Engineer", "Go")
	e.pass(t, false)
	if n := mailsTried(); n != 1 {
		t.Fatalf("tried the server %d times while failing", n)
	}
	var pending int
	if err := e.conn.QueryRow(`SELECT count(*) FROM alerts_sent WHERE state = 'pending'`).Scan(&pending); err != nil || pending != 2 {
		t.Fatalf("pending = %d, %v", pending, err)
	}
	e.job(t, "t:3", "Other Robotics", "Support Engineer", "Go")

	// At the digest time the pending alerts and the digest are tried, and
	// fail; the digest is tried again at the next start.
	e.setClock(t0.Add(31 * time.Minute))
	e.pass(t, false)
	if v := e.view(t); v.Status != AlertStatusFailing || len(e.srv.Messages()) != 0 || mailsTried() != 3 {
		t.Fatalf("digest while failing = %+v, %d tries", v, mailsTried())
	}
	e.srv.SetFailMail(false)
	e.setClock(t0.Add(time.Hour))
	e.pass(t, false) // not a start, no digest due: nothing is tried
	if n := len(e.srv.Messages()); n != 0 {
		t.Fatalf("%d sent before the retry", n)
	}
	e.pass(t, true)
	got := subjects(e.mails(t))
	want := []string{"Job match: Backend Engineer at Acme Robotics", "Job match: Platform Engineer at Acme Robotics", "Zelverra daily digest: 1 new job"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("after the retry = %q", got)
	}
	if v := e.view(t); v.Status != AlertStatusOn || v.LastError != "" {
		t.Errorf("after the retry = %+v", v)
	}
	// Nothing goes twice.
	e.pass(t, true)
	if n := len(e.srv.Messages()); n != 3 {
		t.Errorf("%d mails after another start", n)
	}
}

func TestAlertsRetryDropsPostingsThatNoLongerQualify(t *testing.T) {
	e := newAlertsEnv(t, mailtest.StartTLS)
	e.on(t)
	e.srv.SetFailMail(true)
	id := e.job(t, "t:1", "Acme Robotics", "Backend Engineer", "Go")
	e.pass(t, false)
	e.exec(t, `UPDATE postings SET closed_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, id)
	e.srv.SetFailMail(false)
	e.pass(t, true)
	var n int
	if err := e.conn.QueryRow(`SELECT count(*) FROM alerts_sent`).Scan(&n); err != nil || n != 0 || len(e.srv.Messages()) != 0 {
		t.Fatalf("records = %d, %v; mails %d", n, err, len(e.srv.Messages()))
	}
}

func TestAlertsMissingPassword(t *testing.T) {
	e := newAlertsEnv(t, mailtest.StartTLS)
	delete(e.sec.m, AlertPasswordName)
	v, err := e.alerts.SendTestEmail(context.Background())
	if err != nil || v.LastError != errNoPassword.Error() {
		t.Fatalf("test = %+v, %v", v, err)
	}
}

func TestAlertsRunStopsCleanly(t *testing.T) {
	old := alertDebounce
	alertDebounce = 10 * time.Millisecond
	t.Cleanup(func() { alertDebounce = old })
	e := newAlertsEnv(t, mailtest.StartTLS)
	e.on(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		RunAlerts(ctx, e.alerts)
		close(done)
	}()
	e.job(t, "t:1", "Acme Robotics", "Backend Engineer", "Go")
	WakeAlerts(e.alerts)
	deadline := time.Now().Add(10 * time.Second)
	for len(e.srv.Messages()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("RunAlerts did not stop")
	}
	if n := len(e.srv.Messages()); n != 1 {
		t.Fatalf("%d mails after a wake", n)
	}
}

func TestAlertsEraseHook(t *testing.T) {
	ctx := context.Background()
	e := newAlertsEnv(t, mailtest.StartTLS)
	e.on(t)
	e.job(t, "t:1", "Acme Robotics", "Backend Engineer", "Go")
	e.pass(t, false)
	if len(e.srv.Messages()) != 1 {
		t.Fatal("no alert to erase")
	}
	// keepAll: the password must go by name, not only with DeleteAll.
	s := NewSettingsService(e.conn, keepAll{e.sec}, e.reg, AlertsEraseHook(e.alerts))
	if err := s.RemoveAllData(ctx); err != nil {
		t.Fatal(err)
	}
	if v := e.view(t); v.Status != AlertStatusNoEmail || v.Email != nil || v.DigestTime != "08:00" || v.LastSentAt != "" {
		t.Errorf("after = %+v", v)
	}
	if _, ok := e.sec.m[AlertPasswordName]; ok {
		t.Error("the app password was left")
	}
	for _, table := range []string{"alert_settings", "alerts_sent"} {
		var n int
		if err := e.conn.QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s = %d, %v", table, n, err)
		}
	}
	e.mu.Lock()
	last := e.events[len(e.events)-1]
	e.mu.Unlock()
	if last.Status != AlertStatusNoEmail {
		t.Errorf("last event = %+v", last)
	}

	// The hook waits for a send and keeps new ones waiting.
	release := AlertsEraseHook(e.alerts).Hold(ctx)
	sent := make(chan struct{})
	go func() {
		_, _ = e.alerts.SendTestEmail(ctx)
		close(sent)
	}()
	select {
	case <-sent:
		t.Fatal("a test email ran while held")
	case <-time.After(50 * time.Millisecond):
	}
	release()
	<-sent
}

func TestAlertsAppPasswordCleaned(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	s := NewAlertService(e.conn, e.sec, nil)
	if _, err := s.SaveEmail(ctx, EmailAccountInput{PresetID: "gmail", Username: alertUser, AppPassword: " abcd efgh ijkl mnop "}); err != nil {
		t.Fatal(err)
	}
	if got := e.sec.m[AlertPasswordName]; got != "abcdefghijklmnop" {
		t.Errorf("saved %q", got)
	}
	for _, bad := range []string{"line\nbreak", "nul\x00", strings.Repeat("x", maxAppPassword+1)} {
		if _, err := s.SaveEmail(ctx, EmailAccountInput{PresetID: "gmail", Username: alertUser, AppPassword: bad}); !errors.Is(err, ErrEmailPassword) {
			t.Errorf("password %q = %v", bad[:4], err)
		}
	}
	if v, err := s.RemoveEmail(ctx); err != nil || v.Status != AlertStatusNoEmail {
		t.Fatalf("remove = %+v, %v", v, err)
	}
	if _, ok := e.sec.m[AlertPasswordName]; ok {
		t.Error("remove left the password")
	}
}

func TestDigestSlots(t *testing.T) {
	loc := time.FixedZone("Made-up Time", 2*3600)
	at := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if got := digestSlot(at("2026-12-20 07:59"), "08:00", loc); !got.Equal(at("2026-12-19 08:00")) {
		t.Errorf("before = %v", got)
	}
	if got := digestSlot(at("2026-12-20 08:00"), "08:00", loc); !got.Equal(at("2026-12-20 08:00")) {
		t.Errorf("at = %v", got)
	}
	if got := nextSlot(at("2026-12-31 08:00"), "08:00", loc); !got.Equal(at("2027-01-01 08:00")) {
		t.Errorf("next = %v", got)
	}

	// One digest a day: after today's 08:00 digest, moving the time to
	// 08:30 waits until tomorrow; the next day is due as usual.
	done := func(s string) store.AlertSetting {
		return store.AlertSetting{Enabled: 1, DigestTime: "08:30",
			DigestSlot: sql.NullString{String: dbtime.Format(at(s)), Valid: true}}
	}
	st := done("2026-12-20 08:00")
	if digestDue(st, at("2026-12-20 09:00"), loc) {
		t.Error("a second digest is due the same day")
	}
	if got := nextDigestAt(st, at("2026-12-20 09:00"), loc); !got.Equal(at("2026-12-21 08:30")) {
		t.Errorf("next after a moved time = %v", got)
	}
	if !digestDue(st, at("2026-12-21 08:30"), loc) {
		t.Error("the next day's digest isn't due")
	}
	// Done late yesterday, moved earlier: today's is still due.
	if !digestDue(done("2026-12-19 23:00"), at("2026-12-20 09:00"), loc) {
		t.Error("today's digest isn't due after yesterday's late one")
	}
}

// Alerts carry public job information only, never the posting's text.
func TestAlertsCarryPublicInfoOnly(t *testing.T) {
	e := newAlertsEnv(t, mailtest.StartTLS)
	e.on(t)
	p := onsite("t:1", "Acme Robotics", "Backend Engineer")
	p.Description = "Private-looking description text"
	p.Salary = "$100,000 a year"
	id := e.found(t, p)
	e.read(t, id, extract.Facts{Stack: []string{"Go"}})
	// No pay on the board: the pay read from the posting.
	lo, hi := 30.0, 40.0
	id2 := e.found(t, onsite("t:2", "Acme Robotics", "Platform Engineer"))
	e.read(t, id2, extract.Facts{Stack: []string{"Go"}, Salary: &extract.Salary{Min: &lo, Max: &hi, Currency: "USD", Period: "hour"}})
	e.pass(t, false)
	ms := e.mails(t)
	if len(ms) != 2 || strings.Contains(ms[0].Body, "Private-looking") || !strings.Contains(ms[0].Body, "Salary: $100,000 a year") {
		t.Fatalf("mail = %+v", ms)
	}
	if !strings.Contains(ms[1].Body, "Salary: $30\u2013$40 an hour") {
		t.Errorf("facts pay missing: %s", ms[1].Body)
	}
}

func TestAlertsServerNameChecked(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	s := NewAlertService(e.conn, e.sec, nil)
	for _, host := range []string{"mail.example.com\r\nX: y", "mail example.com", "[::1]", "-mail.example.com", "mail..example.com"} {
		if _, err := s.SaveEmail(ctx, EmailAccountInput{PresetID: "other", Host: host, Port: 587, Security: EmailSecurityStartTLS,
			Username: alertUser, AppPassword: alertPassword}); !errors.Is(err, ErrEmailServer) {
			t.Errorf("host %q = %v", host, err)
		}
	}
}
