// Package services holds the Go services the frontend calls. Wails generates
// a TypeScript function for each exported method and a type for each struct.
package services

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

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
