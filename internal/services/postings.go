package services

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/dbtime"
	"github.com/DingVersion3/zelverra/internal/postings"
	"github.com/DingVersion3/zelverra/internal/sources"
)

// nowFunc is the clock; tests replace it.
var nowFunc = time.Now

// PostingStatus is where a posting is in the pipeline.
type PostingStatus string

const (
	StatusFound         PostingStatus = "found"
	StatusFilteredOut   PostingStatus = "filtered_out"
	StatusNeedsYourCall PostingStatus = "needs_your_call"
	StatusShortlisted   PostingStatus = "shortlisted"
	StatusReady         PostingStatus = "ready"
	StatusApplied       PostingStatus = "applied"
	StatusInterviewing  PostingStatus = "interviewing"
	StatusRejected      PostingStatus = "rejected"
	StatusOffer         PostingStatus = "offer"
	StatusNoResponse    PostingStatus = "no_response"
)

// WorkMode is where the work happens.
type WorkMode string

const (
	WorkModeRemote WorkMode = "remote"
	WorkModeHybrid WorkMode = "hybrid"
	WorkModeOnsite WorkMode = "onsite"
)

// PostingSort is a column the postings list can sort by.
type PostingSort string

const (
	SortByFound   PostingSort = "found"
	SortByPosted  PostingSort = "posted"
	SortByTitle   PostingSort = "title"
	SortByCompany PostingSort = "company"
	SortByStatus  PostingSort = "status"
)

// VersionKind is one event in a posting's history.
type VersionKind string

const (
	VersionFirstSeen VersionKind = "first_seen"
	VersionEdited    VersionKind = "edited"
	VersionClosed    VersionKind = "closed"
	VersionReopened  VersionKind = "reopened"
)

// ExtractionState says whether AI extraction has read a posting yet.
type ExtractionState string

const (
	// ExtractionPending: waiting for an AI model to read it. Facts are empty.
	ExtractionPending ExtractionState = "pending"
	// ExtractionDone: the facts below were read from the current text.
	ExtractionDone ExtractionState = "done"
	// ExtractionFailed: every try failed; Error says why. Facts are empty.
	ExtractionFailed ExtractionState = "failed"
	// ExtractionSkipped: the user's rules filtered the posting out before
	// any AI call, so it was not read. Facts are empty.
	ExtractionSkipped ExtractionState = "skipped"
	// ExtractionNoModel: no AI model is set up or none passed the check
	// set, so nothing can read it yet. Facts are empty.
	ExtractionNoModel ExtractionState = "no_model"
)

// Seniority is a seniority level read from a posting: intern, entry, mid,
// senior, lead or director. Empty when the posting doesn't say.
type Seniority string

// SalaryPeriod is what a salary figure is paid per.
type SalaryPeriod string

const (
	SalaryHour  SalaryPeriod = "hour"
	SalaryDay   SalaryPeriod = "day"
	SalaryWeek  SalaryPeriod = "week"
	SalaryMonth SalaryPeriod = "month"
	SalaryYear  SalaryPeriod = "year"
)

// SalaryFacts is the pay a posting states. Min and Max are equal for a
// single figure; either may be missing ("up to $30 an hour").
type SalaryFacts struct {
	Min      *float64     `json:"min"`
	Max      *float64     `json:"max"`
	Currency string       `json:"currency"` // ISO 4217, such as USD
	Period   SalaryPeriod `json:"period"`
	// Text is the pay written out for display, such as "$25–$30 an hour".
	Text string `json:"text"`
}

// FactField names a fact an ambiguity is about.
type FactField string

const (
	FactSeniority FactField = "seniority"
	FactYears     FactField = "years_required"
	FactStack     FactField = "stack"
	FactWorkModes FactField = "work_modes"
	FactLocations FactField = "locations"
	FactSalary    FactField = "salary"
	FactOther     FactField = "other"
)

// Ambiguity is something the model found unclear instead of guessing. In
// phase 5 each becomes a question in the review queue.
type Ambiguity struct {
	Field FactField `json:"field"`
	// Phrase is the exact words from the posting, such as "backend-leaning
	// generalist".
	Phrase string `json:"phrase"`
	// Question asks the user what it means for them, in plain words.
	Question string `json:"question"`
}

// PostingQuery selects and orders the postings list. Empty filters mean no
// filter, except that filtered-out postings are hidden unless Statuses asks
// for them.
type PostingQuery struct {
	Statuses   []PostingStatus `json:"statuses"`
	WorkModes  []WorkMode      `json:"workModes"`
	Tiers      []CompanyTier   `json:"tiers"`
	Search     string          `json:"search"`
	Sort       PostingSort     `json:"sort"`
	Descending bool            `json:"descending"`
	// IncludeClosed also lists postings that left their board.
	IncludeClosed bool `json:"includeClosed"`
	// Limit is 1–500 (default 100).
	Limit  int `json:"limit"`
	Offset int `json:"offset"`
}

