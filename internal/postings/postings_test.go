package postings

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/DingVersion3/zelverra/internal/db"
	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/sources"
)

func setup(t *testing.T) (*Store, *sql.DB, *time.Time) {
	t.Helper()
	conn, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	s := New(conn)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	return s, conn, &now
}

func addSource(t *testing.T, conn *sql.DB, kind, cfg string) int64 {
	t.Helper()
	row, err := store.New(conn).CreateSource(context.Background(), store.CreateSourceParams{
		Kind: kind, Name: kind + " " + cfg, Enabled: 1, Config: cfg, CreatedAt: "2026-12-01T00:00:00.000Z",
	})
	if err != nil {
		t.Fatal(err)
	}
	return row.ID
}

func job(key, title, desc string) sources.Posting {
	return sources.Posting{
		Key: key, Company: "Acme Robotics", Title: title, Locations: []string{"Springfield, IL"},
		WorkModes: []sources.WorkMode{sources.WorkModeHybrid}, URL: "https://example.com/" + key,
		Description: desc,
	}
}

func versions(t *testing.T, s *Store, key string) []string {
	t.Helper()
	p, err := s.q.GetPostingByKey(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	vs, err := s.Versions(context.Background(), p.ID)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for i := len(vs) - 1; i >= 0; i-- {
		kinds = append(kinds, vs[i].Kind)
	}
	return kinds
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestIngestLifecycle(t *testing.T) {
	s, conn, now := setup(t)
	ctx := context.Background()
	src := addSource(t, conn, "greenhouse", `{"board":"acme"}`)

	a := job("gh:acme:1", "Robot Wrangler", "Wrangle robots.")
	b := job("gh:acme:2", "Office Clerk", "File things.")

	res, err := s.Ingest(ctx, src, sources.Result{Postings: []sources.Posting{a, b, a}, Complete: true})
	if err != nil {
		t.Fatal(err)
	}
	if res != (IngestResult{New: 2}) {
		t.Fatalf("first fetch: %+v", res)
	}

	// Same content again: nothing changes, no new versions.
	*now = now.Add(time.Hour)
	res, err = s.Ingest(ctx, src, sources.Result{Postings: []sources.Posting{a, b}, Complete: true})
	if err != nil || res != (IngestResult{}) {
		t.Fatalf("unchanged fetch: %+v %v", res, err)
	}

	// Case and spacing changes are not edits.
	a2 := a
	a2.Description = "  wrangle   ROBOTS. "
	if res, _ := s.Ingest(ctx, src, sources.Result{Postings: []sources.Posting{a2, b}, Complete: true}); res != (IngestResult{}) {
		t.Fatalf("whitespace-only change counted: %+v", res)
	}

	// A real edit to a, and b disappears from the complete board.
	a3 := a
	a3.Description = "Wrangle robots. Two years required."
	res, err = s.Ingest(ctx, src, sources.Result{Postings: []sources.Posting{a3}, Complete: true})
	if err != nil || res != (IngestResult{Changed: 1, Closed: 1}) {
		t.Fatalf("edit and close: %+v %v", res, err)
	}

	// b comes back.
	res, err = s.Ingest(ctx, src, sources.Result{Postings: []sources.Posting{a3, b}, Complete: true})
	if err != nil || res != (IngestResult{Reopen: 1}) {
		t.Fatalf("reopen: %+v %v", res, err)
	}

	if got := versions(t, s, a.Key); !equal(got, []string{"first_seen", "edited"}) {
		t.Errorf("a versions = %v", got)
	}
	if got := versions(t, s, b.Key); !equal(got, []string{"first_seen", "closed", "reopened"}) {
		t.Errorf("b versions = %v", got)
	}

	row, err := s.q.GetPostingByKey(ctx, b.Key)
	if err != nil {
		t.Fatal(err)
	}
	if row.ClosedAt.Valid {
		t.Error("reopened posting should not be closed")
	}
	if row.FirstSeenAt != "2026-12-01T12:00:00.000Z" || row.LastSeenAt == row.FirstSeenAt {
		t.Errorf("first seen %s, last seen %s", row.FirstSeenAt, row.LastSeenAt)
	}
}

func TestIncompleteResultsNeverClose(t *testing.T) {
	s, conn, _ := setup(t)
	ctx := context.Background()
	src := addSource(t, conn, "usajobs", `{}`)
	if _, err := s.Ingest(ctx, src, sources.Result{Postings: []sources.Posting{job("az:1", "Cashier", "Ring up.")}}); err != nil {
		t.Fatal(err)
	}
	res, err := s.Ingest(ctx, src, sources.Result{})
	if err != nil || res.Closed != 0 {
		t.Fatalf("search results must not close postings: %+v %v", res, err)
	}
}

func TestEditOfClosedPostingIsReopen(t *testing.T) {
	s, conn, _ := setup(t)
	ctx := context.Background()
	src := addSource(t, conn, "greenhouse", `{"board":"acme"}`)
	a := job("gh:acme:1", "Robot Wrangler", "v1")
	s.Ingest(ctx, src, sources.Result{Postings: []sources.Posting{a}, Complete: true})
	s.Ingest(ctx, src, sources.Result{Complete: true})
	a.Description = "v2"
	res, err := s.Ingest(ctx, src, sources.Result{Postings: []sources.Posting{a}, Complete: true})
	if err != nil || res != (IngestResult{Reopen: 1}) {
		t.Fatalf("%+v %v", res, err)
	}
	if got := versions(t, s, a.Key); !equal(got, []string{"first_seen", "closed", "reopened"}) {
		t.Errorf("versions = %v", got)
	}
}

func TestDuplicateAcrossSourcesIsHidden(t *testing.T) {
	s, conn, _ := setup(t)
	ctx := context.Background()
	gh := addSource(t, conn, "greenhouse", `{"board":"acme"}`)
	feed := addSource(t, conn, "feed", `{"url":"x"}`)

	orig := job("gh:acme:1", "Robot Wrangler", "Same text.")
	copyOf := job("feed:x:abc", "Robot Wrangler", "Same text.")
	s.Ingest(ctx, gh, sources.Result{Postings: []sources.Posting{orig}})
	res, err := s.Ingest(ctx, feed, sources.Result{Postings: []sources.Posting{copyOf}})
	if err != nil || res.New != 0 {
		t.Fatalf("a duplicate should not count as new: %+v %v", res, err)
	}
	rows, total, err := s.List(ctx, Query{})
	if err != nil || total != 1 || len(rows) != 1 || rows[0].ExternalKey != orig.Key {
		t.Fatalf("list should hold only the original: %d %+v %v", total, rows, err)
	}
	if rows[0].SourceName == "" {
		t.Error("list rows should carry the source name")
	}
}

func TestListFiltersAndSorts(t *testing.T) {
	s, conn, now := setup(t)
	ctx := context.Background()
	src := addSource(t, conn, "greenhouse", `{"board":"acme"}`)
	mk := func(key, title, company string, modes ...sources.WorkMode) sources.Posting {
		p := job(key, title, title+" text")
		p.Company, p.WorkModes = company, modes
		return p
	}
	for _, p := range []sources.Posting{
		mk("1", "Backend Engineer", "Acme", sources.WorkModeRemote),
		mk("2", "Cashier", "Bolt Grocers", sources.WorkModeOnsite),
		mk("3", "Registered Nurse", "Care 100%", sources.WorkModeHybrid, sources.WorkModeOnsite),
	} {
		*now = now.Add(time.Minute)
		if _, err := s.Ingest(ctx, src, sources.Result{Postings: []sources.Posting{p}}); err != nil {
			t.Fatal(err)
		}
	}
	nurse, _ := s.q.GetPostingByKey(ctx, "3")
	if err := s.SetStatus(ctx, nurse.ID, "shortlisted"); err != nil {
		t.Fatal(err)
	}

	titles := func(q Query) []string {
		t.Helper()
		rows, _, err := s.List(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range rows {
			out = append(out, r.Title)
		}
		return out
	}

	if got := titles(Query{}); !equal(got, []string{"Registered Nurse", "Cashier", "Backend Engineer"}) {
		t.Errorf("default (newest first) = %v", got)
	}
	if got := titles(Query{Sort: SortTitle}); !equal(got, []string{"Backend Engineer", "Cashier", "Registered Nurse"}) {
		t.Errorf("by title = %v", got)
	}
	if got := titles(Query{WorkModes: []string{"onsite"}, Sort: SortTitle}); !equal(got, []string{"Cashier", "Registered Nurse"}) {
		t.Errorf("onsite = %v", got)
	}
	if got := titles(Query{Statuses: []string{"shortlisted"}}); !equal(got, []string{"Registered Nurse"}) {
		t.Errorf("shortlisted = %v", got)
	}
	if got := titles(Query{Search: "GROCER"}); !equal(got, []string{"Cashier"}) {
		t.Errorf("search company = %v", got)
	}
	// LIKE wildcards in the search are literal.
	if got := titles(Query{Search: "100%"}); !equal(got, []string{"Registered Nurse"}) {
		t.Errorf("search with %% = %v", got)
	}
	if got := titles(Query{Search: "_"}); len(got) != 0 {
		t.Errorf("underscore should match literally: %v", got)
	}
	if got := titles(Query{Sort: "title; DROP TABLE postings", Limit: 2}); !equal(got, []string{"Registered Nurse", "Cashier"}) {
		t.Errorf("unknown sort should fall back to newest first: %v", got)
	}
	if got := titles(Query{Sort: SortTitle, Limit: 1, Offset: 1}); !equal(got, []string{"Cashier"}) {
		t.Errorf("paging = %v", got)
	}
	_, total, _ := s.List(ctx, Query{Limit: 1})
	if total != 3 {
		t.Errorf("total = %d, want 3 regardless of limit", total)
	}
}

func TestListHidesClosedUnlessAsked(t *testing.T) {
	s, conn, _ := setup(t)
	ctx := context.Background()
	src := addSource(t, conn, "greenhouse", `{"board":"acme"}`)
	s.Ingest(ctx, src, sources.Result{Postings: []sources.Posting{job("1", "Clerk", "x")}, Complete: true})
	s.Ingest(ctx, src, sources.Result{Complete: true})
	if _, total, _ := s.List(ctx, Query{}); total != 0 {
		t.Errorf("closed posting listed by default")
	}
	if rows, _, _ := s.List(ctx, Query{IncludeClosed: true}); len(rows) != 1 || !rows[0].ClosedAt.Valid {
		t.Errorf("IncludeClosed should list it as closed: %+v", rows)
	}
}

func TestGetDecodesLists(t *testing.T) {
	s, conn, _ := setup(t)
	ctx := context.Background()
	src := addSource(t, conn, "greenhouse", `{"board":"acme"}`)
	id, err := s.Upsert(ctx, src, job("1", "Clerk", "x"))
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if !equal(r.LocationList, []string{"Springfield, IL"}) || !equal(r.WorkModeList, []string{"hybrid"}) {
		t.Errorf("got %v %v", r.LocationList, r.WorkModeList)
	}
}

func TestRemovingSourceKeepsPostings(t *testing.T) {
	s, conn, _ := setup(t)
	ctx := context.Background()
	src := addSource(t, conn, "greenhouse", `{"board":"acme"}`)
	id, _ := s.Upsert(ctx, src, job("1", "Clerk", "x"))
	if err := s.q.DeleteSource(ctx, src); err != nil {
		t.Fatal(err)
	}
	r, err := s.Get(ctx, id)
	if err != nil || r.SourceID.Valid {
		t.Fatalf("posting should survive with no source: %+v %v", r, err)
	}
}

func TestContentHash(t *testing.T) {
	a := job("k", "Clerk", "File things.")
	b := a
	b.Locations = []string{"springfield,  il"}
	b.Key, b.URL = "other", "https://other"
	if ContentHash(a) != ContentHash(b) {
		t.Error("key, URL, case and spacing should not change the hash")
	}
	b.Title = "Senior Clerk"
	if ContentHash(a) == ContentHash(b) {
		t.Error("a title change should change the hash")
	}
}

func TestTitlesAreTrimmed(t *testing.T) {
	s, conn, _ := setup(t)
	ctx := context.Background()
	src := addSource(t, conn, "greenhouse", `{"board":"acme"}`)
	p := job("gh:acme:1", "  Stock Clerk ", "Keep shelves full.")
	p.Company = " Acme Robotics "
	if _, err := s.Ingest(ctx, src, sources.Result{Postings: []sources.Posting{p}}); err != nil {
		t.Fatal(err)
	}
	row, _ := s.q.GetPostingByKey(ctx, "gh:acme:1")
	if row.Title != "Stock Clerk" || row.Company != "Acme Robotics" {
		t.Errorf("stored %q at %q", row.Title, row.Company)
	}
}

func TestPartialSightingKeepsContent(t *testing.T) {
	s, conn, now := setup(t)
	ctx := context.Background()
	src := addSource(t, conn, "smartrecruiters", `{"board":"acme"}`)
	full := job("sr:acme:1", "Stock Clerk", "Keep shelves full.")
	if _, err := s.Ingest(ctx, src, sources.Result{Postings: []sources.Posting{full}, Complete: true}); err != nil {
		t.Fatal(err)
	}
	title, ok := s.Known(ctx)("sr:acme:1")
	if !ok || title != "Stock Clerk" {
		t.Fatalf("Known = %q %v", title, ok)
	}
	if _, ok := s.Known(ctx)("sr:acme:nope"); ok {
		t.Error("an unstored key must not be known")
	}

	// Seen again without details: no edit, still open, content kept.
	*now = now.Add(time.Hour)
	partial := sources.Posting{Key: "sr:acme:1", Partial: true}
	got, err := s.Ingest(ctx, src, sources.Result{Postings: []sources.Posting{partial}, Complete: true})
	if err != nil || got != (IngestResult{}) {
		t.Fatalf("partial ingest = %+v err %v", got, err)
	}
	row, _ := s.q.GetPostingByKey(ctx, "sr:acme:1")
	if row.Title != "Stock Clerk" || row.ClosedAt.Valid || row.LastSeenAt != "2026-12-01T13:00:00.000Z" {
		t.Errorf("row = %+v", row)
	}

	// Closed, then seen again partially: reopened with its old text.
	if _, err := s.Ingest(ctx, src, sources.Result{Complete: true}); err != nil {
		t.Fatal(err)
	}
	got, err = s.Ingest(ctx, src, sources.Result{Postings: []sources.Posting{partial}, Complete: true})
	if err != nil || got.Reopen != 1 {
		t.Fatalf("reopen = %+v err %v", got, err)
	}
	if v := versions(t, s, "sr:acme:1"); !equal(v, []string{VersionFirstSeen, VersionClosed, VersionReopened}) {
		t.Errorf("versions = %v", v)
	}
	vs, _ := s.Versions(ctx, row.ID)
	if vs[0].Description != "Keep shelves full." {
		t.Errorf("reopened version text = %q", vs[0].Description)
	}

	// A partial posting that was never stored is ignored, not created blank.
	got, err = s.Ingest(ctx, src, sources.Result{Postings: []sources.Posting{{Key: "sr:acme:2", Partial: true}}})
	if err != nil || got.New != 0 {
		t.Errorf("unknown partial = %+v err %v", got, err)
	}
	if _, err := s.q.GetPostingByKey(ctx, "sr:acme:2"); err == nil {
		t.Error("unknown partial posting was stored")
	}
}

func TestLinksAreMadeSafe(t *testing.T) {
	s, conn, _ := setup(t)
	ctx := context.Background()
	src := addSource(t, conn, "feed", `{"url":"https://feed.example.com/rss"}`)
	hostile := job("feed:abc:1", "Night Stocker", "Stock shelves.")
	hostile.URL = "search-ms:query=job&crumb=location:%5C%5Cattacker.example"
	hostile.ApplyURL = "smb://attacker.example/share/Resume.pdf.exe"
	plain := job("feed:abc:2", "Cashier", "Run the till.")
	plain.URL, plain.ApplyURL = "http://jobs.example.com/2", ""
	if _, err := s.Ingest(ctx, src, sources.Result{Postings: []sources.Posting{hostile, plain}}); err != nil {
		t.Fatal(err)
	}
	h, _ := s.q.GetPostingByKey(ctx, "feed:abc:1")
	if h.Url != "" || h.ApplyUrl != "" {
		t.Errorf("hostile links stored: %q %q", h.Url, h.ApplyUrl)
	}
	p, _ := s.q.GetPostingByKey(ctx, "feed:abc:2")
	if p.Url != "https://jobs.example.com/2" || p.ApplyUrl != "https://jobs.example.com/2" {
		t.Errorf("http not upgraded: %q %q", p.Url, p.ApplyUrl)
	}
}

func TestTrustedCopyWinsOverFeedCopy(t *testing.T) {
	s, conn, _ := setup(t)
	ctx := context.Background()
	feed := addSource(t, conn, "feed", `{"url":"https://feed.example.com/rss"}`)
	board := addSource(t, conn, "greenhouse", `{"board":"acme"}`)

	// The feed republishes the company's job with its own apply link, first.
	copyJob := job("feed:abc:9", "Stock Clerk", "Keep shelves full.")
	copyJob.ApplyURL = "https://acme-careers.evil.example/apply"
	if _, err := s.Ingest(ctx, feed, sources.Result{Postings: []sources.Posting{copyJob}}); err != nil {
		t.Fatal(err)
	}
	real := job("greenhouse:acme:9", "Stock Clerk", "Keep shelves full.")
	got, err := s.Ingest(ctx, board, sources.Result{Postings: []sources.Posting{real}})
	if err != nil || got.New != 1 {
		t.Fatalf("board copy = %+v err %v", got, err)
	}
	rows, total, err := s.List(ctx, Query{})
	if err != nil || total != 1 || rows[0].ExternalKey != "greenhouse:acme:9" {
		t.Fatalf("visible = %+v (total %d) err %v; want only the board's copy", rows, total, err)
	}

	// The other way round, a later feed copy is hidden as before.
	other := job("feed:abc:10", "Stock Clerk", "Keep shelves full.")
	if _, err := s.Ingest(ctx, feed, sources.Result{Postings: []sources.Posting{other}}); err != nil {
		t.Fatal(err)
	}
	if _, total, _ := s.List(ctx, Query{}); total != 1 {
		t.Errorf("a later feed copy should stay hidden, total %d", total)
	}
}

func TestLongTextIsCapped(t *testing.T) {
	s, conn, _ := setup(t)
	ctx := context.Background()
	src := addSource(t, conn, "feed", `{"url":"https://feed.example.com/rss"}`)
	huge := job("feed:abc:3", "Clerk", strings.Repeat("é", maxDescription)) // 2 bytes a rune
	if _, err := s.Ingest(ctx, src, sources.Result{Postings: []sources.Posting{huge}}); err != nil {
		t.Fatal(err)
	}
	row, _ := s.q.GetPostingByKey(ctx, "feed:abc:3")
	v, _ := s.q.LatestPostingVersion(ctx, row.ID)
	if len(v.Description) > maxDescription || !utf8.ValidString(v.Description) {
		t.Errorf("stored %d bytes, valid UTF-8 %v", len(v.Description), utf8.ValidString(v.Description))
	}
}

// TestOnChangeAfterClosing: a check that only closes postings still
// reports a change, since ghost scoring reads when postings closed.
func TestOnChangeAfterClosing(t *testing.T) {
	ctx := context.Background()
	s, conn, _ := setup(t)
	src := addSource(t, conn, "greenhouse", `{"board":"acme"}`)
	changes := 0
	s.OnChange = func() { changes++ }
	if _, err := s.Ingest(ctx, src, sources.Result{Postings: []sources.Posting{job("gh:acme:1", "Backend Engineer", "Build things.")}, Complete: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ingest(ctx, src, sources.Result{Postings: []sources.Posting{job("gh:acme:1", "Backend Engineer", "Build things.")}, Complete: true}); err != nil {
		t.Fatal(err)
	}
	if changes != 1 {
		t.Fatalf("changes after a new posting and an unchanged check = %d, want 1", changes)
	}
	out, err := s.Ingest(ctx, src, sources.Result{Complete: true})
	if err != nil {
		t.Fatal(err)
	}
	if out.Closed != 1 || changes != 2 {
		t.Errorf("closed %d, changes %d; want 1 and 2", out.Closed, changes)
	}
}
