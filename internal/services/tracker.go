package services

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/dbtime"
	"github.com/DingVersion3/zelverra/internal/postings"
)

// TrackerStatuses are the statuses a tracked job can have, in pipeline
// order. Shortlisting a posting (PostingService.Shortlist) puts it in the
// tracker.
var TrackerStatuses = []PostingStatus{
	StatusShortlisted, StatusReady, StatusApplied, StatusInterviewing,
	StatusRejected, StatusOffer, StatusNoResponse,
}

// TrackerSort orders the tracker.
type TrackerSort string

const (
	TrackerSortUpdated TrackerSort = "updated" // last status change, newest first (default)
	TrackerSortStatus  TrackerSort = "status"  // pipeline order, then last change
	TrackerSortCompany TrackerSort = "company" // A to Z
	TrackerSortTitle   TrackerSort = "title"   // A to Z
)

// TrackerQuery selects the tracker's rows. An empty Status shows every
// tracked job.
type TrackerQuery struct {
	Status PostingStatus `json:"status"`
	Sort   TrackerSort   `json:"sort"`
	// Desc reverses the sort.
	Desc bool `json:"desc"`
}

// StatusChange is one entry in a tracked job's status history.
type StatusChange struct {
	Status PostingStatus `json:"status"`
	At     string        `json:"at"` // RFC 3339
}

// TrackedJob is one row of the tracker.
type TrackedJob struct {
	PostingID int64         `json:"postingId"`
	Title     string        `json:"title"`
	Company   string        `json:"company"`
	Tier      CompanyTier   `json:"tier"`
	Status    PostingStatus `json:"status"`
	// URL is the posting; ApplyURL is where to apply, the posting's own
	// URL when the source gives no separate apply link. Open both in the
	// system browser.
	URL      string `json:"url"`
	ApplyURL string `json:"applyUrl"`
	// ShortlistedAt is when it entered the tracker; StatusChangedAt is the
	// last status change. Both RFC 3339.
	ShortlistedAt   string `json:"shortlistedAt"`
	StatusChangedAt string `json:"statusChangedAt"`
	// Closed is true when the posting has left its board; the snapshot
	// still holds its text.
	Closed bool `json:"closed"`
	// SuggestNoResponse is true when the job has been applied for with
	// nothing logged for the no-response window: offer to mark it no
	// response, or to dismiss the suggestion.
	SuggestNoResponse bool `json:"suggestNoResponse"`
	// DaysSinceChange is whole days since StatusChangedAt.
	DaysSinceChange int `json:"daysSinceChange"`
	// GhostFlagged is true when ghost scoring flagged the posting: it
	// stays in the tracker, marked. GhostScore is its score, 0 to 100.
	GhostFlagged bool `json:"ghostFlagged"`
	GhostScore   int  `json:"ghostScore"`
}

// TrackerCount is how many tracked jobs have one status.
type TrackerCount struct {
	Status PostingStatus `json:"status"`
	Count  int           `json:"count"`
}

// TrackerView is the tracker screen: the rows the query selects and a
// count for every status, for the filter tabs.
type TrackerView struct {
	Jobs   []TrackedJob   `json:"jobs"`
	Counts []TrackerCount `json:"counts"` // every status in TrackerStatuses, in that order
	Total  int            `json:"total"`  // every tracked job
	// NoResponseDays is the window behind SuggestNoResponse.
	NoResponseDays int `json:"noResponseDays"`
}

// PostingSnapshot is a posting's text as it was when it was shortlisted.
type PostingSnapshot struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	SeenAt      string `json:"seenAt"` // when Zelverra saw this text, RFC 3339
}

// TrackedJobDetail is one tracked job with its snapshot and history.
type TrackedJobDetail struct {
	Job      TrackedJob      `json:"job"`
	Snapshot PostingSnapshot `json:"snapshot"`
	// History is every status change, oldest first; the first is
	// shortlisted.
	History []StatusChange `json:"history"`
}

