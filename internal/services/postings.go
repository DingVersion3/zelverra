package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/dbtime"
	"github.com/DingVersion3/zelverra/internal/extract"
	"github.com/DingVersion3/zelverra/internal/postings"
	"github.com/DingVersion3/zelverra/internal/rules"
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
	// ExtractionSkipped: the user's rules filtered the posting out, or it
	// closed, before any AI call, so it was not read. Facts are empty.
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
	// Question is written by the app from Field (see FieldQuestion), never
	// the model's own wording, so a posting cannot put words in it.
	Question string `json:"question"`
	// Answer is the user's answer from the review queue: fine or
	// rules_out (a saved answer), skip (skipped for this text), or "" when
	// there is none.
	Answer ReviewAnswer `json:"answer"`
	// Waiting is true when the question is in the review queue for this
	// posting now. An unanswered phrase that is not waiting is not asked:
	// the posting is hidden (by another answer or rule), closed or a
	// duplicate, or the phrase is too long to ask.
	Waiting bool `json:"waiting"`
}

// SkillCompare compares a posting's stack with the skills the user is
// applying with (Rules screen). Matching ignores case, spacing and
// punctuation, so "Node.js" matches "nodejs".
type SkillCompare struct {
	// Matched are stack items the user has; Missing are the rest. Both in
	// the posting's order, empty (never null) until extraction is done.
	Matched []string `json:"matched"`
	Missing []string `json:"missing"`
	// NoSkills is true when the user has saved no skills, so there is
	// nothing to compare with: link to Rules.
	NoSkills bool `json:"noSkills"`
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
	// GhostFlagged is true when ghost scoring flagged the posting and the
	// user has not un-flagged it; GhostScore is its score, 0 to 100 (see
	// GhostInfo). Flagged postings are left out of the postings list.
	GhostFlagged bool `json:"ghostFlagged"`
	GhostScore   int  `json:"ghostScore"`
	// Evergreen is true when the posting reads as evergreen: it stays
	// listed, ranked lower, with an evergreen label.
	Evergreen bool `json:"evergreen"`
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
	// YearsRequired is the fewest years of experience the posting asks
	// for, in years (6 months is 0.5). 0: the posting says no experience
	// is required. null: it says nothing about experience.
	YearsRequired *float64 `json:"yearsRequired"`
	// YearsText is YearsRequired in words for display: "No experience
	// required", "6 months", "3 years", or "Not stated". Empty unless
	// State is done.
	YearsText string `json:"yearsText"`
	// Stack is the tools, skills, licenses and certifications it asks for.
	Stack     []string   `json:"stack"`
	WorkModes []WorkMode `json:"workModes"`
	Locations []string   `json:"locations"`
	// Salary is null when the posting states no pay (show "Salary not
	// found"); the job board's own pay field counts as stated.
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
	Description string       `json:"description"`
	Facts       PostingFacts `json:"facts"`
	// Skills compares Facts.Stack with the user's skills.
	Skills   SkillCompare     `json:"skills"`
	Versions []PostingVersion `json:"versions"`
	// Ghost is the posting's ghost score and its signals; Evergreen the
	// evergreen phrases found in it. Their lists are empty, never null.
	Ghost     GhostInfo     `json:"ghost"`
	Evergreen EvergreenInfo `json:"evergreen"`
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
	db       *sql.DB
	q        *store.Queries
	store    *postings.Store
	registry *sources.Registry
	worker   *extract.Worker
}

