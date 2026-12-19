package services

import (
	"context"
	"fmt"
	"slices"
	"sync"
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

// TrackerService serves the tracker.
//
// Contract stub: it serves made-up jobs from memory until the tracker is
// built on the database.
type TrackerService struct {
	mu   sync.Mutex
	jobs []TrackedJobDetail
}

func NewTrackerService() *TrackerService {
	job := func(id int64, title, company string, st PostingStatus, changed string, days int, suggest bool) TrackedJobDetail {
		return TrackedJobDetail{
			Job: TrackedJob{
				PostingID: id, Title: title, Company: company, Tier: TierMidsizeSmall, Status: st,
				URL: fmt.Sprintf("https://example.com/jobs/%d", id), ApplyURL: fmt.Sprintf("https://example.com/jobs/%d/apply", id),
				ShortlistedAt: "2026-11-20T09:00:00Z", StatusChangedAt: changed, DaysSinceChange: days, SuggestNoResponse: suggest,
			},
			Snapshot: PostingSnapshot{
				Title: title, SeenAt: "2026-11-20T09:00:00Z",
				Description: "Made-up posting for the tracker stub.\n\nYou will build and run services in Go.",
			},
			History: []StatusChange{{Status: StatusShortlisted, At: "2026-11-20T09:00:00Z"}},
		}
	}
	jobs := []TrackedJobDetail{
		job(11, "Backend Engineer", "Acme Robotics", StatusApplied, "2026-11-22T10:00:00Z", 26, true),
		job(12, "Platform Engineer", "Globex", StatusInterviewing, "2026-12-10T15:30:00Z", 8, false),
		job(13, "Go Developer", "Initech", StatusShortlisted, "2026-11-20T09:00:00Z", 28, false),
	}
	jobs[0].History = append(jobs[0].History, StatusChange{Status: StatusApplied, At: "2026-11-22T10:00:00Z"})
	jobs[1].History = append(jobs[1].History,
		StatusChange{Status: StatusApplied, At: "2026-11-25T10:00:00Z"},
		StatusChange{Status: StatusInterviewing, At: "2026-12-10T15:30:00Z"})
	return &TrackerService{jobs: jobs}
}

// GetTracker returns the tracked jobs the query selects.
func (s *TrackerService) GetTracker(ctx context.Context, query TrackerQuery) (TrackerView, error) {
	if query.Status != "" && !slices.Contains(TrackerStatuses, query.Status) {
		return TrackerView{}, fmt.Errorf("%q is not a tracker status", query.Status)
	}
	switch query.Sort {
	case "", TrackerSortUpdated, TrackerSortStatus, TrackerSortCompany, TrackerSortTitle:
	default:
		return TrackerView{}, fmt.Errorf("unknown sort %q", query.Sort)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v := TrackerView{Jobs: []TrackedJob{}, Total: len(s.jobs), NoResponseDays: DefaultNoResponseDays}
	for _, st := range TrackerStatuses {
		c := TrackerCount{Status: st}
		for _, j := range s.jobs {
			if j.Job.Status == st {
				c.Count++
			}
		}
		v.Counts = append(v.Counts, c)
	}
	for _, j := range s.jobs {
		if query.Status == "" || j.Job.Status == query.Status {
			v.Jobs = append(v.Jobs, j.Job)
		}
	}
	return v, nil
}

// GetTrackedJob returns one tracked job with its snapshot and history.
func (s *TrackerService) GetTrackedJob(ctx context.Context, postingID int64) (TrackedJobDetail, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobs {
		if j.Job.PostingID == postingID {
			return j, nil
		}
	}
	return TrackedJobDetail{}, fmt.Errorf("posting %d is not in the tracker", postingID)
}

// SetJobStatus moves a tracked job to any status in TrackerStatuses and
// logs the change. Setting the status it already has changes nothing.
func (s *TrackerService) SetJobStatus(ctx context.Context, postingID int64, status PostingStatus) (TrackedJobDetail, error) {
	if !slices.Contains(TrackerStatuses, status) {
		return TrackedJobDetail{}, fmt.Errorf("%q is not a tracker status", status)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.jobs {
		j := &s.jobs[i]
		if j.Job.PostingID != postingID {
			continue
		}
		if j.Job.Status != status {
			at := "2026-12-18T12:00:00Z"
			j.Job.Status, j.Job.StatusChangedAt, j.Job.DaysSinceChange, j.Job.SuggestNoResponse = status, at, 0, false
			j.History = append(j.History, StatusChange{Status: status, At: at})
		}
		return *j, nil
	}
	return TrackedJobDetail{}, fmt.Errorf("posting %d is not in the tracker", postingID)
}

// DismissNoResponse hides the no-response suggestion for a job. It comes
// back if another full window passes with nothing logged.
func (s *TrackerService) DismissNoResponse(ctx context.Context, postingID int64) (TrackedJobDetail, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.jobs {
		if s.jobs[i].Job.PostingID == postingID {
			s.jobs[i].Job.SuggestNoResponse = false
			return s.jobs[i], nil
		}
	}
	return TrackedJobDetail{}, fmt.Errorf("posting %d is not in the tracker", postingID)
}

// RemoveFromTracker takes a job out of the tracker: the posting goes back
// to the postings list, and its tracker history is deleted.
func (s *TrackerService) RemoveFromTracker(ctx context.Context, postingID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.jobs {
		if s.jobs[i].Job.PostingID == postingID {
			s.jobs = append(s.jobs[:i:i], s.jobs[i+1:]...)
			return nil
		}
	}
	return fmt.Errorf("posting %d is not in the tracker", postingID)
}
