package services

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/DingVersion3/zelverra/internal/ai"
	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/dbtime"
	"github.com/DingVersion3/zelverra/internal/desktop"
	"github.com/DingVersion3/zelverra/internal/secrets"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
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
	// empty otherwise, and also for the managed slot while the local
	// model's Ollama isn't running: it is cooling down until it runs.
	CooldownUntil string `json:"cooldownUntil"`
	// LastError is the slot's latest failure in plain words; empty once it
	// works again.
	LastError string `json:"lastError"`
	// Managed: the local model fills this slot. The Local model screen
	// adds, moves and removes it; UpdateSlot and RemoveSlot refuse it.
	Managed bool `json:"managed"`
	// Provider is the named provider the slot's address belongs to (see
	// ListProviderPresets), e.g. "Gemini (Google)"; empty for any other
	// address.
	Provider string `json:"provider"`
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

// SlotChecker runs the built-in check set against one provider.
type SlotChecker interface {
	// Check scores a model on the check set, 0 to 1.
	Check(ctx context.Context, d ai.Doer) (score float64, err error)
	// Size is how many sample postings the check set has.
	Size() int
	// PassMark is the score a slot needs to pass.
	PassMark() float64
}

// RouterService manages the AI router's slots.
type RouterService struct {
	db      *sql.DB
	q       *store.Queries
	secrets secrets.Store
	emit    Emitter
	router  *ai.Router
	checker SlotChecker

	// hc asks providers for their model lists (ListProviderModels), with
	// the AI client's address and redirect rules; listTimeout bounds one
	// call. anthropicOpts are extra Anthropic SDK options for tests.
	hc            *http.Client
	listTimeout   time.Duration
	anthropicOpts []option.RequestOption

	// Waiting counts postings waiting for an AI model to read them.
	// Extraction provides it; nil counts none. Set it before the app runs.
	Waiting func(ctx context.Context) (int, error)

	// SlotReady is called when a slot becomes available, for example when
	// it passes the check set, so extraction can start without waiting
	// for its next timed pass. Set it before the app runs.
	SlotReady func()

	// Check-set runs happen in the background, under base, which
	// ServiceShutdown cancels.
	base context.Context
	stop context.CancelFunc
	wg   sync.WaitGroup
	// shutdownWait bounds how long ServiceShutdown waits for check runs.
	shutdownWait time.Duration
	// writes is held for reading by calls that save a slot and its key
	// in separate steps (adding, editing and removing a slot), and for
	// writing by "Remove all my data" (RouterEraseHook), so the two never
	// interleave. Take it before mu.
	writes sync.RWMutex
	// mu serialises starting and finishing check runs with their writes.
	mu sync.Mutex
	// runsMu guards runs, so building a slot's view never waits on mu.
	runsMu sync.Mutex
	runs   map[int64]*checkRun
}

type checkRun struct{ cancel context.CancelFunc }

// NewRouterService returns the service. It sends EventSlotChanged whenever
// the router changes a slot. A nil checker leaves new slots untested.
func NewRouterService(db *sql.DB, sec secrets.Store, emit Emitter, router *ai.Router, checker SlotChecker) *RouterService {
	base, stop := context.WithCancel(context.Background())
	s := &RouterService{
		db: db, q: store.New(db), secrets: sec, emit: emit, router: router, checker: checker,
		base: base, stop: stop, runs: map[int64]*checkRun{}, shutdownWait: desktop.QuitTimeout,
		hc: ai.NewHTTPClient(), listTimeout: modelListTimeout,
	}
	router.SetOnChange(s.slotChanged)
	if checker != nil {
		// A slot that keeps refusing requests gets its check set run
		// again: a pass means the postings were the trouble, a fail
		// takes the slot out of use until it is edited.
		router.OnRefusals(func(id int64) {
			if _, err := s.CheckSlot(context.Background(), id); err != nil {
				log.Printf("router: check slot %d again: %v", id, err)
			}
		})
	}
	return s
}

// ServiceShutdown stops running check-set runs and waits for them, up to
// shutdownWait: Wails calls it on the UI thread when the app quits, so a
// run stuck on a request that never returns must not hold the quit up. A
// run the app exits during leaves the slot's check "running" in the
// database, which the slot view shows as untested once no run is going,
// so the check set can simply run again.
func (s *RouterService) ServiceShutdown() error {
	// Cancel first, without mu, so runs stop at once even if mu is busy.
	s.stop()
	desktop.Stop(s.shutdownWait, desktop.Step{Name: "AI model checks", Stop: func() {
		// Taking mu once makes sure a run starting now has been counted
		// in wg (startCheckLocked checks base and adds under mu).
		s.mu.Lock()
		s.mu.Unlock()
		s.wg.Wait()
	}})
	return nil
}