// TrackerService serves the tracker. A posting is tracked from when it is
// shortlisted (PostingService.Shortlist) until it is removed; its status is
// the posting's own, and every change is logged in its history.
type TrackerService struct {
	db       *sql.DB
	q        *store.Queries
	store    *postings.Store
	settings *SettingsService

	// Rescore, when set, is called after a change ghost scoring reads: a
	// no response logged or taken back, or a job removed with its history.
	// It must not block.
	Rescore func()
}

// NewTrackerService returns the service. ps re-runs the rules over a
// posting taken out of the tracker.
func NewTrackerService(db *sql.DB, ps *postings.Store) *TrackerService {
	q := store.New(db)
	// The tracker only reads the no-response window, so it needs no secrets
	// or erase hooks.
	return &TrackerService{db: db, q: q, store: ps, settings: &SettingsService{q: q}}
}

// trackerList is one fixed ORDER BY of the tracker list.
type trackerList func(ctx context.Context, status string) ([]store.Posting, error)

// lists returns the query for a sort, ascending or descending. Every sort
// is its own SQL query, so nothing from the screen is built into SQL.
func (s *TrackerService) lists(sort TrackerSort) (asc, desc trackerList, ok bool) {
	switch sort {
	case "", TrackerSortUpdated:
		// Newest first is the natural order, so Desc reverses it to oldest
		// first.
		return s.q.ListTrackedUpdatedDesc, s.q.ListTrackedUpdatedAsc, true
	case TrackerSortStatus:
		return s.q.ListTrackedStatusAsc, s.q.ListTrackedStatusDesc, true
	case TrackerSortCompany:
		return s.q.ListTrackedCompanyAsc, s.q.ListTrackedCompanyDesc, true
	case TrackerSortTitle:
		return s.q.ListTrackedTitleAsc, s.q.ListTrackedTitleDesc, true
	}
	return nil, nil, false
}

// GetTracker returns the tracked jobs the query selects.
func (s *TrackerService) GetTracker(ctx context.Context, query TrackerQuery) (TrackerView, error) {
	if query.Status != "" && !slices.Contains(TrackerStatuses, query.Status) {
		return TrackerView{}, fmt.Errorf("%q is not a tracker status", query.Status)
	}
	asc, desc, ok := s.lists(query.Sort)
	if !ok {
		return TrackerView{}, fmt.Errorf("unknown sort %q", query.Sort)
	}
	list := asc
	if query.Desc {
		list = desc
	}
	window, err := s.settings.GetNoResponseDays(ctx)
	if err != nil {
		return TrackerView{}, err
	}
	rows, err := list(ctx, string(query.Status))
	if err != nil {
		return TrackerView{}, fmt.Errorf("list tracked jobs: %w", err)
	}
	counts, err := s.q.CountTrackedByStatus(ctx)
	if err != nil {
		return TrackerView{}, fmt.Errorf("count tracked jobs: %w", err)
	}
	v := TrackerView{Jobs: make([]TrackedJob, 0, len(rows)), Counts: make([]TrackerCount, 0, len(TrackerStatuses)), NoResponseDays: window}
	byStatus := map[PostingStatus]int{}
	for _, c := range counts {
		byStatus[PostingStatus(c.Status)] = int(c.N)
		v.Total += int(c.N)
	}
	for _, st := range TrackerStatuses {
		v.Counts = append(v.Counts, TrackerCount{Status: st, Count: byStatus[st]})
	}
	now := nowFunc()
	for _, p := range rows {
		j, err := trackedJob(p, now, window)
		if err != nil {
			return TrackerView{}, err
		}
		v.Jobs = append(v.Jobs, j)
	}
	return v, nil
}

