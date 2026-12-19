package secrets

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/zalando/go-keyring"

	"github.com/DingVersion3/zelverra/internal/db"
	"github.com/DingVersion3/zelverra/internal/db/store"
)

func newTestFallback(t *testing.T) (*fallbackStore, *store.Queries, string) {
	t.Helper()
	dir := t.TempDir()
	conn, err := db.Open(context.Background(), filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	q := store.New(conn)
	keyFile := filepath.Join(dir, "secrets.key")
	s, err := newFallbackStore(q, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	return s, q, keyFile
}

// storeContract runs the same checks against any Store.
func storeContract(t *testing.T, s Store) {
	ctx := context.Background()

	if _, err := s.Get(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get missing: err = %v, want ErrNotFound", err)
	}
	if err := s.Set(ctx, "a", "secret-a"); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if got, err := s.Get(ctx, "a"); err != nil || got != "secret-a" {
		t.Errorf("Get a = %q, %v; want secret-a", got, err)
	}
	if err := s.Set(ctx, "a", "secret-a2"); err != nil {
		t.Fatalf("Set overwrite: %v", err)
	}
	if got, _ := s.Get(ctx, "a"); got != "secret-a2" {
		t.Errorf("after overwrite Get a = %q, want secret-a2", got)
	}
	if err := s.Delete(ctx, "a"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := s.Get(ctx, "a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("after Delete: err = %v, want ErrNotFound", err)
	}
	if err := s.Delete(ctx, "never-set"); err != nil {
		t.Errorf("Delete of missing secret should succeed, got %v", err)
	}

	_ = s.Set(ctx, "b", "1")
	_ = s.Set(ctx, "c", "2")
	if err := s.DeleteAll(ctx); err != nil {
		t.Fatalf("DeleteAll: %v", err)
	}
	for _, name := range []string{"b", "c"} {
		if _, err := s.Get(ctx, name); !errors.Is(err, ErrNotFound) {
			t.Errorf("after DeleteAll Get %s: err = %v, want ErrNotFound", name, err)
		}
	}
}

func TestKeyringStore(t *testing.T) {
	keyring.MockInit()
	storeContract(t, keyringStore{})
}

func TestFallbackStore(t *testing.T) {
	s, _, _ := newTestFallback(t)
	storeContract(t, s)
}

func TestFallbackStoresNoPlainText(t *testing.T) {
	ctx := context.Background()
	s, q, _ := newTestFallback(t)

	const value = "sk-very-secret-value"
	if err := s.Set(ctx, "provider.key", value); err != nil {
		t.Fatal(err)
	}
	row, err := q.GetFallbackSecret(ctx, "provider.key")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(row.Ciphertext, []byte(value)) {
		t.Error("ciphertext contains the plain-text secret")
	}
}

func TestFallbackRejectsSwappedName(t *testing.T) {
	ctx := context.Background()
	s, q, _ := newTestFallback(t)

	if err := s.Set(ctx, "first", "value-1"); err != nil {
		t.Fatal(err)
	}
	row, _ := q.GetFallbackSecret(ctx, "first")
	// Copy first's ciphertext onto another name: it must not decrypt there.
	if err := q.UpsertFallbackSecret(ctx, store.UpsertFallbackSecretParams{
		Name: "second", Nonce: row.Nonce, Ciphertext: row.Ciphertext,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, "second"); err == nil {
		t.Error("Get succeeded on a ciphertext moved to another name")
	}
}

func TestFallbackKeyFilePersistsAndIsPrivate(t *testing.T) {
	ctx := context.Background()
	s, q, keyFile := newTestFallback(t)
	if err := s.Set(ctx, "a", "value"); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		t.Errorf("key file permissions = %o, want no group or other access", perm)
	}

	// A second store with the same key file reads the same secret.
	s2, err := newFallbackStore(q, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s2.Get(ctx, "a"); err != nil || got != "value" {
		t.Errorf("reopened Get = %q, %v; want value", got, err)
	}
}

func TestFallbackDeleteAllReplacesKey(t *testing.T) {
	ctx := context.Background()
	s, q, keyFile := newTestFallback(t)
	if err := s.Set(ctx, "a", "value"); err != nil {
		t.Fatal(err)
	}
	old, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAll(ctx); err != nil {
		t.Fatal(err)
	}
	key, err := os.ReadFile(keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(key) != keySize || bytes.Equal(key, old) {
		t.Fatal("DeleteAll kept the old key")
	}
	if info, err := os.Stat(keyFile); err != nil || info.Mode().Perm()&0o077 != 0 {
		t.Errorf("new key file = %v, %v; want owner-only", info, err)
	}
	if _, err := os.Stat(keyFile + ".new"); !errors.Is(err, os.ErrNotExist) {
		t.Error("the temporary key file was left behind")
	}
	// Secrets saved after work, here and in a store reopened on the file.
	if err := s.Set(ctx, "b", "after"); err != nil {
		t.Fatal(err)
	}
	s2, err := newFallbackStore(q, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s2.Get(ctx, "b"); err != nil || got != "after" {
		t.Errorf("reopened Get = %q, %v; want after", got, err)
	}
}

func TestFallbackRejectsBadKeyFile(t *testing.T) {
	_, q, _ := newTestFallback(t)
	bad := filepath.Join(t.TempDir(), "bad.key")
	if err := os.WriteFile(bad, []byte("too short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newFallbackStore(q, bad); err == nil {
		t.Error("expected an error for a key file of the wrong size")
	}
}

func TestOpenPrefersKeyring(t *testing.T) {
	keyring.MockInit()
	_, q, keyFile := newTestFallback(t)
	s, err := Open(q, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if s.Backend() != BackendKeyring {
		t.Errorf("Backend = %s, want keyring", s.Backend())
	}
}

func TestOpenFallsBackWhenKeyringFails(t *testing.T) {
	keyring.MockInitWithError(errors.New("no secret service"))
	t.Cleanup(keyring.MockInit)
	_, q, keyFile := newTestFallback(t)
	s, err := Open(q, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	if s.Backend() != BackendDatabase {
		t.Errorf("Backend = %s, want database", s.Backend())
	}
}
