package services

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/postings"
	"github.com/DingVersion3/zelverra/internal/rules"
	"github.com/DingVersion3/zelverra/internal/sources"
)

// RuleKind is what a rule matches.
type RuleKind string

const (
	// RuleTitleInclude: the title must contain one of these words.
	RuleTitleInclude RuleKind = "title_include"
	// RuleTitleExclude: the title must contain none of these words.
	RuleTitleExclude RuleKind = "title_exclude"
	// RuleKeywordInclude: the title or text must contain one of these.
	RuleKeywordInclude RuleKind = "keyword_include"
	// RuleKeywordExclude: the title or text must contain none of these.
	RuleKeywordExclude RuleKind = "keyword_exclude"
	// RuleLocation: a place the user can work onsite or hybrid.
	RuleLocation RuleKind = "location"
	// RuleRemoteLocation: where a remote job may be based. None means
	// remote jobs from anywhere.
	RuleRemoteLocation RuleKind = "remote_location"
	// RuleSkill: a skill the user is applying with. Compared with each
	// posting's stack once AI extraction reads postings (phase 3).
	RuleSkill RuleKind = "skill"
	// RuleAnswer: saved from a review queue answer (phase 5). Listed, not
	// added here.
	RuleAnswer RuleKind = "answer"
)

// SeniorityLevel is a level read from a posting's title.
type SeniorityLevel string

const (
	LevelIntern   SeniorityLevel = "intern"
	LevelEntry    SeniorityLevel = "entry"    // entry-level, junior, graduate
	LevelMid      SeniorityLevel = "mid"      // mid-level, II
	LevelSenior   SeniorityLevel = "senior"   // senior, III
	LevelLead     SeniorityLevel = "lead"     // lead, staff, principal
	LevelDirector SeniorityLevel = "director" // director, head of, VP, chief
)

// CompanyTier is a posting's company tier.
type CompanyTier string

const (
	TierOne          CompanyTier = "tier1"
	TierBig          CompanyTier = "big"
	TierNonprofit    CompanyTier = "nonprofit"
	TierMidsizeSmall CompanyTier = "midsize_small"
	TierBlocked      CompanyTier = "blocked"
)

// FilterSettings names a settings screen that holds the rule hiding a
// posting.
type FilterSettings string

const (
	FilterSettingsNone      FilterSettings = ""
	FilterSettingsRules     FilterSettings = "rules"
	FilterSettingsCompanies FilterSettings = "companies"
)

// filterSettings says which screen holds the rule behind a filter code.
func filterSettings(code string) FilterSettings {
	switch rules.Code(code) {
	case "":
		return FilterSettingsNone
	case rules.CodeBlocked, rules.CodeTierBig, rules.CodeTierNonprofit, rules.CodeTierSmall:
		return FilterSettingsCompanies
	default:
		return FilterSettingsRules
	}
}

// Rule is one of the user's rules.
type Rule struct {
	ID    int64    `json:"id"`
	Kind  RuleKind `json:"kind"`
	Value string   `json:"value"`
	// FilteredOut is how many open postings this rule alone hides. Rules
	// that must match (include rules, locations) hide postings together,
	// so theirs are counted on FilterSummary instead.
	FilteredOut int    `json:"filteredOut"`
	CreatedAt   string `json:"createdAt"`
}

// RuleInput adds or edits a rule.
type RuleInput struct {
	Kind  RuleKind `json:"kind"`
	Value string   `json:"value"`
}

// RuleSettings are the rules that are choices rather than word lists.
type RuleSettings struct {
	// Levels are the accepted seniority levels; empty or all of them
	// accepts every level. They are stored as ticked.
	// A title that names no level always passes.
	Levels []SeniorityLevel `json:"levels"`
	// MaxYearsRequired (0–50, or null for no limit) is applied once AI
	// extraction reads the years a posting asks for (phase 3).
	MaxYearsRequired *int `json:"maxYearsRequired"`
	// WorkModes are the accepted work modes; empty or all three accepts
	// every mode. They are stored as ticked.
	WorkModes []WorkMode `json:"workModes"`
}

