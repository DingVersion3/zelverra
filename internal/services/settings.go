// Package services holds the Go services the frontend calls. Wails generates
// a TypeScript function for each exported method and a type for each struct.
package services

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"sync"

	"github.com/DingVersion3/zelverra/internal/ai"
	"github.com/DingVersion3/zelverra/internal/db"
	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/dbtime"
	"github.com/DingVersion3/zelverra/internal/poller"
	"github.com/DingVersion3/zelverra/internal/secrets"
	"github.com/DingVersion3/zelverra/internal/sources"
	"github.com/DingVersion3/zelverra/internal/vault"
)

// Theme is the user's colour scheme choice.
type Theme string

const (
	ThemeSystem Theme = "system"
	ThemeLight  Theme = "light"
	ThemeDark   Theme = "dark"
)

const themeKey = "appearance.theme"

// SettingsService reads and saves non-personal settings, and removes all
// data.
type SettingsService struct {
	db       *sql.DB
	q        *store.Queries
	secrets  secrets.Store
	registry *sources.Registry
	hooks    []EraseHook
	eraseMu  sync.Mutex // one RemoveAllData at a time

	// Rescore, when set, is called after the ghost age threshold changes,
	// so ghost scores follow it. It must not block.
	Rescore func()
}

// NewSettingsService returns the service. RemoveAllData deletes the
// secrets in sec, finding source credentials through registry, and takes
// every part of the app that runs work or keeps state through hooks: they
// are held in the order given and released in reverse.
func NewSettingsService(conn *sql.DB, sec secrets.Store, registry *sources.Registry, hooks ...EraseHook) *SettingsService {
	return &SettingsService{db: conn, q: store.New(conn), secrets: sec, registry: registry, hooks: hooks}
}

// GetTheme returns the saved theme, or ThemeSystem if none is saved.
func (s *SettingsService) GetTheme(ctx context.Context) (Theme, error) {
	v, err := s.q.GetSetting(ctx, themeKey)
	if errors.Is(err, sql.ErrNoRows) {
		return ThemeSystem, nil
	}
	if err != nil {
		return "", fmt.Errorf("read theme: %w", err)
	}
	return Theme(v), nil
}

// SetTheme saves the theme. It must be "system", "light" or "dark".
func (s *SettingsService) SetTheme(ctx context.Context, theme Theme) error {
	switch theme {
	case ThemeSystem, ThemeLight, ThemeDark:
	default:
		return fmt.Errorf("unknown theme %q", theme)
	}
	if err := s.q.UpsertSetting(ctx, store.UpsertSettingParams{Key: themeKey, Value: string(theme)}); err != nil {
		return fmt.Errorf("save theme: %w", err)
	}
	return nil
}

const pageSizeKey = "postings.page_size"

// PostingsPageSizes are the page sizes the postings list offers.
var PostingsPageSizes = []int{25, 50, 100}

// DefaultPostingsPageSize is used until the user picks one.
const DefaultPostingsPageSize = 25

// GetPostingsPageSize returns how many postings the list shows a page:
// 25, 50 or 100, and 25 until the user picks.
func (s *SettingsService) GetPostingsPageSize(ctx context.Context) (int, error) {
	v, err := s.q.GetSetting(ctx, pageSizeKey)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultPostingsPageSize, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read postings page size: %w", err)
	}
	n, err := strconv.Atoi(v)
	if err != nil || !slices.Contains(PostingsPageSizes, n) {
		return DefaultPostingsPageSize, nil
	}
	return n, nil
}

// SetPostingsPageSize saves the postings list's page size: 25, 50 or 100.
func (s *SettingsService) SetPostingsPageSize(ctx context.Context, size int) error {
	if !slices.Contains(PostingsPageSizes, size) {
		return fmt.Errorf("the page size must be 25, 50 or 100, not %d", size)
	}
	if err := s.q.UpsertSetting(ctx, store.UpsertSettingParams{Key: pageSizeKey, Value: strconv.Itoa(size)}); err != nil {
		return fmt.Errorf("save postings page size: %w", err)
	}
	return nil
}

const noResponseKey = "tracking.no_response_days"

// DefaultNoResponseDays is the no-response window until the user picks.
const DefaultNoResponseDays = 21

// MinNoResponseDays and MaxNoResponseDays bound the no-response window.
const (
	MinNoResponseDays = 14
	MaxNoResponseDays = 30
)

// GetNoResponseDays returns how many days an applied job waits with
// nothing logged before the tracker suggests no response: 14 to 30, and 21
// until the user picks.
func (s *SettingsService) GetNoResponseDays(ctx context.Context) (int, error) {
	v, err := s.q.GetSetting(ctx, noResponseKey)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultNoResponseDays, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read no-response window: %w", err)
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < MinNoResponseDays || n > MaxNoResponseDays {
		return DefaultNoResponseDays, nil
	}
	return n, nil
}

