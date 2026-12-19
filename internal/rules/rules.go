// Package rules decides which postings pass the user's filters. The rules
// make every decision; the AI (from phase 3) only reads postings.
//
// Evaluate is pure: it takes a posting and the user's rule set and returns
// a verdict, so it is cheap to run over every posting when a rule changes.
package rules

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/sources"
)

// Kind is what a rule row matches.
type Kind string

const (
	KindTitleInclude   Kind = "title_include"   // the title must contain one of these
	KindTitleExclude   Kind = "title_exclude"   // the title must contain none of these
	KindKeywordInclude Kind = "keyword_include" // title or text must contain one of these
	KindKeywordExclude Kind = "keyword_exclude" // title or text must contain none of these
	KindLocation       Kind = "location"        // where the user can work onsite or hybrid
	KindRemoteLocation Kind = "remote_location" // where a remote job may be based; none = anywhere
	KindSkill          Kind = "skill"           // the user's skills, compared with a posting's stack in phase 3
	KindAnswer         Kind = "answer"          // saved from a review queue answer (phase 5)
)

// UserKinds are the kinds the user adds on the Rules screen.
var UserKinds = []Kind{KindTitleInclude, KindTitleExclude, KindKeywordInclude, KindKeywordExclude, KindLocation, KindRemoteLocation, KindSkill}

// Level is a seniority level read from a title.
type Level string

const (
	LevelIntern   Level = "intern"
	LevelEntry    Level = "entry"    // entry-level, junior, graduate
	LevelMid      Level = "mid"      // mid-level, II
	LevelSenior   Level = "senior"   // senior, III
	LevelLead     Level = "lead"     // lead, staff, principal
	LevelDirector Level = "director" // director, head of, VP, chief (not plain "manager": Product Manager is a role)
)

// Levels lists every level, most junior first.
var Levels = []Level{LevelIntern, LevelEntry, LevelMid, LevelSenior, LevelLead, LevelDirector}

// Tier is a company's tier for a posting.
type Tier string

const (
	TierOne          Tier = "tier1"
	TierBig          Tier = "big"
	TierNonprofit    Tier = "nonprofit"
	TierMidsizeSmall Tier = "midsize_small"
	TierBlocked      Tier = "blocked"
)

// Code says why a posting was filtered out. Empty means it passed.
type Code string

const (
	CodeNone           Code = ""
	CodeBlocked        Code = "blocked"         // the company is on the blocklist
	CodeTierBig        Code = "tier_big"        // big companies are switched off
	CodeTierNonprofit  Code = "tier_nonprofit"  // large nonprofits are switched off
	CodeTierSmall      Code = "tier_small"      // mid-size and small companies are switched off
	CodeTitleExclude   Code = "title_exclude"   // the title has an excluded word (RuleID, Detail = the word)
	CodeTitleInclude   Code = "title_include"   // the title has none of the wanted words
	CodeSeniority      Code = "seniority"       // the title's level is not wanted (Detail = the level)
	CodeYears          Code = "years"           // it asks for more years than the user's maximum (Detail = the years)
	CodeWhere          Code = "where"           // no work mode and location the user accepts
	CodeKeywordExclude Code = "keyword_exclude" // the text has an excluded word (RuleID, Detail = the word)
	CodeKeywordInclude Code = "keyword_include" // the text has none of the wanted words
	// CodeAnswer: the user answered that a phrase the posting uses rules
	// it out (RuleID = the answer rule, Detail = "<field>:<phrase as the
	// posting quotes it>").
	CodeAnswer Code = "answer"
)

// Rule is one stored rule.
type Rule struct {
	ID    int64
	Kind  Kind
	Value string
	// Field and Answer are set on answer rules only: the fact the phrase
	// in Value is about, and the user's answer.
	Field  string
	Answer Answer
}

// Settings are the rules that are choices rather than lists of words.
type Settings struct {
	Levels           []Level            // accepted levels; empty accepts every level
	MaxYearsRequired *int               // the most years of experience a posting may ask for; nil accepts any
	WorkModes        []sources.WorkMode // accepted work modes; empty accepts every mode
}

// Companies are the user's company choices.
type Companies struct {
	Tier1                       map[string]bool // normalized names
	Blocked                     map[string]bool // normalized names
	BigOn, NonprofitOn, SmallOn bool
}

// Set is everything Evaluate needs.
type Set struct {
	Rules     []Rule
	Settings  Settings
	Companies Companies
}

// Posting is what the rules read from a posting.
type Posting struct {
	Company     string
	Title       string
	Description string
	Locations   []string
	WorkModes   []sources.WorkMode
	// YearsRequired is the fewest years of experience AI extraction read
	// from the posting; nil until it has read it, or when the posting names
	// none. Unknown years always pass.
	YearsRequired *float64
	// What AI extraction read, used only where the source and title say
	// nothing: FactLevel when the title names no level, FactLocations and
	// FactWorkModes when the source gave no locations and no work modes.
	FactLevel     Level
	FactLocations []string
	FactWorkModes []sources.WorkMode
	// Ambiguities are the phrases extraction found unclear. One with a
	// rules_out answer filters the posting out; one with no answer (and
	// not skipped) makes a passing posting wait for the user's call.
	Ambiguities []Ambiguity
}

