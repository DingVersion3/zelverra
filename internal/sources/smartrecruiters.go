package sources

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// SmartRecruiters reads a company's public SmartRecruiters job board. Many
// large employers outside tech (retail, healthcare, hospitality,
// manufacturing) post there. No key is needed.
// API: https://developers.smartrecruiters.com/docs/posting-api
//
// The list call has no description, so each posting needs its own request.
// The adapter fetches details only for postings that are new or retitled,
// and at most smartRecruitersDetailCap a run; the rest come on the poller's
// follow-up runs.
type SmartRecruiters struct {
	c    *Client
	base string
}

// NewSmartRecruitersAt returns a SmartRecruiters adapter that calls base
// instead of the real API. For tests.
func NewSmartRecruitersAt(c *Client, base string) *SmartRecruiters {
	return &SmartRecruiters{c: c, base: base}
}

const (
	smartRecruitersPage      = 100 // the API's largest page
	smartRecruitersMaxPages  = 100 // 10,000 postings
	smartRecruitersDetailCap = 100 // detail requests a run, about 100 seconds at 1 a second
)

var countryRE = regexp.MustCompile(`^[a-z]{2}$`)

func (s *SmartRecruiters) Info() Info {
	return Info{
		Kind:        KindSmartRecruiters,
		Label:       "SmartRecruiters",
		Description: "A company's job board on SmartRecruiters, used by many large employers in retail, healthcare and hospitality. The company ID is the part after jobs.smartrecruiters.com/ in the company's jobs link.",
		Layer:       LayerBoard,
		Multiple:    true,
		ConfigFields: []Field{
			{Key: "company", Label: "Company name", Placeholder: "Bosch", Required: true},
			{Key: "board", Label: "Company ID", Placeholder: "BoschGroup", Required: true,
				Help: "From jobs.smartrecruiters.com/<company ID>"},
			{Key: "keyword", Label: "Only postings matching", Placeholder: "technician",
				Help: "Optional. Large companies list thousands of jobs: a keyword keeps it to the ones you want."},
			{Key: "country", Label: "Only in country", Placeholder: "us",
				Help: "Optional two-letter country code, for example us or ca."},
		},
	}
}

func (s *SmartRecruiters) Validate(cfg Config) (Config, string, error) {
	out, name, err := validateBoard(cfg)
	if err != nil {
		return nil, "", err
	}
	cfg = cleanConfig(cfg)
	if kw := cfg["keyword"]; kw != "" {
		out["keyword"] = kw
	}
	if c := strings.ToLower(cfg["country"]); c != "" {
		if !countryRE.MatchString(c) {
			return nil, "", invalid("enter the country as a two-letter code, such as us")
		}
		out["country"] = c
	}
	return out, name, nil
}

type srLocation struct {
	City         string `json:"city"`
	Region       string `json:"region"`
	Country      string `json:"country"`
	Remote       bool   `json:"remote"`
	Hybrid       bool   `json:"hybrid"`
	FullLocation string `json:"fullLocation"`
}

type srListItem struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	ReleasedDate string     `json:"releasedDate"`
	Location     srLocation `json:"location"`
}

type srDetail struct {
	srListItem
	Company struct {
		Name string `json:"name"`
	} `json:"company"`
	PostingURL string `json:"postingUrl"`
	ApplyURL   string `json:"applyUrl"`
	JobAd      struct {
		Sections map[string]struct {
			Title string `json:"title"`
			Text  string `json:"text"`
		} `json:"sections"`
	} `json:"jobAd"`
}

// srSections is the order sections appear in on the posting page.
var srSections = []string{"companyDescription", "jobDescription", "qualifications", "additionalInformation"}

func (s *SmartRecruiters) root() string {
	if s.base != "" {
		return s.base
	}
	return "https://api.smartrecruiters.com/v1/companies/"
}

func (s *SmartRecruiters) Fetch(ctx context.Context, cfg Config, creds Credentials) (Result, error) {
	return s.FetchIncremental(ctx, cfg, creds, func(string) (string, bool) { return "", false })
}