func (s *RouterService) slotChanged(id int64) {
	sl, err := s.slot(context.Background(), id)
	if errors.Is(err, errSlotNotFound) {
		return
	}
	if err != nil {
		log.Printf("router: %v", err)
		return
	}
	if sl.Status == SlotAvailable && s.SlotReady != nil {
		s.SlotReady()
	}
	s.emit(EventSlotChanged, SlotChangedEvent{Slot: sl})
}

// GetRouter returns the ranked slots and the router's state.
func (s *RouterService) GetRouter(ctx context.Context) (RouterView, error) {
	rows, err := s.q.ListSlots(ctx)
	if err != nil {
		return RouterView{}, fmt.Errorf("list AI slots: %w", err)
	}
	now := s.router.Now()
	v := RouterView{Slots: []Slot{}}
	for _, r := range rows {
		sl, err := s.view(ctx, r, now)
		if err != nil {
			return RouterView{}, err
		}
		if v.ActiveSlotID == nil && sl.Status == SlotAvailable {
			id := sl.ID
			v.ActiveSlotID = &id
		}
		v.Slots = append(v.Slots, sl)
	}
	if s.checker != nil {
		v.CheckSetSize, v.PassMark = s.checker.Size(), s.checker.PassMark()
	}
	if s.Waiting != nil {
		if v.Waiting, err = s.Waiting(ctx); err != nil {
			return RouterView{}, fmt.Errorf("count postings waiting for an AI model: %w", err)
		}
	}
	return v, nil
}

// AddSlot adds a slot at the bottom of the list, saves its key in the
// credential store and starts a check-set run.
func (s *RouterService) AddSlot(ctx context.Context, in SlotInput) (Slot, error) {
	s.writes.RLock()
	defer s.writes.RUnlock()
	sl, err := checkSlotInput(in, true)
	if err != nil {
		return Slot{}, err
	}
	row, err := s.q.CreateSlot(ctx, store.CreateSlotParams{
		Adapter: string(sl.Adapter), BaseUrl: sl.BaseURL, Model: sl.Model, CreatedAt: dbtime.Format(nowFunc()),
	})
	if err != nil {
		return Slot{}, fmt.Errorf("save slot: %w", err)
	}
	// Slot ids can be reused after a removal or "Remove all my data":
	// start from a clean slate. saveKey always replaces a key left under
	// the id, since a new slot must have one.
	if err := s.router.ResetSlot(ctx, row.ID); err != nil {
		return Slot{}, err
	}
	if err := s.saveKey(ctx, row.ID, in.APIKey, true); err != nil {
		if derr := s.deleteSlot(ctx, row.ID); derr != nil {
			return Slot{}, fmt.Errorf("%w (and remove the half-added slot: %v)", err, derr)
		}
		return Slot{}, err
	}
	return s.startCheck(ctx, row.ID, true)
}

// UpdateSlot edits a slot. An empty APIKey keeps the saved key, unless
// the edit sends the slot somewhere else (another adapter, or another
// scheme, host or port): the saved key was given for the old address and
// is removed rather than sent to the new one. The slot gets a fresh start
// (no cooldown, no refused key) and a new check-set run.
func (s *RouterService) UpdateSlot(ctx context.Context, id int64, in SlotInput) (Slot, error) {
	s.writes.RLock()
	defer s.writes.RUnlock()
	old, err := s.row(ctx, id)
	if err != nil {
		return Slot{}, err
	}
	if old.Managed != 0 {
		return Slot{}, ErrManagedSlot
	}
	hasKey, err := s.hasKey(ctx, id)
	if err != nil {
		return Slot{}, err
	}
	sl, err := checkSlotInput(in, !hasKey)
	if err != nil {
		return Slot{}, err
	}
	moved := sl.Adapter != SlotAdapter(old.Adapter) || ai.Origin(sl.BaseURL) != ai.Origin(old.BaseUrl)
	if moved && hasKey && strings.TrimSpace(in.APIKey) == "" {
		if _, err := checkSlotInput(in, true); err != nil {
			return Slot{}, fmt.Errorf("%w: the saved key was for the old address", err)
		}
	}
	if err := s.saveKey(ctx, id, in.APIKey, moved); err != nil {
		return Slot{}, err
	}
	if err := s.q.UpdateSlotSettings(ctx, store.UpdateSlotSettingsParams{
		Adapter: string(sl.Adapter), BaseUrl: sl.BaseURL, Model: sl.Model, ID: id,
	}); err != nil {
		return Slot{}, fmt.Errorf("save slot %d: %w", id, err)
	}
	if err := s.router.ResetSlot(ctx, id); err != nil {
		return Slot{}, err
	}
	return s.startCheck(ctx, id, true)
}