// Verdict is what the rules decided about one posting.
type Verdict struct {
	Tier   Tier
	Code   Code   // CodeNone when the posting passed
	RuleID int64  // the rule that filtered it out, if one did
	Detail string // the word or level that decided it
	// NeedsCall is true when the posting passed but uses a phrase the
	// user has not answered yet.
	NeedsCall bool
}

// Pass reports whether the posting passed every rule.
func (v Verdict) Pass() bool { return v.Code == CodeNone }

// TierOf returns a company's tier under c.
func TierOf(company string, c Companies) Tier {
	n := NormalizeCompany(company)
	switch {
	case c.Blocked[n]:
		return TierBlocked
	case c.Tier1[n]:
		return TierOne
	case IsBig(n):
		return TierBig
	case IsNonprofit(n):
		return TierNonprofit
	}
	return TierMidsizeSmall
}

// Evaluate checks p against s. Checks run cheapest and clearest first; the
// first one that fails decides the reason.
func Evaluate(p Posting, s Set) Verdict {
	v := Verdict{Tier: TierOf(p.Company, s.Companies)}
	fail := func(c Code, id int64, detail string) Verdict {
		v.Code, v.RuleID, v.Detail = c, id, detail
		return v
	}
	switch {
	case v.Tier == TierBlocked:
		return fail(CodeBlocked, 0, "")
	case v.Tier == TierBig && !s.Companies.BigOn:
		return fail(CodeTierBig, 0, "")
	case v.Tier == TierNonprofit && !s.Companies.NonprofitOn:
		return fail(CodeTierNonprofit, 0, "")
	case v.Tier == TierMidsizeSmall && !s.Companies.SmallOn:
		return fail(CodeTierSmall, 0, "")
	}
	byKind := map[Kind][]Rule{}
	for _, r := range s.Rules {
		byKind[r.Kind] = append(byKind[r.Kind], r)
	}
	if r, word, ok := firstMatch(p.Title, byKind[KindTitleExclude]); ok {
		return fail(CodeTitleExclude, r.ID, word)
	}
	if inc := byKind[KindTitleInclude]; len(inc) > 0 {
		if _, _, ok := firstMatch(p.Title, inc); !ok {
			return fail(CodeTitleInclude, 0, "")
		}
	}
	if len(s.Settings.Levels) > 0 {
		lvl, known := LevelOf(p.Title)
		if !known && hasLevel(Levels, p.FactLevel) {
			lvl, known = p.FactLevel, true
		}
		if known && !hasLevel(s.Settings.Levels, lvl) {
			return fail(CodeSeniority, 0, string(lvl))
		}
	}
	if max, years := s.Settings.MaxYearsRequired, p.YearsRequired; max != nil && years != nil && *years > float64(*max) {
		return fail(CodeYears, 0, strconv.FormatFloat(*years, 'f', -1, 64))
	}
	where := p
	if len(nonBlank(p.Locations)) == 0 && len(p.WorkModes) == 0 {
		where.Locations, where.WorkModes = p.FactLocations, p.FactWorkModes
	}
	if !Fits(where, s.Settings.WorkModes, values(byKind[KindLocation]), values(byKind[KindRemoteLocation])) {
		return fail(CodeWhere, 0, "")
	}
	// Keywords are checked in the title and the text separately, so the
	// (possibly large) text is never copied.
	if r, word, ok := firstMatch2(p.Title, p.Description, byKind[KindKeywordExclude]); ok {
		return fail(CodeKeywordExclude, r.ID, word)
	}
	if inc := byKind[KindKeywordInclude]; len(inc) > 0 {
		if _, _, ok := firstMatch2(p.Title, p.Description, inc); !ok {
			return fail(CodeKeywordInclude, 0, "")
		}
	}
	if len(p.Ambiguities) > 0 {
		answers := answerIndex(byKind[KindAnswer])
		if r, a, ok := firstRuledOut(p.Ambiguities, answers); ok {
			return fail(CodeAnswer, r.ID, a.Field+":"+strings.TrimSpace(a.Phrase))
		}
		v.NeedsCall = len(openAmbiguities(p.Ambiguities, answers)) > 0
	}
	return v
}

// firstMatch2 is firstMatch over two texts: the first rule found in either.
func firstMatch2(a, b string, rs []Rule) (Rule, string, bool) {
	for _, r := range rs {
		if ContainsWord(a, r.Value) || ContainsWord(b, r.Value) {
			return r, r.Value, true
		}
	}
	return Rule{}, "", false
}

// firstMatch returns the first rule whose value appears in text as a whole
// word or phrase.
func firstMatch(text string, rs []Rule) (Rule, string, bool) {
	for _, r := range rs {
		if ContainsWord(text, r.Value) {
			return r, r.Value, true
		}
	}
	return Rule{}, "", false
}

func values(rs []Rule) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = r.Value
	}
	return out
}

