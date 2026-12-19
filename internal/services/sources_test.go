package services

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/DingVersion3/zelverra/internal/db"
	"github.com/DingVersion3/zelverra/internal/poller"
	"github.com/DingVersion3/zelverra/internal/postings"
	"github.com/DingVersion3/zelverra/internal/secrets"
	"github.com/DingVersion3/zelverra/internal/sources"
)

// A made-up company's Greenhouse board.
const testBoard = `{"jobs":[
 {"id":7,"title":"Junior Robot Wrangler","absolute_url":"https://job-boards.greenhouse.io/acmerobotics/jobs/7",
  "first_published":"2026-12-01T09:00:00Z","company_name":"Acme Robotics","location":{"name":"Remote, US"},
  "content":"&lt;p&gt;Wrangle robots.&lt;/p&gt;"},
 {"id":8,"title":"Office Clerk","absolute_url":"https://job-boards.greenhouse.io/acmerobotics/jobs/8",
  "first_published":"2026-12-02T09:00:00Z","company_name":"Acme Robotics","location":{"name":"Springfield, IL"},
  "content":"&lt;p&gt;File things.&lt;/p&gt;"}
]}`

// keyedAdapter is a fake aggregator that needs an API key.
type keyedAdapter struct{ gotKey string }

func (k *keyedAdapter) Info() sources.Info {
	return sources.Info{
		Kind: sources.KindUSAJobs, Label: "Keyed", Layer: sources.LayerAggregator, SignupURL: "https://example.com/keys",
		ConfigFields:     []sources.Field{{Key: "what", Label: "Search", Required: true}},
		CredentialFields: []sources.Field{{Key: "api_key", Label: "API key", Required: true}},
	}
}
func (k *keyedAdapter) Validate(cfg sources.Config) (sources.Config, string, error) {
	if cfg["what"] == "" {
		return nil, "", errors.New("enter a search")
	}
	return sources.Config{"what": cfg["what"]}, "Keyed search", nil
}
func (k *keyedAdapter) Fetch(_ context.Context, _ sources.Config, creds sources.Credentials) (sources.Result, error) {
	k.gotKey = creds["api_key"]
	if creds["api_key"] == "" {
		return sources.Result{}, errors.New("Keyed needs your API key")
	}
	return sources.Result{}, nil
}

// memSecrets is an in-memory secret store. Like the real stores it is
// safe for concurrent use; tests read m directly only while nothing runs.
type memSecrets struct {
	mu sync.Mutex
	m  map[string]string
}

func (s *memSecrets) Get(_ context.Context, n string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[n]
	if !ok {
		return "", secrets.ErrNotFound
	}
	return v, nil
}

func (s *memSecrets) Set(_ context.Context, n, v string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[n] = v
	return nil
}

func (s *memSecrets) Delete(_ context.Context, n string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, n)
	return nil
}

func (s *memSecrets) DeleteAll(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m = map[string]string{}
	return nil
}
func (s *memSecrets) Backend() secrets.Backend { return secrets.BackendKeyring }

type testEnv struct {
	conn     *sql.DB
	sources  *SourceService
	postings *PostingService
	sec      *memSecrets
	keyed    *keyedAdapter
	reg      *sources.Registry
	poller   *poller.Poller
	board    string // what the fake Greenhouse board returns
	events   []string
}

