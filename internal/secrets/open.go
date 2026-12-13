package secrets

import "github.com/DingVersion3/zelverra/internal/db/store"

// Open returns the OS credential store when it works, otherwise the encrypted
// database fallback. Check Backend() on the result to warn the user.
func Open(q *store.Queries, fallbackKeyFile string) (Store, error) {
	if keyringWorks() {
		return keyringStore{}, nil
	}
	return newFallbackStore(q, fallbackKeyFile)
}
