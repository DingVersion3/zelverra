package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/dbtime"
	"github.com/DingVersion3/zelverra/internal/extract"
	"github.com/DingVersion3/zelverra/internal/mailer"
	"github.com/DingVersion3/zelverra/internal/postings"
	"github.com/DingVersion3/zelverra/internal/rules"
	"github.com/DingVersion3/zelverra/internal/secrets"
)

// When alerts go out. RunAlerts makes a pass at start, shortly after each
// WakeAlerts, and every alertTick, while alerts are on:
//
//   - At start, and when the digest is due: instant alerts that failed
//     are tried again (and a digest that failed, at start).
//   - Every pass: postings that newly qualify for an instant alert get
//     one. While the last send failed, they are kept as pending for the
//     next retry instead of trying the server again each time.
//   - When the digest is due: one email with every other posting that
//     passes the rules, found since the last digest; none when there is
//     nothing new.
//
// The digest is due once a day at DigestTime local time; if Zelverra was
// not running then, at the next start.

// Timing; tests shorten them.
var (
	alertTick     = time.Minute
	alertDebounce = 2 * time.Second
)

// digestOverlap is how far back each digest's window reaches past the
// last one, so a posting stored while that digest was read isn't missed.
// alerts_sent keeps the overlap from sending anything twice.
const digestOverlap = 5 * time.Minute

// maxDigestListed is the most postings one digest lists; the rest are
// counted.
const maxDigestListed = 100

// maxInstantPerHour caps instant alerts, so a new Tier 1 source with many
// near-perfect matches can't flood the inbox or trip the mail provider's
// sending limits. Matches over the cap go in the next digest.
const maxInstantPerHour = 5

// Kinds and states in alerts_sent.
const (
	alertInstant = "instant"
	alertDigest  = "digest"
	// alertHeld: over the hourly cap, so left for the next digest.
	alertHeld    = "held"
	alertSent    = "sent"
	alertPending = "pending"
)

// errNoPassword: the account's password is missing from the credential
// store (another computer, or the store was cleared).
var errNoPassword = errors.New("Your app password isn't saved on this computer. Enter it again and save.")

// errReadPassword: the credential store could not be read.
var errReadPassword = errors.New("Couldn't read your app password from your system's credential store.")

// WakeAlerts asks RunAlerts for a pass soon, after postings' facts were
// read, or postings or rules changed. It never blocks.
func WakeAlerts(s *AlertService) {
	if s == nil {
		return
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// retryAlerts asks the next pass to try failed alerts again, and wakes it.
func (s *AlertService) retryAlerts() {
	s.retry.Store(true)
	WakeAlerts(s)
}

// RunAlerts sends alerts until ctx ends: once at start (with failed
// alerts and a missed digest), then shortly after each WakeAlerts and
// every minute. It returns once ctx ends, with any send stopped.
func RunAlerts(ctx context.Context, s *AlertService) {
	s.passLogged(ctx, true)
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(alertTick):
		case <-s.wake:
			select {
			case <-ctx.Done():
				return
			case <-time.After(alertDebounce):
			}
			select {
			case <-s.wake:
			default:
			}
		}
		s.passLogged(ctx, false)
	}
}

func (s *AlertService) passLogged(ctx context.Context, start bool) {
	if err := s.pass(ctx, start); err != nil && ctx.Err() == nil {
		log.Printf("email alerts: %v", err)
	}
}

// AlertsEraseHook waits for a send to end and keeps new ones waiting while
// "Remove all my data" runs. Emptying the database removes the settings
// and the sent records, and the password goes with every other secret.
func AlertsEraseHook(s *AlertService) EraseHook {
	return EraseHook{
		Name: "email alerts",
		Hold: func(context.Context) func() {
			s.sendMu.Lock()
			s.mu.Lock()
			return func() {
				s.mu.Unlock()
				s.sendMu.Unlock()
			}
		},
		Reset: func(ctx context.Context) error {
			s.retry.Store(false)
			select {
			case <-s.wake:
			default:
			}
			st, err := s.load(ctx)
			if err != nil {
				return err
			}
			v, err := s.view(ctx, st)
			if err != nil {
				return err
			}
			s.emit(EventAlerts, v)
			return nil
		},
	}
}

