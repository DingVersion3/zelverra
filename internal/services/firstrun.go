package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/rules"
	"github.com/DingVersion3/zelverra/internal/sources"
)

// Phase 8 contract: first-run setup. A new user goes through five steps in
// order: rules, sources, AI, resume import, alerts. Every step but rules
// can be skipped and finished later in Settings. Each step's screen uses the
// services that already exist (RulesService, SourceService, LocalModelService
// and RouterService, the resume importer, AlertService); this service only
// remembers where the user is.
//
// An install that already has rules or sources when phase 8 first runs
// counts as set up, so existing users never see first-run setup. "Remove all
// my data" starts it again.
//
// The stub below keeps its state in memory; the real service saves it.

// FirstRunStep is one step of first-run setup.
type FirstRunStep string

const (
	FirstRunRules   FirstRunStep = "rules"
	FirstRunSources FirstRunStep = "sources"
	FirstRunAI      FirstRunStep = "ai"
	FirstRunResume  FirstRunStep = "resume"
	FirstRunAlerts  FirstRunStep = "alerts"
)

// firstRunSteps is the order the steps come in.
var firstRunSteps = []FirstRunStep{FirstRunRules, FirstRunSources, FirstRunAI, FirstRunResume, FirstRunAlerts}

// FirstRunView is where the user is in first-run setup.
type FirstRunView struct {
	// Done: setup is finished (or was never needed). The app opens on Home.
	Done bool `json:"done"`
	// Step is the step to show; the first step not yet finished or skipped.
	// Empty when Done.
	Step FirstRunStep `json:"step"`
	// Steps lists all five in order, for the progress indicator.
	Steps []FirstRunStep `json:"steps"`
	// Finished and Skipped list the steps the user completed or skipped.
	Finished []FirstRunStep `json:"finished"`
	Skipped  []FirstRunStep `json:"skipped"`
}

// Errors from FirstRunService.
var (
	ErrFirstRunStep     = errors.New("That isn't a first-run step.")
	ErrFirstRunNotRules = errors.New("Set up at least one rule before going on.")
	ErrRulesNotSkipped  = errors.New("The rules step can't be skipped.")
)

// firstRunKey is the settings key that holds the saved firstRunState.
const firstRunKey = "firstrun.state"

// firstRunState is what is saved: whether setup is done, and the steps
// finished and skipped, in the order the user did them.
type firstRunState struct {
	Done     bool           `json:"done"`
	Finished []FirstRunStep `json:"finished"`
	Skipped  []FirstRunStep `json:"skipped"`
}

// FirstRunService remembers the user's place in first-run setup.
type FirstRunService struct {
	q *store.Queries
	// mu keeps one read-change-save at a time. "Remove all my data" holds
	// it (FirstRunEraseHook) from before the data is deleted until after
	// the fresh state is saved.
	mu sync.Mutex
}

// NewFirstRunService returns the service, saving its state in conn.
func NewFirstRunService(conn *sql.DB) *FirstRunService {
	return &FirstRunService{q: store.New(conn)}
}

// FirstRunEraseHook takes part in "Remove all my data": it keeps first-run
// changes waiting while the data is removed, then saves a fresh start, so
// the next GetFirstRun begins at the rules step. Saving it explicitly
// (rather than leaving no state) means a rule or source added right after
// the erase can't make the fresh install count as an existing one.
func FirstRunEraseHook(s *FirstRunService) EraseHook {
	return EraseHook{
		Name: "first-run setup",
		Hold: func(context.Context) func() {
			s.mu.Lock()
			return s.mu.Unlock
		},
		// Runs while Hold has mu.
		Reset: func(ctx context.Context) error {
			return s.saveLocked(ctx, firstRunState{})
		},
	}
}

// GetFirstRun returns where the user is. The frontend calls it on start and
// shows first-run setup instead of Home while Done is false.
func (s *FirstRunService) GetFirstRun(ctx context.Context) (FirstRunView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.loadLocked(ctx)
	if err != nil {
		return FirstRunView{}, err
	}
	return st.view(), nil
}

// FinishStep marks a step finished and moves to the next. Finishing the
// rules step needs at least one saved rule (ErrFirstRunNotRules).
// Finishing the last step finishes setup.
func (s *FirstRunService) FinishStep(ctx context.Context, step FirstRunStep) (FirstRunView, error) {
	return s.mark(ctx, step, false)
}

