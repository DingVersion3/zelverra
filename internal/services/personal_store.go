package services

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/DingVersion3/zelverra/internal/ai"
	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/dbtime"
	"github.com/DingVersion3/zelverra/internal/secrets"
	"github.com/DingVersion3/zelverra/internal/vault"
)

// Errors from these services are logged by Wails when they reach the
// frontend, so none of them may quote the user's details, a file's name or
// anything read from a file.

// Limits on what the fact bank holds.
const (
	maxEntriesPerSection = 200
	maxShortField        = 300
	maxLongField         = 4000
	maxLinks             = 20
	maxStack             = 50
	maxImportFiles       = 20
	// maxImportFileSize is the largest file imported: 10 MiB.
	maxImportFileSize = 10 << 20
	// extractTimeout bounds pulling text out of one file.
	extractTimeout = 20 * time.Second
	// readTimeout bounds one AI reading of the files.
	readTimeout = 30 * time.Minute
)

// Fact bank sections as stored.
const (
	sectionContact    = "contact"
	sectionExperience = "experience"
	sectionEducation  = "education"
	sectionProject    = "project"
	sectionSkill      = "skill"
)

// PersonalDoc is one imported file's text, handed to the draft reader.
type PersonalDoc struct {
	Kind FileKind
	Text string
}

// PersonalDeps are the parts the personal-data store stands on that live
// in other packages.
type PersonalDeps struct {
	// PickFiles opens the system's file picker and returns the paths
	// chosen; none when the user cancels.
	PickFiles func(ctx context.Context) ([]string, error)
	// ExtractText pulls plain text out of a file's bytes. It returns "" and
	// no error when the file holds no text.
	ExtractText func(ctx context.Context, name string, data []byte) (FileFormat, string, error)
	// ReadDraft has a model read the docs into fact bank fields.
	ReadDraft func(ctx context.Context, d ai.Doer, docs []PersonalDoc) (FactBank, ai.Reply, error)
	// AI sends the reading request; the router, in the app.
	AI ai.Doer
	// Live says whether a slot may be sent requests now (ai.Router.Live):
	// the managed slot only while the local model's Ollama runs at its
	// address. Nil counts the managed slot as never live.
	Live func(store.ProviderSlot) bool
}

// PersonalStore keeps the fact bank, imported files, the reading and the
// cloud consent in the database, sealed with the vault.
type PersonalStore struct {
	conn    *sql.DB
	q       *store.Queries
	vault   atomic.Pointer[vault.Vault] // nil while locked
	secrets secrets.Store               // set by OpenPersonalStore; erasing needs it
	deps    PersonalDeps
	emit    func(name string, data any)
	now     func() time.Time
	mu      sync.Mutex // one import or reading change at a time
	// writes is held for reading by fact bank and consent writes that do
	// not take mu, and for writing by hold, so erasing waits for them.
	writes sync.RWMutex
	reads  sync.WaitGroup
	// stop cancels the running reading; set while one runs, under mu.
	stop context.CancelCauseFunc
	// quitting is set, under mu, once the app quits: no reading starts.
	quitting bool
}

// errAppClosed stops a reading when the app quits.
var errAppClosed = errors.New(readingClosedMsg)

// readingClosedMsg is the error of a reading the app quit during.
const readingClosedMsg = "the app closed before the reading finished: read the files again"

// errConsentWithdrawn stops a reading when the cloud opt-in is withdrawn.
var errConsentWithdrawn = errors.New("the reading was stopped because you withdrew the cloud opt-in. Read again to use a local model")

// keyCheckSetting holds the vault's key check, which shows whether the key
// in the credential store is the one the data was sealed with.
const keyCheckSetting = "personal.key_check"

// OpenPersonalStore opens the data key and the store. A missing or
// different key does not stop the app: the store opens locked, every read
// or write of personal data says so, and the user can erase it.
func OpenPersonalStore(ctx context.Context, conn *sql.DB, sec secrets.Store, deps PersonalDeps, emit func(string, any)) (*PersonalStore, error) {
	q := store.New(conn)
	var check []byte
	saved, err := q.GetSetting(ctx, keyCheckSetting)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return nil, fmt.Errorf("read the personal data key check: %w", err)
	default:
		if check, err = base64.StdEncoding.DecodeString(saved); err != nil {
			return nil, errors.New("the personal data key check is damaged")
		}
	}
	v, check, verr := vault.Open(ctx, sec, check)
	if verr == nil {
		if err := q.UpsertSetting(ctx, store.UpsertSettingParams{Key: keyCheckSetting, Value: base64.StdEncoding.EncodeToString(check)}); err != nil {
			return nil, fmt.Errorf("save the personal data key check: %w", err)
		}
	}
	s, err := NewPersonalStore(ctx, conn, v, deps, emit)
	if err != nil {
		return nil, err
	}
	s.secrets = sec
	return s, nil
}

// locked reports whether the personal data can't be unlocked.
func (s *PersonalStore) locked() bool { return s.vault.Load() == nil }