// SetNoResponseDays saves the no-response window: 14 to 30 days.
func (s *SettingsService) SetNoResponseDays(ctx context.Context, days int) error {
	if days < MinNoResponseDays || days > MaxNoResponseDays {
		return fmt.Errorf("the no-response window must be %d to %d days, not %d", MinNoResponseDays, MaxNoResponseDays, days)
	}
	if err := s.q.UpsertSetting(ctx, store.UpsertSettingParams{Key: noResponseKey, Value: strconv.Itoa(days)}); err != nil {
		return fmt.Errorf("save no-response window: %w", err)
	}
	return nil
}

const ghostAgeKey = "ghost.age_days"

// GhostAgeOptions are the ghost age thresholds the user can pick, in days.
var GhostAgeOptions = []int{30, 60, 90}

// DefaultGhostAgeDays is the ghost age threshold until there is enough
// history to tune it.
const DefaultGhostAgeDays = 60

// GhostTuneMinClosed is how many closed postings the history needs before
// the ghost age threshold tunes itself.
const GhostTuneMinClosed = 30

// GhostAgeSetting is the ghost age threshold: how long a posting is open
// before its age counts as a ghost signal.
type GhostAgeSetting struct {
	// Days is the threshold in effect: the user's choice when they made
	// one, otherwise TunedDays.
	Days int `json:"days"`
	// Chosen is true when the user picked Days; false means "Let Zelverra
	// choose".
	Chosen bool `json:"chosen"`
	// TunedDays is what Zelverra picks from history: once GhostTuneMinClosed
	// postings have closed, the 75th percentile of how long they stayed
	// open, rounded to 30, 60 or 90; until then 60.
	TunedDays int `json:"tunedDays"`
	// Tuned is true when TunedDays comes from history, not the default.
	Tuned bool `json:"tuned"`
}

// GetGhostAgeDays returns the ghost age threshold in effect, whether the
// user chose it, and what Zelverra would choose from history.
func (s *SettingsService) GetGhostAgeDays(ctx context.Context) (GhostAgeSetting, error) {
	tuned, ok, err := s.tunedGhostAgeDays(ctx)
	if err != nil {
		return GhostAgeSetting{}, err
	}
	out := GhostAgeSetting{Days: tuned, TunedDays: tuned, Tuned: ok}
	v, err := s.q.GetSetting(ctx, ghostAgeKey)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return GhostAgeSetting{}, fmt.Errorf("read ghost age threshold: %w", err)
	}
	if n, err := strconv.Atoi(v); err == nil && slices.Contains(GhostAgeOptions, n) {
		out.Days, out.Chosen = n, true
	}
	return out, nil
}

// SetGhostAgeDays saves the ghost age threshold: 30, 60 or 90 days, or 0
// to let Zelverra choose from history.
func (s *SettingsService) SetGhostAgeDays(ctx context.Context, days int) error {
	if days == 0 {
		if err := s.q.DeleteSetting(ctx, ghostAgeKey); err != nil {
			return fmt.Errorf("let Zelverra choose the ghost age threshold: %w", err)
		}
		s.rescore()
		return nil
	}
	if !slices.Contains(GhostAgeOptions, days) {
		return fmt.Errorf("the ghost age threshold must be 30, 60 or 90 days, not %d", days)
	}
	if err := s.q.UpsertSetting(ctx, store.UpsertSettingParams{Key: ghostAgeKey, Value: strconv.Itoa(days)}); err != nil {
		return fmt.Errorf("save ghost age threshold: %w", err)
	}
	s.rescore()
	return nil
}

func (s *SettingsService) rescore() {
	if s.Rescore != nil {
		s.Rescore()
	}
}

// tunedGhostAgeDays picks the ghost age threshold from history: with at
// least GhostTuneMinClosed closed postings whose times read, the 75th
// percentile (nearest rank) of how many days they stayed open, rounded to
// the nearest of 30, 60 and 90; otherwise DefaultGhostAgeDays and ok false.
func (s *SettingsService) tunedGhostAgeDays(ctx context.Context) (days int, ok bool, err error) {
	spans, err := s.q.ListClosedPostingSpans(ctx)
	if err != nil {
		return 0, false, fmt.Errorf("read how long closed postings stayed open: %w", err)
	}
	// A span whose times do not read (a date a source sent that the stored
	// layout cannot hold) is left out, as ghost scoring leaves such a
	// posting out, so one bad row never stops the threshold from being
	// read.
	open := make([]float64, 0, len(spans))
	for _, sp := range spans {
		from, err := dbtime.Parse(sp.OpenedAt)
		if err != nil {
			continue
		}
		to, err := dbtime.Parse(sp.ClosedAt.String)
		if err != nil {
			continue
		}
		open = append(open, max(to.Sub(from).Hours()/24, 0))
	}
	if len(open) < GhostTuneMinClosed {
		return DefaultGhostAgeDays, false, nil
	}
	slices.Sort(open)
	p75 := open[(len(open)*3+3)/4-1] // nearest rank: ceil(0.75 n), from 1
	switch {
	case p75 < 45:
		return 30, true, nil
	case p75 < 75:
		return 60, true, nil
	default:
		return 90, true, nil
	}
}

