package services

import (
	"database/sql"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // the same zones on every test machine
	"unicode"

	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/dbtime"
	"github.com/DingVersion3/zelverra/internal/mailer"
)

// Phase 8 security fuzz tests: the email account check, the digest
// schedule and the saved first-run state.

// badAccountRune is a rune no saved host, username or To may hold.
func badAccountRune(r rune) bool {
	return r == '\r' || r == '\n' || r == 0 || unicode.IsSpace(r) || unicode.IsControl(r) ||
		unicode.In(r, unicode.Zs, unicode.Zl, unicode.Zp, unicode.Cf)
}

var labelRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// plainHostOracle is an independent statement of "a plain host name or an
// IPv4 address", lower case as saved.
func plainHostOracle(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Is4() && ip.String() == host
	}
	if host == "" || len(host) > 253 {
		return false
	}
	labels := strings.Split(host, ".")
	for _, l := range labels {
		if !labelRe.MatchString(l) {
			return false
		}
	}
	return strings.Trim(labels[len(labels)-1], "0123456789") != ""
}

// FuzzCheckEmailInput checks that no input gives an account whose host,
// username or To holds a line break, NUL, control character or space of
// any kind, or whose host is not a plain host name or IPv4 address, and
// that every account it accepts is one the mailer will send with.
//
//	go test -run='^$' -fuzz='^FuzzCheckEmailInput$' -fuzztime=60s ./internal/services/
func FuzzCheckEmailInput(f *testing.F) {
	f.Add("other", "mail.example.com", 587, "starttls", "pat.example@example.com", "")
	f.Add("other", "mail.example.com\r\nX: y", 465, "tls", "pat.example@example.com", "pat.alerts@example.com")
	f.Add("other", "999.1.1.1", 587, "starttls", "pat\u00a0x@example.com", "pat@x\u2028.com")
	f.Add("other", "192.0.2.10", 25, "tls", "pat\u202eexample@example.com", "\"a b\"@example.com")
	f.Add("gmail", "", 0, "", " pat.example@gmail.com ", "pat@[192.0.2.1]")
	f.Add("other", strings.Repeat("a", 64)+".example.com", 587, "starttls", "pat@example.com", "pat@example.com\x00")
	f.Fuzz(func(t *testing.T, preset, host string, port int, security, user, to string) {
		a, err := checkEmailInput(EmailAccountInput{PresetID: preset, Host: host, Port: port,
			Security: EmailSecurity(security), Username: user, To: to})
		if err != nil {
			return
		}
		for _, v := range []string{a.Host, a.Username, a.To} {
			if strings.ContainsFunc(v, badAccountRune) {
				t.Fatalf("account holds a bad character: %+v", a)
			}
		}
		if !plainHostOracle(a.Host) {
			t.Fatalf("host %q is not a plain host name or IPv4 address", a.Host)
		}
		if a.Port < 1 || a.Port > 65535 || (a.Security != EmailSecurityTLS && a.Security != EmailSecurityStartTLS) {
			t.Fatalf("server = %+v", a)
		}
		if _, err := mailer.Build(a.Username, a.To, time.Unix(1_800_000_000, 0), mailer.Message{Subject: "x", Body: "y"}); err != nil {
			t.Fatalf("accepted an account the mailer refuses: %+v: %v", a, err)
		}
	})
}

// fuzzZones have daylight-saving changes of every awkward kind: an hour,
// half an hour, at midnight, a negative one, a whole skipped day (Samoa,
// 30 December 2011), and none.
var fuzzZones = []string{
	"UTC", "America/New_York", "Europe/London", "Europe/Dublin", "Australia/Lord_Howe",
	// The secret scan reads "Apia" followed by a comma as an API key.
	"Pacific/Apia", // gitleaks:allow
	"America/Santiago", "America/Havana", "Asia/Tehran", "Africa/Casablanca",
	"Pacific/Chatham", "America/St_Johns", "Antarctica/Troll", "Asia/Kolkata", "America/Asuncion",
	"Asia/Beirut", "Pacific/Kiritimati", "America/Sao_Paulo",
}