// erase deletes all personal data and the cloud opt-in, and starts again
// with a new key. It works when the data is locked.
func (s *PersonalStore) erase(ctx context.Context) error {
	if s.secrets == nil {
		return errors.New("erasing personal data is not available")
	}
	release := s.hold()
	defer release()
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("erase personal data: %w", err)
	}
	defer tx.Rollback()
	q := s.q.WithTx(tx)
	for _, del := range []func(context.Context) error{q.DeleteAllFactEntries, q.DeleteAllPersonalFiles, q.DeleteImportReading, q.DeleteAllCloudConsent} {
		if err := del(ctx); err != nil {
			return fmt.Errorf("erase personal data: %w", err)
		}
	}
	if err := q.DeleteSetting(ctx, keyCheckSetting); err != nil {
		return fmt.Errorf("erase personal data: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("erase personal data: %w", err)
	}
	return s.newKey(ctx)
}

// hold stops personal-data work for an erase: it stops a running reading
// and waits for it to record how it ended, then keeps imports, readings
// and fact bank and consent writes waiting until release is called.
func (s *PersonalStore) hold() (release func()) {
	for {
		s.mu.Lock()
		if s.stop == nil {
			break
		}
		s.stop(errors.New("personal data erased"))
		s.mu.Unlock()
		s.reads.Wait()
	}
	s.writes.Lock()
	return func() {
		s.writes.Unlock()
		s.mu.Unlock()
	}
}

// StopReading stops a running reading because the app is quitting, and
// waits for it to record that it ended. No reading starts afterwards. A
// reading that ignores the cancel keeps StopReading waiting, so the caller
// bounds the wait (desktop.Stop); if the app exits first, the reading is
// still "running" in the database and the next start marks it failed.
func (s *PersonalStore) StopReading() {
	s.mu.Lock()
	s.quitting = true
	if s.stop != nil {
		s.stop(errAppClosed)
	}
	s.mu.Unlock()
	s.reads.Wait()
}

// newKey deletes the data key and starts again with a new one, once the
// data sealed with the old key is gone. Call it holding hold.
func (s *PersonalStore) newKey(ctx context.Context) error {
	if s.secrets == nil {
		return errors.New("erasing personal data is not available")
	}
	v, check, err := vault.Reset(ctx, s.secrets)
	if err == nil {
		if err = s.q.UpsertSetting(ctx, store.UpsertSettingParams{Key: keyCheckSetting, Value: base64.StdEncoding.EncodeToString(check)}); err != nil {
			err = fmt.Errorf("save the personal data key check: %w", err)
		}
	}
	if err != nil {
		// The old key may be gone: lock rather than seal new data with
		// it. A restart (or erasing again) makes a new key.
		s.vault.Store(nil)
		return err
	}
	s.vault.Store(v)
	return nil
}

// NewPersonalStore opens the personal-data store. A reading the app was
// closed during is marked failed.
func NewPersonalStore(ctx context.Context, conn *sql.DB, v *vault.Vault, deps PersonalDeps, emit func(string, any)) (*PersonalStore, error) {
	s := &PersonalStore{conn: conn, q: store.New(conn), deps: deps, emit: emit, now: time.Now}
	s.vault.Store(v)
	row, err := s.q.GetImportReading(ctx)
	if err == nil && ReadingState(row.State) == ReadingRunning {
		if err := s.saveReading(ctx, ReadingFailed, readingClosedMsg, nil, ""); err != nil {
			return nil, err
		}
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("read the import state: %w", err)
	}
	return s, nil
}

// NewPersonalServicesWith returns the four personal-data services backed
// by the store.
func NewPersonalServicesWith(d *PersonalStore) (*FactBankService, *ImportService, *ConsentService, *CopyPanelService) {
	return &FactBankService{d}, &ImportService{d}, &ConsentService{d}, &CopyPanelService{d}
}

// ConsentFor reports whether personal data may go to a cloud slot: the
// router's cloud-consent question.
func (s *PersonalStore) ConsentFor(ctx context.Context, c ai.SlotConfig) bool {
	rows, err := s.q.ListCloudConsent(ctx)
	if err != nil {
		return false
	}
	fp := ai.Fingerprint(c)
	return slices.ContainsFunc(rows, func(r store.CloudConsent) bool { return r.Fingerprint == fp })
}

// --- cleaning ---

// cleanField trims a value, drops control and invisible format characters
// (keeping line breaks when multiline), and caps its length.
// blankLetter reports whether r is a letter or symbol that draws nothing:
// the Hangul fillers and the blank braille pattern.
func blankLetter(r rune) bool {
	switch r {
	case '\u115f', '\u1160', '\u3164', '\uffa0', '\u2800':
		return true
	}
	return false
}

func cleanField(s string, max int, multiline bool) string {
	s = strings.ToValidUTF8(s, "")
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' && multiline:
			b.WriteRune(r)
		case r == '\t' || r == '\n' || r == '\r':
			b.WriteRune(' ')
		case unicode.IsControl(r), unicode.In(r, unicode.Cf) && r != '‍', blankLetter(r):
		default:
			b.WriteRune(r)
		}
	}
	s = strings.TrimSpace(b.String())
	if strings.Trim(s, "\u200d \n") == "" {
		return "" // a joiner alone joins nothing
	}
	if !multiline {
		s = strings.Join(strings.Fields(s), " ")
	}
	if utf8.RuneCountInString(s) > max {
		s = strings.TrimSpace(string([]rune(s)[:max]))
	}
	return s
}

