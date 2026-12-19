// Package ghost scores postings for signs of a ghost job (one kept up with
// no real opening behind it) and finds evergreen postings (always open to
// collect applications). Everything runs locally over the stored history.
package ghost

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// Kind is one ghost signal. The values match services.GhostSignalKind.
type Kind string

const (
	KindAge                Kind = "age"
	KindRepost             Kind = "repost"
	KindNoResponseComeback Kind = "no_response_comeback"
	KindYearRound          Kind = "year_round"
)

// Points for each signal. Age alone never reaches FlagScore.
const (
	AgePoints        = 40
	RepostPoints     = 30 // for each earlier copy
	RepostMaxPoints  = 60
	ComebackPoints   = 40
	YearRoundPoints  = 30
	YearRoundDays    = 270
	FlagScore        = 60
	MaxScore         = 100
	day              = 24 * time.Hour
	detailDateLayout = "Jan 2, 2006"
)

// Posting is what scoring reads of one non-duplicate posting.
type Posting struct {
	ID        int64
	Company   string
	Title     string
	Locations []string
	// Opened is when the source says it was posted, or when Zelverra first
	// saw it when the source gives no date.
	Opened    time.Time
	FirstSeen time.Time
	LastSeen  time.Time
	// Closed is when it left its board; zero while it is open.
	Closed time.Time
	// NoResponse is true when the user logged no response on it.
	NoResponse bool
}

func (p *Posting) open() bool { return p.Closed.IsZero() }

// Signal is one reason behind a posting's score.
type Signal struct {
	Kind   Kind
	Points int
	// Detail is plain words written here, never text from a posting.
	Detail string
	// RelatedID is the earlier posting the signal points to, or 0.
	RelatedID int64
}

// Total is the score of a set of signals: their points, at most MaxScore.
func Total(sigs []Signal) int {
	n := 0
	for _, s := range sigs {
		n += s.Points
	}
	return min(n, MaxScore)
}

// RoleKey is the role a posting belongs to: its company and title, with
// case, spacing and punctuation ignored.
func RoleKey(company, title string) string {
	return normWords(company) + "\x00" + normWords(title)
}

// locationKey is a posting's location set: each location normalized, the
// set sorted and without repeats.
func locationKey(locs []string) string {
	keys := make([]string, 0, len(locs))
	for _, l := range locs {
		keys = append(keys, normWords(l))
	}
	sort.Strings(keys)
	return strings.Join(slices.Compact(keys), "\x00")
}

