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