// FuzzDigestSchedule runs the digest schedule every few minutes for three
// days from any start, in a zone with daylight-saving changes, with any
// digest time (changed once part way), and checks that it never panics,
// that the latest slot is never ahead, that at most one digest goes out
// for each scheduled local day, that the next digest is always ahead once
// today's is done, and that some digest goes out.
//
//	go test -run='^$' -fuzz='^FuzzDigestSchedule$' -fuzztime=60s ./internal/services/
func FuzzDigestSchedule(f *testing.F) {
	// 2026-03-08 06:00 UTC, the New York spring change.
	f.Add(int64(1772949600), uint8(1), "02:30", "02:30", uint16(0), uint8(10))
	// 2026-11-01, the New York autumn change: 01:30 happens twice.
	f.Add(int64(1793512800), uint8(1), "01:30", "23:59", uint16(100), uint8(7))
	// Samoa skips 30 December 2011.
	f.Add(int64(1325030400), uint8(5), "08:00", "00:00", uint16(40), uint8(30))
	f.Add(int64(1800000000), uint8(0), "99:99", "-1:-5", uint16(3), uint8(1))
	f.Add(int64(1800000000), uint8(4), "00:15", "ab:cd", uint16(200), uint8(200))
	f.Fuzz(func(t *testing.T, start int64, zone uint8, hhmm1, hhmm2 string, switchAt uint16, step uint8) {
		loc, err := time.LoadLocation(fuzzZones[int(zone)%len(fuzzZones)])
		if err != nil {
			t.Fatal(err)
		}
		// 1971 to 2100.
		const lo, span = int64(31_536_000), int64(4_102_444_800 - 31_536_000)
		now := time.Unix(lo+((start%span)+span)%span, 0)
		stepD := time.Duration(int(step)%240+1) * time.Minute
		// As turning alerts on saves it: the first digest is the next one.
		st := store.AlertSetting{ID: 1, Enabled: 1, DigestTime: hhmm1,
			DigestSlot: dbtime.Null(digestSlot(now, hhmm1, loc))}
		sent := map[int]bool{}
		for i, end := 0, now.Add(72*time.Hour); now.Before(end); i, now = i+1, now.Add(stepD) {
			if i == int(switchAt) {
				st.DigestTime = hhmm2
			}
			slot := digestSlot(now, st.DigestTime, loc)
			if slot.After(now) {
				t.Fatalf("slot %v is after now %v (time %q)", slot, now, st.DigestTime)
			}
			if !nextSlot(slot, st.DigestTime, loc).After(now) {
				t.Fatalf("next slot after %v is not after now %v (time %q)", slot, now, st.DigestTime)
			}
			if digestDue(st, now, loc) {
				if next := nextDigestAt(st, now, loc); next.After(now) {
					t.Fatalf("due at %v but next digest is %v", now, next)
				}
				// One digest per scheduled local day. Checked a few
				// minutes late, a 23:58 digest goes out just after
				// midnight: that is still the day before's digest.
				day := localDay(slot, loc)
				if sent[day] {
					t.Fatalf("a second digest for local day %d at %v (time %q)", day, now.In(loc), st.DigestTime)
				}
				if day > localDay(now, loc) {
					t.Fatalf("digest for day %d sent on an earlier day, at %v", day, now.In(loc))
				}
				sent[day] = true
				// As sendDigest saves it.
				st.DigestSlot = dbtime.Null(digestSlot(now, st.DigestTime, loc))
			}
			if next := nextDigestAt(st, now, loc); !next.After(now) {
				t.Fatalf("after the check at %v the next digest %v is not ahead (time %q)", now.In(loc), next, st.DigestTime)
			}
		}
		if len(sent) == 0 {
			t.Fatal("no digest in three days")
		}
	})
}

// FuzzFirstRunState reads any saved first-run value and checks that it
// never panics, keeps only real steps once each, never skips the rules
// step, and always has a step to show while setup isn't done.
//
//	go test -run='^$' -fuzz='^FuzzFirstRunState$' -fuzztime=60s ./internal/services/
func FuzzFirstRunState(f *testing.F) {
	f.Add(`{"done":false,"finished":["rules"],"skipped":["sources"]}`)
	f.Add(`{"done":false,"finished":[],"skipped":["rules","sources","ai","resume","alerts"]}`)
	f.Add(`{"done":false,"finished":["rules","sources","ai","resume","alerts"],"skipped":[]}`)
	f.Add(`{"finished":["rules","rules","x",""],"skipped":null}`)
	f.Add(`{"done":"yes"}`)
	f.Add(`[]`)
	f.Fuzz(func(t *testing.T, v string) {
		st, err := parseFirstRunState(v)
		if err != nil {
			return
		}
		all := append(slices.Clone(st.Finished), st.Skipped...)
		for i, x := range all {
			if !slices.Contains(firstRunSteps, x) || slices.Contains(all[i+1:], x) {
				t.Fatalf("state %+v keeps %q", st, x)
			}
		}
		if slices.Contains(st.Skipped, FirstRunRules) {
			t.Fatalf("rules skipped: %+v", st)
		}
		view := st.view()
		if view.Done != st.Done {
			t.Fatalf("view done %v, state %v", view.Done, st.Done)
		}
		if !st.Done {
			if view.Step == "" || slices.Contains(all, view.Step) {
				t.Fatalf("no step to show: %+v from %q", view, v)
			}
			// Rules come first: no later step shows before they're done.
			if !slices.Contains(st.Finished, FirstRunRules) && view.Step != FirstRunRules {
				t.Fatalf("step %q before rules: %+v", view.Step, st)
			}
		}
	})
}

