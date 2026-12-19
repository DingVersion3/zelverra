// Package postings stores normalized postings. A content hash spots
// duplicates and edits; every version is kept, nothing is overwritten.
package postings

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/dbtime"
	"github.com/DingVersion3/zelverra/internal/rules"
	"github.com/DingVersion3/zelverra/internal/sources"
)

// Version kinds, in posting_versions.kind.
const (
	VersionFirstSeen = "first_seen"
	VersionEdited    = "edited"
	VersionClosed    = "closed"
	VersionReopened  = "reopened"
)

// Store reads and writes postings.
type Store struct {
	db  *sql.DB
	q   *store.Queries
	now func() time.Time

	// OnChange, when set, is called after postings were stored or closed,
	// or the rules re-run over them, so work that reads postings (AI
	// extraction, ghost scoring) can start. It must not block.
	OnChange func()
}

// changed reports a change to OnChange.
func (s *Store) changed() {
	if s.OnChange != nil {
		s.OnChange()
	}
}

// New returns a store over db.
func New(db *sql.DB) *Store {
	return &Store{db: db, q: store.New(db), now: time.Now}
}

// IngestResult counts what one fetch changed.
type IngestResult struct {
	New     int // postings seen for the first time (duplicates not counted)
	Changed int // postings whose content changed
	Closed  int // postings that disappeared from a complete source
	Reopen  int // closed postings that came back
}

// normText lower-cases s and collapses whitespace. A NUL counts as
// whitespace, so text can never contain the NUL that ContentHash puts
// between fields.
func normText(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(strings.ToLower(s), "\x00", " ")), " ")
}

