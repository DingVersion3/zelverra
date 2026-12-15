package services

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/DingVersion3/zelverra/internal/ai"
	"github.com/DingVersion3/zelverra/internal/secrets"
)

// Router events.
const (
	// EventSlotChanged fires when a slot starts or ends a cooldown, its key
	// is refused, or a check-set run starts or finishes.
	EventSlotChanged = "router:slot"
	// EventFactsReady fires after extraction stores facts for postings.
	EventFactsReady = "postings:facts"
)

// SlotChangedEvent carries the slot as it is now.
type SlotChangedEvent struct {
	Slot Slot `json:"slot"`
}

// FactsReadyEvent says how many postings got facts.
type FactsReadyEvent struct {
	Count int `json:"count"`
}

// SlotAdapter is a provider API shape: "openai" (OpenAI-compatible, which
// covers most providers and home-hosted models) or "anthropic".
type SlotAdapter string

const (
	SlotAdapterOpenAI    SlotAdapter = SlotAdapter(ai.AdapterOpenAI)
	SlotAdapterAnthropic SlotAdapter = SlotAdapter(ai.AdapterAnthropic)
)

// CheckState is where a slot stands with the built-in check set, a set of
// labelled sample postings shipped with the app. Only slots that passed it
// are used.
type CheckState string

const (
	CheckUntested CheckState = "untested"
	CheckRunning  CheckState = "running"
	CheckPassed   CheckState = "passed"
	CheckFailed   CheckState = "failed"
)

// SlotStatus says whether the router can use a slot now. The backend works
// it out; the screen only shows it.
type SlotStatus string

const (
	// SlotAvailable: passed the check set and ready.
	SlotAvailable SlotStatus = "available"
	// SlotCoolingDown: hit a limit or failed; tried again at CooldownUntil.
	SlotCoolingDown SlotStatus = "cooling_down"
	// SlotKeyRefused: the provider refused the key. Out of rotation until
	// the user edits the slot.
	SlotKeyRefused SlotStatus = "key_refused"
	// SlotNotChecked: the check set has not passed (untested, running or
	// failed), so the slot is out of rotation.
	SlotNotChecked SlotStatus = "not_checked"
)

// Slot is one provider and model in the router's ranked list.
type Slot struct {
	ID      int64       `json:"id"`
	Rank    int         `json:"rank"` // 1 is tried first
	Adapter SlotAdapter `json:"adapter"`
	BaseURL string      `json:"baseUrl"` // empty for Anthropic
	Model   string      `json:"model"`
	// Local: the model runs on this computer or the user's own network.
	Local bool `json:"local"`
	// HasKey: an API key is saved. The key itself is never returned.
	HasKey bool       `json:"hasKey"`
	Check  SlotCheck  `json:"check"`
	Status SlotStatus `json:"status"`
	// CooldownUntil is when a cooling-down slot is tried again (RFC 3339);
	// empty otherwise.
	CooldownUntil string `json:"cooldownUntil"`
	// LastError is the slot's latest failure in plain words; empty once it
	// works again.
	LastError string `json:"lastError"`
}

// SlotCheck is a slot's result on the check set.
type SlotCheck struct {
	State CheckState `json:"state"`
	// Score is the share of check-set facts the model got right, 0 to 1;
	// null until a run finishes.
	Score     *float64 `json:"score"`
	CheckedAt string   `json:"checkedAt"`
}

// RouterView is the AI providers and router screen.
type RouterView struct {
	Slots []Slot `json:"slots"`
	// ActiveSlotID is the slot the router would use now; null when none
	// can be used.
	ActiveSlotID *int64 `json:"activeSlotId"`
	// Waiting counts postings waiting for an AI model to read them.
	Waiting int `json:"waiting"`
	// CheckSetSize is how many sample postings the check set has, and
	// PassMark the score a slot needs to pass it.
	CheckSetSize int     `json:"checkSetSize"`
	PassMark     float64 `json:"passMark"`
}

// SlotInput adds or edits a slot. BaseURL is needed for OpenAI-compatible
// slots (https, or http to localhost only) and ignored for Anthropic. An
// empty APIKey on an edit keeps the saved key; Anthropic needs one.
type SlotInput struct {
	Adapter SlotAdapter `json:"adapter"`
	BaseURL string      `json:"baseUrl"`
	Model   string      `json:"model"`
	APIKey  string      `json:"apiKey"`
}

// RouterService manages the AI router's slots.
type RouterService struct {
	db      *sql.DB
	secrets secrets.Store
	emit    Emitter

	// Stub state until the router lands in phase 3.
	mu    sync.Mutex
	stubs []Slot
	next  int64
}

