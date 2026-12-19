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
	return NewSettingsService(conn, &memSecrets{m: map[string]string{}}, nil)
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

func TestPostingsPageSize(t *testing.T) {
	ctx := context.Background()
	s := newSettings(t)
	if n, err := s.GetPostingsPageSize(ctx); err != nil || n != 25 {
		t.Fatalf("default = %d, %v; want 25", n, err)
	}
	for _, size := range []int{50, 100, 25} {
		if err := s.SetPostingsPageSize(ctx, size); err != nil {
			t.Fatal(err)
		}
		if n, err := s.GetPostingsPageSize(ctx); err != nil || n != size {
			t.Errorf("after setting %d: %d, %v", size, n, err)
		}
	}
	for _, size := range []int{0, 10, 500, -25} {
		if err := s.SetPostingsPageSize(ctx, size); err == nil {
			t.Errorf("SetPostingsPageSize(%d) accepted", size)
		}
	}
	// A bad stored value reads as the default.
	if err := s.q.UpsertSetting(ctx, store.UpsertSettingParams{Key: pageSizeKey, Value: "7"}); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.GetPostingsPageSize(ctx); n != 25 {
		t.Errorf("stored 7 reads as %d", n)
	}
}
