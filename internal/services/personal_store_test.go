package services

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DingVersion3/zelverra/internal/ai"
	"github.com/DingVersion3/zelverra/internal/db"
	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/dbtime"
	"github.com/DingVersion3/zelverra/internal/vault"
)

// Every person in these tests is made up.

type personalEnv struct {
	conn   *sql.DB
	q      *store.Queries
	sec    *memSecrets
	s      *PersonalStore
	fb     *FactBankService
	im     *ImportService
	cs     *ConsentService
	cp     *CopyPanelService
	dir    string
	picked []string
	read   func(ctx context.Context, docs []PersonalDoc) (FactBank, ai.Reply, error)

	mu     sync.Mutex
	events []ImportReadingEvent
	gotDoc []PersonalDoc
}

func newPersonalEnv(t *testing.T) *personalEnv {
	t.Helper()
	ctx := context.Background()
	e := &personalEnv{dir: t.TempDir(), sec: &memSecrets{m: map[string]string{}}}
	conn, err := db.Open(ctx, filepath.Join(e.dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	e.conn, e.q = conn, store.New(conn)
	e.open(t)
	return e
}

// open (re)opens the store on the same database and key, as an app
// restart does.
func (e *personalEnv) open(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	deps := PersonalDeps{
		PickFiles: func(context.Context) ([]string, error) { return e.picked, nil },
		ExtractText: func(_ context.Context, name string, data []byte) (FileFormat, string, error) {
			if bytes.HasPrefix(data, []byte("BAD")) {
				return "", "", errors.New("only PDF, Word (.docx), .txt and .md files can be imported")
			}
			if bytes.HasPrefix(data, []byte("SCAN")) {
				return FormatPDF, "", nil
			}
			return FormatText, string(data), nil
		},
		ReadDraft: func(ctx context.Context, _ ai.Doer, docs []PersonalDoc) (FactBank, ai.Reply, error) {
			e.mu.Lock()
			e.gotDoc = docs
			e.mu.Unlock()
			if e.read != nil {
				return e.read(ctx, docs)
			}
			return FactBank{Contact: Contact{FullName: " Robin  Vale​ "}, Skills: []Skill{{Name: "Go"}, {Name: " "}},
				Experience: []Experience{{ID: 77, Title: "Baker", Company: "Made-up Bakery"}, {}}}, ai.Reply{Model: "qwen3.5:9b"}, nil
		},
		AI: struct{ ai.Doer }{},
	}
	emit := func(name string, data any) {
		if name == EventImportReading {
			e.mu.Lock()
			e.events = append(e.events, data.(ImportReadingEvent))
			e.mu.Unlock()
		}
	}
	s, err := OpenPersonalStore(ctx, e.conn, e.sec, deps, emit)
	if err != nil {
		t.Fatal(err)
	}
	e.s = s
	e.fb, e.im, e.cs, e.cp = NewPersonalServicesWith(s)
}

func (e *personalEnv) file(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(e.dir, name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func (e *personalEnv) slot(t *testing.T, adapter, base, model string) int64 {
	t.Helper()
	ctx := context.Background()
	row, err := e.q.CreateSlot(ctx, store.CreateSlotParams{Adapter: adapter, BaseUrl: base, Model: model, CreatedAt: dbtime.Format(time.Now())})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.q.SetSlotCheck(ctx, store.SetSlotCheckParams{CheckState: ai.CheckPassed, ID: row.ID}); err != nil {
		t.Fatal(err)
	}
	return row.ID
}

// rawContains reports whether any personal-data table holds s in plain
// text.
func (e *personalEnv) rawContains(t *testing.T, s string) bool {
	t.Helper()
	for _, q := range []string{
		"SELECT data FROM fact_entries",
		"SELECT name FROM personal_files", "SELECT content FROM personal_files", "SELECT text FROM personal_files",
		"SELECT COALESCE(draft, x'') FROM import_reading", "SELECT error FROM import_reading",
	} {
		rows, err := e.conn.Query(q)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var b []byte
			if err := rows.Scan(&b); err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(b, []byte(s)) {
				rows.Close()
				return true
			}
		}
		rows.Close()
	}
	return false
}

func TestPersonalFactBank(t *testing.T) {
	ctx := context.Background()
	e := newPersonalEnv(t)

	fb, err := e.fb.GetFactBank(ctx)
	if err != nil || fb.Experience == nil || fb.Skills == nil || fb.Contact.Links == nil || fb.Contact.FullName != "" {
		t.Fatalf("empty fact bank = %+v, %v", fb, err)
	}
	c, err := e.fb.SaveContact(ctx, Contact{FullName: "  Robin\tVale ", Email: "robin.vale@example.com",
		Links: []ContactLink{{URL: "https://robin.example.com"}, {Label: "Empty"}}})
	if err != nil || c.FullName != "Robin Vale" || len(c.Links) != 1 || c.Links[0].Label != "Link" {
		t.Errorf("SaveContact = %+v, %v", c, err)
	}
	if _, err := e.fb.SaveContact(ctx, Contact{FullName: "Robin Vale", Phone: "(555) 010-0199"}); err != nil {
		t.Fatal(err)
	}
	job, err := e.fb.SaveExperience(ctx, Experience{Title: "Baker", Company: "Made-up Bakery", Summary: "Line one\nLine two\x00"})
	if err != nil || job.ID == 0 || job.Summary != "Line one\nLine two" {
		t.Fatalf("SaveExperience = %+v, %v", job, err)
	}
	job.Title = "Head baker"
	if got, err := e.fb.SaveExperience(ctx, job); err != nil || got.ID != job.ID {
		t.Errorf("update = %+v, %v", got, err)
	}
	if _, err := e.fb.SaveExperience(ctx, Experience{}); !errors.Is(err, errEmptyEntry) {
		t.Errorf("empty entry = %v", err)
	}
	if _, err := e.fb.SaveExperience(ctx, Experience{ID: 9999, Title: "x"}); err == nil {
		t.Error("updating a missing entry worked")
	}
	// An ID from another section is not that section's entry.
	if _, err := e.fb.SaveSkill(ctx, Skill{ID: job.ID, Name: "Go"}); err == nil {
		t.Error("a job's ID updated a skill")
	}
	sk, _ := e.fb.SaveSkill(ctx, Skill{Name: "Sourdough"})
	ed, _ := e.fb.SaveEducation(ctx, Education{School: "Made-up College"})
	p, err := e.fb.SaveProject(ctx, Project{Name: "Oven timer", Stack: []string{"Go", " "}})
	if err != nil || len(p.Stack) != 1 {
		t.Errorf("SaveProject = %+v, %v", p, err)
	}

	// After a restart everything is still there, and the database holds
	// none of it in plain text.
	e.open(t)
	fb, err = e.fb.GetFactBank(ctx)
	if err != nil || fb.Contact.Phone != "(555) 010-0199" || fb.Contact.Email != "" || len(fb.Experience) != 1 ||
		fb.Experience[0].Title != "Head baker" || fb.Experience[0].ID != job.ID || fb.Skills[0].ID != sk.ID ||
		fb.Education[0].ID != ed.ID || fb.Projects[0].Name != "Oven timer" {
		t.Errorf("after restart = %+v, %v", fb, err)
	}
	for _, s := range []string{"Robin", "Baker", "Sourdough", "Oven timer", "010-0199"} {
		if e.rawContains(t, s) {
			t.Errorf("the database holds %q in plain text", s)
		}
	}

	if err := e.fb.DeleteSkill(ctx, sk.ID); err != nil {
		t.Error(err)
	}
	if err := e.fb.DeleteSkill(ctx, sk.ID); err == nil {
		t.Error("deleting twice worked")
	}
	if err := e.fb.DeleteExperience(ctx, ed.ID); err == nil {
		t.Error("an education ID deleted a job")
	}

	// A lost key locks the data: no new key is made, nothing opens, and
	// nothing can be added under another key.
	key := e.sec.m[vault.KeyName]
	delete(e.sec.m, vault.KeyName)
	e.open(t)
	if locked, _ := e.fb.IsLocked(ctx); !locked || e.sec.m[vault.KeyName] != "" {
		t.Fatalf("locked = %v, key made = %v", locked, e.sec.m[vault.KeyName] != "")
	}
	if _, err := e.fb.GetFactBank(ctx); !errors.Is(err, errLockedOut) {
		t.Errorf("locked GetFactBank: %v", err)
	}
	if _, err := e.fb.SaveSkill(ctx, Skill{Name: "Rust"}); !errors.Is(err, errLockedOut) {
		t.Errorf("locked SaveSkill: %v", err)
	}
	if _, err := e.cp.GetCopyPanel(ctx); err == nil {
		t.Error("locked copy panel opened")
	}
	// A different key: locked too.
	other := &memSecrets{m: map[string]string{}}
	vault.Open(ctx, other, nil)
	e.sec.m[vault.KeyName] = other.m[vault.KeyName]
	e.open(t)
	if locked, _ := e.fb.IsLocked(ctx); !locked {
		t.Error("a different key unlocked")
	}
	// The key back (keyring unlocked again): everything opens.
	e.sec.m[vault.KeyName] = key
	e.open(t)
	if fb, err := e.fb.GetFactBank(ctx); err != nil || fb.Contact.FullName == "" {
		t.Fatalf("key back = %+v, %v", fb.Contact, err)
	}
	// Erasing works while locked and starts again empty.
	delete(e.sec.m, vault.KeyName)
	e.open(t)
	if err := e.fb.ErasePersonalData(ctx); err != nil {
		t.Fatal(err)
	}
	if locked, _ := e.fb.IsLocked(ctx); locked {
		t.Error("still locked after erasing")
	}
	fb, err = e.fb.GetFactBank(ctx)
	if err != nil || fb.Contact.FullName != "" || len(fb.Skills) != 0 {
		t.Errorf("after erasing = %+v, %v", fb, err)
	}
	if _, err := e.fb.SaveSkill(ctx, Skill{Name: "Rust"}); err != nil {
		t.Errorf("save after erasing: %v", err)
	}
	e.open(t) // the new key and check persist
	if fb, err := e.fb.GetFactBank(ctx); err != nil || len(fb.Skills) != 1 {
		t.Errorf("after restart = %+v, %v", fb, err)
	}
}

func TestPersonalImportAndRead(t *testing.T) {
	ctx := context.Background()
	e := newPersonalEnv(t)
	resume := "Robin Vale\nrobin.vale@example.com\nBaker at Made-up Bakery"

	// Unknown kind, a bad file, then two good files and a scan.
	if _, err := e.im.ChooseFiles(ctx, "photo"); err == nil {
		t.Error("unknown kind accepted")
	}
	e.picked = []string{e.file(t, "robin-vale-resume.txt", resume), e.file(t, "robin-vale.doc", "BAD")}
	files, err := e.im.ChooseFiles(ctx, FileResume)
	if err == nil || len(files) != 1 || strings.Contains(err.Error(), "robin") {
		t.Errorf("one bad file = %+v, %v", files, err)
	}
	e.picked = []string{e.file(t, "letter.txt", "Dear hiring team,\nRobin"), e.file(t, "scan.pdf", "SCAN")}
	if files, err = e.im.ChooseFiles(ctx, FileCoverLetter); err != nil || len(files) != 2 || files[1].TextFound {
		t.Fatalf("letters = %+v, %v", files, err)
	}
	e.picked = []string{e.dir}
	if _, err := e.im.ChooseFiles(ctx, FileResume); err == nil {
		t.Error("a folder was imported")
	}
	e.picked = nil
	if files, err := e.im.ChooseFiles(ctx, FileResume); err != nil || len(files) != 0 {
		t.Errorf("cancelled picker = %+v, %v", files, err)
	}
	if e.rawContains(t, "robin") || e.rawContains(t, "Robin") || e.rawContains(t, "hiring team") {
		t.Error("an imported file's name or text is in the database in plain text")
	}

	st, err := e.im.GetImport(ctx)
	if err != nil || len(st.Files) != 3 || st.Files[0].Name != "robin-vale-resume.txt" || st.Reading != ReadingIdle {
		t.Fatalf("GetImport = %+v, %v", st, err)
	}

	// The copy panel falls back to the resume's text.
	if p, err := e.cp.GetCopyPanel(ctx); err != nil || p.Source != CopyFromPlainText || p.PlainText != resume {
		t.Errorf("copy panel = %+v, %v", p, err)
	}

	// No model: no_model. Only a cloud model: needs_consent.
	if st, err = e.im.ReadFiles(ctx); err != nil || st.Reading != ReadingNoModel {
		t.Errorf("no model = %+v, %v", st, err)
	}
	cloud := e.slot(t, "anthropic", "", "claude-sonnet-5-5")
	if st, _ = e.im.ReadFiles(ctx); st.Reading != ReadingNeedsConsent {
		t.Errorf("cloud only = %+v", st)
	}
	c, err := e.cs.GetCloudConsent(ctx)
	if err != nil || c.Given || len(c.Models) != 1 || c.Models[0].SlotID != cloud || c.Models[0].Covered {
		t.Fatalf("consent = %+v, %v", c, err)
	}
	if c, err = e.cs.GiveCloudConsent(ctx, keysOf(c)); err != nil || !c.Given || !c.Models[0].Covered {
		t.Fatalf("give = %+v, %v", c, err)
	}

	// With consent the reading runs, resumes first, and ends done.
	if st, err = e.im.ReadFiles(ctx); err != nil || st.Reading != ReadingRunning {
		t.Fatalf("read = %+v, %v", st, err)
	}
	e.s.wait()
	st, _ = e.im.GetImport(ctx)
	if st.Reading != ReadingDone || st.Model != "qwen3.5:9b" || st.Draft == nil ||
		st.Draft.Contact.FullName != "Robin Vale" || len(st.Draft.Skills) != 1 || len(st.Draft.Experience) != 1 || st.Draft.Experience[0].ID != 0 {
		t.Errorf("done = %+v", st)
	}
	e.mu.Lock()
	if len(e.gotDoc) != 2 || e.gotDoc[0].Kind != FileResume || e.events[len(e.events)-1].State != ReadingDone {
		t.Errorf("docs = %+v, events = %+v", e.gotDoc, e.events)
	}
	e.mu.Unlock()
	if e.rawContains(t, "Made-up Bakery") {
		t.Error("the draft is in the database in plain text")
	}

	// Confirming replaces the fact bank and clears the draft.
	e.fb.SaveSkill(ctx, Skill{Name: "Old skill"})
	saved, err := e.im.ConfirmDraft(ctx, *st.Draft)
	if err != nil || len(saved.Skills) != 1 || saved.Skills[0].Name != "Go" || saved.Skills[0].ID == 0 {
		t.Errorf("ConfirmDraft = %+v, %v", saved, err)
	}
	if st, _ = e.im.GetImport(ctx); st.Reading != ReadingIdle || st.Draft != nil {
		t.Errorf("after confirm = %+v", st)
	}
	if p, _ := e.cp.GetCopyPanel(ctx); p.Source != CopyFromFactBank {
		t.Errorf("copy panel after confirm = %+v", p)
	}

	// A failed reading says why; withdrawing consent stops cloud reading.
	e.read = func(context.Context, []PersonalDoc) (FactBank, ai.Reply, error) {
		return FactBank{}, ai.Reply{}, &ai.OutputError{Err: errors.New("the reply was not valid")}
	}
	e.im.ReadFiles(ctx)
	e.s.wait()
	if st, _ = e.im.GetImport(ctx); st.Reading != ReadingFailed || st.Error == "" {
		t.Errorf("failed = %+v", st)
	}
	if err := e.cs.WithdrawCloudConsent(ctx); err != nil {
		t.Fatal(err)
	}
	if st, _ = e.im.ReadFiles(ctx); st.Reading != ReadingNeedsConsent {
		t.Errorf("after withdrawing = %+v", st)
	}
	// A local model needs no consent.
	e.slot(t, "openai", "http://localhost:11434/v1", "qwen3.5:9b")
	e.read = nil
	if st, _ = e.im.ReadFiles(ctx); st.Reading != ReadingRunning {
		t.Errorf("local = %+v", st)
	}
	e.s.wait()
	if err := e.im.DiscardDraft(ctx); err != nil {
		t.Error(err)
	}
	if st, _ = e.im.GetImport(ctx); st.Reading != ReadingIdle {
		t.Errorf("after discard = %+v", st)
	}
	for _, f := range st.Files {
		if err := e.im.RemoveFile(ctx, f.ID); err != nil {
			t.Error(err)
		}
	}
	if _, err := e.im.ReadFiles(ctx); err == nil {
		t.Error("reading with no files worked")
	}
}

func TestPersonalReadingSurvivesRestartAndPanic(t *testing.T) {
	ctx := context.Background()
	e := newPersonalEnv(t)
	e.picked = []string{e.file(t, "cv.txt", "Robin Vale")}
	e.im.ChooseFiles(ctx, FileResume)
	e.slot(t, "openai", "http://localhost:11434/v1", "qwen3.5:9b")

	e.read = func(context.Context, []PersonalDoc) (FactBank, ai.Reply, error) { panic("boom") }
	e.im.ReadFiles(ctx)
	e.s.wait()
	if st, _ := e.im.GetImport(ctx); st.Reading != ReadingFailed || !strings.Contains(st.Error, "internal error") {
		t.Errorf("after a panic = %+v", st)
	}

	// The app closed mid-reading: the next start marks it failed.
	if err := e.s.saveReading(ctx, ReadingRunning, "", nil, ""); err != nil {
		t.Fatal(err)
	}
	e.open(t)
	if st, _ := e.im.GetImport(ctx); st.Reading != ReadingFailed || !strings.Contains(st.Error, "closed") {
		t.Errorf("after a restart = %+v", st)
	}
}

func TestPersonalConsentFollowsTheSlot(t *testing.T) {
	ctx := context.Background()
	e := newPersonalEnv(t)
	if _, err := e.cs.GiveCloudConsent(ctx, nil); err == nil {
		t.Error("consent with no cloud model worked")
	}
	id := e.slot(t, "openai", "https://api.example.com/v1", "big-model")
	e.slot(t, "openai", "http://192.168.1.20:11434/v1", "home-model") // local: never listed
	c, _ := e.cs.GetCloudConsent(ctx)
	if len(c.Models) != 1 {
		t.Fatalf("models = %+v", c.Models)
	}
	if _, err := e.cs.GiveCloudConsent(ctx, keysOf(c)); err != nil {
		t.Fatal(err)
	}
	cfg := ai.SlotConfig{Adapter: "openai", BaseURL: "https://API.example.com:443/v1/", Model: "big-model"}
	if !e.s.ConsentFor(ctx, cfg) {
		t.Error("same origin and model not covered")
	}
	// Moved to another server or model: not covered, and listed so.
	if err := e.q.UpdateSlotSettings(ctx, store.UpdateSlotSettingsParams{Adapter: "openai", BaseUrl: "https://other.example.com/v1", Model: "big-model", ID: id}); err != nil {
		t.Fatal(err)
	}
	e.q.SetSlotCheck(ctx, store.SetSlotCheckParams{CheckState: ai.CheckPassed, ID: id})
	cfg.BaseURL = "https://other.example.com/v1"
	if e.s.ConsentFor(ctx, cfg) {
		t.Error("consent followed the slot to a new server")
	}
	if c, _ := e.cs.GetCloudConsent(ctx); !c.Given || c.Models[0].Covered {
		t.Errorf("after the move = %+v", c)
	}
}

func TestPersonalDraftCaps(t *testing.T) {
	ctx := context.Background()
	e := newPersonalEnv(t)
	many := FactBank{}
	for range maxEntriesPerSection + 1 {
		many.Skills = append(many.Skills, Skill{Name: "Go"})
	}
	if _, err := e.im.ConfirmDraft(ctx, many); err == nil {
		t.Error("a draft over the cap was saved")
	}
	if got := cleanField(strings.Repeat("é", maxShortField+10), maxShortField, false); len([]rune(got)) != maxShortField {
		t.Errorf("cap = %d runes", len([]rune(got)))
	}
}

func keysOf(c CloudConsent) []string {
	var keys []string
	for _, m := range c.Models {
		keys = append(keys, m.Key)
	}
	return keys
}

// TestPersonalConsentCoversOnlyWhatWasShown: a cloud model that passed
// its checks after the list was shown is not covered by an opt-in given
// from that list.
func TestPersonalConsentCoversOnlyWhatWasShown(t *testing.T) {
	ctx := context.Background()
	e := newPersonalEnv(t)
	e.slot(t, "anthropic", "", "claude-sonnet-5-5")
	shown, _ := e.cs.GetCloudConsent(ctx)
	if len(shown.Models) != 1 || len(shown.Models[0].Key) != 24 {
		t.Fatalf("models = %+v", shown.Models)
	}
	e.slot(t, "openai", "https://api.example.com/v1", "big-model") // passes while the dialog is open
	for _, keys := range [][]string{keysOf(shown), {"not-a-key"}, append(keysOf(shown), "not-a-key")} {
		if _, err := e.cs.GiveCloudConsent(ctx, keys); !errors.Is(err, errConsentStale) {
			t.Errorf("keys %v: err = %v", keys, err)
		}
	}
	if c, _ := e.cs.GetCloudConsent(ctx); c.Given {
		t.Fatal("a stale opt-in was recorded")
	}
	now, _ := e.cs.GetCloudConsent(ctx)
	c, err := e.cs.GiveCloudConsent(ctx, keysOf(now))
	if err != nil || !c.Given || len(c.Models) != 2 || !c.Models[0].Covered || !c.Models[1].Covered {
		t.Fatalf("give = %+v, %v", c, err)
	}
	// Already covered models need not be shown again for a new one.
	e.slot(t, "openai", "https://other.example.com/v1", "m3")
	c, _ = e.cs.GetCloudConsent(ctx)
	if _, err := e.cs.GiveCloudConsent(ctx, []string{c.Models[2].Key}); err != nil {
		t.Errorf("adding one model: %v", err)
	}
}

// TestPersonalWithdrawStopsReading: withdrawing the opt-in stops a
// reading already under way.
func TestPersonalWithdrawStopsReading(t *testing.T) {
	ctx := context.Background()
	e := newPersonalEnv(t)
	e.picked = []string{e.file(t, "robin.txt", "Robin Vale, baker")}
	if _, err := e.im.ChooseFiles(ctx, FileResume); err != nil {
		t.Fatal(err)
	}
	e.slot(t, "anthropic", "", "claude-sonnet-5-5")
	c, _ := e.cs.GetCloudConsent(ctx)
	if _, err := e.cs.GiveCloudConsent(ctx, keysOf(c)); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	e.read = func(ctx context.Context, _ []PersonalDoc) (FactBank, ai.Reply, error) {
		close(started)
		<-ctx.Done()
		return FactBank{}, ai.Reply{}, ctx.Err()
	}
	if st, err := e.im.ReadFiles(ctx); err != nil || st.Reading != ReadingRunning {
		t.Fatalf("read = %+v, %v", st, err)
	}
	<-started
	if _, err := e.im.ConfirmDraft(ctx, FactBank{Contact: Contact{FullName: "Robin Vale"}}); err == nil {
		t.Error("a draft was saved while a reading runs")
	}
	if err := e.cs.WithdrawCloudConsent(ctx); err != nil {
		t.Fatal(err)
	}
	e.s.wait()
	st, _ := e.im.GetImport(ctx)
	if st.Reading != ReadingFailed || !strings.Contains(st.Error, "withdrew") {
		t.Errorf("after withdraw = %+v", st)
	}
}

// TestPersonalErrorIsSealed: a provider error can quote the resume, so
// the reading's error is not stored in plain text.
func TestPersonalErrorIsSealed(t *testing.T) {
	ctx := context.Background()
	e := newPersonalEnv(t)
	e.picked = []string{e.file(t, "robin.txt", "Robin Vale, baker")}
	e.im.ChooseFiles(ctx, FileResume)
	e.slot(t, "openai", "http://localhost:11434/v1", "qwen3.5:9b")
	e.read = func(context.Context, []PersonalDoc) (FactBank, ai.Reply, error) {
		return FactBank{}, ai.Reply{}, errors.New("provider echoed: Robin Vale, baker")
	}
	e.im.ReadFiles(ctx)
	e.s.wait()
	st, _ := e.im.GetImport(ctx)
	if st.Reading != ReadingFailed || st.Error == "" {
		t.Fatalf("status = %+v", st)
	}
	if e.rawContains(t, "Robin Vale, baker") {
		t.Error("the error is in the database in plain text")
	}
}

// TestPersonalWebLinksOnly: links must be web addresses.
func TestPersonalWebLinksOnly(t *testing.T) {
	ctx := context.Background()
	e := newPersonalEnv(t)
	for _, u := range []string{"javascript:alert(1)", "JAVASCRIPT:alert(1)", "file:///etc/passwd", "data:text/html,x", "C:\\Users\\x", "\\\\host\\share"} {
		if _, err := e.fb.SaveContact(ctx, Contact{FullName: "Robin Vale", Links: []ContactLink{{Label: "x", URL: u}}}); !errors.Is(err, errBadLink) {
			t.Errorf("contact link %q: err = %v", u, err)
		}
		if _, err := e.fb.SaveProject(ctx, Project{Name: "Oven", URL: u}); !errors.Is(err, errBadLink) {
			t.Errorf("project URL %q: err = %v", u, err)
		}
	}
	for _, u := range []string{"https://robin.example.com", "HTTP://robin.example.com", "github.com/robin-vale", ""} {
		if _, err := e.fb.SaveProject(ctx, Project{Name: "Oven", URL: u}); err != nil {
			t.Errorf("project URL %q: %v", u, err)
		}
	}
	d := cleanDraft(FactBank{
		Contact:  Contact{Links: []ContactLink{{Label: "a", URL: "javascript:alert(1)"}, {Label: "b", URL: "https://robin.example.com"}}},
		Projects: []Project{{Name: "Oven", URL: "file:///etc/passwd"}},
	})
	if len(d.Contact.Links) != 1 || d.Contact.Links[0].Label != "b" || d.Projects[0].URL != "" {
		t.Errorf("draft = %+v", d)
	}
}

func TestCleanFieldBlanks(t *testing.T) {
	for _, in := range []string{"ㅤ", "ᅟᅠ", "⠀⠀", "ﾠ", "‍", " ‍‍ "} {
		if got := cleanField(in, 300, false); got != "" {
			t.Errorf("cleanField(%q) = %q, want empty", in, got)
		}
	}
	if got := cleanField("Robin \U0001F469‍\U0001F373", 300, false); got != "Robin \U0001F469‍\U0001F373" {
		t.Errorf("an emoji's joiner was dropped: %q", got)
	}
}
