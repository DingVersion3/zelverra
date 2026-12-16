//go:build unix

package services

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// TestImportNamedPipe: choosing a named pipe (FIFO) in the file picker
// must fail fast with "it is not a regular file", not hang.
//
// BUG: importOne (personal_store.go) calls os.Open before checking that
// the path is a regular file. Opening a FIFO for reading blocks until some
// other process opens it for writing, so ChooseFiles hangs for good while
// holding PersonalStore.mu, and every later ChooseFiles, RemoveFile,
// ReadFiles and DiscardDraft call blocks behind it until the app is
// restarted. Fix: os.Stat the path first and refuse anything that is not
// a regular file, then open it (on Unix, with O_NONBLOCK) and check the
// opened file's Stat again.
func TestImportNamedPipe(t *testing.T) {
	t.Skip("BUG: importing a named pipe blocks forever holding the store's lock; see the comment")
	e := newPersonalEnv(t)
	fifo := filepath.Join(e.dir, "Robin Vale resume.txt")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	e.picked = []string{fifo}
	done := make(chan error, 1)
	go func() {
		_, err := e.im.ChooseFiles(context.Background(), FileResume)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("a named pipe was imported")
		}
	case <-time.After(3 * time.Second):
		t.Error("ChooseFiles is still blocked on a named pipe after 3s")
		// Unblock the reader so the goroutine ends.
		if w, err := os.OpenFile(fifo, os.O_WRONLY, 0); err == nil {
			w.Close()
		}
		<-done
	}
}
