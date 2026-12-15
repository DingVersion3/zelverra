package services

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/DingVersion3/zelverra/internal/db"
	"github.com/DingVersion3/zelverra/internal/db/store"
)

func newSettings(t *testing.T) *SettingsService {
	t.Helper()
	conn, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return NewSettingsService(store.New(conn))
}

func TestThemeDefaultsToSystem(t *testing.T) {
	got, err := newSettings(t).GetTheme(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got != ThemeSystem {
		t.Errorf("GetTheme = %q, want system", got)
	}
}

func TestSetThemeRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := newSettings(t)
	for _, theme := range []Theme{ThemeDark, ThemeLight, ThemeSystem} {
		if err := s.SetTheme(ctx, theme); err != nil {
			t.Fatalf("SetTheme(%s): %v", theme, err)
		}
		got, err := s.GetTheme(ctx)
		if err != nil || got != theme {
			t.Errorf("GetTheme = %q, %v; want %s", got, err, theme)
		}
	}
}

func TestSetThemeRejectsUnknown(t *testing.T) {
	if err := newSettings(t).SetTheme(context.Background(), Theme("purple")); err == nil {
		t.Error("SetTheme accepted an unknown theme")
	}
}