// saveKey stores a slot's API key. A blank key keeps the saved one, or, on
// a new slot or one sent to a new address (fresh), makes sure none is left
// under that name.
func (s *RouterService) saveKey(ctx context.Context, id int64, raw string, fresh bool) error {
	key := strings.TrimSpace(raw)
	switch {
	case key != "":
		if err := s.secrets.Set(ctx, ai.SlotKeyName(id), key); err != nil {
			return fmt.Errorf("save the API key: %w", err)
		}
	case fresh:
		if err := s.deleteKey(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *RouterService) deleteKey(ctx context.Context, id int64) error {
	if err := s.secrets.Delete(ctx, ai.SlotKeyName(id)); err != nil && !errors.Is(err, secrets.ErrNotFound) {
		return fmt.Errorf("remove the API key: %w", err)
	}
	return nil
}

// RemoveSlot removes a slot and its saved key.
func (s *RouterService) RemoveSlot(ctx context.Context, id int64) error {
	s.writes.RLock()
	defer s.writes.RUnlock()
	r, err := s.row(ctx, id)
	if err != nil {
		return err
	}
	if r.Managed != 0 {
		return ErrManagedSlot
	}
	return s.removeSlotLocked(ctx, id)
}

// removeSlotLocked removes a slot, its saved key and its check-set run.
// s.writes must be held for reading.
func (s *RouterService) removeSlotLocked(ctx context.Context, id int64) error {
	s.mu.Lock()
	s.dropRun(id, nil)
	s.mu.Unlock()
	if err := s.deleteKey(ctx, id); err != nil {
		return err
	}
	if err := s.deleteSlot(ctx, id); err != nil {
		return err
	}
	// Requests still running on the slot must not record anything.
	return s.router.ResetSlot(ctx, id)
}

// deleteSlot deletes a slot's row and closes the gap in the ranks.
func (s *RouterService) deleteSlot(ctx context.Context, id int64) error {
	return s.inTx(ctx, func(q *store.Queries) error {
		if err := q.DeleteSlot(ctx, id); err != nil {
			return fmt.Errorf("remove slot %d: %w", id, err)
		}
		rows, err := q.ListSlots(ctx)
		if err != nil {
			return fmt.Errorf("list AI slots: %w", err)
		}
		ids := make([]int64, len(rows))
		for i, r := range rows {
			ids[i] = r.ID
		}
		return setRanks(ctx, q, ids)
	})
}

// ReorderSlots sets the order slots are tried in. ids must name every slot
// once, first-tried first.
func (s *RouterService) ReorderSlots(ctx context.Context, ids []int64) (RouterView, error) {
	err := s.inTx(ctx, func(q *store.Queries) error {
		rows, err := q.ListSlots(ctx)
		if err != nil {
			return fmt.Errorf("list AI slots: %w", err)
		}
		left := map[int64]bool{}
		for _, r := range rows {
			left[r.ID] = true
		}
		if len(ids) != len(rows) {
			return errReorder
		}
		for _, id := range ids {
			if !left[id] {
				return errReorder
			}
			delete(left, id)
		}
		return setRanks(ctx, q, ids)
	})
	if err != nil {
		return RouterView{}, err
	}
	return s.GetRouter(ctx)
}

var errReorder = errors.New("the new order must list every slot once")

// setRanks ranks ids 1, 2, 3, ... in order.
func setRanks(ctx context.Context, q *store.Queries, ids []int64) error {
	if err := q.ParkSlotRanks(ctx); err != nil {
		return fmt.Errorf("reorder slots: %w", err)
	}
	for i, id := range ids {
		if err := q.SetSlotRank(ctx, store.SetSlotRankParams{Rank: int64(i + 1), ID: id}); err != nil {
			return fmt.Errorf("reorder slots: %w", err)
		}
	}
	return nil
}

func (s *RouterService) inTx(ctx context.Context, fn func(*store.Queries) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}
	if err := fn(s.q.WithTx(tx)); err != nil {
		if rerr := tx.Rollback(); rerr != nil {
			return fmt.Errorf("%w (and roll back: %v)", err, rerr)
		}
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// CheckSlot starts a new check-set run on a slot in the background and
// returns the slot as running. EventSlotChanged fires when it finishes. A
// slot already being checked is returned as it is.
func (s *RouterService) CheckSlot(ctx context.Context, id int64) (Slot, error) {
	if _, err := s.row(ctx, id); err != nil {
		return Slot{}, err
	}
	return s.startCheck(ctx, id, false)
}

// startCheck starts a check-set run on a slot, unless there is no checker
// or the app is quitting. restart: a run already going is for old settings,
// so it is cancelled and replaced; otherwise it is left to finish.
func (s *RouterService) startCheck(ctx context.Context, id int64, restart bool) (Slot, error) {
	// Read the slot before unlocking: runCheck needs mu to store its
	// result, so the caller always sees the run as started, never a
	// result it hasn't been told about yet.
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.startCheckLocked(ctx, id, restart); err != nil {
		return Slot{}, err
	}
	return s.slot(ctx, id)
}

func (s *RouterService) startCheckLocked(ctx context.Context, id int64, restart bool) error {
	if s.checker == nil || s.base.Err() != nil {
		return nil
	}
	if s.running(id) {
		if !restart {
			return nil
		}
		s.dropRun(id, nil)
	}
	runCtx, cancel := context.WithCancel(s.base)
	run := &checkRun{cancel: cancel}
	s.runsMu.Lock()
	s.runs[id] = run
	s.runsMu.Unlock()
	if err := s.router.SetCheck(ctx, id, ai.CheckRunning, nil, time.Time{}, ""); err != nil {
		s.dropRun(id, run)
		return err
	}
	s.wg.Add(1)
	go s.runCheck(runCtx, id, run)
	return nil
}

// runCheck runs the check set and stores the result, unless the run was
// replaced or the slot removed meanwhile.
func (s *RouterService) runCheck(ctx context.Context, id int64, run *checkRun) {
	defer s.wg.Done()
	score, err := s.checker.Check(ctx, s.router.ForSlot(id))

	s.mu.Lock()
	defer s.mu.Unlock()
	// Read before dropRun, which cancels ctx. A managed slot whose
	// Ollama stopped got nothing sent: no result either, and the next
	// start of the local model runs the check again (putManagedSlot).
	quitting := ctx.Err() != nil || errors.Is(err, ai.ErrNotLive) || s.localUnavailable(id, err)
	if !s.dropRun(id, run) {
		return
	}
	wctx := context.Background()
	if quitting {
		// The app is quitting: no result.
		if err := s.router.SetCheck(wctx, id, ai.CheckUntested, nil, time.Time{}, ""); err != nil {
			log.Printf("router: %v", err)
		}
		return
	}
	state, sc, lastErr := ai.CheckFailed, (*float64)(nil), ""
	switch {
	case err != nil:
		key, _ := s.secrets.Get(wctx, ai.SlotKeyName(id))
		var noReply *ai.NoReplyError
		if errors.As(err, &noReply) {
			lastErr = "No check-set posting got a usable reply. The first error: " + ai.PlainError(noReply.Err, key)
		} else {
			lastErr = "The check set could not run: " + ai.PlainError(err, key)
		}
	case score >= s.checker.PassMark():
		state, sc = ai.CheckPassed, &score
	default:
		sc = &score
	}
	if err := s.router.SetCheck(wctx, id, state, sc, s.router.Now(), lastErr); err != nil {
		log.Printf("router: %v", err)
	}
}

// localUnavailable reports whether err is the managed slot's Ollama going
// away during a run, rather than the model failing the check. On quit the
// local model's Ollama can stop before the router cancels its run, so the
// request in flight ends with a dropped connection, not ErrNotLive. That
// says nothing about the model: the run leaves no result, and the next
// start runs it again. A slot the user added keeps "could not run" as a
// failure, since there an unavailable provider is the user's to fix.
func (s *RouterService) localUnavailable(id int64, err error) bool {
	var ue *ai.UnavailableError
	if !errors.As(err, &ue) {
		return false
	}
	r, rerr := s.q.GetSlot(context.Background(), id)
	return rerr == nil && r.Managed != 0
}

// running reports whether a check-set run is going on the slot.
func (s *RouterService) running(id int64) bool {
	s.runsMu.Lock()
	defer s.runsMu.Unlock()
	return s.runs[id] != nil
}

// dropRun cancels and forgets the slot's run, if it is run (or any run,
// when run is nil). It reports whether it dropped one.
func (s *RouterService) dropRun(id int64, run *checkRun) bool {
	s.runsMu.Lock()
	defer s.runsMu.Unlock()
	cur := s.runs[id]
	if cur == nil || (run != nil && cur != run) {
		return false
	}
	cur.cancel()
	delete(s.runs, id)
	return true
}

var errSlotNotFound = errors.New("not found")

func (s *RouterService) row(ctx context.Context, id int64) (store.ProviderSlot, error) {
	r, err := s.q.GetSlot(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return store.ProviderSlot{}, fmt.Errorf("slot %d %w", id, errSlotNotFound)
	}
	if err != nil {
		return store.ProviderSlot{}, fmt.Errorf("read slot %d: %w", id, err)
	}
	return r, nil
}

func (s *RouterService) slot(ctx context.Context, id int64) (Slot, error) {
	r, err := s.row(ctx, id)
	if err != nil {
		return Slot{}, err
	}
	return s.view(ctx, r, s.router.Now())
}

func (s *RouterService) hasKey(ctx context.Context, id int64) (bool, error) {
	_, err := s.secrets.Get(ctx, ai.SlotKeyName(id))
	if errors.Is(err, secrets.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read credential store: %w", err)
	}
	return true, nil
}

// view builds a slot for the screen. The key itself is never read out.
func (s *RouterService) view(ctx context.Context, r store.ProviderSlot, now time.Time) (Slot, error) {
	hasKey, err := s.hasKey(ctx, r.ID)
	if err != nil {
		return Slot{}, err
	}
	sl := Slot{
		ID: r.ID, Rank: int(r.Rank), Adapter: SlotAdapter(r.Adapter), BaseURL: r.BaseUrl, Model: r.Model,
		Local: ai.IsLocal(ai.Adapter(r.Adapter), r.BaseUrl), HasKey: hasKey, LastError: r.LastError,
		Check: SlotCheck{State: CheckState(r.CheckState)}, Managed: r.Managed != 0,
		Provider: providerName(SlotAdapter(r.Adapter), r.BaseUrl),
	}
	if sl.Check.State == CheckRunning && !s.running(r.ID) {
		// Left over from a run the app quit during.
		sl.Check.State = CheckUntested
	}
	if r.CheckScore.Valid {
		score := r.CheckScore.Float64
		sl.Check.Score = &score
	}
	if r.CheckedAt.Valid {
		sl.Check.CheckedAt = rfc3339(r.CheckedAt.String)
	}
	switch ai.StateOf(r, now) {
	case ai.StateAvailable:
		sl.Status = SlotAvailable
		if !s.router.Live(r) {
			// The router skips it as if it were cooling down, until the
			// local model's Ollama runs at its address again.
			sl.Status = SlotCoolingDown
			if sl.LastError == "" {
				sl.LastError = slotNotLiveMsg
			}
		}
	case ai.StateCoolingDown:
		sl.Status = SlotCoolingDown
		until, _ := ai.CoolingUntil(r, now)
		sl.CooldownUntil = until.UTC().Format(time.RFC3339)
	case ai.StateKeyRefused:
		sl.Status = SlotKeyRefused
	default:
		sl.Status = SlotNotChecked
	}
	return sl, nil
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
	if len(key) > 4096 {
		return Slot{}, errors.New("the API key is too long")
	}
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

// ErrManagedSlot is returned when UpdateSlot or RemoveSlot is asked to
// change the local model's slot.
var ErrManagedSlot = errors.New("This slot belongs to the local model. Turn it off on the Local model screen.")

// putManagedSlot points the local model's slot at baseURL and model,
// creating it first in the list when there is none, and returns its id.
// A new slot, or a new model, starts a check-set run; a new address
// alone (the private Ollama's port changes from run to run) keeps the
// check result, and also a run that a quit cut short starts again.
func (s *RouterService) putManagedSlot(ctx context.Context, baseURL, model string) (int64, error) {
	s.writes.RLock()
	defer s.writes.RUnlock()
	sl, err := checkSlotInput(SlotInput{Adapter: SlotAdapterOpenAI, BaseURL: baseURL, Model: model}, false)
	if err != nil {
		return 0, fmt.Errorf("local model slot: %w", err)
	}
	rows, err := s.q.ListManagedSlots(ctx)
	if err != nil {
		return 0, fmt.Errorf("find the local model slot: %w", err)
	}
	if len(rows) == 0 {
		return s.createManagedSlot(ctx, sl.BaseURL, sl.Model)
	}
	r := rows[0]
	switch {
	case r.Model != sl.Model:
		if err := s.q.UpdateSlotSettings(ctx, store.UpdateSlotSettingsParams{
			Adapter: string(SlotAdapterOpenAI), BaseUrl: sl.BaseURL, Model: sl.Model, ID: r.ID,
		}); err != nil {
			return 0, fmt.Errorf("save the local model slot: %w", err)
		}
		if err := s.router.ResetSlot(ctx, r.ID); err != nil {
			return 0, err
		}
		_, err := s.startCheck(ctx, r.ID, true)
		return r.ID, err
	case r.BaseUrl != sl.BaseURL:
		if err := s.q.SetSlotBaseURL(ctx, store.SetSlotBaseURLParams{BaseUrl: sl.BaseURL, ID: r.ID}); err != nil {
			return 0, fmt.Errorf("save the local model's address: %w", err)
		}
		// Cooldowns and errors were for the old address.
		if err := s.router.ResetSlot(ctx, r.ID); err != nil {
			return 0, err
		}
	}
	if r.CheckState != ai.CheckPassed && r.CheckState != ai.CheckFailed {
		if _, err := s.startCheck(ctx, r.ID, false); err != nil {
			return 0, err
		}
	} else {
		s.slotChanged(r.ID)
	}
	return r.ID, nil
}

// createManagedSlot adds the local model's slot at the top of the list
// and starts its check-set run. s.writes must be held for reading.
func (s *RouterService) createManagedSlot(ctx context.Context, baseURL, model string) (int64, error) {
	var id int64
	err := s.inTx(ctx, func(q *store.Queries) error {
		row, err := q.CreateManagedSlot(ctx, store.CreateManagedSlotParams{BaseUrl: baseURL, Model: model, CreatedAt: dbtime.Format(nowFunc())})
		if err != nil {
			return fmt.Errorf("save the local model slot: %w", err)
		}
		id = row.ID
		rows, err := q.ListSlots(ctx)
		if err != nil {
			return fmt.Errorf("list AI slots: %w", err)
		}
		ids := []int64{id}
		for _, r := range rows {
			if r.ID != id {
				ids = append(ids, r.ID)
			}
		}
		return setRanks(ctx, q, ids)
	})
	if err != nil {
		return 0, err
	}
	// Slot ids can be reused: no key or trouble left from an old slot.
	if err := s.router.ResetSlot(ctx, id); err != nil {
		return 0, err
	}
	if err := s.deleteKey(ctx, id); err != nil {
		return 0, err
	}
	if _, err := s.startCheck(ctx, id, true); err != nil {
		return 0, err
	}
	return id, nil
}

// slotNotLiveMsg is the managed slot's message while it is skipped
// because the local model's Ollama isn't running.
const slotNotLiveMsg = "The local model isn't running right now."

// managedLiveChanged tells the screen and extraction that the managed
// slot started or stopped being live (ai.Router.Live).
func (s *RouterService) managedLiveChanged() {
	rows, err := s.q.ListManagedSlots(context.Background())
	if err != nil {
		log.Printf("router: find the local model slot: %v", err)
		return
	}
	for _, r := range rows {
		s.slotChanged(r.ID)
	}
}

// removeManagedSlot removes the local model's slot, if there is one.
func (s *RouterService) removeManagedSlot(ctx context.Context) error {
	s.writes.RLock()
	defer s.writes.RUnlock()
	rows, err := s.q.ListManagedSlots(ctx)
	if err != nil {
		return fmt.Errorf("find the local model slot: %w", err)
	}
	for _, r := range rows {
		if err := s.removeSlotLocked(ctx, r.ID); err != nil {
			return err
		}
	}
	return nil
}
