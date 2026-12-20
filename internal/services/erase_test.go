package services

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DingVersion3/zelverra/internal/ai"
	"github.com/DingVersion3/zelverra/internal/db"
	"github.com/DingVersion3/zelverra/internal/dbtime"
	"github.com/DingVersion3/zelverra/internal/extract"
	"github.com/DingVersion3/zelverra/internal/vault"
)

// Every person, company and key in these tests is made up. Key values are
// built from parts so they never look like real keys.

// eraseEnv is the whole app on one database, as main.go wires it.
type eraseEnv struct {
	*testEnv
	router   *ai.Router
	rs       *RouterService
	personal *PersonalStore
	fb       *FactBankService
	worker   *extract.Worker
	bg       *Background
	starts   atomic.Int32
	settings *SettingsService
	home     *HomeService
	alerts   *AlertService
}

func newEraseEnv(t *testing.T) *eraseEnv {
	t.Helper()
	ctx := context.Background()
	e := &eraseEnv{testEnv: newEnv(t)}
	e.router = ai.NewRouter(e.conn, e.sec, nil)
	e.rs = NewRouterService(e.conn, e.sec, func(string, any) {}, e.router, nil)
	p, err := OpenPersonalStore(ctx, e.conn, e.sec, PersonalDeps{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	e.personal = p
	e.fb, _, _, _ = NewPersonalServicesWith(p)
	e.worker = extract.NewWorker(e.conn, e.router, nil)
	e.bg = NewBackground(ctx, func(ctx context.Context) {
		e.starts.Add(1)
		<-ctx.Done()
	})
	e.bg.Start()
	t.Cleanup(func() { e.bg.Stop() })
	e.alerts = NewAlertService(e.conn, e.sec, nil)
	e.alerts.mail = acceptAllMail{}
	e.settings = NewSettingsService(e.conn, e.sec, e.reg,
		e.bg.EraseHook(), PollerEraseHook(e.poller), SourceEraseHook(e.sources), PersonalEraseHook(p),
		RouterEraseHook(e.rs, e.router), ExtractionEraseHook(e.worker), AlertsEraseHook(e.alerts))
	e.home = NewHomeService(e.conn, func(context.Context) (int, error) { return 0, nil }, e.router.Now)
	return e
}

func (e *eraseEnv) exec(t *testing.T, q string, args ...any) {
	t.Helper()
	if _, err := e.conn.Exec(q, args...); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

// seed fills every table through the services where they can, and with
// plain inserts for tables whose services are built elsewhere.
func (e *eraseEnv) seed(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	board := e.addBoard(t)
	if _, err := e.sources.CheckSource(ctx, board.ID); err != nil {
		t.Fatal(err)
	}
	keyed, err := e.sources.AddSource(ctx, SourceKindUSAJobs, map[string]string{"what": "robots"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.sources.SetSourceCredentials(ctx, keyed.ID, map[string]string{"api_key": "made-up-" + "source-value"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.rs.AddSlot(ctx, SlotInput{Adapter: SlotAdapterOpenAI, BaseURL: "http://localhost:11434/v1", Model: "made-up-model", APIKey: "made-up-" + "slot-value"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.fb.SaveContact(ctx, Contact{FullName: "Robin Vale", Email: "robin.vale@example.com"}); err != nil {
		t.Fatal(err)
	}
	s := NewSettingsService(e.conn, e.sec, e.reg)
	if err := s.SetTheme(ctx, ThemeDark); err != nil {
		t.Fatal(err)
	}
	var pid int64
	if err := e.conn.QueryRow(`SELECT id FROM postings ORDER BY id LIMIT 1`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	now := dbtime.Format(time.Now())
	e.exec(t, `UPDATE postings SET shortlisted_at = ?, status = 'shortlisted' WHERE id = ?`, now, pid)
	e.exec(t, `INSERT INTO status_changes (posting_id, status, changed_at) VALUES (?, 'shortlisted', ?)`, pid, now)
	e.exec(t, `INSERT INTO review_skips (posting_id, field, norm_phrase, content_hash) VALUES (?, 'work_modes', 'flexible location', 'made-up-hash')`, pid)
	e.exec(t, `UPDATE postings SET ghost_score = 70, ghost_flagged_at = ? WHERE id = ?`, now, pid)
	e.exec(t, `INSERT INTO ghost_signals (posting_id, kind, points, detail) VALUES (?, 'age', 40, 'Open 74 days, past your 60-day threshold')`, pid)
	e.exec(t, `INSERT INTO evergreen_signals (posting_id, phrase, content_hash) VALUES (?, 'talent community', 'made-up-hash')`, pid)
	e.exec(t, `INSERT INTO rules (kind, value, norm_value) VALUES ('title_block', 'Clerk', 'clerk')`)
	e.exec(t, `INSERT INTO companies (name, norm_name, list) VALUES ('Made-up Corp', 'made-up corp', 'blocked')`)
	e.exec(t, `INSERT INTO posting_facts (content_hash, schema_version, state, slot_id, extracted_at) VALUES ('made-up-hash', 1, 'done', 1, ?)`, now)
	e.exec(t, `INSERT INTO personal_files (kind, name, format, size, content, text, text_found, imported_at) VALUES ('resume', x'01', 'text', 1, x'02', x'03', 1, ?)`, now)
	e.exec(t, `INSERT INTO import_reading (id, state, updated_at) VALUES (1, 'done', ?)`, now)
	e.exec(t, `INSERT INTO cloud_consent (fingerprint, given_at) VALUES ('anthropic|https://api.example.com|made-up', ?)`, now)
	if _, err := e.alerts.SaveEmail(ctx, EmailAccountInput{PresetID: "gmail", Username: "robin.vale@example.com", AppPassword: "made-up-" + "app-password"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.alerts.SetAlertsOn(ctx, true); err != nil {
		t.Fatal(err)
	}
	e.exec(t, `INSERT INTO alerts_sent (posting_id, kind, state, at) VALUES (?, 'instant', 'sent', ?)`, pid, now)
	e.exec(t, `INSERT INTO secret_fallback (name, nonce, ciphertext) VALUES ('made.up', x'00', x'00')`)
	e.sec.m["made.up.other"] = "made-up-" + "stray-value"
}

// counts returns the row count of every app table.
func counts(t *testing.T, conn *sql.DB) map[string]int {
	t.Helper()
	ctx := context.Background()
	tables, err := db.AppTables(ctx, conn)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]int{}
	for _, table := range tables {
		var n int
		if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM "`+table+`"`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		out[table] = n
	}
	return out
}

func TestRemoveAllData(t *testing.T) {
	ctx := context.Background()
	e := newEraseEnv(t)
	e.seed(t)
	for table, n := range counts(t, e.conn) {
		if n == 0 {
			t.Errorf("table %s was not seeded: add it to seed", table)
		}
	}
	oldKey := e.sec.m[vault.KeyName]
	if len(e.sec.m) < 4 || oldKey == "" {
		t.Fatalf("secrets not seeded: %d", len(e.sec.m))
	}

	if err := e.settings.RemoveAllData(ctx); err != nil {
		t.Fatal(err)
	}

	// Every table is empty, but for the new personal data key's check, as
	// on a fresh install.
	for table, n := range counts(t, e.conn) {
		want := 0
		if table == "settings" {
			want = 1
		}
		if n != want {
			t.Errorf("%s has %d rows after removing all data", table, n)
		}
	}
	var key string
	if err := e.conn.QueryRow(`SELECT key FROM settings`).Scan(&key); err != nil || key != keyCheckSetting {
		t.Errorf("setting left = %q, %v", key, err)
	}
	var applied int
	if err := e.conn.QueryRow(`SELECT count(*) FROM goose_db_version`).Scan(&applied); err != nil || applied == 0 {
		t.Errorf("the migration record was removed: %d, %v", applied, err)
	}
	// Every secret is gone; only a new personal data key exists.
	if len(e.sec.m) != 1 || e.sec.m[vault.KeyName] == "" || e.sec.m[vault.KeyName] == oldKey {
		t.Errorf("secrets after = %d names; want only a new personal data key", len(e.sec.m))
	}
	// The loops were stopped and started again.
	if n := e.starts.Load(); n != 2 {
		t.Errorf("background started %d times, want 2", n)
	}

	// The app works as a fresh install, without a restart.
	if v, err := e.home.GetHome(ctx); err != nil || !v.FirstRun || v.Matches != 0 || v.Slot.State != HomeSlotNone {
		t.Errorf("home after = %+v, %v", v, err)
	}
	if locked, _ := e.fb.IsLocked(ctx); locked {
		t.Error("personal data locked after removing all data")
	}
	if fb, err := e.fb.GetFactBank(ctx); err != nil || fb.Contact.FullName != "" {
		t.Errorf("fact bank after = %+v, %v", fb.Contact, err)
	}
	if _, err := e.fb.SaveContact(ctx, Contact{FullName: "Sam Ortiz"}); err != nil {
		t.Fatal(err)
	}
	// The new key persists: a restart opens the new contact.
	again, err := OpenPersonalStore(ctx, e.conn, e.sec, PersonalDeps{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if fb, err := again.factBank(ctx); err != nil || fb.Contact.FullName != "Sam Ortiz" {
		t.Errorf("after restart = %+v, %v", fb.Contact, err)
	}
	sl, err := e.rs.AddSlot(ctx, SlotInput{Adapter: SlotAdapterOpenAI, BaseURL: "http://localhost:11434/v1", Model: "made-up-next", APIKey: "made-up-" + "next-value"})
	if err != nil || !sl.HasKey || sl.LastError != "" {
		t.Fatalf("new slot = %+v, %v", sl, err)
	}
	src := e.addBoard(t)
	if src, err = e.sources.CheckSource(ctx, src.ID); err != nil || src.Health != SourceHealthOK || src.LastFetched != 2 {
		t.Fatalf("new source = %+v, %v", src, err)
	}
	if v, err := e.home.GetHome(ctx); err != nil || v.FirstRun || v.Matches == 0 {
		t.Errorf("home with new data = %+v, %v", v, err)
	}
}

// keepAll is a credential store whose DeleteAll removes nothing, like a
// system store that can't list Zelverra's entries.
type keepAll struct{ *memSecrets }

func (keepAll) DeleteAll(context.Context) error { return nil }

func TestRemoveAllDataDeletesNamedSecrets(t *testing.T) {
	ctx := context.Background()
	e := newEraseEnv(t)
	e.seed(t)
	sec := keepAll{e.sec}
	s := NewSettingsService(e.conn, sec, e.reg, PersonalEraseHook(e.personal))
	if err := s.RemoveAllData(ctx); err != nil {
		t.Fatal(err)
	}
	for name := range e.sec.m {
		if name != vault.KeyName && name != "made.up.other" {
			t.Errorf("a %s secret was left", strings.SplitN(name, ".", 2)[0])
		}
	}
}

// failDelete is a credential store that can't delete.
type failDelete struct{ *memSecrets }

func (failDelete) Delete(context.Context, string) error {
	return errors.New("delete secret from credential store: made-up failure")
}

func TestRemoveAllDataReportsSecretFailures(t *testing.T) {
	ctx := context.Background()
	e := newEraseEnv(t)
	e.seed(t)
	values := map[string]string{}
	for k, v := range e.sec.m {
		values[k] = v
	}
	s := NewSettingsService(e.conn, failDelete{e.sec}, e.reg)
	err := s.RemoveAllData(ctx)
	if err == nil {
		t.Fatal("a failed secret delete was not reported")
	}
	for _, v := range values {
		if strings.Contains(err.Error(), v) {
			t.Error("the error holds a secret's value")
		}
	}
	// The database part still happened, but for the note that the secrets
	// step is not finished.
	for table, n := range counts(t, e.conn) {
		want := 0
		if table == "settings" {
			want = 1
		}
		if n != want {
			t.Errorf("%s has %d rows", table, n)
		}
	}
	if _, err := e.settings.q.GetSetting(ctx, eraseSecretsPendingKey); err != nil {
		t.Errorf("no note that the secrets step is unfinished: %v", err)
	}
}

func TestRemoveAllDataStopsAReading(t *testing.T) {
	ctx := context.Background()
	e := newPersonalEnv(t)
	started := make(chan struct{})
	e.read = func(ctx context.Context, _ []PersonalDoc) (FactBank, ai.Reply, error) {
		close(started)
		<-ctx.Done()
		return FactBank{}, ai.Reply{}, ctx.Err()
	}
	e.slot(t, "openai", "http://localhost:11434/v1", "made-up-local")
	e.picked = []string{e.file(t, "resume.txt", "Robin Vale\nBaker at Made-up Bakery")}
	if _, err := e.im.ChooseFiles(ctx, FileResume); err != nil {
		t.Fatal(err)
	}
	if st, err := e.im.ReadFiles(ctx); err != nil || st.Reading != ReadingRunning {
		t.Fatalf("read = %+v, %v", st, err)
	}
	<-started
	s := NewSettingsService(e.conn, e.sec, nil, PersonalEraseHook(e.s))
	if err := s.RemoveAllData(ctx); err != nil {
		t.Fatal(err)
	}
	e.s.wait()
	// The stopped reading wrote nothing back.
	for table, n := range counts(t, e.conn) {
		if table != "settings" && n != 0 {
			t.Errorf("%s has %d rows after removing all data", table, n)
		}
	}
	if st, err := e.im.GetImport(ctx); err != nil || len(st.Files) != 0 || st.Reading != ReadingIdle {
		t.Errorf("import after = %+v, %v", st, err)
	}
	if _, err := e.fb.SaveSkill(ctx, Skill{Name: "Baking"}); err != nil {
		t.Errorf("save after: %v", err)
	}
}

func TestBackgroundEraseHook(t *testing.T) {
	var starts, running atomic.Int32
	b := NewBackground(context.Background(), func(ctx context.Context) {
		starts.Add(1)
		running.Add(1)
		<-ctx.Done()
		time.Sleep(10 * time.Millisecond) // a write finishing
		running.Add(-1)
	})
	h := b.EraseHook()
	// Not started: holding starts nothing on release.
	h.Hold(context.Background())()
	if starts.Load() != 0 {
		t.Fatal("release started loops that were not running")
	}
	b.Start()
	b.Start() // already running: no second copy
	for starts.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	release := h.Hold(context.Background())
	if running.Load() != 0 {
		t.Error("Hold returned before the loops ended")
	}
	release()
	for starts.Load() < 2 {
		time.Sleep(time.Millisecond)
	}
	if !b.Stop() || b.Stop() {
		t.Error("Stop does not report whether the loops ran")
	}
	if starts.Load() != 2 {
		t.Errorf("starts = %d, want 2", starts.Load())
	}
}

// blockingChecker's runs wait until they are cancelled.
type blockingChecker struct{ cancelled chan struct{} }

func (c blockingChecker) Check(ctx context.Context, _ ai.Doer) (float64, error) {
	<-ctx.Done()
	close(c.cancelled)
	return 1, nil
}
func (blockingChecker) Size() int         { return 1 }
func (blockingChecker) PassMark() float64 { return 0.5 }

func TestRouterEraseHookDropsCheckRuns(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	r := ai.NewRouter(e.conn, e.sec, nil)
	c := blockingChecker{cancelled: make(chan struct{})}
	rs := NewRouterService(e.conn, e.sec, func(string, any) {}, r, c)
	sl, err := rs.AddSlot(ctx, SlotInput{Adapter: SlotAdapterOpenAI, BaseURL: "http://localhost:11434/v1", Model: "made-up-model"})
	if err != nil || sl.Check.State != CheckRunning {
		t.Fatalf("slot = %+v, %v", sl, err)
	}
	h := RouterEraseHook(rs, r)
	release := h.Hold(ctx)
	<-c.cancelled
	if err := h.Reset(ctx); err != nil {
		t.Fatal(err)
	}
	release()
	rs.ServiceShutdown() // waits for the dropped run
	row, err := rs.row(ctx, sl.ID)
	if err != nil || row.CheckState != ai.CheckRunning || row.CheckScore.Valid {
		t.Errorf("a dropped run stored a result: %+v, %v", row, err)
	}
}

func TestPollerEraseHook(t *testing.T) {
	e := newEnv(t)
	PollerEraseHook(e.poller).Hold(context.Background())()
	src := e.addBoard(t)
	if s, err := e.sources.CheckSource(context.Background(), src.ID); err != nil || s.Health != SourceHealthOK {
		t.Errorf("check after release = %+v, %v", s, err)
	}
}

func TestExtractionEraseHook(t *testing.T) {
	w := extract.NewWorker(nil, nil, nil)
	if err := ExtractionEraseHook(w).Reset(context.Background()); err != nil || w.NoModel() {
		t.Errorf("reset = %v, no model %v", err, w.NoModel()) // extract tests cover Forget itself
	}
}

func TestRemoveAllDataNotAvailable(t *testing.T) {
	if err := (&SettingsService{}).RemoveAllData(context.Background()); err == nil {
		t.Error("removing all data with no database said it worked")
	}
}

// TestRemoveAllDataResumesChecking: the pause is a setting, so removing
// all data resumes checking, and the tray and screens are told.
func TestRemoveAllDataResumesChecking(t *testing.T) {
	ctx := context.Background()
	e := newEraseEnv(t)
	if err := e.sources.SetCheckingPaused(ctx, true); err != nil {
		t.Fatal(err)
	}
	var got []CheckingPausedEvent
	e.sources.emit = func(name string, data any) {
		if name == EventCheckingPaused {
			got = append(got, data.(CheckingPausedEvent))
		}
	}
	if err := e.settings.RemoveAllData(ctx); err != nil {
		t.Fatal(err)
	}
	if p, err := e.sources.GetCheckingPaused(ctx); err != nil || p {
		t.Errorf("after removing all data paused = %v %v, want false", p, err)
	}
	if len(got) != 1 || got[0].Paused {
		t.Errorf("events = %v, want one saying checking is not paused", got)
	}
}
