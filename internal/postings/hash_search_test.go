package postings

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/DingVersion3/zelverra/internal/sources"
)

// Stored postings must keep their hashes, or every one would look edited.
func TestContentHashUnchangedForOrdinaryPostings(t *testing.T) {
	p := sources.Posting{Company: "Bolt Grocers", Title: " Night  Stocker", Locations: []string{"Reno, NV", "Austin, TX"}, Description: "Stock shelves.\nLift 40 lb."}
	h := sha256.New()
	for _, part := range []string{"bolt grocers", "night stocker", "austin, tx|reno, nv", "stock shelves. lift 40 lb."} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	if got, want := ContentHash(p), hex.EncodeToString(h.Sum(nil)); got != want {
		t.Errorf("hash changed: %s, want %s", got, want)
	}
}

func TestContentHashFieldBoundaries(t *testing.T) {
	pairs := [][2]sources.Posting{
		{{Company: "Acme\x00Night", Title: "Stocker"}, {Company: "Acme", Title: "Night\x00Stocker"}},
		{{Locations: []string{"Austin|Boston", "Chicago"}}, {Locations: []string{"Austin", "Boston|Chicago"}}},
		{{Locations: []string{`a\|b`}}, {Locations: []string{`a\`, "b"}}},
	}
	for _, pr := range pairs {
		if ContentHash(pr[0]) == ContentHash(pr[1]) {
			t.Errorf("%+v and %+v hash the same", pr[0], pr[1])
		}
	}
}

func TestSearchFoldsUnicodeAndIgnoresNUL(t *testing.T) {
	s, conn, _ := setup(t)
	ctx := context.Background()
	src := addSource(t, conn, "feed", `{"url":"https://feed.example.com/rss"}`)
	if _, err := s.Ingest(ctx, src, sources.Result{Postings: []sources.Posting{
		job("feed:abc:1", "ÉCOLE Teacher", "Teach."), job("feed:abc:2", "Night Stocker", "Stock."),
	}}); err != nil {
		t.Fatal(err)
	}
	for search, want := range map[string]int{"école": 1, "É": 1, "\x00": 2, "\x00stocker": 1, strings.Repeat("\x00", 3) + "zzz": 0} {
		if _, n, err := s.List(ctx, Query{Search: search}); err != nil || n != want {
			t.Errorf("search %q: %d results (err %v), want %d", search, n, err, want)
		}
	}
}
