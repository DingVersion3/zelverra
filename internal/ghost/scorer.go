package ghost

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/dbtime"
)

// Interval is how often Run scores everything again with nothing waking
// it, so postings cross the age threshold as time passes.
const Interval = time.Hour

// Debounce is how long Run waits after a wake before scoring, so a burst of
// changes (every source finishing a check) becomes one pass. Tests shorten
// it.
var Debounce = 2 * time.Second

// Scorer keeps every posting's ghost score, ghost signals and evergreen
// phrases up to date.
type Scorer struct {
	db      *sql.DB
	q       *store.Queries
	ageDays func(context.Context) (int, error)
	now     func() time.Time
	// Loc is the time zone dates in signal details are written in.
	Loc *time.Location

	wake chan struct{}

	mu sync.Mutex // one pass at a time
	// phrases caches the evergreen phrases found in each text, by content
	// hash, so a pass reads only texts it has not read before.
	phrases map[string][]string
}

// New returns a scorer over db. ageDays returns the age threshold in
// effect; now is the clock.
func New(db *sql.DB, ageDays func(context.Context) (int, error), now func() time.Time) *Scorer {
	return &Scorer{
		db: db, q: store.New(db), ageDays: ageDays, now: now, Loc: time.Local,
		wake: make(chan struct{}, 1), phrases: map[string][]string{},
	}
}

