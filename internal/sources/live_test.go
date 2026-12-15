//go:build live

// Live tests call the real public APIs. They are not run in CI. Run them by
// hand to check an adapter still matches its source's format:
//
//	go test -tags live -run Live -v ./internal/sources/
//
// Adzuna and USAJOBS need keys, read from the environment and skipped when
// unset: ZELVERRA_ADZUNA_APP_ID, ZELVERRA_ADZUNA_APP_KEY,
// ZELVERRA_USAJOBS_KEY, ZELVERRA_USAJOBS_EMAIL.
package sources

import (
	"context"
	"os"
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

func TestLiveLever(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	res, err := (&Lever{c: NewClient()}).Fetch(ctx, Config{"board": "palantir", "company": "Palantir"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkLive(t, res)
}

func TestLiveAshby(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	res, err := (&Ashby{c: NewClient()}).Fetch(ctx, Config{"board": "ramp", "company": "Ramp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkLive(t, res)
}

func TestLiveAdzuna(t *testing.T) {
	id, key := os.Getenv("ZELVERRA_ADZUNA_APP_ID"), os.Getenv("ZELVERRA_ADZUNA_APP_KEY")
	if id == "" || key == "" {
		t.Skip("set ZELVERRA_ADZUNA_APP_ID and ZELVERRA_ADZUNA_APP_KEY")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	res, err := (&Adzuna{c: NewClient()}).Fetch(ctx, Config{"what": "cashier", "country": "us"}, Credentials{"app_id": id, "app_key": key})
	if err != nil {
		t.Fatal(err)
	}
	checkLive(t, res)
}

func TestLiveUSAJobs(t *testing.T) {
	key, email := os.Getenv("ZELVERRA_USAJOBS_KEY"), os.Getenv("ZELVERRA_USAJOBS_EMAIL")
	if key == "" || email == "" {
		t.Skip("set ZELVERRA_USAJOBS_KEY and ZELVERRA_USAJOBS_EMAIL")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	res, err := (&USAJobs{c: NewClient()}).Fetch(ctx, Config{"keyword": "registered nurse"}, Credentials{"api_key": key, "email": email})
	if err != nil {
		t.Fatal(err)
	}
	checkLive(t, res)
}

func TestLiveFeed(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	// We Work Remotely publishes a public RSS feed of remote jobs.
	res, err := NewFeed(NewClient()).Fetch(ctx, Config{"url": "https://weworkremotely.com/remote-jobs.rss"}, nil)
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
