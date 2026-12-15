package sources

import (
	"context"
	"fmt"
	"net/url"
	"strings"
)

// Ashby reads a company's public Ashby job board.
// API: https://developers.ashbyhq.com/docs/public-job-posting-api
type Ashby struct {
	c    *Client
	base string
}

// NewAshbyAt returns an Ashby adapter that calls base instead of the real
// API. For tests.
func NewAshbyAt(c *Client, base string) *Ashby { return &Ashby{c: c, base: base} }

func (a *Ashby) Info() Info {
	return Info{
		Kind:        KindAshby,
		Label:       "Ashby",
		Description: "A company's job board on Ashby. The board name is the part after jobs.ashbyhq.com/ in the company's jobs link.",
		Layer:       LayerBoard,
		Multiple:    true,
		ConfigFields: []Field{
			{Key: "company", Label: "Company name", Placeholder: "Ramp", Required: true},
			{Key: "board", Label: "Board name", Placeholder: "ramp", Required: true,
				Help: "From jobs.ashbyhq.com/<board name>"},
		},
	}
}

func (a *Ashby) Validate(cfg Config) (Config, string, error) { return validateBoard(cfg) }

type ashbyJob struct {
	ID                 string `json:"id"`
	Title              string `json:"title"`
	Location           string `json:"location"`
	SecondaryLocations []struct {
		Location string `json:"location"`
	} `json:"secondaryLocations"`
	IsRemote         bool   `json:"isRemote"`
	IsListed         bool   `json:"isListed"`
	WorkplaceType    string `json:"workplaceType"`
	JobURL           string `json:"jobUrl"`
	ApplyURL         string `json:"applyUrl"`
	PublishedAt      string `json:"publishedAt"`
	DescriptionPlain string `json:"descriptionPlain"`
	DescriptionHTML  string `json:"descriptionHtml"`
	Compensation     *struct {
		SalarySummary string `json:"scrapeableCompensationSalarySummary"`
		TierSummary   string `json:"compensationTierSummary"`
	} `json:"compensation"`
}

func (a *Ashby) root() string {
	if a.base != "" {
		return a.base
	}
	return "https://api.ashbyhq.com/posting-api/job-board/"
}

func (a *Ashby) fetchBoard(ctx context.Context, board string) ([]ashbyJob, error) {
	var body struct {
		Jobs []ashbyJob `json:"jobs"`
	}
	u := a.root() + url.PathEscape(board) + "?includeCompensation=true"
	if err := a.c.GetJSON(ctx, u, nil, &body); err != nil {
		return nil, fmt.Errorf("Ashby board %q: %w", board, err)
	}
	return body.Jobs, nil
}

func (a *Ashby) Fetch(ctx context.Context, cfg Config, _ Credentials) (Result, error) {
	jobs, err := a.fetchBoard(ctx, cfg["board"])
	if err != nil {
		return Result{}, err
	}
	res := Result{Complete: true}
	for _, j := range jobs {
		if !j.IsListed {
			continue
		}
		res.Postings = append(res.Postings, a.posting(cfg["board"], cfg["company"], j))
	}
	return res, nil
}

// FetchOne returns one job, for a pasted Ashby link. Ashby's public API has
// no single-job call, so this reads the board and picks the job.
func (a *Ashby) FetchOne(ctx context.Context, board, id string) (Posting, error) {
	jobs, err := a.fetchBoard(ctx, board)
	if err != nil {
		return Posting{}, err
	}
	for _, j := range jobs {
		if j.ID == id {
			return a.posting(board, "", j), nil
		}
	}
	return Posting{}, fmt.Errorf("Ashby board %q has no open job %s", board, id)
}

func (a *Ashby) posting(board, company string, j ashbyJob) Posting {
	if company == "" {
		company = board
	}
	locs := splitLocations(j.Location)
	for _, s := range j.SecondaryLocations {
		locs = append(locs, splitLocations(s.Location)...)
	}
	texts := append([]string{j.Title}, locs...)
	modes := inferWorkModes(texts...)
	if j.IsRemote {
		modes = addMode(modes, WorkModeRemote)
	}
	switch strings.ToLower(j.WorkplaceType) {
	case "remote":
		modes = addMode(modes, WorkModeRemote)
	case "hybrid":
		modes = addMode(modes, WorkModeHybrid)
	case "onsite":
		modes = addMode(modes, WorkModeOnsite)
	}
	desc := strings.TrimSpace(j.DescriptionPlain)
	if desc == "" {
		desc = HTMLToText(j.DescriptionHTML)
	}
	salary := ""
	if c := j.Compensation; c != nil {
		salary = firstNonEmpty(c.SalarySummary, c.TierSummary)
	}
	return Posting{
		Key:         fmt.Sprintf("%s:%s:%s", KindAshby, board, j.ID),
		Company:     company,
		Title:       strings.TrimSpace(j.Title),
		Locations:   locs,
		WorkModes:   modes,
		Salary:      salary,
		URL:         j.JobURL,
		ApplyURL:    firstNonEmpty(j.ApplyURL, j.JobURL),
		Description: tidy(desc),
		PostedAt:    parseTimeAny(j.PublishedAt),
	}
}