// errBadLink is returned when a link is not a web address.
var errBadLink = errors.New("links must be web addresses: start them with https:// or http://, or write them plainly like github.com/you")

// webLink reports whether a cleaned link is a web address: http(s), or a
// plain address with no scheme at all. Anything else (javascript:, file:,
// data: and the like) is refused.
func webLink(u string) bool {
	if u == "" {
		return true
	}
	l := strings.ToLower(u)
	if strings.HasPrefix(l, "https://") || strings.HasPrefix(l, "http://") {
		return true
	}
	return !strings.ContainsAny(u, ":\\")
}

// contactLinksOK reports whether every link is a web address.
func contactLinksOK(c Contact) bool {
	for _, l := range c.Links {
		if !webLink(l.URL) {
			return false
		}
	}
	return true
}

func cleanContact(c Contact) Contact {
	out := Contact{
		FullName: cleanField(c.FullName, maxShortField, false),
		Email:    cleanField(c.Email, maxShortField, false),
		Phone:    cleanField(c.Phone, maxShortField, false),
		Location: cleanField(c.Location, maxShortField, false),
		Links:    []ContactLink{},
	}
	for _, l := range c.Links {
		l = ContactLink{Label: cleanField(l.Label, maxShortField, false), URL: cleanField(l.URL, maxShortField, false)}
		if l.URL != "" && len(out.Links) < maxLinks {
			if l.Label == "" {
				l.Label = "Link"
			}
			out.Links = append(out.Links, l)
		}
	}
	return out
}

func cleanExperience(e Experience) Experience {
	return Experience{ID: e.ID, Title: cleanField(e.Title, maxShortField, false), Company: cleanField(e.Company, maxShortField, false),
		Location: cleanField(e.Location, maxShortField, false), Start: cleanField(e.Start, maxShortField, false),
		End: cleanField(e.End, maxShortField, false), Summary: cleanField(e.Summary, maxLongField, true)}
}

func cleanEducation(e Education) Education {
	return Education{ID: e.ID, School: cleanField(e.School, maxShortField, false), Degree: cleanField(e.Degree, maxShortField, false),
		Field: cleanField(e.Field, maxShortField, false), Start: cleanField(e.Start, maxShortField, false), End: cleanField(e.End, maxShortField, false)}
}

func cleanProject(p Project) Project {
	out := Project{ID: p.ID, Name: cleanField(p.Name, maxShortField, false), URL: cleanField(p.URL, maxShortField, false),
		Summary: cleanField(p.Summary, maxLongField, true), Stack: []string{}}
	for _, item := range p.Stack {
		if item = cleanField(item, maxShortField, false); item != "" && len(out.Stack) < maxStack {
			out.Stack = append(out.Stack, item)
		}
	}
	return out
}

func cleanSkill(sk Skill) Skill {
	return Skill{ID: sk.ID, Name: cleanField(sk.Name, maxShortField, false)}
}

var errEmptyEntry = errors.New("fill in at least one field")

// --- fact bank ---

// errLockedOut is what every sealed read and write returns while the data
// key is missing or wrong.
var errLockedOut = errors.New("your saved details can't be unlocked: their key is missing from your system's credential store or is a different one. If your keyring is locked, unlock it and restart Zelverra; otherwise erase your personal data to start again")

func (s *PersonalStore) sealRaw(b []byte, purpose string) ([]byte, error) {
	vt := s.vault.Load()
	if vt == nil {
		return nil, errLockedOut
	}
	return vt.Seal(b, purpose)
}

func (s *PersonalStore) openRaw(sealed []byte, purpose string) ([]byte, error) {
	vt := s.vault.Load()
	if vt == nil {
		return nil, errLockedOut
	}
	return vt.Open(sealed, purpose)
}

func (s *PersonalStore) seal(v any, purpose string) ([]byte, error) {
	vt := s.vault.Load()
	if vt == nil {
		return nil, errLockedOut
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("encode: %w", err)
	}
	return vt.Seal(b, purpose)
}

func (s *PersonalStore) open(sealed []byte, purpose string, v any) error {
	vt := s.vault.Load()
	if vt == nil {
		return errLockedOut
	}
	b, err := vt.Open(sealed, purpose)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("decode saved details: %w", err)
	}
	return nil
}

func entryPurpose(section string) string { return "fact_entries.data:" + section }

func (s *PersonalStore) factBank(ctx context.Context) (FactBank, error) {
	return s.factBankFrom(ctx, s.q)
}

