package sources

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Lever reads a company's public Lever job board.
// API: https://github.com/lever/postings-api
type Lever struct {
	c    *Client
	base string
}

// NewLeverAt returns a Lever adapter that calls base instead of the real
// API. For tests.
func NewLeverAt(c *Client, base string) *Lever { return &Lever{c: c, base: base} }

func (l *Lever) Info() Info {
	return Info{
		Kind:        KindLever,
		Label:       "Lever",
		Description: "A company's job board on Lever. The board name is the part after jobs.lever.co/ in the company's jobs link.",
		Layer:       LayerBoard,
		Multiple:    true,
		ConfigFields: []Field{
			{Key: "company", Label: "Company name", Placeholder: "Palantir", Required: true},
			{Key: "board", Label: "Board name", Placeholder: "palantir", Required: true,
				Help: "From jobs.lever.co/<board name>"},
		},
	}
}

func (l *Lever) Validate(cfg Config) (Config, string, error) { return validateBoard(cfg) }

type leverPosting struct {
	ID         string `json:"id"`
	Text       string `json:"text"`
	HostedURL  string `json:"hostedUrl"`
	ApplyURL   string `json:"applyUrl"`
	CreatedAt  int64  `json:"createdAt"` // milliseconds
	Workplace  string `json:"workplaceType"`
	Categories struct {
		Location     string   `json:"location"`
		AllLocations []string `json:"allLocations"`
	} `json:"categories"`
	DescriptionPlain string `json:"descriptionPlain"`
	AdditionalPlain  string `json:"additionalPlain"`
	Lists            []struct {
		Text    string `json:"text"`
		Content string `json:"content"`
	} `json:"lists"`
	SalaryRange *struct {
		Currency string  `json:"currency"`
		Interval string  `json:"interval"`
		Min      float64 `json:"min"`
		Max      float64 `json:"max"`
	} `json:"salaryRange"`
}

func (l *Lever) root() string {
	if l.base != "" {
		return l.base
	}
	return "https://api.lever.co/v0/postings/"
}

func (l *Lever) Fetch(ctx context.Context, cfg Config, _ Credentials) (Result, error) {
	var body []leverPosting
	u := l.root() + url.PathEscape(cfg["board"]) + "?mode=json"
	if err := l.c.GetJSON(ctx, u, nil, &body); err != nil {
		return Result{}, fmt.Errorf("Lever board %q: %w", cfg["board"], err)
	}
	res := Result{Complete: true}
	for _, p := range body {
		res.Postings = append(res.Postings, l.posting(cfg["board"], cfg["company"], p))
	}
	return res, nil
}

// FetchOne returns one posting, for a pasted Lever link.
func (l *Lever) FetchOne(ctx context.Context, board, id string) (Posting, error) {
	var p leverPosting
	u := l.root() + url.PathEscape(board) + "/" + url.PathEscape(id) + "?mode=json"
	if err := l.c.GetJSON(ctx, u, nil, &p); err != nil {
		return Posting{}, fmt.Errorf("Lever posting %s on board %q: %w", id, board, err)
	}
	return l.posting(board, "", p), nil
}

func (l *Lever) posting(board, company string, p leverPosting) Posting {
	if company == "" {
		company = board
	}
	locs := p.Categories.AllLocations
	if len(locs) == 0 {
		locs = splitLocations(p.Categories.Location)
	}
	modes := inferWorkModes(p.Categories.Location, p.Text)
	switch strings.ToLower(p.Workplace) {
	case "remote":
		modes = addMode(modes, WorkModeRemote)
	case "hybrid":
		modes = addMode(modes, WorkModeHybrid)
	case "onsite", "on-site":
		modes = addMode(modes, WorkModeOnsite)
	}
	parts := []string{strings.TrimSpace(p.DescriptionPlain)}
	for _, list := range p.Lists {
		parts = append(parts, strings.TrimSpace(list.Text)+"\n"+HTMLToText(list.Content))
	}
	parts = append(parts, strings.TrimSpace(p.AdditionalPlain))
	var posted time.Time
	if p.CreatedAt > 0 {
		posted = time.UnixMilli(p.CreatedAt).UTC()
	}
	salary := ""
	if r := p.SalaryRange; r != nil && r.Max > 0 {
		salary = formatRange(r.Currency, r.Min, r.Max, r.Interval)
	}
	return Posting{
		Key:         fmt.Sprintf("%s:%s:%s", KindLever, board, p.ID),
		Company:     company,
		Title:       strings.TrimSpace(p.Text),
		Locations:   locs,
		WorkModes:   modes,
		Salary:      salary,
		URL:         p.HostedURL,
		ApplyURL:    firstNonEmpty(p.ApplyURL, p.HostedURL),
		Description: tidy(strings.Join(nonEmpty(parts), "\n\n")),
		PostedAt:    posted,
	}
}
