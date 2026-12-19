package desktop

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// fakeChecking stands in for the source service.
type fakeChecking struct {
	paused  bool
	checks  int
	readErr error
	setErr  error
}

func (f *fakeChecking) CheckAllSources(context.Context) error { f.checks++; return f.setErr }
func (f *fakeChecking) GetCheckingPaused(context.Context) (bool, error) {
	return f.paused, f.readErr
}
func (f *fakeChecking) SetCheckingPaused(_ context.Context, p bool) error {
	if f.setErr != nil {
		return f.setErr
	}
	f.paused = p
	return nil
}

func TestPauseLabel(t *testing.T) {
	if got := PauseLabel(false); got != "Pause checking" {
		t.Errorf("running: %q", got)
	}
	if got := PauseLabel(true); got != "Resume checking" {
		t.Errorf("paused: %q", got)
	}
}

// TestTrayMenuTogglePause: the item pauses and resumes in turn, and its
// label always says what the next click will do.
func TestTrayMenuTogglePause(t *testing.T) {
	ctx := context.Background()
	f := &fakeChecking{}
	var labels []string
	m := NewTrayMenu(f, func(l string) { labels = append(labels, l) })
	if err := m.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := m.TogglePause(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(labels, []string{TrayPause, TrayResume, TrayPause}) || f.paused {
		t.Errorf("labels = %v, paused = %v", labels, f.paused)
	}
	// Changed elsewhere (a screen, or "Remove all my data"): the event
	// updates the label, and the next click reads the saved state.
	f.paused = true
	m.PausedChanged(true)
	if err := m.TogglePause(ctx); err != nil {
		t.Fatal(err)
	}
	if f.paused || labels[len(labels)-1] != TrayPause {
		t.Errorf("after an outside pause, a click left paused = %v, label %q", f.paused, labels[len(labels)-1])
	}
}

// TestTrayMenuErrors: a failed read or save leaves the label alone and
// says which action failed.
func TestTrayMenuErrors(t *testing.T) {
	ctx := context.Background()
	f := &fakeChecking{readErr: errors.New("database is locked")}
	var labels []string
	m := NewTrayMenu(f, func(l string) { labels = append(labels, l) })
	if err := m.Refresh(ctx); err == nil {
		t.Error("Refresh should fail when the state cannot be read")
	}
	if err := m.TogglePause(ctx); err == nil {
		t.Error("TogglePause should fail when the state cannot be read")
	}
	f.readErr, f.setErr = nil, errors.New("disk full")
	if err := m.TogglePause(ctx); err == nil || !strings.Contains(err.Error(), "pause checking") {
		t.Errorf("save failed: err = %v", err)
	}
	if err := m.CheckNow(ctx); err == nil || !strings.Contains(err.Error(), "check now") {
		t.Errorf("check failed: err = %v", err)
	}
	if len(labels) != 0 || f.paused {
		t.Errorf("labels = %v, paused = %v after failures", labels, f.paused)
	}
}

func TestTrayMenuCheckNow(t *testing.T) {
	f := &fakeChecking{paused: true}
	m := NewTrayMenu(f, func(string) {})
	if err := m.CheckNow(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.checks != 1 || !f.paused {
		t.Errorf("checks = %d, paused = %v", f.checks, f.paused)
	}
}
