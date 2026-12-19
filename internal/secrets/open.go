package secrets

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/DingVersion3/zelverra/internal/db/store"
)

// keyringAPI is the part of the OS credential store Open needs besides the
// Store itself. Open uses the real one; tests pass a fake, so no test
// touches the credential store of the machine running it.
type keyringAPI interface {
	// works reports whether the store can save and read a secret.
	works() bool
	// deleteAll removes every Zelverra secret from it.
	deleteAll() error
}

type osKeyring struct{}

func (osKeyring) works() bool { return keyringWorks() }
func (osKeyring) deleteAll() error {
	return keyringStore{}.DeleteAll(context.Background())
}

// Open returns the OS credential store when it works, otherwise the encrypted
// database fallback. Check Backend() on the result to warn the user.
func Open(q *store.Queries, fallbackKeyFile string) (Store, error) {
	return open(q, fallbackKeyFile, osKeyring{})
}

func open(q *store.Queries, fallbackKeyFile string, kr keyringAPI) (Store, error) {
	marker := keyringMarkerFile(fallbackKeyFile)
	if kr.works() {
		if err := finishKeyringErase(marker, kr); err != nil {
			// The app still works; the next start tries again.
			log.Printf("remove all data: %v", err)
		}
		return keyringStore{}, nil
	}
	s, err := newFallbackStore(q, fallbackKeyFile)
	if err != nil {
		return nil, err
	}
	s.clearKeyring = kr.deleteAll
	s.keyringMarker = marker
	return s, nil
}

// keyringMarkerFile is the file, next to the fallback key, that says
// "Remove all my data" ran while the OS credential store was not working,
// so secrets saved there on an earlier launch may still be in it.
func keyringMarkerFile(fallbackKeyFile string) string {
	return filepath.Join(filepath.Dir(fallbackKeyFile), "keyring-erase-pending")
}

// finishKeyringErase clears the OS credential store when the marker says an
// erase could not, then removes the marker.
func finishKeyringErase(marker string, kr keyringAPI) error {
	if _, err := os.Stat(marker); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("check for saved keys left in the credential store: %w", err)
	}
	if err := kr.deleteAll(); err != nil {
		return fmt.Errorf("remove saved keys left in the credential store (will try again at the next start): %w", err)
	}
	if err := os.Remove(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("clear the note to remove saved keys left in the credential store: %w", err)
	}
	return nil
}

// writeKeyringMarker leaves the marker finishKeyringErase looks for.
func writeKeyringMarker(marker string) error {
	f, err := os.OpenFile(marker, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("note that saved keys are left in the credential store: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return fmt.Errorf("note that saved keys are left in the credential store: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("note that saved keys are left in the credential store: %w", err)
	}
	return syncDir(filepath.Dir(marker))
}
