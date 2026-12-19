package ghost

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DingVersion3/zelverra/internal/db"
	"github.com/DingVersion3/zelverra/internal/dbtime"
)

// Every company and job in these tests is made up.

var now = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func daysAgo(n int) time.Time { return now.Add(-time.Duration(n) * day) }

func TestPhraseList(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range Phrases {
		if p != normWords(p) {
			t.Errorf("phrase %q is not in normalized form %q", p, normWords(p))
		}
		if seen[p] {
			t.Errorf("phrase %q is listed twice", p)
		}
		seen[p] = true
	}
	for _, want := range []string{
		"always accepting applications", "always accepting", "talent community", "talent network",
		"general application", "general interest", "expression of interest", "evergreen role",
		"evergreen position", "evergreen requisition", "evergreen posting", "pipeline role",
		"pipeline requisition", "join our talent",
	} {
		if !seen[want] {
			t.Errorf("phrase %q is missing from the list", want)
		}
	}
}

func TestMatch(t *testing.T) {
	cases := []struct {
		title, text string
		want        []string
	}{
		{"Software Engineer (Talent Community)", "", []string{"talent community"}},
		{"Backend Developer", "We are ALWAYS accepting\napplications.", []string{"always accepting applications"}},
		{"Backend Developer", "Always accepting résumés.", []string{"always accepting"}},
		{"General-Application: Nurses", "Join our talent pool!", []string{"join our talent", "general application"}},
		{"Software Engineer (Evergreen Role)", "", []string{"evergreen role"}},
		// Ordinary postings that only share a word with the list.
		{"Evergreen", "", []string{}},
		{"Nurse, Evergreen Health", "We value a diverse talent pool.", []string{}},
		{"Platform Engineer", "We may keep your resume on file for future opportunities.", []string{}},
		// Whole words only.
		{"Evergreens Landscaper", "Our talented community team.", []string{}},
		{"Platform Engineer", "Build things.", []string{}},
		// A phrase may not run from the title into the text.
		{"Join our", "talent team", []string{}},
	}
	for _, c := range cases {
		got := Match(c.title, c.text)
		if got == nil || !slices.Equal(got, c.want) {
			t.Errorf("Match(%q, %q) = %q, want %q", c.title, c.text, got, c.want)
		}
	}
}

func TestRoleKey(t *testing.T) {
	if RoleKey("Acme Robotics", "Backend Engineer") != RoleKey(" acme  ROBOTICS", "backend-engineer") {
		t.Error("case, spacing and punctuation changed the role")
	}
	if RoleKey("Acme Robotics", "Backend Engineer") == RoleKey("Acme Robotics", "Backend Engineer II") {
		t.Error("different titles are the same role")
	}
	if locationKey([]string{"Springfield, IL", "Remote"}) != locationKey([]string{"remote", "springfield il", "Remote"}) {
		t.Error("the order, case or repeats of locations changed the location set")
	}
}

func kinds(sigs []Signal) []Kind {
	out := []Kind{}
	for _, s := range sigs {
		out = append(out, s.Kind)
	}
	return out
}

func role(id int64, locs ...string) Posting {
	return Posting{ID: id, Company: "Acme Robotics", Title: "Backend Engineer", Locations: locs}
}

func seen(p Posting, first, last time.Time, closed bool) Posting {
	p.Opened, p.FirstSeen, p.LastSeen = first, first, last
	if closed {
		p.Closed = last
	}
	return p
}

