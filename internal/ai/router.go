package ai

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/dbtime"
	"github.com/DingVersion3/zelverra/internal/secrets"
)

// How long a slot rests after each kind of failure.
const (
	// DefaultLimitCooldown is used when a limit error names no wait.
	DefaultLimitCooldown = time.Hour
	// MaxCooldown caps any wait a provider asks for.
	MaxCooldown         = 48 * time.Hour
	UnavailableCooldown = 5 * time.Minute
	ConfigCooldown      = 24 * time.Hour
)

// Check-set states, as stored in provider_slots.check_state.
const (
	CheckUntested = "untested"
	CheckRunning  = "running"
	CheckPassed   = "passed"
	CheckFailed   = "failed"
)

// NoReplyError is a check-set run where not one posting got a usable
// reply. Err is the first posting's error.
type NoReplyError struct{ Err error }

func (e *NoReplyError) Error() string {
	return "no posting in the check set got a usable reply: " + e.Err.Error()
}

func (e *NoReplyError) Unwrap() error { return e.Err }

// SlotState is whether the router can use a slot now.
type SlotState string

const (
	StateAvailable   SlotState = "available"
	StateCoolingDown SlotState = "cooling_down"
	StateKeyRefused  SlotState = "key_refused"
	StateNotChecked  SlotState = "not_checked"
)

// StateOf works out a slot's state at now. A refused key wins over
// everything, then a check set not passed, then a cooldown. A cooldown that
// has run out needs no write: the slot is simply available again.
func StateOf(s store.ProviderSlot, now time.Time) SlotState {
	switch {
	case s.KeyRefused != 0:
		return StateKeyRefused
	case s.CheckState != CheckPassed:
		return StateNotChecked
	}
	if _, cooling := CoolingUntil(s, now); cooling {
		return StateCoolingDown
	}
	return StateAvailable
}

// CoolingUntil returns when a slot's cooldown ends, and whether that is
// still in the future at now.
func CoolingUntil(s store.ProviderSlot, now time.Time) (time.Time, bool) {
	if !s.CooldownUntil.Valid {
		return time.Time{}, false
	}
	t, err := dbtime.Parse(s.CooldownUntil.String)
	if err != nil {
		return time.Time{}, false
	}
	return t, t.After(now)
}

// ProviderFactory builds the adapter for one slot.
type ProviderFactory func(SlotConfig) (Provider, error)

// SlotKeyName is the credential-store name of a slot's API key.
func SlotKeyName(id int64) string { return fmt.Sprintf("slot.%d.api_key", id) }

// ConfigOf returns a slot's settings without its key.
func ConfigOf(s store.ProviderSlot) SlotConfig {
	return SlotConfig{Adapter: Adapter(s.Adapter), BaseURL: s.BaseUrl, Model: s.Model}
}

// Router sends each request to the first slot, by rank, that can take it,
// and moves down the list when one fails. It implements Doer, and is safe
// for concurrent use.
type Router struct {
	q       *store.Queries
	sec     secrets.Store
	factory ProviderFactory

	mu       sync.Mutex
	now      func() time.Time
	consent  func(context.Context, SlotConfig) bool
	onChange func(slotID int64)
	// gen counts edits per slot. A failure is recorded only if the slot was
	// not edited while the request ran: it belonged to the old settings.
	gen map[int64]uint64
	// epoch counts Forget calls: a request that started before one records
	// nothing, whatever slot now has its slot's id.
	epoch uint64
	// refused holds, per slot, hashes of the different requests it has
	// refused (RejectedError) since it last answered.
	refused map[int64]map[[32]byte]bool
	// lookup resolves host names; net.DefaultResolver in the app.
	lookup func(ctx context.Context, host string) ([]netip.Addr, error)
	// recheck, if set, starts a new check-set run on a slot.
	recheck func(slotID int64)
	// managedLive is the managed slot's liveness gate; nil: never live.
	managedLive func(baseURL string) bool
}

// ErrNotLive means a slot's model is not running where the slot points,
// so nothing was sent to it: the managed slot while the local model's
// Ollama is not confirmed running at its address.
var ErrNotLive = errors.New("the local model isn't running")