// pass sends whatever is due. start is true for the first pass after the
// app starts.
func (s *AlertService) pass(ctx context.Context, start bool) error {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	st, err := s.load(ctx)
	if err != nil {
		return err
	}
	if !hasAccount(st) || st.Enabled == 0 {
		return nil
	}
	now := s.now()
	retry := s.retry.Swap(false) || start
	due := digestDue(st, now, s.loc) || (start && st.DigestFailed == 1)

	// While the last send failed, new instant alerts wait for a retry
	// instead of trying the server each time; a retry tries everything.
	p := alertPass{s: s, st: st, failing: st.LastError != "" && !retry && !due}
	if retry || due {
		if err := p.retryPending(ctx); err != nil {
			return p.finish(ctx, err)
		}
	}
	if err := p.instant(ctx); err != nil {
		return p.finish(ctx, err)
	}
	if due {
		if err := p.digest(ctx, now); err != nil {
			return p.finish(ctx, err)
		}
	}
	return p.finish(ctx, nil)
}

// alertPass is one pass's state.
type alertPass struct {
	s       *AlertService
	st      store.AlertSetting
	failing bool // the last send failed: new instant alerts wait
	changed bool // something was sent or failed: tell the screen
	skills  []string
	loaded  bool
}

// finish tells the screen when the pass changed anything, and returns err.
func (p *alertPass) finish(ctx context.Context, err error) error {
	if p.changed {
		st, lerr := p.s.load(ctx)
		if lerr == nil {
			if v, verr := p.s.view(ctx, st); verr == nil {
				p.s.emit(EventAlerts, v)
			}
		}
	}
	return err
}

// userSkills reads the user's skills once per pass.
func (p *alertPass) userSkills(ctx context.Context) ([]string, error) {
	if !p.loaded {
		sk, err := p.s.q.ListSkills(ctx)
		if err != nil {
			return nil, fmt.Errorf("read skills: %w", err)
		}
		p.skills, p.loaded = sk, true
	}
	return p.skills, nil
}

// qualified is a posting that gets an instant alert.
type qualified struct {
	id      int64
	missing []string // its skills the user lacks, at most one
	stack   int      // how many skills it lists
	pay     string   // the pay its facts state, or ""
}

// nearPerfect reports whether a posting's facts leave at most one of its
// skills missing from the user's. With no skills saved, nothing is
// near-perfect: there is nothing to compare with.
func nearPerfect(id int64, facts string, skills []string) (qualified, bool) {
	if len(skills) == 0 || facts == "" {
		return qualified{}, false
	}
	var f extract.Facts
	if err := json.Unmarshal([]byte(facts), &f); err != nil {
		return qualified{}, false
	}
	_, missing := rules.CompareSkills(f.Stack, skills)
	return qualified{id: id, missing: missing, stack: len(f.Stack), pay: factsPay(f)}, len(missing) <= 1
}

// factsPay is the pay facts state, written out, or "".
func factsPay(f extract.Facts) string {
	if f.Salary == nil {
		return ""
	}
	return salaryText(f.Salary.Min, f.Salary.Max, f.Salary.Currency, f.Salary.Period)
}

