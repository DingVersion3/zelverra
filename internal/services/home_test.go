package services

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/DingVersion3/zelverra/internal/ai"
	"github.com/DingVersion3/zelverra/internal/db"
	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/dbtime"
)

// Every company and job in these tests is made up.

type homeEnv struct {
	conn      *sql.DB
	q         *store.Queries
	now       time.Time
	questions int
	h         *HomeService
	n         int
}

func newHomeEnv(t *testing.T) *homeEnv {
	t.Helper()
	conn, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	e := &homeEnv{conn: conn, q: store.New(conn), now: time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)}
	e.h = NewHomeService(conn, func(context.Context) (int, error) { return e.questions, nil }, func() time.Time { return e.now })
	return e
}

func (e *homeEnv) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := e.conn.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// posting stores a made-up posting first seen at seen.
type homePosting struct {
	status      PostingStatus
	seen        time.Time
	closed      bool
	duplicateOf int64
	tracked     bool
}

func (e *homeEnv) posting(t *testing.T, p homePosting) int64 {
	t.Helper()
	e.n++
	var closed, dup, tracked any
	if p.closed {
		closed = dbtime.Format(p.seen)
	}
	if p.duplicateOf != 0 {
		dup = p.duplicateOf
	}
	if p.tracked {
		tracked = dbtime.Format(p.seen)
	}
	res, err := e.conn.Exec(`INSERT INTO postings (external_key, company, title, url, status, content_hash,
		duplicate_of, first_seen_at, last_seen_at, closed_at, shortlisted_at)
		VALUES (?, 'Made-up Co', 'Made-up Job', 'https://example.com/job', ?, ?, ?, ?, ?, ?, ?)`,
		"test:"+string(rune('a'+e.n)), string(p.status), "hash-"+string(rune('a'+e.n)), dup,
		dbtime.Format(p.seen), dbtime.Format(p.seen), closed, tracked)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func (e *homeEnv) home(t *testing.T) HomeView {
	t.Helper()
	v, err := e.h.GetHome(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestHomeFirstRun(t *testing.T) {
	e := newHomeEnv(t)
	v := e.home(t)
	if !v.FirstRun || v.NewMatches != 0 || v.Matches != 0 || v.LastVisit != "" || v.QuestionsWaiting != 0 {
		t.Errorf("empty home = %+v", v)
	}
	if len(v.Tracked) != len(TrackerStatuses) {
		t.Fatalf("tracked = %+v", v.Tracked)
	}
	for i, c := range v.Tracked {
		if c.Status != TrackerStatuses[i] || c.Count != 0 {
			t.Errorf("tracked[%d] = %+v", i, c)
		}
	}
	if v.Slot != (HomeSlot{State: HomeSlotNone}) {
		t.Errorf("slot = %+v", v.Slot)
	}

	// A source that was never checked keeps the first-run prompt.
	e.exec(t, `INSERT INTO sources (kind, name, created_at) VALUES ('greenhouse', 'Made-up Co', ?)`, dbtime.Format(e.now))
	if !e.home(t).FirstRun {
		t.Error("first run ended before a check")
	}
	e.exec(t, `INSERT INTO source_runs (source_id, started_at, finished_at, ok) VALUES (1, ?, ?, 0)`, dbtime.Format(e.now), dbtime.Format(e.now))
	if e.home(t).FirstRun {
		t.Error("still first run after a check")
	}
}

func TestHomeCountsAndVisits(t *testing.T) {
	ctx := context.Background()
	e := newHomeEnv(t)
	e.questions = 4
	old := e.now.Add(-48 * time.Hour)
	first := e.posting(t, homePosting{status: StatusFound, seen: old})
	e.posting(t, homePosting{status: StatusNeedsYourCall, seen: old})
	e.posting(t, homePosting{status: StatusFound, seen: old, closed: true})
	e.posting(t, homePosting{status: StatusFound, seen: old, duplicateOf: first})
	e.posting(t, homePosting{status: StatusFilteredOut, seen: old})
	e.posting(t, homePosting{status: StatusApplied, seen: old, tracked: true})
	e.posting(t, homePosting{status: StatusApplied, seen: old, tracked: true})
	e.posting(t, homePosting{status: StatusOffer, seen: old, tracked: true, closed: true})
	e.posting(t, homePosting{status: StatusShortlisted, seen: old, tracked: true, duplicateOf: first})

	v := e.home(t)
	// No visit yet: every open found posting is new.
	if v.NewMatches != 1 || v.Matches != 2 || v.QuestionsWaiting != 4 || v.LastVisit != "" {
		t.Errorf("home = %+v", v)
	}
	// A tracked job hidden as a duplicate still counts: it is the user's.
	want := map[PostingStatus]int{StatusApplied: 2, StatusOffer: 1, StatusShortlisted: 1}
	for _, c := range v.Tracked {
		if c.Count != want[c.Status] {
			t.Errorf("tracked %s = %d, want %d", c.Status, c.Count, want[c.Status])
		}
	}

	if err := e.h.MarkHomeVisited(ctx); err != nil {
		t.Fatal(err)
	}
	v = e.home(t)
	if v.NewMatches != 0 || v.LastVisit != "2026-12-18T09:00:00Z" {
		t.Errorf("after visit = %+v", v)
	}
	// Postings first seen after the visit are new; a question-waiting one
	// is a match but not a new match.
	e.posting(t, homePosting{status: StatusFound, seen: e.now.Add(time.Minute)})
	e.posting(t, homePosting{status: StatusFound, seen: e.now.Add(2 * time.Minute)})
	e.posting(t, homePosting{status: StatusNeedsYourCall, seen: e.now.Add(time.Minute)})
	if v = e.home(t); v.NewMatches != 2 || v.Matches != 5 {
		t.Errorf("after new postings = %+v", v)
	}
	e.now = e.now.Add(time.Hour)
	if err := e.h.MarkHomeVisited(ctx); err != nil {
		t.Fatal(err)
	}
	if v = e.home(t); v.NewMatches != 0 || v.LastVisit != "2026-12-18T10:00:00Z" {
		t.Errorf("after second visit = %+v", v)
	}
	// A damaged visit counts as no visit.
	e.exec(t, `UPDATE settings SET value = 'not a time' WHERE key = ?`, lastVisitKey)
	if v = e.home(t); v.LastVisit != "" || v.NewMatches != 3 {
		t.Errorf("damaged visit = %+v", v)
	}
}

func TestHomeQuestionsError(t *testing.T) {
	e := newHomeEnv(t)
	e.h.questions = func(context.Context) (int, error) { return 0, errors.New("made-up failure") }
	if _, err := e.h.GetHome(context.Background()); err == nil {
		t.Error("a review queue failure was hidden")
	}
}

func TestHomeSlot(t *testing.T) {
	ctx := context.Background()
	e := newHomeEnv(t)
	add := func(model, check string) int64 {
		t.Helper()
		row, err := e.q.CreateSlot(ctx, store.CreateSlotParams{Adapter: "openai", BaseUrl: "http://localhost:11434/v1", Model: model, CreatedAt: dbtime.Format(e.now)})
		if err != nil {
			t.Fatal(err)
		}
		if err := e.q.SetSlotCheck(ctx, store.SetSlotCheckParams{CheckState: check, ID: row.ID}); err != nil {
			t.Fatal(err)
		}
		return row.ID
	}
	cool := func(id int64, until time.Time) {
		t.Helper()
		if err := e.q.SetSlotCooldown(ctx, store.SetSlotCooldownParams{CooldownUntil: dbtime.Null(until), LastError: "made-up limit", ID: id}); err != nil {
			t.Fatal(err)
		}
	}

	// Slots that can't read postings: down, naming the first.
	failed := add("made-up-failed", ai.CheckFailed)
	add("made-up-untested", ai.CheckUntested)
	if s := e.home(t).Slot; s != (HomeSlot{State: HomeSlotDown, SlotID: failed, Model: "made-up-failed"}) {
		t.Errorf("down = %+v", s)
	}
	// A failed slot cooling down is still down, not cooling.
	cool(failed, e.now.Add(time.Minute))
	if s := e.home(t).Slot; s.State != HomeSlotDown {
		t.Errorf("failed and cooling = %+v", s)
	}

	// Every usable slot cooling down: the one back first.
	a := add("made-up-a", ai.CheckPassed)
	b := add("made-up-b", ai.CheckPassed)
	cool(a, e.now.Add(30*time.Minute))
	cool(b, e.now.Add(10*time.Minute))
	if s := e.home(t).Slot; s != (HomeSlot{State: HomeSlotCooling, SlotID: b, Model: "made-up-b", CoolingUntil: "2026-12-18T09:10:00Z"}) {
		t.Errorf("cooling = %+v", s)
	}

	// Once b's cooldown has passed (by the router's clock), b is active.
	e.now = e.now.Add(15 * time.Minute)
	if s := e.home(t).Slot; s != (HomeSlot{State: HomeSlotActive, SlotID: b, Model: "made-up-b"}) {
		t.Errorf("active = %+v", s)
	}
	// The first usable slot by rank is the active one.
	e.now = e.now.Add(time.Hour)
	if s := e.home(t).Slot; s.State != HomeSlotActive || s.SlotID != a {
		t.Errorf("active by rank = %+v", s)
	}
	// A refused key takes a slot out.
	if err := e.q.SetSlotKeyRefused(ctx, store.SetSlotKeyRefusedParams{KeyRefused: 1, LastError: "refused", ID: a}); err != nil {
		t.Fatal(err)
	}
	if s := e.home(t).Slot; s.SlotID != b {
		t.Errorf("after refused key = %+v", s)
	}
}
