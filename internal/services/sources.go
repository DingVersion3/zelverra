package services

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sync"

	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/dbtime"
	"github.com/DingVersion3/zelverra/internal/poller"
	"github.com/DingVersion3/zelverra/internal/secrets"
	"github.com/DingVersion3/zelverra/internal/sources"
)

// Event names the backend emits.
const (
	// EventSourceHealth fires when a source starts or stops failing.
	EventSourceHealth = "sources:health"
	// EventNewPostings fires after a check that found new postings.
	EventNewPostings = "postings:new"
	// EventSourceChecked fires after every check of a source, so screens
	// showing it can refresh.
	EventSourceChecked = "sources:checked"
	// EventCheckingPaused fires when background checking is paused or
	// resumed, from the tray or a screen, and after "Remove all my data"
	// (which resumes it).
	EventCheckingPaused = "sources:paused"
)

// Emitter sends an event to the frontend. main.go passes one that calls the
// Wails runtime, and registers the events there, so this package builds and
// tests without the desktop libraries.
type Emitter func(name string, data any)

// SourceKind names a type of source.
type SourceKind string

const (
	SourceKindGreenhouse      SourceKind = "greenhouse"
	SourceKindLever           SourceKind = "lever"
	SourceKindAshby           SourceKind = "ashby"
	SourceKindSmartRecruiters SourceKind = "smartrecruiters"
	SourceKindUSAJobs         SourceKind = "usajobs"
	SourceKindFeed            SourceKind = "feed"
)

// SourceLayer groups source types on the Sources screen.
type SourceLayer string

const (
	SourceLayerBoard      SourceLayer = "board"
	SourceLayerAggregator SourceLayer = "aggregator"
	SourceLayerFeed       SourceLayer = "feed"
)

// SourceHealth is a source's state after its latest check.
type SourceHealth string

const (
	SourceHealthOK         SourceHealth = "ok"
	SourceHealthFailing    SourceHealth = "failing"
	SourceHealthNotChecked SourceHealth = "not_checked"
	SourceHealthOff        SourceHealth = "off"
)

// SourceField is one setting or credential a source type asks for.
type SourceField struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Placeholder string `json:"placeholder"`
	Help        string `json:"help"`
	Required    bool   `json:"required"`
}

// SourceType is a kind of source the user can add.
type SourceType struct {
	Kind        SourceKind  `json:"kind"`
	Label       string      `json:"label"`
	Description string      `json:"description"`
	Layer       SourceLayer `json:"layer"`
	// Multiple is true when the user can add many, such as one board per
	// company. Other types can be added once.
	Multiple         bool          `json:"multiple"`
	ConfigFields     []SourceField `json:"configFields"`
	CredentialFields []SourceField `json:"credentialFields"`
	// SignupURL is where to get a key; empty when none is needed.
	SignupURL string `json:"signupUrl"`
}

// Source is one source the user added. Credentials are never returned: only
// whether they are saved.
type Source struct {
	ID      int64             `json:"id"`
	Kind    SourceKind        `json:"kind"`
	Name    string            `json:"name"`
	Enabled bool              `json:"enabled"`
	Config  map[string]string `json:"config"`
	// PrivateParts lists the config fields whose private part (a token
	// after "?" in a private feed's address) is saved in the credential
	// store. Config shows those addresses without it.
	PrivateParts []string `json:"privateParts"`
	// NeedsCredentials is true when the type has required credentials;
	// HasCredentials is true when all of them are saved.
	NeedsCredentials bool         `json:"needsCredentials"`
	HasCredentials   bool         `json:"hasCredentials"`
	Health           SourceHealth `json:"health"`
	// LastCheckedAt and NextCheckAt are RFC 3339 times, or "" if none.
	LastCheckedAt string `json:"lastCheckedAt"`
	NextCheckAt   string `json:"nextCheckAt"`
	LastError     string `json:"lastError"`
	// LastFetched is how many postings the latest successful check returned.
	LastFetched int `json:"lastFetched"`
}