// candidates returns the postings found since on_since that qualify for
// an instant alert and have had none.
func (p *alertPass) candidates(ctx context.Context) ([]qualified, error) {
	rows, err := p.s.q.ListInstantAlertCandidates(ctx, store.ListInstantAlertCandidatesParams{
		SchemaVersion: extract.SchemaVersion, Since: p.st.OnSince.String,
	})
	if err != nil {
		return nil, fmt.Errorf("list postings for instant alerts: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	skills, err := p.userSkills(ctx)
	if err != nil {
		return nil, err
	}
	var out []qualified
	for _, r := range rows {
		if q, ok := nearPerfect(r.ID, r.Facts, skills); ok {
			out = append(out, q)
		}
	}
	return out, nil
}

// instant sends an instant alert for each posting that newly qualifies.
func (p *alertPass) instant(ctx context.Context) error {
	qs, err := p.candidates(ctx)
	if err != nil || len(qs) == 0 {
		return err
	}
	if p.s.Rescore != nil {
		// Ghost scores first, so a posting about to be flagged is not
		// sent; then the same query again.
		if err := p.s.Rescore(ctx); err != nil {
			return fmt.Errorf("update ghost scores: %w", err)
		}
		if qs, err = p.candidates(ctx); err != nil || len(qs) == 0 {
			return err
		}
	}
	return p.sendInstants(ctx, qs)
}

// retryPending tries again each instant alert that failed, while its
// posting still qualifies; one that no longer does loses its record and
// is left to the digest.
func (p *alertPass) retryPending(ctx context.Context) error {
	rows, err := p.s.q.ListPendingInstantAlerts(ctx, extract.SchemaVersion)
	if err != nil {
		return fmt.Errorf("list instant alerts to try again: %w", err)
	}
	if len(rows) == 0 {
		return nil
	}
	skills, err := p.userSkills(ctx)
	if err != nil {
		return err
	}
	var qs []qualified
	for _, r := range rows {
		q, ok := nearPerfect(r.PostingID, r.Facts, skills)
		if !ok {
			if err := p.s.q.DeleteAlertRecord(ctx, r.PostingID); err != nil {
				return fmt.Errorf("drop an instant alert that no longer applies: %w", err)
			}
			continue
		}
		qs = append(qs, q)
	}
	return p.sendInstants(ctx, qs)
}

// sendInstants sends one email per posting, in order. After a failure the
// rest are kept as pending, not tried, until the next retry.
func (p *alertPass) sendInstants(ctx context.Context, qs []qualified) error {
	if len(qs) == 0 {
		return nil
	}
	ids := make([]int64, len(qs))
	for i, q := range qs {
		ids[i] = q.id
	}
	rows, err := p.s.posts.GetMany(ctx, ids)
	if err != nil {
		return err
	}
	byID := make(map[int64]postings.Row, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}
	sent, err := p.s.q.CountInstantSentSince(ctx, dbtime.Format(p.s.now().Add(-time.Hour)))
	if err != nil {
		return fmt.Errorf("count instant alerts: %w", err)
	}
	room := maxInstantPerHour - int(sent)
	for _, q := range qs {
		r, ok := byID[q.id]
		if !ok {
			continue // removed meanwhile
		}
		if !p.failing && room <= 0 {
			// Over the cap: the digest lists it instead.
			if err := p.s.q.RecordAlert(ctx, store.RecordAlertParams{
				PostingID: q.id, Kind: alertHeld, State: alertPending, At: dbtime.Format(p.s.now()),
			}); err != nil {
				return fmt.Errorf("hold an instant alert: %w", err)
			}
			p.changed = true
			continue
		}
		state := alertPending
		tried := false
		var sendErr error
		if !p.failing {
			sendErr = p.s.send(ctx, true, instantMessage(r, q))
			switch {
			case errors.Is(sendErr, errAlertsStopped):
				return nil // turned off or removed meanwhile: nothing sent
			case sendErr != nil && ctx.Err() != nil:
				return ctx.Err() // stopped: tried again next time
			case sendErr == nil:
				state = alertSent
				room--
			}
			tried = true
		}
		// A sent alert is recorded even when ctx ended just after, and
		// before anything else is saved, so it is never sent twice.
		rctx := context.WithoutCancel(ctx)
		if err := p.s.q.RecordAlert(rctx, store.RecordAlertParams{
			PostingID: q.id, Kind: alertInstant, State: state, At: dbtime.Format(p.s.now()),
		}); err != nil {
			return fmt.Errorf("record an instant alert: %w", err)
		}
		if tried {
			if _, err := p.s.recordSend(rctx, sendErr); err != nil {
				return err
			}
			p.changed = true
			p.failing = sendErr != nil
		}
	}
	return nil
}

// digest sends the daily digest, or skips it when nothing is new.
func (p *alertPass) digest(ctx context.Context, now time.Time) error {
	s := p.s
	slot := dbtime.Null(digestSlot(now, p.st.DigestTime, s.loc))
	rows, err := s.q.ListDigestPostings(ctx, store.ListDigestPostingsParams{
		SchemaVersion: extract.SchemaVersion, Since: digestSince(p.st),
	})
	if err != nil {
		return fmt.Errorf("list postings for the digest: %w", err)
	}
	nextSince := dbtime.Null(now.Add(-digestOverlap))
	if len(rows) == 0 {
		_, err := s.update(ctx, func(st *store.AlertSetting) {
			st.DigestSince, st.DigestSlot, st.DigestFailed = nextSince, slot, 0
		})
		return err
	}
	skills, err := p.userSkills(ctx)
	if err != nil {
		return err
	}
	items, err := p.rankDigest(ctx, rows, skills)
	if err != nil {
		return err
	}
	sendErr := s.send(ctx, true, digestMessage(items))
	switch {
	case errors.Is(sendErr, errAlertsStopped):
		return nil // turned off or removed meanwhile: nothing sent
	case sendErr != nil && ctx.Err() != nil:
		return ctx.Err() // stopped: tried again next time
	}
	// A sent digest is recorded even when ctx ended just after, so it is
	// never sent twice.
	ctx = context.WithoutCancel(ctx)
	p.changed = true
	if sendErr == nil {
		err := runInTx(ctx, s.db, s.q, func(q *store.Queries) error {
			at := dbtime.Format(s.now())
			for _, it := range items {
				if err := q.RecordAlert(ctx, store.RecordAlertParams{PostingID: it.row.ID, Kind: alertDigest, State: alertSent, At: at}); err != nil {
					return fmt.Errorf("record the digest: %w", err)
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	if _, err := s.recordSend(ctx, sendErr); err != nil {
		return err
	}
	_, err = s.update(ctx, func(st *store.AlertSetting) {
		st.DigestSlot = slot
		if sendErr == nil {
			st.DigestSince, st.DigestFailed = nextSince, 0
		} else {
			// Its postings stay in the window: tried again at the next
			// start or the next digest.
			st.DigestFailed = 1
		}
	})
	return err
}

// digestItem is one posting in a digest.
type digestItem struct {
	row     postings.Row
	tier1   bool
	missing int    // skills missing; -1 when not known
	pay     string // the pay its facts state, or ""
}

// rankDigest reads the postings and puts the best first: Tier 1, then
// fewer skills missing (known before unknown), then not evergreen, then
// newest.
func (p *alertPass) rankDigest(ctx context.Context, rows []store.ListDigestPostingsRow, skills []string) ([]digestItem, error) {
	ids := make([]int64, len(rows))
	facts := make(map[int64]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
		facts[r.ID] = r.Facts
	}
	ps, err := p.s.posts.GetMany(ctx, ids)
	if err != nil {
		return nil, err
	}
	items := make([]digestItem, 0, len(ps))
	for _, r := range ps {
		it := digestItem{row: r, tier1: r.Tier == string(TierOne), missing: -1}
		var x extract.Facts
		if f := facts[r.ID]; f != "" && json.Unmarshal([]byte(f), &x) == nil {
			it.pay = factsPay(x)
			if len(skills) > 0 {
				_, missing := rules.CompareSkills(x.Stack, skills)
				it.missing = len(missing)
			}
		}
		items = append(items, it)
	}
	slices.SortStableFunc(items, func(a, b digestItem) int {
		switch {
		case a.tier1 != b.tier1:
			return boolOrder(a.tier1)
		case (a.missing >= 0) != (b.missing >= 0):
			return boolOrder(a.missing >= 0)
		case a.missing != b.missing:
			return a.missing - b.missing
		case a.row.Evergreen != b.row.Evergreen:
			return boolOrder(!a.row.Evergreen)
		}
		return -strings.Compare(a.row.FirstSeenAt, b.row.FirstSeenAt)
	})
	return items, nil
}

// boolOrder sorts true first.
func boolOrder(first bool) int {
	if first {
		return -1
	}
	return 1
}

// errAlertsStopped: the account was removed, or (for alerts) alerts were
// turned off, since the pass began. Nothing was sent.
var errAlertsStopped = errors.New("email alerts were turned off")

// account reads the saved account and its password together under mu, as
// SaveEmail writes them, so the password only ever goes to the server and
// login it was saved with, even when the account changes during a pass.
// needOn: alerts must be on (errAlertsStopped otherwise).
func (s *AlertService) account(ctx context.Context, needOn bool) (store.AlertSetting, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load(ctx)
	if err != nil {
		return st, "", err
	}
	if !hasAccount(st) || (needOn && st.Enabled == 0) {
		return st, "", errAlertsStopped
	}
	pw, err := s.sec.Get(ctx, AlertPasswordName)
	if errors.Is(err, secrets.ErrNotFound) {
		return st, "", errNoPassword
	}
	if err != nil {
		return st, "", errReadPassword
	}
	return st, pw, nil
}

// send sends msg from the saved account to its To address, reading both
// fresh (see account). needOn: only while alerts are on.
func (s *AlertService) send(ctx context.Context, needOn bool, msg mailer.Message) error {
	st, pw, err := s.account(ctx, needOn)
	if err != nil {
		return err
	}
	raw, err := mailer.Build(st.Username, st.ToAddress, s.now().In(s.loc), msg)
	if err != nil {
		return fmt.Errorf("build the email: %w", err)
	}
	return s.mail.Send(ctx, mailer.Account{
		Host: st.Host, Port: int(st.Port), Security: mailer.Security(st.Security),
		Username: st.Username, Password: pw, To: st.ToAddress,
	}, raw)
}

// recordSend saves a send's result: the time it went out, or the error in
// plain words. Nothing is saved when the account was removed meanwhile.
func (s *AlertService) recordSend(ctx context.Context, sendErr error) (store.AlertSetting, error) {
	return s.update(ctx, func(st *store.AlertSetting) {
		if !hasAccount(*st) {
			return
		}
		if sendErr == nil {
			st.LastSentAt, st.LastError = dbtime.Null(s.now()), ""
			return
		}
		st.LastError = plainSendError(sendErr)
	})
}

// plainSendError is a failed send in plain words, never with the password
// or the message.
func plainSendError(err error) string {
	var me *mailer.Error
	switch {
	case errors.As(err, &me):
		return me.Error()
	case errors.Is(err, errNoPassword), errors.Is(err, errReadPassword):
		return err.Error()
	case errors.Is(err, mailer.ErrAddress):
		return "The email address isn't valid. Check the address and save again."
	}
	return "Couldn't send the email. Try again."
}

// digestSince is the start of the next digest's window.
func digestSince(st store.AlertSetting) string {
	since := st.OnSince.String
	if st.DigestSince.Valid && st.DigestSince.String > since {
		since = st.DigestSince.String
	}
	return since
}

// digestSlot is the latest time the digest was scheduled for at or before
// now: today at hhmm local time, or yesterday's if that is still ahead.
func digestSlot(now time.Time, hhmm string, loc *time.Location) time.Time {
	h, m := digestClock(hhmm)
	n := now.In(loc)
	slot := time.Date(n.Year(), n.Month(), n.Day(), h, m, 0, 0, loc)
	if slot.After(n) {
		slot = time.Date(n.Year(), n.Month(), n.Day()-1, h, m, 0, 0, loc)
	}
	return slot
}

// digestClock reads "HH:MM" (00:00 to 23:59). Anything else, such as a
// damaged saved value like "99:99" that would land days ahead, is the
// default 08:00.
func digestClock(hhmm string) (h, m int) {
	if !digestTimeRe.MatchString(hhmm) {
		return 8, 0
	}
	h, _ = strconv.Atoi(hhmm[:2])
	m, _ = strconv.Atoi(hhmm[3:])
	return h, m
}

// nextSlot is the scheduled time after slot.
func nextSlot(slot time.Time, hhmm string, loc *time.Location) time.Time {
	d := slot.In(loc)
	return digestSlot(time.Date(d.Year(), d.Month(), d.Day()+1, 23, 59, 59, 0, loc), hhmm, loc)
}

// digestDue reports whether a digest is due: its latest scheduled time
// has passed, on a later local day than the last digest tried. One digest
// a day at most, even when the digest time moves later the same day.
func digestDue(st store.AlertSetting, now time.Time, loc *time.Location) bool {
	slot := digestSlot(now, st.DigestTime, loc)
	return slotAfterDone(st, slot)
}

func slotAfterDone(st store.AlertSetting, slot time.Time) bool {
	if !st.DigestSlot.Valid {
		return true
	}
	done, err := dbtime.Parse(st.DigestSlot.String)
	if err != nil {
		return true
	}
	return localDay(slot, slot.Location()) > localDay(done, slot.Location())
}

// localDay numbers t's calendar day in loc, so days compare in order.
func localDay(t time.Time, loc *time.Location) int {
	y, m, d := t.In(loc).Date()
	return y*10000 + int(m)*100 + d
}

// nextDigestAt is when the next digest is due: the latest scheduled time
// if it has not been tried, otherwise the one after.
func nextDigestAt(st store.AlertSetting, now time.Time, loc *time.Location) time.Time {
	slot := digestSlot(now, st.DigestTime, loc)
	if st.Enabled == 1 && slotAfterDone(st, slot) {
		return slot
	}
	return nextSlot(slot, st.DigestTime, loc)
}

// Composing. Alerts carry public job information only: the posting's
// title, company, places, work mode, pay and link, and for an instant
// alert why it was sent. Nothing from the fact bank or a resume.

const alertFooter = "\n-- \nSent by Zelverra from your own email account. To stop these emails, turn alerts off in Zelverra: Settings, Alerts.\n"

func testMessage() mailer.Message {
	return mailer.Message{
		Subject: "Zelverra test email",
		Body: "This is a test email from Zelverra.\n\n" +
			"Your email settings work. When alerts are on, job alerts come from this account to this address: " +
			"an email as soon as a near-perfect match is found, and a daily digest of the other matches.\n" + alertFooter,
	}
}

func instantMessage(r postings.Row, q qualified) mailer.Message {
	title, company := oneLine(r.Title, 200), oneLine(r.Company, 120)
	missing, stack := q.missing, q.stack
	var b strings.Builder
	b.WriteString("Zelverra found a near-perfect match.\n\n")
	writeJob(&b, r, q.pay, "")
	b.WriteString("\nWhy you got this alert:\n")
	b.WriteString("- " + company + " is on your Tier 1 list.\n")
	b.WriteString("- It passes every one of your rules, with nothing waiting in your review queue.\n")
	b.WriteString("- It isn't flagged as a possible ghost job.\n")
	switch {
	case stack == 0:
		b.WriteString("- It lists no required skills.\n")
	case len(missing) == 0:
		b.WriteString("- You have all " + strconv.Itoa(stack) + " skills it lists.\n")
	default:
		b.WriteString("- You have " + strconv.Itoa(stack-len(missing)) + " of the " + strconv.Itoa(stack) +
			" skills it lists; the one missing is " + oneLine(missing[0], 80) + ".\n")
	}
	b.WriteString("\nOpen Zelverra to get ready to apply. You always submit applications yourself.\n")
	b.WriteString(alertFooter)
	return mailer.Message{Subject: "Job match: " + title + " at " + company, Body: b.String()}
}

func digestMessage(items []digestItem) mailer.Message {
	n := len(items)
	jobs := "jobs"
	if n == 1 {
		jobs = "job"
	}
	var b strings.Builder
	b.WriteString(strconv.Itoa(n) + " new " + jobs + " matched your rules since the last digest, best matches first.\n")
	for i, it := range items {
		if i == maxDigestListed {
			b.WriteString("\nAnd " + strconv.Itoa(n-i) + " more: open Zelverra to see them.\n")
			break
		}
		b.WriteString("\n")
		writeJob(&b, it.row, it.pay, strconv.Itoa(i+1)+". ")
	}
	b.WriteString(alertFooter)
	return mailer.Message{Subject: "Zelverra daily digest: " + strconv.Itoa(n) + " new " + jobs, Body: b.String()}
}

// writeJob writes a posting's public details, the first line after
// prefix and the rest indented to match. The board's pay comes first,
// then the pay read from the posting (factsPay).
func writeJob(b *strings.Builder, r postings.Row, factsPay, prefix string) {
	indent := strings.Repeat(" ", len(prefix))
	b.WriteString(prefix + oneLine(r.Title, 200) + "\n")
	b.WriteString(indent + oneLine(r.Company, 120) + "\n")
	if where := jobPlace(r); where != "" {
		b.WriteString(indent + "Where: " + where + "\n")
	}
	pay := oneLine(r.Salary, 120)
	if pay == "" {
		pay = oneLine(factsPay, 120)
	}
	if pay != "" {
		b.WriteString(indent + "Salary: " + pay + "\n")
	}
	if link := safeLink(r.Url); link != "" {
		b.WriteString(indent + "Link: " + link + "\n")
	}
}

var workModeWords = map[string]string{"remote": "Remote", "hybrid": "Hybrid", "onsite": "On-site"}

// jobPlace is up to five places and the work modes, on one line.
func jobPlace(r postings.Row) string {
	var parts []string
	for i, l := range r.LocationList {
		if i == 5 {
			parts = append(parts, "and "+strconv.Itoa(len(r.LocationList)-5)+" more")
			break
		}
		if l = oneLine(l, 100); l != "" {
			parts = append(parts, l)
		}
	}
	place := strings.Join(parts, "; ")
	var modes []string
	for _, m := range r.WorkModeList {
		if w, ok := workModeWords[m]; ok {
			modes = append(modes, w)
		}
	}
	if len(modes) > 0 {
		if place != "" {
			place += " \u00b7 "
		}
		place += strings.Join(modes, ", ")
	}
	return place
}

// oneLine makes text from a posting one safe line of at most max
// characters.
func oneLine(s string, max int) string { return mailer.HeaderText(s, max) }

// safeLink returns an http or https link as it is, or "" for anything
// else.
func safeLink(raw string) string {
	if len(raw) > 2000 || strings.ContainsFunc(raw, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return ""
	}
	// Escaping can make a link three times longer: the cap holds for the
	// link as written too.
	if out := u.String(); len(out) <= 2000 {
		return out
	}
	return ""
}
