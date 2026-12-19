package services

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/poller"
	"github.com/DingVersion3/zelverra/internal/sources"
	"github.com/DingVersion3/zelverra/internal/vault"
)

// Every key and address in these tests is made up.

// stuckSecrets is a credential store that cannot delete, as when the
// system store fails partway through "Remove all my data".
type stuckSecrets struct{ *memSecrets }

func (stuckSecrets) Delete(context.Context, string) error {
	return errors.New("delete secret from credential store: made-up failure")
}
func (stuckSecrets) DeleteAll(context.Context) error {
	return errors.New("delete secrets from credential store: made-up failure")
}

// countingSecrets counts DeleteAll calls and can fail them.
type countingSecrets struct {
	*memSecrets
	deleteAlls int
	fail       bool
}

func (s *countingSecrets) DeleteAll(ctx context.Context) error {
	s.deleteAlls++
	if s.fail {
		return errors.New("delete secrets from credential store: made-up failure")
	}
	return s.memSecrets.DeleteAll(ctx)
}

func pending(t *testing.T, conn *sql.DB) bool {
	t.Helper()
	_, err := store.New(conn).GetSetting(context.Background(), eraseSecretsPendingKey)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	return err == nil
}

// A source added after an erase that left its secrets behind gets the same
// id as an old one, but never the old one's key.
func TestNewSourceDoesNotInheritCredential(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	old, err := e.sources.AddSource(ctx, SourceKindUSAJobs, map[string]string{"what": "robots"})
	if err != nil {
		t.Fatal(err)
	}
	oldKey := "made-up-" + "old-source-value"
	if _, err := e.sources.SetSourceCredentials(ctx, old.ID, map[string]string{"api_key": oldKey}); err != nil {
		t.Fatal(err)
	}
	if err := NewSettingsService(e.conn, stuckSecrets{e.sec}, e.reg).RemoveAllData(ctx); err == nil {
		t.Fatal("the failed secrets step was not reported")
	}
	if e.sec.m[poller.SecretName(old.ID, "api_key")] != oldKey {
		t.Fatal("test setup: the old key did not survive")
	}

	src, err := e.sources.AddSource(ctx, SourceKindUSAJobs, map[string]string{"what": "gardens"})
	if err != nil {
		t.Fatal(err)
	}
	if src.ID != old.ID {
		t.Fatalf("test setup: new source has id %d, want the old id %d", src.ID, old.ID)
	}
	if src.HasCredentials || !src.Enabled {
		t.Errorf("new source = %+v; want on and without credentials", src)
	}
	if _, err := e.sources.CheckSource(ctx, src.ID); err != nil {
		t.Fatal(err)
	}
	if e.keyed.gotKey != "" {
		t.Error("the new source was checked with the old source's key")
	}
	if _, ok := e.sec.m[poller.SecretName(src.ID, "api_key")]; ok {
		t.Error("the old key is still saved under the new source's id")
	}
}

// A feed added after such an erase never gets the old feed's private part
// (its token) joined onto its own address, on another host.
func TestNewFeedDoesNotInheritPrivatePart(t *testing.T) {
	ctx := context.Background()
	e := newPrivateEnv(t)
	old, err := e.svc.AddSource(ctx, SourceKindFeed, map[string]string{"url": privateURL})
	if err != nil {
		t.Fatal(err)
	}
	if err := NewSettingsService(e.conn, stuckSecrets{e.sec}, sources.NewRegistryWith(e.feed)).RemoveAllData(ctx); err == nil {
		t.Fatal("the failed secrets step was not reported")
	}
	if _, ok := e.sec.m[poller.PrivatePartName(old.ID, "url")]; !ok {
		t.Fatal("test setup: the old token did not survive")
	}

	const other = "https://feeds.example.org/jobs.rss"
	src, err := e.svc.AddSource(ctx, SourceKindFeed, map[string]string{"url": other})
	if err != nil {
		t.Fatal(err)
	}
	if src.ID != old.ID {
		t.Fatalf("test setup: new feed has id %d, want the old id %d", src.ID, old.ID)
	}
	if len(src.PrivateParts) != 0 {
		t.Errorf("new feed shows a private part: %v", src.PrivateParts)
	}
	if got := e.lastFetch(t, src.ID); got != other {
		t.Errorf("fetched %q, want %q", got, other)
	}
}

