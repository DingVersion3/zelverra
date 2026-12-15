package sources

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// Adzuna searches the Adzuna aggregator, which covers many boards and
// company sites. It needs the user's own free app ID and key.
// API: https://developer.adzuna.com/docs/search
type Adzuna struct {
	c    *Client
	base string
}

// NewAdzunaAt returns an Adzuna adapter that calls base instead of the real
// API. For tests.
func NewAdzunaAt(c *Client, base string) *Adzuna { return &Adzuna{c: c, base: base} }

const (
	adzunaPerPage = 50
	adzunaPages   = 2 // 100 results a check keeps well inside the free quota
)

// adzunaCountries are the country codes Adzuna serves.
var adzunaCountries = map[string]bool{
	"at": true, "au": true, "be": true, "br": true, "ca": true, "ch": true, "de": true, "es": true,
	"fr": true, "gb": true, "in": true, "it": true, "mx": true, "nl": true, "nz": true, "pl": true,
	"sg": true, "us": true, "za": true,
}

func (a *Adzuna) Info() Info {
	return Info{
		Kind:        KindAdzuna,
		Label:       "Adzuna",
		Description: "Searches jobs from many boards and company sites, including small companies. Needs a free Adzuna developer key.",
		Layer:       LayerAggregator,
		ConfigFields: []Field{
			{Key: "what", Label: "Search for", Placeholder: "cashier", Required: true,
				Help: "Job title or keywords"},
			{Key: "where", Label: "Location", Placeholder: "Springfield, IL",
				Help: "Leave blank to search the whole country"},
			{Key: "country", Label: "Country code", Placeholder: "us",
				Help: "Two letters, for example us, gb or ca. Defaults to us."},
		},
		CredentialFields: []Field{
			{Key: "app_id", Label: "App ID", Required: true},
			{Key: "app_key", Label: "App key", Required: true},
		},
		SignupURL: "https://developer.adzuna.com/signup",
	}
}

func (a *Adzuna) Validate(cfg Config) (Config, string, error) {
	cfg = cleanConfig(cfg)
	if cfg["what"] == "" {
		return nil, "", invalid("enter what to search for")
	}
	country := strings.ToLower(cfg["country"])
	if country == "" {
		country = "us"
	}
	if !adzunaCountries[country] {
		return nil, "", invalid("Adzuna doesn't cover country code %q", cfg["country"])
	}
	out := Config{"what": cfg["what"], "country": country}
	if cfg["where"] != "" {
		out["where"] = cfg["where"]
	}
	return out, "Adzuna", nil
}

type adzunaResult struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Created     string `json:"created"`
	RedirectURL string `json:"redirect_url"`
	Company     struct {
		DisplayName string `json:"display_name"`
	} `json:"company"`
	Location struct {
		DisplayName string `json:"display_name"`
	} `json:"location"`
	SalaryMin       float64 `json:"salary_min"`
	SalaryMax       float64 `json:"salary_max"`
	SalaryPredicted string  `json:"salary_is_predicted"`
}

func (a *Adzuna) root() string {
	if a.base != "" {
		return a.base
	}
	return "https://api.adzuna.com/v1/api/jobs/"
}

func (a *Adzuna) Fetch(ctx context.Context, cfg Config, creds Credentials) (Result, error) {
	if err := requireCreds(a.Info(), creds); err != nil {
		return Result{}, err
	}
	var res Result
	for page := 1; page <= adzunaPages; page++ {
		q := url.Values{}
		q.Set("app_id", creds["app_id"])
		q.Set("app_key", creds["app_key"])
		q.Set("results_per_page", strconv.Itoa(adzunaPerPage))
		q.Set("what", cfg["what"])
		if cfg["where"] != "" {
			q.Set("where", cfg["where"])
		}
		q.Set("content-type", "application/json")
		u := fmt.Sprintf("%s%s/search/%d?%s", a.root(), url.PathEscape(cfg["country"]), page, q.Encode())
		var body struct {
			Results []adzunaResult `json:"results"`
		}
		if err := a.c.GetJSON(ctx, u, nil, &body); err != nil {
			return Result{}, fmt.Errorf("Adzuna search: %w", err)
		}
		for _, r := range body.Results {
			res.Postings = append(res.Postings, a.posting(cfg["country"], r))
		}
		if len(body.Results) < adzunaPerPage {
			break
		}
	}
	return res, nil
}

func (a *Adzuna) posting(country string, r adzunaResult) Posting {
	title := HTMLToText(r.Title) // Adzuna wraps search matches in <strong>
	salary := ""
	// A predicted salary is Adzuna's estimate, not the employer's: skip it.
	if r.SalaryMax > 0 && r.SalaryPredicted != "1" {
		cur := "USD"
		if country != "us" {
			cur = ""
		}
		salary = formatRange(cur, r.SalaryMin, r.SalaryMax, "")
	}
	return Posting{
		Key:         fmt.Sprintf("%s:%s:%s", KindAdzuna, country, r.ID),
		Company:     firstNonEmpty(strings.TrimSpace(r.Company.DisplayName), "Unknown company"),
		Title:       title,
		Locations:   splitLocations(r.Location.DisplayName),
		WorkModes:   inferWorkModes(title, r.Location.DisplayName),
		Salary:      salary,
		URL:         r.RedirectURL,
		ApplyURL:    r.RedirectURL,
		Description: HTMLToText(r.Description),
		PostedAt:    parseTimeAny(r.Created),
	}
}