// FilterSummary says how many open postings the rules show and hide.
type FilterSummary struct {
	Shown       int `json:"shown"`
	FilteredOut int `json:"filteredOut"`
	// Why postings are hidden; each hidden posting counts once, under the
	// first rule it failed.
	ByCompany      int `json:"byCompany"`      // blocklist and tier switches
	ByTitle        int `json:"byTitle"`        // title words, either kind
	BySeniority    int `json:"bySeniority"`    // seniority levels and years of experience
	ByWhere        int `json:"byWhere"`        // work modes and locations
	ByKeyword      int `json:"byKeyword"`      // keywords, either kind
	ByAnswer       int `json:"byAnswer"`       // review queue answers that rule a posting out
	NoTitleMatch   int `json:"noTitleMatch"`   // has none of the title include words
	NoKeywordMatch int `json:"noKeywordMatch"` // has none of the keyword include words
}

// RulesView is everything on the Rules screen.
type RulesView struct {
	// Rules are the word and place lists; answer rules are in SavedAnswers.
	Rules    []Rule        `json:"rules"`
	Settings RuleSettings  `json:"settings"`
	Summary  FilterSummary `json:"summary"`
	// SavedAnswers are the rules saved from review queue answers, newest
	// first. DeleteRule removes one by its ID.
	SavedAnswers []SavedAnswer `json:"savedAnswers"`
}

// RulesService reads and changes the user's rules. Every change re-runs the
// rules over all postings before it returns.
type RulesService struct {
	db    *sql.DB
	q     *store.Queries
	store *postings.Store
}

// NewRulesService returns the service.
func NewRulesService(db *sql.DB, ps *postings.Store) *RulesService {
	return &RulesService{db: db, q: store.New(db), store: ps}
}

// GetRules returns the rules, settings and counts.
func (s *RulesService) GetRules(ctx context.Context) (RulesView, error) {
	c, err := s.store.Counts(ctx)
	if err != nil {
		return RulesView{}, err
	}
	return s.view(ctx, c)
}

// AddRule adds a rule.
func (s *RulesService) AddRule(ctx context.Context, input RuleInput) (RulesView, error) {
	kind, value, err := checkRule(input)
	if err != nil {
		return RulesView{}, err
	}
	// Every rule is checked against every posting, so the lists stay short.
	n, err := s.q.CountRulesOfKind(ctx, string(kind))
	if err != nil {
		return RulesView{}, fmt.Errorf("count rules: %w", err)
	}
	if n >= maxRulesPerKind {
		return RulesView{}, fmt.Errorf("you can have up to %d rules in one list", maxRulesPerKind)
	}
	_, err = s.q.CreateRule(ctx, store.CreateRuleParams{Kind: string(kind), Value: value, NormValue: rules.NormValue(value)})
	if isUniqueViolation(err) {
		return RulesView{}, fmt.Errorf("you already have the rule %q", value)
	}
	if err != nil {
		return RulesView{}, fmt.Errorf("add rule: %w", err)
	}
	return s.refilter(ctx)
}

// UpdateRule changes a rule's value. Its kind stays.
func (s *RulesService) UpdateRule(ctx context.Context, id int64, input RuleInput) (RulesView, error) {
	cur, err := s.q.GetRule(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return RulesView{}, fmt.Errorf("rule %d not found", id)
	}
	if err != nil {
		return RulesView{}, fmt.Errorf("read rule %d: %w", id, err)
	}
	if input.Kind != RuleKind(cur.Kind) {
		return RulesView{}, errors.New("a rule's kind can't change: remove it and add a new one")
	}
	_, value, err := checkRule(input)
	if err != nil {
		return RulesView{}, err
	}
	_, err = s.q.UpdateRule(ctx, store.UpdateRuleParams{Value: value, NormValue: rules.NormValue(value), ID: id})
	if isUniqueViolation(err) {
		return RulesView{}, fmt.Errorf("you already have the rule %q", value)
	}
	if err != nil {
		return RulesView{}, fmt.Errorf("update rule %d: %w", id, err)
	}
	return s.refilter(ctx)
}