// PostingSummary is one row of the postings list.
type PostingSummary struct {
	ID        int64         `json:"id"`
	Title     string        `json:"title"`
	Company   string        `json:"company"`
	Locations []string      `json:"locations"`
	WorkModes []WorkMode    `json:"workModes"`
	Salary    string        `json:"salary"`
	Status    PostingStatus `json:"status"`
	Tier      CompanyTier   `json:"tier"`
	// FilterReason says in plain words why the user's rules hide this
	// posting, or is "" when they don't.
	FilterReason string `json:"filterReason"`
	// FilterSettings names the settings screen where the user can change
	// what hides this posting, or is "" when nothing hides it.
	FilterSettings FilterSettings `json:"filterSettings"`
	// FoundAt is when Zelverra first saw it; PostedAt is when the source
	// says it was published, or "" if unknown. Both RFC 3339.
	FoundAt  string `json:"foundAt"`
	PostedAt string `json:"postedAt"`
	// Closed is true when the posting has left its board.
	Closed     bool   `json:"closed"`
	SourceName string `json:"sourceName"`
	URL        string `json:"url"`
	// CanShortlist is true when Shortlist would move this posting to
	// shortlisted, so the screen offers the action only then.
	CanShortlist bool `json:"canShortlist"`
}

// PostingPage is one page of the postings list.
type PostingPage struct {
	Postings []PostingSummary `json:"postings"`
	// Total is how many postings match the query across all pages.
	Total int `json:"total"`
	// FilteredOut is how many open postings the user's rules hide, so the
	// screen can offer to show them.
	FilteredOut int `json:"filteredOut"`
}

// PostingFacts are the facts AI extraction reads from a posting's current
// text. Every list is empty, never null, and every fact is empty unless
// State is done.
type PostingFacts struct {
	State ExtractionState `json:"state"`
	// Error says why extraction failed, in plain words; empty otherwise.
	Error     string    `json:"error"`
	Seniority Seniority `json:"seniority"`
	// YearsRequired is the fewest years of experience the posting asks for.
	YearsRequired *int `json:"yearsRequired"`
	// Stack is the tools, skills, licenses and certifications it asks for.
	Stack       []string     `json:"stack"`
	WorkModes   []WorkMode   `json:"workModes"`
	Locations   []string     `json:"locations"`
	Salary      *SalaryFacts `json:"salary"`
	Ambiguities []Ambiguity  `json:"ambiguities"`
	// Model is the model that read it, and ExtractedAt when (RFC 3339).
	Model       string `json:"model"`
	ExtractedAt string `json:"extractedAt"`
}

// PostingVersion is one event in a posting's history, with the text as it
// was then.
type PostingVersion struct {
	ID          int64       `json:"id"`
	Kind        VersionKind `json:"kind"`
	Title       string      `json:"title"`
	Description string      `json:"description"`
	SeenAt      string      `json:"seenAt"`
}

// PostingDetail is everything the posting detail screen shows.
type PostingDetail struct {
	Summary  PostingSummary `json:"summary"`
	ApplyURL string         `json:"applyUrl"`
	// Description is the posting's current plain text.
	Description string           `json:"description"`
	Facts       PostingFacts     `json:"facts"`
	Versions    []PostingVersion `json:"versions"`
}

// PostingLinkInput is a link the user pasted. Title and Company are needed
// only when the link is not on a board Zelverra can read (Greenhouse, Lever
// or Ashby).
type PostingLinkInput struct {
	URL     string `json:"url"`
	Title   string `json:"title"`
	Company string `json:"company"`
}

// PostingService serves the postings list and posting detail.
type PostingService struct {
	q        *store.Queries
	store    *postings.Store
	registry *sources.Registry
}

// NewPostingService returns the service.
func NewPostingService(db *sql.DB, ps *postings.Store, registry *sources.Registry) *PostingService {
	return &PostingService{q: store.New(db), store: ps, registry: registry}
}