// The findings the fuzz tests above were written for, one case each.

func TestPhase8EmailInputRefusesHiddenCharacters(t *testing.T) {
	for _, in := range []EmailAccountInput{
		{PresetID: "gmail", Username: "pat\u00a0x@example.com"},
		{PresetID: "gmail", Username: "pat@x\u2028.com"},
		{PresetID: "gmail", Username: "pat\u202eexample@example.com"},
		{PresetID: "gmail", Username: "pat.example@example.com", To: "pat\u200b@example.com"},
	} {
		if _, err := checkEmailInput(in); err != ErrEmailAddress {
			t.Errorf("%q / %q = %v", in.Username, in.To, err)
		}
	}
	if _, err := checkEmailInput(EmailAccountInput{PresetID: "gmail", Username: " pat.example@example.com "}); err != nil {
		t.Errorf("plain address refused: %v", err)
	}
}

func TestPhase8EmailHostPlain(t *testing.T) {
	in := func(host string) EmailAccountInput {
		return EmailAccountInput{PresetID: "other", Host: host, Port: 587, Security: EmailSecurityStartTLS, Username: "pat.example@example.com"}
	}
	for _, host := range []string{"999.1.1.1", "1.2.3", "01.2.3.4", "mail.123", strings.Repeat("a", 64) + ".example.com"} {
		if _, err := checkEmailInput(in(host)); err != ErrEmailServer {
			t.Errorf("host %q = %v", host, err)
		}
	}
	for _, host := range []string{"192.0.2.10", "Mail.Example.com", "smtp-1.example.co.uk", "localhost"} {
		if _, err := checkEmailInput(in(host)); err != nil {
			t.Errorf("host %q refused: %v", host, err)
		}
	}
}

func TestPhase8DigestTimeDamaged(t *testing.T) {
	loc := time.FixedZone("Made-up Time", 2*3600)
	now := time.Date(2026, 12, 20, 9, 0, 0, 0, loc)
	for _, hhmm := range []string{"99:99", "24:00", "-1:-5", "ab:cd", "8:00", ""} {
		if got, want := digestSlot(now, hhmm, loc), time.Date(2026, 12, 20, 8, 0, 0, 0, loc); !got.Equal(want) {
			t.Errorf("%q: slot = %v, want the 08:00 default", hhmm, got)
		}
	}
	// "99:99" used to land four days ahead, so no digest was ever due.
	st := store.AlertSetting{Enabled: 1, DigestTime: "99:99",
		DigestSlot: sql.NullString{String: dbtime.Format(now.Add(-48 * time.Hour)), Valid: true}}
	if !digestDue(st, now, loc) {
		t.Error("a damaged digest time stops the digest")
	}
}

func TestPhase8FirstRunDamagedState(t *testing.T) {
	st, err := parseFirstRunState(`{"done":false,"finished":["sources","ai","resume","alerts"],"skipped":["rules"]}`)
	if err != nil {
		t.Fatal(err)
	}
	if v := st.view(); v.Done || v.Step != FirstRunRules {
		t.Errorf("skipped rules: view = %+v", v)
	}
	st, err = parseFirstRunState(`{"done":false,"finished":["rules","sources","ai","resume","alerts"]}`)
	if err != nil {
		t.Fatal(err)
	}
	if v := st.view(); v.Done || v.Step != FirstRunAlerts {
		t.Errorf("every step listed but not done: view = %+v", v)
	}
	if _, err := parseFirstRunState(`{"done":`); err == nil {
		t.Error("broken JSON read")
	}
}

// Found by FuzzAlertMessages: a link under the 2000-byte cap that escaping
// grows past it was written anyway, so the written link failed its own
// check.
func TestSafeLinkCapAfterEscaping(t *testing.T) {
	raw := "https://example.com/" + strings.Repeat("\xb4", 1000)
	if got := safeLink(raw); got != "" {
		t.Errorf("escaped link of %d bytes kept", len(got))
	}
	for _, raw := range []string{"https://example.com/jobs/1", "https://example.com/" + strings.Repeat("a", 1900)} {
		if got := safeLink(raw); got != raw || safeLink(got) != got {
			t.Errorf("safeLink(%.40q) = %.40q", raw, got)
		}
	}
}