func (s *PersonalStore) factBankFrom(ctx context.Context, q *store.Queries) (FactBank, error) {
	rows, err := q.ListFactEntries(ctx)
	if err != nil {
		return FactBank{}, fmt.Errorf("read the fact bank: %w", err)
	}
	fb := FactBank{Contact: Contact{Links: []ContactLink{}}, Experience: []Experience{}, Projects: []Project{}, Skills: []Skill{}, Education: []Education{}}
	for _, r := range rows {
		var err error
		switch r.Section {
		case sectionContact:
			err = s.open(r.Data, entryPurpose(r.Section), &fb.Contact)
			if fb.Contact.Links == nil {
				fb.Contact.Links = []ContactLink{}
			}
		case sectionExperience:
			var e Experience
			err = s.open(r.Data, entryPurpose(r.Section), &e)
			e.ID = r.ID
			fb.Experience = append(fb.Experience, e)
		case sectionEducation:
			var e Education
			err = s.open(r.Data, entryPurpose(r.Section), &e)
			e.ID = r.ID
			fb.Education = append(fb.Education, e)
		case sectionProject:
			var p Project
			err = s.open(r.Data, entryPurpose(r.Section), &p)
			p.ID = r.ID
			if p.Stack == nil {
				p.Stack = []string{}
			}
			fb.Projects = append(fb.Projects, p)
		case sectionSkill:
			var sk Skill
			err = s.open(r.Data, entryPurpose(r.Section), &sk)
			sk.ID = r.ID
			fb.Skills = append(fb.Skills, sk)
		}
		if err != nil {
			return FactBank{}, fmt.Errorf("read the fact bank: %w", err)
		}
	}
	return fb, nil
}

// saveEntry adds (id 0) or updates one entry. The ID is not stored inside
// the sealed data; the row's id is the entry's ID.
func (s *PersonalStore) saveEntry(ctx context.Context, q *store.Queries, section string, id int64, v any) (int64, error) {
	data, err := s.seal(v, entryPurpose(section))
	if err != nil {
		return 0, fmt.Errorf("save the entry: %w", err)
	}
	now := dbtime.Format(s.now())
	if id == 0 {
		rows, err := q.ListFactEntries(ctx)
		if err != nil {
			return 0, fmt.Errorf("save the entry: %w", err)
		}
		n := 0
		for _, r := range rows {
			if r.Section == section {
				n++
			}
		}
		if n >= maxEntriesPerSection {
			return 0, fmt.Errorf("a section holds at most %d entries", maxEntriesPerSection)
		}
		pos, err := q.NextFactPosition(ctx, section)
		if err != nil {
			return 0, fmt.Errorf("save the entry: %w", err)
		}
		row, err := q.CreateFactEntry(ctx, store.CreateFactEntryParams{Section: section, Position: pos, Data: data, UpdatedAt: now})
		if err != nil {
			return 0, fmt.Errorf("save the entry: %w", err)
		}
		return row.ID, nil
	}
	n, err := q.UpdateFactEntry(ctx, store.UpdateFactEntryParams{Data: data, UpdatedAt: now, ID: id, Section: section})
	if err != nil {
		return 0, fmt.Errorf("save the entry: %w", err)
	}
	if n == 0 {
		return 0, errors.New("that entry no longer exists")
	}
	return id, nil
}

func (s *PersonalStore) saveContact(ctx context.Context, c Contact) (Contact, error) {
	s.writes.RLock()
	defer s.writes.RUnlock()
	c = cleanContact(c)
	if !contactLinksOK(c) {
		return Contact{}, errBadLink
	}
	rows, err := s.q.ListFactEntries(ctx)
	if err != nil {
		return Contact{}, fmt.Errorf("save the contact details: %w", err)
	}
	var id int64
	for _, r := range rows {
		if r.Section == sectionContact {
			id = r.ID
		}
	}
	if _, err := s.saveEntry(ctx, s.q, sectionContact, id, c); err != nil {
		return Contact{}, err
	}
	return c, nil
}

func (s *PersonalStore) saveExperience(ctx context.Context, e Experience) (Experience, error) {
	s.writes.RLock()
	defer s.writes.RUnlock()
	e = cleanExperience(e)
	if e.Title == "" && e.Company == "" && e.Summary == "" {
		return Experience{}, errEmptyEntry
	}
	id, err := s.saveEntry(ctx, s.q, sectionExperience, e.ID, withoutID(e))
	e.ID = id
	return e, err
}

func (s *PersonalStore) saveEducation(ctx context.Context, e Education) (Education, error) {
	s.writes.RLock()
	defer s.writes.RUnlock()
	e = cleanEducation(e)
	if e.School == "" && e.Degree == "" && e.Field == "" {
		return Education{}, errEmptyEntry
	}
	id, err := s.saveEntry(ctx, s.q, sectionEducation, e.ID, withoutID(e))
	e.ID = id
	return e, err
}

func (s *PersonalStore) saveProject(ctx context.Context, p Project) (Project, error) {
	s.writes.RLock()
	defer s.writes.RUnlock()
	p = cleanProject(p)
	if p.Name == "" && p.Summary == "" {
		return Project{}, errEmptyEntry
	}
	if !webLink(p.URL) {
		return Project{}, errBadLink
	}
	id, err := s.saveEntry(ctx, s.q, sectionProject, p.ID, withoutID(p))
	p.ID = id
	return p, err
}

func (s *PersonalStore) saveSkill(ctx context.Context, sk Skill) (Skill, error) {
	s.writes.RLock()
	defer s.writes.RUnlock()
	sk = cleanSkill(sk)
	if sk.Name == "" {
		return Skill{}, errors.New("enter the skill")
	}
	id, err := s.saveEntry(ctx, s.q, sectionSkill, sk.ID, withoutID(sk))
	sk.ID = id
	return sk, err
}

// withoutID zeroes an entry's ID before it is sealed.
func withoutID[T Experience | Education | Project | Skill](v T) T {
	switch x := any(&v).(type) {
	case *Experience:
		x.ID = 0
	case *Education:
		x.ID = 0
	case *Project:
		x.ID = 0
	case *Skill:
		x.ID = 0
	}
	return v
}

