package services

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/dbtime"
	"github.com/DingVersion3/zelverra/internal/ghost"
	"github.com/DingVersion3/zelverra/internal/postings"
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

// GhostListMax is the most postings each ghost and evergreen list holds;
// GhostTotal and EvergreenTotal count them all.
const GhostListMax = 500

// GhostLists is the ghost and evergreen screen. Both lists are empty,
// never null.
type GhostLists struct {
	// Ghosts are the flagged postings, highest score first, at most
	// GhostListMax (500) of them.
	Ghosts []GhostPosting `json:"ghosts"`
	// GhostTotal is how many postings are flagged, counting any past the
	// first 500. When it is more than len(Ghosts), the screen says
	// "Showing 500 of N".
	GhostTotal int `json:"ghostTotal"`
	// Evergreen are the evergreen postings that are not flagged, newest
	// first, at most GhostListMax (500) of them.
	Evergreen []EvergreenPosting `json:"evergreen"`
	// EvergreenTotal is how many evergreen postings there are, counting any
	// past the first 500.
	EvergreenTotal int `json:"evergreenTotal"`
	// AgeDays is the ghost age threshold in effect.
	AgeDays int `json:"ageDays"`
}

// GhostService serves the ghost and evergreen lists. Scores, signals and
// evergreen phrases are kept by a ghost.Scorer (see NewGhostScorer).
type GhostService struct {
	db       *sql.DB
	q        *store.Queries
	store    *postings.Store
	settings *SettingsService
	scorer   *ghost.Scorer
}

// NewGhostService returns the service. scorer is woken after an un-flag;
// it may be nil, in tests.
func NewGhostService(conn *sql.DB, ps *postings.Store, scorer *ghost.Scorer) *GhostService {
	q := store.New(conn)
	// The service only reads the age threshold, so it needs no secrets or
	// erase hooks.
	return &GhostService{db: conn, q: q, store: ps, settings: &SettingsService{q: q}, scorer: scorer}
}

// NewGhostScorer returns the scorer that keeps ghost scores and evergreen
// phrases up to date, reading the age threshold GetGhostAgeDays gives.
func NewGhostScorer(conn *sql.DB) *ghost.Scorer {
	settings := &SettingsService{q: store.New(conn)}
	return ghost.New(conn, func(ctx context.Context) (int, error) {
		g, err := settings.GetGhostAgeDays(ctx)
		return g.Days, err
	}, func() time.Time { return nowFunc() })
}

// GetGhostLists returns the flagged postings, highest score first, and the
// evergreen postings that are not flagged, newest first, at most
// GhostListMax (500) of each, with how many there are in all. Both hold what the
// postings list would show without ghost scoring (open postings the rules
// let through) and every tracked job.
func (s *GhostService) GetGhostLists(ctx context.Context) (GhostLists, error) {
	age, err := s.settings.GetGhostAgeDays(ctx)
	if err != nil {
		return GhostLists{}, err
	}
	out := GhostLists{Ghosts: []GhostPosting{}, Evergreen: []EvergreenPosting{}, AgeDays: age.Days}

	flagged, err := s.q.ListFlaggedPostingIDs(ctx, GhostListMax)
	if err != nil {
		return GhostLists{}, fmt.Errorf("list ghost postings: %w", err)
	}
	ids := make([]int64, len(flagged))
	for i, f := range flagged {
		ids[i] = f.ID
		out.GhostTotal = int(f.Total)
	}
	rows, err := s.store.GetMany(ctx, ids)
	if err != nil {
		return GhostLists{}, err
	}
	signals, err := s.q.ListGhostSignalsFor(ctx, ids)
	if err != nil {
		return GhostLists{}, fmt.Errorf("read ghost signals: %w", err)
	}
	byPosting := map[int64][]GhostSignal{}
	for _, r := range signals {
		byPosting[r.PostingID] = append(byPosting[r.PostingID], ghostSignal(r.Kind, r.Points, r.Detail, r.RelatedPostingID, r.CreatedAt))
	}
	for _, r := range rows {
		info := ghostScore(r.Posting)
		info.Signals = append(info.Signals, byPosting[r.ID]...)
		out.Ghosts = append(out.Ghosts, GhostPosting{Summary: summary(r), Ghost: info})
	}

	evergreen, err := s.q.ListEvergreenPostingIDs(ctx, GhostListMax)
	if err != nil {
		return GhostLists{}, fmt.Errorf("list evergreen postings: %w", err)
	}
	ids = make([]int64, len(evergreen))
	for i, e := range evergreen {
		ids[i] = e.ID
		out.EvergreenTotal = int(e.Total)
	}
	if rows, err = s.store.GetMany(ctx, ids); err != nil {
		return GhostLists{}, err
	}
	for _, r := range rows {
		out.Evergreen = append(out.Evergreen, EvergreenPosting{Summary: summary(r), Evergreen: evergreenInfo(r)})
	}
	return out, nil
}

