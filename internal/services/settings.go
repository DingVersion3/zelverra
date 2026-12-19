// Package services holds the Go services the frontend calls. Wails generates
// a TypeScript function for each exported method and a type for each struct.
package services

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/DingVersion3/zelverra/internal/db/store"
)

// Theme is the user's colour scheme choice.
type Theme string

const (
	ThemeSystem Theme = "system"
	ThemeLight  Theme = "light"
	ThemeDark   Theme = "dark"
)

const themeKey = "appearance.theme"

// SettingsService reads and saves non-personal settings.
type SettingsService struct {
	q *store.Queries
}

func NewSettingsService(q *store.Queries) *SettingsService {
	return &SettingsService{q: q}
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
// Contract stub: it deletes nothing yet.
func (s *SettingsService) RemoveAllData(ctx context.Context) error { return nil }
