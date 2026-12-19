package services

import (
	"context"
	"database/sql"
	"slices"
	"testing"
	"time"

	"github.com/DingVersion3/zelverra/internal/sources"
)

// trackerEnv is a test environment with a board source to ingest made-up
// postings through.
type trackerEnv struct {
	*testEnv
	tracker *TrackerService
	rules   *RulesService
	srcID   int64
	clock   time.Time
}

func newTrackerEnv(t *testing.T) *trackerEnv {
	t.Helper()
	e := newEnv(t)
	src := e.addBoard(t)
	te := &trackerEnv{
		testEnv: e, tracker: NewTrackerService(e.conn, e.postings.store),
		rules: NewRulesService(e.conn, e.postings.store), srcID: src.ID,
		clock: time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC),
	}
	old := nowFunc
	nowFunc = func() time.Time { return te.clock }
	t.Cleanup(func() { nowFunc = old })
	return te
}

// at moves the clock to the start time plus d.
func (e *trackerEnv) at(d time.Duration) {
	e.clock = time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC).Add(d)
}

func day(n int) time.Duration { return time.Duration(n) * 24 * time.Hour }

func trackPost(key, company, title, text string) sources.Posting {
	return sources.Posting{Key: key, Company: company, Title: title, Description: text,
		Locations: []string{"Springfield, IL"}, WorkModes: []sources.WorkMode{sources.WorkModeRemote}, URL: "https://example.com/" + key}
}

// ingest stores postings from the board; complete closes the rest.
func (e *trackerEnv) ingest(t *testing.T, complete bool, ps ...sources.Posting) {
	t.Helper()
	if _, err := e.postings.store.Ingest(context.Background(), e.srcID, sources.Result{Postings: ps, Complete: complete}); err != nil {
		t.Fatal(err)
	}
}

