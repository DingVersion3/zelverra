package sources

import (
	"context"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Greenhouse reads a company's public Greenhouse job board.
// API: https://developers.greenhouse.io/job-board.html
type Greenhouse struct {
	c *Client
	// base is the API root; tests point it at a local server.
	base string
}

// NewGreenhouseAt returns a Greenhouse adapter that calls base instead of the
// real API. For tests.
func NewGreenhouseAt(c *Client, base string) *Greenhouse {
	return &Greenhouse{c: c, base: base}
}

var boardTokenRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)

func (g *Greenhouse) Info() Info {
	return Info{
		Kind:        KindGreenhouse,
		Label:       "Greenhouse",
		Description: "A company's job board on Greenhouse. The board name is the part after greenhouse.io/ in the company's jobs link.",
		Layer:       LayerBoard,
		Multiple:    true,
		ConfigFields: []Field{
			{Key: "company", Label: "Company name", Placeholder: "GitLab", Required: true},
			{Key: "board", Label: "Board name", Placeholder: "gitlab", Required: true,
				Help: "From job-boards.greenhouse.io/<board name>"},
		},
	}
}

func (g *Greenhouse) Validate(cfg Config) (Config, string, error) {
	return validateBoard(cfg)
}

// validateBoard checks the company name and board token every board adapter
// takes.
func validateBoard(cfg Config) (Config, string, error) {
	cfg = cleanConfig(cfg)
	if cfg["company"] == "" {
		return nil, "", invalid("enter the company name")
	}
	if !boardTokenRE.MatchString(cfg["board"]) {
		return nil, "", invalid("enter the board name: letters, numbers, dots, dashes or underscores")
	}
	return Config{"company": cfg["company"], "board": cfg["board"]}, cfg["company"], nil
}

type ghJob struct {
	ID             int64  `json:"id"`
	Title          string `json:"title"`
	AbsoluteURL    string `json:"absolute_url"`
	UpdatedAt      string `json:"updated_at"`
	FirstPublished string `json:"first_published"`
	CompanyName    string `json:"company_name"`
	Content        string `json:"content"`
	Location       struct {
		Name string `json:"name"`
	} `json:"location"`
}

func (g *Greenhouse) root() string {
	if g.base != "" {
		return g.base
	}
	return "https://boards-api.greenhouse.io/v1/boards/"
}

func (g *Greenhouse) Fetch(ctx context.Context, cfg Config, _ Credentials) (Result, error) {
	var body struct {
		Jobs []ghJob `json:"jobs"`
	}
	u := g.root() + url.PathEscape(cfg["board"]) + "/jobs?content=true"
	if err := g.c.GetJSON(ctx, u, nil, &body); err != nil {
		return Result{}, fmt.Errorf("Greenhouse board %q: %w", cfg["board"], err)
	}
	res := Result{Complete: true}
	for _, j := range body.Jobs {
		res.Postings = append(res.Postings, g.posting(cfg["board"], cfg["company"], j))
	}
	return res, nil
}

// FetchOne returns one job from a board, for a pasted Greenhouse link.
func (g *Greenhouse) FetchOne(ctx context.Context, board, jobID string) (Posting, error) {
	var j ghJob
	u := g.root() + url.PathEscape(board) + "/jobs/" + url.PathEscape(jobID)
	if err := g.c.GetJSON(ctx, u, nil, &j); err != nil {
		return Posting{}, fmt.Errorf("Greenhouse job %s on board %q: %w", jobID, board, err)
	}
	return g.posting(board, "", j), nil
}

func (g *Greenhouse) posting(board, company string, j ghJob) Posting {
	if company == "" {
		company = j.CompanyName
	}
	if company == "" {
		company = board
	}
	locs := splitLocations(j.Location.Name)
	return Posting{
		Key:         fmt.Sprintf("%s:%s:%s", KindGreenhouse, board, strconv.FormatInt(j.ID, 10)),
		Company:     company,
		Title:       strings.TrimSpace(j.Title),
		Locations:   locs,
		WorkModes:   inferWorkModes(j.Location.Name, j.Title),
		URL:         j.AbsoluteURL,
		ApplyURL:    j.AbsoluteURL,
		Description: HTMLToText(html.UnescapeString(j.Content)),
		PostedAt:    parseTimeAny(j.FirstPublished, j.UpdatedAt),
	}
}

// parseTimeAny returns the first value that parses as RFC 3339.
func parseTimeAny(values ...string) time.Time {
	for _, v := range values {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			return t
		}
	}
	return time.Time{}
}
