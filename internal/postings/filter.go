package postings

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/extract"
	"github.com/DingVersion3/zelverra/internal/rules"
	"github.com/DingVersion3/zelverra/internal/sources"
)

// The statuses the rules move a posting between. Every later status
// (shortlisted, applied ...) is the user's own and the rules never touch it.
const (
	statusFound         = "found"
	statusNeedsYourCall = "needs_your_call"
	statusFilteredOut   = "filtered_out"
)

// applyRules evaluates one posting and stores the verdict. Facts already
// read from the same text (hash) count, so a text read before needs no
// new AI call for the fact rules to apply.
func applyRules(ctx context.Context, q *store.Queries, id int64, status, hash string, p sources.Posting, set rules.Set) error {
	facts, err := cachedFacts(ctx, q, hash)
	if err != nil {
		return err
	}
	rp := rules.Posting{Company: p.Company, Title: p.Title, Description: p.Description, Locations: p.Locations, WorkModes: p.WorkModes}
	if err := addFacts(&rp, facts); err != nil {
		return err
	}
	skips, err := CurrentSkips(ctx, q, id, id)
	if err != nil {
		return err
	}
	markSkipped(&rp, skips[id])
	return storeVerdict(ctx, q, id, status, rules.Evaluate(rp, set))
}

// cachedFacts returns the facts JSON extraction read from the text with
// this hash under the current schema version, or "".
func cachedFacts(ctx context.Context, q *store.Queries, hash string) (string, error) {
	f, err := q.GetPostingFacts(ctx, store.GetPostingFactsParams{ContentHash: hash, SchemaVersion: extract.SchemaVersion})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read cached facts: %w", err)
	}
	if f.State != extract.StateDone {
		return "", nil
	}
	return f.Facts, nil
}

// addFacts adds what the rules read from stored facts JSON to p; "" means
// none.
func addFacts(p *rules.Posting, facts string) error {
	if facts == "" {
		return nil
	}
	var f extract.Facts
	if err := json.Unmarshal([]byte(facts), &f); err != nil {
		return fmt.Errorf("read stored facts: %w", err)
	}
	p.YearsRequired = f.YearsRequired
	p.FactLevel = rules.Level(f.Seniority)
	p.FactLocations = f.Locations
	for _, m := range f.WorkModes {
		p.FactWorkModes = append(p.FactWorkModes, sources.WorkMode(m))
	}
	for _, a := range f.Ambiguities {
		p.Ambiguities = append(p.Ambiguities, rules.Ambiguity{Field: a.Field, Phrase: a.Phrase})
	}
	return nil
}

// markSkipped marks the ambiguities whose key the user skipped.
func markSkipped(p *rules.Posting, skipped map[string]bool) {
	if len(skipped) == 0 {
		return
	}
	for i, a := range p.Ambiguities {
		if k, ok := rules.AnswerKey(a.Field, a.Phrase); ok && skipped[k] {
			p.Ambiguities[i].Skipped = true
		}
	}
}

// CurrentSkips returns, for postings with ids from..to, the answer keys the
// user skipped for each posting's current text.
func CurrentSkips(ctx context.Context, q *store.Queries, from, to int64) (map[int64]map[string]bool, error) {
	rows, err := q.ListCurrentSkips(ctx, store.ListCurrentSkipsParams{FromID: from, ToID: to})
	if err != nil {
		return nil, fmt.Errorf("read skipped questions: %w", err)
	}
	out := map[int64]map[string]bool{}
	for _, r := range rows {
		if out[r.PostingID] == nil {
			out[r.PostingID] = map[string]bool{}
		}
		out[r.PostingID][r.Field+":"+r.NormPhrase] = true
	}
	return out, nil
}

// PostingFacts returns what the rules read about a posting from its
// stored facts JSON ("" for none), with the questions skipped for it
// marked. The review queue reads ambiguities through it, so the queue and
// the rules always agree.
func PostingFacts(facts string, skipped map[string]bool) (rules.Posting, error) {
	var p rules.Posting
	if err := addFacts(&p, facts); err != nil {
		return p, err
	}
	markSkipped(&p, skipped)
	return p, nil
}

// Rejudge runs the user's rules over one posting again, with the facts
// stored for its current text. Extraction calls it after storing facts, so
// the years rule applies as soon as the years are known.
func (s *Store) Rejudge(ctx context.Context, id int64) error {
	return s.inTx(ctx, func(q *store.Queries) error {
		set, err := rules.Load(ctx, q)
		if err != nil {
			return err
		}
		r, err := q.GetPostingToFilter(ctx, store.GetPostingToFilterParams{SchemaVersion: extract.SchemaVersion, ID: id})
		if errors.Is(err, sql.ErrNoRows) {
			return nil // removed meanwhile
		}
		if err != nil {
			return fmt.Errorf("read posting %d to filter: %w", id, err)
		}
		return refilterRows(ctx, q, set, []store.ListPostingsToFilterRow{store.ListPostingsToFilterRow(r)})
	})
}

