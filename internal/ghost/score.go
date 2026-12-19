// Package ghost scores postings for signs of a ghost job (one kept up with
// no real opening behind it) and finds evergreen postings (always open to
// collect applications). Everything runs locally over the stored history.
package ghost

import (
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
// in memory, so a pass is one read of the postings however many there are.
func Score(ps []Posting, now time.Time, ageDays int, loc *time.Location) map[int64][]Signal {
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
		// Oldest first, so "earlier" is a plain comparison.
		sort.Slice(g, func(i, j int) bool { return earlier(g[i], g[j]) })
		yearRound, span := yearRound(g)
		for _, p := range g {
			var sigs []Signal
			if s, ok := ageSignal(p, now, ageDays); ok {
				sigs = append(sigs, s)
			}
			if s, ok := repostSignal(p, g, locKeys, loc); ok {
				sigs = append(sigs, s)
			}
			if s, ok := comebackSignal(p, g, locKeys); ok {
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

// repostSignal: earlier postings of the same role in the same locations
// that closed before p was first seen, 30 points each up to 60. Copies
// in other locations are a multi-location posting, never reposts.
func repostSignal(p *Posting, g []*Posting, locKeys map[int64]string, loc *time.Location) (Signal, bool) {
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

// comebackSignal: the user logged no response on an earlier posting of the
// same role, and this one is open. A copy in other locations that was still
// open when this one appeared is the same multi-location posting, not a
// comeback.
func comebackSignal(p *Posting, g []*Posting, locKeys map[int64]string) (Signal, bool) {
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
		last = e // g is oldest first, so the last match is the latest
	}
	if last == nil {
		return Signal{}, false
	}
	return Signal{Kind: KindNoResponseComeback, Points: ComebackPoints,
		Detail: "Came back after you logged no response", RelatedID: last.ID}, true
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