func newEnv(t *testing.T) *testEnv {
	t.Helper()
	conn, err := db.Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	e := &testEnv{conn: conn, sec: &memSecrets{m: map[string]string{}}, keyed: &keyedAdapter{}, board: testBoard}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/acmerobotics/jobs":
			w.Write([]byte(e.board))
		case "/acmerobotics/jobs/8":
			w.Write([]byte(`{"id":8,"title":"Office Clerk","absolute_url":"https://job-boards.greenhouse.io/acmerobotics/jobs/8","company_name":"Acme Robotics","location":{"name":"Springfield, IL"},"content":"&lt;p&gt;File things.&lt;/p&gt;"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	reg := sources.NewRegistryWith(sources.NewGreenhouseAt(sources.NewClientWithGap(0), srv.URL+"/"), e.keyed)
	ps := postings.New(conn)
	p := poller.New(conn, reg, ps, e.sec)
	e.reg, e.poller = reg, p
	e.sources = NewSourceService(conn, reg, p, e.sec, func(name string, _ any) { e.events = append(e.events, name) })
	e.postings = NewPostingService(conn, ps, reg, nil)
	return e
}

func (e *testEnv) addBoard(t *testing.T) Source {
	t.Helper()
	src, err := e.sources.AddSource(context.Background(), SourceKindGreenhouse, map[string]string{"company": "Acme Robotics", "board": "acmerobotics"})
	if err != nil {
		t.Fatal(err)
	}
	return src
}

func TestSourceTypes(t *testing.T) {
	e := newEnv(t)
	types := e.sources.SourceTypes()
	if len(types) != 2 || types[0].Kind != SourceKindGreenhouse || types[0].Layer != SourceLayerBoard || !types[0].Multiple {
		t.Fatalf("types = %+v", types)
	}
	if len(types[0].ConfigFields) != 2 || types[0].CredentialFields == nil {
		t.Errorf("greenhouse fields = %+v", types[0])
	}
	if types[1].SignupURL == "" || len(types[1].CredentialFields) != 1 {
		t.Errorf("keyed type = %+v", types[1])
	}
}

func TestAddCheckAndListSource(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	src := e.addBoard(t)
	if src.Name != "Acme Robotics" || !src.Enabled || src.Health != SourceHealthNotChecked || src.NeedsCredentials {
		t.Fatalf("added = %+v", src)
	}

	src, err := e.sources.CheckSource(ctx, src.ID)
	if err != nil {
		t.Fatal(err)
	}
	if src.Health != SourceHealthOK || src.LastFetched != 2 || src.LastCheckedAt == "" || src.NextCheckAt == "" {
		t.Errorf("after check = %+v", src)
	}

	list, err := e.sources.ListSources(ctx)
	if err != nil || len(list) != 1 || list[0].ID != src.ID {
		t.Fatalf("list = %+v %v", list, err)
	}

	if _, err := e.sources.AddSource(ctx, SourceKindGreenhouse, map[string]string{"company": "Acme Robotics", "board": "acmerobotics"}); err == nil {
		t.Error("adding the same board twice should fail")
	}
	if _, err := e.sources.AddSource(ctx, SourceKindGreenhouse, map[string]string{"company": "Acme", "board": "bad board"}); !errors.Is(err, sources.ErrInvalidConfig) {
		t.Errorf("bad board err = %v", err)
	}
	if _, err := e.sources.AddSource(ctx, "linkedin", nil); err == nil {
		t.Error("unknown kinds should fail")
	}
}

func TestSingleInstanceSource(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if _, err := e.sources.AddSource(ctx, SourceKindUSAJobs, map[string]string{"what": "cashier"}); err != nil {
		t.Fatal(err)
	}
	_, err := e.sources.AddSource(ctx, SourceKindUSAJobs, map[string]string{"what": "nurse"})
	if err == nil || !strings.Contains(err.Error(), "already added") {
		t.Errorf("err = %v, want already added", err)
	}
}

func TestFailingSourceAndRecovery(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	src := e.addBoard(t)
	e.board = `not json`
	src, err := e.sources.CheckSource(ctx, src.ID)
	if err != nil {
		t.Fatal(err)
	}
	if src.Health != SourceHealthFailing || !strings.Contains(src.LastError, "unexpected format") {
		t.Fatalf("source = %+v", src)
	}
	fails, err := e.sources.FailingSources(ctx)
	if err != nil || len(fails) != 1 || fails[0].Name != "Acme Robotics" || fails[0].Since == "" {
		t.Fatalf("failing = %+v %v", fails, err)
	}

	// A source that is off never shows in the banner.
	if _, err := e.sources.SetSourceEnabled(ctx, src.ID, false); err != nil {
		t.Fatal(err)
	}
	if fails, _ := e.sources.FailingSources(ctx); len(fails) != 0 {
		t.Errorf("disabled source still failing: %+v", fails)
	}
	src, err = e.sources.SetSourceEnabled(ctx, src.ID, true)
	if err != nil || !src.Enabled || src.NextCheckAt != "" {
		t.Fatalf("re-enabled = %+v %v (should be due now)", src, err)
	}

	e.board = testBoard
	if src, _ = e.sources.CheckSource(ctx, src.ID); src.Health != SourceHealthOK {
		t.Errorf("after fix = %+v", src)
	}
}

func TestUpdateSource(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	src := e.addBoard(t)
	src, err := e.sources.UpdateSource(ctx, src.ID, map[string]string{"company": "Acme Robotics Inc.", "board": "acmerobotics"})
	if err != nil || src.Name != "Acme Robotics Inc." || src.Config["company"] != "Acme Robotics Inc." {
		t.Fatalf("updated = %+v %v", src, err)
	}
	if _, err := e.sources.UpdateSource(ctx, src.ID, map[string]string{"company": "", "board": "acmerobotics"}); err == nil {
		t.Error("invalid settings should be refused")
	}
	if _, err := e.sources.UpdateSource(ctx, 9999, nil); err == nil {
		t.Error("unknown id should fail")
	}
}

func TestCredentialsAreStoredAndNeverReturned(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	src, err := e.sources.AddSource(ctx, SourceKindUSAJobs, map[string]string{"what": "cashier"})
	if err != nil {
		t.Fatal(err)
	}
	if !src.NeedsCredentials || src.HasCredentials {
		t.Fatalf("new keyed source = %+v", src)
	}

	src, err = e.sources.SetSourceCredentials(ctx, src.ID, map[string]string{"api_key": "made-up-key"})
	if err != nil || !src.HasCredentials {
		t.Fatalf("after set = %+v %v", src, err)
	}
	if e.sec.m[poller.SecretName(src.ID, "api_key")] != "made-up-key" {
		t.Error("key not in the credential store")
	}
	if _, err := e.sources.SetSourceCredentials(ctx, src.ID, map[string]string{"password": "x"}); err == nil {
		t.Error("unknown credential names should be refused")
	}
	// A blank value keeps the saved key.
	if src, _ = e.sources.SetSourceCredentials(ctx, src.ID, map[string]string{"api_key": ""}); !src.HasCredentials {
		t.Error("blank value removed the key")
	}

	if src, err = e.sources.CheckSource(ctx, src.ID); err != nil || e.keyed.gotKey != "made-up-key" {
		t.Fatalf("adapter got %q: %v", e.keyed.gotKey, err)
	}

	src, err = e.sources.ClearSourceCredentials(ctx, src.ID)
	if err != nil || src.HasCredentials || len(e.sec.m) != 0 {
		t.Fatalf("after clear = %+v %v secrets=%v", src, err, e.sec.m)
	}
}

func TestRemoveSourceDeletesCredentialsKeepsPostings(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	board := e.addBoard(t)
	e.sources.CheckSource(ctx, board.ID)
	keyed, _ := e.sources.AddSource(ctx, SourceKindUSAJobs, map[string]string{"what": "cashier"})
	e.sources.SetSourceCredentials(ctx, keyed.ID, map[string]string{"api_key": "made-up-key"})

	if err := e.sources.RemoveSource(ctx, keyed.ID); err != nil {
		t.Fatal(err)
	}
	if len(e.sec.m) != 0 {
		t.Errorf("credentials left behind: %v", e.sec.m)
	}
	if err := e.sources.RemoveSource(ctx, board.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := e.sources.ListSources(ctx); len(list) != 0 {
		t.Errorf("sources left: %+v", list)
	}
	page, err := e.postings.ListPostings(ctx, PostingQuery{})
	if err != nil || page.Total != 2 {
		t.Errorf("postings should be kept after removing their source: %+v %v", page, err)
	}
	if err := e.sources.RemoveSource(ctx, board.ID); err == nil {
		t.Error("removing twice should fail")
	}
}

func TestCheckAllSources(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	src := e.addBoard(t)
	e.sources.CheckSource(ctx, src.ID)
	if err := e.sources.CheckAllSources(ctx); err != nil {
		t.Fatal(err)
	}
	list, _ := e.sources.ListSources(ctx)
	if list[0].NextCheckAt != "" {
		t.Errorf("source should be due now, next = %q", list[0].NextCheckAt)
	}
}

func TestChecksEmitEvents(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	src := e.addBoard(t)
	e.sources.CheckSource(ctx, src.ID) // finds 2 new postings
	e.board = "not json"
	e.sources.CheckSource(ctx, src.ID) // starts failing
	want := []string{EventNewPostings, EventSourceChecked, EventSourceHealth, EventSourceChecked}
	if strings.Join(e.events, ",") != strings.Join(want, ",") {
		t.Errorf("events = %v, want %v", e.events, want)
	}
}

// TestCheckingPaused: pausing is saved and survives a restart, fires an
// event, and resuming wakes the schedule. Check now still works while
// paused and does not resume it.
func TestCheckingPaused(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if p, err := e.sources.GetCheckingPaused(ctx); err != nil || p {
		t.Fatalf("new install: paused = %v %v, want false", p, err)
	}
	var got []CheckingPausedEvent
	e.sources.emit = func(name string, data any) {
		if name == EventCheckingPaused {
			got = append(got, data.(CheckingPausedEvent))
		}
	}
	if err := e.sources.SetCheckingPaused(ctx, true); err != nil {
		t.Fatal(err)
	}
	// A restart: new services on the same database.
	again := NewSourceService(e.conn, e.reg, poller.New(e.conn, e.reg, postings.New(e.conn), e.sec), e.sec, func(string, any) {})
	if p, err := again.GetCheckingPaused(ctx); err != nil || !p {
		t.Fatalf("after a restart: paused = %v %v, want true", p, err)
	}
	e.addBoard(t)
	if err := e.sources.CheckAllSources(ctx); err != nil {
		t.Fatalf("Check now while paused: %v", err)
	}
	if p, _ := e.sources.GetCheckingPaused(ctx); !p {
		t.Error("Check now should leave checking paused")
	}
	if err := e.sources.SetCheckingPaused(ctx, false); err != nil {
		t.Fatal(err)
	}
	if p, _ := e.sources.GetCheckingPaused(ctx); p {
		t.Error("should be resumed")
	}
	want := []CheckingPausedEvent{{Paused: true}, {Paused: false}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("events = %v, want %v", got, want)
	}
}

// TestCheckingPausedEventOrder: changes made at once (the tray and the
// Sources screen) send their events in the order they were saved, so the
// last event always matches the saved state.
func TestCheckingPausedEventOrder(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	for round := 0; round < 20; round++ {
		var mu sync.Mutex
		var last *CheckingPausedEvent
		e.sources.emit = func(name string, data any) {
			if name == EventCheckingPaused {
				ev := data.(CheckingPausedEvent)
				mu.Lock()
				last = &ev
				mu.Unlock()
			}
		}
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func(paused bool) {
				defer wg.Done()
				if err := e.sources.SetCheckingPaused(ctx, paused); err != nil {
					t.Error(err)
				}
			}(i%2 == 0)
		}
		wg.Wait()
		saved, err := e.sources.GetCheckingPaused(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if last == nil || last.Paused != saved {
			t.Fatalf("round %d: last event %+v, saved paused = %v", round, last, saved)
		}
	}
}
