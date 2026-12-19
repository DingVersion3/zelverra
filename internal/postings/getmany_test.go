package postings

import (
	"context"
	"reflect"
	"testing"
)

// GetMany reads several postings as Get reads each one, in the order asked
// for, leaving out ids with no posting.
func TestGetManyMatchesGet(t *testing.T) {
	ctx := context.Background()
	s, conn, _ := setup(t)
	src := addSource(t, conn, "greenhouse", `{"board":"acme"}`)
	var ids []int64
	for _, k := range []string{"a", "b", "c"} {
		id, err := s.Upsert(ctx, src, job(k, "Clerk "+k, "File things."))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	noSource, err := s.Upsert(ctx, 0, job("d", "Clerk d", "File things."))
	if err != nil {
		t.Fatal(err)
	}
	// Phrases of the current text count; those of an old text do not.
	p, _ := s.q.GetPosting(ctx, ids[1])
	for _, ph := range []struct{ phrase, hash string }{{"talent community", p.ContentHash}, {"general application", p.ContentHash}, {"evergreen role", "an old text"}} {
		if _, err := conn.Exec(`INSERT INTO evergreen_signals (posting_id, phrase, content_hash, created_at) VALUES (?, ?, ?, '2026-12-01T00:00:00.000Z')`,
			ids[1], ph.phrase, ph.hash); err != nil {
			t.Fatal(err)
		}
	}

	ask := []int64{ids[2], noSource, 9999, ids[0], ids[1]}
	got, err := s.GetMany(ctx, ask)
	if err != nil {
		t.Fatal(err)
	}
	want := []int64{ids[2], noSource, ids[0], ids[1]}
	if len(got) != len(want) {
		t.Fatalf("got %d rows, want %d", len(got), len(want))
	}
	for i, id := range want {
		one, err := s.Get(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got[i], one) {
			t.Errorf("row %d: GetMany %+v, Get %+v", i, got[i], one)
		}
	}
	if !got[3].Evergreen || !equal(got[3].EvergreenPhrases, []string{"talent community", "general application"}) {
		t.Errorf("phrases = %v", got[3].EvergreenPhrases)
	}
	if got[0].SourceName == "" || got[1].SourceName != "" {
		t.Errorf("source names = %q, %q", got[0].SourceName, got[1].SourceName)
	}
	if rows, err := s.GetMany(ctx, nil); err != nil || rows == nil || len(rows) != 0 {
		t.Errorf("no ids = %v, %v", rows, err)
	}
}
