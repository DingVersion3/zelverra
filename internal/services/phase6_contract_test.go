package services

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/DingVersion3/zelverra/internal/dbtime"
)

// Phase 6 contract tests: the shapes the screens read, and the ghost age
// threshold. Ghost scoring itself is tested in ghost_test.go.

func TestGhostZeroValuesMarshal(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	src := e.addBoard(t)
	if _, err := e.sources.CheckSource(ctx, src.ID); err != nil {
		t.Fatal(err)
	}
	page, err := e.postings.ListPostings(ctx, PostingQuery{})
	if err != nil || len(page.Postings) == 0 {
		t.Fatalf("list = %+v, %v", page, err)
	}
	d, err := e.postings.GetPosting(ctx, page.Postings[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"ghostFlagged":false`, `"ghostScore":0`, `"evergreen":false`,
		`"ghost":{"score":0,"flagged":false,"flaggedAt":"","unflagged":false,"signals":[]}`,
		`"evergreen":{"evergreen":false,"phrases":[]}`,
	} {
		if !strings.Contains(string(b), want) {
			t.Errorf("posting detail JSON lacks %s", want)
		}
	}
	b, err = json.Marshal(TrackedJob{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"ghostFlagged":false,"ghostScore":0`) {
		t.Errorf("tracked job JSON = %s", b)
	}
	b, err = json.Marshal(GhostLists{Ghosts: []GhostPosting{}, Evergreen: []EvergreenPosting{}})
	if err != nil || string(b) != `{"ghosts":[],"ghostTotal":0,"evergreen":[],"evergreenTotal":0,"ageDays":0}` {
		t.Errorf("empty lists JSON = %s, %v", b, err)
	}
}

// closePostings adds n made-up closed postings, each opened (posted, or
// first seen when posted is false) open days before it closed.
func closePostings(t *testing.T, s *SettingsService, from, n int, open time.Duration, posted bool) {
	t.Helper()
	closed := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for i := from; i < from+n; i++ {
		opened := dbtime.Format(closed.Add(-open))
		firstSeen, postedAt := opened, any(nil)
		if posted {
			// Seen late: the posted date counts, not when it was seen.
			firstSeen, postedAt = dbtime.Format(closed.Add(-24*time.Hour)), opened
		}
		if _, err := s.db.Exec(`INSERT INTO postings (external_key, company, title, url, content_hash, posted_at, first_seen_at, last_seen_at, closed_at)
			VALUES (?, 'Acme Robotics', 'Backend Engineer', 'https://example.com/job', 'made-up-hash', ?, ?, ?, ?)`,
			fmt.Sprintf("made-up:%d", i), postedAt, firstSeen, dbtime.Format(closed), dbtime.Format(closed)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGhostAgeDays(t *testing.T) {
	ctx := context.Background()
	s := newSettings(t)
	if g, err := s.GetGhostAgeDays(ctx); err != nil || g != (GhostAgeSetting{Days: 60, TunedDays: 60}) {
		t.Fatalf("default = %+v, %v", g, err)
	}
	for _, bad := range []int{-30, 1, 45, 61, 120} {
		if err := s.SetGhostAgeDays(ctx, bad); err == nil {
			t.Errorf("%d days was accepted", bad)
		}
	}
	for _, days := range GhostAgeOptions {
		if err := s.SetGhostAgeDays(ctx, days); err != nil {
			t.Fatal(err)
		}
		if g, _ := s.GetGhostAgeDays(ctx); g != (GhostAgeSetting{Days: days, Chosen: true, TunedDays: 60}) {
			t.Errorf("after choosing %d = %+v", days, g)
		}
	}
	if err := s.SetGhostAgeDays(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if g, _ := s.GetGhostAgeDays(ctx); g != (GhostAgeSetting{Days: 60, TunedDays: 60}) {
		t.Errorf("after letting Zelverra choose = %+v", g)
	}
	if err := s.SetGhostAgeDays(ctx, 0); err != nil {
		t.Errorf("letting Zelverra choose twice: %v", err)
	}
}

func TestGhostAgeTuning(t *testing.T) {
	ctx := context.Background()
	oneDay := 24 * time.Hour

	// 29 closed postings are not enough history.
	s := newSettings(t)
	closePostings(t, s, 0, 29, 100*oneDay, false)
	if g, err := s.GetGhostAgeDays(ctx); err != nil || g != (GhostAgeSetting{Days: 60, TunedDays: 60}) {
		t.Fatalf("29 closed = %+v, %v", g, err)
	}
	// An open posting adds nothing.
	if _, err := s.db.Exec(`INSERT INTO postings (external_key, company, title, url, content_hash, first_seen_at, last_seen_at)
		VALUES ('made-up:open', 'Globex', 'Platform Engineer', 'https://example.com/open', 'h', '2026-01-01T00:00:00.000Z', '2026-12-01T00:00:00.000Z')`); err != nil {
		t.Fatal(err)
	}
	if g, _ := s.GetGhostAgeDays(ctx); g.Tuned {
		t.Errorf("an open posting counted towards tuning: %+v", g)
	}
	// The 30th tunes it: they stayed open 100 days, so 90.
	closePostings(t, s, 29, 1, 100*oneDay, false)
	if g, _ := s.GetGhostAgeDays(ctx); g != (GhostAgeSetting{Days: 90, TunedDays: 90, Tuned: true}) {
		t.Errorf("30 closed after 100 days = %+v", g)
	}
	// The user's choice wins over tuning.
	if err := s.SetGhostAgeDays(ctx, 30); err != nil {
		t.Fatal(err)
	}
	if g, _ := s.GetGhostAgeDays(ctx); g != (GhostAgeSetting{Days: 30, Chosen: true, TunedDays: 90, Tuned: true}) {
		t.Errorf("chosen over tuned = %+v", g)
	}

	// The 75th percentile, not the longest: 22 open 20 days and 8 open
	// 100 days puts the 23rd of 30 at 100 days; 23 and 7 puts it at 20.
	s = newSettings(t)
	closePostings(t, s, 0, 23, 20*oneDay, false)
	closePostings(t, s, 23, 7, 100*oneDay, false)
	if g, _ := s.GetGhostAgeDays(ctx); g.Days != 30 || !g.Tuned {
		t.Errorf("75th percentile at 20 days = %+v", g)
	}
	s = newSettings(t)
	closePostings(t, s, 0, 22, 20*oneDay, false)
	closePostings(t, s, 22, 8, 100*oneDay, false)
	if g, _ := s.GetGhostAgeDays(ctx); g.Days != 90 {
		t.Errorf("75th percentile at 100 days = %+v", g)
	}

	// The posted date counts over when Zelverra first saw it: posted 50
	// days before closing, seen 1 day before, rounds to 60.
	s = newSettings(t)
	closePostings(t, s, 0, 30, 50*oneDay, true)
	if g, _ := s.GetGhostAgeDays(ctx); g.Days != 60 || !g.Tuned {
		t.Errorf("posted 50 days before closing = %+v", g)
	}
}
