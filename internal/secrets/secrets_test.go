package secrets

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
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

// fakeKeyring stands in for the OS credential store in Open, so these
// tests never touch the real one.
type fakeKeyring struct {
	ok      bool
	failDel bool
	cleared int
}

func (k *fakeKeyring) works() bool { return k.ok }
func (k *fakeKeyring) deleteAll() error {
	if k.failDel {
		return errors.New("made-up credential store failure")
	}
	k.cleared++
	return nil
}

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Stat(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

// In fallback mode, "Remove all my data" also clears the OS credential
// store, which may hold secrets saved on a launch when it worked.
func TestFallbackDeleteAllClearsKeyring(t *testing.T) {
	ctx := context.Background()
	_, q, keyFile := newTestFallback(t)
	kr := &fakeKeyring{}
	s, err := open(q, keyFile, kr)
	if err != nil {
		t.Fatal(err)
	}
	if s.Backend() != BackendDatabase {
		t.Fatalf("Backend = %s, want database", s.Backend())
	}
	if err := s.DeleteAll(ctx); err != nil {
		t.Fatal(err)
	}
	if kr.cleared != 1 {
		t.Errorf("credential store cleared %d times, want 1", kr.cleared)
	}
	if exists(t, keyringMarkerFile(keyFile)) {
		t.Error("marker left after the credential store was cleared")
	}
}

// When clearing the credential store fails, a marker makes a later launch
// where it works finish the job, and then goes away.
func TestFallbackDeleteAllLeavesMarkerForKeyring(t *testing.T) {
	ctx := context.Background()
	_, q, keyFile := newTestFallback(t)
	kr := &fakeKeyring{failDel: true}
	s, err := open(q, keyFile, kr)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteAll(ctx); err != nil {
		t.Fatalf("a failed best-effort clear failed DeleteAll: %v", err)
	}
	marker := keyringMarkerFile(keyFile)
	if !exists(t, marker) {
		t.Fatal("no marker after the credential store could not be cleared")
	}
	if info, err := os.Stat(marker); err != nil || info.Mode().Perm()&0o077 != 0 {
		t.Errorf("marker = %v, %v; want owner-only", info, err)
	}

	// Still no working store: the marker stays.
	if _, err := open(q, keyFile, &fakeKeyring{}); err != nil {
		t.Fatal(err)
	}
	if !exists(t, marker) {
		t.Fatal("marker removed without clearing the credential store")
	}
	// The store works but clearing fails: the marker stays.
	if s, err := open(q, keyFile, &fakeKeyring{ok: true, failDel: true}); err != nil || s.Backend() != BackendKeyring {
		t.Fatalf("open = %v, %v", s, err)
	}
	if !exists(t, marker) {
		t.Fatal("marker removed though clearing failed")
	}
	// The store works: it is cleared and the marker removed.
	works := &fakeKeyring{ok: true}
	if _, err := open(q, keyFile, works); err != nil {
		t.Fatal(err)
	}
	if works.cleared != 1 || exists(t, marker) {
		t.Errorf("cleared %d times, marker left %v; want 1, false", works.cleared, exists(t, marker))
	}
	// Without a marker, a start leaves the store alone.
	again := &fakeKeyring{ok: true}
	if _, err := open(q, keyFile, again); err != nil {
		t.Fatal(err)
	}
	if again.cleared != 0 {
		t.Error("the credential store was cleared without a marker")
	}
}

// A stale temporary key from a crash does not stop a new key being saved.
func TestWriteKeyReplacesStaleTemporary(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secrets.key")
	if err := os.WriteFile(path+".new", []byte("partial"), 0o644); err != nil {
		t.Fatal(err)
	}
	key, err := writeKey(path)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, key) || len(got) != keySize {
		t.Fatalf("key file = %d bytes, %v; want the %d-byte key", len(got), err, keySize)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm()&0o077 != 0 {
		t.Errorf("key file = %v, %v; want owner-only", info, err)
	}
	if exists(t, path+".new") {
		t.Error("the temporary key file was left behind")
	}
	// Writing again replaces the key.
	next, err := writeKey(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(next, key) {
		t.Error("the key was not replaced")
	}
}

func TestSyncDir(t *testing.T) {
	if err := syncDir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := syncDir(filepath.Join(t.TempDir(), "missing")); err == nil && runtime.GOOS != "windows" {
		t.Error("flushing a missing folder succeeded")
	}
}
