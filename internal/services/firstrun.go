package services

import (
	"context"
	"errors"
	"slices"
	"sync"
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

// FirstRunService remembers the user's place in first-run setup.
type FirstRunService struct {
	mu       sync.Mutex
	done     bool
	finished []FirstRunStep
	skipped  []FirstRunStep
}

// NewFirstRunService returns the service.
func NewFirstRunService() *FirstRunService { return &FirstRunService{} }

// GetFirstRun returns where the user is. The frontend calls it on start and
// shows first-run setup instead of Home while Done is false.
func (s *FirstRunService) GetFirstRun(ctx context.Context) (FirstRunView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.viewLocked(), nil
}

// FinishStep marks a step finished and moves to the next. Finishing the
// rules step needs at least one saved rule (ErrFirstRunNotRules).
// Finishing the last step finishes setup.
func (s *FirstRunService) FinishStep(ctx context.Context, step FirstRunStep) (FirstRunView, error) {
	return s.mark(step, false)
}

// SkipStep skips a step, to be finished later in Settings. The rules step
// can't be skipped (ErrRulesNotSkipped).
func (s *FirstRunService) SkipStep(ctx context.Context, step FirstRunStep) (FirstRunView, error) {
	if step == FirstRunRules {
		return FirstRunView{}, ErrRulesNotSkipped
	}
	return s.mark(step, true)
}

// GoBack reopens a finished or skipped step so the user can change it.
func (s *FirstRunService) GoBack(ctx context.Context, step FirstRunStep) (FirstRunView, error) {
	if !slices.Contains(firstRunSteps, step) {
		return FirstRunView{}, ErrFirstRunStep
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.done = false
	i := slices.Index(firstRunSteps, step)
	keep := func(l []FirstRunStep) []FirstRunStep {
		return slices.DeleteFunc(l, func(x FirstRunStep) bool { return slices.Index(firstRunSteps, x) >= i })
	}
	s.finished, s.skipped = keep(s.finished), keep(s.skipped)
	return s.viewLocked(), nil
}

func (s *FirstRunService) mark(step FirstRunStep, skip bool) (FirstRunView, error) {
	if !slices.Contains(firstRunSteps, step) {
		return FirstRunView{}, ErrFirstRunStep
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.finished = slices.DeleteFunc(s.finished, func(x FirstRunStep) bool { return x == step })
	s.skipped = slices.DeleteFunc(s.skipped, func(x FirstRunStep) bool { return x == step })
	if skip {
		s.skipped = append(s.skipped, step)
	} else {
		s.finished = append(s.finished, step)
	}
	if len(s.finished)+len(s.skipped) == len(firstRunSteps) {
		s.done = true
	}
	return s.viewLocked(), nil
}

func (s *FirstRunService) viewLocked() FirstRunView {
	v := FirstRunView{Done: s.done, Steps: slices.Clone(firstRunSteps),
		Finished: append([]FirstRunStep{}, s.finished...), Skipped: append([]FirstRunStep{}, s.skipped...)}
	if !s.done {
		for _, st := range firstRunSteps {
			if !slices.Contains(s.finished, st) && !slices.Contains(s.skipped, st) {
				v.Step = st
				break
			}
		}
	}
	return v
}