func TestScore(t *testing.T) {
	sp := "Springfield, IL"
	t.Run("age alone never flags", func(t *testing.T) {
		got := Score([]Posting{seen(role(1, sp), daysAgo(400), now, false)}, now, 60, time.UTC)
		if !slices.Equal(kinds(got[1]), []Kind{KindAge}) || Total(got[1]) >= FlagScore {
			t.Errorf("signals = %+v", got[1])
		}
		if got[1][0].Detail != "Open 400 days, past your 60-day threshold" {
			t.Errorf("detail = %q", got[1][0].Detail)
		}
	})
	t.Run("age counts from the posted date", func(t *testing.T) {
		p := seen(role(1, sp), daysAgo(5), now, false)
		p.Opened = daysAgo(61)
		if got := Score([]Posting{p}, now, 60, time.UTC); !slices.Equal(kinds(got[1]), []Kind{KindAge}) {
			t.Errorf("signals = %+v", got[1])
		}
		p.Opened = daysAgo(60)
		if got := Score([]Posting{p}, now, 60, time.UTC); len(got[1]) != 0 {
			t.Errorf("60 days is not past a 60-day threshold: %+v", got[1])
		}
	})
	t.Run("reposts", func(t *testing.T) {
		ps := []Posting{
			seen(role(1, sp), daysAgo(250), daysAgo(200), true),
			seen(role(2, sp), daysAgo(180), daysAgo(150), true),
			seen(role(3, sp), daysAgo(120), daysAgo(90), true),
			seen(role(4, sp), daysAgo(10), now, false),
		}
		got := Score(ps, now, 60, time.UTC)
		if len(got[1]) != 0 {
			t.Errorf("the first posting has signals: %+v", got[1])
		}
		if s := got[2]; len(s) != 1 || s[0].Points != 30 || s[0].RelatedID != 1 {
			t.Errorf("second = %+v", s)
		}
		s := got[4]
		if len(s) != 1 || s[0].Kind != KindRepost || s[0].Points != 60 || s[0].RelatedID != 3 {
			t.Fatalf("fourth = %+v", s)
		}
		if want := "Reposted 3 times: the last earlier copy closed on " + daysAgo(90).Format("Jan 2, 2006"); s[0].Detail != want {
			t.Errorf("detail = %q, want %q", s[0].Detail, want)
		}
	})
	t.Run("closed the moment the copy appeared", func(t *testing.T) {
		ps := []Posting{seen(role(1, sp), daysAgo(30), daysAgo(10), true), seen(role(2, sp), daysAgo(10), now, false)}
		if got := Score(ps, now, 60, time.UTC); !slices.Equal(kinds(got[2]), []Kind{KindRepost}) {
			t.Errorf("signals = %+v", got[2])
		}
	})
	t.Run("multi-location", func(t *testing.T) {
		ps := []Posting{
			seen(role(1, sp), daysAgo(30), daysAgo(5), true),
			seen(role(2, "Shelbyville, IL"), daysAgo(30), now, false),
			seen(role(3, "Capital City"), daysAgo(3), now, false),
		}
		for id, s := range Score(ps, now, 60, time.UTC) {
			t.Errorf("posting %d has signals: %+v", id, s)
		}
	})
	t.Run("comeback", func(t *testing.T) {
		a := seen(role(1, sp), daysAgo(90), daysAgo(30), true)
		a.NoResponse = true
		ps := []Posting{
			a,
			seen(role(2, "Shelbyville, IL"), daysAgo(20), now, false), // after a closed
			seen(role(3, "Capital City"), daysAgo(60), now, false),    // open alongside a, elsewhere
			seen(role(4, sp), daysAgo(20), daysAgo(1), true),          // closed itself
		}
		got := Score(ps, now, 60, time.UTC)
		if s := got[2]; !slices.Equal(kinds(s), []Kind{KindNoResponseComeback}) || s[0].RelatedID != 1 || s[0].Points != 40 {
			t.Errorf("comeback = %+v", s)
		}
		if len(got[3]) != 0 {
			t.Errorf("a multi-location copy came back: %+v", got[3])
		}
		if slices.Contains(kinds(got[4]), KindNoResponseComeback) {
			t.Errorf("a closed posting came back: %+v", got[4])
		}
	})
	t.Run("year round", func(t *testing.T) {
		ps := []Posting{
			seen(role(1, sp), daysAgo(400), daysAgo(300), true),
			seen(role(2, "Shelbyville, IL"), daysAgo(100), now, false),
		}
		got := Score(ps, now, 60, time.UTC)
		if !slices.Equal(kinds(got[2]), []Kind{KindAge, KindYearRound}) || Total(got[2]) != 70 {
			t.Errorf("signals = %+v", got[2])
		}
		if d := got[2][1].Detail; d != "This role has been open across 400 days" {
			t.Errorf("detail = %q", d)
		}
		// Open in two places at once for 400 days is not year-round.
		ps = []Posting{seen(role(1, sp), daysAgo(400), now, false), seen(role(2, "Shelbyville, IL"), daysAgo(400), now, false)}
		if got := Score(ps, now, 60, time.UTC); Total(got[1]) != 40 || Total(got[2]) != 40 {
			t.Errorf("multi-location year-round = %+v", got)
		}
		// Under 270 days of history.
		ps = []Posting{seen(role(1, sp), daysAgo(260), daysAgo(200), true), seen(role(2, "Shelbyville, IL"), daysAgo(10), now, false)}
		if got := Score(ps, now, 60, time.UTC); len(got[2]) != 0 {
			t.Errorf("260 days = %+v", got[2])
		}
	})
	t.Run("capped at 100", func(t *testing.T) {
		a := seen(role(1, sp), daysAgo(400), daysAgo(300), true)
		a.NoResponse = true
		ps := []Posting{a, seen(role(2, sp), daysAgo(250), daysAgo(200), true), seen(role(3, sp), daysAgo(100), now, false)}
		got := Score(ps, now, 60, time.UTC)
		if !slices.Equal(kinds(got[3]), []Kind{KindRepost, KindAge, KindNoResponseComeback, KindYearRound}) || Total(got[3]) != 100 {
			t.Errorf("signals = %+v, total %d", got[3], Total(got[3]))
		}
	})
}

