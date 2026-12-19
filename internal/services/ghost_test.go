package services

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/DingVersion3/zelverra/internal/dbtime"
	"github.com/DingVersion3/zelverra/internal/ghost"
)

// Every company, job and person in these tests is made up.

type ghostEnv struct {
	*testEnv
	ghosts   *GhostService
	scorer   *ghost.Scorer
	tracker  *TrackerService
	settings *SettingsService
	home     *HomeService
	clock    time.Time
	n        int
	rescores int
}

func newGhostEnv(t *testing.T) *ghostEnv {
	t.Helper()
	e := &ghostEnv{testEnv: newEnv(t), clock: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)}
	old := nowFunc
	nowFunc = func() time.Time { return e.clock }
	t.Cleanup(func() { nowFunc = old })
	e.scorer = NewGhostScorer(e.conn)
	e.scorer.Loc = time.UTC
	e.ghosts = NewGhostService(e.conn, e.postings.store, e.scorer)
	e.tracker = NewTrackerService(e.conn, e.postings.store)
	e.tracker.Rescore = func() { e.rescores++ }
	e.settings = NewSettingsService(e.conn, e.sec, e.reg)
	e.settings.Rescore = func() { e.rescores++ }
	e.home = NewHomeService(e.conn, nil, func() time.Time { return e.clock })
	return e
}

func (e *ghostEnv) daysAgo(n int) time.Time { return e.clock.Add(-time.Duration(n) * 24 * time.Hour) }

// ghostPost is a made-up posting. Days count back from the clock; closed 0
// means it is still open, posted 0 that the source gave no date.
type ghostPost struct {
	company, title, loc string
	seen, closed        int
	posted              int
	text                string
	status              PostingStatus
}

func (e *ghostEnv) add(t *testing.T, p ghostPost) int64 {
	t.Helper()
	e.n++
	if p.company == "" {
		p.company = "Acme Robotics"
	}
	if p.title == "" {
		p.title = "Backend Engineer"
	}
	if p.loc == "" {
		p.loc = "Springfield, IL"
	}
	if p.status == "" {
		p.status = StatusFound
	}
	if p.text == "" {
		p.text = "Build robot fleets in Go."
	}
	last, closed, posted := dbtime.Format(e.clock), any(nil), any(nil)
	if p.closed != 0 {
		last = dbtime.Format(e.daysAgo(p.closed))
		closed = last
	}
	if p.posted != 0 {
		posted = dbtime.Format(e.daysAgo(p.posted))
	}
	hash := fmt.Sprintf("made-up-hash-%d", e.n)
	res, err := e.conn.Exec(`INSERT INTO postings (external_key, company, title, locations, url, status, content_hash,
		posted_at, first_seen_at, last_seen_at, closed_at)
		VALUES (?, ?, ?, json_array(?), ?, ?, ?, ?, ?, ?, ?)`,
		fmt.Sprintf("made-up:%d", e.n), p.company, p.title, p.loc, fmt.Sprintf("https://example.com/jobs/%d", e.n),
		string(p.status), hash, posted, dbtime.Format(e.daysAgo(p.seen)), last, closed)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	if _, err := e.conn.Exec(`INSERT INTO posting_versions (posting_id, kind, content_hash, title, description, seen_at)
		VALUES (?, 'first_seen', ?, ?, ?, ?)`, id, hash, p.title, p.text, dbtime.Format(e.daysAgo(p.seen))); err != nil {
		t.Fatal(err)
	}
	return id
}

