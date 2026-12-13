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

	"github.com/DingVersion3/zelverra/internal/db/store"
)

const keySize = 32 // AES-256

type fallbackStore struct {
	q    *store.Queries
	aead cipher.AEAD
}

func newFallbackStore(q *store.Queries, keyFile string) (*fallbackStore, error) {
	key, err := loadOrCreateKey(keyFile)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create GCM: %w", err)
	}
	return &fallbackStore{q: q, aead: aead}, nil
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
	key = make([]byte, keySize)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("generate secrets key: %w", err)
	}
	if err := os.WriteFile(path, key, 0o600); err != nil {
		return nil, fmt.Errorf("write secrets key: %w", err)
	}
	return key, nil
}

func (s *fallbackStore) Get(ctx context.Context, name string) (string, error) {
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

func (s *fallbackStore) DeleteAll(ctx context.Context) error {
	if err := s.q.DeleteAllFallbackSecrets(ctx); err != nil {
		return fmt.Errorf("delete secrets: %w", err)
	}
	return nil
}

func (s *fallbackStore) Backend() Backend { return BackendDatabase }