// eraseSecretsPendingKey is the setting that says "Remove all my data"
// emptied the database but has not yet deleted every secret. It is saved
// in the same transaction that empties the database and removed only once
// the secrets are gone, so a failure or a crash in between is finished by
// FinishRemoveAllData at the next start.
const eraseSecretsPendingKey = "erase.secrets_pending"

// RemoveAllData deletes everything Zelverra stored: every posting, rule,
// source, AI slot, setting and personal file, and every key and secret in
// the system's credential store. The app is then as on first run; reload
// to the start screen when it returns.
//
// Background work is stopped first and waited for, so nothing old is
// written back; the database is emptied in one transaction; secrets are
// deleted after it commits; then every part forgets what it kept in memory
// and starts again. When deleting a secret fails, the data is still gone
// and the error says so; running it again, or the next start, finishes
// the job.
func (s *SettingsService) RemoveAllData(ctx context.Context) error {
	if s.db == nil || s.secrets == nil {
		return errors.New("removing all data is not available")
	}
	s.eraseMu.Lock()
	defer s.eraseMu.Unlock()

	var releases []func()
	defer func() {
		for i := len(releases) - 1; i >= 0; i-- {
			releases[i]()
		}
	}()
	for _, h := range s.hooks {
		if h.Hold != nil {
			if release := h.Hold(ctx); release != nil {
				releases = append(releases, release)
			}
		}
	}

	names, err := secretNames(ctx, s.q, s.registry)
	if err != nil {
		return fmt.Errorf("remove all your data: %w", err)
	}
	names = append(names, vault.KeyName)
	if err := s.eraseDatabase(ctx); err != nil {
		return fmt.Errorf("remove all your data: %w", err)
	}

	// The data is gone: finish even if the caller gives up waiting.
	ctx = context.WithoutCancel(ctx)
	var errs []error
	if err := s.eraseSecrets(ctx, names); err != nil {
		errs = append(errs, err)
	} else if err := s.q.DeleteSetting(ctx, eraseSecretsPendingKey); err != nil {
		errs = append(errs, fmt.Errorf("clear the note that saved keys are left: %w", err))
	}
	for _, h := range s.hooks {
		if h.Reset != nil {
			if err := h.Reset(ctx); err != nil {
				errs = append(errs, fmt.Errorf("start %s again: %w", h.Name, err))
			}
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("your data was removed, but: %w", errors.Join(errs...))
	}
	return nil
}

// FinishRemoveAllData finishes a "Remove all my data" that emptied the
// database but did not delete every secret, because deleting one failed or
// the app stopped in between. Run it at startup, once the database and the
// credential store are open and before anything reads either; it does
// nothing when no erase is pending. It is not a service method: the
// frontend never calls it.
//
// Every Zelverra secret is deleted except those the data saved since the
// erase points to (sources and AI slots added since clear their names
// before saving, and a personal data key is kept only when its check was
// saved after the erase): those are read first and saved again. Errors
// never name a secret or hold its value.
func FinishRemoveAllData(ctx context.Context, conn *sql.DB, sec secrets.Store, registry *sources.Registry) error {
	q := store.New(conn)
	if _, err := q.GetSetting(ctx, eraseSecretsPendingKey); errors.Is(err, sql.ErrNoRows) {
		return nil
	} else if err != nil {
		return fmt.Errorf("finish removing all your data: %w", err)
	}
	names, err := secretNames(ctx, q, registry)
	if err != nil {
		return fmt.Errorf("finish removing all your data: %w", err)
	}
	if _, err := q.GetSetting(ctx, keyCheckSetting); err == nil {
		names = append(names, vault.KeyName)
	} else if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("finish removing all your data: read the personal data key check: %w", err)
	}
	keep := map[string]string{}
	for _, name := range names {
		v, err := sec.Get(ctx, name)
		if errors.Is(err, secrets.ErrNotFound) {
			continue
		}
		if err != nil {
			// The store's error can name the secret: leave it out.
			return errors.New("finish removing all your data: a key saved since could not be read from your system's credential store")
		}
		keep[name] = v
	}
	if err := sec.DeleteAll(ctx); err != nil {
		return fmt.Errorf("finish removing all your data: remove the saved keys from your system's credential store: %w", err)
	}
	failed := 0
	for name, v := range keep {
		if err := sec.Set(ctx, name, v); err != nil {
			failed++
		}
	}
	if err := q.DeleteSetting(ctx, eraseSecretsPendingKey); err != nil {
		return fmt.Errorf("finish removing all your data: clear the note that saved keys are left: %w", err)
	}
	if failed > 0 {
		return fmt.Errorf("finish removing all your data: %d keys saved since could not be saved again; enter them again", failed)
	}
	return nil
}

