package sources

import (
	"context"
	"fmt"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// USAJobs searches USAJOBS, the US federal government's job site. It needs
// the user's own free API key, and USAJOBS requires the email address the
// key was issued to in every request.
// API: https://developer.usajobs.gov/api-reference/get-api-search
type USAJobs struct {
	c    *Client
	base string
}

// NewUSAJobsAt returns a USAJOBS adapter that calls base instead of the
// real API. For tests.
func NewUSAJobsAt(c *Client, base string) *USAJobs { return &USAJobs{c: c, base: base} }

func (u *USAJobs) Info() Info {
	return Info{
		Kind:        KindUSAJobs,
		Label:       "USAJOBS",
		Description: "Searches US federal government jobs. Needs a free USAJOBS API key.",
		Layer:       LayerAggregator,
		ConfigFields: []Field{
			{Key: "keyword", Label: "Search for", Placeholder: "registered nurse", Required: true,
				Help: "Job title or keywords"},
			{Key: "location", Label: "Location", Placeholder: "Denver, Colorado",
				Help: "Leave blank to search everywhere"},
		},
		CredentialFields: []Field{
			{Key: "api_key", Label: "API key", Required: true},
			{Key: "email", Label: "Email the key was issued to", Required: true,
				Help: "USAJOBS requires it with every request. It is stored with your key and sent only to USAJOBS."},
		},
		SignupURL: "https://developer.usajobs.gov/apirequest/",
	}
}

func (u *USAJobs) Validate(cfg Config) (Config, string, error) {
	cfg = cleanConfig(cfg)
	if cfg["keyword"] == "" {
		return nil, "", invalid("enter what to search for")
	}
	out := Config{"keyword": cfg["keyword"]}
	if cfg["location"] != "" {
		out["location"] = cfg["location"]
	}
	return out, "USAJOBS", nil
}

type usajobsItem struct {
	MatchedObjectID         string `json:"MatchedObjectId"`
	MatchedObjectDescriptor struct {
		PositionID              string   `json:"PositionID"`
		PositionTitle           string   `json:"PositionTitle"`
		PositionURI             string   `json:"PositionURI"`
		ApplyURI                []string `json:"ApplyURI"`
		PositionLocationDisplay string   `json:"PositionLocationDisplay"`
		PositionLocation        []struct {
			LocationName string `json:"LocationName"`
		} `json:"PositionLocation"`
		OrganizationName     string `json:"OrganizationName"`
		DepartmentName       string `json:"DepartmentName"`
		QualificationSummary string `json:"QualificationSummary"`
		PositionRemuneration []struct {
			MinimumRange     string `json:"MinimumRange"`
			MaximumRange     string `json:"MaximumRange"`
			RateIntervalCode string `json:"RateIntervalCode"`
		} `json:"PositionRemuneration"`
		PublicationStartDate string `json:"PublicationStartDate"`
		UserArea             struct {
			Details struct {
				JobSummary       string   `json:"JobSummary"`
				MajorDuties      []string `json:"MajorDuties"`
				TeleworkEligible bool     `json:"TeleworkEligible"`
				RemoteIndicator  bool     `json:"RemoteIndicator"`
			} `json:"Details"`
		} `json:"UserArea"`
	} `json:"MatchedObjectDescriptor"`
}

func (u *USAJobs) root() string {
	if u.base != "" {
		return u.base
	}
	return "https://data.usajobs.gov/api/search"
}

func (u *USAJobs) Fetch(ctx context.Context, cfg Config, creds Credentials) (Result, error) {
	if err := requireCreds(u.Info(), creds); err != nil {
		return Result{}, err
	}
	if _, err := mail.ParseAddress(creds["email"]); err != nil {
		return Result{}, fmt.Errorf("USAJOBS needs a valid email address: fix it on the Sources screen")
	}
	q := url.Values{}
	q.Set("Keyword", cfg["keyword"])
	if cfg["location"] != "" {
		q.Set("LocationName", cfg["location"])
	}
	q.Set("ResultsPerPage", "250")
	headers := map[string]string{
		"Host":              "data.usajobs.gov",
		"User-Agent":        creds["email"],
		"Authorization-Key": creds["api_key"],
	}
	if u.base != "" {
		delete(headers, "Host")
	}
	var body struct {
		SearchResult struct {
			Items []usajobsItem `json:"SearchResultItems"`
		} `json:"SearchResult"`
	}
	if err := u.c.GetJSON(ctx, u.root()+"?"+q.Encode(), headers, &body); err != nil {
		return Result{}, fmt.Errorf("USAJOBS search: %w", err)
	}
	var res Result
	for _, it := range body.SearchResult.Items {
		res.Postings = append(res.Postings, u.posting(it))
	}
	return res, nil
}

func (u *USAJobs) posting(it usajobsItem) Posting {
	d := it.MatchedObjectDescriptor
	var locs []string
	for _, l := range d.PositionLocation {
		if l.LocationName != "" {
			locs = append(locs, l.LocationName)
		}
	}
	if len(locs) == 0 {
		locs = splitLocations(d.PositionLocationDisplay)
	}
	var modes []WorkMode
	if d.UserArea.Details.RemoteIndicator {
		modes = append(modes, WorkModeRemote)
	} else if d.UserArea.Details.TeleworkEligible {
		modes = append(modes, WorkModeHybrid)
	}
	parts := []string{d.UserArea.Details.JobSummary}
	if len(d.UserArea.Details.MajorDuties) > 0 {
		parts = append(parts, "Duties\n- "+strings.Join(d.UserArea.Details.MajorDuties, "\n- "))
	}
	if d.QualificationSummary != "" {
		parts = append(parts, "Qualifications\n"+d.QualificationSummary)
	}
	salary := ""
	if len(d.PositionRemuneration) > 0 {
		r := d.PositionRemuneration[0]
		lo, _ := strconv.ParseFloat(r.MinimumRange, 64)
		hi, _ := strconv.ParseFloat(r.MaximumRange, 64)
		if hi > 0 {
			salary = formatRange("USD", lo, hi, r.RateIntervalCode)
		}
	}
	apply := d.PositionURI
	if len(d.ApplyURI) > 0 {
		apply = d.ApplyURI[0]
	}
	id := firstNonEmpty(it.MatchedObjectID, d.PositionID)
	return Posting{
		Key:         fmt.Sprintf("%s:%s", KindUSAJobs, id),
		Company:     firstNonEmpty(d.OrganizationName, d.DepartmentName, "US federal government"),
		Title:       strings.TrimSpace(d.PositionTitle),
		Locations:   locs,
		WorkModes:   modes,
		Salary:      salary,
		URL:         d.PositionURI,
		ApplyURL:    apply,
		Description: tidy(HTMLToText(strings.Join(nonEmpty(parts), "\n\n"))),
		PostedAt:    parseUSAJobsTime(d.PublicationStartDate),
	}
}

// parseUSAJobsTime reads USAJOBS dates, which have no time zone.
func parseUSAJobsTime(s string) time.Time {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05.0000", "2006-01-02T15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}