// Unflag clears a posting's ghost flag: it returns to the postings list
// and Home's counts, and stays un-flagged whatever its score later. It
// returns the posting with Flagged false and Unflagged true.
func (s *GhostService) Unflag(ctx context.Context, postingID int64) (GhostPosting, error) {
	n, err := s.q.UnflagPosting(ctx, store.UnflagPostingParams{
		GhostClearedAt: sql.NullString{String: dbtime.Format(nowFunc()), Valid: true}, ID: postingID,
	})
	if err != nil {
		return GhostPosting{}, fmt.Errorf("un-flag posting %d: %w", postingID, err)
	}
	if n == 0 {
		if _, err := s.store.Get(ctx, postingID); errors.Is(err, sql.ErrNoRows) {
			return GhostPosting{}, fmt.Errorf("posting %d not found", postingID)
		} else if err != nil {
			return GhostPosting{}, err
		}
		return GhostPosting{}, fmt.Errorf("posting %d is not flagged as a ghost", postingID)
	}
	s.scorer.Wake()
	return s.ghostPosting(ctx, postingID)
}

func (s *GhostService) ghostPosting(ctx context.Context, id int64) (GhostPosting, error) {
	r, err := s.store.Get(ctx, id)
	if err != nil {
		return GhostPosting{}, err
	}
	info, err := ghostInfo(ctx, s.q, r.Posting)
	if err != nil {
		return GhostPosting{}, err
	}
	return GhostPosting{Summary: summary(r), Ghost: info}, nil
}

// ghostInfo reads a posting's ghost score and signals.
func ghostInfo(ctx context.Context, q *store.Queries, p store.Posting) (GhostInfo, error) {
	info := ghostScore(p)
	rows, err := q.ListGhostSignals(ctx, p.ID)
	if err != nil {
		return GhostInfo{}, fmt.Errorf("read ghost signals of posting %d: %w", p.ID, err)
	}
	for _, r := range rows {
		info.Signals = append(info.Signals, ghostSignal(r.Kind, r.Points, r.Detail, r.RelatedPostingID, r.CreatedAt))
	}
	return info, nil
}

// ghostScore is a posting's ghost score and flag, with no signals yet.
func ghostScore(p store.Posting) GhostInfo {
	info := emptyGhost()
	info.Score = int(p.GhostScore)
	info.Flagged = p.GhostFlaggedAt.Valid
	if info.Flagged {
		info.FlaggedAt = rfc3339(p.GhostFlaggedAt.String)
	}
	info.Unflagged = p.GhostClearedAt.Valid
	return info
}

func ghostSignal(kind string, points int64, detail string, related sql.NullInt64, at string) GhostSignal {
	return GhostSignal{
		Kind: GhostSignalKind(kind), Points: int(points), Detail: detail,
		RelatedPostingID: related.Int64, At: rfc3339(at),
	}
}

// evergreenInfo is a posting's evergreen phrases, as Get read them.
func evergreenInfo(r postings.Row) EvergreenInfo {
	info := emptyEvergreen()
	info.Phrases = append(info.Phrases, r.EvergreenPhrases...)
	info.Evergreen = len(info.Phrases) > 0
	return info
}

// emptyGhost and emptyEvergreen are the zero values with empty lists.
func emptyGhost() GhostInfo { return GhostInfo{Signals: []GhostSignal{}} }

func emptyEvergreen() EvergreenInfo { return EvergreenInfo{Phrases: []string{}} }
