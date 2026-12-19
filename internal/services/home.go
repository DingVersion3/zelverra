package services

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/DingVersion3/zelverra/internal/ai"
	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/dbtime"
)

// HomeSlotState is how the AI slot Home names is doing.
type HomeSlotState string

const (
	HomeSlotNone    HomeSlotState = "none"    // no slot is set up
	HomeSlotActive  HomeSlotState = "active"  // this slot is reading postings
	HomeSlotCooling HomeSlotState = "cooling" // every slot is cooling down; this one is back first
	HomeSlotDown    HomeSlotState = "down"    // no slot can read postings (keys refused, checks failed)
)

// HomeSlot is the AI slot Home names: the one reading postings now, or the
// one back first when all are cooling down.
type HomeSlot struct {
	State HomeSlotState `json:"state"`
	// SlotID and Model are empty when State is none.
	SlotID int64  `json:"slotId"`
	Model  string `json:"model"`
	// CoolingUntil is when the slot is back, RFC 3339; empty unless
	// State is cooling.
	CoolingUntil string `json:"coolingUntil"`
}

// HomeView is everything on the Home screen. Failing sources come from
// SourceService.FailingSources, as for the shared failure banner.
type HomeView struct {
	// FirstRun is true until a source has been checked once: show the
	// prompt to set up rules and sources instead of the counts.
	FirstRun bool `json:"firstRun"`
	// NewMatches is how many postings passed the rules with no question
	// waiting since the previous visit (see MarkHomeVisited).
	NewMatches int `json:"newMatches"`
	// LastVisit is the previous visit, RFC 3339; empty on the first.
	LastVisit string `json:"lastVisit"`
	// QuestionsWaiting is how many review queue questions wait.
	QuestionsWaiting int `json:"questionsWaiting"`
	// Matches is every open posting that passed the rules; Tracked counts
	// the tracker by status, in TrackerStatuses order.
	Matches int            `json:"matches"`
	Tracked []TrackerCount `json:"tracked"`
	Slot    HomeSlot       `json:"slot"`
}

// HomeService serves the Home screen.
type HomeService struct {
	q *store.Queries
	// questions counts the review queue's waiting questions.
	questions func(context.Context) (int, error)
	// now is the AI router's clock, so cooldowns read as the router reads
	// them.
	now func() time.Time
}

// lastVisitKey holds the previous Home visit, RFC 3339.
const lastVisitKey = "home.last_visit"

// NewHomeService returns the service. questions counts the review queue
// (ReviewService.CountQuestions); now is the AI router's clock.
func NewHomeService(conn *sql.DB, questions func(context.Context) (int, error), now func() time.Time) *HomeService {
	return &HomeService{q: store.New(conn), questions: questions, now: now}
}

// GetHome returns the Home screen's counts.
func (s *HomeService) GetHome(ctx context.Context) (HomeView, error) {
	var v HomeView
	checked, err := s.q.HasSourceRun(ctx)
	if err != nil {
		return HomeView{}, fmt.Errorf("read whether a source was checked: %w", err)
	}
	v.FirstRun = !checked

	since := ""
	visit, err := s.lastVisit(ctx)
	if err != nil {
		return HomeView{}, err
	}
	if !visit.IsZero() {
		v.LastVisit = visit.Format(time.RFC3339)
		since = dbtime.Format(visit)
	}
	n, err := s.q.CountNewMatches(ctx, since)
	if err != nil {
		return HomeView{}, fmt.Errorf("count new matches: %w", err)
	}
	v.NewMatches = int(n)
	if n, err = s.q.CountMatches(ctx); err != nil {
		return HomeView{}, fmt.Errorf("count matches: %w", err)
	}
	v.Matches = int(n)

	if s.questions != nil {
		if v.QuestionsWaiting, err = s.questions(ctx); err != nil {
			return HomeView{}, fmt.Errorf("count questions waiting: %w", err)
		}
	}

	rows, err := s.q.CountTrackedByStatus(ctx)
	if err != nil {
		return HomeView{}, fmt.Errorf("count tracked jobs: %w", err)
	}
	by := map[PostingStatus]int{}
	for _, r := range rows {
		by[PostingStatus(r.Status)] = int(r.N)
	}
	v.Tracked = make([]TrackerCount, 0, len(TrackerStatuses))
	for _, st := range TrackerStatuses {
		v.Tracked = append(v.Tracked, TrackerCount{Status: st, Count: by[st]})
	}

	if v.Slot, err = s.slot(ctx); err != nil {
		return HomeView{}, err
	}
	return v, nil
}

// lastVisit reads the saved visit; zero when none is saved or it does not
// read as a time.
func (s *HomeService) lastVisit(ctx context.Context) (time.Time, error) {
	raw, err := s.q.GetSetting(ctx, lastVisitKey)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("read the last Home visit: %w", err)
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, nil
	}
	return t.UTC(), nil
}

// slot names the AI slot Home shows, using the router's own reading of
// each slot's state: the first, by rank, that can read postings now; or,
// when every usable slot is cooling down, the one back first.
func (s *HomeService) slot(ctx context.Context) (HomeSlot, error) {
	slots, err := s.q.ListSlots(ctx)
	if err != nil {
		return HomeSlot{}, fmt.Errorf("list AI slots: %w", err)
	}
	if len(slots) == 0 {
		return HomeSlot{State: HomeSlotNone}, nil
	}
	now := s.now()
	var (
		cooling store.ProviderSlot
		back    time.Time
	)
	for _, sl := range slots {
		switch ai.StateOf(sl, now) {
		case ai.StateAvailable:
			return HomeSlot{State: HomeSlotActive, SlotID: sl.ID, Model: sl.Model}, nil
		case ai.StateCoolingDown:
			if until, _ := ai.CoolingUntil(sl, now); back.IsZero() || until.Before(back) {
				cooling, back = sl, until
			}
		}
	}
	if !back.IsZero() {
		return HomeSlot{State: HomeSlotCooling, SlotID: cooling.ID, Model: cooling.Model, CoolingUntil: back.UTC().Format(time.RFC3339)}, nil
	}
	// Nothing can read postings: name the first slot, the one to fix.
	return HomeSlot{State: HomeSlotDown, SlotID: slots[0].ID, Model: slots[0].Model}, nil
}

// MarkHomeVisited records a visit: the next GetHome counts new matches
// from now. Call it when the user leaves Home, so the counts they saw stay
// put while they look.
func (s *HomeService) MarkHomeVisited(ctx context.Context) error {
	now := s.now().UTC().Truncate(time.Millisecond)
	if err := s.q.UpsertSetting(ctx, store.UpsertSettingParams{Key: lastVisitKey, Value: now.Format(time.RFC3339Nano)}); err != nil {
		return fmt.Errorf("save the Home visit: %w", err)
	}
	return nil
}