// edit gives a posting a new title and text, as an edit seen by a check.
func (e *ghostEnv) edit(t *testing.T, id int64, title, text string) {
	t.Helper()
	e.n++
	hash := fmt.Sprintf("made-up-hash-%d", e.n)
	if _, err := e.conn.Exec(`UPDATE postings SET title = ?, content_hash = ? WHERE id = ?`, title, hash, id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.conn.Exec(`INSERT INTO posting_versions (posting_id, kind, content_hash, title, description, seen_at)
		VALUES (?, 'edited', ?, ?, ?, ?)`, id, hash, title, text, dbtime.Format(e.clock)); err != nil {
		t.Fatal(err)
	}
}

func (e *ghostEnv) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := e.conn.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func (e *ghostEnv) recompute(t *testing.T) {
	t.Helper()
	if err := e.scorer.Recompute(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func (e *ghostEnv) detail(t *testing.T, id int64) PostingDetail {
	t.Helper()
	d, err := e.postings.GetPosting(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (e *ghostEnv) listed(t *testing.T) []int64 {
	t.Helper()
	page, err := e.postings.ListPostings(context.Background(), PostingQuery{Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	ids := []int64{}
	for _, p := range page.Postings {
		ids = append(ids, p.ID)
	}
	if page.Total != len(ids) {
		t.Errorf("total = %d, listed %d", page.Total, len(ids))
	}
	return ids
}

func (e *ghostEnv) lists(t *testing.T) GhostLists {
	t.Helper()
	l, err := e.ghosts.GetGhostLists(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func signalKinds(g GhostInfo) []GhostSignalKind {
	out := []GhostSignalKind{}
	for _, s := range g.Signals {
		out = append(out, s.Kind)
	}
	return out
}

func ghostIDs(l GhostLists) []int64 {
	ids := []int64{}
	for _, g := range l.Ghosts {
		ids = append(ids, g.Summary.ID)
	}
	return ids
}

func TestGhostConstantsMatch(t *testing.T) {
	if GhostFlagScore != ghost.FlagScore {
		t.Errorf("GhostFlagScore = %d, scorer flags at %d", GhostFlagScore, ghost.FlagScore)
	}
	for _, k := range []struct {
		svc GhostSignalKind
		g   ghost.Kind
	}{{GhostAge, ghost.KindAge}, {GhostRepost, ghost.KindRepost}, {GhostNoResponseComeback, ghost.KindNoResponseComeback}, {GhostYearRound, ghost.KindYearRound}} {
		if string(k.svc) != string(k.g) {
			t.Errorf("signal kind %q is %q to the scorer", k.svc, k.g)
		}
	}
}

// TestGhostRepostFlagged is the phase's "done when": a posting reposted
// after an earlier copy closed, and open past the age threshold, is
// flagged, with both signals and a link to the earlier copy.
func TestGhostRepostFlagged(t *testing.T) {
	e := newGhostEnv(t)
	earlier := e.add(t, ghostPost{seen: 150, closed: 100})
	repost := e.add(t, ghostPost{seen: 80})
	e.recompute(t)

	d := e.detail(t, repost)
	g := d.Ghost
	if g.Score != 70 || !g.Flagged || g.Unflagged || g.FlaggedAt == "" || !slices.Equal(signalKinds(g), []GhostSignalKind{GhostAge, GhostRepost}) {
		t.Fatalf("ghost = %+v", g)
	}
	if !d.Summary.GhostFlagged || d.Summary.GhostScore != 70 {
		t.Errorf("summary = %+v", d.Summary)
	}
	if s := g.Signals[0]; s.Points != 40 || s.Detail != "Open 80 days, past your 60-day threshold" || s.RelatedPostingID != 0 || s.At == "" {
		t.Errorf("age signal = %+v", s)
	}
	want := "Reposted: an earlier copy closed on " + e.daysAgo(100).Format("Jan 2, 2006")
	if s := g.Signals[1]; s.Points != 30 || s.Detail != want || s.RelatedPostingID != earlier || s.At == "" {
		t.Errorf("repost signal = %+v, want detail %q", s, want)
	}
	if g := e.detail(t, earlier).Ghost; g.Score != 0 || g.Flagged || len(g.Signals) != 0 {
		t.Errorf("earlier copy = %+v", g)
	}
	l := e.lists(t)
	if !slices.Equal(ghostIDs(l), []int64{repost}) || l.AgeDays != 60 {
		t.Errorf("lists = %+v", l)
	}
	if !l.Ghosts[0].Summary.GhostFlagged || len(l.Ghosts[0].Ghost.Signals) != 2 {
		t.Errorf("ghost row = %+v", l.Ghosts[0])
	}

	// A day later the age detail moves on, but the flag and the time each
	// signal was found stay.
	flaggedAt, ageAt := g.FlaggedAt, g.Signals[0].At
	e.clock = e.clock.Add(24 * time.Hour)
	e.recompute(t)
	g = e.detail(t, repost).Ghost
	if g.Signals[0].Detail != "Open 81 days, past your 60-day threshold" || g.Signals[0].At != ageAt || g.FlaggedAt != flaggedAt {
		t.Errorf("a day later = %+v (flagged %s, age found %s)", g, flaggedAt, ageAt)
	}
}

func TestGhostAgeAloneDoesNotFlag(t *testing.T) {
	e := newGhostEnv(t)
	old := e.add(t, ghostPost{seen: 400})
	posted := e.add(t, ghostPost{title: "Platform Engineer", seen: 3, posted: 90})
	e.recompute(t)
	for _, id := range []int64{old, posted} {
		g := e.detail(t, id).Ghost
		if g.Score != 40 || g.Flagged || !slices.Equal(signalKinds(g), []GhostSignalKind{GhostAge}) {
			t.Errorf("posting %d = %+v", id, g)
		}
	}
	if got := e.detail(t, posted).Ghost.Signals[0].Detail; got != "Open 90 days, past your 60-day threshold" {
		t.Errorf("age from the posted date = %q", got)
	}
	if ids := e.listed(t); len(ids) != 2 {
		t.Errorf("listed = %v", ids)
	}
	if l := e.lists(t); len(l.Ghosts) != 0 {
		t.Errorf("ghosts = %v", ghostIDs(l))
	}
}

func TestGhostTwoRepostsFlagWithoutAge(t *testing.T) {
	e := newGhostEnv(t)
	e.add(t, ghostPost{seen: 120, closed: 90})
	second := e.add(t, ghostPost{seen: 60, closed: 30})
	third := e.add(t, ghostPost{seen: 5})
	e.recompute(t)
	g := e.detail(t, third).Ghost
	if g.Score != 60 || !g.Flagged || !slices.Equal(signalKinds(g), []GhostSignalKind{GhostRepost}) {
		t.Fatalf("ghost = %+v", g)
	}
	want := "Reposted 2 times: the last earlier copy closed on " + e.daysAgo(30).Format("Jan 2, 2006")
	if s := g.Signals[0]; s.Points != 60 || s.RelatedPostingID != second || s.Detail != want {
		t.Errorf("repost = %+v, want %q", s, want)
	}
}

func TestGhostMultiLocationNotRepost(t *testing.T) {
	e := newGhostEnv(t)
	// One posting in three places: two open together, one closed early.
	a := e.add(t, ghostPost{loc: "Springfield, IL", seen: 50, closed: 20})
	b := e.add(t, ghostPost{loc: "Shelbyville, IL", seen: 50})
	c := e.add(t, ghostPost{loc: "Capital City", seen: 10})
	e.recompute(t)
	for _, id := range []int64{a, b, c} {
		if g := e.detail(t, id).Ghost; g.Score != 0 || len(g.Signals) != 0 {
			t.Errorf("posting %d = %+v", id, g)
		}
	}
	if ids := e.listed(t); !slices.Contains(ids, b) || !slices.Contains(ids, c) {
		t.Errorf("listed = %v", ids)
	}
}

func TestGhostNoResponseComeback(t *testing.T) {
	ctx := context.Background()
	e := newGhostEnv(t)
	applied := e.add(t, ghostPost{seen: 90, closed: 30})
	elsewhere := e.add(t, ghostPost{loc: "Capital City", seen: 60}) // open alongside it
	if _, err := e.postings.Shortlist(ctx, applied); err != nil {
		t.Fatal(err)
	}
	if _, err := e.tracker.SetJobStatus(ctx, applied, StatusApplied); err != nil {
		t.Fatal(err)
	}
	if e.rescores != 0 {
		t.Errorf("rescored %d times before any no response", e.rescores)
	}
	if _, err := e.tracker.SetJobStatus(ctx, applied, StatusNoResponse); err != nil {
		t.Fatal(err)
	}
	if e.rescores != 1 {
		t.Errorf("logging no response rescored %d times", e.rescores)
	}
	same := e.add(t, ghostPost{seen: 20})
	moved := e.add(t, ghostPost{loc: "Shelbyville, IL", seen: 20})
	e.recompute(t)

	g := e.detail(t, same).Ghost
	if g.Score != 70 || !g.Flagged || !slices.Equal(signalKinds(g), []GhostSignalKind{GhostNoResponseComeback, GhostRepost}) {
		t.Fatalf("same place = %+v", g)
	}
	if s := g.Signals[0]; s.Points != 40 || s.RelatedPostingID != applied || s.Detail != "Came back after you logged no response" {
		t.Errorf("comeback = %+v", s)
	}
	if g := e.detail(t, moved).Ghost; g.Score != 40 || g.Flagged || !slices.Equal(signalKinds(g), []GhostSignalKind{GhostNoResponseComeback}) {
		t.Errorf("another place = %+v", g)
	}
	if g := e.detail(t, elsewhere).Ghost; g.Score != 0 {
		t.Errorf("open alongside it = %+v", g)
	}

	// Moving off no response also rescores; the logged no response stays
	// in the job's history.
	if _, err := e.tracker.SetJobStatus(ctx, applied, StatusInterviewing); err != nil {
		t.Fatal(err)
	}
	if e.rescores != 2 {
		t.Errorf("leaving no response rescored %d times in all", e.rescores)
	}
	e.recompute(t)
	if g := e.detail(t, same).Ghost; g.Score != 70 {
		t.Errorf("after leaving no response = %+v", g)
	}
	// Removing the job deletes its history, so it no longer counts.
	if err := e.tracker.RemoveFromTracker(ctx, applied); err != nil {
		t.Fatal(err)
	}
	if e.rescores != 3 {
		t.Errorf("removing the job rescored %d times in all", e.rescores)
	}
	e.recompute(t)
	if g := e.detail(t, same).Ghost; g.Score != 30 || g.Flagged {
		t.Errorf("after removing the job = %+v", g)
	}
}

func TestGhostYearRound(t *testing.T) {
	e := newGhostEnv(t)
	first := e.add(t, ghostPost{seen: 400, closed: 300})
	back := e.add(t, ghostPost{loc: "Shelbyville, IL", seen: 100})
	e.recompute(t)
	g := e.detail(t, back).Ghost
	if g.Score != 70 || !g.Flagged || !slices.Equal(signalKinds(g), []GhostSignalKind{GhostAge, GhostYearRound}) {
		t.Fatalf("ghost = %+v", g)
	}
	if s := g.Signals[1]; s.Points != 30 || s.Detail != "This role has been open across 400 days" {
		t.Errorf("year round = %+v", s)
	}
	if g := e.detail(t, first).Ghost; g.Score != 30 || g.Flagged {
		t.Errorf("first = %+v", g)
	}
}

func TestGhostDuplicatesNotScored(t *testing.T) {
	e := newGhostEnv(t)
	earlier := e.add(t, ghostPost{seen: 150, closed: 100})
	copyOfEarlier := e.add(t, ghostPost{seen: 150, closed: 100})
	e.exec(t, `UPDATE postings SET duplicate_of = ? WHERE id = ?`, earlier, copyOfEarlier)
	repost := e.add(t, ghostPost{seen: 80})
	copyOfRepost := e.add(t, ghostPost{seen: 80, text: "Always accepting applications."})
	e.exec(t, `UPDATE postings SET duplicate_of = ? WHERE id = ?`, repost, copyOfRepost)
	// Scored before it became a duplicate.
	e.exec(t, `UPDATE postings SET ghost_score = 70, ghost_flagged_at = ? WHERE id = ?`, dbtime.Format(e.clock), copyOfRepost)
	e.exec(t, `INSERT INTO ghost_signals (posting_id, kind, points, detail) VALUES (?, 'age', 40, 'Open 80 days, past your 60-day threshold')`, copyOfRepost)
	e.recompute(t)

	// The copy of the earlier posting is not a second earlier copy.
	if g := e.detail(t, repost).Ghost; g.Score != 70 || g.Signals[1].Points != 30 || g.Signals[1].RelatedPostingID != earlier {
		t.Errorf("repost = %+v", g)
	}
	d := e.detail(t, copyOfRepost)
	if d.Ghost.Score != 0 || d.Ghost.Flagged || len(d.Ghost.Signals) != 0 || d.Evergreen.Evergreen {
		t.Errorf("duplicate = %+v %+v", d.Ghost, d.Evergreen)
	}
	if l := e.lists(t); !slices.Equal(ghostIDs(l), []int64{repost}) || len(l.Evergreen) != 0 {
		t.Errorf("lists = %+v", l)
	}
}

func TestGhostUnflagSticks(t *testing.T) {
	ctx := context.Background()
	e := newGhostEnv(t)
	earlier := e.add(t, ghostPost{seen: 150, closed: 100})
	repost := e.add(t, ghostPost{seen: 80})
	e.recompute(t)
	if slices.Contains(e.listed(t), repost) {
		t.Fatal("a flagged posting is listed")
	}

	g, err := e.ghosts.Unflag(ctx, repost)
	if err != nil {
		t.Fatal(err)
	}
	if g.Summary.ID != repost || g.Ghost.Flagged || !g.Ghost.Unflagged || g.Ghost.FlaggedAt != "" || g.Summary.GhostFlagged ||
		g.Ghost.Score != 70 || len(g.Ghost.Signals) != 2 || g.Summary.GhostScore != 70 {
		t.Errorf("un-flagged = %+v", g)
	}
	// It stays un-flagged whatever later passes find.
	e.clock = e.clock.Add(30 * 24 * time.Hour)
	e.recompute(t)
	d := e.detail(t, repost)
	if d.Ghost.Flagged || !d.Ghost.Unflagged || d.Ghost.Score != 70 || len(d.Ghost.Signals) != 2 || d.Summary.GhostFlagged {
		t.Errorf("after a pass = %+v", d.Ghost)
	}
	if !slices.Contains(e.listed(t), repost) {
		t.Error("an un-flagged posting is not listed")
	}
	if l := e.lists(t); len(l.Ghosts) != 0 {
		t.Errorf("ghosts = %v", ghostIDs(l))
	}

	for name, id := range map[string]int64{"twice": repost, "never flagged": earlier, "unknown": 424242} {
		if _, err := e.ghosts.Unflag(ctx, id); err == nil {
			t.Errorf("un-flagging %s did not fail", name)
		}
	}
}

func TestGhostFlaggedHiddenButTracked(t *testing.T) {
	ctx := context.Background()
	e := newGhostEnv(t)
	e.add(t, ghostPost{seen: 150, closed: 100})
	tracked := e.add(t, ghostPost{seen: 80})
	if _, err := e.postings.Shortlist(ctx, tracked); err != nil {
		t.Fatal(err)
	}
	e.add(t, ghostPost{title: "Platform Engineer", seen: 150, closed: 100})
	flagged := e.add(t, ghostPost{title: "Platform Engineer", seen: 80})
	fresh := e.add(t, ghostPost{title: "Office Clerk", seen: 1})
	if err := e.home.MarkHomeVisited(ctx); err != nil {
		t.Fatal(err)
	}
	// After the visit: one new match, and one new posting flagged at once
	// (a third copy of the platform role, posted long ago).
	e.clock = e.clock.Add(time.Hour)
	newMatch := e.add(t, ghostPost{title: "Data Analyst"})
	newFlagged := e.add(t, ghostPost{title: "Platform Engineer", posted: 90})
	e.recompute(t)
	if g := e.detail(t, newFlagged).Ghost; !g.Flagged {
		t.Fatalf("new posting = %+v", g)
	}

	ids := e.listed(t)
	if !slices.Equal(ids, []int64{newMatch, fresh}) {
		t.Errorf("listed = %v, want %v", ids, []int64{newMatch, fresh})
	}
	h, err := e.home.GetHome(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if h.Matches != 2 || h.NewMatches != 1 {
		t.Errorf("home = %d matches, %d new; want 2 and 1", h.Matches, h.NewMatches)
	}
	v, err := e.tracker.GetTracker(ctx, TrackerQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Jobs) != 1 || v.Jobs[0].PostingID != tracked || !v.Jobs[0].GhostFlagged || v.Jobs[0].GhostScore != 70 {
		t.Errorf("tracker = %+v", v.Jobs)
	}
	if j := e.job(t, tracked); !j.Job.GhostFlagged || j.Job.GhostScore != 70 {
		t.Errorf("tracked job = %+v", j.Job)
	}
	if l := e.lists(t); !slices.Contains(ghostIDs(l), tracked) || !slices.Contains(ghostIDs(l), flagged) {
		t.Errorf("ghosts = %v", ghostIDs(l))
	}
}

func (e *ghostEnv) job(t *testing.T, id int64) TrackedJobDetail {
	t.Helper()
	d, err := e.tracker.GetTrackedJob(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestGhostEvergreen(t *testing.T) {
	ctx := context.Background()
	e := newGhostEnv(t)
	plain := e.add(t, ghostPost{title: "Office Clerk", seen: 30})
	inTitle := e.add(t, ghostPost{title: "Software Engineer (TALENT-COMMUNITY)", seen: 20})
	inText := e.add(t, ghostPost{title: "Backend Developer", seen: 10, text: "We are always accepting\napplications for this role."})
	newest := e.add(t, ghostPost{title: "Data Analyst", seen: 1})
	e.recompute(t)

	// Evergreen postings stay listed, after the rest; newest first within
	// each part.
	if ids := e.listed(t); !slices.Equal(ids, []int64{newest, plain, inText, inTitle}) {
		t.Errorf("listed = %v, want %v", ids, []int64{newest, plain, inText, inTitle})
	}
	page, err := e.postings.ListPostings(ctx, PostingQuery{Sort: SortByTitle})
	if err != nil {
		t.Fatal(err)
	}
	var order []int64
	for _, p := range page.Postings {
		order = append(order, p.ID)
		if p.Evergreen != (p.ID == inTitle || p.ID == inText) {
			t.Errorf("posting %d evergreen = %v", p.ID, p.Evergreen)
		}
	}
	if !slices.Equal(order, []int64{newest, plain, inText, inTitle}) {
		t.Errorf("by title = %v", order)
	}
	if ev := e.detail(t, inTitle).Evergreen; !ev.Evergreen || !slices.Equal(ev.Phrases, []string{"talent community"}) {
		t.Errorf("title evergreen = %+v", ev)
	}
	if ev := e.detail(t, inText).Evergreen; !ev.Evergreen || !slices.Equal(ev.Phrases, []string{"always accepting applications"}) {
		t.Errorf("text evergreen = %+v", ev)
	}
	l := e.lists(t)
	if len(l.Evergreen) != 2 || l.Evergreen[0].Summary.ID != inText || l.Evergreen[1].Summary.ID != inTitle ||
		!l.Evergreen[0].Summary.Evergreen || len(l.Evergreen[0].Evergreen.Phrases) != 1 {
		t.Errorf("evergreen list = %+v", l.Evergreen)
	}

	// Phrases are kept with the version they were found in: a new text
	// counts for nothing until it is read, then it is read afresh.
	e.edit(t, inText, "Backend Developer", "Build robot fleets in Go.")
	e.edit(t, plain, "Office Clerk", "Join our talent network to hear first.")
	if ev := e.detail(t, inText).Evergreen; ev.Evergreen {
		t.Errorf("an edited text kept the old phrases: %+v", ev)
	}
	e.recompute(t)
	if ev := e.detail(t, inText).Evergreen; ev.Evergreen || len(ev.Phrases) != 0 {
		t.Errorf("after the phrase was edited out = %+v", ev)
	}
	if ev := e.detail(t, plain).Evergreen; !slices.Equal(ev.Phrases, []string{"talent network", "join our talent"}) {
		t.Errorf("after a phrase was added = %+v", ev)
	}
	var stale int
	if err := e.conn.QueryRow(`SELECT count(*) FROM evergreen_signals e JOIN postings p ON p.id = e.posting_id WHERE e.content_hash != p.content_hash`).Scan(&stale); err != nil || stale != 0 {
		t.Errorf("%d phrases kept for old texts, %v", stale, err)
	}
}

func TestGhostThresholdChangeRescores(t *testing.T) {
	ctx := context.Background()
	e := newGhostEnv(t)
	e.add(t, ghostPost{seen: 100, closed: 60})
	id := e.add(t, ghostPost{seen: 45})
	e.recompute(t)
	if g := e.detail(t, id).Ghost; g.Score != 30 || g.Flagged {
		t.Fatalf("at 60 days = %+v", g)
	}

	if err := e.settings.SetGhostAgeDays(ctx, 30); err != nil {
		t.Fatal(err)
	}
	if e.rescores != 1 {
		t.Errorf("choosing a threshold rescored %d times", e.rescores)
	}
	e.recompute(t)
	g := e.detail(t, id).Ghost
	if g.Score != 70 || !g.Flagged || g.Signals[0].Detail != "Open 45 days, past your 30-day threshold" {
		t.Errorf("at 30 days = %+v", g)
	}
	if l := e.lists(t); l.AgeDays != 30 || len(l.Ghosts) != 1 {
		t.Errorf("lists at 30 days = %+v", l)
	}

	// Back to Zelverra's choice (60): the score drops, and the flag goes.
	if err := e.settings.SetGhostAgeDays(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if e.rescores != 2 {
		t.Errorf("letting Zelverra choose rescored %d times in all", e.rescores)
	}
	e.recompute(t)
	if g := e.detail(t, id).Ghost; g.Score != 30 || g.Flagged || g.FlaggedAt != "" || g.Unflagged {
		t.Errorf("back at 60 days = %+v", g)
	}
	if err := e.settings.SetGhostAgeDays(ctx, 45); err == nil || e.rescores != 2 {
		t.Errorf("a refused threshold: %v, %d rescores", err, e.rescores)
	}
}

func TestGetGhostListsOrder(t *testing.T) {
	ctx := context.Background()
	e := newGhostEnv(t)
	// 70: age and one repost.
	e.add(t, ghostPost{title: "Role Seventy", seen: 150, closed: 100})
	seventy := e.add(t, ghostPost{title: "Role Seventy", seen: 80})
	// 100: age and two reposts.
	e.add(t, ghostPost{title: "Role Hundred", seen: 200, closed: 180})
	e.add(t, ghostPost{title: "Role Hundred", seen: 150, closed: 100})
	hundred := e.add(t, ghostPost{title: "Role Hundred", seen: 80, text: "Join our talent pool."})
	// 60: two reposts.
	e.add(t, ghostPost{title: "Role Sixty", seen: 150, closed: 120})
	e.add(t, ghostPost{title: "Role Sixty", seen: 100, closed: 50})
	sixty := e.add(t, ghostPost{title: "Role Sixty", seen: 10})
	// Flagged, but hidden by the rules or closed: not listed.
	e.add(t, ghostPost{title: "Role Filtered", seen: 150, closed: 100})
	e.add(t, ghostPost{title: "Role Filtered", seen: 80, status: StatusFilteredOut})
	e.add(t, ghostPost{title: "Role Closed", seen: 150, closed: 100})
	e.add(t, ghostPost{title: "Role Closed", seen: 99, closed: 98})
	e.add(t, ghostPost{title: "Role Closed", seen: 97, closed: 1})
	evergreen := e.add(t, ghostPost{title: "General Application", seen: 5})
	e.recompute(t)

	l := e.lists(t)
	if got := ghostIDs(l); !slices.Equal(got, []int64{hundred, seventy, sixty}) {
		t.Errorf("ghosts = %v, want %v", got, []int64{hundred, seventy, sixty})
	}
	for i, want := range []int{100, 70, 60} {
		if i < len(l.Ghosts) && (l.Ghosts[i].Ghost.Score != want || l.Ghosts[i].Summary.GhostScore != want) {
			t.Errorf("ghost %d score = %d", i, l.Ghosts[i].Ghost.Score)
		}
	}
	// A flagged evergreen posting is in the ghost list only.
	if len(l.Evergreen) != 1 || l.Evergreen[0].Summary.ID != evergreen || !slices.Equal(l.Evergreen[0].Evergreen.Phrases, []string{"general application"}) {
		t.Errorf("evergreen = %+v", l.Evergreen)
	}
	if !e.detail(t, hundred).Evergreen.Evergreen {
		t.Error("the flagged posting lost its evergreen phrase")
	}
	// The lists handed out are the caller's own.
	l.Ghosts[0].Ghost.Signals[0].Detail = "changed"
	if again, _ := e.ghosts.GetGhostLists(ctx); again.Ghosts[0].Ghost.Signals[0].Detail == "changed" {
		t.Error("a caller changed the stored list")
	}
	empty := newGhostEnv(t)
	if l := empty.lists(t); l.Ghosts == nil || l.Evergreen == nil || len(l.Ghosts)+len(l.Evergreen) != 0 || l.AgeDays != 60 {
		t.Errorf("empty lists = %+v", l)
	}
}
