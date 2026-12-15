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

// The two statuses the rules move a posting between. Every later status
// (shortlisted, applied ...) is the user's own and the rules never touch it.
const (
	statusFound       = "found"
	statusFilteredOut = "filtered_out"
)

// applyRules evaluates one posting and stores the verdict. Facts already
// read from the same text (hash) count, so a text read before needs no
// new AI call for the years rule to apply.
func applyRules(ctx context.Context, q *store.Queries, id int64, status, hash string, p sources.Posting, set rules.Set) error {
	years, err := cachedYears(ctx, q, hash)
	if err != nil {
		return err
	}
	v := rules.Evaluate(rules.Posting{
		Company: p.Company, Title: p.Title, Description: p.Description, Locations: p.Locations, WorkModes: p.WorkModes,
		YearsRequired: years,
	}, set)
	return storeVerdict(ctx, q, id, status, v)
}

// cachedYears returns the years required that extraction read from the
// text with this hash under the current schema version, or nil.
func cachedYears(ctx context.Context, q *store.Queries, hash string) (*float64, error) {
	f, err := q.GetPostingFacts(ctx, store.GetPostingFactsParams{ContentHash: hash, SchemaVersion: extract.SchemaVersion})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read cached facts: %w", err)
	}
	if f.State != extract.StateDone {
		return nil, nil
	}
	return yearsOf(f.Facts)
}

// yearsOf reads years_required from stored facts JSON; "" means none.
func yearsOf(facts string) (*float64, error) {
	if facts == "" {
		return nil, nil
	}
	var f struct {
		YearsRequired *float64 `json:"years_required"`
	}
	if err := json.Unmarshal([]byte(facts), &f); err != nil {
		return nil, fmt.Errorf("read stored facts: %w", err)
	}
	return f.YearsRequired, nil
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

// statusAfter is a posting's status once the rules have judged it: found
// and filtered out follow the verdict, any other status stays.
func statusAfter(status string, v rules.Verdict) string {
	if status != statusFound && status != statusFilteredOut {
		return status
	}
	if v.Pass() {
		return statusFound
	}
	return statusFilteredOut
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
	for _, r := range rows {
		p := rules.Posting{Company: r.Company, Title: r.Title, Description: r.Description}
		if err := json.Unmarshal([]byte(r.Locations), &p.Locations); err != nil {
			return fmt.Errorf("read locations of posting %d: %w", r.ID, err)
		}
		if err := json.Unmarshal([]byte(r.WorkModes), &p.WorkModes); err != nil {
			return fmt.Errorf("read work modes of posting %d: %w", r.ID, err)
		}
		years, err := yearsOf(r.Facts)
		if err != nil {
			return fmt.Errorf("posting %d: %w", r.ID, err)
		}
		p.YearsRequired = years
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
