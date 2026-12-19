package services

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/DingVersion3/zelverra/internal/desktop"
	"github.com/DingVersion3/zelverra/internal/poller"
)

// The tray menu drives the real source service and poller loop.
var _ desktop.Checking = (*SourceService)(nil)

// trayEnv runs the poller's background loop and reports each check.
func trayEnv(t *testing.T) (*testEnv, *desktop.TrayMenu, func() string, <-chan poller.Outcome) {
	t.Helper()
	e := newEnv(t)
	// The loop reports from its own goroutines; the test env's event list
	// is not safe for that.
	checked := make(chan poller.Outcome, 10)
	e.poller.OnChecked = func(o poller.Outcome) { checked <- o }
	e.poller.OnNew = func(int) {}
	e.poller.OnHealth = func(poller.HealthChange) {}
	e.sources.emit = func(string, any) {}
	var mu sync.Mutex
	label := ""
	m := desktop.NewTrayMenu(e.sources, func(l string) { mu.Lock(); label = l; mu.Unlock() })
	get := func() string { mu.Lock(); defer mu.Unlock(); return label }
	return e, m, get, checked
}

func runLoop(t *testing.T, p *poller.Poller) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

func waitCheck(t *testing.T, checked <-chan poller.Outcome, what string) {
	t.Helper()
	select {
	case <-checked:
	case <-time.After(5 * time.Second):
		t.Fatalf("%s: no source was checked", what)
	}
}

// TestTrayCheckNowWhilePaused: the tray's Check now polls the sources even
// while checking is paused, like the Sources screen's, and leaves it paused.
func TestTrayCheckNowWhilePaused(t *testing.T) {
	ctx := context.Background()
	e, m, label, checked := trayEnv(t)
	src := e.addBoard(t)
	if _, err := e.sources.CheckSource(ctx, src.ID); err != nil { // not due for an hour
		t.Fatal(err)
	}
	<-checked
	if err := m.TogglePause(ctx); err != nil {
		t.Fatal(err)
	}
	runLoop(t, e.poller)
	if err := m.CheckNow(ctx); err != nil {
		t.Fatal(err)
	}
	waitCheck(t, checked, "Check now while paused")
	if p, _ := e.sources.GetCheckingPaused(ctx); !p || label() != desktop.TrayResume {
		t.Errorf("after Check now: paused = %v, label %q", p, label())
	}
}

// TestTrayResumeRestartsSchedule: a source that fell due while paused is
// checked as soon as the tray resumes checking.
func TestTrayResumeRestartsSchedule(t *testing.T) {
	ctx := context.Background()
	e, m, label, checked := trayEnv(t)
	if err := m.TogglePause(ctx); err != nil {
		t.Fatal(err)
	}
	if label() != desktop.TrayResume {
		t.Fatalf("paused label = %q", label())
	}
	e.addBoard(t) // never checked, so due; adding it wakes the loop
	runLoop(t, e.poller)
	select {
	case <-checked:
		t.Fatal("a source was checked while paused")
	case <-time.After(200 * time.Millisecond):
	}
	if err := m.TogglePause(ctx); err != nil {
		t.Fatal(err)
	}
	waitCheck(t, checked, "resume")
	if p, _ := e.sources.GetCheckingPaused(ctx); p || label() != desktop.TrayPause {
		t.Errorf("after resuming: paused = %v, label %q", p, label())
	}
}
