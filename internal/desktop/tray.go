package desktop

import (
	"context"
	"fmt"
	"log"
	"sync"
)

// The tray menu's items, top to bottom (docs/frontend-spec.md, "Tray
// menu"). The pause item shows TrayPause or TrayResume: what clicking it
// will do.
const (
	TrayOpen     = "Open Zelverra"
	TrayCheckNow = "Check now"
	TrayPause    = "Pause checking"
	TrayResume   = "Resume checking"
	TrayQuit     = "Quit"
)

// PauseLabel is the pause item's label when checking is, or is not, paused.
func PauseLabel(paused bool) string {
	if paused {
		return TrayResume
	}
	return TrayPause
}

// Checking is what the tray menu needs from the source service.
type Checking interface {
	CheckAllSources(ctx context.Context) error
	GetCheckingPaused(ctx context.Context) (bool, error)
	SetCheckingPaused(ctx context.Context, paused bool) error
}

// TrayMenu is what the tray menu's checking items do, apart from the
// desktop toolkit that draws them. The pause state lives in the backend,
// not here: a click reads it, so the item does the right thing even when
// a screen or "Remove all my data" changed it since.
type TrayMenu struct {
	checking Checking
	// setPauseLabel shows a label on the pause item.
	setPauseLabel func(string)
	// mu keeps two quick clicks on the pause item from both reading the
	// same state and setting the same thing.
	mu sync.Mutex
}

// NewTrayMenu returns the menu's logic. setPauseLabel changes the pause
// item's label; it is called on every change, from any goroutine.
func NewTrayMenu(c Checking, setPauseLabel func(string)) *TrayMenu {
	return &TrayMenu{checking: c, setPauseLabel: setPauseLabel}
}

// Refresh shows the label for the saved pause state. If the state cannot
// be read the label is left as it is and the error returned.
func (m *TrayMenu) Refresh(ctx context.Context) error {
	paused, err := m.checking.GetCheckingPaused(ctx)
	if err != nil {
		return fmt.Errorf("read whether checking is paused: %w", err)
	}
	m.setPauseLabel(PauseLabel(paused))
	return nil
}

// CheckNow checks every enabled source now, as the Sources screen's "Check
// now" does: even while paused, which it leaves on.
func (m *TrayMenu) CheckNow(ctx context.Context) error {
	if err := m.checking.CheckAllSources(ctx); err != nil {
		return fmt.Errorf("check now: %w", err)
	}
	return nil
}

// TogglePause pauses checking if it is running and resumes it if paused,
// then shows the new label.
func (m *TrayMenu) TogglePause(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	paused, err := m.checking.GetCheckingPaused(ctx)
	if err != nil {
		return fmt.Errorf("read whether checking is paused: %w", err)
	}
	if err := m.checking.SetCheckingPaused(ctx, !paused); err != nil {
		if paused {
			return fmt.Errorf("resume checking: %w", err)
		}
		return fmt.Errorf("pause checking: %w", err)
	}
	m.setPauseLabel(PauseLabel(!paused))
	return nil
}

// PausedChanged shows the label for a pause state the backend reported
// (its sources:paused event), whoever changed it.
func (m *TrayMenu) PausedChanged(paused bool) {
	m.setPauseLabel(PauseLabel(paused))
}

// Do runs a menu action off the toolkit's thread, logging its error: a
// tray click has nowhere else to show one. The error says only which
// action failed and why, never any data.
func Do(action func() error) {
	go func() {
		if err := action(); err != nil {
			log.Printf("tray: %v", err)
		}
	}()
}
