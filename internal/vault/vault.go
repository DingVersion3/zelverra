// Package vault encrypts the user's personal data at rest: the fact bank,
// imported files and their text. The key is 32 random bytes kept in the OS
// credential store (or its encrypted database fallback), never next to the
// data, so a copied database or backup cannot be read on its own.
package vault

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/DingVersion3/zelverra/internal/secrets"
)

// KeyName is the secret the data key is stored under.
const KeyName = "personal.data_key"

const keySize = 32 // AES-256

// ErrLocked means sealed data could not be opened: the key is not the one
// it was sealed with (the credential store was reset), or the data was
// changed.
var ErrLocked = errors.New("your saved details can't be unlocked: the key in your system's credential store is missing or different")

// Vault seals and opens personal data with AES-256-GCM.
type Vault struct {
	aead cipher.AEAD
}

// Open loads the data key from the secret store, creating one on first use.
func Open(ctx context.Context, s secrets.Store) (*Vault, error) {
	raw, err := s.Get(ctx, KeyName)
	var key []byte
	switch {
	case errors.Is(err, secrets.ErrNotFound):
		key = make([]byte, keySize)
		if _, err := rand.Read(key); err != nil {
			return nil, fmt.Errorf("make the personal data key: %w", err)
		}
		if err := s.Set(ctx, KeyName, base64.StdEncoding.EncodeToString(key)); err != nil {
			return nil, fmt.Errorf("save the personal data key: %w", err)
		}
	case err != nil:
		return nil, fmt.Errorf("read the personal data key: %w", err)
	default:
		key, err = base64.StdEncoding.DecodeString(raw)
		if err != nil || len(key) != keySize {
			return nil, errors.New("the personal data key in the credential store is damaged")
		}
	}
	return newVault(key)
}

func newVault(key []byte) (*Vault, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create GCM: %w", err)
	}
	return &Vault{aead: aead}, nil
}

// Seal encrypts plain for one purpose, such as "fact_entries.data". The
// purpose is bound in, so sealed data copied to another column or row kind
// will not open. The result is the nonce followed by the ciphertext.
func (v *Vault) Seal(plain []byte, purpose string) ([]byte, error) {
	nonce := make([]byte, v.aead.NonceSize(), v.aead.NonceSize()+len(plain)+v.aead.Overhead())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("make a nonce: %w", err)
	}
	return v.aead.Seal(nonce, nonce, plain, []byte(purpose)), nil
}

// Open decrypts what Seal made for the same purpose. It returns ErrLocked
// when the data does not open.
func (v *Vault) Open(sealed []byte, purpose string) ([]byte, error) {
	n := v.aead.NonceSize()
	if len(sealed) < n+v.aead.Overhead() {
		return nil, ErrLocked
	}
	plain, err := v.aead.Open(nil, sealed[:n], sealed[n:], []byte(purpose))
	if err != nil {
		return nil, ErrLocked
	}
	return plain, nil
}