// DeleteRule removes a rule, including a saved answer rule.
func (s *RulesService) DeleteRule(ctx context.Context, id int64) (RulesView, error) {
	n, err := s.q.DeleteRule(ctx, id)
	if err != nil {
		return RulesView{}, fmt.Errorf("delete rule %d: %w", id, err)
	}
	if n == 0 {
		return RulesView{}, fmt.Errorf("rule %d not found", id)
	}
	return s.refilter(ctx)
}

// SetRuleSettings replaces the seniority, years and work mode settings.
func (s *RulesService) SetRuleSettings(ctx context.Context, settings RuleSettings) (RulesView, error) {
	var rs rules.Settings
	seen := map[SeniorityLevel]bool{}
	for _, l := range settings.Levels {
		if !validLevel(l) {
			return RulesView{}, fmt.Errorf("unknown seniority level %q", l)
		}
		if !seen[l] {
			seen[l] = true
			rs.Levels = append(rs.Levels, rules.Level(l))
		}
	}
	if y := settings.MaxYearsRequired; y != nil {
		if *y < 0 || *y > 50 {
			return RulesView{}, errors.New("years required must be between 0 and 50")
		}
		rs.MaxYearsRequired = y
	}
	modes := map[WorkMode]bool{}
	for _, m := range settings.WorkModes {
		if m != WorkModeRemote && m != WorkModeHybrid && m != WorkModeOnsite {
			return RulesView{}, fmt.Errorf("unknown work mode %q", m)
		}
		if !modes[m] {
			modes[m] = true
			rs.WorkModes = append(rs.WorkModes, sources.WorkMode(m))
		}
	}
	if err := rules.SaveSettings(ctx, s.q, rs); err != nil {
		return RulesView{}, err
	}
	return s.refilter(ctx)
}

func (s *RulesService) refilter(ctx context.Context) (RulesView, error) {
	c, err := s.store.Refilter(ctx)
	if err != nil {
		return RulesView{}, err
	}
	return s.view(ctx, c)
}

func (s *RulesService) view(ctx context.Context, c postings.FilterCounts) (RulesView, error) {
	rows, err := s.q.ListRules(ctx)
	if err != nil {
		return RulesView{}, fmt.Errorf("read rules: %w", err)
	}
	settings, err := rules.LoadSettings(ctx, s.q)
	if err != nil {
		return RulesView{}, err
	}
	v := RulesView{Rules: []Rule{}, SavedAnswers: []SavedAnswer{}, Summary: summarize(c), Settings: RuleSettings{Levels: []SeniorityLevel{}, WorkModes: []WorkMode{}, MaxYearsRequired: settings.MaxYearsRequired}}
	for _, r := range rows {
		if r.Kind == string(rules.KindAnswer) {
			continue
		}
		v.Rules = append(v.Rules, Rule{ID: r.ID, Kind: RuleKind(r.Kind), Value: r.Value, FilteredOut: c.ByRule[r.ID], CreatedAt: rfc3339(r.CreatedAt)})
	}
	answers, err := s.q.ListAnswerRules(ctx)
	if err != nil {
		return RulesView{}, fmt.Errorf("read saved answers: %w", err)
	}
	for _, r := range answers {
		v.SavedAnswers = append(v.SavedAnswers, savedAnswer(r, c))
	}
	for _, l := range settings.Levels {
		v.Settings.Levels = append(v.Settings.Levels, SeniorityLevel(l))
	}
	for _, m := range settings.WorkModes {
		v.Settings.WorkModes = append(v.Settings.WorkModes, WorkMode(m))
	}
	return v, nil
}