// scoreEnv is a database with a scorer over it.
type scoreEnv struct {
	conn *sql.DB
	s    *Scorer
	n    int
}

func newScoreEnv(t *testing.T) *scoreEnv {
	t.Helper()
	conn, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	s := New(conn, func(context.Context) (int, error) { return 60, nil }, func() time.Time { return now })
	s.Loc = time.UTC
	return &scoreEnv{conn: conn, s: s}
}

// add stores a made-up posting of one role in tx, with one version.
func (e *scoreEnv) add(t *testing.T, tx *sql.Tx, title, text string, first time.Time, closed bool) int64 {
	t.Helper()
	e.n++
	var closedAt any
	if closed {
		closedAt = dbtime.Format(first.Add(30 * day))
	}
	hash := fmt.Sprintf("made-up-hash-%d", e.n)
	res, err := tx.Exec(`INSERT INTO postings (external_key, company, title, locations, url, content_hash, first_seen_at, last_seen_at, closed_at)
		VALUES (?, 'Acme Robotics', ?, '["Springfield, IL"]', 'https://example.com/job', ?, ?, ?, ?)`,
		fmt.Sprintf("made-up:%d", e.n), title, hash, dbtime.Format(first), dbtime.Format(now), closedAt)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	if _, err := tx.Exec(`INSERT INTO posting_versions (posting_id, kind, content_hash, title, description, seen_at) VALUES (?, 'first_seen', ?, ?, ?, ?)`,
		id, hash, title, text, dbtime.Format(first)); err != nil {
		t.Fatal(err)
	}
	return id
}

