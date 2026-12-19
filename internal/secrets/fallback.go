package secrets

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/DingVersion3/zelverra/internal/db/store"
)

const keySize = 32 // AES-256

type fallbackStore struct {
	q       *store.Queries
	keyFile string
	// mu is held for reading while a secret is sealed or opened, and for
	// writing while DeleteAll replaces the key.
	mu   sync.RWMutex
	aead cipher.AEAD

	// clearKeyring removes Zelverra's secrets from the OS credential
	// store, which may hold some saved on a launch when it worked. Open
	// sets it; it is nil in tests unless they set a fake, so no test
	// touches the real store. keyringMarker is the file left when it
	// fails, so a later launch where the store works finishes the job.
	clearKeyring  func() error
	keyringMarker string
}

func newFallbackStore(q *store.Queries, keyFile string) (*fallbackStore, error) {
	key, err := loadOrCreateKey(keyFile)
	if err != nil {
		return nil, err
	}
	aead, err := newAEAD(key)
	if err != nil {
		return nil, err
	}
	return &fallbackStore{q: q, keyFile: keyFile, aead: aead}, nil
}

func newAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create GCM: %w", err)
	}
	return aead, nil
}

// writeKey replaces the key file with a new random key that only the user
// can read, and returns the key. The new key is written to a temporary
// file, flushed to disk, renamed over the old one and the folder flushed,
// so a power loss leaves either the old key or the new one, never a
// partial file.
func writeKey(path string) ([]byte, error) {
	key := make([]byte, keySize)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("generate secrets key: %w", err)
	}
	tmp := path + ".new"
	// A temporary file left by an earlier crash is stale.
	if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("remove old temporary secrets key: %w", err)
	}
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("write secrets key: %w", err)
	}
	if _, err := f.Write(key); err != nil {
		f.Close()
		os.Remove(tmp)
		return nil, fmt.Errorf("write secrets key: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return nil, fmt.Errorf("flush secrets key: %w", err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return nil, fmt.Errorf("write secrets key: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return nil, fmt.Errorf("replace secrets key: %w", err)
	}
	if err := syncDir(filepath.Dir(path)); err != nil {
		return nil, fmt.Errorf("save secrets key: %w", err)
	}
	return key, nil
}

// loadOrCreateKey reads the fallback key, or writes a new random one that only
// the user can read.
func loadOrCreateKey(path string) ([]byte, error) {
	key, err := os.ReadFile(path)
	if err == nil {
		if len(key) != keySize {
			return nil, fmt.Errorf("secrets key file %s has the wrong size", path)
		}
		return key, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read secrets key: %w", err)
	}
	return writeKey(path)
}

func (s *fallbackStore) Get(ctx context.Context, name string) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	row, err := s.q.GetFallbackSecret(ctx, name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("read secret: %w", err)
	}
	// The name is bound in as additional data, so a ciphertext copied onto
	// another name fails to decrypt.
	plain, err := s.aead.Open(nil, row.Nonce, row.Ciphertext, []byte(name))
	if err != nil {
		return "", fmt.Errorf("decrypt secret %q: %w", name, err)
	}
	return string(plain), nil
}

func (s *fallbackStore) Set(ctx context.Context, name, value string) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return fmt.Errorf("generate nonce: %w", err)
	}
	ciphertext := s.aead.Seal(nil, nonce, []byte(value), []byte(name))
	if err := s.q.UpsertFallbackSecret(ctx, store.UpsertFallbackSecretParams{
		Name:       name,
		Nonce:      nonce,
		Ciphertext: ciphertext,
	}); err != nil {
		return fmt.Errorf("save secret: %w", err)
	}
	return nil
}

func (s *fallbackStore) Delete(ctx context.Context, name string) error {
	if err := s.q.DeleteFallbackSecret(ctx, name); err != nil {
		return fmt.Errorf("delete secret: %w", err)
	}
	return nil
}

// DeleteAll deletes every secret and replaces the key with a new one, so
// a copy of the database made before cannot be read with the key file
// left behind. It also clears the OS credential store, which may hold
// secrets saved on an earlier launch when it worked; when that fails, a
// marker file makes a later launch where it works finish the job.
func (s *fallbackStore) DeleteAll(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.q.DeleteAllFallbackSecrets(ctx); err != nil {
		return fmt.Errorf("delete secrets: %w", err)
	}
	key, err := writeKey(s.keyFile)
	if err != nil {
		return err
	}
	aead, err := newAEAD(key)
	if err != nil {
		return err
	}
	s.aead = aead
	return s.clearOSKeyring()
}

// clearOSKeyring is best effort: a failure only leaves the marker, unless
// the marker cannot be written either.
func (s *fallbackStore) clearOSKeyring() error {
	if s.clearKeyring == nil {
		return nil
	}
	if err := s.clearKeyring(); err == nil {
		if err := os.Remove(s.keyringMarker); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("clear the note to remove saved keys left in the credential store: %w", err)
		}
		return nil
	}
	return writeKeyringMarker(s.keyringMarker)
}

func (s *fallbackStore) Backend() Backend { return BackendDatabase }
