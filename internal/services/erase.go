package services

import (
	"context"
	"sync"

	"github.com/DingVersion3/zelverra/internal/ai"
	"github.com/DingVersion3/zelverra/internal/extract"
	"github.com/DingVersion3/zelverra/internal/poller"
)

// EraseHook is how a part of the app that runs work in the background or
// keeps state in memory takes part in "Remove all my data"
// (SettingsService.RemoveAllData). Either func may be nil.
type EraseHook struct {
	// Name says which part this is, in errors.
	Name string
	// Hold stops the part's work that writes to the database or the
	// credential store and waits for it to end. Work started after Hold
	// returns must wait (or record nothing) until release is called.
	// Hold runs before anything is deleted; release runs last, after
	// every Reset.
	Hold func(ctx context.Context) (release func())
	// Reset forgets what the part keeps in memory about the old data, so
	// it behaves as on a fresh install. It runs after the data and secrets
	// are deleted, while every part is still held.
	Reset func(ctx context.Context) error
}

// Background runs the app's background loops (polling sources, AI
// extraction) under a context "Remove all my data" can stop and start
// again.
type Background struct {
	parent context.Context
	run    func(ctx context.Context)

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

// NewBackground returns loops that run run(ctx) until ctx ends. run must
// return once ctx is cancelled, with every write it started finished.
func NewBackground(parent context.Context, run func(ctx context.Context)) *Background {
	return &Background{parent: parent, run: run}
}

// Start starts the loops, unless they are running.
func (b *Background) Start() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.done != nil {
		return
	}
	ctx, cancel := context.WithCancel(b.parent)
	done := make(chan struct{})
	b.cancel, b.done = cancel, done
	go func() {
		defer close(done)
		b.run(ctx)
	}()
}

// Stop cancels the loops and waits for them to return. It reports whether
// they were running.
func (b *Background) Stop() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.done == nil {
		return false
	}
	b.cancel()
	<-b.done
	b.cancel, b.done = nil, nil
	return true
}

// EraseHook stops the loops before the data is removed and starts them
// again, if they were running, once it is.
func (b *Background) EraseHook() EraseHook {
	return EraseHook{Name: "background work", Hold: func(context.Context) func() {
		if !b.Stop() {
			return func() {}
		}
		return b.Start
	}}
}

// PollerEraseHook stops polls started outside the background loops (the
// Sources screen's "Check now") and keeps new ones waiting.
func PollerEraseHook(p *poller.Poller) EraseHook {
	return EraseHook{Name: "source checks", Hold: func(context.Context) func() { return p.Hold() }}
}

// ExtractionEraseHook forgets whether extraction last found no AI model.
func ExtractionEraseHook(w *extract.Worker) EraseHook {
	return EraseHook{Name: "AI extraction", Reset: func(context.Context) error {
		w.Forget()
		return nil
	}}
}

// RouterEraseHook waits for slot edits that save a key and keeps new ones
// waiting, stops running check-set runs, keeps new ones from recording a
// result until release, and makes the router forget every slot's in-memory
// state (edit counts, refusals), so requests still running on the old
// slots record nothing against new ones that reuse their ids.
func RouterEraseHook(s *RouterService, r *ai.Router) EraseHook {
	return EraseHook{
		Name: "AI models",
		Hold: func(context.Context) func() {
			// writes before mu, as the slot edits take them.
			s.writes.Lock()
			s.mu.Lock()
			s.runsMu.Lock()
			ids := make([]int64, 0, len(s.runs))
			for id := range s.runs {
				ids = append(ids, id)
			}
			s.runsMu.Unlock()
			for _, id := range ids {
				s.dropRun(id, nil)
			}
			// A run's result is stored under mu, after dropRun: a dropped
			// run stores nothing.
			return func() {
				s.mu.Unlock()
				s.writes.Unlock()
			}
		},
		Reset: func(context.Context) error {
			r.Forget()
			return nil
		},
	}
}

// PersonalEraseHook stops a running resume reading (and waits for it),
// keeps imports and fact bank writes waiting, and afterwards starts the
// personal data again unlocked, with a new key.
func PersonalEraseHook(p *PersonalStore) EraseHook {
	return EraseHook{
		Name:  "personal data",
		Hold:  func(context.Context) func() { return p.hold() },
		Reset: p.newKey,
	}
}
