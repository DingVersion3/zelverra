//go:build live

// Live tests call the real public APIs. They are not run in CI. Run them by
// hand to check an adapter still matches its source's format:
//
//	go test -tags live -run Live -v ./internal/sources/
package sources

import (
	"context"
	"testing"
	"time"
)

func TestLiveGreenhouse(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	g := &Greenhouse{c: NewClient()}
	res, err := g.Fetch(ctx, Config{"board": "gitlab", "company": "GitLab"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkLive(t, res)
}

func checkLive(t *testing.T, res Result) {
	t.Helper()
	if len(res.Postings) == 0 {
		t.Fatal("no postings returned")
	}
	empty := 0
	for _, p := range res.Postings {
		if p.Key == "" || p.Title == "" || p.Company == "" || p.URL == "" {
			t.Errorf("incomplete posting: %+v", p)
		}
		if p.Description == "" {
			empty++
		}
	}
	if empty > len(res.Postings)/10 {
		t.Errorf("%d of %d postings have no text", empty, len(res.Postings))
	}
	p := res.Postings[0]
	t.Logf("%d postings; first: %q at %s, %v %v, posted %s, %d chars of text",
		len(res.Postings), p.Title, p.Company, p.Locations, p.WorkModes, p.PostedAt.Format(time.DateOnly), len(p.Description))
}
