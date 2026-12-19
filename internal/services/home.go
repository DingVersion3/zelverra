package services

import "context"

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
//
// Contract stub: it serves made-up counts until Home is built on the
// database.
type HomeService struct{}

func NewHomeService() *HomeService { return &HomeService{} }

// GetHome returns the Home screen's counts.
func (s *HomeService) GetHome(ctx context.Context) (HomeView, error) {
	tracked := make([]TrackerCount, 0, len(TrackerStatuses))
	for i, st := range TrackerStatuses {
		tracked = append(tracked, TrackerCount{Status: st, Count: []int{3, 1, 4, 1, 2, 0, 1}[i]})
	}
	return HomeView{
		NewMatches: 5, LastVisit: "2026-12-17T18:00:00Z", QuestionsWaiting: 3, Matches: 42, Tracked: tracked,
		Slot: HomeSlot{State: HomeSlotActive, SlotID: 1, Model: "qwen3:8b"},
	}, nil
}

// MarkHomeVisited records a visit: the next GetHome counts new matches
// from now. Call it when the user leaves Home, so the counts they saw stay
// put while they look.
func (s *HomeService) MarkHomeVisited(ctx context.Context) error { return nil }