// SourceFailure is one failing source, for the failure banner.
type SourceFailure struct {
	SourceID int64  `json:"sourceId"`
	Name     string `json:"name"`
	Error    string `json:"error"`
	// Since is when the latest failed check finished (RFC 3339).
	Since string `json:"since"`
}

// SourceHealthEvent is the data of EventSourceHealth.
type SourceHealthEvent struct {
	SourceID int64  `json:"sourceId"`
	Name     string `json:"name"`
	Failing  bool   `json:"failing"`
	Error    string `json:"error"`
}

// SourceCheckedEvent is the data of EventSourceChecked.
type SourceCheckedEvent struct {
	SourceID int64 `json:"sourceId"`
	OK       bool  `json:"ok"`
	// NewPostings is how many postings this check found for the first time.
	NewPostings int `json:"newPostings"`
}

// CheckingPausedEvent is the data of EventCheckingPaused.
type CheckingPausedEvent struct {
	Paused bool `json:"paused"`
}

// NewPostingsEvent is the data of EventNewPostings.
type NewPostingsEvent struct {
	Count int `json:"count"`
}

// SourceService manages sources and their checks.
type SourceService struct {
	q        *store.Queries
	registry *sources.Registry
	poller   *poller.Poller
	secrets  secrets.Store
	emit     Emitter
	// writes is held for reading by every call that saves a source and
	// its secrets in separate steps, and for writing by "Remove all my
	// data" (SourceEraseHook), so the two never interleave.
	writes sync.RWMutex
	// pause keeps each pause change and its event together, so events
	// arrive in the order the changes were saved and the last one always
	// matches the saved state.
	pause sync.Mutex
}

// NewSourceService returns the service. It also routes the poller's reports
// to frontend events through emit. The caller starts the poller.
func NewSourceService(db *sql.DB, registry *sources.Registry, p *poller.Poller, sec secrets.Store, emit Emitter) *SourceService {
	p.OnHealth = func(h poller.HealthChange) {
		emit(EventSourceHealth, SourceHealthEvent{SourceID: h.SourceID, Name: h.Name, Failing: h.Failing, Error: h.Error})
	}
	p.OnNew = func(n int) { emit(EventNewPostings, NewPostingsEvent{Count: n}) }
	p.OnChecked = func(o poller.Outcome) {
		emit(EventSourceChecked, SourceCheckedEvent{SourceID: o.SourceID, OK: o.OK, NewPostings: o.New})
	}
	return &SourceService{q: store.New(db), registry: registry, poller: p, secrets: sec, emit: emit}
}

// SourceTypes lists every type of source the user can add.
func (s *SourceService) SourceTypes() []SourceType {
	var out []SourceType
	for _, info := range s.registry.Infos() {
		out = append(out, SourceType{
			Kind: SourceKind(info.Kind), Label: info.Label, Description: info.Description,
			Layer: SourceLayer(info.Layer), Multiple: info.Multiple,
			ConfigFields: fields(info.ConfigFields), CredentialFields: fields(info.CredentialFields),
			SignupURL: info.SignupURL,
		})
	}
	return out
}

// ListSources returns every added source with its health.
func (s *SourceService) ListSources(ctx context.Context) ([]Source, error) {
	rows, err := s.q.ListSources(ctx)
	if err != nil {
		return nil, fmt.Errorf("list sources: %w", err)
	}
	out := []Source{}
	for _, r := range rows {
		if sources.Kind(r.Kind) == sources.KindLink {
			continue
		}
		src, err := s.view(ctx, r)
		if err != nil {
			return nil, err
		}
		out = append(out, src)
	}
	return out, nil
}