// Score returns every posting's signals as of now, highest points first;
// postings with none are left out. ageDays is the age threshold and loc the
// time zone dates in details are written in. Postings are grouped by role
// in memory, so a pass is one read of the postings however many there are,
// and each role group is scored in O(n log n). Score stops with ctx.Err()
// when ctx ends, checking before each role group.
func Score(ctx context.Context, ps []Posting, now time.Time, ageDays int, loc *time.Location) (map[int64][]Signal, error) {
	groups := map[string][]*Posting{}
	for i := range ps {
		p := &ps[i]
		k := RoleKey(p.Company, p.Title)
		groups[k] = append(groups[k], p)
	}
	out := map[int64][]Signal{}
	for _, g := range groups {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// Oldest first, so "earlier" is a plain comparison.
		sort.Slice(g, func(i, j int) bool { return earlier(g[i], g[j]) })
		locKeys := make([]string, len(g))
		for i, p := range g {
			locKeys[i] = locationKey(p.Locations)
		}
		reposts := repostSignals(g, locKeys, loc)
		comebacks := comebackSignals(g, locKeys)
		yearRound, span := yearRound(g)
		for i, p := range g {
			var sigs []Signal
			if s, ok := ageSignal(p, now, ageDays); ok {
				sigs = append(sigs, s)
			}
			if s := reposts[i]; s.Kind != "" {
				sigs = append(sigs, s)
			}
			if s := comebacks[i]; s.Kind != "" {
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
	return out, nil
}

// earlier reports whether a was first seen before b (by id on a tie).
func earlier(a, b *Posting) bool {
	if !a.FirstSeen.Equal(b.FirstSeen) {
		return a.FirstSeen.Before(b.FirstSeen)
	}
	return a.ID < b.ID
}

// closedBefore reports whether e had closed by the time p was first seen.
func closedBefore(e, p *Posting) bool {
	return !e.open() && !e.Closed.After(p.FirstSeen)
}

func wholeDays(d time.Duration) int {
	if d < 0 {
		return 0
	}
	return int(d / day)
}

// ageSignal: open past the age threshold, counted from when it opened.
func ageSignal(p *Posting, now time.Time, ageDays int) (Signal, bool) {
	if !p.open() || ageDays <= 0 {
		return Signal{}, false
	}
	days := wholeDays(now.Sub(p.Opened))
	if days <= ageDays {
		return Signal{}, false
	}
	return Signal{Kind: KindAge, Points: AgePoints,
		Detail: fmt.Sprintf("Open %d days, past your %d-day threshold", days, ageDays)}, true
}

// closeRanks indexes the close times of a set of postings for prefix
// queries: rank(t) is how many of the distinct close times are at or
// before t, so the postings that closed by t are those of rank 1..rank(t).
type closeRanks []time.Time

func newCloseRanks(ps []*Posting) closeRanks {
	var ts []time.Time
	for _, p := range ps {
		if !p.open() {
			ts = append(ts, p.Closed)
		}
	}
	slices.SortFunc(ts, func(a, b time.Time) int { return a.Compare(b) })
	return slices.CompactFunc(ts, func(a, b time.Time) bool { return a.Equal(b) })
}

// rank is the number of distinct close times at or before t.
func (r closeRanks) rank(t time.Time) int {
	return sort.Search(len(r), func(i int) bool { return r[i].After(t) })
}

// laterClosed reports whether a closed after b, or at the same time with a
// higher id: the order the last earlier copy of a repost is picked by.
func laterClosed(a, b *Posting) bool {
	if !a.Closed.Equal(b.Closed) {
		return a.Closed.After(b.Closed)
	}
	return a.ID > b.ID
}

// repostTree is a Fenwick tree over close-time ranks holding, for the
// postings added so far, how many closed at each rank and the latest
// closed of them.
type repostTree struct {
	n    []int
	last []*Posting
}

func newRepostTree(size int) *repostTree {
	return &repostTree{n: make([]int, size+1), last: make([]*Posting, size+1)}
}

func (t *repostTree) add(rank int, p *Posting) {
	for i := rank; i < len(t.n); i += i & -i {
		t.n[i]++
		if t.last[i] == nil || laterClosed(p, t.last[i]) {
			t.last[i] = p
		}
	}
}

// upTo returns how many added postings have rank 1..rank, and the latest
// closed of them.
func (t *repostTree) upTo(rank int) (int, *Posting) {
	n, last := 0, (*Posting)(nil)
	for i := rank; i > 0; i -= i & -i {
		n += t.n[i]
		if t.last[i] != nil && (last == nil || laterClosed(t.last[i], last)) {
			last = t.last[i]
		}
	}
	return n, last
}

// repostSignals gives each posting of g (oldest first) its repost signal,
// or a zero Signal: earlier postings of the same role in the same locations
// that closed before it was first seen, 30 points each up to 60. Copies in
// other locations are a multi-location posting, never reposts. The signal
// points to the latest closed of those copies.
//
// Each location's postings are swept oldest first, adding each closed one
// to a Fenwick tree over close times after it is scored, so a posting
// counts exactly the earlier ones that closed by its first sighting.
func repostSignals(g []*Posting, locKeys []string, loc *time.Location) []Signal {
	out := make([]Signal, len(g))
	byLoc := map[string][]int{}
	for i, k := range locKeys {
		byLoc[k] = append(byLoc[k], i)
	}
	for _, idx := range byLoc {
		bucket := make([]*Posting, len(idx))
		for j, i := range idx {
			bucket[j] = g[i]
		}
		ranks := newCloseRanks(bucket)
		if len(ranks) == 0 {
			continue // nothing in these locations ever closed
		}
		tree := newRepostTree(len(ranks))
		for j, p := range bucket {
			if n, last := tree.upTo(ranks.rank(p.FirstSeen)); n > 0 {
				out[idx[j]] = repostSignal(n, last, loc)
			}
			if !p.open() {
				tree.add(ranks.rank(p.Closed), p)
			}
		}
	}
	return out
}

func repostSignal(n int, last *Posting, loc *time.Location) Signal {
	when := last.Closed.In(loc).Format(detailDateLayout)
	detail := "Reposted: an earlier copy closed on " + when
	if n > 1 {
		detail = fmt.Sprintf("Reposted %d times: the last earlier copy closed on %s", n, when)
	}
	return Signal{Kind: KindRepost, Points: min(n*RepostPoints, RepostMaxPoints), Detail: detail, RelatedID: last.ID}
}

// maxTree is a Fenwick tree over close-time ranks holding the highest
// index added at each rank, -1 for none.
type maxTree []int

func newMaxTree(size int) maxTree {
	t := make(maxTree, size+1)
	for i := range t {
		t[i] = -1
	}
	return t
}

func (t maxTree) add(rank, v int) {
	for i := rank; i < len(t); i += i & -i {
		t[i] = max(t[i], v)
	}
}

func (t maxTree) upTo(rank int) int {
	v := -1
	for i := rank; i > 0; i -= i & -i {
		v = max(v, t[i])
	}
	return v
}

// comebackSignals gives each posting of g (oldest first) its comeback
// signal, or a zero Signal: the user logged no response on an earlier
// posting of the same role, and this one is open. A copy in other locations
// that was still open when this one appeared is the same multi-location
// posting, not a comeback. The signal points to the latest such earlier
// posting.
//
// An earlier no-response posting counts when it is in the same locations,
// or when it closed by this one's first sighting. The latest of the first
// kind is kept per location as the sweep goes; the latest of the second,
// in any location, comes from a Fenwick tree over close times.
func comebackSignals(g []*Posting, locKeys []string) []Signal {
	out := make([]Signal, len(g))
	var noResp []*Posting
	for _, p := range g {
		if p.NoResponse {
			noResp = append(noResp, p)
		}
	}
	if len(noResp) == 0 {
		return out
	}
	ranks := newCloseRanks(noResp)
	closed := newMaxTree(len(ranks))
	sameLoc := map[string]int{} // latest earlier no-response index per location
	for i, p := range g {
		if p.open() {
			last := closed.upTo(ranks.rank(p.FirstSeen))
			if j, ok := sameLoc[locKeys[i]]; ok {
				last = max(last, j)
			}
			if last >= 0 {
				out[i] = Signal{Kind: KindNoResponseComeback, Points: ComebackPoints,
					Detail: "Came back after you logged no response", RelatedID: g[last].ID}
			}
		}
		if p.NoResponse {
			sameLoc[locKeys[i]] = i
			if !p.open() {
				closed.add(ranks.rank(p.Closed), i)
			}
		}
	}
	return out
}

// yearRound reports whether a role has been open across YearRoundDays or
// more of history, from the earliest opening to the latest sighting of any
// of its postings, and that span in days. The role must have come back at
// least once (a posting that closed before another was first seen): one
// long-lived posting, or one posted in several places at once, is the age
// signal's business, so age alone still never flags.
func yearRound(g []*Posting) (bool, int) {
	if len(g) < 2 {
		return false, 0
	}
	// g is oldest first: a posting that closed before any later one was
	// first seen closed before the latest one was.
	latest, cameBack := g[len(g)-1], false
	for _, e := range g[:len(g)-1] {
		if closedBefore(e, latest) {
			cameBack = true
			break
		}
	}
	if !cameBack {
		return false, 0
	}
	first, last := g[0].Opened, g[0].LastSeen
	for _, p := range g {
		if p.Opened.Before(first) {
			first = p.Opened
		}
		if p.LastSeen.After(last) {
			last = p.LastSeen
		}
	}
	span := wholeDays(last.Sub(first))
	return span >= YearRoundDays, span
}