// SetManagedLive sets the liveness gate of the managed slot, the one the
// local model fills. A loopback address is only Zelverra's Ollama while
// that Ollama is confirmed listening there: before it starts, after it
// stops or crashes, any program on this computer could listen on the same
// port, answer as a model and be sent personal data. live(baseURL) says
// whether the local model's Ollama is running at baseURL now. Without a
// gate, the managed slot is never used.
func (r *Router) SetManagedLive(live func(baseURL string) bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.managedLive = live
}

// Live reports whether requests may go to slot s now: always for a slot
// the user added; for the managed slot, only while the gate set with
// SetManagedLive says its Ollama runs at its address. A slot that is not
// live is skipped like one cooling down, and never sent a request.
func (r *Router) Live(s store.ProviderSlot) bool {
	if s.Managed == 0 {
		return true
	}
	r.mu.Lock()
	live := r.managedLive
	r.mu.Unlock()
	return live != nil && live(s.BaseUrl)
}

// RecheckAfter is how many different requests in a row a slot may refuse
// before its check set runs again. Refusals usually come from the request
// (a content filter, an over-long posting); hostile postings must not be
// able to take a working slot out of use, and a slot whose settings went
// bad must not fail every posting.
const RecheckAfter = 3

// OnRefusals sets what starts a new check-set run on a slot after
// RecheckAfter refused requests. Without it the slot cools down for
// ConfigCooldown instead. Call it before the router is used.
func (r *Router) OnRefusals(recheck func(slotID int64)) { r.recheck = recheck }

// NewRouter returns a router over the provider_slots table. A nil factory
// makes every slot fail with a ConfigError.
func NewRouter(db *sql.DB, sec secrets.Store, factory ProviderFactory) *Router {
	if factory == nil {
		factory = func(SlotConfig) (Provider, error) {
			return nil, errors.New("this build has no AI adapters")
		}
	}
	return &Router{q: store.New(db), sec: sec, factory: factory, now: time.Now, gen: map[int64]uint64{}, refused: map[int64]map[[32]byte]bool{},
		lookup: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}}
}

// SetClock replaces the clock; for tests.
func (r *Router) SetClock(now func() time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.now = now
}

// SetCloudConsent sets the question "may personal data go to this cloud
// slot?". Without it the answer is no.
func (r *Router) SetCloudConsent(fn func(context.Context, SlotConfig) bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.consent = fn
}

// SetOnChange sets a callback for when a slot's cooldown, refused key,
// check state or last error changes. It runs without the router's lock
// held, on the goroutine that made the change.
func (r *Router) SetOnChange(fn func(slotID int64)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onChange = fn
}

// Now is the router's clock.
func (r *Router) Now() time.Time {
	r.mu.Lock()
	now := r.now
	r.mu.Unlock()
	return now()
}

func (r *Router) cloudConsent(ctx context.Context, c SlotConfig) bool {
	r.mu.Lock()
	fn := r.consent
	r.mu.Unlock()
	return fn != nil && fn(ctx, c)
}

func (r *Router) changed(id int64) {
	r.mu.Lock()
	fn := r.onChange
	r.mu.Unlock()
	if fn != nil {
		fn(id)
	}
}