func storeVerdict(ctx context.Context, q *store.Queries, id int64, status string, v rules.Verdict) error {
	if err := q.SetPostingFilter(ctx, store.SetPostingFilterParams{
		Status: statusAfter(status, v), Tier: string(v.Tier), FilterCode: string(v.Code),
		FilterRuleID: sql.NullInt64{Int64: v.RuleID, Valid: v.RuleID != 0}, FilterDetail: v.Detail, ID: id,
	}); err != nil {
		return fmt.Errorf("store rules verdict for posting %d: %w", id, err)
	}
	return nil
}

// statusAfter is a posting's status once the rules have judged it: found,
// needs your call and filtered out follow the verdict; any other status
// (shortlisted and later) is the user's and stays.
func statusAfter(status string, v rules.Verdict) string {
	if status != statusFound && status != statusNeedsYourCall && status != statusFilteredOut {
		return status
	}
	switch {
	case !v.Pass():
		return statusFilteredOut
	case v.NeedsCall:
		return statusNeedsYourCall
	}
	return statusFound
}

// Refilter runs the user's rules over every stored posting, after a rule
// or company choice changed, and returns the new counts.
func (s *Store) Refilter(ctx context.Context) (FilterCounts, error) {
	// In batches, each its own transaction: memory stays bounded however
	// many postings (each with up to 256 KiB of text) are stored, and other
	// work gets the database between batches instead of waiting seconds.
	// Each batch reads the rules afresh. A rule that changes mid-way starts
	// its own Refilter, and ingest applies the current rules, so every
	// posting ends with the newest rules' verdict.
	for after := int64(0); ; {
		done := false
		err := s.inTx(ctx, func(q *store.Queries) error {
			set, err := rules.Load(ctx, q)
			if err != nil {
				return err
			}
			rows, err := q.ListPostingsToFilter(ctx, store.ListPostingsToFilterParams{
				SchemaVersion: extract.SchemaVersion, AfterID: after, MaxRows: refilterBatch,
			})
			if err != nil {
				return fmt.Errorf("read postings to filter: %w", err)
			}
			if len(rows) == 0 {
				done = true
				return nil
			}
			after = rows[len(rows)-1].ID
			return refilterRows(ctx, q, set, rows)
		})
		if err != nil {
			return FilterCounts{}, err
		}
		if done {
			s.changed()
			return s.Counts(ctx)
		}
	}
}

// refilterBatch is how many postings Refilter reads at a time.
const refilterBatch = 200

func refilterRows(ctx context.Context, q *store.Queries, set rules.Set, rows []store.ListPostingsToFilterRow) error {
	if len(rows) == 0 {
		return nil
	}
	skips, err := CurrentSkips(ctx, q, rows[0].ID, rows[len(rows)-1].ID)
	if err != nil {
		return err
	}
	for _, r := range rows {
		p := rules.Posting{Company: r.Company, Title: r.Title, Description: r.Description}
		if err := json.Unmarshal([]byte(r.Locations), &p.Locations); err != nil {
			return fmt.Errorf("read locations of posting %d: %w", r.ID, err)
		}
		if err := json.Unmarshal([]byte(r.WorkModes), &p.WorkModes); err != nil {
			return fmt.Errorf("read work modes of posting %d: %w", r.ID, err)
		}
		if err := addFacts(&p, r.Facts); err != nil {
			return fmt.Errorf("posting %d: %w", r.ID, err)
		}
		markSkipped(&p, skips[r.ID])
		v := rules.Evaluate(p, set)
		if statusAfter(r.Status, v) == r.Status && string(v.Tier) == r.Tier && string(v.Code) == r.FilterCode &&
			r.FilterRuleID.Int64 == v.RuleID && r.FilterDetail == v.Detail {
			continue // unchanged
		}
		if err := storeVerdict(ctx, q, r.ID, r.Status, v); err != nil {
			return err
		}
	}
	return nil
}

// FilterCounts says how many open postings the rules show and hide.
type FilterCounts struct {
	Shown       int
	FilteredOut int
	ByCode      map[rules.Code]int
	ByRule      map[int64]int
}

// Counts returns how many open, listed postings the rules show and hide,
// and why they hide them.
func (s *Store) Counts(ctx context.Context) (FilterCounts, error) {
	c := FilterCounts{ByCode: map[rules.Code]int{}, ByRule: map[int64]int{}}
	shown, err := s.q.CountShown(ctx)
	if err != nil {
		return c, fmt.Errorf("count shown postings: %w", err)
	}
	c.Shown = int(shown)
	rows, err := s.q.CountFilteredOut(ctx)
	if err != nil {
		return c, fmt.Errorf("count filtered out postings: %w", err)
	}
	for _, r := range rows {
		c.FilteredOut += int(r.N)
		c.ByCode[rules.Code(r.FilterCode)] += int(r.N)
		if r.FilterRuleID.Valid {
			c.ByRule[r.FilterRuleID.Int64] += int(r.N)
		}
	}
	return c, nil
}