func (s *PersonalStore) deleteEntry(ctx context.Context, section string, id int64) error {
	s.writes.RLock()
	defer s.writes.RUnlock()
	switch section {
	case sectionExperience, sectionEducation, sectionProject, sectionSkill:
	default:
		return fmt.Errorf("unknown fact bank section %q", section)
	}
	n, err := s.q.DeleteFactEntry(ctx, store.DeleteFactEntryParams{ID: id, Section: section})
	if err != nil {
		return fmt.Errorf("delete the entry: %w", err)
	}
	if n == 0 {
		return errors.New("that entry no longer exists")
	}
	return nil
}

// --- imported files ---

func (s *PersonalStore) files(ctx context.Context) ([]ImportedFile, error) {
	rows, err := s.q.ListPersonalFiles(ctx)
	if err != nil {
		return nil, fmt.Errorf("list imported files: %w", err)
	}
	out := make([]ImportedFile, 0, len(rows))
	for _, r := range rows {
		name, err := s.openRaw(r.Name, "personal_files.name")
		if err != nil {
			return nil, fmt.Errorf("list imported files: %w", err)
		}
		out = append(out, ImportedFile{ID: r.ID, Kind: FileKind(r.Kind), Name: string(name), Format: FileFormat(r.Format),
			Size: r.Size, ImportedAt: r.ImportedAt, TextFound: r.TextFound != 0})
	}
	return out, nil
}

func (s *PersonalStore) importStatus(ctx context.Context) (ImportStatus, error) {
	files, err := s.files(ctx)
	if err != nil {
		return ImportStatus{}, err
	}
	st := ImportStatus{Files: files, Reading: ReadingIdle}
	row, err := s.q.GetImportReading(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return ImportStatus{}, fmt.Errorf("read the import state: %w", err)
	}
	st.Reading, st.Model = ReadingState(row.State), row.Model
	if row.Error != "" {
		// The error can quote a provider's reply, so it is sealed too.
		st.Error = "The last reading failed."
		if b, err := base64.StdEncoding.DecodeString(row.Error); err == nil {
			var msg string
			if s.open(b, "import_reading.error", &msg) == nil {
				st.Error = msg
			}
		}
	}
	if st.Reading == ReadingDone && len(row.Draft) > 0 {
		var d FactBank
		if err := s.open(row.Draft, "import_reading.draft", &d); err != nil {
			return ImportStatus{}, fmt.Errorf("read the draft: %w", err)
		}
		st.Draft = &d
	}
	return st, nil
}