// Do sends req to the first usable slot and returns its validated reply.
// It skips slots that have not passed the check set, are cooling down,
// had their key refused or are not live (see Live), and cloud slots for personal requests unless the
// user opted in. When no slot answers, the error wraps ErrNoSlot and says
// why for each slot.
func (r *Router) Do(ctx context.Context, req Request, validate Validator) (Reply, error) {
	r.mu.Lock()
	gens := make(map[int64]uint64, len(r.gen))
	for id, g := range r.gen {
		gens[id] = g
	}
	epoch := r.epoch
	r.mu.Unlock()

	slots, err := r.q.ListSlots(ctx)
	if err != nil {
		return Reply{}, fmt.Errorf("list AI slots: %w", err)
	}
	if len(slots) == 0 {
		return Reply{}, fmt.Errorf("%w: no AI model is set up", ErrNoSlot)
	}
	now := r.Now()

	var reasons []string
	// badOutput is the last reply a slot gave that was not usable. When
	// any slot answered this way, the posting itself may be the problem,
	// so Do returns that OutputError rather than ErrNoSlot: callers count
	// it as a failed attempt instead of waiting for a model forever.
	var badOutput error
	for _, s := range slots {
		if err := ctx.Err(); err != nil {
			return Reply{}, fmt.Errorf("ask an AI model: %w", err)
		}
		cfg := ConfigOf(s)
		name := Describe(cfg)
		switch StateOf(s, now) {
		case StateKeyRefused:
			reasons = append(reasons, name+": the provider refused the key")
			continue
		case StateNotChecked:
			reasons = append(reasons, name+": has not passed the check set")
			continue
		case StateCoolingDown:
			reasons = append(reasons, name+": cooling down")
			continue
		}
		if !r.Live(s) {
			reasons = append(reasons, name+": "+ErrNotLive.Error())
			continue
		}
		if req.Personal && !r.staysLocal(ctx, cfg) && !r.cloudConsent(ctx, cfg) {
			reasons = append(reasons, name+": runs outside this computer and your network, and you have not opted in to sending it personal data")
			continue
		}
		key, err := r.key(ctx, s.ID)
		if err != nil {
			reasons = append(reasons, name+": "+err.Error())
			continue
		}
		cfg.APIKey = key
		out, err := r.complete(ctx, cfg, req, validate)
		if err == nil {
			r.succeeded(ctx, s, epoch)
			return Reply{JSON: out, SlotID: s.ID, Model: s.Model}, nil
		}
		if cerr := ctx.Err(); cerr != nil {
			// Cancelled, not the slot's fault: record nothing.
			return Reply{}, fmt.Errorf("ask %s: %w", name, cerr)
		}
		var (
			oe *OutputError
			rj *RejectedError
		)
		refused := errors.As(err, &rj)
		if refused && r.noteRefusal(s.ID, req) {
			if r.recheck != nil {
				r.recheck(s.ID)
			} else {
				err = &ConfigError{Err: rj.Err}
			}
		}
		if errors.As(err, &oe) || refused {
			// The request itself may be the problem (a hostile or very
			// long posting): the caller counts a failed try rather than
			// waiting for a model that will never take it.
			badOutput = &OutputError{Err: errors.New(plainFor(req, err, key))}
		}
		reasons = append(reasons, name+": "+r.failed(ctx, s, epoch, gens[s.ID], err, key, req.Personal))
	}
	if badOutput != nil {
		return Reply{}, fmt.Errorf("every AI model that answered gave an unusable reply (%s): %w", strings.Join(reasons, "; "), badOutput)
	}
	return Reply{}, fmt.Errorf("%w: %s", ErrNoSlot, strings.Join(reasons, "; "))
}

// key reads a slot's API key; a slot without one gets "".
func (r *Router) key(ctx context.Context, id int64) (string, error) {
	key, err := r.sec.Get(ctx, SlotKeyName(id))
	if errors.Is(err, secrets.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("could not read the API key from the credential store: %w", err)
	}
	return key, nil
}

// complete asks one slot, retrying once when the reply is not valid.
func (r *Router) complete(ctx context.Context, cfg SlotConfig, req Request, validate Validator) (json.RawMessage, error) {
	p, err := r.factory(cfg)
	if err != nil {
		return nil, &ConfigError{Err: err}
	}
	var last error
	for range 2 {
		out, err := p.Complete(ctx, req)
		if err == nil {
			if err = check(out, validate); err == nil {
				return out, nil
			}
		}
		var oe *OutputError
		if !errors.As(err, &oe) || ctx.Err() != nil {
			return nil, err
		}
		last = err
	}
	return nil, last
}

func check(out json.RawMessage, validate Validator) error {
	if !json.Valid(out) {
		return &OutputError{Err: errors.New("the reply is not JSON")}
	}
	if validate != nil {
		if err := validate(out); err != nil {
			return &OutputError{Err: err}
		}
	}
	return nil
}

// noteRefusal records that slot id refused req, and reports whether that
// makes RecheckAfter different refused requests since it last answered
// (and then starts the count again).
func (r *Router) noteRefusal(id int64, req Request) bool {
	h := sha256.Sum256([]byte(req.System + "\x00" + req.Prompt))
	r.mu.Lock()
	defer r.mu.Unlock()
	seen := r.refused[id]
	if seen == nil {
		seen = map[[32]byte]bool{}
		r.refused[id] = seen
	}
	seen[h] = true
	if len(seen) < RecheckAfter {
		return false
	}
	delete(r.refused, id)
	return true
}

