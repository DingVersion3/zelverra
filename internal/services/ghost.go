package services

import (
	"context"
	"fmt"
	"slices"
	"sync"
)

// GhostSignalKind is one reason a posting may be a ghost job: one that
// stays up with no real opening behind it.
type GhostSignalKind string

const (
	// GhostAge: open past the ghost age threshold, counted from the posted
	// date, or from when Zelverra first saw it when the source gives none.
	// 40 points, so age alone never flags a posting.
	GhostAge GhostSignalKind = "age"
	// GhostRepost: an earlier posting with the same company, title and
	// location closed before this one appeared. 30 points for each, up to
	// 60. The same company and title open at the same time in different
	// locations is one multi-location posting, not a repost.
	GhostRepost GhostSignalKind = "repost"
	// GhostNoResponseComeback: the user logged no response on an earlier
	// posting of the same role, and it came back. 40 points.
	GhostNoResponseComeback GhostSignalKind = "no_response_comeback"
	// GhostYearRound: the same role has been open across 270 days or more
	// of history. 30 points.
	GhostYearRound GhostSignalKind = "year_round"
)

// GhostFlagScore is the ghost score at which a posting is flagged.
const GhostFlagScore = 60

// GhostSignal is one signal behind a posting's ghost score.
type GhostSignal struct {
	Kind   GhostSignalKind `json:"kind"`
	Points int             `json:"points"`
	// Detail is plain words the app writes, for example "Open 74 days,
	// past your 60-day threshold". It never holds text from the posting.
	Detail string `json:"detail"`
	// RelatedPostingID is the earlier posting a repost or comeback points
	// to, or 0 when there is none (or it has been removed).
	RelatedPostingID int64 `json:"relatedPostingId"`
	// At is when the signal was found, RFC 3339.
	At string `json:"at"`
}

// GhostInfo is a posting's ghost score and the signals behind it.
type GhostInfo struct {
	// Score is the sum of the signals' points, 0 to 100.
	Score int `json:"score"`
	// Flagged is true when Score reached GhostFlagScore and the user has
	// not un-flagged it. A flagged posting is hidden from the postings
	// list and Home's match counts; a tracked one stays in the tracker,
	// marked.
	Flagged bool `json:"flagged"`
	// FlaggedAt is when it was flagged, RFC 3339; empty unless Flagged.
	FlaggedAt string `json:"flaggedAt"`
	// Unflagged is true when the user un-flagged it: it stays un-flagged
	// whatever its score.
	Unflagged bool `json:"unflagged"`
	// Signals lists every signal, highest points first; empty, never null.
	Signals []GhostSignal `json:"signals"`
}

// EvergreenInfo says whether a posting reads as evergreen: one always kept
// open to collect applications ("always accepting applications", "join our
// talent community"). Evergreen postings stay visible, ranked lower.
type EvergreenInfo struct {
	Evergreen bool `json:"evergreen"`
	// Phrases are the phrases from Zelverra's fixed list found in the
	// posting's title or text, as evidence; empty, never null.
	Phrases []string `json:"phrases"`
}

// GhostPosting is one row of the ghost list.
type GhostPosting struct {
	Summary PostingSummary `json:"summary"`
	Ghost   GhostInfo      `json:"ghost"`
}

// EvergreenPosting is one row of the evergreen list.
type EvergreenPosting struct {
	Summary   PostingSummary `json:"summary"`
	Evergreen EvergreenInfo  `json:"evergreen"`
}

// GhostLists is the ghost and evergreen screen. Both lists are empty,
// never null.
type GhostLists struct {
	// Ghosts are the flagged postings, highest score first.
	Ghosts []GhostPosting `json:"ghosts"`
	// Evergreen are the evergreen postings that are not flagged.
	Evergreen []EvergreenPosting `json:"evergreen"`
	// AgeDays is the ghost age threshold in effect.
	AgeDays int `json:"ageDays"`
}

// GhostService serves the ghost and evergreen lists.
//
// Contract stub: it serves made-up postings until ghost scoring is built
// on the database. Unflag changes only this stub's memory.
type GhostService struct {
	mu        sync.Mutex
	ghosts    []GhostPosting
	evergreen []EvergreenPosting
}

// NewGhostService returns the service.
func NewGhostService() *GhostService {
	return &GhostService{ghosts: stubGhosts(), evergreen: stubEvergreen()}
}

// GetGhostLists returns the flagged postings and the evergreen postings.
func (s *GhostService) GetGhostLists(ctx context.Context) (GhostLists, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := GhostLists{Ghosts: []GhostPosting{}, Evergreen: []EvergreenPosting{}, AgeDays: DefaultGhostAgeDays}
	for _, g := range s.ghosts {
		out.Ghosts = append(out.Ghosts, cloneGhost(g))
	}
	for _, e := range s.evergreen {
		e.Evergreen.Phrases = slices.Clone(e.Evergreen.Phrases)
		out.Evergreen = append(out.Evergreen, e)
	}
	return out, nil
}

