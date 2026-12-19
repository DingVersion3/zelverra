package postings

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/DingVersion3/zelverra/internal/db/store"
)

// SortField is a column the posting list can sort by.
type SortField string

const (
	SortFound   SortField = "found"
	SortPosted  SortField = "posted"
	SortTitle   SortField = "title"
	SortCompany SortField = "company"
	SortStatus  SortField = "status"
)

// sortColumns whitelists ORDER BY expressions; user input never reaches SQL.
var sortColumns = map[SortField]string{
	SortFound:   "p.first_seen_at",
	SortPosted:  "COALESCE(p.posted_at, p.first_seen_at)",
	SortTitle:   "p.title COLLATE NOCASE",
	SortCompany: "p.company COLLATE NOCASE",
	SortStatus:  "p.status",
}

// Query selects postings for a list.
type Query struct {
	Statuses      []string // none: every status but filtered out
	WorkModes     []string
	Tiers         []string
	Search        string // matches title or company
	Sort          SortField
	Desc          bool
	IncludeClosed bool
	Limit         int
	Offset        int
}

// Row is one posting in a list.
type Row struct {
	store.Posting
	LocationList []string
	WorkModeList []string
	SourceName   string
	// Evergreen is true when evergreen phrases were found in the current
	// text. EvergreenPhrases lists them, filled by Get only.
	Evergreen        bool
	EvergreenPhrases []string
}

// evergreenSQL is true for a posting whose current text has evergreen
// phrases.
const evergreenSQL = "EXISTS (SELECT 1 FROM evergreen_signals e WHERE e.posting_id = p.id AND e.content_hash = p.content_hash)"

// List returns one page of postings, newest first by default, and the total
// count matching q. Duplicates and ghost-flagged postings are never listed;
// evergreen postings come after the rest, each part in the order asked for.
func (s *Store) List(ctx context.Context, q Query) ([]Row, int, error) {
	var where []string
	var args []any
	where = append(where, "p.duplicate_of IS NULL", "p.ghost_flagged_at IS NULL")
	if !q.IncludeClosed {
		where = append(where, "p.closed_at IS NULL")
	}
	if len(q.Statuses) > 0 {
		where = append(where, "p.status IN ("+placeholders(len(q.Statuses))+")")
		for _, v := range q.Statuses {
			args = append(args, v)
		}
	} else {
		// The list shows what passed the user's rules unless asked.
		where = append(where, "p.status != 'filtered_out'")
	}
	if len(q.Tiers) > 0 {
		where = append(where, "p.tier IN ("+placeholders(len(q.Tiers))+")")
		for _, v := range q.Tiers {
			args = append(args, v)
		}
	}
	if len(q.WorkModes) > 0 {
		where = append(where, "EXISTS (SELECT 1 FROM json_each(p.work_modes) WHERE json_each.value IN ("+placeholders(len(q.WorkModes))+"))")
		for _, v := range q.WorkModes {
			args = append(args, v)
		}
	}
	// SQLite's LIKE stops reading a pattern at a NUL, so drop them.
	if s := strings.TrimSpace(strings.ReplaceAll(q.Search, "\x00", "")); s != "" {
		like := "%" + escapeLike(strings.ToLower(s)) + "%"
		// zelverra_lower folds all of Unicode the way strings.ToLower does;
		// SQLite's own lower() only folds ASCII.
		where = append(where, `(zelverra_lower(p.title) LIKE ? ESCAPE '\' OR zelverra_lower(p.company) LIKE ? ESCAPE '\')`)
		args = append(args, like, like)
	}
	cond := strings.Join(where, " AND ")

	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM postings p WHERE "+cond, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count postings: %w", err)
	}

	col, ok := sortColumns[q.Sort]
	if !ok {
		col, q.Desc = sortColumns[SortFound], true
	}
	dir := "ASC"
	if q.Desc {
		dir = "DESC"
	}
	limit := q.Limit
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	offset := max(q.Offset, 0)

	sqlText := fmt.Sprintf(`
SELECT p.id, p.source_id, p.external_key, p.company, p.title, p.locations, p.work_modes,
       p.salary, p.url, p.apply_url, p.status, p.content_hash, p.duplicate_of, p.posted_at,
       p.first_seen_at, p.last_seen_at, p.closed_at, p.tier, p.filter_code, p.filter_rule_id,
       p.filter_detail, p.ghost_score, p.ghost_flagged_at, p.ghost_cleared_at,
       COALESCE(s.name, ''), %s AS evergreen
FROM postings p LEFT JOIN sources s ON s.id = p.source_id
WHERE %s
ORDER BY evergreen ASC, %s %s, p.id %s
LIMIT ? OFFSET ?`, evergreenSQL, cond, col, dir, dir)
	rows, err := s.db.QueryContext(ctx, sqlText, append(args, limit, offset)...)
	if err != nil {
		return nil, 0, fmt.Errorf("list postings: %w", err)
	}
	defer rows.Close()
	var out []Row
	for rows.Next() {
		var r Row
		p := &r.Posting
		if err := rows.Scan(&p.ID, &p.SourceID, &p.ExternalKey, &p.Company, &p.Title, &p.Locations, &p.WorkModes,
			&p.Salary, &p.Url, &p.ApplyUrl, &p.Status, &p.ContentHash, &p.DuplicateOf, &p.PostedAt,
			&p.FirstSeenAt, &p.LastSeenAt, &p.ClosedAt, &p.Tier, &p.FilterCode, &p.FilterRuleID,
			&p.FilterDetail, &p.GhostScore, &p.GhostFlaggedAt, &p.GhostClearedAt,
			&r.SourceName, &r.Evergreen); err != nil {
			return nil, 0, fmt.Errorf("read posting row: %w", err)
		}
		if err := r.decode(); err != nil {
			return nil, 0, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list postings: %w", err)
	}
	return out, total, nil
}