// AddSource adds a source of the given kind and checks it right away.
func (s *SourceService) AddSource(ctx context.Context, kind SourceKind, config map[string]string) (Source, error) {
	s.writes.RLock()
	defer s.writes.RUnlock()
	a, ok := s.registry.Get(sources.Kind(kind))
	if !ok {
		return Source{}, fmt.Errorf("unknown source type %q", kind)
	}
	cfg, name, err := a.Validate(config)
	if err != nil {
		return Source{}, err
	}
	rows, err := s.q.ListSources(ctx)
	if err != nil {
		return Source{}, fmt.Errorf("list sources: %w", err)
	}
	for _, r := range rows {
		if r.Kind != string(kind) {
			continue
		}
		if !a.Info().Multiple {
			return Source{}, fmt.Errorf("%s is already added; edit it instead", a.Info().Label)
		}
		// Compare whole settings, private parts included: two private
		// feeds can share an address and differ only in their token.
		same, err := s.sameConfig(ctx, r, a.Info(), cfg)
		if err != nil {
			return Source{}, err
		}
		if same {
			return Source{}, fmt.Errorf("%s is already added", name)
		}
	}
	public, private := splitPrivate(a.Info(), cfg)
	for f := range private {
		public[poller.PrivateMarkKey(f)] = poller.NewPrivateMark()
	}
	raw, err := json.Marshal(public)
	if err != nil {
		return Source{}, fmt.Errorf("encode source settings: %w", err)
	}
	// The source starts off, so the poller leaves it alone until its
	// secrets are in place.
	row, err := s.q.CreateSource(ctx, store.CreateSourceParams{
		Kind: string(kind), Name: name, Enabled: 0, Config: string(raw), CreatedAt: dbtime.Format(nowFunc()),
	})
	if err != nil {
		return Source{}, fmt.Errorf("save source: %w", err)
	}
	if err := s.saveNewSecrets(ctx, row.ID, private); err != nil {
		// Without its secrets the source would fetch with the wrong ones:
		// take it back out.
		if derr := s.q.DeleteSource(ctx, row.ID); derr != nil {
			return Source{}, fmt.Errorf("%w (and remove the half-added source: %v)", err, derr)
		}
		return Source{}, err
	}
	if err := s.q.SetSourceEnabled(ctx, store.SetSourceEnabledParams{Enabled: 1, ID: row.ID}); err != nil {
		return Source{}, fmt.Errorf("switch on source %d: %w", row.ID, err)
	}
	row.Enabled = 1
	s.poller.Wake()
	return s.view(ctx, row)
}

// saveNewSecrets clears every credential and private part name a source
// with a new id may have, of any source type (ids are reused, and a secret
// left by an older source must never reach a new one), then saves the
// new source's private parts.
func (s *SourceService) saveNewSecrets(ctx context.Context, id int64, private map[string]string) error {
	for _, name := range sourceSecretNames(s.registry, id) {
		if err := s.secrets.Delete(ctx, name); err != nil && !errors.Is(err, secrets.ErrNotFound) {
			return fmt.Errorf("clear old keys for the new source: %w", err)
		}
	}
	for f, v := range private {
		if err := s.secrets.Set(ctx, poller.PrivatePartName(id, f), v); err != nil {
			return fmt.Errorf("save the private part of the address: %w", err)
		}
	}
	return nil
}

// SourceEraseHook keeps source edits that save secrets waiting while "Remove
// all my data" runs, and waits for running ones before it starts. Once the
// data is gone it reports that checking is no longer paused.
func SourceEraseHook(s *SourceService) EraseHook {
	return EraseHook{Name: "sources", Hold: func(context.Context) func() {
		s.writes.Lock()
		return s.writes.Unlock
	}, Reset: func(ctx context.Context) error {
		// Emptying the settings resumed checking: say so to the tray and
		// any screen showing it.
		paused, err := s.poller.Paused(ctx)
		if err != nil {
			return err
		}
		s.emit(EventCheckingPaused, CheckingPausedEvent{Paused: paused})
		return nil
	}}
}

// splitPrivate returns cfg with the private part of each private URL field
// taken off, and those parts by field. Fields without one are left out.
func splitPrivate(info sources.Info, cfg sources.Config) (sources.Config, map[string]string) {
	public := make(sources.Config, len(cfg))
	for k, v := range cfg {
		public[k] = v
	}
	private := map[string]string{}
	for _, f := range info.PrivateURLFields {
		pub, priv := sources.SplitPrivateURL(public[f])
		public[f] = pub
		if priv != "" {
			private[f] = priv
		}
	}
	return public, private
}

