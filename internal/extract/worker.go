package extract

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/DingVersion3/zelverra/internal/ai"
	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/dbtime"
)

// Interval is how often the worker looks for postings to read when nothing
// wakes it.
const Interval = 5 * time.Minute

// batchSize is how many postings the worker lists at a time.
const batchSize = 20

// Worker reads the facts of waiting postings with an AI model, one posting
// at a time, and caches them by the text's content hash. Only postings the
// user's rules let through are read, and a text already read under the
// current SchemaVersion is never sent again.
type Worker struct {
	q       *store.Queries
	doer    ai.Doer
	rejudge func(ctx context.Context, postingID int64) error
	now     func() time.Time
	batch   int

	// OnFacts, when set, is called after each batch with how many postings
	// finished extraction in it: facts stored, or a try failed.
	OnFacts func(count int)

	wake    chan struct{}
	mu      sync.Mutex // one pass at a time
	noModel atomic.Bool
}

// NewWorker returns a worker that sends postings through d. rejudge runs
// the user's rules over one posting again once its facts are stored, so the
// years rule can filter it out (postings.Store.Rejudge).
func NewWorker(db *sql.DB, d ai.Doer, rejudge func(ctx context.Context, postingID int64) error) *Worker {
	return &Worker{q: store.New(db), doer: d, rejudge: rejudge, now: time.Now, batch: batchSize, wake: make(chan struct{}, 1)}
}

// Run reads waiting postings until ctx ends: at once, whenever Wake is
// called, and every Interval.
func (w *Worker) Run(ctx context.Context) {
	t := time.NewTicker(Interval)
	defer t.Stop()
	for {
		if _, err := w.ReadWaiting(ctx); err != nil && ctx.Err() == nil {
			log.Printf("extract: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-w.wake:
		}
	}
}

// Wake makes Run look for waiting postings now. It never blocks.
func (w *Worker) Wake() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// NoModel reports whether the latest try found no AI model to use, so
// waiting postings can say so instead of looking stuck.
func (w *Worker) NoModel() bool { return w.noModel.Load() }

// Forget clears what the worker remembers of the last pass, for "Remove
// all my data".
func (w *Worker) Forget() { w.noModel.Store(false) }

// Waiting counts postings waiting for an AI model to read them.
func (w *Worker) Waiting(ctx context.Context) (int, error) {
	n, err := w.q.CountPostingsToExtract(ctx, store.CountPostingsToExtractParams{SchemaVersion: SchemaVersion, MaxAttempts: MaxAttempts})
	if err != nil {
		return 0, fmt.Errorf("count postings waiting for extraction: %w", err)
	}
	return int(n), nil
}

// ReadWaiting reads every waiting posting now, newest first, and returns
// how many finished (done or failed). It stops early when no AI model can
// take a request (ai.ErrNoSlot), without counting a try; Wake or the next
// Interval starts it again. A text that fails is tried again on a later
// pass, up to MaxAttempts times.
func (w *Worker) ReadWaiting(ctx context.Context) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	tried := map[string]bool{} // texts tried in this pass
	total := 0
	for {
		rows, err := w.q.ListPostingsToExtract(ctx, store.ListPostingsToExtractParams{
			SchemaVersion: SchemaVersion, MaxAttempts: MaxAttempts, MaxRows: int64(w.batch),
		})
		if err != nil {
			return total, fmt.Errorf("list postings to extract: %w", err)
		}
		n, progressed, err := w.readBatch(ctx, rows, tried)
		total += n
		if n > 0 && w.OnFacts != nil {
			w.OnFacts(n)
		}
		if err != nil || !progressed {
			if errors.Is(err, errPaused) {
				err = nil
			}
			return total, err
		}
	}
}

// errPaused stops a pass when no AI model can take a request.
var errPaused = errors.New("no AI model is available")

// readBatch reads each row not tried in this pass. It returns how many
// finished, and whether it tried any.
func (w *Worker) readBatch(ctx context.Context, rows []store.ListPostingsToExtractRow, tried map[string]bool) (int, bool, error) {
	n, progressed := 0, false
	for _, r := range rows {
		if tried[r.ContentHash] {
			continue
		}
		tried[r.ContentHash] = true
		progressed = true
		if err := w.readOne(ctx, r); err != nil {
			return n, progressed, err
		}
		n++
	}
	return n, progressed, nil
}