func hasLevel(ls []Level, l Level) bool {
	for _, x := range ls {
		if x == l {
			return true
		}
	}
	return false
}

// NormValue is how rule values are compared for duplicates.
func NormValue(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }

// Settings keys in the settings table.
const (
	keyLevels      = "rules.levels"
	keyMaxYears    = "rules.max_years_required"
	keyWorkModes   = "rules.work_modes"
	keyBigOn       = "companies.big_on"
	keyNonprofitOn = "companies.nonprofit_on"
	keySmallOn     = "companies.midsize_small_on"
)

// Load reads the user's whole rule set.
func Load(ctx context.Context, q *store.Queries) (Set, error) {
	var s Set
	rows, err := q.ListRules(ctx)
	if err != nil {
		return s, fmt.Errorf("read rules: %w", err)
	}
	for _, r := range rows {
		s.Rules = append(s.Rules, Rule{ID: r.ID, Kind: Kind(r.Kind), Value: r.Value, Field: r.Field, Answer: Answer(r.Answer)})
	}
	if s.Settings, err = LoadSettings(ctx, q); err != nil {
		return s, err
	}
	if s.Companies, err = LoadCompanies(ctx, q); err != nil {
		return s, err
	}
	return s, nil
}

// LoadSettings reads the rule settings, with defaults that accept everything.
func LoadSettings(ctx context.Context, q *store.Queries) (Settings, error) {
	var s Settings
	if err := getJSON(ctx, q, keyLevels, &s.Levels); err != nil {
		return s, err
	}
	if err := getJSON(ctx, q, keyWorkModes, &s.WorkModes); err != nil {
		return s, err
	}
	v, ok, err := getSetting(ctx, q, keyMaxYears)
	if err != nil {
		return s, err
	}
	if ok && v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return s, fmt.Errorf("read setting %s: %w", keyMaxYears, err)
		}
		s.MaxYearsRequired = &n
	}
	return s, nil
}

// SaveSettings stores the rule settings.
func SaveSettings(ctx context.Context, q *store.Queries, s Settings) error {
	if err := putJSON(ctx, q, keyLevels, s.Levels); err != nil {
		return err
	}
	if err := putJSON(ctx, q, keyWorkModes, s.WorkModes); err != nil {
		return err
	}
	years := ""
	if s.MaxYearsRequired != nil {
		years = strconv.Itoa(*s.MaxYearsRequired)
	}
	if err := q.UpsertSetting(ctx, store.UpsertSettingParams{Key: keyMaxYears, Value: years}); err != nil {
		return fmt.Errorf("save setting %s: %w", keyMaxYears, err)
	}
	return nil
}

// LoadCompanies reads the user's company choices. Every tier switch is on
// until the user turns it off.
func LoadCompanies(ctx context.Context, q *store.Queries) (Companies, error) {
	c := Companies{Tier1: map[string]bool{}, Blocked: map[string]bool{}, BigOn: true, NonprofitOn: true, SmallOn: true}
	rows, err := q.ListCompanies(ctx)
	if err != nil {
		return c, fmt.Errorf("read companies: %w", err)
	}
	for _, r := range rows {
		if r.List == string(TierBlocked) {
			c.Blocked[r.NormName] = true
		} else {
			c.Tier1[r.NormName] = true
		}
	}
	for key, dst := range map[string]*bool{keyBigOn: &c.BigOn, keyNonprofitOn: &c.NonprofitOn, keySmallOn: &c.SmallOn} {
		v, ok, err := getSetting(ctx, q, key)
		if err != nil {
			return c, err
		}
		if ok {
			*dst = v == "true"
		}
	}
	return c, nil
}

// SaveSwitches stores the tier switches.
func SaveSwitches(ctx context.Context, q *store.Queries, bigOn, nonprofitOn, smallOn bool) error {
	for key, on := range map[string]bool{keyBigOn: bigOn, keyNonprofitOn: nonprofitOn, keySmallOn: smallOn} {
		if err := q.UpsertSetting(ctx, store.UpsertSettingParams{Key: key, Value: strconv.FormatBool(on)}); err != nil {
			return fmt.Errorf("save setting %s: %w", key, err)
		}
	}
	return nil
}

func getSetting(ctx context.Context, q *store.Queries, key string) (string, bool, error) {
	v, err := q.GetSetting(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read setting %s: %w", key, err)
	}
	return v, true, nil
}

func getJSON(ctx context.Context, q *store.Queries, key string, dst any) error {
	v, ok, err := getSetting(ctx, q, key)
	if err != nil || !ok || v == "" {
		return err
	}
	if err := json.Unmarshal([]byte(v), dst); err != nil {
		return fmt.Errorf("read setting %s: %w", key, err)
	}
	return nil
}

func putJSON(ctx context.Context, q *store.Queries, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("save setting %s: %w", key, err)
	}
	if err := q.UpsertSetting(ctx, store.UpsertSettingParams{Key: key, Value: string(b)}); err != nil {
		return fmt.Errorf("save setting %s: %w", key, err)
	}
	return nil
}