// secretNames lists the credential-store names the data points to: every
// credential and private feed part a source may have (of any source type,
// in case a source's type is unknown to this version) and every AI slot
// key, and the email alerts' app password. The personal data key,
// vault.KeyName, is not listed. DeleteAll removes the rest.
func secretNames(ctx context.Context, q *store.Queries, registry *sources.Registry) ([]string, error) {
	var names []string
	srcs, err := q.ListSources(ctx)
	if err != nil {
		return nil, fmt.Errorf("list sources: %w", err)
	}
	for _, src := range srcs {
		names = append(names, sourceSecretNames(registry, src.ID)...)
	}
	slots, err := q.ListSlots(ctx)
	if err != nil {
		return nil, fmt.Errorf("list AI slots: %w", err)
	}
	for _, sl := range slots {
		names = append(names, ai.SlotKeyName(sl.ID))
	}
	switch st, err := q.GetAlertSettings(ctx); {
	case err == nil && st.HasPassword == 1:
		names = append(names, AlertPasswordName)
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return nil, fmt.Errorf("read email alert settings: %w", err)
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

// sourceSecretNames lists every credential and private feed part name a
// source with this id may have, of any source type in registry.
func sourceSecretNames(registry *sources.Registry, id int64) []string {
	if registry == nil {
		return nil
	}
	var names []string
	for _, info := range registry.Infos() {
		for _, f := range info.CredentialFields {
			names = append(names, poller.SecretName(id, f.Key))
		}
		for _, f := range info.PrivateURLFields {
			names = append(names, poller.PrivatePartName(id, f))
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// eraseDatabase empties every app table in one transaction, on one
// connection, which keeps every other database user waiting until it is
// done. Deleted rows are overwritten (secure_delete), and the file is then
// rebuilt and its write-ahead log emptied, so the old data does not linger
// in free pages.
func (s *SettingsService) eraseDatabase(ctx context.Context) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("open the database: %w", err)
	}
	defer conn.Close()
	var secure int
	if err := conn.QueryRowContext(ctx, "PRAGMA secure_delete").Scan(&secure); err != nil {
		return fmt.Errorf("read secure delete: %w", err)
	}
	if _, err := conn.ExecContext(ctx, "PRAGMA secure_delete = ON"); err != nil {
		return fmt.Errorf("turn on secure delete: %w", err)
	}
	defer func() {
		if _, err := conn.ExecContext(context.WithoutCancel(ctx), "PRAGMA secure_delete = "+strconv.Itoa(secure)); err != nil {
			log.Printf("remove all data: restore secure delete: %v", err)
		}
	}()

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback()
	if err := db.EraseAll(ctx, tx); err != nil {
		return err
	}
	// Committed with the erase: the secrets step is finished later if it
	// does not finish now.
	if err := s.q.WithTx(tx).UpsertSetting(ctx, store.UpsertSettingParams{Key: eraseSecretsPendingKey, Value: "true"}); err != nil {
		return fmt.Errorf("note that saved keys are left: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}

	// The rows are gone; these only tidy the file.
	ctx = context.WithoutCancel(ctx)
	if _, err := conn.ExecContext(ctx, "VACUUM"); err != nil {
		log.Printf("remove all data: compact the database: %v", err)
	}
	if _, err := conn.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		log.Printf("remove all data: empty the write-ahead log: %v", err)
	}
	return nil
}

// eraseSecrets deletes the named secrets and then every other Zelverra
// secret. Errors never name a secret or hold its value.
func (s *SettingsService) eraseSecrets(ctx context.Context, names []string) error {
	failed := 0
	var first error
	for _, name := range names {
		if err := s.secrets.Delete(ctx, name); err != nil && !errors.Is(err, secrets.ErrNotFound) {
			failed++
			if first == nil {
				first = err
			}
		}
	}
	if err := s.secrets.DeleteAll(ctx); err != nil {
		return fmt.Errorf("remove the saved keys from your system's credential store: %w", err)
	}
	if first != nil {
		return fmt.Errorf("remove %d saved keys from your system's credential store: %w", failed, first)
	}
	return nil
}