func (s *PersonalStore) chooseFiles(ctx context.Context, kind FileKind) ([]ImportedFile, error) {
	if kind != FileResume && kind != FileCoverLetter {
		return nil, fmt.Errorf("unknown file kind %q", kind)
	}
	if s.deps.PickFiles == nil || s.deps.ExtractText == nil {
		return nil, errors.New("importing files is not available")
	}
	paths, err := s.deps.PickFiles(ctx)
	if err != nil {
		return nil, fmt.Errorf("open the file picker: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.q.ListPersonalFiles(ctx)
	if err != nil {
		return nil, fmt.Errorf("list imported files: %w", err)
	}
	if len(rows)+len(paths) > maxImportFiles {
		return nil, fmt.Errorf("import at most %d files", maxImportFiles)
	}
	out := []ImportedFile{}
	for i, path := range paths {
		f, err := s.importOne(ctx, kind, path)
		if err != nil {
			// Never the file's name: it may hold the user's.
			return out, fmt.Errorf("file %d of %d was not imported: %w", i+1, len(paths), err)
		}
		out = append(out, f)
	}
	return out, nil
}

// importOne reads one file, pulls out its text and stores both sealed.
func (s *PersonalStore) importOne(ctx context.Context, kind FileKind, path string) (ImportedFile, error) {
	// Check the kind of file before opening it: opening a named pipe or a
	// device can block for good.
	if info, err := os.Stat(path); err != nil {
		return ImportedFile{}, errors.New("it could not be opened")
	} else if !info.Mode().IsRegular() {
		return ImportedFile{}, errors.New("it is not a regular file")
	}
	fh, err := os.Open(path)
	if err != nil {
		return ImportedFile{}, errors.New("it could not be opened")
	}
	defer fh.Close()
	info, err := fh.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return ImportedFile{}, errors.New("it is not a regular file")
	}
	if info.Size() > maxImportFileSize {
		return ImportedFile{}, errors.New("the file is larger than 10 MB")
	}
	data, err := io.ReadAll(io.LimitReader(fh, maxImportFileSize+1))
	if err != nil {
		return ImportedFile{}, errors.New("it could not be read")
	}
	if len(data) > maxImportFileSize {
		return ImportedFile{}, errors.New("the file is larger than 10 MB")
	}
	name := cleanField(info.Name(), maxShortField, false)
	xctx, cancel := context.WithTimeout(ctx, extractTimeout)
	format, text, err := s.deps.ExtractText(xctx, name, data)
	cancel()
	if err != nil {
		return ImportedFile{}, err
	}
	sealedName, err := s.sealRaw([]byte(name), "personal_files.name")
	if err != nil {
		return ImportedFile{}, err
	}
	sealedContent, err := s.sealRaw(data, "personal_files.content")
	if err != nil {
		return ImportedFile{}, err
	}
	sealedText, err := s.sealRaw([]byte(text), "personal_files.text")
	if err != nil {
		return ImportedFile{}, err
	}
	found := strings.TrimSpace(text) != ""
	now := dbtime.Format(s.now())
	id, err := s.q.CreatePersonalFile(ctx, store.CreatePersonalFileParams{Kind: string(kind), Name: sealedName, Format: string(format),
		Size: int64(len(data)), Content: sealedContent, Text: sealedText, TextFound: boolInt(found), ImportedAt: now})
	if err != nil {
		return ImportedFile{}, fmt.Errorf("save it: %w", err)
	}
	return ImportedFile{ID: id, Kind: kind, Name: name, Format: format, Size: int64(len(data)), ImportedAt: now, TextFound: found}, nil
}

func (s *PersonalStore) removeFile(ctx context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, err := s.q.DeletePersonalFile(ctx, id)
	if err != nil {
		return fmt.Errorf("remove the file: %w", err)
	}
	if n == 0 {
		return errors.New("that file is no longer imported")
	}
	return nil
}

// docs returns the imported files' text, resumes first.
func (s *PersonalStore) docs(ctx context.Context) ([]PersonalDoc, error) {
	rows, err := s.q.ListPersonalFileTexts(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the imported files: %w", err)
	}
	var resumes, letters []PersonalDoc
	for _, r := range rows {
		if r.TextFound == 0 {
			continue
		}
		text, err := s.openRaw(r.Text, "personal_files.text")
		if err != nil {
			return nil, fmt.Errorf("read the imported files: %w", err)
		}
		d := PersonalDoc{Kind: FileKind(r.Kind), Text: string(text)}
		if d.Kind == FileResume {
			resumes = append(resumes, d)
		} else {
			letters = append(letters, d)
		}
	}
	return append(resumes, letters...), nil
}

// --- reading ---

func (s *PersonalStore) saveReading(ctx context.Context, state ReadingState, msg string, draft *FactBank, model string) error {
	var sealed []byte
	if draft != nil {
		var err error
		if sealed, err = s.seal(draft, "import_reading.draft"); err != nil {
			return fmt.Errorf("save the draft: %w", err)
		}
	}
	var sealedMsg string
	if msg != "" && s.vault.Load() != nil {
		b, err := s.seal(msg, "import_reading.error")
		if err != nil {
			return fmt.Errorf("save the import state: %w", err)
		}
		sealedMsg = base64.StdEncoding.EncodeToString(b)
	}
	if err := s.q.SaveImportReading(ctx, store.SaveImportReadingParams{State: string(state), Error: sealedMsg, Draft: sealed,
		Model: model, UpdatedAt: dbtime.Format(s.now())}); err != nil {
		return fmt.Errorf("save the import state: %w", err)
	}
	return nil
}

// route says whether a model can read personal data now: a local slot,
// or a cloud slot the user opted in to. Otherwise it says whether an
// opt-in would help.
func (s *PersonalStore) route(ctx context.Context) (ReadingState, error) {
	slots, err := s.q.ListSlots(ctx)
	if err != nil {
		return "", fmt.Errorf("list AI models: %w", err)
	}
	now := s.now()
	uncovered := false
	for _, sl := range slots {
		if ai.StateOf(sl, now) != ai.StateAvailable || !s.live(sl) {
			continue
		}
		cfg := ai.ConfigOf(sl)
		if ai.IsLocal(cfg.Adapter, cfg.BaseURL) || s.ConsentFor(ctx, cfg) {
			return ReadingRunning, nil
		}
		uncovered = true
	}
	if uncovered {
		return ReadingNeedsConsent, nil
	}
	return ReadingNoModel, nil
}

// live: see PersonalDeps.Live. A loopback slot counts as local, with no
// cloud opt-in asked, so the managed slot must not count while anything
// but Zelverra's local model could be listening at its address.
func (s *PersonalStore) live(sl store.ProviderSlot) bool {
	if sl.Managed == 0 {
		return true
	}
	return s.deps.Live != nil && s.deps.Live(sl)
}

func (s *PersonalStore) readFiles(ctx context.Context) (ImportStatus, error) {
	if s.deps.ReadDraft == nil || s.deps.AI == nil {
		return ImportStatus{}, errors.New("reading files is not available")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.quitting {
		return ImportStatus{}, errors.New("the app is closing")
	}
	if st, err := s.importStatus(ctx); err != nil || st.Reading == ReadingRunning {
		return st, err
	}
	docs, err := s.docs(ctx)
	if err != nil {
		return ImportStatus{}, err
	}
	if len(docs) == 0 {
		return ImportStatus{}, errors.New("import a resume or cover letter with text in it first")
	}
	state, err := s.route(ctx)
	if err != nil {
		return ImportStatus{}, err
	}
	if err := s.saveReading(ctx, state, "", nil, ""); err != nil {
		return ImportStatus{}, err
	}
	if state == ReadingRunning {
		ctx, cancel := context.WithCancelCause(context.Background())
		s.stop = cancel
		s.reads.Add(1)
		go s.read(ctx, docs)
	}
	return s.importStatus(ctx)
}

// read runs one reading in the background and records how it ended.
func (s *PersonalStore) read(parent context.Context, docs []PersonalDoc) {
	defer s.reads.Done()
	ctx, cancel := context.WithTimeout(parent, readTimeout)
	defer cancel()
	state, msg, model := ReadingDone, "", ""
	draft, reply, err := s.safeRead(ctx, docs)
	switch {
	case errors.Is(context.Cause(parent), errConsentWithdrawn):
		state, msg = ReadingFailed, "The reading was stopped because you withdrew the cloud opt-in. Read again to use a local model."
	case errors.Is(context.Cause(parent), errAppClosed):
		state, msg = ReadingFailed, readingClosedMsg
	case err != nil:
		state, msg = ReadingFailed, ai.PlainError(err, "")
		if errors.Is(err, ai.ErrNoSlot) {
			msg = "No AI model could read your files right now. " + msg
		}
	default:
		model = reply.Model
	}
	s.mu.Lock()
	s.stop = nil
	var d *FactBank
	if state == ReadingDone {
		d = &draft
	}
	serr := s.saveReading(context.Background(), state, msg, d, model)
	s.mu.Unlock()
	if serr != nil {
		state, msg = ReadingFailed, "the reading could not be saved"
	}
	if s.emit != nil {
		s.emit(EventImportReading, ImportReadingEvent{State: state, Error: msg})
	}
}

func (s *PersonalStore) safeRead(ctx context.Context, docs []PersonalDoc) (fb FactBank, reply ai.Reply, err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("an internal error stopped your files being read")
		}
	}()
	fb, reply, err = s.deps.ReadDraft(ctx, s.deps.AI, docs)
	return cleanDraft(fb), reply, err
}