func (s *SmartRecruiters) FetchIncremental(ctx context.Context, cfg Config, _ Credentials, known Known) (Result, error) {
	board := cfg["board"]
	items, err := s.list(ctx, cfg)
	if err != nil {
		return Result{}, err
	}
	if len(items) == 0 && cfg["keyword"] == "" && cfg["country"] == "" {
		// The API answers an unknown company ID with an empty list, not an
		// error, so an empty board is most likely a typo.
		return Result{}, fmt.Errorf("SmartRecruiters has no open postings for company ID %q: check the ID in the company's jobs.smartrecruiters.com link", board)
	}
	// A keyword search can drop a posting that was only retitled, and an
	// empty answer may be a hiccup: neither may close postings.
	res := Result{Complete: cfg["keyword"] == "" && len(items) > 0}
	fetched := 0
	for _, it := range items {
		key := srKey(board, it.ID)
		if title, ok := known(key); ok && title == strings.TrimSpace(it.Name) {
			res.Postings = append(res.Postings, Posting{Key: key, Partial: true})
			continue
		}
		if fetched == smartRecruitersDetailCap {
			res.More = true
			continue
		}
		fetched++
		d, err := s.detail(ctx, board, it.ID)
		var he *HTTPError
		if errors.As(err, &he) && he.Status == http.StatusNotFound {
			continue // closed between the list and this call
		}
		if err != nil {
			return Result{}, err
		}
		res.Postings = append(res.Postings, s.posting(board, cfg["company"], d))
	}
	return res, nil
}

func (s *SmartRecruiters) list(ctx context.Context, cfg Config) ([]srListItem, error) {
	var all []srListItem
	offset := 0
	for page := 0; page < smartRecruitersMaxPages; page++ {
		q := url.Values{}
		q.Set("limit", strconv.Itoa(smartRecruitersPage))
		q.Set("offset", strconv.Itoa(offset))
		if cfg["keyword"] != "" {
			q.Set("q", cfg["keyword"])
		}
		if cfg["country"] != "" {
			q.Set("country", cfg["country"])
		}
		var body struct {
			TotalFound int          `json:"totalFound"`
			Content    []srListItem `json:"content"`
		}
		u := s.root() + url.PathEscape(cfg["board"]) + "/postings?" + q.Encode()
		if err := s.c.GetJSON(ctx, u, nil, &body); err != nil {
			return nil, fmt.Errorf("SmartRecruiters company %q: %w", cfg["board"], err)
		}
		all = append(all, body.Content...)
		// Page by what came back, not what was asked for: the server may
		// cap a page below the requested limit.
		if len(body.Content) == 0 || len(all) >= body.TotalFound {
			break
		}
		offset += len(body.Content)
	}
	return all, nil
}

func (s *SmartRecruiters) detail(ctx context.Context, board, id string) (srDetail, error) {
	var d srDetail
	u := s.root() + url.PathEscape(board) + "/postings/" + url.PathEscape(id)
	if err := s.c.GetJSON(ctx, u, nil, &d); err != nil {
		return d, fmt.Errorf("SmartRecruiters posting %s at %q: %w", id, board, err)
	}
	return d, nil
}

// FetchOne returns one posting, for a pasted SmartRecruiters link.
func (s *SmartRecruiters) FetchOne(ctx context.Context, board, id string) (Posting, error) {
	d, err := s.detail(ctx, board, id)
	if err != nil {
		return Posting{}, err
	}
	return s.posting(board, "", d), nil
}

func srKey(board, id string) string {
	return fmt.Sprintf("%s:%s:%s", KindSmartRecruiters, board, id)
}

func (s *SmartRecruiters) posting(board, company string, d srDetail) Posting {
	loc := d.Location
	var locs []string
	if l := firstNonEmpty(loc.FullLocation, strings.Join(nonEmpty([]string{loc.City, loc.Region, strings.ToUpper(loc.Country)}), ", ")); l != "" {
		locs = []string{l}
	}
	var modes []WorkMode
	switch {
	case loc.Remote:
		modes = []WorkMode{WorkModeRemote}
	case loc.Hybrid:
		modes = []WorkMode{WorkModeHybrid}
	default:
		modes = []WorkMode{WorkModeOnsite}
	}
	var parts []string
	for _, key := range srSections {
		sec, ok := d.JobAd.Sections[key]
		if !ok || strings.TrimSpace(sec.Text) == "" {
			continue
		}
		parts = append(parts, strings.TrimSpace(sec.Title)+"\n"+HTMLToText(sec.Text))
	}
	link := firstNonEmpty(d.PostingURL, "https://jobs.smartrecruiters.com/"+url.PathEscape(board)+"/"+url.PathEscape(d.ID))
	return Posting{
		Key:         srKey(board, d.ID),
		Company:     firstNonEmpty(company, d.Company.Name, board),
		Title:       strings.TrimSpace(d.Name),
		Locations:   locs,
		WorkModes:   modes,
		URL:         link,
		ApplyURL:    firstNonEmpty(d.ApplyURL, link),
		Description: tidy(strings.Join(parts, "\n\n")),
		PostedAt:    parseTimeAny(d.ReleasedDate),
	}
}
