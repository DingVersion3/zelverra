package services

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DingVersion3/zelverra/internal/db"
	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/dbtime"
	"github.com/DingVersion3/zelverra/internal/poller"
	"github.com/DingVersion3/zelverra/internal/postings"
	"github.com/DingVersion3/zelverra/internal/sources"
)

// privateFeed is the real feed adapter's settings with a fetch that
// records the address it was asked for.
type privateFeed struct{ fetched []string }

func (f *privateFeed) Info() sources.Info { return sources.NewFeed(nil).Info() }
func (f *privateFeed) Validate(cfg sources.Config) (sources.Config, string, error) {
	return sources.NewFeed(nil).Validate(cfg)
}
func (f *privateFeed) Fetch(_ context.Context, cfg sources.Config, _ sources.Credentials) (sources.Result, error) {
	f.fetched = append(f.fetched, cfg["url"])
	return sources.Result{}, nil
}

type privateEnv struct {
	conn   *sql.DB
	file   string
	sec    *memSecrets
	feed   *privateFeed
	poller *poller.Poller
	svc    *SourceService
}

func newPrivateEnv(t *testing.T) *privateEnv {
	t.Helper()
	file := filepath.Join(t.TempDir(), "test.db")
	conn, err := db.Open(context.Background(), file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	e := &privateEnv{conn: conn, file: file, sec: &memSecrets{m: map[string]string{}}, feed: &privateFeed{}}
	reg := sources.NewRegistryWith(e.feed)
	e.poller = poller.New(conn, reg, postings.New(conn), e.sec)
	e.svc = NewSourceService(conn, reg, e.poller, e.sec, func(string, any) {})
	return e
}

// storedConfig is a source's settings as saved in the database.
func (e *privateEnv) storedConfig(t *testing.T, id int64) string {
	t.Helper()
	var cfg string
	if err := e.conn.QueryRow("SELECT config FROM sources WHERE id = ?", id).Scan(&cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func (e *privateEnv) lastFetch(t *testing.T, id int64) string {
	t.Helper()
	if _, err := e.svc.CheckSource(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	return e.feed.fetched[len(e.feed.fetched)-1]
}

const privateURL = "https://jobs.example.com/feed.rss?token=s3cret&q=go"

func TestPrivateFeedToken(t *testing.T) {
	e := newPrivateEnv(t)
	ctx := context.Background()
	src, err := e.svc.AddSource(ctx, SourceKindFeed, map[string]string{"url": privateURL})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(e.storedConfig(t, src.ID), "s3cret") || src.Config["url"] != "https://jobs.example.com/feed.rss" {
		t.Errorf("token saved in the settings: %q, shown %q", e.storedConfig(t, src.ID), src.Config["url"])
	}
	if !slices.Equal(src.PrivateParts, []string{"url"}) || e.sec.m[poller.PrivatePartName(src.ID, "url")] != "token=s3cret&q=go" {
		t.Errorf("private part not saved: %v %v", src.PrivateParts, e.sec.m)
	}
	if got := e.lastFetch(t, src.ID); got != privateURL {
		t.Errorf("fetched %q, want %q", got, privateURL)
	}

	// Duplicates compare whole addresses, tokens included.
	if _, err := e.svc.AddSource(ctx, SourceKindFeed, map[string]string{"url": privateURL}); err == nil || !strings.Contains(err.Error(), "already added") {
		t.Errorf("same private feed again: err %v", err)
	}
	other, err := e.svc.AddSource(ctx, SourceKindFeed, map[string]string{"url": "https://jobs.example.com/feed.rss?token=other"})
	if err != nil {
		t.Fatalf("same address with another token: %v", err)
	}

	// Editing with the address as shown keeps the token.
	if _, err := e.svc.UpdateSource(ctx, src.ID, map[string]string{"url": src.Config["url"], "company": "Acme"}); err != nil {
		t.Fatal(err)
	}
	if got := e.lastFetch(t, src.ID); got != privateURL {
		t.Errorf("after an edit without the token, fetched %q", got)
	}
	// A new token replaces it.
	if _, err := e.svc.UpdateSource(ctx, src.ID, map[string]string{"url": "https://jobs.example.com/feed.rss?token=n3w"}); err != nil {
		t.Fatal(err)
	}
	if got := e.lastFetch(t, src.ID); got != "https://jobs.example.com/feed.rss?token=n3w" {
		t.Errorf("after a new token, fetched %q", got)
	}
	// A new address without one drops it: it belonged to the old address.
	moved, err := e.svc.UpdateSource(ctx, src.ID, map[string]string{"url": "https://jobs.example.com/public.rss"})
	if err != nil {
		t.Fatal(err)
	}
	if len(moved.PrivateParts) != 0 || e.lastFetch(t, src.ID) != "https://jobs.example.com/public.rss" {
		t.Errorf("old token kept for a new address: %v", moved.PrivateParts)
	}

	// Removing a source removes its private part.
	if err := e.svc.RemoveSource(ctx, other.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.sec.m[poller.PrivatePartName(other.ID, "url")]; ok {
		t.Error("private part left behind after removing the source")
	}
}

// Feeds saved by an older version, token and all, move at startup, and the
// token no longer appears anywhere in the database file.
func TestMovePrivateParts(t *testing.T) {
	e := newPrivateEnv(t)
	ctx := context.Background()
	row, err := store.New(e.conn).CreateSource(ctx, store.CreateSourceParams{
		Kind: string(sources.KindFeed), Name: "jobs.example.com", Enabled: 1,
		Config: `{"url":"` + privateURL + `"}`, CreatedAt: dbtime.Format(nowFunc()),
	})
	if err != nil {
		t.Fatal(err)
	}
	n, err := e.poller.MovePrivateParts(ctx)
	if err != nil || n != 1 {
		t.Fatalf("moved %d, err %v", n, err)
	}
	if strings.Contains(e.storedConfig(t, row.ID), "s3cret") {
		t.Errorf("token still in the settings: %s", e.storedConfig(t, row.ID))
	}
	if got := e.lastFetch(t, row.ID); got != privateURL {
		t.Errorf("after the move, fetched %q", got)
	}
	for _, f := range []string{e.file, e.file + "-wal"} {
		b, err := os.ReadFile(f)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if bytes.Contains(b, []byte("s3cret")) {
			t.Errorf("%s still holds the token", filepath.Base(f))
		}
	}
	if n, err := e.poller.MovePrivateParts(ctx); err != nil || n != 0 {
		t.Errorf("second run moved %d, err %v", n, err)
	}
}