// SkipStep skips a step, to be finished later in Settings. The rules step
// can't be skipped (ErrRulesNotSkipped).
func (s *FirstRunService) SkipStep(ctx context.Context, step FirstRunStep) (FirstRunView, error) {
	if step == FirstRunRules {
		return FirstRunView{}, ErrRulesNotSkipped
	}
	return s.mark(ctx, step, true)
}

// GoBack reopens a finished or skipped step so the user can change it.
func (s *FirstRunService) GoBack(ctx context.Context, step FirstRunStep) (FirstRunView, error) {
	if !slices.Contains(firstRunSteps, step) {
		return FirstRunView{}, ErrFirstRunStep
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.loadLocked(ctx)
	if err != nil {
		return FirstRunView{}, err
	}
	st.Done = false
	i := slices.Index(firstRunSteps, step)
	keep := func(l []FirstRunStep) []FirstRunStep {
		return slices.DeleteFunc(l, func(x FirstRunStep) bool { return slices.Index(firstRunSteps, x) >= i })
	}
	st.Finished, st.Skipped = keep(st.Finished), keep(st.Skipped)
	if err := s.saveLocked(ctx, st); err != nil {
		return FirstRunView{}, err
	}
	return st.view(), nil
}

func (s *FirstRunService) mark(ctx context.Context, step FirstRunStep, skip bool) (FirstRunView, error) {
	if !slices.Contains(firstRunSteps, step) {
		return FirstRunView{}, ErrFirstRunStep
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if step == FirstRunRules && !skip {
		ok, err := hasSetupRule(ctx, s.q)
		if err != nil {
			return FirstRunView{}, err
		}
		if !ok {
			return FirstRunView{}, ErrFirstRunNotRules
		}
	}
	st, err := s.loadLocked(ctx)
	if err != nil {
		return FirstRunView{}, err
	}
	st.Finished = slices.DeleteFunc(st.Finished, func(x FirstRunStep) bool { return x == step })
	st.Skipped = slices.DeleteFunc(st.Skipped, func(x FirstRunStep) bool { return x == step })
	if skip {
		st.Skipped = append(st.Skipped, step)
	} else {
		st.Finished = append(st.Finished, step)
	}
	if len(st.Finished)+len(st.Skipped) == len(firstRunSteps) {
		st.Done = true
	}
	if err := s.saveLocked(ctx, st); err != nil {
		return FirstRunView{}, err
	}
	return st.view(), nil
}

// loadLocked reads the saved state. With none saved (the first start of a
// version with first-run setup), an install that already has rules or
// sources counts as set up and a fresh one starts at the rules step; the
// answer is saved, so it is decided once.
func (s *FirstRunService) loadLocked(ctx context.Context) (firstRunState, error) {
	v, err := s.q.GetSetting(ctx, firstRunKey)
	if errors.Is(err, sql.ErrNoRows) {
		existing, err := hasEarlierSetup(ctx, s.q)
		if err != nil {
			return firstRunState{}, err
		}
		st := firstRunState{Done: existing}
		if err := s.saveLocked(ctx, st); err != nil {
			return firstRunState{}, err
		}
		return st, nil
	}
	if err != nil {
		return firstRunState{}, fmt.Errorf("read first-run setup: %w", err)
	}
	return parseFirstRunState(v)
}

// parseFirstRunState reads a saved firstRunState. It drops anything that
// isn't a step or is listed twice, and a skipped rules step (rules can't
// be skipped), so a damaged value can't finish setup early. A state not
// done with every step listed reopens the last step, so there is always a
// step to show.
func parseFirstRunState(v string) (firstRunState, error) {
	var st firstRunState
	if err := json.Unmarshal([]byte(v), &st); err != nil {
		return firstRunState{}, fmt.Errorf("read first-run setup: %w", err)
	}
	seen := map[FirstRunStep]bool{}
	clean := func(l []FirstRunStep, skipped bool) []FirstRunStep {
		out := []FirstRunStep{}
		for _, x := range l {
			if slices.Contains(firstRunSteps, x) && !seen[x] && !(skipped && x == FirstRunRules) {
				seen[x] = true
				out = append(out, x)
			}
		}
		return out
	}
	st.Finished = clean(st.Finished, false)
	st.Skipped = clean(st.Skipped, true)
	if !st.Done && len(st.Finished)+len(st.Skipped) == len(firstRunSteps) {
		last := firstRunSteps[len(firstRunSteps)-1]
		drop := func(x FirstRunStep) bool { return x == last }
		st.Finished, st.Skipped = slices.DeleteFunc(st.Finished, drop), slices.DeleteFunc(st.Skipped, drop)
	}
	return st, nil
}

func (s *FirstRunService) saveLocked(ctx context.Context, st firstRunState) error {
	if st.Finished == nil {
		st.Finished = []FirstRunStep{}
	}
	if st.Skipped == nil {
		st.Skipped = []FirstRunStep{}
	}
	b, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("save first-run setup: %w", err)
	}
	if err := s.q.UpsertSetting(ctx, store.UpsertSettingParams{Key: firstRunKey, Value: string(b)}); err != nil {
		return fmt.Errorf("save first-run setup: %w", err)
	}
	return nil
}

func (st firstRunState) view() FirstRunView {
	v := FirstRunView{Done: st.Done, Steps: slices.Clone(firstRunSteps),
		Finished: append([]FirstRunStep{}, st.Finished...), Skipped: append([]FirstRunStep{}, st.Skipped...)}
	if !st.Done {
		for _, x := range firstRunSteps {
			if !slices.Contains(st.Finished, x) && !slices.Contains(st.Skipped, x) {
				v.Step = x
				break
			}
		}
	}
	return v
}

// setupRuleKinds are the word and place rules that finish the rules step:
// the job's title and keywords, and where the user can work. Skills and
// saved review answers don't: neither says which jobs the user wants.
var setupRuleKinds = []rules.Kind{
	rules.KindTitleInclude, rules.KindTitleExclude,
	rules.KindKeywordInclude, rules.KindKeywordExclude,
	rules.KindLocation, rules.KindRemoteLocation,
}

// hasSetupRule reports whether the user has a rule that narrows which jobs
// they see, as the rules step asks for: a title or keyword rule, a
// location (onsite and hybrid, or remote), a choice of seniority levels or
// work modes that leaves some out, or a limit on years of experience.
// Ticking every level or every work mode accepts everything, as ticking
// none does, so it doesn't count.
func hasSetupRule(ctx context.Context, q *store.Queries) (bool, error) {
	rows, err := q.ListRules(ctx)
	if err != nil {
		return false, fmt.Errorf("read rules: %w", err)
	}
	for _, r := range rows {
		if slices.Contains(setupRuleKinds, rules.Kind(r.Kind)) {
			return true, nil
		}
	}
	set, err := rules.LoadSettings(ctx, q)
	if err != nil {
		return false, err
	}
	if set.MaxYearsRequired != nil {
		return true, nil
	}
	if narrows(set.Levels, rules.Levels) {
		return true, nil
	}
	return narrows(set.WorkModes, allWorkModes), nil
}

var allWorkModes = []sources.WorkMode{sources.WorkModeRemote, sources.WorkModeHybrid, sources.WorkModeOnsite}

// narrows reports whether ticked picks some, but not all, of every.
func narrows[T comparable](ticked, every []T) bool {
	n := 0
	for _, x := range every {
		if slices.Contains(ticked, x) {
			n++
		}
	}
	return n > 0 && n < len(every)
}

// hasEarlierSetup reports whether the install was set up before first-run
// setup existed: any rule, company choice or source, or any rule setting
// changed from accepting everything.
func hasEarlierSetup(ctx context.Context, q *store.Queries) (bool, error) {
	n, err := q.HasSetupData(ctx)
	if err != nil {
		return false, fmt.Errorf("read rules and sources: %w", err)
	}
	if n != 0 {
		return true, nil
	}
	if ok, err := hasSetupRule(ctx, q); err != nil || ok {
		return ok, err
	}
	c, err := rules.LoadCompanies(ctx, q)
	if err != nil {
		return false, err
	}
	return !c.BigOn || !c.NonprofitOn || !c.SmallOn, nil
}