// ListPostings returns one page of postings.
func (s *PostingService) ListPostings(ctx context.Context, query PostingQuery) (PostingPage, error) {
	statuses := make([]string, 0, len(query.Statuses))
	for _, st := range query.Statuses {
		if !validStatus(st) {
			return PostingPage{}, fmt.Errorf("unknown status %q", st)
		}
		statuses = append(statuses, string(st))
	}
	if len(statuses) == 0 {
		for _, st := range allStatuses {
			if st != StatusFilteredOut {
				statuses = append(statuses, string(st))
			}
		}
	}
	modes := make([]string, 0, len(query.WorkModes))
	for _, m := range query.WorkModes {
		modes = append(modes, string(m))
	}
	tiers := make([]string, 0, len(query.Tiers))
	for _, t := range query.Tiers {
		if t != TierOne && t != TierBig && t != TierNonprofit && t != TierMidsizeSmall && t != TierBlocked {
			return PostingPage{}, fmt.Errorf("unknown company tier %q", t)
		}
		tiers = append(tiers, string(t))
	}
	rows, total, err := s.store.List(ctx, postings.Query{
		Statuses: statuses, WorkModes: modes, Tiers: tiers, Search: query.Search,
		Sort: postings.SortField(query.Sort), Desc: query.Descending,
		IncludeClosed: query.IncludeClosed, Limit: query.Limit, Offset: query.Offset,
	})
	if err != nil {
		return PostingPage{}, err
	}
	counts, err := s.store.Counts(ctx)
	if err != nil {
		return PostingPage{}, err
	}
	page := PostingPage{Postings: []PostingSummary{}, Total: total, FilteredOut: counts.FilteredOut}
	for _, r := range rows {
		page.Postings = append(page.Postings, summary(r))
	}
	return page, nil
}

// GetPosting returns one posting with its history.
func (s *PostingService) GetPosting(ctx context.Context, id int64) (PostingDetail, error) {
	r, err := s.store.Get(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return PostingDetail{}, fmt.Errorf("posting %d not found", id)
	}
	if err != nil {
		return PostingDetail{}, err
	}
	versions, err := s.store.Versions(ctx, id)
	if err != nil {
		return PostingDetail{}, err
	}
	d := PostingDetail{
		Summary:  summary(r),
		ApplyURL: r.ApplyUrl,
		Facts:    stubFacts(id),
		Versions: []PostingVersion{},
	}
	for i, v := range versions {
		if i == 0 {
			d.Description = v.Description
		}
		d.Versions = append(d.Versions, PostingVersion{
			ID: v.ID, Kind: VersionKind(v.Kind), Title: v.Title, Description: v.Description, SeenAt: rfc3339(v.SeenAt),
		})
	}
	return d, nil
}

// ReadPostingAgain asks AI extraction to read a posting again, for one
// whose extraction failed. It returns the posting with its facts pending.
func (s *PostingService) ReadPostingAgain(ctx context.Context, id int64) (PostingDetail, error) {
	return s.GetPosting(ctx, id)
}

// AddPostingLink tracks a posting the user found anywhere. Links on
// Greenhouse, Lever or Ashby are read through the board's public API; any
// other link is stored as given, with the title and company the user typed,
// and is never fetched.
func (s *PostingService) AddPostingLink(ctx context.Context, input PostingLinkInput) (PostingSummary, error) {
	u, err := sources.NormalizeLink(input.URL)
	if err != nil {
		return PostingSummary{}, err
	}
	p, err := s.registry.ResolveLink(ctx, u)
	switch {
	case errors.Is(err, sources.ErrLinkNotRecognized):
		title, company := strings.TrimSpace(input.Title), strings.TrimSpace(input.Company)
		if title == "" || company == "" {
			return PostingSummary{}, fmt.Errorf("%w: Zelverra can't read this site, so enter the job title and company", sources.ErrInvalidConfig)
		}
		p = sources.Posting{Key: sources.LinkKey(u), Company: company, Title: title, URL: u.String(), ApplyURL: u.String()}
	case err != nil:
		return PostingSummary{}, fmt.Errorf("read the posting at that link: %w", err)
	}
	srcID, err := s.linkSource(ctx)
	if err != nil {
		return PostingSummary{}, err
	}
	id, err := s.store.Upsert(ctx, srcID, p)
	if err != nil {
		return PostingSummary{}, fmt.Errorf("save the pasted posting: %w", err)
	}
	r, err := s.store.Get(ctx, id)
	if err != nil {
		return PostingSummary{}, err
	}
	return summary(r), nil
}