// readOne reads one posting's text and stores the outcome.
func (w *Worker) readOne(ctx context.Context, r store.ListPostingsToExtractRow) error {
	// A text read meanwhile (by another posting with the same text) is
	// not sent again.
	cached, err := w.q.GetPostingFacts(ctx, store.GetPostingFactsParams{ContentHash: r.ContentHash, SchemaVersion: SchemaVersion})
	switch {
	case err == nil && cached.State == StateDone:
		return w.rejudgeAll(ctx, r.ContentHash)
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("read cached facts: %w", err)
	}

	facts, reply, err := safeExtract(ctx, w.doer, inputOf(r))
	switch {
	case errors.Is(err, ai.ErrNoSlot):
		w.noModel.Store(true)
		return errPaused
	case ctx.Err() != nil:
		return ctx.Err() // shutting down: not a failed try
	case err != nil:
		w.noModel.Store(false)
		if err := w.q.SaveFactsFailed(ctx, store.SaveFactsFailedParams{
			ContentHash: r.ContentHash, SchemaVersion: SchemaVersion, Error: PlainError(err), ExtractedAt: dbtime.Format(w.now()),
		}); err != nil {
			return fmt.Errorf("record failed extraction of posting %d: %w", r.ID, err)
		}
		return nil
	}
	w.noModel.Store(false)
	b, err := json.Marshal(facts)
	if err != nil {
		return fmt.Errorf("encode facts of posting %d: %w", r.ID, err)
	}
	if err := w.q.SaveFactsDone(ctx, store.SaveFactsDoneParams{
		ContentHash: r.ContentHash, SchemaVersion: SchemaVersion, Facts: string(b),
		SlotID: reply.SlotID, Model: reply.Model, ExtractedAt: dbtime.Format(w.now()),
	}); err != nil {
		return fmt.Errorf("store facts of posting %d: %w", r.ID, err)
	}
	return w.rejudgeAll(ctx, r.ContentHash)
}

// rejudgeAll runs the rules again over every posting with this text.
func (w *Worker) rejudgeAll(ctx context.Context, hash string) error {
	if w.rejudge == nil {
		return nil
	}
	ids, err := w.q.ListPostingIDsByHash(ctx, hash)
	if err != nil {
		return fmt.Errorf("list postings with the same text: %w", err)
	}
	for _, id := range ids {
		if err := w.rejudge(ctx, id); err != nil {
			return fmt.Errorf("re-run rules on posting %d: %w", id, err)
		}
	}
	return nil
}

func inputOf(r store.ListPostingsToExtractRow) Input {
	var locs []string
	if err := json.Unmarshal([]byte(r.Locations), &locs); err != nil {
		locs = nil // unreadable locations: the text still says where
	}
	return Input{Title: r.Title, Company: r.Company, Location: strings.Join(locs, "; "), Text: r.Description, Salary: r.Salary}
}

// PlainError says why extraction failed in plain words for the posting
// screen. It never includes the model's reply or the posting's text.
func PlainError(err error) string {
	const prefix = "Every AI model failed to read this posting: "
	var (
		out   *ai.OutputError
		auth  *ai.AuthError
		limit *ai.LimitError
		down  *ai.UnavailableError
	)
	switch {
	case errors.As(err, &out):
		return prefix + "the model's reply was not valid."
	case errors.As(err, &auth):
		return prefix + "the provider refused the API key."
	case errors.As(err, &limit):
		return prefix + "the provider's usage limit was reached."
	case errors.As(err, &down):
		return prefix + "the provider could not be reached."
	case errors.Is(err, context.DeadlineExceeded):
		return prefix + "the model took too long to answer."
	}
	return "Every AI model failed to read this posting."
}

// safeExtract runs Extract and turns a panic into an error, so a posting
// that trips a bug counts a failed try instead of crashing the app (and
// crashing it again at every start, since it would still be waiting).
func safeExtract(ctx context.Context, doer ai.Doer, in Input) (facts Facts, reply ai.Reply, err error) {
	defer func() {
		if p := recover(); p != nil {
			log.Printf("extract: recovered from a panic: %v\n%s", p, debug.Stack())
			err = errors.New("an internal error stopped this posting being read")
		}
	}()
	return Extract(ctx, doer, in)
}