// cleanDraft applies the fact bank's own cleaning to a draft and drops
// entries left empty.
func cleanDraft(fb FactBank) FactBank {
	out := FactBank{Contact: cleanContact(fb.Contact), Experience: []Experience{}, Education: []Education{}, Projects: []Project{}, Skills: []Skill{}}
	out.Contact.Links = slices.DeleteFunc(out.Contact.Links, func(l ContactLink) bool { return !webLink(l.URL) })
	for _, e := range fb.Experience {
		if e = cleanExperience(e); e.Title != "" || e.Company != "" || e.Summary != "" {
			e.ID = 0
			out.Experience = append(out.Experience, e)
		}
	}
	for _, e := range fb.Education {
		if e = cleanEducation(e); e.School != "" || e.Degree != "" || e.Field != "" {
			e.ID = 0
			out.Education = append(out.Education, e)
		}
	}
	for _, p := range fb.Projects {
		if p = cleanProject(p); p.Name != "" || p.Summary != "" {
			p.ID = 0
			if !webLink(p.URL) {
				p.URL = ""
			}
			out.Projects = append(out.Projects, p)
		}
	}
	for _, sk := range fb.Skills {
		if sk = cleanSkill(sk); sk.Name != "" {
			sk.ID = 0
			out.Skills = append(out.Skills, sk)
		}
	}
	return out
}

