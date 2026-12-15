// Package secrets stores API keys and account secrets.
//
// Secrets go to the operating system's credential store: Windows Credential
// Manager, macOS Keychain or Linux Secret Service. When that store is not
// available (for example Linux without a Secret Service running), secrets fall
// back to the database, encrypted with AES-256-GCM. The fallback's key lives in
// a file readable only by the user, next to the database. That protects
// secrets in a copied or shared database file, but not from someone who can
// read the whole data folder; the UI tells the user when the fallback is used.
package secrets

import (
	"context"
	"errors"
)

// ErrNotFound means no secret is stored under that name.
var ErrNotFound = errors.New("secret not found")

// Backend names where secrets are kept, so the UI can warn about the fallback.
type Backend string

const (
	BackendKeyring  Backend = "keyring"
	BackendDatabase Backend = "database"
)

// Store keeps secrets by name, such as "source.adzuna.api_key".
type Store interface {
	Get(ctx context.Context, name string) (string, error)
	Set(ctx context.Context, name, value string) error
	Delete(ctx context.Context, name string) error
	// DeleteAll removes every Zelverra secret; used by "Remove all my data".
	DeleteAll(ctx context.Context) error
	Backend() Backend
}