// NewPostingService returns the service. worker is the extraction worker
// that reads postings' facts; it may be nil, in tests.
func NewPostingService(db *sql.DB, ps *postings.Store, registry *sources.Registry, worker *extract.Worker) *PostingService {
	return &PostingService{db: db, q: store.New(db), store: ps, registry: registry, worker: worker}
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

// markAnswers sets each ambiguity's Answer from the user's saved answers
// and the questions skipped for the posting's current text.
func (s *PostingService) markAnswers(ctx context.Context, id int64, as []Ambiguity) error {
	if len(as) == 0 {
		return nil
	}
	set, err := rules.Load(ctx, s.q)
	if err != nil {
		return err
	}
	answers := map[string]rules.Answer{}
	for _, r := range set.Rules {
		if r.Kind != rules.KindAnswer {
			continue
		}
		if k, ok := rules.AnswerKey(r.Field, r.Value); ok {
			answers[k] = r.Answer
		}
	}
	skips, err := postings.CurrentSkips(ctx, s.q, id, id)
	if err != nil {
		return err
	}
	ws, err := questions(ctx, s.q)
	if err != nil {
		return err
	}
	asked := map[string]bool{} // answer keys the queue asks for this posting
	for _, w := range ws {
		if slices.ContainsFunc(w.Postings, func(p ReviewPosting) bool { return p.ID == id }) {
			asked[string(w.Field)+":"+w.normPhrase] = true
		}
	}
	for i := range as {
		k, ok := rules.AnswerKey(string(as[i].Field), as[i].Phrase)
		switch {
		case !ok:
		case answers[k] != "":
			as[i].Answer = ReviewAnswer(answers[k])
		case skips[id][k]:
			as[i].Answer = AnswerSkip
		default:
			as[i].Waiting = asked[k]
		}
	}
	return nil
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
	facts, err := s.facts(ctx, r)
	if err != nil {
		return PostingDetail{}, err
	}
	if err := s.markAnswers(ctx, r.ID, facts.Ambiguities); err != nil {
		return PostingDetail{}, err
	}
	skills, err := s.q.ListSkills(ctx)
	if err != nil {
		return PostingDetail{}, fmt.Errorf("read skills: %w", err)
	}
	matched, missing := rules.CompareSkills(facts.Stack, skills)
	d := PostingDetail{
		Summary:   summary(r),
		ApplyURL:  r.ApplyUrl,
		Facts:     facts,
		Skills:    SkillCompare{Matched: matched, Missing: missing, NoSkills: len(skills) == 0},
		Versions:  []PostingVersion{},
		Evergreen: evergreenInfo(r),
	}
	if d.Ghost, err = ghostInfo(ctx, s.q, r.Posting); err != nil {
		return PostingDetail{}, err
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
	r, err := s.store.Get(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return PostingDetail{}, fmt.Errorf("posting %d not found", id)
	}
	if err != nil {
		return PostingDetail{}, err
	}
	if _, err := s.q.ResetFactsAttempts(ctx, store.ResetFactsAttemptsParams{ContentHash: r.ContentHash, SchemaVersion: extract.SchemaVersion}); err != nil {
		return PostingDetail{}, fmt.Errorf("read posting %d again: %w", id, err)
	}
	if s.worker != nil {
		s.worker.Wake()
	}
	d, err := s.GetPosting(ctx, id)
	if err != nil {
		return PostingDetail{}, err
	}
	switch d.Facts.State {
	case ExtractionFailed, ExtractionNoModel:
		d.Facts = emptyFacts(ExtractionPending)
	}
	return d, nil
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

// Shortlist marks a posting as one the user will apply to, which puts it
// in the tracker: its text as it is now is kept as the tracker's snapshot,
// and its history starts. Shortlisting a shortlisted posting changes
// nothing.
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
	case !canShortlist(status) || r.ShortlistedAt.Valid:
		return PostingSummary{}, fmt.Errorf("this posting is already %s", strings.ReplaceAll(r.Status, "_", " "))
	}
	err = runInTx(ctx, s.db, s.q, func(q *store.Queries) error {
		at := dbtime.Format(nowFunc())
		n, err := q.ShortlistPosting(ctx, store.ShortlistPostingParams{At: at, ID: id})
		if err != nil {
			return fmt.Errorf("shortlist posting %d: %w", id, err)
		}
		if n == 0 {
			return fmt.Errorf("posting %d changed while it was being shortlisted; try again", id)
		}
		if err := q.CreateStatusChange(ctx, store.CreateStatusChangeParams{PostingID: id, Status: string(StatusShortlisted), ChangedAt: at}); err != nil {
			return fmt.Errorf("log shortlisting of posting %d: %w", id, err)
		}
		return nil
	})
	if err != nil {
		return PostingSummary{}, err
	}
	if r, err = s.store.Get(ctx, id); err != nil {
		return PostingSummary{}, err
	}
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
		GhostFlagged: r.GhostFlaggedAt.Valid, GhostScore: int(r.GhostScore), Evergreen: r.Evergreen,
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

// facts returns what extraction knows about a posting's current text.
func (s *PostingService) facts(ctx context.Context, r postings.Row) (PostingFacts, error) {
	row, err := s.q.GetPostingFacts(ctx, store.GetPostingFactsParams{ContentHash: r.ContentHash, SchemaVersion: extract.SchemaVersion})
	switch {
	case err == nil && row.State == extract.StateDone:
		return doneFacts(row)
	case err == nil && row.State == extract.StateFailed && row.Attempts >= extract.MaxAttempts:
		f := emptyFacts(ExtractionFailed)
		f.Error = row.Error
		return f, nil
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return PostingFacts{}, fmt.Errorf("read facts of posting %d: %w", r.ID, err)
	}
	// Not read yet. Only open postings the rules let through are read.
	switch {
	case PostingStatus(r.Status) == StatusFilteredOut || r.ClosedAt.Valid:
		return emptyFacts(ExtractionSkipped), nil
	case s.worker != nil && s.worker.NoModel():
		return emptyFacts(ExtractionNoModel), nil
	}
	return emptyFacts(ExtractionPending), nil
}

// doneFacts maps cached facts to the screen's shape.
func doneFacts(row store.PostingFact) (PostingFacts, error) {
	var x extract.Facts
	if err := json.Unmarshal([]byte(row.Facts), &x); err != nil {
		return PostingFacts{}, fmt.Errorf("read stored facts: %w", err)
	}
	f := emptyFacts(ExtractionDone)
	if x.Seniority != "unknown" {
		f.Seniority = Seniority(x.Seniority)
	}
	f.YearsRequired = x.YearsRequired
	f.YearsText = yearsText(x.YearsRequired)
	f.Stack = append(f.Stack, x.Stack...)
	for _, m := range x.WorkModes {
		f.WorkModes = append(f.WorkModes, WorkMode(m))
	}
	f.Locations = append(f.Locations, x.Locations...)
	if sal := x.Salary; sal != nil {
		f.Salary = &SalaryFacts{
			Min: sal.Min, Max: sal.Max, Currency: sal.Currency, Period: SalaryPeriod(sal.Period),
			Text: salaryText(sal.Min, sal.Max, sal.Currency, sal.Period),
		}
	}
	for _, a := range x.Ambiguities {
		f.Ambiguities = append(f.Ambiguities, Ambiguity{Field: FactField(a.Field), Phrase: a.Phrase, Question: FieldQuestion(FactField(a.Field))})
	}
	f.Model = row.Model
	f.ExtractedAt = rfc3339(row.ExtractedAt)
	return f, nil
}

// currencySymbols are written before the amount; other currencies are
// written as their code and a space ("CHF 90,000").
var currencySymbols = map[string]string{"USD": "$", "EUR": "\u20ac", "GBP": "\u00a3", "JPY": "\u00a5", "INR": "\u20b9"}

var periodWords = map[string]string{"hour": "an hour", "day": "a day", "week": "a week", "month": "a month", "year": "a year"}

// salaryText writes pay out for display: "$24–$31.50 an hour", "Up to
// $90,000 a year", "From $20 an hour" or "€40,000 a year".
func salaryText(lo, hi *float64, currency, period string) string {
	amount := func(v float64) string {
		if sym, ok := currencySymbols[currency]; ok {
			return sym + formatAmount(v)
		}
		return currency + " " + formatAmount(v)
	}
	var s string
	switch {
	case lo != nil && hi != nil && *lo == *hi:
		s = amount(*lo)
	case lo != nil && hi != nil:
		s = amount(*lo) + "\u2013" + amount(*hi)
	case hi != nil:
		s = "Up to " + amount(*hi)
	case lo != nil:
		s = "From " + amount(*lo)
	default:
		return ""
	}
	if w, ok := periodWords[period]; ok {
		s += " " + w
	}
	return s
}

// formatAmount writes a whole amount with thousands separators and any
// other with two decimals: 90000 -> "90,000", 31.5 -> "31.50".
func formatAmount(v float64) string {
	whole := math.Floor(v)
	cents := int64(math.Round((v - whole) * 100))
	if cents == 100 {
		whole, cents = whole+1, 0
	}
	digits := strconv.FormatFloat(whole, 'f', 0, 64)
	var b strings.Builder
	for i, c := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	if cents != 0 {
		fmt.Fprintf(&b, ".%02d", cents)
	}
	return b.String()
}

// yearsText writes years of experience out for display.
func yearsText(y *float64) string {
	switch {
	case y == nil:
		return "Not stated"
	case *y == 0:
		return "No experience required"
	case *y < 1:
		months := int(math.Round(*y * 12))
		if months <= 1 {
			return "1 month"
		}
		return strconv.Itoa(months) + " months"
	case *y == 1:
		return "1 year"
	default:
		return strconv.FormatFloat(*y, 'f', -1, 64) + " years"
	}
}