// succeeded clears a slot's last error and any old cooldown.
func (r *Router) succeeded(ctx context.Context, s store.ProviderSlot, epoch uint64) {
	r.mu.Lock()
	if r.epoch != epoch {
		// The slot was forgotten while the request ran.
		r.mu.Unlock()
		return
	}
	delete(r.refused, s.ID)
	if s.LastError == "" && !s.CooldownUntil.Valid {
		r.mu.Unlock()
		return
	}
	err := r.q.ClearSlotError(context.WithoutCancel(ctx), s.ID)
	r.mu.Unlock()
	if err != nil {
		log.Printf("ai router: clear the last error of slot %d: %v", s.ID, err)
		return
	}
	r.changed(s.ID)
}

// failed records a slot's failure and returns it in plain words.
func (r *Router) failed(ctx context.Context, s store.ProviderSlot, epoch, gen uint64, err error, key string, personal bool) string {
	msg := plainFor(Request{Personal: personal}, err, key)
	ctx = context.WithoutCancel(ctx)

	var (
		limit *LimitError
		auth  *AuthError
		conf  *ConfigError
		out   *OutputError
		rej   *RejectedError
	)
	r.mu.Lock()
	if r.gen[s.ID] != gen || r.epoch != epoch {
		// Edited (or every slot forgotten) while the request ran: the
		// failure was the old settings'.
		r.mu.Unlock()
		return msg
	}
	now := r.now()
	var werr error
	switch {
	case errors.As(err, &auth):
		werr = r.q.SetSlotKeyRefused(ctx, store.SetSlotKeyRefusedParams{KeyRefused: 1, LastError: msg, ID: s.ID})
	case errors.As(err, &conf):
		werr = r.coolDown(ctx, s.ID, now.Add(ConfigCooldown), msg)
	case errors.As(err, &out), errors.As(err, &rej):
		// About one posting, not the slot: the posting's own facts say
		// so, and the slot's card keeps showing the slot's health.
		r.mu.Unlock()
		return msg
	case errors.As(err, &limit):
		werr = r.coolDown(ctx, s.ID, now.Add(LimitCooldown(limit.RetryAfter)), msg)
	default:
		// UnavailableError, or an error of no known kind.
		werr = r.coolDown(ctx, s.ID, now.Add(UnavailableCooldown), msg)
	}
	r.mu.Unlock()
	if werr != nil {
		log.Printf("ai router: save the failure of slot %d: %v", s.ID, werr)
		return msg
	}
	r.changed(s.ID)
	return msg
}

func (r *Router) coolDown(ctx context.Context, id int64, until time.Time, msg string) error {
	return r.q.SetSlotCooldown(ctx, store.SetSlotCooldownParams{CooldownUntil: dbtime.Null(until), LastError: msg, ID: id})
}

// LimitCooldown is how long a slot rests after a limit error: the wait the
// provider asked for, or DefaultLimitCooldown, at most MaxCooldown.
func LimitCooldown(retryAfter time.Duration) time.Duration {
	switch {
	case retryAfter <= 0:
		return DefaultLimitCooldown
	case retryAfter > MaxCooldown:
		return MaxCooldown
	}
	return retryAfter
}

// plainFor is PlainError, except that for a personal request the
// provider's own words are left out: a provider error can quote the
// request, and the message is saved and shown. Only the kind of failure
// is kept. Our own validator's messages never quote the reply.
func plainFor(req Request, err error, key string) string {
	if !req.Personal {
		return PlainError(err, key)
	}
	var (
		limit *LimitError
		auth  *AuthError
		conf  *ConfigError
		out   *OutputError
		rej   *RejectedError
		unav  *UnavailableError
	)
	switch {
	case errors.As(err, &out):
		return PlainError(err, key)
	case errors.As(err, &auth):
		return "The provider refused the key"
	case errors.As(err, &conf):
		return "The provider rejected the settings (check the model name and address)"
	case errors.As(err, &rej):
		return "The provider refused the request"
	case errors.As(err, &limit):
		return "The provider's rate limit was reached"
	case errors.As(err, &unav):
		return "The provider is unavailable"
	case errors.Is(err, context.DeadlineExceeded):
		return "The model gave no answer in time"
	default:
		return "The request to the model failed"
	}
}