// NewRouterService returns the service.
func NewRouterService(db *sql.DB, sec secrets.Store, emit Emitter) *RouterService {
	lo, hi := 0.91, 0.62
	return &RouterService{db: db, secrets: sec, emit: emit, next: 4, stubs: []Slot{
		{ID: 1, Rank: 1, Adapter: SlotAdapterOpenAI, BaseURL: "http://localhost:11434/v1", Model: "qwen3:4b", Local: true,
			Check: SlotCheck{State: CheckPassed, Score: &lo, CheckedAt: "2026-12-15T09:00:00Z"}, Status: SlotAvailable},
		{ID: 2, Rank: 2, Adapter: SlotAdapterAnthropic, Model: "claude-haiku-5-5", HasKey: true,
			Check: SlotCheck{State: CheckPassed, Score: &lo, CheckedAt: "2026-12-15T09:05:00Z"}, Status: SlotCoolingDown,
			CooldownUntil: "2026-12-15T23:00:00Z", LastError: "Limit reached: the provider asked to wait before trying again."},
		{ID: 3, Rank: 3, Adapter: SlotAdapterOpenAI, BaseURL: "https://openrouter.ai/api/v1", Model: "example/free-model", HasKey: true,
			Check: SlotCheck{State: CheckFailed, Score: &hi, CheckedAt: "2026-12-15T09:10:00Z"}, Status: SlotNotChecked},
	}}
}

// GetRouter returns the ranked slots and the router's state.
func (s *RouterService) GetRouter(ctx context.Context) (RouterView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.viewLocked(), nil
}

func (s *RouterService) viewLocked() RouterView {
	v := RouterView{Slots: append([]Slot{}, s.stubs...), Waiting: 12, CheckSetSize: 16, PassMark: 0.8}
	for _, sl := range v.Slots {
		if sl.Status == SlotAvailable {
			id := sl.ID
			v.ActiveSlotID = &id
			break
		}
	}
	return v
}

// AddSlot adds a slot at the bottom of the list, saves its key in the
// credential store and starts a check-set run.
func (s *RouterService) AddSlot(ctx context.Context, in SlotInput) (Slot, error) {
	sl, err := checkSlotInput(in, true)
	if err != nil {
		return Slot{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sl.ID, sl.Rank = s.next, len(s.stubs)+1
	s.next++
	sl.Check.State, sl.Status = CheckRunning, SlotNotChecked
	s.stubs = append(s.stubs, sl)
	return sl, nil
}

// UpdateSlot edits a slot. An empty APIKey keeps the saved key. Changing
// the model or address starts a new check-set run.
func (s *RouterService) UpdateSlot(ctx context.Context, id int64, in SlotInput) (Slot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, old := range s.stubs {
		if old.ID != id {
			continue
		}
		sl, err := checkSlotInput(in, !old.HasKey)
		if err != nil {
			return Slot{}, err
		}
		sl.ID, sl.Rank, sl.HasKey = id, old.Rank, sl.HasKey || old.HasKey
		sl.Check.State, sl.Status = CheckRunning, SlotNotChecked
		s.stubs[i] = sl
		return sl, nil
	}
	return Slot{}, fmt.Errorf("slot %d not found", id)
}

// RemoveSlot removes a slot and its saved key.
func (s *RouterService) RemoveSlot(ctx context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, sl := range s.stubs {
		if sl.ID == id {
			s.stubs = append(s.stubs[:i], s.stubs[i+1:]...)
			for j := range s.stubs {
				s.stubs[j].Rank = j + 1
			}
			return nil
		}
	}
	return fmt.Errorf("slot %d not found", id)
}

// ReorderSlots sets the order slots are tried in. ids must name every slot
// once, first-tried first.
func (s *RouterService) ReorderSlots(ctx context.Context, ids []int64) (RouterView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(ids) != len(s.stubs) {
		return RouterView{}, errors.New("the new order must list every slot once")
	}
	byID := map[int64]Slot{}
	for _, sl := range s.stubs {
		byID[sl.ID] = sl
	}
	out := make([]Slot, 0, len(ids))
	for i, id := range ids {
		sl, ok := byID[id]
		if !ok {
			return RouterView{}, errors.New("the new order must list every slot once")
		}
		delete(byID, id)
		sl.Rank = i + 1
		out = append(out, sl)
	}
	s.stubs = out
	return s.viewLocked(), nil
}

// CheckSlot starts a new check-set run on a slot in the background and
// returns the slot as running. EventSlotChanged fires when it finishes.
func (s *RouterService) CheckSlot(ctx context.Context, id int64) (Slot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, sl := range s.stubs {
		if sl.ID == id {
			s.stubs[i].Check.State, s.stubs[i].Status = CheckRunning, SlotNotChecked
			return s.stubs[i], nil
		}
	}
	return Slot{}, fmt.Errorf("slot %d not found", id)
}

// checkSlotInput validates a slot's settings. needKey: an Anthropic slot
// must come with a key (it has none saved).
func checkSlotInput(in SlotInput, needKey bool) (Slot, error) {
	model := strings.TrimSpace(in.Model)
	if model == "" {
		return Slot{}, errors.New("enter the model name")
	}
	if len(model) > 200 {
		return Slot{}, errors.New("the model name is too long")
	}
	key := strings.TrimSpace(in.APIKey)
	sl := Slot{Adapter: in.Adapter, Model: model, HasKey: key != "", Check: SlotCheck{State: CheckUntested}}
	switch in.Adapter {
	case SlotAdapterOpenAI:
		u, err := ai.CheckBaseURL(in.BaseURL)
		if err != nil {
			return Slot{}, err
		}
		sl.BaseURL, sl.Local = u, ai.IsLocal(ai.AdapterOpenAI, u)
	case SlotAdapterAnthropic:
		if needKey && key == "" {
			return Slot{}, errors.New("enter your Anthropic API key")
		}
	default:
		return Slot{}, fmt.Errorf("unknown adapter %q", in.Adapter)
	}
	return sl, nil
}
