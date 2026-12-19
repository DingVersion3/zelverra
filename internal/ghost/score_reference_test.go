package ghost

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"testing"
	"time"
)

// Every company and job in these tests is made up.

// timing turns on TestReferenceTiming, which runs the old n² scoring.
var timing = flag.Bool("timing", false, "log old and new ghost scoring times")

// score is Score with a context that never ends.
func score(ps []Posting, now time.Time, ageDays int, loc *time.Location) map[int64][]Signal {
	out, err := Score(context.Background(), ps, now, ageDays, loc)
	if err != nil {
		panic(err)
	}
	return out
}

// refScore is the straightforward scoring Score replaced: each posting
// looks at every posting of its role, so a role group of n postings takes
// n² steps. It is kept as the reference the fast one must agree with.
func refScore(ps []Posting, now time.Time, ageDays int, loc *time.Location) map[int64][]Signal {
	groups := map[string][]*Posting{}
	locKeys := make(map[int64]string, len(ps))
	for i := range ps {
		p := &ps[i]
		k := RoleKey(p.Company, p.Title)
		groups[k] = append(groups[k], p)
		locKeys[p.ID] = locationKey(p.Locations)
	}
	out := map[int64][]Signal{}
	for _, g := range groups {
		sort.Slice(g, func(i, j int) bool { return earlier(g[i], g[j]) })
		yearRound, span := yearRound(g)
		for _, p := range g {
			var sigs []Signal
			if s, ok := ageSignal(p, now, ageDays); ok {
				sigs = append(sigs, s)
			}
			if s, ok := refRepostSignal(p, g, locKeys, loc); ok {
				sigs = append(sigs, s)
			}
			if s, ok := refComebackSignal(p, g, locKeys); ok {
				sigs = append(sigs, s)
			}
			if yearRound {
				sigs = append(sigs, Signal{Kind: KindYearRound, Points: YearRoundPoints,
					Detail: fmt.Sprintf("This role has been open across %d days", span)})
			}
			if len(sigs) > 0 {
				sort.SliceStable(sigs, func(i, j int) bool { return sigs[i].Points > sigs[j].Points })
				out[p.ID] = sigs
			}
		}
	}
	return out
}

func refRepostSignal(p *Posting, g []*Posting, locKeys map[int64]string, loc *time.Location) (Signal, bool) {
	n := 0
	var last *Posting
	for _, e := range g {
		if e == p || !earlier(e, p) || locKeys[e.ID] != locKeys[p.ID] || !closedBefore(e, p) {
			continue
		}
		n++
		if last == nil || e.Closed.After(last.Closed) || (e.Closed.Equal(last.Closed) && e.ID > last.ID) {
			last = e
		}
	}
	if n == 0 {
		return Signal{}, false
	}
	when := last.Closed.In(loc).Format(detailDateLayout)
	detail := "Reposted: an earlier copy closed on " + when
	if n > 1 {
		detail = fmt.Sprintf("Reposted %d times: the last earlier copy closed on %s", n, when)
	}
	return Signal{Kind: KindRepost, Points: min(n*RepostPoints, RepostMaxPoints), Detail: detail, RelatedID: last.ID}, true
}

func refComebackSignal(p *Posting, g []*Posting, locKeys map[int64]string) (Signal, bool) {
	if !p.open() {
		return Signal{}, false
	}
	var last *Posting
	for _, e := range g {
		if e == p || !e.NoResponse || !earlier(e, p) {
			continue
		}
		if locKeys[e.ID] != locKeys[p.ID] && !closedBefore(e, p) {
			continue
		}
		last = e
	}
	if last == nil {
		return Signal{}, false
	}
	return Signal{Kind: KindNoResponseComeback, Points: ComebackPoints,
		Detail: "Came back after you logged no response", RelatedID: last.ID}, true
}

// randomPostings returns n made-up postings over a few roles and
// locations. Times are drawn from a small set of days so first sightings,
// close times and the two against each other often tie; some postings
// close before they were first seen, as bad data could.
func randomPostings(r *rand.Rand, n, roles, days int) []Posting {
	locs := [][]string{
		{"Springfield, IL"}, {"springfield il"}, {"Shelbyville, IL"},
		{"Remote", "Springfield, IL"}, {"Springfield, IL", "remote"}, nil,
	}
	dayAt := func(d int) time.Time { return daysAgo(d) }
	ps := make([]Posting, n)
	// Ids are unique but not in first-seen order.
	ids := r.Perm(n)
	for i := range ps {
		first := dayAt(r.Intn(days))
		p := Posting{
			ID:        int64(ids[i] + 1),
			Company:   "Acme Robotics",
			Title:     fmt.Sprintf("Made-up Role %d", r.Intn(roles)),
			Locations: locs[r.Intn(len(locs))],
			Opened:    first.Add(-time.Duration(r.Intn(3)) * day),
			FirstSeen: first,
			LastSeen:  now,
		}
		if r.Intn(3) > 0 {
			p.Closed = dayAt(r.Intn(days))
			p.LastSeen = p.Closed
		}
		p.NoResponse = r.Intn(4) == 0
		ps[i] = p
	}
	return ps
}