// sameConfig reports whether an existing source has exactly cfg, private
// parts included.
func (s *SourceService) sameConfig(ctx context.Context, r store.Source, info sources.Info, cfg sources.Config) (bool, error) {
	var have sources.Config
	if err := json.Unmarshal([]byte(r.Config), &have); err != nil {
		return false, fmt.Errorf("read settings of source %d: %w", r.ID, err)
	}
	have, err := poller.WithPrivateParts(ctx, s.secrets, r.ID, info, have)
	if err != nil {
		return false, err
	}
	return maps.Equal(have, cfg), nil
}

// UpdateSource changes a source's settings and checks it again soon.
func (s *SourceService) UpdateSource(ctx context.Context, id int64, config map[string]string) (Source, error) {
	s.writes.RLock()
	defer s.writes.RUnlock()
	row, a, err := s.get(ctx, id)
	if err != nil {
		return Source{}, err
	}
	cfg, name, err := a.Validate(config)
	if err != nil {
		return Source{}, err
	}
	var old sources.Config
	if err := json.Unmarshal([]byte(row.Config), &old); err != nil {
		return Source{}, fmt.Errorf("read settings of source %d: %w", id, err)
	}
	public, private := splitPrivate(a.Info(), cfg)
	for _, f := range a.Info().PrivateURLFields {
		switch {
		case private[f] != "":
			if err := s.secrets.Set(ctx, poller.PrivatePartName(id, f), private[f]); err != nil {
				return Source{}, fmt.Errorf("save the private part of the address: %w", err)
			}
			public[poller.PrivateMarkKey(f)] = poller.NewPrivateMark()
		case public[f] == old[f]:
			if m := old[poller.PrivateMarkKey(f)]; m != "" {
				public[poller.PrivateMarkKey(f)] = m
			} else if err := s.secrets.Delete(ctx, poller.PrivatePartName(id, f)); err != nil && !errors.Is(err, secrets.ErrNotFound) {
				// Unmarked, a saved part is not this address's.
				return Source{}, fmt.Errorf("remove a stray private part of the address: %w", err)
			}
		default:
			// A new address without a private part: the old token
			// belonged to the old address.
			if err := s.secrets.Delete(ctx, poller.PrivatePartName(id, f)); err != nil {
				return Source{}, fmt.Errorf("remove the old private part of the address: %w", err)
			}
		}
		// The same address with nothing after "?" keeps its saved part, as
		// a blank key field keeps a saved key.
	}
	raw, err := json.Marshal(public)
	if err != nil {
		return Source{}, fmt.Errorf("encode source settings: %w", err)
	}
	if err := s.q.UpdateSourceConfig(ctx, store.UpdateSourceConfigParams{Name: name, Config: string(raw), ID: id}); err != nil {
		return Source{}, fmt.Errorf("save source settings: %w", err)
	}
	if err := s.checkSoon(ctx, row); err != nil {
		return Source{}, err
	}
	return s.reload(ctx, id)
}

// SetSourceEnabled turns a source on or off. A source that is off is never
// checked and never shows in the failure banner.
func (s *SourceService) SetSourceEnabled(ctx context.Context, id int64, enabled bool) (Source, error) {
	row, _, err := s.get(ctx, id)
	if err != nil {
		return Source{}, err
	}
	if err := s.q.SetSourceEnabled(ctx, store.SetSourceEnabledParams{Enabled: boolInt(enabled), ID: id}); err != nil {
		return Source{}, fmt.Errorf("switch source %d: %w", id, err)
	}
	if enabled {
		if err := s.checkSoon(ctx, row); err != nil {
			return Source{}, err
		}
	}
	return s.reload(ctx, id)
}

// RemoveSource deletes a source and its saved credentials. Postings it found
// are kept.
func (s *SourceService) RemoveSource(ctx context.Context, id int64) error {
	s.writes.RLock()
	defer s.writes.RUnlock()
	_, a, err := s.get(ctx, id)
	if err != nil {
		return err
	}
	for _, f := range a.Info().CredentialFields {
		if err := s.secrets.Delete(ctx, poller.SecretName(id, f.Key)); err != nil {
			return fmt.Errorf("remove %s: %w", f.Label, err)
		}
	}
	for _, f := range a.Info().PrivateURLFields {
		if err := s.secrets.Delete(ctx, poller.PrivatePartName(id, f)); err != nil {
			return fmt.Errorf("remove the private part of the address: %w", err)
		}
	}
	if err := s.q.DeleteSource(ctx, id); err != nil {
		return fmt.Errorf("remove source %d: %w", id, err)
	}
	return nil
}