func (s *PersonalStore) confirmDraft(ctx context.Context, fb FactBank) (FactBank, error) {
	fb = cleanDraft(fb)
	for name, n := range map[string]int{"jobs": len(fb.Experience), "schools": len(fb.Education), "projects": len(fb.Projects), "skills": len(fb.Skills)} {
		if n > maxEntriesPerSection {
			return FactBank{}, fmt.Errorf("the fact bank holds at most %d %s", maxEntriesPerSection, name)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// A draft is saved only as the end of a finished reading; saving one
	// while another reading runs would let that reading land afterwards.
	if row, err := s.q.GetImportReading(ctx); err == nil && ReadingState(row.State) == ReadingRunning {
		return FactBank{}, errors.New("wait for the reading to finish")
	}
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return FactBank{}, fmt.Errorf("save the fact bank: %w", err)
	}
	defer tx.Rollback()
	q := s.q.WithTx(tx)
	if err := q.DeleteAllFactEntries(ctx); err != nil {
		return FactBank{}, fmt.Errorf("save the fact bank: %w", err)
	}
	if _, err := s.saveEntry(ctx, q, sectionContact, 0, fb.Contact); err != nil {
		return FactBank{}, err
	}
	for _, e := range fb.Experience {
		if _, err := s.saveEntry(ctx, q, sectionExperience, 0, e); err != nil {
			return FactBank{}, err
		}
	}
	for _, e := range fb.Education {
		if _, err := s.saveEntry(ctx, q, sectionEducation, 0, e); err != nil {
			return FactBank{}, err
		}
	}
	for _, p := range fb.Projects {
		if _, err := s.saveEntry(ctx, q, sectionProject, 0, p); err != nil {
			return FactBank{}, err
		}
	}
	for _, sk := range fb.Skills {
		if _, err := s.saveEntry(ctx, q, sectionSkill, 0, sk); err != nil {
			return FactBank{}, err
		}
	}
	if err := s.saveReadingWith(ctx, q, ReadingIdle); err != nil {
		return FactBank{}, err
	}
	saved, err := s.factBankFrom(ctx, q)
	if err != nil {
		return FactBank{}, err
	}
	if err := tx.Commit(); err != nil {
		return FactBank{}, fmt.Errorf("save the fact bank: %w", err)
	}
	return saved, nil
}

func (s *PersonalStore) saveReadingWith(ctx context.Context, q *store.Queries, state ReadingState) error {
	if err := q.SaveImportReading(ctx, store.SaveImportReadingParams{State: string(state), UpdatedAt: dbtime.Format(s.now())}); err != nil {
		return fmt.Errorf("save the import state: %w", err)
	}
	return nil
}

func (s *PersonalStore) discardDraft(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.importStatus(ctx)
	if err != nil {
		return err
	}
	if st.Reading == ReadingRunning {
		return errors.New("wait for the reading to finish")
	}
	return s.saveReadingWith(ctx, s.q, ReadingIdle)
}

// --- consent ---

func (s *PersonalStore) cloudConsent(ctx context.Context) (CloudConsent, error) {
	rows, err := s.q.ListCloudConsent(ctx)
	if err != nil {
		return CloudConsent{}, fmt.Errorf("read the cloud opt-in: %w", err)
	}
	given := map[string]bool{}
	c := CloudConsent{Models: []ConsentModel{}}
	for _, r := range rows {
		given[r.Fingerprint] = true
		c.Given = true
		if r.GivenAt > c.GivenAt {
			c.GivenAt = r.GivenAt
		}
	}
	slots, err := s.q.ListSlots(ctx)
	if err != nil {
		return CloudConsent{}, fmt.Errorf("list AI models: %w", err)
	}
	for _, sl := range slots {
		cfg := ai.ConfigOf(sl)
		if sl.CheckState != ai.CheckPassed || ai.IsLocal(cfg.Adapter, cfg.BaseURL) {
			continue
		}
		fp := ai.Fingerprint(cfg)
		c.Models = append(c.Models, ConsentModel{SlotID: sl.ID, Name: ai.Describe(cfg), Key: consentKey(fp), Covered: given[fp]})
	}
	return c, nil
}

// consentKey names a cloud model's opt-in to the frontend without the
// address: it changes when the model, adapter or server changes.
func consentKey(fingerprint string) string {
	sum := sha256.Sum256([]byte(fingerprint))
	return hex.EncodeToString(sum[:12])
}

// errConsentStale is returned when the models the user was shown are not
// the cloud models there are now.
var errConsentStale = errors.New("the cloud models changed since this list was shown. Look at the list again before opting in")

// giveConsent opts in for exactly the cloud models the user was shown,
// named by their keys from cloudConsent. If any of them changed or is
// gone, or another cloud model is not covered and not shown, nothing is
// recorded.
func (s *PersonalStore) giveConsent(ctx context.Context, keys []string) (CloudConsent, error) {
	s.writes.RLock()
	defer s.writes.RUnlock()
	if len(keys) == 0 {
		return CloudConsent{}, errors.New("there is no cloud model to opt in to")
	}
	c, err := s.cloudConsent(ctx)
	if err != nil {
		return CloudConsent{}, err
	}
	shown := map[string]bool{}
	for _, k := range keys {
		shown[k] = true
	}
	byKey := map[string]bool{}
	for _, m := range c.Models {
		byKey[m.Key] = true
		if !m.Covered && !shown[m.Key] {
			return CloudConsent{}, errConsentStale
		}
	}
	for k := range shown {
		if !byKey[k] {
			return CloudConsent{}, errConsentStale
		}
	}
	slots, err := s.q.ListSlots(ctx)
	if err != nil {
		return CloudConsent{}, fmt.Errorf("list AI models: %w", err)
	}
	now := dbtime.Format(s.now())
	for _, sl := range slots {
		fp := ai.Fingerprint(ai.ConfigOf(sl))
		if !shown[consentKey(fp)] || sl.CheckState != ai.CheckPassed {
			continue
		}
		if err := s.q.AddCloudConsent(ctx, store.AddCloudConsentParams{Fingerprint: fp, GivenAt: now}); err != nil {
			return CloudConsent{}, fmt.Errorf("save the cloud opt-in: %w", err)
		}
	}
	return s.cloudConsent(ctx)
}

func (s *PersonalStore) withdrawConsent(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.q.DeleteAllCloudConsent(ctx); err != nil {
		return fmt.Errorf("withdraw the cloud opt-in: %w", err)
	}
	// A reading may already be sending to a cloud model: stop it. One on
	// a local model stops too; the user can read again.
	if s.stop != nil {
		s.stop(errConsentWithdrawn)
	}
	return nil
}

// --- copy panel ---

func (s *PersonalStore) copyPanel(ctx context.Context) (CopyPanel, error) {
	fb, err := s.factBank(ctx)
	if err != nil {
		return CopyPanel{}, err
	}
	docs, err := s.docs(ctx)
	if err != nil {
		return CopyPanel{}, err
	}
	text := ""
	// The latest resume with text; a cover letter only when there is none.
	for _, d := range docs {
		if d.Kind == FileResume {
			text = d.Text
		}
	}
	if text == "" && len(docs) > 0 {
		text = docs[len(docs)-1].Text
	}
	return copyPanelOf(fb, text), nil
}

// wait blocks until background readings end; for tests.
func (s *PersonalStore) wait() { s.reads.Wait() }