// Unflag clears a posting's ghost flag: it returns to the postings list
// and Home's counts, and stays un-flagged whatever its score later. It
// returns the posting with Flagged false and Unflagged true.
func (s *GhostService) Unflag(ctx context.Context, postingID int64) (GhostPosting, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.ghosts, func(g GhostPosting) bool { return g.Summary.ID == postingID })
	if i < 0 {
		return GhostPosting{}, fmt.Errorf("posting %d is not flagged as a ghost", postingID)
	}
	g := cloneGhost(s.ghosts[i])
	s.ghosts = slices.Delete(s.ghosts, i, i+1)
	g.Ghost.Flagged, g.Ghost.FlaggedAt, g.Ghost.Unflagged = false, "", true
	g.Summary.GhostFlagged = false
	return g, nil
}

func cloneGhost(g GhostPosting) GhostPosting {
	g.Ghost.Signals = slices.Clone(g.Ghost.Signals)
	g.Summary.Locations = slices.Clone(g.Summary.Locations)
	g.Summary.WorkModes = slices.Clone(g.Summary.WorkModes)
	return g
}

// emptyGhost and emptyEvergreen are the zero values with empty lists.
func emptyGhost() GhostInfo { return GhostInfo{Signals: []GhostSignal{}} }

func emptyEvergreen() EvergreenInfo { return EvergreenInfo{Phrases: []string{}} }

func stubSummary(id int64, title, company string, tier CompanyTier, location string, mode WorkMode, posted string) PostingSummary {
	return PostingSummary{
		ID: id, Title: title, Company: company, Locations: []string{location}, WorkModes: []WorkMode{mode},
		Status: StatusFound, Tier: tier, FoundAt: posted, PostedAt: posted, SourceName: "Greenhouse: " + company,
		URL: fmt.Sprintf("https://example.com/jobs/%d", id), CanShortlist: true,
	}
}

func stubGhosts() []GhostPosting {
	mk := func(s PostingSummary, flaggedAt string, signals ...GhostSignal) GhostPosting {
		score := 0
		for _, sg := range signals {
			score += sg.Points
		}
		s.GhostFlagged, s.GhostScore = true, score
		return GhostPosting{Summary: s, Ghost: GhostInfo{Score: score, Flagged: true, FlaggedAt: flaggedAt, Signals: signals}}
	}
	return []GhostPosting{
		mk(stubSummary(9101, "Senior Backend Engineer", "Acme Robotics", TierMidsizeSmall, "Springfield, IL", WorkModeHybrid, "2026-09-20T09:00:00Z"),
			"2026-12-02T08:00:00Z",
			GhostSignal{Kind: GhostRepost, Points: 60, Detail: "Posted and closed twice before, last closed 3 August", RelatedPostingID: 9001, At: "2026-12-02T08:00:00Z"},
			GhostSignal{Kind: GhostAge, Points: 40, Detail: "Open 74 days, past your 60-day threshold", At: "2026-12-02T08:00:00Z"},
		),
		mk(stubSummary(9102, "Platform Engineer", "Globex", TierBig, "Remote, US", WorkModeRemote, "2026-10-01T09:00:00Z"),
			"2026-12-05T08:00:00Z",
			GhostSignal{Kind: GhostNoResponseComeback, Points: 40, Detail: "You logged no response on this role in October, and it came back", RelatedPostingID: 9002, At: "2026-12-05T08:00:00Z"},
			GhostSignal{Kind: GhostRepost, Points: 30, Detail: "Posted and closed once before, on 12 October", RelatedPostingID: 9002, At: "2026-12-05T08:00:00Z"},
		),
		mk(stubSummary(9103, "Software Engineer II", "Initech", TierMidsizeSmall, "Austin, TX", WorkModeOnsite, "2026-08-15T09:00:00Z"),
			"2026-11-28T08:00:00Z",
			GhostSignal{Kind: GhostAge, Points: 40, Detail: "Open 105 days, past your 60-day threshold", At: "2026-11-28T08:00:00Z"},
			GhostSignal{Kind: GhostYearRound, Points: 30, Detail: "This role has been open across 290 days of history", At: "2026-11-28T08:00:00Z"},
			GhostSignal{Kind: GhostRepost, Points: 30, Detail: "Posted and closed once before, on 2 March", RelatedPostingID: 9003, At: "2026-11-28T08:00:00Z"},
		),
	}
}

func stubEvergreen() []EvergreenPosting {
	mk := func(s PostingSummary, phrases ...string) EvergreenPosting {
		s.Evergreen = true
		return EvergreenPosting{Summary: s, Evergreen: EvergreenInfo{Evergreen: true, Phrases: phrases}}
	}
	return []EvergreenPosting{
		mk(stubSummary(9201, "Software Engineer (Talent Community)", "Globex", TierBig, "Remote, US", WorkModeRemote, "2026-11-10T09:00:00Z"),
			"talent community", "always accepting applications"),
		mk(stubSummary(9202, "Backend Developer, General Application", "Initech", TierMidsizeSmall, "Austin, TX", WorkModeHybrid, "2026-11-20T09:00:00Z"),
			"general application"),
	}
}
