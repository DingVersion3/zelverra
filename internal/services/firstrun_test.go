package services

import (
	"context"
	"errors"
	"slices"
	"testing"
)

func newFirstRunEnv(t *testing.T) (*testEnv, *FirstRunService, *RulesService) {
	t.Helper()
	e := newEnv(t)
	return e, NewFirstRunService(e.conn), NewRulesService(e.conn, e.postings.store)
}

func TestFirstRunFreshInstall(t *testing.T) {
	ctx := context.Background()
	_, s, _ := newFirstRunEnv(t)
	v, err := s.GetFirstRun(ctx)
	if err != nil || v.Done || v.Step != FirstRunRules || len(v.Finished) != 0 || len(v.Skipped) != 0 {
		t.Fatalf("fresh = %+v, %v", v, err)
	}
	if v.Finished == nil || v.Skipped == nil {
		t.Errorf("lists are nil: %+v", v)
	}
}

func TestFirstRunSavedAcrossInstances(t *testing.T) {
	ctx := context.Background()
	e, s, rs := newFirstRunEnv(t)
	if _, err := s.GetFirstRun(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := rs.AddRule(ctx, RuleInput{Kind: RuleTitleInclude, Value: "Engineer"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinishStep(ctx, FirstRunRules); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SkipStep(ctx, FirstRunSources); err != nil {
		t.Fatal(err)
	}

	// A new instance (the next start) picks up where the user left off,
	// and doesn't count the rule it now finds as an earlier install.
	s2 := NewFirstRunService(e.conn)
	v, err := s2.GetFirstRun(ctx)
	if err != nil || v.Done || v.Step != FirstRunAI ||
		!slices.Equal(v.Finished, []FirstRunStep{FirstRunRules}) || !slices.Equal(v.Skipped, []FirstRunStep{FirstRunSources}) {
		t.Fatalf("after restart = %+v, %v", v, err)
	}
	for _, st := range []FirstRunStep{FirstRunAI, FirstRunResume, FirstRunAlerts} {
		if _, err := s2.FinishStep(ctx, st); err != nil {
			t.Fatal(err)
		}
	}
	if v, err := NewFirstRunService(e.conn).GetFirstRun(ctx); err != nil || !v.Done || v.Step != "" {
		t.Fatalf("done after restart = %+v, %v", v, err)
	}

	// Going back reopens setup, and that is saved too.
	if _, err := s2.GoBack(ctx, FirstRunResume); err != nil {
		t.Fatal(err)
	}
	if v, err := NewFirstRunService(e.conn).GetFirstRun(ctx); err != nil || v.Done || v.Step != FirstRunResume {
		t.Fatalf("back after restart = %+v, %v", v, err)
	}
}

func TestFirstRunExistingInstall(t *testing.T) {
	ctx := context.Background()
	cases := map[string]func(t *testing.T, e *testEnv, rs *RulesService){
		"title rule": func(t *testing.T, e *testEnv, rs *RulesService) {
			if _, err := rs.AddRule(ctx, RuleInput{Kind: RuleTitleExclude, Value: "Senior"}); err != nil {
				t.Fatal(err)
			}
		},
		"skill only": func(t *testing.T, e *testEnv, rs *RulesService) {
			if _, err := rs.AddRule(ctx, RuleInput{Kind: RuleSkill, Value: "Go"}); err != nil {
				t.Fatal(err)
			}
		},
		"source turned off": func(t *testing.T, e *testEnv, rs *RulesService) {
			src := e.addBoard(t)
			if _, err := e.sources.SetSourceEnabled(ctx, src.ID, false); err != nil {
				t.Fatal(err)
			}
		},
		"work mode": func(t *testing.T, e *testEnv, rs *RulesService) {
			if _, err := rs.SetRuleSettings(ctx, RuleSettings{WorkModes: []WorkMode{WorkModeRemote}}); err != nil {
				t.Fatal(err)
			}
		},
		"blocked company": func(t *testing.T, e *testEnv, rs *RulesService) {
			if _, err := NewCompanyService(e.conn, e.postings.store).AddCompany(ctx, CompanyInput{Name: "Bolt Grocers", List: CompanyListBlocked}); err != nil {
				t.Fatal(err)
			}
		},
		"tier switch": func(t *testing.T, e *testEnv, rs *RulesService) {
			if _, err := NewCompanyService(e.conn, e.postings.store).SetCompanySwitches(ctx, CompanySwitches{BigCompaniesOn: false, NonprofitsOn: true, MidsizeSmallOn: true}); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			e, _, rs := newFirstRunEnv(t)
			setup(t, e, rs)
			// The first service to load finds no saved state.
			v, err := NewFirstRunService(e.conn).GetFirstRun(ctx)
			if err != nil || !v.Done || v.Step != "" {
				t.Fatalf("existing install = %+v, %v", v, err)
			}
		})
	}
}

func TestFirstRunRulesCheck(t *testing.T) {
	ctx := context.Background()
	years := 3
	counts := map[string]func(t *testing.T, e *testEnv, rs *RulesService) error{
		"title include": func(t *testing.T, e *testEnv, rs *RulesService) error {
			return addRule(rs, RuleTitleInclude, "Engineer")
		},
		"title exclude":   func(t *testing.T, e *testEnv, rs *RulesService) error { return addRule(rs, RuleTitleExclude, "Senior") },
		"keyword include": func(t *testing.T, e *testEnv, rs *RulesService) error { return addRule(rs, RuleKeywordInclude, "Go") },
		"keyword exclude": func(t *testing.T, e *testEnv, rs *RulesService) error {
			return addRule(rs, RuleKeywordExclude, "clearance")
		},
		"location": func(t *testing.T, e *testEnv, rs *RulesService) error {
			return addRule(rs, RuleLocation, "Springfield, IL")
		},
		"remote location": func(t *testing.T, e *testEnv, rs *RulesService) error {
			return addRule(rs, RuleRemoteLocation, "United States")
		},
		"seniority level": func(t *testing.T, e *testEnv, rs *RulesService) error {
			return setRuleSettings(rs, RuleSettings{Levels: []SeniorityLevel{LevelEntry, LevelMid}})
		},
		"work mode": func(t *testing.T, e *testEnv, rs *RulesService) error {
			return setRuleSettings(rs, RuleSettings{WorkModes: []WorkMode{WorkModeHybrid, WorkModeOnsite}})
		},
		"years limit": func(t *testing.T, e *testEnv, rs *RulesService) error {
			return setRuleSettings(rs, RuleSettings{MaxYearsRequired: &years})
		},
	}
	for name, setup := range counts {
		t.Run(name, func(t *testing.T) {
			e, s, rs := newFirstRunEnv(t)
			if _, err := s.GetFirstRun(ctx); err != nil {
				t.Fatal(err)
			}
			if err := setup(t, e, rs); err != nil {
				t.Fatal(err)
			}
			if v, err := s.FinishStep(ctx, FirstRunRules); err != nil || v.Step != FirstRunSources {
				t.Fatalf("finish rules = %+v, %v", v, err)
			}
		})
	}

	allLevels := []SeniorityLevel{LevelIntern, LevelEntry, LevelMid, LevelSenior, LevelLead, LevelDirector}
	doesNot := map[string]func(t *testing.T, e *testEnv, rs *RulesService) error{
		"nothing":    func(t *testing.T, e *testEnv, rs *RulesService) error { return nil },
		"skill only": func(t *testing.T, e *testEnv, rs *RulesService) error { return addRule(rs, RuleSkill, "Go") },
		"every level": func(t *testing.T, e *testEnv, rs *RulesService) error {
			return setRuleSettings(rs, RuleSettings{Levels: allLevels})
		},
		"every work mode": func(t *testing.T, e *testEnv, rs *RulesService) error {
			return setRuleSettings(rs, RuleSettings{WorkModes: []WorkMode{WorkModeRemote, WorkModeHybrid, WorkModeOnsite}})
		},
		"a source": func(t *testing.T, e *testEnv, rs *RulesService) error { e.addBoard(t); return nil },
		"rule removed": func(t *testing.T, e *testEnv, rs *RulesService) error {
			v, err := rs.AddRule(ctx, RuleInput{Kind: RuleTitleInclude, Value: "Engineer"})
			if err != nil {
				return err
			}
			_, err = rs.DeleteRule(ctx, v.Rules[0].ID)
			return err
		},
	}
	for name, setup := range doesNot {
		t.Run("not "+name, func(t *testing.T) {
			e, s, rs := newFirstRunEnv(t)
			if _, err := s.GetFirstRun(ctx); err != nil {
				t.Fatal(err)
			}
			if err := setup(t, e, rs); err != nil {
				t.Fatal(err)
			}
			if _, err := s.FinishStep(ctx, FirstRunRules); !errors.Is(err, ErrFirstRunNotRules) {
				t.Fatalf("finish rules = %v", err)
			}
			if v, err := s.GetFirstRun(ctx); err != nil || v.Step != FirstRunRules || len(v.Finished) != 0 {
				t.Fatalf("after refusal = %+v, %v", v, err)
			}
		})
	}
}

func TestFirstRunDamagedState(t *testing.T) {
	ctx := context.Background()
	e, s, _ := newFirstRunEnv(t)
	if _, err := e.conn.Exec(`INSERT INTO settings (key, value) VALUES (?, ?)`, firstRunKey,
		`{"done":false,"finished":["rules","bogus","rules"],"skipped":["rules","ai"]}`); err != nil {
		t.Fatal(err)
	}
	v, err := s.GetFirstRun(ctx)
	if err != nil || !slices.Equal(v.Finished, []FirstRunStep{FirstRunRules}) || !slices.Equal(v.Skipped, []FirstRunStep{FirstRunAI}) || v.Step != FirstRunSources {
		t.Fatalf("damaged = %+v, %v", v, err)
	}
	if _, err := e.conn.Exec(`UPDATE settings SET value = 'not json' WHERE key = ?`, firstRunKey); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetFirstRun(ctx); err == nil {
		t.Error("unreadable state read without an error")
	}
}

func TestFirstRunRemoveAllData(t *testing.T) {
	ctx := context.Background()
	e := newEraseEnv(t)
	fr := NewFirstRunService(e.conn)
	e.settings.hooks = append(e.settings.hooks, FirstRunEraseHook(fr))
	rs := NewRulesService(e.conn, e.postings.store)

	// An existing install with a rule and a source: setup is done.
	e.addBoard(t)
	if err := addRule(rs, RuleTitleInclude, "Engineer"); err != nil {
		t.Fatal(err)
	}
	if v, err := fr.GetFirstRun(ctx); err != nil || !v.Done {
		t.Fatalf("before = %+v, %v", v, err)
	}

	if err := e.settings.RemoveAllData(ctx); err != nil {
		t.Fatal(err)
	}
	// A rule added right after the erase (before the app next reads first
	// run) must not make the erased install count as an existing one.
	if err := addRule(rs, RuleTitleInclude, "Engineer"); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*FirstRunService{fr, NewFirstRunService(e.conn)} {
		v, err := s.GetFirstRun(ctx)
		if err != nil || v.Done || v.Step != FirstRunRules || len(v.Finished)+len(v.Skipped) != 0 {
			t.Fatalf("after erase = %+v, %v", v, err)
		}
	}
}

func addRule(rs *RulesService, kind RuleKind, value string) error {
	_, err := rs.AddRule(context.Background(), RuleInput{Kind: kind, Value: value})
	return err
}

func setRuleSettings(rs *RulesService, set RuleSettings) error {
	_, err := rs.SetRuleSettings(context.Background(), set)
	return err
}