// SetSourceCredentials saves a source's keys in the OS credential store.
// Blank values leave a saved key unchanged.
func (s *SourceService) SetSourceCredentials(ctx context.Context, id int64, values map[string]string) (Source, error) {
	s.writes.RLock()
	defer s.writes.RUnlock()
	row, a, err := s.get(ctx, id)
	if err != nil {
		return Source{}, err
	}
	known := map[string]bool{}
	for _, f := range a.Info().CredentialFields {
		known[f.Key] = true
	}
	for k, v := range values {
		if !known[k] {
			return Source{}, fmt.Errorf("%s has no credential called %q", a.Info().Label, k)
		}
		if v == "" {
			continue
		}
		if err := s.secrets.Set(ctx, poller.SecretName(id, k), v); err != nil {
			return Source{}, fmt.Errorf("save credential: %w", err)
		}
	}
	if err := s.checkSoon(ctx, row); err != nil {
		return Source{}, err
	}
	return s.reload(ctx, id)
}

// ClearSourceCredentials removes a source's saved keys.
func (s *SourceService) ClearSourceCredentials(ctx context.Context, id int64) (Source, error) {
	s.writes.RLock()
	defer s.writes.RUnlock()
	_, a, err := s.get(ctx, id)
	if err != nil {
		return Source{}, err
	}
	for _, f := range a.Info().CredentialFields {
		if err := s.secrets.Delete(ctx, poller.SecretName(id, f.Key)); err != nil {
			return Source{}, fmt.Errorf("remove %s: %w", f.Label, err)
		}
	}
	return s.reload(ctx, id)
}

// CheckSource checks one source now and returns it with its new health. This
// is the Sources screen's retry.
func (s *SourceService) CheckSource(ctx context.Context, id int64) (Source, error) {
	if _, _, err := s.get(ctx, id); err != nil {
		return Source{}, err
	}
	if _, err := s.poller.RunSource(ctx, id); err != nil && !errors.Is(err, poller.ErrAlreadyRunning) {
		return Source{}, fmt.Errorf("check source: %w", err)
	}
	return s.reload(ctx, id)
}

// CheckAllSources asks every enabled source to be checked now, in the
// background. It checks them even while checking is paused, and leaves the
// pause on.
func (s *SourceService) CheckAllSources(ctx context.Context) error {
	return s.poller.CheckNow(ctx)
}

// GetCheckingPaused reports whether background checking is paused.
func (s *SourceService) GetCheckingPaused(ctx context.Context) (bool, error) {
	return s.poller.Paused(ctx)
}

// SetCheckingPaused pauses or resumes the background checks of every source.
// The choice is kept across restarts. Resuming checks the sources that fell
// due while paused at once. "Check now" and a single source's retry still
// work while paused. Every change fires EventCheckingPaused.
func (s *SourceService) SetCheckingPaused(ctx context.Context, paused bool) error {
	s.writes.RLock()
	defer s.writes.RUnlock()
	s.pause.Lock()
	defer s.pause.Unlock()
	if err := s.poller.SetPaused(ctx, paused); err != nil {
		return err
	}
	s.emit(EventCheckingPaused, CheckingPausedEvent{Paused: paused})
	return nil
}

// FailingSources lists enabled sources whose latest check failed, for the
// failure banner.
func (s *SourceService) FailingSources(ctx context.Context) ([]SourceFailure, error) {
	all, err := s.ListSources(ctx)
	if err != nil {
		return nil, err
	}
	out := []SourceFailure{}
	for _, src := range all {
		if src.Health == SourceHealthFailing {
			out = append(out, SourceFailure{SourceID: src.ID, Name: src.Name, Error: src.LastError, Since: src.LastCheckedAt})
		}
	}
	return out, nil
}