func (e *scoreEnv) count(t *testing.T, q string) int {
	t.Helper()
	var n int
	if err := e.conn.QueryRow(q).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestRecomputeManyPostings: thousands of postings score in one pass, and
// a pass with nothing changed writes nothing.
func TestRecomputeManyPostings(t *testing.T) {
	ctx := context.Background()
	e := newScoreEnv(t)
	tx, err := e.conn.Begin()
	if err != nil {
		t.Fatal(err)
	}
	const roles = 1000
	for i := 0; i < roles; i++ {
		title := fmt.Sprintf("Made-up Role %d", i)
		e.add(t, tx, title, "Build things.", daysAgo(200), true)
		e.add(t, tx, title, "Build things.", daysAgo(150), true)
		text := "Build things."
		if i%10 == 0 {
			text = "We are always accepting applications."
		}
		e.add(t, tx, title, text, daysAgo(90), false)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := e.s.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	t.Logf("first pass over %d postings: %v", 3*roles, time.Since(start))
	if n := e.count(t, `SELECT count(*) FROM postings WHERE ghost_flagged_at IS NOT NULL`); n != roles {
		t.Errorf("flagged = %d, want %d (age and two reposts)", n, roles)
	}
	if n := e.count(t, `SELECT count(*) FROM postings WHERE ghost_score = 100`); n != roles {
		t.Errorf("scored 100 = %d, want %d", n, roles)
	}
	if n := e.count(t, `SELECT count(DISTINCT posting_id) FROM evergreen_signals`); n != roles/10 {
		t.Errorf("evergreen = %d, want %d", n, roles/10)
	}
	maxSignal := e.count(t, `SELECT max(id) FROM ghost_signals`)
	maxEvergreen := e.count(t, `SELECT max(id) FROM evergreen_signals`)
	start = time.Now()
	if err := e.s.Recompute(ctx); err != nil {
		t.Fatal(err)
	}
	t.Logf("second pass: %v", time.Since(start))
	if e.count(t, `SELECT max(id) FROM ghost_signals`) != maxSignal || e.count(t, `SELECT max(id) FROM evergreen_signals`) != maxEvergreen {
		t.Error("a pass with nothing changed rewrote signals")
	}
}

func TestRunScoresOnWake(t *testing.T) {
	old := Debounce
	Debounce = time.Millisecond
	t.Cleanup(func() { Debounce = old })
	e := newScoreEnv(t)
	tx, err := e.conn.Begin()
	if err != nil {
		t.Fatal(err)
	}
	e.add(t, tx, "Backend Engineer", "Join our talent community.", daysAgo(10), false)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); e.s.Run(ctx) }()
	defer func() { cancel(); <-done }()
	waitFor := func(q string, want int) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for e.count(t, q) != want {
			if time.Now().After(deadline) {
				t.Fatalf("%s never reached %d", q, want)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	// The pass at start finds the phrase.
	waitFor(`SELECT count(*) FROM evergreen_signals`, 2) // talent community, join our talent

	// A new text is read after a wake.
	if _, err := e.conn.Exec(`UPDATE postings SET content_hash = 'made-up-hash-new'`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.conn.Exec(`INSERT INTO posting_versions (posting_id, kind, content_hash, title, description, seen_at)
		SELECT id, 'edited', 'made-up-hash-new', title, 'Build things.', ? FROM postings`, dbtime.Format(now)); err != nil {
		t.Fatal(err)
	}
	e.s.Wake()
	waitFor(`SELECT count(*) FROM evergreen_signals`, 0)
	var nilScorer *Scorer
	nilScorer.Wake() // a missing scorer is fine to wake
}

func TestPhraseIsListWording(t *testing.T) {
	for _, p := range Match("TALENT-COMMUNITY", "Always   Accepting\tApplications!") {
		if !slices.Contains(Phrases, p) || strings.ToLower(p) != p {
			t.Errorf("matched %q, not the list's wording", p)
		}
	}
}

// TestRecomputeSkipsUnreadableRow: a posting whose stored time does not
// read is left out, and every other posting is still scored.
func TestRecomputeSkipsUnreadableRow(t *testing.T) {
	ctx := context.Background()
	e := newScoreEnv(t)
	tx, err := e.conn.Begin()
	if err != nil {
		t.Fatal(err)
	}
	e.add(t, tx, "Backend Engineer", "Build things.", daysAgo(200), true)
	flagged := e.add(t, tx, "Backend Engineer", "Build things.", daysAgo(90), false)
	bad := e.add(t, tx, "Platform Engineer", "Build things.", daysAgo(90), false)
	if _, err := tx.Exec(`UPDATE postings SET first_seen_at = 'not a time' WHERE id = ?`, bad); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := e.s.Recompute(ctx); err != nil {
		t.Fatalf("one unreadable row stopped the pass: %v", err)
	}
	if n := e.count(t, fmt.Sprintf(`SELECT count(*) FROM postings WHERE id = %d AND ghost_flagged_at IS NOT NULL`, flagged)); n != 1 {
		t.Error("the readable reposted posting was not flagged")
	}
	if n := e.count(t, fmt.Sprintf(`SELECT ghost_score FROM postings WHERE id = %d`, bad)); n != 0 {
		t.Errorf("the unreadable posting was scored %d", n)
	}
}
