package services

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/postings"
	"github.com/DingVersion3/zelverra/internal/rules"
)

// CompanyList is a list the user puts companies on.
type CompanyList string

const (
	CompanyListTier1   CompanyList = "tier1"
	CompanyListBlocked CompanyList = "blocked"
)

// Company is a company on one of the user's lists.
type Company struct {
	ID   int64       `json:"id"`
	Name string      `json:"name"`
	List CompanyList `json:"list"`
}

// CompanyInput adds a company to a list. A company already on the other
// list moves.
type CompanyInput struct {
	Name string      `json:"name"`
	List CompanyList `json:"list"`
}

// CompanySwitches are the tier switches.
type CompanySwitches struct {
	BigCompaniesOn bool `json:"bigCompaniesOn"`
	// NonprofitsOn shows postings from employers on the large-nonprofit
	// list.
	NonprofitsOn   bool `json:"nonprofitsOn"`
	MidsizeSmallOn bool `json:"midsizeSmallOn"`
}

// CompaniesView is everything on the Companies screen.
type CompaniesView struct {
	Tier1    []Company       `json:"tier1"`
	Blocked  []Company       `json:"blocked"`
	Switches CompanySwitches `json:"switches"`
	// BigListSize is how many companies the built-in big-company list holds.
	BigListSize int `json:"bigListSize"`
	// NonprofitListSize is how many employers the built-in large-nonprofit
	// list holds.
	NonprofitListSize int           `json:"nonprofitListSize"`
	Summary           FilterSummary `json:"summary"`
}

// CompanyMatch is a company name seen in postings, for picking companies.
type CompanyMatch struct {
	Name string `json:"name"`
	// Postings is how many stored postings name it.
	Postings int         `json:"postings"`
	Tier     CompanyTier `json:"tier"`
}

// CompanyService reads and changes the user's company choices. Every change
// re-runs the rules over all postings before it returns.
type CompanyService struct {
	q     *store.Queries
	store *postings.Store
}

// NewCompanyService returns the service.
func NewCompanyService(db *sql.DB, ps *postings.Store) *CompanyService {
	return &CompanyService{q: store.New(db), store: ps}
}

// GetCompanies returns the lists, switches and counts.
func (s *CompanyService) GetCompanies(ctx context.Context) (CompaniesView, error) {
	c, err := s.store.Counts(ctx)
	if err != nil {
		return CompaniesView{}, err
	}
	return s.view(ctx, c)
}

// AddCompany puts a company on Tier 1 or the blocklist.
func (s *CompanyService) AddCompany(ctx context.Context, input CompanyInput) (CompaniesView, error) {
	if input.List != CompanyListTier1 && input.List != CompanyListBlocked {
		return CompaniesView{}, fmt.Errorf("unknown company list %q", input.List)
	}
	name, err := cleanName(input.Name, 200, "company name")
	if err != nil {
		return CompaniesView{}, err
	}
	norm := rules.NormalizeCompany(name)
	if norm == "" {
		return CompaniesView{}, errors.New("enter a company name with letters or numbers in it")
	}
	cur, err := s.q.GetCompanyByNorm(ctx, norm)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		_, err = s.q.CreateCompany(ctx, store.CreateCompanyParams{Name: name, NormName: norm, List: string(input.List)})
	case err == nil && cur.List == string(input.List):
		return CompaniesView{}, fmt.Errorf("%s is already on that list", cur.Name)
	case err == nil:
		_, err = s.q.MoveCompany(ctx, store.MoveCompanyParams{Name: name, List: string(input.List), ID: cur.ID})
	}
	if err != nil {
		return CompaniesView{}, fmt.Errorf("add company: %w", err)
	}
	return s.refilter(ctx)
}

// RemoveCompany takes a company off its list.
func (s *CompanyService) RemoveCompany(ctx context.Context, id int64) (CompaniesView, error) {
	n, err := s.q.DeleteCompany(ctx, id)
	if err != nil {
		return CompaniesView{}, fmt.Errorf("remove company %d: %w", id, err)
	}
	if n == 0 {
		return CompaniesView{}, fmt.Errorf("company %d not found", id)
	}
	return s.refilter(ctx)
}

// SetCompanySwitches turns big companies, large nonprofits, or mid-size
// and small companies on or off. Tier 1 companies always pass; blocked
// ones never do.
func (s *CompanyService) SetCompanySwitches(ctx context.Context, sw CompanySwitches) (CompaniesView, error) {
	if err := rules.SaveSwitches(ctx, s.q, sw.BigCompaniesOn, sw.NonprofitsOn, sw.MidsizeSmallOn); err != nil {
		return CompaniesView{}, err
	}
	return s.refilter(ctx)
}

// SearchCompanies returns up to 10 company names from stored postings that
// contain query (all of them, most postings first, when query is empty).
func (s *CompanyService) SearchCompanies(ctx context.Context, query string) ([]CompanyMatch, error) {
	q := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(query, "\x00", "")))
	if len(q) > 200 {
		q = q[:200]
	}
	rows, err := s.q.SearchPostingCompanies(ctx, store.SearchPostingCompaniesParams{Search: q, MaxResults: 10})
	if err != nil {
		return nil, fmt.Errorf("search companies: %w", err)
	}
	c, err := rules.LoadCompanies(ctx, s.q)
	if err != nil {
		return nil, err
	}
	out := []CompanyMatch{}
	for _, r := range rows {
		out = append(out, CompanyMatch{Name: r.Company, Postings: int(r.N), Tier: CompanyTier(rules.TierOf(r.Company, c))})
	}
	return out, nil
}

func (s *CompanyService) refilter(ctx context.Context) (CompaniesView, error) {
	c, err := s.store.Refilter(ctx)
	if err != nil {
		return CompaniesView{}, err
	}
	return s.view(ctx, c)
}

func (s *CompanyService) view(ctx context.Context, c postings.FilterCounts) (CompaniesView, error) {
	rows, err := s.q.ListCompanies(ctx)
	if err != nil {
		return CompaniesView{}, fmt.Errorf("read companies: %w", err)
	}
	sw, err := rules.LoadCompanies(ctx, s.q)
	if err != nil {
		return CompaniesView{}, err
	}
	v := CompaniesView{
		Tier1: []Company{}, Blocked: []Company{}, BigListSize: rules.BigListSize(),
		NonprofitListSize: rules.NonprofitListSize(), Summary: summarize(c),
		Switches: CompanySwitches{BigCompaniesOn: sw.BigOn, NonprofitsOn: sw.NonprofitOn, MidsizeSmallOn: sw.SmallOn},
	}
	for _, r := range rows {
		co := Company{ID: r.ID, Name: r.Name, List: CompanyList(r.List)}
		if co.List == CompanyListBlocked {
			v.Blocked = append(v.Blocked, co)
		} else {
			v.Tier1 = append(v.Tier1, co)
		}
	}
	return v, nil
}
