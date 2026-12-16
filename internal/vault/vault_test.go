package vault

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/DingVersion3/zelverra/internal/secrets"
)

type memSecrets struct{ m map[string]string }

func (s *memSecrets) Get(_ context.Context, name string) (string, error) {
	v, ok := s.m[name]
	if !ok {
		return "", secrets.ErrNotFound
	}
	return v, nil
}
func (s *memSecrets) Set(_ context.Context, name, value string) error { s.m[name] = value; return nil }
func (s *memSecrets) Delete(_ context.Context, name string) error     { delete(s.m, name); return nil }
func (s *memSecrets) DeleteAll(context.Context) error                 { s.m = map[string]string{}; return nil }
func (s *memSecrets) Backend() secrets.Backend                        { return secrets.BackendKeyring }

func TestVault(t *testing.T) {
	ctx := context.Background()
	store := &memSecrets{m: map[string]string{}}
	v, check, err := Open(ctx, store, nil)
	if err != nil {
		t.Fatal(err)
	}
	if store.m[KeyName] == "" {
		t.Fatal("no key saved")
	}
	plain := []byte("Avery Quinn, avery.quinn@example.com") // made up
	sealed, err := v.Seal(plain, "fact_entries.data")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("Avery")) {
		t.Error("sealed data holds the plain text")
	}
	again, _ := v.Seal(plain, "fact_entries.data")
	if bytes.Equal(sealed, again) {
		t.Error("two seals of the same text are equal")
	}

	// Reopening with the saved key reads it.
	v2, _, err := Open(ctx, store, check)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := v2.Open(sealed, "fact_entries.data"); err != nil || !bytes.Equal(got, plain) {
		t.Errorf("Open = %q, %v", got, err)
	}
	// Another purpose, changed bytes, short input, or a new key: locked.
	if _, err := v2.Open(sealed, "personal_files.text"); !errors.Is(err, ErrLocked) {
		t.Errorf("other purpose = %v", err)
	}
	bad := append([]byte{}, sealed...)
	bad[len(bad)-1] ^= 1
	if _, err := v2.Open(bad, "fact_entries.data"); !errors.Is(err, ErrLocked) {
		t.Errorf("changed byte = %v", err)
	}
	if _, err := v2.Open(sealed[:5], "fact_entries.data"); !errors.Is(err, ErrLocked) {
		t.Errorf("short = %v", err)
	}
	other, _, _ := Open(ctx, &memSecrets{m: map[string]string{}}, nil)
	if _, err := other.Open(sealed, "fact_entries.data"); !errors.Is(err, ErrLocked) {
		t.Errorf("other key = %v", err)
	}
	// A damaged key is refused rather than replaced.
	store.m[KeyName] = "not base64!"
	if _, _, err := Open(ctx, store, check); err == nil {
		t.Error("damaged key accepted")
	}
}

// TestVaultKeyCheck: a missing or different key is never silently
// replaced once data was sealed.
func TestVaultKeyCheck(t *testing.T) {
	ctx := context.Background()
	store := &memSecrets{m: map[string]string{}}
	_, check, err := Open(ctx, store, nil)
	if err != nil || len(check) == 0 {
		t.Fatalf("check = %x, %v", check, err)
	}
	key := store.m[KeyName]

	// The key goes missing (say the keyring is locked and the fallback
	// store is used): no new key is made.
	delete(store.m, KeyName)
	if _, _, err := Open(ctx, store, check); !errors.Is(err, ErrKeyMissing) {
		t.Errorf("missing key = %v", err)
	}
	if store.m[KeyName] != "" {
		t.Error("a new key was made while data exists")
	}
	// A different key does not open the check.
	other := &memSecrets{m: map[string]string{}}
	Open(ctx, other, nil)
	store.m[KeyName] = other.m[KeyName]
	if _, _, err := Open(ctx, store, check); !errors.Is(err, ErrLocked) {
		t.Errorf("other key = %v", err)
	}
	// The right key back: unlocked again.
	store.m[KeyName] = key
	if _, got, err := Open(ctx, store, check); err != nil || !bytes.Equal(got, check) {
		t.Errorf("key back = %v", err)
	}
	// Reset makes a new key and check.
	_, check2, err := Reset(ctx, store)
	if err != nil || store.m[KeyName] == key || bytes.Equal(check2, check) {
		t.Errorf("reset = %v", err)
	}
}

func FuzzOpen(f *testing.F) {
	v, _ := newVault(make([]byte, keySize))
	s, _ := v.Seal([]byte("x"), "p")
	f.Add(s)
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, b []byte) {
		v.Open(b, "p")
	})
}