// Wake asks Run for a pass soon. It never blocks.
func (s *Scorer) Wake() {
	if s == nil {
		return
	}
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run scores everything at once, then again shortly after each Wake and
// every Interval, until ctx ends.
func (s *Scorer) Run(ctx context.Context) {
	t := time.NewTicker(Interval)
	defer t.Stop()
	for {
		if err := s.Recompute(ctx); err != nil && ctx.Err() == nil {
			log.Printf("ghost scoring: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.wake:
			select {
			case <-ctx.Done():
				return
			case <-time.After(Debounce):
			}
			select {
			case <-s.wake:
			default:
			}
		}
	}
}

// evergreenFound is the evergreen phrases found in one version of a text.
type evergreenFound struct {
	hash    string
	phrases []string
}

// Recompute scores every non-duplicate posting and finds evergreen phrases
// in texts that changed, writing the results in one transaction. Only
// postings whose results changed are written.
func (s *Scorer) Recompute(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ageDays, err := s.ageDays(ctx)
	if err != nil {
		return err
	}
	rows, err := s.q.ListPostingsToScore(ctx)
	if err != nil {
		return fmt.Errorf("read postings to score: %w", err)
	}
	noResp, err := s.q.ListNoResponsePostingIDs(ctx)
	if err != nil {
		return fmt.Errorf("read postings logged as no response: %w", err)
	}
	noResponse := make(map[int64]bool, len(noResp))
	for _, id := range noResp {
		noResponse[id] = true
	}

	// A posting whose stored times or locations do not read is left out of
	// this pass, keeping what it had, so one bad row never stops the rest
	// from being scored.
	ps := make([]Posting, 0, len(rows))
	kept := rows[:0:0]
	var skipped int
	var firstSkip error
	for _, r := range rows {
		p, err := toPosting(r)
		if err != nil {
			if skipped == 0 {
				firstSkip = err
			}
			skipped++
			continue
		}
		p.NoResponse = noResponse[r.ID]
		ps = append(ps, p)
		kept = append(kept, r)
	}
	if skipped > 0 {
		log.Printf("ghost scoring: left out %d postings that could not be read, first %v", skipped, firstSkip)
	}
	rows = kept

	// Evergreen phrases, read outside the transaction: texts can be long,
	// and only new texts are read.
	evergreen := make(map[int64]evergreenFound, len(rows))
	seen := make(map[string]bool, len(rows))
	for _, r := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		f, err := s.evergreen(ctx, r)
		if err != nil {
			return err
		}
		evergreen[r.ID] = f
		seen[f.hash] = true
	}
	for h := range s.phrases {
		if !seen[h] {
			delete(s.phrases, h)
		}
	}

	now := s.now()
	signals, err := Score(ctx, ps, now, ageDays, s.Loc)
	if err != nil {
		return err
	}
	return s.write(ctx, rows, signals, evergreen, dbtime.Format(now))
}

// evergreen returns the phrases found in a posting's current text.
func (s *Scorer) evergreen(ctx context.Context, r store.ListPostingsToScoreRow) (evergreenFound, error) {
	if ph, ok := s.phrases[r.ContentHash]; ok {
		return evergreenFound{hash: r.ContentHash, phrases: ph}, nil
	}
	f := evergreenFound{hash: r.ContentHash}
	v, err := s.q.LatestPostingVersion(ctx, r.ID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		f.phrases = Match(r.Title, "")
	case err != nil:
		return f, fmt.Errorf("read text of posting %d: %w", r.ID, err)
	default:
		f.hash, f.phrases = v.ContentHash, Match(v.Title, v.Description)
	}
	s.phrases[f.hash] = f.phrases
	return f, nil
}

func (s *Scorer) write(ctx context.Context, rows []store.ListPostingsToScoreRow, signals map[int64][]Signal, evergreen map[int64]evergreenFound, at string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback()
	q := s.q.WithTx(tx)

	if err := q.ClearDuplicateGhostSignals(ctx); err != nil {
		return fmt.Errorf("clear ghost signals of duplicates: %w", err)
	}
	if err := q.ClearDuplicateEvergreenSignals(ctx); err != nil {
		return fmt.Errorf("clear evergreen phrases of duplicates: %w", err)
	}
	if err := q.ClearDuplicateGhostScores(ctx); err != nil {
		return fmt.Errorf("clear ghost scores of duplicates: %w", err)
	}
	oldSignals, err := q.ListAllGhostSignals(ctx)
	if err != nil {
		return fmt.Errorf("read ghost signals: %w", err)
	}
	stored := map[int64][]store.ListAllGhostSignalsRow{}
	for _, sg := range oldSignals {
		stored[sg.PostingID] = append(stored[sg.PostingID], sg)
	}
	oldEvergreen, err := q.ListAllEvergreenSignals(ctx)
	if err != nil {
		return fmt.Errorf("read evergreen phrases: %w", err)
	}
	storedEvergreen := map[int64][]store.ListAllEvergreenSignalsRow{}
	for _, e := range oldEvergreen {
		storedEvergreen[e.PostingID] = append(storedEvergreen[e.PostingID], e)
	}

	for _, r := range rows {
		sigs := signals[r.ID]
		if err := writeSignals(ctx, q, r.ID, sigs, stored[r.ID], at); err != nil {
			return err
		}
		score := int64(Total(sigs))
		flagged := sql.NullString{}
		if score >= FlagScore {
			flagged = r.GhostFlaggedAt // keep the first flag time
			if !flagged.Valid {
				flagged = sql.NullString{String: at, Valid: true}
			}
		}
		if r.GhostClearedAt.Valid {
			flagged = sql.NullString{}
		}
		if score != r.GhostScore || flagged != r.GhostFlaggedAt {
			if err := q.SetGhostScore(ctx, store.SetGhostScoreParams{Score: score, FlaggedAt: flagged, ID: r.ID}); err != nil {
				return fmt.Errorf("save ghost score of posting %d: %w", r.ID, err)
			}
		}
		if err := writeEvergreen(ctx, q, r.ID, evergreen[r.ID], storedEvergreen[r.ID], at); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit ghost scores: %w", err)
	}
	return nil
}

// writeSignals replaces a posting's signals when they changed. A signal
// kind it already had keeps the time it was first found.
func writeSignals(ctx context.Context, q *store.Queries, id int64, sigs []Signal, old []store.ListAllGhostSignalsRow, at string) error {
	same := len(sigs) == len(old)
	for i := 0; same && i < len(sigs); i++ {
		o := old[i]
		same = string(sigs[i].Kind) == o.Kind && int64(sigs[i].Points) == o.Points &&
			sigs[i].Detail == o.Detail && sigs[i].RelatedID == o.RelatedPostingID.Int64
	}
	if same {
		return nil
	}
	found := map[string]string{}
	for _, o := range old {
		found[o.Kind] = o.CreatedAt
	}
	if err := q.DeleteGhostSignals(ctx, id); err != nil {
		return fmt.Errorf("clear ghost signals of posting %d: %w", id, err)
	}
	for _, sg := range sigs {
		created := at
		if t, ok := found[string(sg.Kind)]; ok {
			created = t
		}
		if err := q.CreateGhostSignal(ctx, store.CreateGhostSignalParams{
			PostingID: id, Kind: string(sg.Kind), Points: int64(sg.Points), Detail: sg.Detail,
			RelatedPostingID: sql.NullInt64{Int64: sg.RelatedID, Valid: sg.RelatedID != 0}, CreatedAt: created,
		}); err != nil {
			return fmt.Errorf("save ghost signal of posting %d: %w", id, err)
		}
	}
	return nil
}

// writeEvergreen replaces a posting's evergreen phrases when they or the
// text they were found in changed.
func writeEvergreen(ctx context.Context, q *store.Queries, id int64, f evergreenFound, old []store.ListAllEvergreenSignalsRow, at string) error {
	same := len(f.phrases) == len(old)
	for i := 0; same && i < len(old); i++ {
		same = old[i].Phrase == f.phrases[i] && old[i].ContentHash == f.hash
	}
	if same {
		return nil
	}
	if err := q.DeleteEvergreenSignals(ctx, id); err != nil {
		return fmt.Errorf("clear evergreen phrases of posting %d: %w", id, err)
	}
	for _, p := range f.phrases {
		if err := q.CreateEvergreenSignal(ctx, store.CreateEvergreenSignalParams{PostingID: id, Phrase: p, ContentHash: f.hash, CreatedAt: at}); err != nil {
			return fmt.Errorf("save evergreen phrase of posting %d: %w", id, err)
		}
	}
	return nil
}

func toPosting(r store.ListPostingsToScoreRow) (Posting, error) {
	p := Posting{ID: r.ID, Company: r.Company, Title: r.Title}
	if err := json.Unmarshal([]byte(r.Locations), &p.Locations); err != nil {
		return Posting{}, fmt.Errorf("read locations of posting %d: %w", r.ID, err)
	}
	var err error
	if p.FirstSeen, err = dbtime.Parse(r.FirstSeenAt); err != nil {
		return Posting{}, fmt.Errorf("read when posting %d was first seen: %w", r.ID, err)
	}
	if p.LastSeen, err = dbtime.Parse(r.LastSeenAt); err != nil {
		return Posting{}, fmt.Errorf("read when posting %d was last seen: %w", r.ID, err)
	}
	p.Opened = p.FirstSeen
	if r.PostedAt.Valid {
		// A date the source gives that does not read as a time counts as
		// none.
		if t, err := dbtime.Parse(r.PostedAt.String); err == nil {
			p.Opened = t
		}
	}
	if r.ClosedAt.Valid {
		if p.Closed, err = dbtime.Parse(r.ClosedAt.String); err != nil {
			return Posting{}, fmt.Errorf("read when posting %d closed: %w", r.ID, err)
		}
	}
	return p, nil
}