// Get returns one posting with its source name.
func (s *Store) Get(ctx context.Context, id int64) (Row, error) {
	p, err := s.q.GetPosting(ctx, id)
	if err != nil {
		return Row{}, fmt.Errorf("read posting %d: %w", id, err)
	}
	r := Row{Posting: p}
	if p.SourceID.Valid {
		src, err := s.q.GetSource(ctx, p.SourceID.Int64)
		if err != nil && err != sql.ErrNoRows {
			return Row{}, fmt.Errorf("read source of posting %d: %w", id, err)
		}
		r.SourceName = src.Name
	}
	if r.EvergreenPhrases, err = s.q.ListCurrentEvergreenPhrases(ctx, id); err != nil {
		return Row{}, fmt.Errorf("read evergreen phrases of posting %d: %w", id, err)
	}
	if r.EvergreenPhrases == nil {
		r.EvergreenPhrases = []string{}
	}
	r.Evergreen = len(r.EvergreenPhrases) > 0
	return r, r.decode()
}

// GetMany returns the postings with these ids, as Get would, in the order
// of ids, in two reads however many there are. An id with no posting is
// left out.
func (s *Store) GetMany(ctx context.Context, ids []int64) ([]Row, error) {
	if len(ids) == 0 {
		return []Row{}, nil
	}
	ps, err := s.q.ListPostingsByIDs(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("read postings: %w", err)
	}
	phrases, err := s.q.ListCurrentEvergreenPhrasesFor(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("read evergreen phrases of postings: %w", err)
	}
	byID := make(map[int64]*Row, len(ps))
	for _, p := range ps {
		byID[p.Posting.ID] = &Row{Posting: p.Posting, SourceName: p.SourceName, EvergreenPhrases: []string{}}
	}
	for _, ph := range phrases {
		if r := byID[ph.PostingID]; r != nil {
			r.EvergreenPhrases = append(r.EvergreenPhrases, ph.Phrase)
		}
	}
	out := make([]Row, 0, len(ps))
	for _, id := range ids {
		r := byID[id]
		if r == nil {
			continue
		}
		r.Evergreen = len(r.EvergreenPhrases) > 0
		if err := r.decode(); err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, nil
}

// Versions returns a posting's history, newest first.
func (s *Store) Versions(ctx context.Context, id int64) ([]store.PostingVersion, error) {
	v, err := s.q.ListPostingVersions(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("read versions of posting %d: %w", id, err)
	}
	return v, nil
}

// SetStatus changes a posting's status.
func (s *Store) SetStatus(ctx context.Context, id int64, status string) error {
	if err := s.q.SetPostingStatus(ctx, store.SetPostingStatusParams{Status: status, ID: id}); err != nil {
		return fmt.Errorf("set status of posting %d: %w", id, err)
	}
	return nil
}

func (r *Row) decode() error {
	if err := json.Unmarshal([]byte(r.Locations), &r.LocationList); err != nil {
		return fmt.Errorf("decode locations of posting %d: %w", r.ID, err)
	}
	if err := json.Unmarshal([]byte(r.WorkModes), &r.WorkModeList); err != nil {
		return fmt.Errorf("decode work modes of posting %d: %w", r.ID, err)
	}
	return nil
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
