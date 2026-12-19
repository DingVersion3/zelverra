// Package desktop holds the parts of the desktop shell's wiring (main.go)
// that can be tested without opening a window: how the app stops its work
// when it quits, and which title bar buttons its window shows.
package desktop

import (
	"log"
	"os"
	"sync"
	"time"
)

// QuitTimeout bounds how long quitting waits for the app's work to stop.
// Every part is cancelled first, so it normally ends at once; a part that
// does not is logged and left behind, and the process exits anyway.
const QuitTimeout = 3 * time.Second

// ExitTimeout bounds the whole quit, from the window closing to the process
// exiting. Past it, Watchdog ends the process: closing the window must never
// leave Zelverra running in the background.
const ExitTimeout = 10 * time.Second

// Step is one part of the app's work that has to stop when the app quits.
type Step struct {
	// Name says which part this is, in the log.
	Name string
	// Stop cancels the part's work and waits for it to end.
	Stop func()
}

// Stop runs every step's Stop at once and waits for them, up to timeout.
// It returns the names of the steps still running at the deadline, which it
// logs; their work is abandoned when the process exits.
//
// Abandoned work cannot corrupt the database: every write that spans more
// than one statement runs in a transaction, and SQLite rolls back one cut
// off by the process exiting when the database next opens.
func Stop(timeout time.Duration, steps ...Step) []string {
	var (
		mu      sync.Mutex
		running = make([]bool, len(steps))
		wg      sync.WaitGroup
	)
	for i, s := range steps {
		if s.Stop == nil {
			continue
		}
		running[i] = true
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.Stop()
			mu.Lock()
			running[i] = false
			mu.Unlock()
		}()
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case <-done:
		return nil
	case <-t.C:
	}
	var left []string
	mu.Lock()
	for i, s := range steps {
		if running[i] {
			left = append(left, s.Name)
		}
	}
	mu.Unlock()
	log.Printf("quit: still running after %v, leaving it behind: %v", timeout, left)
	return left
}

// Watchdog ends the process with exit if it is still running timeout after
// Watchdog is called. Call it when quitting starts. A nil exit means
// os.Exit.
func Watchdog(timeout time.Duration, exit func(code int)) {
	if exit == nil {
		exit = os.Exit
	}
	time.AfterFunc(timeout, func() {
		log.Printf("quit: the app had not exited %v after quitting started; ending it now", timeout)
		exit(1)
	})
}