func (s *SourceService) get(ctx context.Context, id int64) (store.Source, sources.Adapter, error) {
	row, err := s.q.GetSource(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return store.Source{}, nil, fmt.Errorf("source %d not found", id)
	}
	if err != nil {
		return store.Source{}, nil, fmt.Errorf("read source %d: %w", id, err)
	}
	a, ok := s.registry.Get(sources.Kind(row.Kind))
	if !ok || sources.Kind(row.Kind) == sources.KindLink {
		return store.Source{}, nil, fmt.Errorf("source %d cannot be changed here", id)
	}
	return row, a, nil
}

func (s *SourceService) reload(ctx context.Context, id int64) (Source, error) {
	row, err := s.q.GetSource(ctx, id)
	if err != nil {
		return Source{}, fmt.Errorf("read source %d: %w", id, err)
	}
	return s.view(ctx, row)
}

// checkSoon makes a source due now and wakes the poller.
func (s *SourceService) checkSoon(ctx context.Context, row store.Source) error {
	if err := s.q.SetSourceSchedule(ctx, store.SetSourceScheduleParams{
		NextRunAt: sql.NullString{}, ConsecutiveFailures: 0, ID: row.ID,
	}); err != nil {
		return fmt.Errorf("schedule source %d: %w", row.ID, err)
	}
	s.poller.Wake()
	return nil
}

func (s *SourceService) view(ctx context.Context, r store.Source) (Source, error) {
	out := Source{ID: r.ID, Kind: SourceKind(r.Kind), Name: r.Name, Enabled: r.Enabled == 1, Config: map[string]string{}, PrivateParts: []string{}}
	if err := json.Unmarshal([]byte(r.Config), &out.Config); err != nil {
		return Source{}, fmt.Errorf("read settings of source %d: %w", r.ID, err)
	}
	if r.NextRunAt.Valid {
		out.NextCheckAt = rfc3339(r.NextRunAt.String)
	}
	if a, ok := s.registry.Get(sources.Kind(r.Kind)); ok {
		for _, f := range a.Info().PrivateURLFields {
			marked := out.Config[poller.PrivateMarkKey(f)] != ""
			delete(out.Config, poller.PrivateMarkKey(f))
			if !marked {
				// A saved part without the mark is not this source's.
				continue
			}
			if _, err := s.secrets.Get(ctx, poller.PrivatePartName(r.ID, f)); err == nil {
				out.PrivateParts = append(out.PrivateParts, f)
			} else if !errors.Is(err, secrets.ErrNotFound) {
				return Source{}, fmt.Errorf("read credential store: %w", err)
			}
		}
		has := true
		for _, f := range a.Info().CredentialFields {
			if !f.Required {
				continue
			}
			out.NeedsCredentials = true
			if _, err := s.secrets.Get(ctx, poller.SecretName(r.ID, f.Key)); err != nil {
				if !errors.Is(err, secrets.ErrNotFound) {
					return Source{}, fmt.Errorf("read credential store: %w", err)
				}
				has = false
			}
		}
		out.HasCredentials = out.NeedsCredentials && has
	}

	run, err := s.q.LatestSourceRun(ctx, r.ID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		out.Health = SourceHealthNotChecked
	case err != nil:
		return Source{}, fmt.Errorf("read last check of source %d: %w", r.ID, err)
	default:
		out.LastCheckedAt = rfc3339(run.FinishedAt)
		if run.Ok == 1 {
			out.Health = SourceHealthOK
			out.LastFetched = int(run.Fetched)
		} else {
			out.Health = SourceHealthFailing
			out.LastError = run.Error
		}
	}
	if !out.Enabled {
		out.Health = SourceHealthOff
	}
	return out, nil
}

func fields(in []sources.Field) []SourceField {
	out := []SourceField{}
	for _, f := range in {
		out = append(out, SourceField{Key: f.Key, Label: f.Label, Placeholder: f.Placeholder, Help: f.Help, Required: f.Required})
	}
	return out
}

// rfc3339 converts a stored time to RFC 3339 for the frontend.
func rfc3339(stored string) string {
	t, err := dbtime.Parse(stored)
	if err != nil {
		return ""
	}
	return t.Format("2006-01-02T15:04:05Z07:00")
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