// A private part is joined on, and shown, only when the source's settings
// carry its mark, however it got into the credential store.
func TestPrivatePartNeedsMark(t *testing.T) {
	ctx := context.Background()
	e := newPrivateEnv(t)
	const addr = "https://feeds.example.org/jobs.rss"
	res, err := e.conn.Exec(`INSERT INTO sources (kind, name, enabled, config, created_at) VALUES ('feed', 'Made-up feed', 1, ?, '2026-12-18T09:00:00.000Z')`, `{"url":"`+addr+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	e.sec.m[poller.PrivatePartName(id, "url")] = "token=" + "made-up-stray"

	info := e.feed.Info()
	cfg, err := poller.WithPrivateParts(ctx, e.sec, id, info, sources.Config{"url": addr})
	if err != nil || cfg["url"] != addr {
		t.Errorf("unmarked: joined %q, %v; want %q", cfg["url"], err, addr)
	}
	list, err := e.svc.ListSources(ctx)
	if err != nil || len(list) != 1 || len(list[0].PrivateParts) != 0 {
		t.Fatalf("list = %+v, %v; want one feed without a private part", list, err)
	}
	if got := e.lastFetch(t, id); got != addr {
		t.Errorf("fetched %q, want %q", got, addr)
	}
	// Editing with the same address removes the stray part.
	if _, err := e.svc.UpdateSource(ctx, id, map[string]string{"url": addr}); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.sec.m[poller.PrivatePartName(id, "url")]; ok {
		t.Error("the stray private part was kept")
	}

	// With the mark, it is joined on.
	cfg, err = poller.WithPrivateParts(ctx, &memSecrets{m: map[string]string{poller.PrivatePartName(id, "url"): "token=t"}}, id, info,
		sources.Config{"url": addr, poller.PrivateMarkKey("url"): poller.NewPrivateMark()})
	if err != nil || cfg["url"] != addr+"?token=t" {
		t.Errorf("marked: joined %q, %v", cfg["url"], err)
	}
	if _, ok := cfg[poller.PrivateMarkKey("url")]; ok {
		t.Error("the mark was left in the settings")
	}
}

// A slot added over a key left under its id replaces it.
func TestNewSlotReplacesLeftoverKey(t *testing.T) {
	ctx := context.Background()
	e := newRouterEnv(t, nil)
	e.sec.m.m["slot.1.api_key"] = "made-up-" + "old-slot-value"
	sl, err := e.svc.AddSlot(ctx, SlotInput{Adapter: SlotAdapterOpenAI, BaseURL: "https://api.example.com/v1", Model: "made-up", APIKey: "made-up-" + "new-slot-value"})
	if err != nil || sl.ID != 1 {
		t.Fatalf("add = %+v, %v", sl, err)
	}
	if k, _ := e.key(1); k != "made-up-"+"new-slot-value" {
		t.Error("the new slot kept the old key")
	}
	// A local slot without a key clears the old one.
	e.sec.m.m["slot.2.api_key"] = "made-up-" + "old-slot-value"
	sl, err = e.svc.AddSlot(ctx, localInput)
	if err != nil || sl.ID != 2 || sl.HasKey {
		t.Fatalf("add local = %+v, %v", sl, err)
	}
	if _, ok := e.key(2); ok {
		t.Error("the local slot kept the old key")
	}
}

// The note that secrets are left survives a failed secrets step; the next
// start deletes them, keeps what was saved since, and clears the note.
func TestFinishRemoveAllData(t *testing.T) {
	ctx := context.Background()
	e := newEraseEnv(t)
	e.seed(t)
	stray := e.sec.m["made.up.other"]
	s := NewSettingsService(e.conn, stuckSecrets{e.sec}, e.reg, SourceEraseHook(e.sources), PersonalEraseHook(e.personal))
	if err := s.RemoveAllData(ctx); err == nil {
		t.Fatal("the failed secrets step was not reported")
	}
	if !pending(t, e.conn) {
		t.Fatal("no note that the secrets step is unfinished")
	}
	if e.sec.m["made.up.other"] != stray {
		t.Fatal("test setup: the old secrets did not survive")
	}
	newVault := e.sec.m[vault.KeyName]

	// Data saved after the erase, before the restart.
	src, err := e.sources.AddSource(ctx, SourceKindUSAJobs, map[string]string{"what": "gardens"})
	if err != nil {
		t.Fatal(err)
	}
	newKey := "made-up-" + "new-source-value"
	if _, err := e.sources.SetSourceCredentials(ctx, src.ID, map[string]string{"api_key": newKey}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.fb.SaveContact(ctx, Contact{FullName: "Kit Marlowe"}); err != nil {
		t.Fatal(err)
	}

	// A start whose credential store still fails keeps the note.
	failing := &countingSecrets{memSecrets: e.sec, fail: true}
	if err := FinishRemoveAllData(ctx, e.conn, failing, e.reg); err == nil {
		t.Error("a failed finish was not reported")
	}
	if !pending(t, e.conn) || e.sec.m["made.up.other"] != stray {
		t.Fatal("a failed finish cleared the note or the secrets")
	}

	// The next start finishes.
	sec := &countingSecrets{memSecrets: e.sec}
	if err := FinishRemoveAllData(ctx, e.conn, sec, e.reg); err != nil {
		t.Fatal(err)
	}
	if sec.deleteAlls != 1 || pending(t, e.conn) {
		t.Fatalf("DeleteAll ran %d times, note left %v; want 1, false", sec.deleteAlls, pending(t, e.conn))
	}
	names := make([]string, 0, len(e.sec.m))
	for n := range e.sec.m {
		names = append(names, n)
	}
	slices.Sort(names)
	want := []string{poller.SecretName(src.ID, "api_key"), vault.KeyName}
	slices.Sort(want)
	if !slices.Equal(names, want) {
		t.Errorf("secrets after = %v, want %v", names, want)
	}
	if e.sec.m[poller.SecretName(src.ID, "api_key")] != newKey || e.sec.m[vault.KeyName] != newVault {
		t.Error("a key saved since the erase was changed")
	}
	// The personal data saved since still opens.
	again, err := OpenPersonalStore(ctx, e.conn, e.sec, PersonalDeps{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if fb, err := again.factBank(ctx); err != nil || fb.Contact.FullName != "Kit Marlowe" {
		t.Errorf("after restart = %+v, %v", fb.Contact, err)
	}

	// Without the note, a start leaves the store alone.
	quiet := &countingSecrets{memSecrets: e.sec}
	if err := FinishRemoveAllData(ctx, e.conn, quiet, e.reg); err != nil || quiet.deleteAlls != 0 {
		t.Errorf("finish without a note: DeleteAll ran %d times, %v", quiet.deleteAlls, err)
	}
}

// An app stopped between emptying the database and deleting the secrets
// keeps no personal data key: its check went with the database.
func TestFinishRemoveAllDataAfterCrash(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	e.sec.m[vault.KeyName] = "made-up-" + "old-vault-value"
	e.sec.m["slot.1.api_key"] = "made-up-" + "old-slot-value"
	if err := store.New(e.conn).UpsertSetting(ctx, store.UpsertSettingParams{Key: eraseSecretsPendingKey, Value: "true"}); err != nil {
		t.Fatal(err)
	}
	if err := FinishRemoveAllData(ctx, e.conn, e.sec, e.reg); err != nil {
		t.Fatal(err)
	}
	if len(e.sec.m) != 0 || pending(t, e.conn) {
		t.Errorf("after finish: %d secrets, note left %v", len(e.sec.m), pending(t, e.conn))
	}
}

// Source and slot edits that save secrets wait for "Remove all my data",
// so none of them lands between its database and secrets steps.
func TestEditsWaitForRemoveAllData(t *testing.T) {
	ctx := context.Background()
	e := newEraseEnv(t)
	e.seed(t)
	entered, release := make(chan struct{}), make(chan struct{})
	gate := EraseHook{Name: "test gate", Hold: func(context.Context) func() {
		close(entered)
		<-release
		return nil
	}}
	s := NewSettingsService(e.conn, e.sec, e.reg, SourceEraseHook(e.sources), RouterEraseHook(e.rs, e.router), gate)
	erased := make(chan error, 1)
	go func() { erased <- s.RemoveAllData(ctx) }()
	<-entered

	type added struct {
		id  int64
		err error
	}
	srcDone, slotDone := make(chan added, 1), make(chan added, 1)
	go func() {
		src, err := e.sources.AddSource(ctx, SourceKindUSAJobs, map[string]string{"what": "gardens"})
		srcDone <- added{src.ID, err}
	}()
	go func() {
		sl, err := e.rs.AddSlot(ctx, SlotInput{Adapter: SlotAdapterOpenAI, BaseURL: "https://api.example.com/v1", Model: "made-up", APIKey: "made-up-" + "during-value"})
		slotDone <- added{sl.ID, err}
	}()
	select {
	case a := <-srcDone:
		t.Fatalf("a source was added during the erase: %+v", a)
	case a := <-slotDone:
		t.Fatalf("a slot was added during the erase: %+v", a)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if err := <-erased; err != nil {
		t.Fatal(err)
	}
	src, sl := <-srcDone, <-slotDone
	if src.err != nil || sl.err != nil {
		t.Fatalf("adds after the erase: %v, %v", src.err, sl.err)
	}
	// Both landed after the erase, as the only rows, with their secrets.
	c := counts(t, e.conn)
	if c["sources"] != 1 || c["provider_slots"] != 1 || src.id != 1 || sl.id != 1 {
		t.Errorf("sources %d (id %d), slots %d (id %d); want one each, id 1", c["sources"], src.id, c["provider_slots"], sl.id)
	}
	if e.sec.m["slot.1.api_key"] != "made-up-"+"during-value" {
		t.Error("the slot added during the erase lost its key")
	}
	if _, ok := e.sec.m["made.up.other"]; ok {
		t.Error("old secrets survived")
	}
}
