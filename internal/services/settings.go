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

// RemoveAllData deletes everything Zelverra stored: every posting, rule,
// source, AI slot, setting and personal file, and every key and secret in
// the system's credential store. The app is then as on first run; reload
// to the start screen when it returns.
//
// Background work is stopped first and waited for, so nothing old is
// written back; the database is emptied in one transaction; secrets are
// deleted after it commits; then every part forgets what it kept in memory
// and starts again. When deleting a secret fails, the data is still gone
// and the error says so; running it again finishes the job.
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

	names, err := s.secretNames(ctx)
	if err != nil {
		return fmt.Errorf("remove all your data: %w", err)
	}
	if err := s.eraseDatabase(ctx); err != nil {
		return fmt.Errorf("remove all your data: %w", err)
	}

	// The data is gone: finish even if the caller gives up waiting.
	ctx = context.WithoutCancel(ctx)
	var errs []error
	if err := s.eraseSecrets(ctx, names); err != nil {
		errs = append(errs, err)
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

// secretNames lists the credential-store names the data points to: every
// credential and private feed part a source may have (of any source type,
// in case a source's type is unknown to this version), every AI slot key
// and the personal data key. DeleteAll removes the rest.
func (s *SettingsService) secretNames(ctx context.Context) ([]string, error) {
	names := []string{vault.KeyName}
	srcs, err := s.q.ListSources(ctx)
	if err != nil {
		return nil, fmt.Errorf("list sources: %w", err)
	}
	var infos []sources.Info
	if s.registry != nil {
		infos = s.registry.Infos()
	}
	for _, src := range srcs {
		for _, info := range infos {
			for _, f := range info.CredentialFields {
				names = append(names, poller.SecretName(src.ID, f.Key))
			}
			for _, f := range info.PrivateURLFields {
				names = append(names, poller.PrivatePartName(src.ID, f))
			}
		}
	}
	slots, err := s.q.ListSlots(ctx)
	if err != nil {
		return nil, fmt.Errorf("list AI slots: %w", err)
	}
	for _, sl := range slots {
		names = append(names, ai.SlotKeyName(sl.ID))
	}
	slices.Sort(names)
	return slices.Compact(names), nil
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