// TestScoreMatchesReference: the fast scoring gives exactly what the
// straightforward one does, on many random role groups.
func TestScoreMatchesReference(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for round := 0; round < 3000; round++ {
		n := 1 + r.Intn(40)
		days := 1 + r.Intn(30)
		if round%10 == 0 {
			n, days = 200+r.Intn(300), 2+r.Intn(400)
		}
		ps := randomPostings(r, n, 1+r.Intn(3), days)
		want := refScore(clonePostings(ps), now, 10, time.UTC)
		got := score(clonePostings(ps), now, 10, time.UTC)
		if !reflect.DeepEqual(got, want) {
			for id := range want {
				if !reflect.DeepEqual(got[id], want[id]) {
					t.Fatalf("round %d, posting %d: got %+v, want %+v", round, id, got[id], want[id])
				}
			}
			t.Fatalf("round %d: got %d postings with signals, want %d", round, len(got), len(want))
		}
	}
}

func clonePostings(ps []Posting) []Posting { return append([]Posting(nil), ps...) }

// bigGroup is one role with n made-up postings, many of them reposts in
// the same place, the case that took the old scoring n² steps.
func bigGroup(n int) []Posting {
	r := rand.New(rand.NewSource(2))
	ps := randomPostings(r, n, 1, 3650)
	for i := range ps {
		if i%3 > 0 {
			ps[i].Locations = []string{"Springfield, IL"}
		}
	}
	return ps
}

// TestScoreBigGroupIsFast: one role with 50,000 postings scores well
// within a second. The old scoring took about 30 seconds.
func TestScoreBigGroupIsFast(t *testing.T) {
	if testing.Short() {
		t.Skip("short mode")
	}
	ps := bigGroup(50000)
	start := time.Now()
	got := score(ps, now, 60, time.UTC)
	took := time.Since(start)
	t.Logf("one group of %d postings: %v, %d with signals", len(ps), took, len(got))
	limit := 2 * time.Second
	if raceEnabled {
		limit = 20 * time.Second // the race detector slows everything down
	}
	if took > limit {
		t.Errorf("one group of %d postings took %v, want under %v", len(ps), took, limit)
	}
}

// TestScoreStopsWhenCancelled: Score returns the context's error.
func TestScoreStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err := Score(ctx, bigGroup(100), now, 60, time.UTC)
	if !errors.Is(err, context.Canceled) || got != nil {
		t.Errorf("Score after cancel = %d signals, %v", len(got), err)
	}
}

// TestRecomputeStopsWhenCancelled: a cancelled pass returns the context's
// error and writes nothing.
func TestRecomputeStopsWhenCancelled(t *testing.T) {
	e := newScoreEnv(t)
	tx, err := e.conn.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		e.add(t, tx, "Backend Engineer", "Build things.", daysAgo(200-i), i%2 == 0)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := e.s.Recompute(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled Recompute = %v, want context.Canceled", err)
	}
	if n := e.count(t, `SELECT count(*) FROM ghost_signals`); n != 0 {
		t.Errorf("a cancelled pass wrote %d signals", n)
	}

	// Cancelled while scoring: the age threshold is read, then the pass is
	// cancelled before scoring begins.
	ctx, cancel = context.WithCancel(context.Background())
	e.s.ageDays = func(context.Context) (int, error) { cancel(); return 60, nil }
	if err := e.s.Recompute(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("Recompute cancelled mid-pass = %v, want context.Canceled", err)
	}
	if n := e.count(t, `SELECT count(*) FROM ghost_signals`); n != 0 {
		t.Errorf("a pass cancelled mid-way wrote %d signals", n)
	}
}

// TestReferenceTiming logs how long the old and new scoring take on one
// big group. Run with -run TestReferenceTiming -v -timing.
func TestReferenceTiming(t *testing.T) {
	if !*timing {
		t.Skip("pass -timing to compare old and new scoring")
	}
	for _, n := range []int{20000, 40000, 50000} {
		ps := bigGroup(n)
		start := time.Now()
		refScore(clonePostings(ps), now, 60, time.UTC)
		old := time.Since(start)
		start = time.Now()
		score(clonePostings(ps), now, 60, time.UTC)
		t.Logf("%d postings in one group: old %v, new %v", n, old, time.Since(start))
	}
}