// GetTrackedJob returns one tracked job with its snapshot and history.
func (s *TrackerService) GetTrackedJob(ctx context.Context, postingID int64) (TrackedJobDetail, error) {
	p, err := s.q.GetTrackedPosting(ctx, postingID)
	if errors.Is(err, sql.ErrNoRows) {
		return TrackedJobDetail{}, notTracked(postingID)
	}
	if err != nil {
		return TrackedJobDetail{}, fmt.Errorf("read tracked job %d: %w", postingID, err)
	}
	window, err := s.settings.GetNoResponseDays(ctx)
	if err != nil {
		return TrackedJobDetail{}, err
	}
	job, err := trackedJob(p, nowFunc(), window)
	if err != nil {
		return TrackedJobDetail{}, err
	}
	d := TrackedJobDetail{Job: job, History: []StatusChange{}}
	if d.Snapshot, err = s.snapshot(ctx, p); err != nil {
		return TrackedJobDetail{}, err
	}
	changes, err := s.q.ListStatusChanges(ctx, postingID)
	if err != nil {
		return TrackedJobDetail{}, fmt.Errorf("read history of tracked job %d: %w", postingID, err)
	}
	for _, c := range changes {
		d.History = append(d.History, StatusChange{Status: PostingStatus(c.Status), At: rfc3339(c.ChangedAt)})
	}
	return d, nil
}

// snapshot returns the posting's text as it was when it was shortlisted,
// or its latest text if that version is somehow gone.
func (s *TrackerService) snapshot(ctx context.Context, p store.Posting) (PostingSnapshot, error) {
	var v store.PostingVersion
	err := sql.ErrNoRows
	if p.SnapshotVersionID.Valid {
		v, err = s.q.GetPostingVersion(ctx, store.GetPostingVersionParams{ID: p.SnapshotVersionID.Int64, PostingID: p.ID})
	}
	if errors.Is(err, sql.ErrNoRows) {
		v, err = s.q.LatestPostingVersion(ctx, p.ID)
	}
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return PostingSnapshot{Title: p.Title}, nil
	case err != nil:
		return PostingSnapshot{}, fmt.Errorf("read snapshot of tracked job %d: %w", p.ID, err)
	}
	return PostingSnapshot{Title: v.Title, Description: v.Description, SeenAt: rfc3339(v.SeenAt)}, nil
}

// SetJobStatus moves a tracked job to any status in TrackerStatuses and
// logs the change. Setting the status it already has changes nothing.
func (s *TrackerService) SetJobStatus(ctx context.Context, postingID int64, status PostingStatus) (TrackedJobDetail, error) {
	if !slices.Contains(TrackerStatuses, status) {
		return TrackedJobDetail{}, fmt.Errorf("%q is not a tracker status", status)
	}
	var prev PostingStatus
	err := runInTx(ctx, s.db, s.q, func(q *store.Queries) error {
		p, err := q.GetTrackedPosting(ctx, postingID)
		if errors.Is(err, sql.ErrNoRows) {
			return notTracked(postingID)
		}
		if err != nil {
			return fmt.Errorf("read tracked job %d: %w", postingID, err)
		}
		if prev = PostingStatus(p.Status); prev == status {
			return nil
		}
		at := dbtime.Format(nowFunc())
		if _, err := q.SetTrackedStatus(ctx, store.SetTrackedStatusParams{
			Status: string(status), StatusChangedAt: sql.NullString{String: at, Valid: true}, ID: postingID,
		}); err != nil {
			return fmt.Errorf("set status of tracked job %d: %w", postingID, err)
		}
		if err := q.CreateStatusChange(ctx, store.CreateStatusChangeParams{PostingID: postingID, Status: string(status), ChangedAt: at}); err != nil {
			return fmt.Errorf("log status change of tracked job %d: %w", postingID, err)
		}
		return nil
	})
	if err != nil {
		return TrackedJobDetail{}, err
	}
	if prev != status && (prev == StatusNoResponse || status == StatusNoResponse) {
		s.rescore()
	}
	return s.GetTrackedJob(ctx, postingID)
}

func (s *TrackerService) rescore() {
	if s.Rescore != nil {
		s.Rescore()
	}
}