// Shortlist marks a posting as one the user will apply to.
func (s *PostingService) Shortlist(ctx context.Context, id int64) (PostingSummary, error) {
	r, err := s.store.Get(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return PostingSummary{}, fmt.Errorf("posting %d not found", id)
	}
	if err != nil {
		return PostingSummary{}, err
	}
	switch status := PostingStatus(r.Status); {
	case status == StatusShortlisted:
		return summary(r), nil
	case !canShortlist(status):
		return PostingSummary{}, fmt.Errorf("this posting is already %s", strings.ReplaceAll(r.Status, "_", " "))
	}
	if err := s.store.SetStatus(ctx, id, string(StatusShortlisted)); err != nil {
		return PostingSummary{}, err
	}
	r.Status = string(StatusShortlisted)
	return summary(r), nil
}

// linkSource returns the id of the source that owns pasted links, creating
// it on first use.
func (s *PostingService) linkSource(ctx context.Context) (int64, error) {
	row, err := s.q.GetSourceByKindConfig(ctx, store.GetSourceByKindConfigParams{Kind: string(sources.KindLink), Config: "{}"})
	if err == nil {
		return row.ID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("read pasted-links source: %w", err)
	}
	row, err = s.q.CreateSource(ctx, store.CreateSourceParams{
		Kind: string(sources.KindLink), Name: "Pasted links", Enabled: 1, Config: "{}", CreatedAt: dbtime.Format(nowFunc()),
	})
	if err != nil {
		return 0, fmt.Errorf("create pasted-links source: %w", err)
	}
	return row.ID, nil
}

var allStatuses = []PostingStatus{
	StatusFound, StatusFilteredOut, StatusNeedsYourCall, StatusShortlisted, StatusReady,
	StatusApplied, StatusInterviewing, StatusRejected, StatusOffer, StatusNoResponse,
}

func validStatus(st PostingStatus) bool {
	for _, s := range allStatuses {
		if s == st {
			return true
		}
	}
	return false
}

// canShortlist reports whether a posting in this status can be shortlisted:
// only before the user has acted on it.
func canShortlist(s PostingStatus) bool {
	return s == StatusFound || s == StatusNeedsYourCall || s == StatusFilteredOut
}

func summary(r postings.Row) PostingSummary {
	out := PostingSummary{
		ID: r.ID, Title: r.Title, Company: r.Company, Locations: r.LocationList,
		WorkModes: []WorkMode{}, Salary: r.Salary, Status: PostingStatus(r.Status),
		Tier: CompanyTier(r.Tier), FilterReason: filterReason(r.FilterCode, r.FilterDetail, r.Company),
		FilterSettings: filterSettings(r.FilterCode),
		FoundAt:        rfc3339(r.FirstSeenAt), Closed: r.ClosedAt.Valid, SourceName: r.SourceName, URL: r.Url,
		CanShortlist: canShortlist(PostingStatus(r.Status)),
	}
	if out.Locations == nil {
		out.Locations = []string{}
	}
	for _, m := range r.WorkModeList {
		out.WorkModes = append(out.WorkModes, WorkMode(m))
	}
	if r.PostedAt.Valid {
		out.PostedAt = rfc3339(r.PostedAt.String)
	}
	return out
}

// emptyFacts returns facts in the given state with every list empty.
func emptyFacts(state ExtractionState) PostingFacts {
	return PostingFacts{State: state, Stack: []string{}, WorkModes: []WorkMode{}, Locations: []string{}, Ambiguities: []Ambiguity{}}
}

// stubFacts is stub data until extraction lands in phase 3: it cycles
// postings through done (with an ambiguity), pending, failed, skipped and
// no_model so every state can be built and seen.
func stubFacts(id int64) PostingFacts {
	switch id % 5 {
	case 0:
		years, lo, hi := 2, 24.0, 31.5
		f := emptyFacts(ExtractionDone)
		f.Seniority = "entry"
		f.YearsRequired = &years
		f.Stack = []string{"Customer service", "Point-of-sale systems", "Forklift certification"}
		f.WorkModes = []WorkMode{WorkModeOnsite}
		f.Locations = []string{"Springfield, IL"}
		f.Salary = &SalaryFacts{Min: &lo, Max: &hi, Currency: "USD", Period: SalaryHour, Text: "$24–$31.50 an hour"}
		f.Ambiguities = []Ambiguity{{Field: FactWorkModes, Phrase: "occasional travel between our two stores", Question: "Is a job with some travel between stores fine for you?"}}
		f.Model = "qwen3:4b"
		f.ExtractedAt = "2026-12-15T10:00:00Z"
		return f
	case 1:
		return emptyFacts(ExtractionPending)
	case 2:
		f := emptyFacts(ExtractionFailed)
		f.Error = "Every AI model failed to read this posting: the model's reply was not valid."
		return f
	case 3:
		return emptyFacts(ExtractionSkipped)
	default:
		return emptyFacts(ExtractionNoModel)
	}
}
