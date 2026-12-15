package services

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/DingVersion3/zelverra/internal/postings"
	"github.com/DingVersion3/zelverra/internal/sources"
)

// rulesEnv stores three made-up postings and returns the services.
func rulesEnv(t *testing.T) (*testEnv, *RulesService, *CompanyService) {
	t.Helper()
	e := newEnv(t)
	src := e.addBoard(t)
	ps := postings.New(e.conn)
	post := func(key, company, title, text string) sources.Posting {
		return sources.Posting{Key: key, Company: company, Title: title, Description: text,
			Locations: []string{"Springfield, IL"}, WorkModes: []sources.WorkMode{sources.WorkModeOnsite}, URL: "https://example.com/" + key}
	}
	if _, err := ps.Ingest(context.Background(), src.ID, sources.Result{Postings: []sources.Posting{
		post("t:1", "Acme Robotics", "Senior Backend Engineer", "Go and Postgres."),
		post("t:2", "Bolt Grocers", "Night Stocker", "Stock shelves overnight."),
		post("t:3", "Bolt Grocers", "Cashier", "Run the till. Weekends required."),
	}}); err != nil {
		t.Fatal(err)
	}
	return e, NewRulesService(e.conn, ps), NewCompanyService(e.conn, ps)
}

func titles(t *testing.T, e *testEnv, q PostingQuery) []string {
	t.Helper()
	page, err := e.postings.ListPostings(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, p := range page.Postings {
		out = append(out, p.Title)
	}
	return out
}

func TestRulesChangeWhichPostingsShow(t *testing.T) {
	e, rs, _ := rulesEnv(t)
	ctx := context.Background()
	v, err := rs.GetRules(ctx)
	if err != nil || v.Summary.Shown != 3 || v.Summary.FilteredOut != 0 || len(v.Rules) != 0 {
		t.Fatalf("start = %+v err %v", v, err)
	}

	v, err = rs.AddRule(ctx, RuleInput{Kind: RuleTitleExclude, Value: "  senior "})
	if err != nil {
		t.Fatal(err)
	}
	if v.Summary.Shown != 2 || v.Summary.FilteredOut != 1 || v.Summary.ByTitle != 1 || v.Rules[0].Value != "senior" || v.Rules[0].FilteredOut != 1 {
		t.Fatalf("after title rule = %+v", v)
	}
	if got := titles(t, e, PostingQuery{}); len(got) != 2 {
		t.Errorf("list shows %q", got)
	}
	page, _ := e.postings.ListPostings(ctx, PostingQuery{Statuses: []PostingStatus{StatusFilteredOut}})
	if page.Total != 1 || page.FilteredOut != 1 || page.Postings[0].FilterReason != `The title contains "senior"` || page.Postings[0].FilterSettings != FilterSettingsRules || page.Postings[0].Status != StatusFilteredOut {
		t.Errorf("filtered page = %+v", page)
	}

	v, err = rs.AddRule(ctx, RuleInput{Kind: RuleKeywordExclude, Value: "weekends"})
	if err != nil || v.Summary.Shown != 1 || v.Summary.ByKeyword != 1 {
		t.Fatalf("after keyword rule = %+v err %v", v.Summary, err)
	}
	v, err = rs.AddRule(ctx, RuleInput{Kind: RuleKeywordInclude, Value: "kubernetes"})
	if err != nil || v.Summary.Shown != 0 || v.Summary.NoKeywordMatch != 1 {
		t.Fatalf("after include rule = %+v err %v", v.Summary, err)
	}

	// Removing rules brings postings back.
	for _, r := range v.Rules {
		if v, err = rs.DeleteRule(ctx, r.ID); err != nil {
			t.Fatal(err)
		}
	}
	if v.Summary.Shown != 3 || v.Summary.FilteredOut != 0 {
		t.Errorf("after deleting all = %+v", v.Summary)
	}
}

func TestRulesLeaveTheUsersStatusesAlone(t *testing.T) {
	e, rs, _ := rulesEnv(t)
	ctx := context.Background()
	page, _ := e.postings.ListPostings(ctx, PostingQuery{Search: "cashier"})
	if _, err := e.postings.Shortlist(ctx, page.Postings[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, err := rs.AddRule(ctx, RuleInput{Kind: RuleTitleExclude, Value: "cashier"}); err != nil {
		t.Fatal(err)
	}
	page, _ = e.postings.ListPostings(ctx, PostingQuery{Search: "cashier"})
	if len(page.Postings) != 1 || page.Postings[0].Status != StatusShortlisted {
		t.Errorf("shortlisted posting = %+v", page.Postings)
	}
}

func TestRuleValidation(t *testing.T) {
	_, rs, _ := rulesEnv(t)
	ctx := context.Background()
	for _, in := range []RuleInput{
		{Kind: "nonsense", Value: "x"},
		{Kind: RuleAnswer, Value: "generalist roles count"},
		{Kind: RuleTitleInclude, Value: "   "},
		{Kind: RuleTitleInclude, Value: strings.Repeat("a", 101)},
		{Kind: RuleTitleInclude, Value: "bad\x00value"},
	} {
		if _, err := rs.AddRule(ctx, in); err == nil {
			t.Errorf("AddRule(%+v) was accepted", in)
		}
	}
	v, err := rs.AddRule(ctx, RuleInput{Kind: RuleLocation, Value: "Springfield"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rs.AddRule(ctx, RuleInput{Kind: RuleLocation, Value: "SPRINGFIELD"}); err == nil || !strings.Contains(err.Error(), "already") {
		t.Errorf("duplicate rule err = %v", err)
	}
	id := v.Rules[0].ID
	if _, err := rs.UpdateRule(ctx, id, RuleInput{Kind: RuleTitleInclude, Value: "x"}); err == nil {
		t.Error("changing a rule's kind was accepted")
	}
	if v, err = rs.UpdateRule(ctx, id, RuleInput{Kind: RuleLocation, Value: "Reno"}); err != nil || v.Rules[0].Value != "Reno" {
		t.Errorf("update = %+v err %v", v.Rules, err)
	}
	if _, err := rs.DeleteRule(ctx, 9999); err == nil {
		t.Error("deleting a missing rule was accepted")
	}
}

func TestRuleSettings(t *testing.T) {
	_, rs, _ := rulesEnv(t)
	ctx := context.Background()
	years := 3
	v, err := rs.SetRuleSettings(ctx, RuleSettings{Levels: []SeniorityLevel{LevelEntry, LevelMid, LevelEntry}, MaxYearsRequired: &years, WorkModes: []WorkMode{WorkModeRemote}})
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Settings.Levels) != 2 || *v.Settings.MaxYearsRequired != 3 || len(v.Settings.WorkModes) != 1 {
		t.Errorf("settings = %+v", v.Settings)
	}
	// Settings come back as ticked: all three work modes stay all three,
	// and accept the same postings as none.
	v, err = rs.SetRuleSettings(ctx, RuleSettings{WorkModes: []WorkMode{WorkModeRemote, WorkModeHybrid, WorkModeOnsite}})
	if err != nil || len(v.Settings.WorkModes) != 3 || v.Settings.MaxYearsRequired != nil || len(v.Settings.Levels) != 0 || v.Summary.Shown != 3 {
		t.Errorf("settings = %+v summary %+v err %v", v.Settings, v.Summary, err)
	}
	bad := 51
	for _, in := range []RuleSettings{{Levels: []SeniorityLevel{"wizard"}}, {MaxYearsRequired: &bad}, {WorkModes: []WorkMode{"moon"}}} {
		if _, err := rs.SetRuleSettings(ctx, in); err == nil {
			t.Errorf("SetRuleSettings(%+v) was accepted", in)
		}
	}
}

func TestCompanies(t *testing.T) {
	e, _, cs := rulesEnv(t)
	ctx := context.Background()
	v, err := cs.GetCompanies(ctx)
	if err != nil || !v.Switches.BigCompaniesOn || !v.Switches.NonprofitsOn || !v.Switches.MidsizeSmallOn || len(v.Tier1)+len(v.Blocked) != 0 || v.NonprofitListSize < 1 {
		t.Fatalf("start = %+v err %v", v, err)
	}

	v, err = cs.AddCompany(ctx, CompanyInput{Name: " Bolt  Grocers ", List: CompanyListBlocked})
	if err != nil || len(v.Blocked) != 1 || v.Blocked[0].Name != "Bolt Grocers" || v.Summary.ByCompany != 2 || v.Summary.Shown != 1 {
		t.Fatalf("after block = %+v err %v", v, err)
	}
	page, _ := e.postings.ListPostings(ctx, PostingQuery{Statuses: []PostingStatus{StatusFilteredOut}})
	if len(page.Postings) != 2 || page.Postings[0].FilterReason != "Bolt Grocers is on your blocklist" || page.Postings[0].FilterSettings != FilterSettingsCompanies || page.Postings[0].Tier != TierBlocked {
		t.Errorf("blocked postings = %+v", page.Postings)
	}
	if _, err := cs.AddCompany(ctx, CompanyInput{Name: "bolt grocers", List: CompanyListBlocked}); err == nil {
		t.Error("adding a company twice to one list was accepted")
	}

	// Moving it to Tier 1 unblocks it, and Tier 1 passes with mid-size and
	// small switched off.
	v, err = cs.AddCompany(ctx, CompanyInput{Name: "Bolt Grocers", List: CompanyListTier1})
	if err != nil || len(v.Blocked) != 0 || len(v.Tier1) != 1 {
		t.Fatalf("after move = %+v err %v", v, err)
	}
	v, err = cs.SetCompanySwitches(ctx, CompanySwitches{BigCompaniesOn: true, NonprofitsOn: true, MidsizeSmallOn: false})
	if err != nil || v.Summary.Shown != 2 || v.Summary.ByCompany != 1 {
		t.Fatalf("after switch = %+v err %v", v.Summary, err)
	}
	if got := titles(t, e, PostingQuery{Tiers: []CompanyTier{TierOne}}); len(got) != 2 {
		t.Errorf("tier 1 postings = %q", got)
	}
	if _, err := e.postings.ListPostings(ctx, PostingQuery{Tiers: []CompanyTier{"gold"}}); err == nil {
		t.Error("an unknown tier was accepted")
	}

	v, err = cs.RemoveCompany(ctx, v.Tier1[0].ID)
	if err != nil || v.Summary.Shown != 0 {
		t.Fatalf("after remove = %+v err %v", v.Summary, err)
	}
	for _, in := range []CompanyInput{{Name: "x", List: "gold"}, {Name: "", List: CompanyListTier1}} {
		if _, err := cs.AddCompany(ctx, in); err == nil {
			t.Errorf("AddCompany(%+v) was accepted", in)
		}
	}
}

func TestSearchCompanies(t *testing.T) {
	_, _, cs := rulesEnv(t)
	ctx := context.Background()
	got, err := cs.SearchCompanies(ctx, "BOLT")
	if err != nil || len(got) != 1 || got[0].Name != "Bolt Grocers" || got[0].Postings != 2 || got[0].Tier != TierMidsizeSmall {
		t.Fatalf("search = %+v err %v", got, err)
	}
	if got, _ := cs.SearchCompanies(ctx, ""); len(got) != 2 || got[0].Name != "Bolt Grocers" {
		t.Errorf("all = %+v", got)
	}
	if got, _ := cs.SearchCompanies(ctx, "%"); len(got) != 0 {
		t.Errorf("a wildcard matched %+v", got)
	}
}

// Refilter reads postings in batches; every batch must be checked.
func TestRefilterCoversEveryBatch(t *testing.T) {
	e, rs, _ := rulesEnv(t)
	ctx := context.Background()
	var many []sources.Posting
	for i := range 450 {
		key := fmt.Sprintf("b:%d", i)
		many = append(many, sources.Posting{Key: key, Company: "Delta Freight", Title: fmt.Sprintf("Senior Driver %d", i),
			Description: fmt.Sprintf("Route %d.", i), URL: "https://example.com/" + key})
	}
	var srcID int64
	if err := e.conn.QueryRowContext(ctx, "SELECT id FROM sources LIMIT 1").Scan(&srcID); err != nil {
		t.Fatal(err)
	}
	if _, err := postings.New(e.conn).Ingest(ctx, srcID, sources.Result{Postings: many}); err != nil {
		t.Fatal(err)
	}
	v, err := rs.AddRule(ctx, RuleInput{Kind: RuleTitleExclude, Value: "senior"})
	if err != nil {
		t.Fatal(err)
	}
	if v.Summary.FilteredOut != 451 || v.Summary.Shown != 2 {
		t.Errorf("summary = %+v, want 451 hidden and 2 shown", v.Summary)
	}
	if page, err := e.postings.ListPostings(ctx, PostingQuery{}); err != nil || page.Total != 2 || page.Postings[0].FilterSettings != FilterSettingsNone {
		t.Errorf("shown page = %+v, err %v", page, err)
	}
}

func TestRuleListLimit(t *testing.T) {
	_, rs, _ := rulesEnv(t)
	ctx := context.Background()
	for i := range maxRulesPerKind {
		if _, err := rs.AddRule(ctx, RuleInput{Kind: RuleKeywordExclude, Value: fmt.Sprintf("word%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := rs.AddRule(ctx, RuleInput{Kind: RuleKeywordExclude, Value: "one more"}); err == nil || !strings.Contains(err.Error(), "up to 200") {
		t.Errorf("rule over the limit: err %v", err)
	}
	if _, err := rs.AddRule(ctx, RuleInput{Kind: RuleTitleInclude, Value: "engineer"}); err != nil {
		t.Errorf("other lists still take rules: %v", err)
	}
}

func TestNonprofitSwitch(t *testing.T) {
	e, _, cs := rulesEnv(t)
	ctx := context.Background()
	var srcID int64
	if err := e.conn.QueryRowContext(ctx, "SELECT id FROM sources LIMIT 1").Scan(&srcID); err != nil {
		t.Fatal(err)
	}
	if _, err := postings.New(e.conn).Ingest(ctx, srcID, sources.Result{Postings: []sources.Posting{
		{Key: "n:1", Company: "Mayo Clinic", Title: "Staff Nurse", Description: "Care.", URL: "https://example.com/n1"},
	}}); err != nil {
		t.Fatal(err)
	}
	if got := titles(t, e, PostingQuery{Tiers: []CompanyTier{TierNonprofit}}); len(got) != 1 {
		t.Fatalf("nonprofit postings = %q", got)
	}
	v, err := cs.SetCompanySwitches(ctx, CompanySwitches{BigCompaniesOn: true, NonprofitsOn: false, MidsizeSmallOn: true})
	if err != nil || v.Switches.NonprofitsOn || v.Summary.ByCompany != 1 || v.Summary.Shown != 3 {
		t.Fatalf("nonprofits off = %+v summary %+v err %v", v.Switches, v.Summary, err)
	}
	page, _ := e.postings.ListPostings(ctx, PostingQuery{Statuses: []PostingStatus{StatusFilteredOut}})
	if len(page.Postings) != 1 || page.Postings[0].FilterReason != "Large nonprofits are switched off" || page.Postings[0].FilterSettings != FilterSettingsCompanies {
		t.Errorf("hidden = %+v", page.Postings)
	}
}