// locEscaper escapes the "|" that ContentHash puts between locations, so
// ["a|b", "c"] and ["a", "b|c"] hash differently. Ordinary locations are
// unchanged, so their hashes are too.
var locEscaper = strings.NewReplacer(`\`, `\\`, "|", `\|`)

// ContentHash identifies a posting's content: company, title, locations and
// text, with case and whitespace ignored.
func ContentHash(p sources.Posting) string {
	norm := normText
	locs := make([]string, len(p.Locations))
	for i, l := range p.Locations {
		locs[i] = locEscaper.Replace(norm(l))
	}
	sort.Strings(locs)
	h := sha256.New()
	for _, part := range []string{norm(p.Company), norm(p.Title), strings.Join(locs, "|"), norm(p.Description)} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Ingest stores one fetch's postings for sourceID in a single transaction.
// When res.Complete is set, open postings from this source that are missing
// from res are closed.
func (s *Store) Ingest(ctx context.Context, sourceID int64, res sources.Result) (IngestResult, error) {
	var out IngestResult
	err := s.inTx(ctx, func(q *store.Queries) error {
		now := s.now()
		set, err := rules.Load(ctx, q)
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, p := range res.Postings {
			if p.Key == "" || seen[p.Key] {
				continue
			}
			seen[p.Key] = true
			change, err := upsert(ctx, q, sourceID, p, now, set)
			if err != nil {
				return err
			}
			switch change {
			case changeNew:
				out.New++
			case changeEdited:
				out.Changed++
			case changeReopened:
				out.Reopen++
			}
		}
		if !res.Complete {
			return nil
		}
		open, err := q.ListOpenPostingKeysForSource(ctx, sql.NullInt64{Int64: sourceID, Valid: true})
		if err != nil {
			return fmt.Errorf("list open postings for source %d: %w", sourceID, err)
		}
		for _, row := range open {
			if seen[row.ExternalKey] {
				continue
			}
			if err := closePosting(ctx, q, row.ID, now); err != nil {
				return err
			}
			out.Closed++
		}
		return nil
	})
	if err == nil && out.New+out.Changed+out.Reopen+out.Closed > 0 {
		s.changed()
	}
	return out, err
}

// Upsert stores a single posting, such as a pasted link, and returns its id.
func (s *Store) Upsert(ctx context.Context, sourceID int64, p sources.Posting) (int64, error) {
	var id int64
	err := s.inTx(ctx, func(q *store.Queries) error {
		set, err := rules.Load(ctx, q)
		if err != nil {
			return err
		}
		if _, err := upsert(ctx, q, sourceID, p, s.now(), set); err != nil {
			return err
		}
		row, err := q.GetPostingByKey(ctx, p.Key)
		if err != nil {
			return fmt.Errorf("read stored posting: %w", err)
		}
		id = row.ID
		return nil
	})
	if err == nil {
		s.changed()
	}
	return id, err
}

type change int

const (
	changeNone change = iota
	changeNew
	changeDuplicate
	changeEdited
	changeReopened
)

func upsert(ctx context.Context, q *store.Queries, sourceID int64, p sources.Posting, now time.Time, set rules.Set) (change, error) {
	if p.Partial {
		return sighting(ctx, q, sourceID, p.Key, now)
	}
	p.Title, p.Company = capField(p.Title, maxTitle), capField(p.Company, maxCompany)
	p.Locations = capLocations(p.Locations)
	// Links come from third parties: only https links reach the screen.
	p.URL, p.ApplyURL = sources.SafeLink(p.URL), sources.SafeLink(p.ApplyURL)
	if p.ApplyURL == "" {
		p.ApplyURL = p.URL
	}
	p.Description = capText(p.Description)
	p.PostedAt = plausiblePostedAt(p.PostedAt, now)
	hash := ContentHash(p)
	locs, modes, err := encodeLists(p)
	if err != nil {
		return changeNone, err
	}
	src := sql.NullInt64{Int64: sourceID, Valid: sourceID != 0}
	at := dbtime.Format(now)

	existing, err := q.GetPostingByKey(ctx, p.Key)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		var dupOf sql.NullInt64
		var demote int64 // a less trusted copy to hide behind this one
		orig, err := q.FindPostingByHash(ctx, store.FindPostingByHashParams{ContentHash: hash, ExternalKey: p.Key})
		switch {
		case err == nil && trust(p.Key) > trust(orig.ExternalKey):
			// A feed must not be able to hide the company's own posting
			// behind a copy with its own apply link: the trusted copy wins.
			demote = orig.ID
		case err == nil:
			dupOf = sql.NullInt64{Int64: orig.ID, Valid: true}
		case !errors.Is(err, sql.ErrNoRows):
			return changeNone, fmt.Errorf("look up duplicate of %s: %w", p.Key, err)
		}
		row, err := q.CreatePosting(ctx, store.CreatePostingParams{
			SourceID: src, ExternalKey: p.Key, Company: p.Company, Title: p.Title,
			Locations: locs, WorkModes: modes, Salary: p.Salary, Url: p.URL, ApplyUrl: p.ApplyURL,
			ContentHash: hash, DuplicateOf: dupOf, PostedAt: dbtime.Null(p.PostedAt),
			FirstSeenAt: at, LastSeenAt: at,
		})
		if err != nil {
			return changeNone, fmt.Errorf("store posting %s: %w", p.Key, err)
		}
		if err := addVersion(ctx, q, row.ID, VersionFirstSeen, hash, p.Title, p.Description, at); err != nil {
			return changeNone, err
		}
		if err := applyRules(ctx, q, row.ID, row.Status, hash, p, set); err != nil {
			return changeNone, err
		}
		if demote != 0 {
			if err := q.MakeDuplicateOf(ctx, store.MakeDuplicateOfParams{OriginalID: sql.NullInt64{Int64: row.ID, Valid: true}, CopyID: demote}); err != nil {
				return changeNone, fmt.Errorf("hide less trusted copy of %s: %w", p.Key, err)
			}
		}
		if dupOf.Valid {
			return changeDuplicate, nil
		}
		return changeNew, nil
	case err != nil:
		return changeNone, fmt.Errorf("look up posting %s: %w", p.Key, err)
	}

	wasClosed := existing.ClosedAt.Valid
	if existing.ContentHash != hash {
		if err := q.UpdatePostingContent(ctx, store.UpdatePostingContentParams{
			SourceID: src, Company: p.Company, Title: p.Title, Locations: locs, WorkModes: modes,
			Salary: p.Salary, Url: p.URL, ApplyUrl: p.ApplyURL, ContentHash: hash,
			PostedAt: dbtime.Null(p.PostedAt), LastSeenAt: at, ID: existing.ID,
		}); err != nil {
			return changeNone, fmt.Errorf("update posting %s: %w", p.Key, err)
		}
		kind, ch := VersionEdited, changeEdited
		if wasClosed {
			kind, ch = VersionReopened, changeReopened
		}
		if err := applyRules(ctx, q, existing.ID, existing.Status, hash, p, set); err != nil {
			return changeNone, err
		}
		return ch, addVersion(ctx, q, existing.ID, kind, hash, p.Title, p.Description, at)
	}

	if err := q.TouchPosting(ctx, store.TouchPostingParams{SourceID: src, LastSeenAt: at, ID: existing.ID}); err != nil {
		return changeNone, fmt.Errorf("touch posting %s: %w", p.Key, err)
	}
	if wasClosed {
		return changeReopened, addVersion(ctx, q, existing.ID, VersionReopened, hash, p.Title, p.Description, at)
	}
	return changeNone, nil
}

// postedSlack is how far in the future a posted date may be and still be
// kept: a board in a time zone ahead of the clock, or a clock a little
// behind, can give a date up to a day ahead.
const postedSlack = 24 * time.Hour

// plausiblePostedAt returns t, or the zero time (unknown) when it cannot be
// a real posted date: before 1970, after 9999, or more than postedSlack
// after now. A source can send dates Go reads but the stored layout cannot
// read back (year 146140482, or -1), and one unreadable stored time would
// break everything that reads closed postings' spans.
func plausiblePostedAt(t, now time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	if y := t.UTC().Year(); y < 1970 || y > 9999 || t.After(now.Add(postedSlack)) {
		return time.Time{}
	}
	return t
}

// maxDescription caps stored posting text. Real postings are well under
// this; a source that sends megabytes on every check would otherwise grow
// the version history without limit.
const maxDescription = 256 << 10

// Limits, in characters, on the short fields of a posting. Real values are
// far shorter; a source sending more is broken or hostile, and the rules
// read these fields on every check. The company limit matches the longest
// name the Companies screen accepts, so a saved name can always match.
const (
	maxTitle     = 500
	maxCompany   = 200
	maxLocation  = 200
	maxLocations = 50
)

// capField trims s and cuts it to at most max characters.
func capField(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s // max bytes is at most max characters
	}
	n := 0
	for i := range s {
		if n == max {
			return strings.TrimSpace(s[:i])
		}
		n++
	}
	return s
}

// capLocations keeps at most maxLocations non-empty locations, each cut to
// maxLocation characters.
func capLocations(locs []string) []string {
	if locs == nil {
		return nil
	}
	out := make([]string, 0, min(len(locs), maxLocations))
	for _, l := range locs {
		if len(out) == maxLocations {
			break
		}
		if l = capField(l, maxLocation); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func capText(s string) string {
	if len(s) <= maxDescription {
		return s
	}
	cut := maxDescription
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// trust ranks where a posting came from, to decide which of two identical
// copies is shown: the company's own board (or a link the user pasted), then
// the government's job site, then feeds.
func trust(key string) int {
	kind, _, _ := strings.Cut(key, ":")
	switch sources.Kind(kind) {
	case sources.KindGreenhouse, sources.KindLever, sources.KindAshby, sources.KindSmartRecruiters, sources.KindLink:
		return 3
	case sources.KindUSAJobs:
		return 2
	}
	return 1
}

// sighting records that a stored posting is still listed, keeping its
// content. A partial posting that is not stored yet is ignored.
func sighting(ctx context.Context, q *store.Queries, sourceID int64, key string, now time.Time) (change, error) {
	existing, err := q.GetPostingByKey(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return changeNone, nil
	}
	if err != nil {
		return changeNone, fmt.Errorf("look up posting %s: %w", key, err)
	}
	at := dbtime.Format(now)
	src := sql.NullInt64{Int64: sourceID, Valid: sourceID != 0}
	if err := q.TouchPosting(ctx, store.TouchPostingParams{SourceID: src, LastSeenAt: at, ID: existing.ID}); err != nil {
		return changeNone, fmt.Errorf("touch posting %s: %w", key, err)
	}
	if !existing.ClosedAt.Valid {
		return changeNone, nil
	}
	last, err := q.LatestPostingVersion(ctx, existing.ID)
	if err != nil {
		return changeNone, fmt.Errorf("read latest version of posting %d: %w", existing.ID, err)
	}
	return changeReopened, addVersion(ctx, q, existing.ID, VersionReopened, last.ContentHash, last.Title, last.Description, at)
}

// Known returns a lookup of stored postings by key, for adapters that fetch
// details only for postings they have not seen.
func (s *Store) Known(ctx context.Context) sources.Known {
	return func(key string) (string, bool) {
		row, err := s.q.GetPostingByKey(ctx, key)
		if err != nil {
			// Unknown, or unreadable: either way the adapter fetches details.
			return "", false
		}
		return row.Title, true
	}
}

func closePosting(ctx context.Context, q *store.Queries, id int64, now time.Time) error {
	at := dbtime.Format(now)
	last, err := q.LatestPostingVersion(ctx, id)
	if err != nil {
		return fmt.Errorf("read latest version of posting %d: %w", id, err)
	}
	if err := q.ClosePosting(ctx, store.ClosePostingParams{ClosedAt: sql.NullString{String: at, Valid: true}, ID: id}); err != nil {
		return fmt.Errorf("close posting %d: %w", id, err)
	}
	return addVersion(ctx, q, id, VersionClosed, last.ContentHash, last.Title, last.Description, at)
}

func addVersion(ctx context.Context, q *store.Queries, postingID int64, kind, hash, title, desc, at string) error {
	if err := q.CreatePostingVersion(ctx, store.CreatePostingVersionParams{
		PostingID: postingID, Kind: kind, ContentHash: hash, Title: title, Description: desc, SeenAt: at,
	}); err != nil {
		return fmt.Errorf("record %s version of posting %d: %w", kind, postingID, err)
	}
	return nil
}

func encodeLists(p sources.Posting) (string, string, error) {
	locs := p.Locations
	if locs == nil {
		locs = []string{}
	}
	modes := p.WorkModes
	if modes == nil {
		modes = []sources.WorkMode{}
	}
	l, err := json.Marshal(locs)
	if err != nil {
		return "", "", fmt.Errorf("encode locations: %w", err)
	}
	m, err := json.Marshal(modes)
	if err != nil {
		return "", "", fmt.Errorf("encode work modes: %w", err)
	}
	return string(l), string(m), nil
}

func (s *Store) inTx(ctx context.Context, fn func(q *store.Queries) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	if err := fn(s.q.WithTx(tx)); err != nil {
		tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}
