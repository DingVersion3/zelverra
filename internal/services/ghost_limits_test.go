package services

import (
	"cmp"
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/DingVersion3/zelverra/internal/dbtime"
	"github.com/DingVersion3/zelverra/internal/sources"
)

// Every company, job and person in these tests is made up.

// A posted date a source sends that the stored layout cannot read back is
// stored as unknown, and an unreadable posted date already stored (from
// before that) never stops the age threshold, scoring or the lists.
func TestUnreadablePostedDatesKeepGhostScoring(t *testing.T) {
	ctx := context.Background()
	e := newGhostEnv(t)
	// 30 closed postings, open 100 days each: enough history to tune.
	for i := 0; i < GhostTuneMinClosed; i++ {
		e.add(t, ghostPost{title: fmt.Sprintf("Closed Role %d", i), seen: 200, closed: 100})
	}

	// Two dates sources really can send: Lever's createdAt in
	// milliseconds, and RFC 3339 year 0 east of UTC.
	lever := time.UnixMilli(4611686018427387904).UTC()
	yearZero, err := time.Parse(time.RFC3339, "0000-01-01T00:00:00+01:00")
	if err != nil {
		t.Fatal(err)
	}
	var incoming []sources.Posting
	for i, d := range []time.Time{lever, yearZero} {
		incoming = append(incoming, sources.Posting{
			Key: fmt.Sprintf("lever:acme:%d", i), Company: "Acme Robotics", Title: fmt.Sprintf("Odd Date Role %d", i),
			Locations: []string{"Springfield, IL"}, URL: "https://example.com/odd", Description: "Build robot fleets.",
			PostedAt: d,
		})
	}
	if _, err := e.postings.store.Ingest(ctx, 0, sources.Result{Postings: incoming, Complete: true}); err != nil {
		t.Fatal(err)
	}
	var stored int
	if err := e.conn.QueryRow(`SELECT count(*) FROM postings WHERE external_key LIKE 'lever:acme:%' AND posted_at IS NULL`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != 2 {
		t.Errorf("%d of 2 postings with unreadable dates were stored with no posted date", stored)
	}
	// The next check finds them gone, so they close too and join the
	// history.
	if _, err := e.postings.store.Ingest(ctx, 0, sources.Result{Complete: true}); err != nil {
		t.Fatal(err)
	}

	// Rows stored before the fix, with the dates as they were written.
	for i, posted := range []string{dbtime.Format(lever), dbtime.Format(yearZero)} {
		if _, err := dbtime.Parse(posted); err == nil {
			t.Fatalf("%q reads; the test no longer covers an unreadable stored date", posted)
		}
		id := e.add(t, ghostPost{title: fmt.Sprintf("Old Odd Role %d", i), seen: 150, closed: 50})
		e.exec(t, `UPDATE postings SET posted_at = ? WHERE id = ?`, posted, id)
		open := e.add(t, ghostPost{title: fmt.Sprintf("Old Odd Role %d", i), seen: 40})
		e.exec(t, `UPDATE postings SET posted_at = ? WHERE id = ?`, posted, open)
	}

	g, err := e.settings.GetGhostAgeDays(ctx)
	if err != nil {
		t.Fatalf("GetGhostAgeDays with an unreadable stored date: %v", err)
	}
	if !g.Tuned || g.TunedDays != 90 {
		t.Errorf("age threshold = %+v, want tuned to 90 from the readable spans", g)
	}
	if err := e.scorer.Recompute(ctx); err != nil {
		t.Fatalf("Recompute with an unreadable stored date: %v", err)
	}
	if _, err := e.ghosts.GetGhostLists(ctx); err != nil {
		t.Fatalf("GetGhostLists with an unreadable stored date: %v", err)
	}

	// Only the unreadable spans: too little history, so the default.
	e2 := newGhostEnv(t)
	for i := 0; i < GhostTuneMinClosed; i++ {
		id := e2.add(t, ghostPost{title: fmt.Sprintf("Closed Role %d", i), seen: 200, closed: 100})
		if i == 0 {
			e2.exec(t, `UPDATE postings SET posted_at = ? WHERE id = ?`, dbtime.Format(lever), id)
		}
	}
	if g, err := e2.settings.GetGhostAgeDays(ctx); err != nil || g.Tuned || g.Days != DefaultGhostAgeDays {
		t.Errorf("29 readable spans = %+v, %v; want the default, untuned", g, err)
	}
}

// Each list holds at most GhostListMax postings, in the same order as
// before, and says how many there are in all.
func TestGhostListsAreCapped(t *testing.T) {
	e := newGhostEnv(t)
	const flagged, evergreen = GhostListMax + 23, GhostListMax + 41

	type want struct {
		id        int64
		score     int
		flaggedAt string
		seen      string
	}
	var ghosts, greens []want
	tx, err := e.conn.Begin()
	if err != nil {
		t.Fatal(err)
	}
	insert := func(i int, title string, seen time.Time) int64 {
		t.Helper()
		hash := fmt.Sprintf("made-up-cap-hash-%d", i)
		res, err := tx.Exec(`INSERT INTO postings (external_key, company, title, locations, url, content_hash, first_seen_at, last_seen_at)
			VALUES (?, 'Acme Robotics', ?, '["Springfield, IL"]', 'https://example.com/job', ?, ?, ?)`,
			fmt.Sprintf("made-up:cap:%d", i), title, hash, dbtime.Format(seen), dbtime.Format(e.clock))
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		return id
	}
	for i := 0; i < flagged; i++ {
		// Scores and flag times repeat, so every tie-break is used.
		w := want{score: 60 + i%41, flaggedAt: dbtime.Format(e.daysAgo(i % 7))}
		w.id = insert(i, fmt.Sprintf("Ghost Role %d", i), e.daysAgo(100))
		if _, err := tx.Exec(`UPDATE postings SET ghost_score = ?, ghost_flagged_at = ? WHERE id = ?`, w.score, w.flaggedAt, w.id); err != nil {
			t.Fatal(err)
		}
		for j, pts := range []int{30, 40} {
			if _, err := tx.Exec(`INSERT INTO ghost_signals (posting_id, kind, points, detail, created_at) VALUES (?, ?, ?, ?, ?)`,
				w.id, []string{"repost", "age"}[j], pts, fmt.Sprintf("made-up detail %d/%d", w.id, pts), w.flaggedAt); err != nil {
				t.Fatal(err)
			}
		}
		ghosts = append(ghosts, w)
	}
	for i := 0; i < evergreen; i++ {
		w := want{seen: dbtime.Format(e.daysAgo(i % 13))}
		w.id = insert(flagged+i, fmt.Sprintf("Evergreen Role %d", i), e.daysAgo(i%13))
		if _, err := tx.Exec(`INSERT INTO evergreen_signals (posting_id, phrase, content_hash, created_at) VALUES (?, 'talent community', ?, ?)`,
			w.id, fmt.Sprintf("made-up-cap-hash-%d", flagged+i), w.seen); err != nil {
			t.Fatal(err)
		}
		greens = append(greens, w)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	slices.SortFunc(ghosts, func(a, b want) int {
		if a.score != b.score {
			return b.score - a.score
		}
		if a.flaggedAt != b.flaggedAt {
			return -cmp.Compare(a.flaggedAt, b.flaggedAt)
		}
		return int(b.id - a.id)
	})
	slices.SortFunc(greens, func(a, b want) int {
		if a.seen != b.seen {
			return -cmp.Compare(a.seen, b.seen)
		}
		return int(b.id - a.id)
	})

	start := time.Now()
	l := e.lists(t)
	t.Logf("lists of %d and %d postings: %v", flagged, evergreen, time.Since(start))
	if l.GhostTotal != flagged || l.EvergreenTotal != evergreen {
		t.Errorf("totals = %d, %d; want %d, %d", l.GhostTotal, l.EvergreenTotal, flagged, evergreen)
	}
	if len(l.Ghosts) != GhostListMax || len(l.Evergreen) != GhostListMax {
		t.Fatalf("lists hold %d and %d, want %d each", len(l.Ghosts), len(l.Evergreen), GhostListMax)
	}
	for i, g := range l.Ghosts {
		w := ghosts[i]
		if g.Summary.ID != w.id || g.Ghost.Score != w.score || g.Summary.GhostScore != w.score {
			t.Fatalf("ghost %d = posting %d score %d, want posting %d score %d", i, g.Summary.ID, g.Ghost.Score, w.id, w.score)
		}
		wantDetails := []string{fmt.Sprintf("made-up detail %d/40", w.id), fmt.Sprintf("made-up detail %d/30", w.id)}
		var details []string
		for _, s := range g.Ghost.Signals {
			details = append(details, s.Detail)
		}
		if !slices.Equal(details, wantDetails) {
			t.Fatalf("ghost %d signals = %q, want %q", i, details, wantDetails)
		}
	}
	for i, g := range l.Evergreen {
		if g.Summary.ID != greens[i].id || !slices.Equal(g.Evergreen.Phrases, []string{"talent community"}) || !g.Summary.Evergreen {
			t.Fatalf("evergreen %d = %+v, want posting %d", i, g, greens[i].id)
		}
	}
	// A row reads as the posting detail reads it.
	for _, i := range []int{0, GhostListMax - 1} {
		d := e.detail(t, l.Ghosts[i].Summary.ID)
		if !reflect.DeepEqual(l.Ghosts[i].Summary, d.Summary) || !reflect.DeepEqual(l.Ghosts[i].Ghost, d.Ghost) {
			t.Errorf("ghost %d = %+v, detail reads %+v", i, l.Ghosts[i], d)
		}
		d = e.detail(t, l.Evergreen[i].Summary.ID)
		if !reflect.DeepEqual(l.Evergreen[i].Summary, d.Summary) || !reflect.DeepEqual(l.Evergreen[i].Evergreen, d.Evergreen) {
			t.Errorf("evergreen %d = %+v, detail reads %+v", i, l.Evergreen[i], d)
		}
	}

	// Under the cap, the totals are the list lengths.
	small := newGhostEnv(t)
	small.add(t, ghostPost{title: "General Application", seen: 5})
	small.recompute(t)
	if l := small.lists(t); l.GhostTotal != 0 || l.EvergreenTotal != 1 || len(l.Evergreen) != 1 {
		t.Errorf("small lists = %+v", l)
	}
}