func (e *trackerEnv) id(t *testing.T, key string) int64 {
	t.Helper()
	var id int64
	if err := e.conn.QueryRow("SELECT id FROM postings WHERE external_key = ?", key).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (e *trackerEnv) shortlist(t *testing.T, key string) int64 {
	t.Helper()
	id := e.id(t, key)
	if _, err := e.postings.Shortlist(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (e *trackerEnv) setStatus(t *testing.T, id int64, st PostingStatus) TrackedJobDetail {
	t.Helper()
	d, err := e.tracker.SetJobStatus(context.Background(), id, st)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (e *trackerEnv) job(t *testing.T, id int64) TrackedJobDetail {
	t.Helper()
	d, err := e.tracker.GetTrackedJob(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestShortlistStartsTracking(t *testing.T) {
	e := newTrackerEnv(t)
	ctx := context.Background()
	e.ingest(t, false,
		trackPost("t:1", "Acme Robotics", "Backend Engineer", "Build robot fleets in Go."),
		trackPost("t:2", "Globex", "Office Clerk", "File things."))
	id := e.id(t, "t:1")
	if _, err := e.tracker.GetTrackedJob(ctx, id); err == nil {
		t.Error("a posting that was never shortlisted is tracked")
	}

	e.at(time.Hour)
	p, err := e.postings.Shortlist(ctx, id)
	if err != nil || p.Status != StatusShortlisted || p.CanShortlist {
		t.Fatalf("shortlist = %+v, %v", p, err)
	}
	d := e.job(t, id)
	want := "2026-11-02T10:00:00Z"
	if d.Job.Status != StatusShortlisted || d.Job.ShortlistedAt != want || d.Job.StatusChangedAt != want ||
		d.Job.Company != "Acme Robotics" || d.Job.Tier != TierMidsizeSmall || d.Job.URL != "https://example.com/t:1" ||
		d.Job.ApplyURL != d.Job.URL || d.Job.Closed || d.Job.DaysSinceChange != 0 || d.Job.SuggestNoResponse {
		t.Errorf("job = %+v", d.Job)
	}
	if d.Snapshot.Title != "Backend Engineer" || d.Snapshot.Description != "Build robot fleets in Go." || d.Snapshot.SeenAt == "" {
		t.Errorf("snapshot = %+v", d.Snapshot)
	}
	if len(d.History) != 1 || d.History[0] != (StatusChange{Status: StatusShortlisted, At: want}) {
		t.Errorf("history = %+v", d.History)
	}
	var snap, latest int64
	if err := e.conn.QueryRow("SELECT snapshot_version_id, (SELECT max(id) FROM posting_versions WHERE posting_id = postings.id) FROM postings WHERE id = ?", id).Scan(&snap, &latest); err != nil || snap != latest {
		t.Errorf("snapshot version = %d, latest = %d, %v", snap, latest, err)
	}

	// Shortlisting again changes nothing.
	e.at(day(3))
	if p, err := e.postings.Shortlist(ctx, id); err != nil || p.Status != StatusShortlisted {
		t.Fatalf("shortlist again = %+v, %v", p, err)
	}
	if again := e.job(t, id); again.Job.ShortlistedAt != want || len(again.History) != 1 {
		t.Errorf("shortlisting again changed the job: %+v", again)
	}
	// A job further along the pipeline is not shortlisted again either.
	e.setStatus(t, id, StatusApplied)
	if _, err := e.postings.Shortlist(ctx, id); err == nil {
		t.Error("an applied job was shortlisted again")
	}
	if again := e.job(t, id); again.Job.Status != StatusApplied || len(again.History) != 2 {
		t.Errorf("after refused shortlist = %+v", again)
	}

	// The apply link falls back to the posting's own link.
	if _, err := e.conn.Exec("UPDATE postings SET apply_url = 'https://example.com/apply' WHERE id = ?", id); err != nil {
		t.Fatal(err)
	}
	if d := e.job(t, id); d.Job.ApplyURL != "https://example.com/apply" {
		t.Errorf("apply link = %q", d.Job.ApplyURL)
	}
	if _, err := e.conn.Exec("UPDATE postings SET apply_url = '' WHERE id = ?", id); err != nil {
		t.Fatal(err)
	}
	if d := e.job(t, id); d.Job.ApplyURL != d.Job.URL {
		t.Errorf("empty apply link = %q", d.Job.ApplyURL)
	}
	if _, err := e.tracker.GetTrackedJob(ctx, 9999); err == nil {
		t.Error("an unknown posting is tracked")
	}
}

func TestTrackerSortsFiltersAndCounts(t *testing.T) {
	e := newTrackerEnv(t)
	ctx := context.Background()
	e.ingest(t, false,
		trackPost("t:a", "Acme Robotics", "backend engineer", "Robots."),
		trackPost("t:g", "Globex", "Go Developer", "Services."),
		trackPost("t:i", "Initech", "Platform Engineer", "Platforms."),
		trackPost("t:j", "Initech", "Data Engineer", "Reports."),
		trackPost("t:x", "Globex", "Office Clerk", "Not tracked."))
	ids := map[int64]string{}
	track := func(key string, at time.Duration) int64 {
		e.at(at)
		id := e.shortlist(t, key)
		ids[id] = key
		return id
	}
	a := track("t:a", 0)
	g := track("t:g", day(1))
	track("t:i", day(2))
	e.at(day(3))
	e.setStatus(t, a, StatusApplied)
	e.at(day(4))
	e.setStatus(t, g, StatusInterviewing)
	track("t:j", day(5))

	keys := func(q TrackerQuery) []string {
		t.Helper()
		v, err := e.tracker.GetTracker(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, j := range v.Jobs {
			out = append(out, ids[j.PostingID])
		}
		return out
	}
	for _, c := range []struct {
		q    TrackerQuery
		want []string
	}{
		{TrackerQuery{}, []string{"t:j", "t:g", "t:a", "t:i"}},
		{TrackerQuery{Sort: TrackerSortUpdated}, []string{"t:j", "t:g", "t:a", "t:i"}},
		{TrackerQuery{Sort: TrackerSortUpdated, Desc: true}, []string{"t:i", "t:a", "t:g", "t:j"}},
		{TrackerQuery{Sort: TrackerSortStatus}, []string{"t:j", "t:i", "t:a", "t:g"}},
		// Ties are newest change first in either direction.
		{TrackerQuery{Sort: TrackerSortStatus, Desc: true}, []string{"t:g", "t:a", "t:j", "t:i"}},
		{TrackerQuery{Sort: TrackerSortCompany}, []string{"t:a", "t:g", "t:j", "t:i"}},
		{TrackerQuery{Sort: TrackerSortCompany, Desc: true}, []string{"t:j", "t:i", "t:g", "t:a"}},
		// Case is ignored: "backend" sorts before "Data".
		{TrackerQuery{Sort: TrackerSortTitle}, []string{"t:a", "t:j", "t:g", "t:i"}},
		{TrackerQuery{Sort: TrackerSortTitle, Desc: true}, []string{"t:i", "t:g", "t:j", "t:a"}},
		{TrackerQuery{Status: StatusShortlisted}, []string{"t:j", "t:i"}},
		{TrackerQuery{Status: StatusApplied, Sort: TrackerSortTitle}, []string{"t:a"}},
		{TrackerQuery{Status: StatusOffer}, nil},
	} {
		if got := keys(c.q); !slices.Equal(got, c.want) {
			t.Errorf("%+v = %v, want %v", c.q, got, c.want)
		}
	}

	v, err := e.tracker.GetTracker(ctx, TrackerQuery{Status: StatusOffer})
	if err != nil {
		t.Fatal(err)
	}
	if v.Jobs == nil || v.Total != 4 || v.NoResponseDays != DefaultNoResponseDays || len(v.Counts) != len(TrackerStatuses) {
		t.Fatalf("view = %+v", v)
	}
	want := map[PostingStatus]int{StatusShortlisted: 2, StatusApplied: 1, StatusInterviewing: 1}
	for i, c := range v.Counts {
		if c.Status != TrackerStatuses[i] || c.Count != want[c.Status] {
			t.Errorf("count %d = %+v", i, c)
		}
	}

	if _, err := e.tracker.GetTracker(ctx, TrackerQuery{Status: StatusFound}); err == nil {
		t.Error("found was accepted as a tracker status")
	}
	if _, err := e.tracker.GetTracker(ctx, TrackerQuery{Sort: "salary"}); err == nil {
		t.Error("an unknown sort was accepted")
	}
}

func TestNoResponseSuggestion(t *testing.T) {
	e := newTrackerEnv(t)
	ctx := context.Background()
	e.ingest(t, false, trackPost("t:1", "Initech", "Go Developer", "Services."))
	id := e.shortlist(t, "t:1")
	suggest := func(at time.Duration) TrackedJob {
		t.Helper()
		e.at(at)
		d := e.job(t, id)
		v, err := e.tracker.GetTracker(ctx, TrackerQuery{})
		if err != nil || len(v.Jobs) != 1 || v.Jobs[0] != d.Job {
			t.Fatalf("tracker row = %+v, detail %+v, %v", v.Jobs, d.Job, err)
		}
		return d.Job
	}

	// Only an applied job is suggested, however long it waits.
	if j := suggest(day(40)); j.SuggestNoResponse || j.DaysSinceChange != 40 {
		t.Errorf("shortlisted job = %+v", j)
	}
	e.at(0)
	e.setStatus(t, id, StatusApplied)
	if j := suggest(day(21) - time.Minute); j.SuggestNoResponse || j.DaysSinceChange != 20 {
		t.Errorf("a day early = %+v", j)
	}
	if j := suggest(day(21)); !j.SuggestNoResponse || j.DaysSinceChange != 21 {
		t.Errorf("after the window = %+v", j)
	}

	// The window follows the setting.
	settings := &SettingsService{q: e.postings.q}
	if err := settings.SetNoResponseDays(ctx, 14); err != nil {
		t.Fatal(err)
	}
	if j := suggest(day(13)); j.SuggestNoResponse {
		t.Errorf("13 days into a 14-day window = %+v", j)
	}
	if j := suggest(day(14)); !j.SuggestNoResponse {
		t.Errorf("14 days into a 14-day window = %+v", j)
	}
	if v, _ := e.tracker.GetTracker(ctx, TrackerQuery{}); v.NoResponseDays != 14 {
		t.Errorf("window = %d", v.NoResponseDays)
	}

	// Dismissing hides it for another full window.
	e.at(day(15))
	d, err := e.tracker.DismissNoResponse(ctx, id)
	if err != nil || d.Job.SuggestNoResponse || d.Job.Status != StatusApplied || len(d.History) != 2 {
		t.Fatalf("dismiss = %+v, %v", d, err)
	}
	if j := suggest(day(15 + 13)); j.SuggestNoResponse || j.DaysSinceChange != 28 {
		t.Errorf("after dismissing = %+v", j)
	}
	if j := suggest(day(15 + 14)); !j.SuggestNoResponse {
		t.Errorf("a window after dismissing = %+v", j)
	}

	// A new status clears the dismissal and restarts the clock.
	e.at(day(30))
	e.setStatus(t, id, StatusInterviewing)
	if j := suggest(day(60)); j.SuggestNoResponse {
		t.Errorf("interviewing job = %+v", j)
	}
	e.at(day(60))
	e.setStatus(t, id, StatusApplied)
	var dismissed sql.NullString
	if err := e.conn.QueryRow("SELECT no_response_dismissed_at FROM postings WHERE id = ?", id).Scan(&dismissed); err != nil || dismissed.Valid {
		t.Errorf("dismissal after a status change = %v, %v", dismissed, err)
	}
	if j := suggest(day(73)); j.SuggestNoResponse {
		t.Errorf("13 days after applying again = %+v", j)
	}
	if j := suggest(day(74)); !j.SuggestNoResponse {
		t.Errorf("14 days after applying again = %+v", j)
	}

	if _, err := e.tracker.DismissNoResponse(ctx, 9999); err == nil {
		t.Error("dismissed for an unknown posting")
	}
}

func TestSetJobStatus(t *testing.T) {
	e := newTrackerEnv(t)
	ctx := context.Background()
	e.ingest(t, false,
		trackPost("t:1", "Globex", "Platform Engineer", "Platforms."),
		trackPost("t:2", "Globex", "Office Clerk", "File things."))
	id := e.shortlist(t, "t:1")

	e.at(day(2))
	d := e.setStatus(t, id, StatusApplied)
	if d.Job.Status != StatusApplied || d.Job.StatusChangedAt != "2026-11-04T09:00:00Z" || d.Job.DaysSinceChange != 0 {
		t.Errorf("applied = %+v", d.Job)
	}
	// The same status again logs nothing and keeps the time.
	e.at(day(5))
	if d := e.setStatus(t, id, StatusApplied); d.Job.StatusChangedAt != "2026-11-04T09:00:00Z" || len(d.History) != 2 || d.Job.DaysSinceChange != 3 {
		t.Errorf("same status = %+v", d)
	}
	// Any order is allowed, and every change is logged oldest first.
	e.at(day(6))
	e.setStatus(t, id, StatusOffer)
	e.at(day(7))
	d = e.setStatus(t, id, StatusReady)
	want := []StatusChange{
		{StatusShortlisted, "2026-11-02T09:00:00Z"}, {StatusApplied, "2026-11-04T09:00:00Z"},
		{StatusOffer, "2026-11-08T09:00:00Z"}, {StatusReady, "2026-11-09T09:00:00Z"},
	}
	if !slices.Equal(d.History, want) || d.Job.ShortlistedAt != "2026-11-02T09:00:00Z" {
		t.Errorf("history = %+v", d.History)
	}
	for _, st := range TrackerStatuses {
		if d := e.setStatus(t, id, st); d.Job.Status != st {
			t.Errorf("set %s = %+v", st, d.Job)
		}
	}

	for _, bad := range []PostingStatus{StatusFound, StatusFilteredOut, StatusNeedsYourCall, "made_up"} {
		if _, err := e.tracker.SetJobStatus(ctx, id, bad); err == nil {
			t.Errorf("a job was moved to %q", bad)
		}
	}
	if _, err := e.tracker.SetJobStatus(ctx, e.id(t, "t:2"), StatusApplied); err == nil {
		t.Error("an untracked posting was moved to applied")
	}
	if _, err := e.tracker.SetJobStatus(ctx, 9999, StatusApplied); err == nil {
		t.Error("an unknown posting was moved to applied")
	}
}

func TestRemoveFromTrackerReturnsToTheRules(t *testing.T) {
	e := newTrackerEnv(t)
	ctx := context.Background()
	e.ingest(t, false,
		trackPost("t:1", "Globex", "Senior Platform Engineer", "Platforms."),
		trackPost("t:2", "Initech", "Go Developer", "Services."))
	senior := e.shortlist(t, "t:1")
	dev := e.shortlist(t, "t:2")
	e.setStatus(t, dev, StatusApplied)

	// A rule that would hide the senior job leaves it tracked.
	if _, err := e.rules.AddRule(ctx, RuleInput{Kind: RuleTitleExclude, Value: "senior"}); err != nil {
		t.Fatal(err)
	}
	if d := e.job(t, senior); d.Job.Status != StatusShortlisted {
		t.Fatalf("a rule moved a tracked job to %s", d.Job.Status)
	}

	if err := e.tracker.RemoveFromTracker(ctx, senior); err != nil {
		t.Fatal(err)
	}
	if err := e.tracker.RemoveFromTracker(ctx, dev); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int64]PostingStatus{senior: StatusFilteredOut, dev: StatusFound} {
		d, err := e.postings.GetPosting(ctx, id)
		if err != nil || d.Summary.Status != want || !d.Summary.CanShortlist {
			t.Errorf("removed job %d = %+v, %v; want %s", id, d.Summary, err, want)
		}
		if _, err := e.tracker.GetTrackedJob(ctx, id); err == nil {
			t.Errorf("removed job %d is still tracked", id)
		}
		var changes int
		var tracked sql.NullString
		var snap sql.NullInt64
		if err := e.conn.QueryRow(`SELECT (SELECT count(*) FROM status_changes WHERE posting_id = p.id),
			COALESCE(p.shortlisted_at, p.status_changed_at, p.no_response_dismissed_at), p.snapshot_version_id
			FROM postings p WHERE p.id = ?`, id).Scan(&changes, &tracked, &snap); err != nil {
			t.Fatal(err)
		}
		if changes != 0 || tracked.Valid || snap.Valid {
			t.Errorf("removed job %d keeps %d changes, %v, %v", id, changes, tracked, snap)
		}
	}
	if v, _ := e.tracker.GetTracker(ctx, TrackerQuery{}); v.Total != 0 || len(v.Jobs) != 0 {
		t.Errorf("tracker after removing = %+v", v)
	}
	if err := e.tracker.RemoveFromTracker(ctx, dev); err == nil {
		t.Error("a job was removed twice")
	}

	// Shortlisting it again starts a fresh history.
	e.at(day(9))
	e.shortlist(t, "t:2")
	if d := e.job(t, dev); len(d.History) != 1 || d.Job.ShortlistedAt != "2026-11-11T09:00:00Z" {
		t.Errorf("shortlisted again = %+v", d)
	}
}

// Rule re-runs and new text never move a tracked job's status.
func TestTrackedStatusesSurviveTheRules(t *testing.T) {
	e := newTrackerEnv(t)
	ctx := context.Background()
	var posts []sources.Posting
	for i, st := range TrackerStatuses {
		posts = append(posts, trackPost("t:"+string(st), "Acme Robotics", "Engineer "+string(rune('A'+i)), "Robots."))
	}
	e.ingest(t, false, posts...)
	ids := map[PostingStatus]int64{}
	for _, st := range TrackerStatuses {
		ids[st] = e.shortlist(t, "t:"+string(st))
		e.setStatus(t, ids[st], st)
	}
	check := func(when string) {
		t.Helper()
		for st, id := range ids {
			if d := e.job(t, id); d.Job.Status != st {
				t.Errorf("%s: %s job is now %s", when, st, d.Job.Status)
			}
		}
	}
	if _, err := e.rules.AddRule(ctx, RuleInput{Kind: RuleTitleExclude, Value: "engineer"}); err != nil {
		t.Fatal(err)
	}
	check("after Refilter")
	for _, id := range ids {
		if err := e.postings.store.Rejudge(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	check("after Rejudge")
	for i := range posts {
		posts[i].Description = "Robots, now with more robots."
	}
	e.ingest(t, false, posts...)
	check("after an edit")
}

// The snapshot keeps the text as shortlisted through edits and closing.
func TestSnapshotSurvivesEditsAndClosing(t *testing.T) {
	e := newTrackerEnv(t)
	ctx := context.Background()
	e.ingest(t, false, trackPost("t:1", "Initech", "Go Developer", "Write services in Go."))
	id := e.shortlist(t, "t:1")
	before := e.job(t, id).Snapshot

	e.ingest(t, false, trackPost("t:1", "Initech", "Senior Go Developer", "Write and run services in Go."))
	d := e.job(t, id)
	if d.Snapshot != before || d.Job.Title != "Senior Go Developer" || d.Job.Closed {
		t.Errorf("after an edit: snapshot %+v (was %+v), job %+v", d.Snapshot, before, d.Job)
	}
	e.ingest(t, true) // the board no longer lists it
	d = e.job(t, id)
	if d.Snapshot != before || !d.Job.Closed || d.Job.Status != StatusShortlisted {
		t.Errorf("after closing: snapshot %+v, job %+v", d.Snapshot, d.Job)
	}
	if v, _ := e.tracker.GetTracker(ctx, TrackerQuery{}); len(v.Jobs) != 1 || !v.Jobs[0].Closed {
		t.Errorf("closed job in the tracker = %+v", v.Jobs)
	}

	// If the snapshot version is somehow gone, the latest text stands in.
	if _, err := e.conn.Exec("UPDATE postings SET snapshot_version_id = 99999 WHERE id = ?", id); err != nil {
		t.Fatal(err)
	}
	if d := e.job(t, id); d.Snapshot.Title != "Senior Go Developer" || d.Snapshot.Description != "Write and run services in Go." {
		t.Errorf("fallback snapshot = %+v", d.Snapshot)
	}
}

// TestTrackedDuplicateStaysListed: a later copy that hides a tracked job as
// a duplicate does not take it out of the user's tracker.
func TestTrackedDuplicateStaysListed(t *testing.T) {
	e := newTrackerEnv(t)
	e.ingest(t, false, trackPost("t:a", "Acme Robotics", "Backend Engineer", "Robots."), trackPost("t:b", "Globex", "Go Developer", "Services."))
	a := e.shortlist(t, "t:a")
	if _, err := e.conn.Exec("UPDATE postings SET duplicate_of = ? WHERE id = ?", e.id(t, "t:b"), a); err != nil {
		t.Fatal(err)
	}
	v, err := e.tracker.GetTracker(context.Background(), TrackerQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if v.Total != 1 || len(v.Jobs) != 1 || v.Jobs[0].PostingID != a || v.Counts[0].Count != 1 {
		t.Errorf("tracker = %+v, want the tracked duplicate listed and counted", v)
	}
}
