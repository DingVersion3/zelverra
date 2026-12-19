package postings

import (
	"context"
	"testing"
	"time"

	"github.com/DingVersion3/zelverra/internal/dbtime"
	"github.com/DingVersion3/zelverra/internal/sources"
)

// unreadableDates are posted dates a source can send that Go reads but the
// stored layout cannot read back.
func unreadableDates(t *testing.T) map[string]time.Time {
	t.Helper()
	// Lever's createdAt is milliseconds since 1970; this one is year
	// 146140482.
	lever := time.UnixMilli(4611686018427387904).UTC()
	// RFC 3339 year 0 an hour east of UTC is year -1 in UTC.
	yearZero, err := time.Parse(time.RFC3339, "0000-01-01T00:00:00+01:00")
	if err != nil {
		t.Fatal(err)
	}
	for name, d := range map[string]time.Time{"lever": lever, "year zero": yearZero} {
		if _, err := dbtime.Parse(dbtime.Format(d)); err == nil {
			t.Fatalf("%s: %s reads back; the test no longer covers an unreadable date", name, dbtime.Format(d))
		}
	}
	return map[string]time.Time{"lever": lever, "year zero": yearZero}
}

func TestPlausiblePostedAt(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		in   time.Time
		keep bool
	}{
		{"zero", time.Time{}, true},
		{"last month", now.AddDate(0, -1, 0), true},
		{"1970", time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC), true},
		{"1969", time.Date(1969, 12, 31, 23, 59, 59, 0, time.UTC), false},
		{"year 1 in UTC", time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC), false},
		{"tomorrow", now.Add(23 * time.Hour), true},
		{"a day ahead exactly", now.Add(postedSlack), true},
		{"past a day ahead", now.Add(postedSlack + time.Second), false},
		{"far future", time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC), false},
		{"1970 east of UTC", time.Date(1970, 1, 1, 0, 30, 0, 0, time.FixedZone("x", 3600)), false},
	}
	for _, c := range cases {
		got := plausiblePostedAt(c.in, now)
		if c.keep && !got.Equal(c.in) {
			t.Errorf("%s: got %v, want %v kept", c.name, got, c.in)
		}
		if !c.keep && !got.IsZero() {
			t.Errorf("%s: got %v, want unknown", c.name, got)
		}
	}
	for name, d := range unreadableDates(t) {
		if got := plausiblePostedAt(d, now); !got.IsZero() {
			t.Errorf("%s: got %v, want unknown", name, got)
		}
	}
}

// A posted date the stored layout cannot read back is stored as unknown,
// both for a new posting and for an edit of one already stored.
func TestUnreadablePostedDateIsStoredAsUnknown(t *testing.T) {
	ctx := context.Background()
	s, conn, now := setup(t)
	src := addSource(t, conn, "lever", "acme")
	for name, d := range unreadableDates(t) {
		key := "lever:acme:" + name
		p := job(key, "Robot Wrangler", "Wrangle robots.")
		p.PostedAt = d
		if _, err := s.Ingest(ctx, src, sources.Result{Postings: []sources.Posting{p}}); err != nil {
			t.Fatalf("%s: ingest: %v", name, err)
		}
		row, err := s.q.GetPostingByKey(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		if row.PostedAt.Valid {
			t.Errorf("%s: new posting stored posted date %q, want none", name, row.PostedAt.String)
		}

		// A readable date first, then an edit with an unreadable one.
		p.PostedAt = now.AddDate(0, 0, -3)
		p.Description = "Wrangle robots, now with lassos."
		if _, err := s.Ingest(ctx, src, sources.Result{Postings: []sources.Posting{p}}); err != nil {
			t.Fatal(err)
		}
		if row, _ = s.q.GetPostingByKey(ctx, key); !row.PostedAt.Valid {
			t.Fatalf("%s: a real posted date was not stored", name)
		}
		p.PostedAt = d
		p.Description = "Wrangle robots, lassos provided."
		if _, err := s.Ingest(ctx, src, sources.Result{Postings: []sources.Posting{p}}); err != nil {
			t.Fatal(err)
		}
		if row, _ = s.q.GetPostingByKey(ctx, key); row.PostedAt.Valid {
			t.Errorf("%s: edited posting stored posted date %q, want none", name, row.PostedAt.String)
		}
	}

	// A plausible date is kept as it is.
	p := job("lever:acme:ok", "Robot Tuner", "Tune robots.")
	p.PostedAt = now.AddDate(0, 0, -10)
	if _, err := s.Ingest(ctx, src, sources.Result{Postings: []sources.Posting{p}}); err != nil {
		t.Fatal(err)
	}
	row, err := s.q.GetPostingByKey(ctx, "lever:acme:ok")
	if err != nil {
		t.Fatal(err)
	}
	if want := dbtime.Format(p.PostedAt); row.PostedAt.String != want {
		t.Errorf("posted date %q, want %q", row.PostedAt.String, want)
	}
}