// DismissNoResponse hides the no-response suggestion for a job. It comes
// back if another full window passes with nothing logged.
func (s *TrackerService) DismissNoResponse(ctx context.Context, postingID int64) (TrackedJobDetail, error) {
	n, err := s.q.DismissNoResponse(ctx, store.DismissNoResponseParams{
		NoResponseDismissedAt: sql.NullString{String: dbtime.Format(nowFunc()), Valid: true}, ID: postingID,
	})
	if err != nil {
		return TrackedJobDetail{}, fmt.Errorf("dismiss the no-response suggestion for job %d: %w", postingID, err)
	}
	if n == 0 {
		return TrackedJobDetail{}, notTracked(postingID)
	}
	return s.GetTrackedJob(ctx, postingID)
}

// RemoveFromTracker takes a job out of the tracker: the posting goes back
// to the postings list, and its tracker history is deleted.
func (s *TrackerService) RemoveFromTracker(ctx context.Context, postingID int64) error {
	err := runInTx(ctx, s.db, s.q, func(q *store.Queries) error {
		n, err := q.UntrackPosting(ctx, postingID)
		if err != nil {
			return fmt.Errorf("remove job %d from the tracker: %w", postingID, err)
		}
		if n == 0 {
			return notTracked(postingID)
		}
		if err := q.DeleteStatusChanges(ctx, postingID); err != nil {
			return fmt.Errorf("delete history of job %d: %w", postingID, err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.rescore()
	// Back in the postings list, it lands where the rules put it.
	if err := s.store.Rejudge(ctx, postingID); err != nil {
		return fmt.Errorf("run the rules over job %d after removing it from the tracker: %w", postingID, err)
	}
	return nil
}

func notTracked(id int64) error {
	return fmt.Errorf("posting %d is not in the tracker", id)
}

// trackedJob maps a tracked posting to a tracker row as of now.
func trackedJob(p store.Posting, now time.Time, window int) (TrackedJob, error) {
	j := TrackedJob{
		PostingID: p.ID, Title: p.Title, Company: p.Company, Tier: CompanyTier(p.Tier), Status: PostingStatus(p.Status),
		URL: p.Url, ApplyURL: p.ApplyUrl,
		ShortlistedAt: rfc3339(p.ShortlistedAt.String), StatusChangedAt: rfc3339(p.StatusChangedAt.String),
		Closed:       p.ClosedAt.Valid,
		GhostFlagged: p.GhostFlaggedAt.Valid, GhostScore: int(p.GhostScore),
	}
	if j.ApplyURL == "" {
		j.ApplyURL = j.URL
	}
	changed, err := dbtime.Parse(p.StatusChangedAt.String)
	if err != nil {
		return TrackedJob{}, fmt.Errorf("read last status change of tracked job %d: %w", p.ID, err)
	}
	j.DaysSinceChange = wholeDays(now.Sub(changed))
	// The window restarts when the user dismisses the suggestion.
	quietSince := changed
	if p.NoResponseDismissedAt.Valid {
		dismissed, err := dbtime.Parse(p.NoResponseDismissedAt.String)
		if err != nil {
			return TrackedJob{}, fmt.Errorf("read no-response dismissal of tracked job %d: %w", p.ID, err)
		}
		if dismissed.After(quietSince) {
			quietSince = dismissed
		}
	}
	j.SuggestNoResponse = j.Status == StatusApplied && wholeDays(now.Sub(quietSince)) >= window
	return j, nil
}

// wholeDays is d in whole days, never below zero.
func wholeDays(d time.Duration) int {
	if d < 0 {
		return 0
	}
	return int(d / (24 * time.Hour))
}

// runInTx runs fn on queries bound to one transaction, committing only if
// fn succeeds.
func runInTx(ctx context.Context, db *sql.DB, q *store.Queries, fn func(*store.Queries) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	if err := fn(q.WithTx(tx)); err != nil {
		tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}
