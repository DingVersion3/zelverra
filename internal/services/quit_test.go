package services

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DingVersion3/zelverra/internal/ai"
	"github.com/DingVersion3/zelverra/internal/desktop"
)

// Quitting the app: every part's work is cancelled, and a part stuck on a
// request that never returns cannot keep the app running (issue #89).

// TestQuitWithHungBackgroundWork: a background loop stuck on a request
// that ignores the cancel does not hold the quit past its deadline; one
// that honours it stops at once.
func TestQuitWithHungBackgroundWork(t *testing.T) {
	never := make(chan struct{})
	defer close(never)
	hung := NewBackground(context.Background(), func(context.Context) { <-never })
	hung.Start()
	polite := NewBackground(context.Background(), func(ctx context.Context) { <-ctx.Done() })
	polite.Start()

	start := time.Now()
	left := desktop.Stop(300*time.Millisecond,
		desktop.Step{Name: "hung", Stop: func() { hung.Stop() }},
		desktop.Step{Name: "polite", Stop: func() { polite.Stop() }},
	)
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("quitting took %v with a 300ms deadline", d)
	}
	if !slices.Equal(left, []string{"hung"}) {
		t.Errorf("left running = %v, want [hung]", left)
	}
}

// TestRouterShutdownWithHungCheck: Wails calls ServiceShutdown on the UI
// thread, so a check-set run whose request never returns must not keep it
// waiting.
func TestRouterShutdownWithHungCheck(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	r := ai.NewRouter(e.conn, e.sec, nil)
	never := make(chan struct{})
	defer close(never)
	started := make(chan struct{})
	c := checkerFunc(func(context.Context, ai.Doer) (float64, error) {
		close(started)
		<-never // a request that ignores the cancel and never returns
		return 0, nil
	})
	rs := NewRouterService(e.conn, e.sec, func(string, any) {}, r, c)
	rs.shutdownWait = 200 * time.Millisecond
	if _, err := rs.AddSlot(ctx, SlotInput{Adapter: SlotAdapterOpenAI, BaseURL: "http://localhost:11434/v1", Model: "made-up-model"}); err != nil {
		t.Fatal(err)
	}
	<-started
	done := make(chan error, 1)
	go func() { done <- rs.ServiceShutdown() }()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ServiceShutdown waited for a run that never ends")
	}
	if rs.base.Err() == nil {
		t.Error("shutdown did not cancel the check runs")
	}
}

// TestRouterShutdownCancelsChecks: a run that honours the cancel stops,
// records no result, and the slot shows as untested.
func TestRouterShutdownCancelsChecks(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	r := ai.NewRouter(e.conn, e.sec, nil)
	c := blockingChecker{cancelled: make(chan struct{})}
	rs := NewRouterService(e.conn, e.sec, func(string, any) {}, r, c)
	sl, err := rs.AddSlot(ctx, SlotInput{Adapter: SlotAdapterOpenAI, BaseURL: "http://localhost:11434/v1", Model: "made-up-model"})
	if err != nil {
		t.Fatal(err)
	}
	if err := rs.ServiceShutdown(); err != nil {
		t.Fatal(err)
	}
	<-c.cancelled
	got, err := rs.slot(ctx, sl.ID)
	if err != nil || got.Check.State != CheckUntested || got.Check.Score != nil {
		t.Errorf("after quitting = %+v, %v", got.Check, err)
	}
}

type checkerFunc func(context.Context, ai.Doer) (float64, error)

func (f checkerFunc) Check(ctx context.Context, d ai.Doer) (float64, error) { return f(ctx, d) }
func (checkerFunc) Size() int                                               { return 1 }
func (checkerFunc) PassMark() float64                                       { return 0.5 }

// TestPersonalStopReadingOnQuit: quitting stops a resume reading, which
// records that the app closed, and no reading starts afterwards.
func TestPersonalStopReadingOnQuit(t *testing.T) {
	ctx := context.Background()
	e := newPersonalEnv(t)
	e.picked = []string{e.file(t, "robin.txt", "Robin Vale, baker")}
	if _, err := e.im.ChooseFiles(ctx, FileResume); err != nil {
		t.Fatal(err)
	}
	e.slot(t, "openai", "http://localhost:11434/v1", "qwen3.5:9b")
	started := make(chan struct{})
	e.read = func(ctx context.Context, _ []PersonalDoc) (FactBank, ai.Reply, error) {
		close(started)
		<-ctx.Done()
		return FactBank{}, ai.Reply{}, ctx.Err()
	}
	if st, err := e.im.ReadFiles(ctx); err != nil || st.Reading != ReadingRunning {
		t.Fatalf("read = %+v, %v", st, err)
	}
	<-started
	if left := desktop.Stop(5*time.Second, desktop.Step{Name: "resume reading", Stop: e.s.StopReading}); left != nil {
		t.Fatalf("left running = %v", left)
	}
	st, err := e.im.GetImport(ctx)
	if err != nil || st.Reading != ReadingFailed || !strings.Contains(st.Error, "closed") {
		t.Errorf("after quitting = %+v, %v", st, err)
	}
	if _, err := e.im.ReadFiles(ctx); err == nil {
		t.Error("a reading started while the app quits")
	}
}

// TestPersonalQuitWithHungReading: a reading stuck on a request that
// never returns does not hold the quit; the database keeps the reading as
// running, and the next start marks it failed.
func TestPersonalQuitWithHungReading(t *testing.T) {
	ctx := context.Background()
	e := newPersonalEnv(t)
	e.picked = []string{e.file(t, "robin.txt", "Robin Vale, baker")}
	if _, err := e.im.ChooseFiles(ctx, FileResume); err != nil {
		t.Fatal(err)
	}
	e.slot(t, "openai", "http://localhost:11434/v1", "qwen3.5:9b")
	never := make(chan struct{})
	started := make(chan struct{})
	e.read = func(context.Context, []PersonalDoc) (FactBank, ai.Reply, error) {
		close(started)
		<-never
		return FactBank{}, ai.Reply{}, context.Canceled
	}
	if _, err := e.im.ReadFiles(ctx); err != nil {
		t.Fatal(err)
	}
	<-started
	start := time.Now()
	left := desktop.Stop(200*time.Millisecond, desktop.Step{Name: "resume reading", Stop: e.s.StopReading})
	if d := time.Since(start); d > 3*time.Second || !slices.Equal(left, []string{"resume reading"}) {
		t.Errorf("quit took %v, left running %v", d, left)
	}
	// The app exits here, leaving the reading behind; the next start
	// (on the same database) finds it still running.
	old := e.s
	e.open(t)
	if st, _ := e.im.GetImport(ctx); st.Reading != ReadingFailed || !strings.Contains(st.Error, "closed") {
		t.Errorf("after a restart = %+v", st)
	}
	close(never) // let the old reading end before the test's database closes
	old.wait()
}