func summarize(c postings.FilterCounts) FilterSummary {
	b := c.ByCode
	return FilterSummary{
		Shown: c.Shown, FilteredOut: c.FilteredOut,
		ByCompany:      b[rules.CodeBlocked] + b[rules.CodeTierBig] + b[rules.CodeTierNonprofit] + b[rules.CodeTierSmall],
		ByTitle:        b[rules.CodeTitleExclude] + b[rules.CodeTitleInclude],
		BySeniority:    b[rules.CodeSeniority] + b[rules.CodeYears],
		ByWhere:        b[rules.CodeWhere],
		ByKeyword:      b[rules.CodeKeywordExclude] + b[rules.CodeKeywordInclude],
		ByAnswer:       b[rules.CodeAnswer],
		NoTitleMatch:   b[rules.CodeTitleInclude],
		NoKeywordMatch: b[rules.CodeKeywordInclude],
	}
}

// maxRuleLength bounds a rule's value: rules are words and places, not text.
const maxRuleLength = 100

// maxRulesPerKind bounds each rule list.
const maxRulesPerKind = 200

func checkRule(in RuleInput) (RuleKind, string, error) {
	ok := false
	for _, k := range rules.UserKinds {
		if RuleKind(k) == in.Kind {
			ok = true
		}
	}
	if in.Kind == RuleAnswer {
		return "", "", errors.New("answer rules are saved from the review queue, not added here")
	}
	if !ok {
		return "", "", fmt.Errorf("unknown rule kind %q", in.Kind)
	}
	value, err := cleanName(in.Value, maxRuleLength, "rule")
	return in.Kind, value, err
}

// cleanName trims a short user-typed value and refuses empty, overlong or
// control-character input.
func cleanName(s string, max int, what string) (string, error) {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return "", fmt.Errorf("enter a %s", what)
	}
	if utf8.RuneCountInString(s) > max {
		return "", fmt.Errorf("keep the %s under %d characters", what, max)
	}
	if strings.IndexFunc(s, unicode.IsControl) >= 0 || !utf8.ValidString(s) {
		return "", fmt.Errorf("the %s has characters that can't be used", what)
	}
	return s, nil
}

func validLevel(l SeniorityLevel) bool {
	for _, x := range rules.Levels {
		if SeniorityLevel(x) == l {
			return true
		}
	}
	return false
}

func isUniqueViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}

// filterReason puts why the rules hid a posting in plain words, or "" if
// they did not.
func filterReason(code, detail, company string) string {
	switch rules.Code(code) {
	case rules.CodeBlocked:
		return company + " is on your blocklist"
	case rules.CodeTierBig:
		return "Big companies are switched off"
	case rules.CodeTierNonprofit:
		return "Large nonprofits are switched off"
	case rules.CodeTierSmall:
		return "Mid-size and small companies are switched off"
	case rules.CodeTitleExclude:
		return fmt.Sprintf("The title contains %q", detail)
	case rules.CodeTitleInclude:
		return "The title has none of your title words"
	case rules.CodeSeniority:
		return "The title says " + levelWords[rules.Level(detail)]
	case rules.CodeYears:
		if detail == "1" {
			return "It asks for 1 year of experience, more than your maximum"
		}
		return "It asks for " + detail + " years of experience, more than your maximum"
	case rules.CodeWhere:
		return "No work mode and location you accept"
	case rules.CodeKeywordExclude:
		return fmt.Sprintf("It mentions %q", detail)
	case rules.CodeKeywordInclude:
		return "It mentions none of your keywords"
	case rules.CodeAnswer:
		// Detail is "<field>:<phrase>".
		field, phrase, _ := strings.Cut(detail, ":")
		return "You said " + answerSummary(FactField(field), phrase, AnswerRulesOut)
	}
	return ""
}

var levelWords = map[rules.Level]string{
	rules.LevelIntern: "intern", rules.LevelEntry: "entry level", rules.LevelMid: "mid level",
	rules.LevelSenior: "senior", rules.LevelLead: "lead or staff", rules.LevelDirector: "director or above",
}