// staysLocal reports whether a slot's traffic stays on this computer or
// the user's own network. A host that is local only by its name (such as
// a .ts.net or .lan name) must also resolve to local addresses only:
// a Tailscale Funnel name, for one, resolves to a public address.
func (r *Router) staysLocal(ctx context.Context, cfg SlotConfig) bool {
	if !IsLocal(cfg.Adapter, cfg.BaseURL) {
		return false
	}
	u, err := url.Parse(cfg.BaseURL)
	if err != nil {
		return false
	}
	host := u.Hostname()
	if isLoopback(host) {
		return true
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return true // a local address, as IsLocal said
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addrs, err := r.lookup(ctx, host)
	if err != nil || len(addrs) == 0 {
		return false
	}
	for _, a := range addrs {
		if !localAddr(a) {
			return false
		}
	}
	return true
}

// PlainError turns an error into a short sentence for the screen, with the
// key, if it appears, blanked out.
func PlainError(err error, key string) string {
	msg := strings.TrimSpace(redactKey(err.Error(), key, "[key]"))
	const max = 300
	if utf8.RuneCountInString(msg) > max {
		msg = string([]rune(msg)[:max]) + "…"
	}
	if r, n := utf8.DecodeRuneInString(msg); n > 0 {
		msg = string(unicode.ToUpper(r)) + msg[n:]
	}
	return msg
}

// ResetSlot gives a slot a fresh start after an edit: no cooldown, no
// refused key, no last error. Failures of requests already running on the
// old settings are then not recorded.
func (r *Router) ResetSlot(ctx context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.q.ClearSlotTrouble(ctx, id); err != nil {
		return fmt.Errorf("reset slot %d: %w", id, err)
	}
	r.gen[id]++
	delete(r.refused, id)
	return nil
}

// Forget drops what the router keeps in memory about every slot, for
// "Remove all my data": slot ids start again from 1, so failures of
// requests still running are not recorded, and refusal counts start over.
func (r *Router) Forget() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.epoch++
	clear(r.gen)
	clear(r.refused)
}

// SetCheck stores a slot's check-set state. checkedAt is zero unless a run
// finished; score is nil unless one passed or failed on its score. A
// non-empty lastError replaces the slot's last error.
func (r *Router) SetCheck(ctx context.Context, id int64, state string, score *float64, checkedAt time.Time, lastError string) error {
	sc := sql.NullFloat64{}
	if score != nil {
		sc = sql.NullFloat64{Float64: *score, Valid: true}
	}
	r.mu.Lock()
	err := r.q.SetSlotCheck(ctx, store.SetSlotCheckParams{CheckState: state, CheckScore: sc, CheckedAt: dbtime.Null(checkedAt), ID: id})
	if err == nil && lastError != "" {
		err = r.q.SetSlotLastError(ctx, store.SetSlotLastErrorParams{LastError: lastError, ID: id})
	}
	r.mu.Unlock()
	if err != nil {
		return fmt.Errorf("save the check state of slot %d: %w", id, err)
	}
	r.changed(id)
	return nil
}

// ForSlot returns a Doer that uses only the given slot, whatever its check
// state, cooldown or refused key, with no failover, and records nothing. A
// slot that is not live (see Live) gets nothing; the error wraps
// ErrNotLive. The
// check set runs through it. A reply that does not validate is retried once,
// as the router does.
func (r *Router) ForSlot(slotID int64) Doer { return slotDoer{r: r, id: slotID} }

type slotDoer struct {
	r  *Router
	id int64
}

func (d slotDoer) Do(ctx context.Context, req Request, validate Validator) (Reply, error) {
	s, err := d.r.q.GetSlot(ctx, d.id)
	if errors.Is(err, sql.ErrNoRows) {
		return Reply{}, fmt.Errorf("slot %d: %w", d.id, ErrNoSlot)
	}
	if err != nil {
		return Reply{}, fmt.Errorf("read slot %d: %w", d.id, err)
	}
	cfg := ConfigOf(s)
	if !d.r.Live(s) {
		// Unavailable, so a check-set run stops rather than scoring it.
		return Reply{}, fmt.Errorf("ask %s: %w", Describe(cfg), &UnavailableError{Err: ErrNotLive})
	}
	if cfg.APIKey, err = d.r.key(ctx, s.ID); err != nil {
		return Reply{}, err
	}
	out, err := d.r.complete(ctx, cfg, req, validate)
	if err != nil {
		return Reply{}, fmt.Errorf("ask %s: %w", Describe(cfg), err)
	}
	return Reply{JSON: out, SlotID: s.ID, Model: s.Model}, nil
}
