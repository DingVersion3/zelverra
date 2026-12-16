package services

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

// personalStub serves a made-up person from memory so the personal-data
// screens can be built before the encrypted store lands. Nothing it holds
// is real, and nothing is saved between runs.
type personalStub struct {
	emit func(name string, data any)

	mu      sync.Mutex
	next    int64
	fb      FactBank
	files   []ImportedFile
	status  ImportStatus
	reads   int
	consent CloudConsent
}

// stubResumeText is the made-up resume's plain text.
const stubResumeText = `Avery Quinn
avery.quinn@example.com · (555) 010-0142 · Springfield, IL

Experience
Backend Developer, Lakeside Parcel Co. (Mar 2022 – Present)
Built the parcel tracking API in Go and PostgreSQL.

Support Engineer, Brightline Clinics (Jun 2020 – Feb 2022)
Kept the booking system running and wrote its runbooks.

Skills: Go, PostgreSQL, Docker, Linux`

func stubFactBank() FactBank {
	return FactBank{
		Contact: Contact{
			FullName: "Avery Quinn",
			Email:    "avery.quinn@example.com",
			Phone:    "(555) 010-0142",
			Location: "Springfield, IL",
			Links: []ContactLink{
				{Label: "GitHub", URL: "https://github.com/example-avery"},
				{Label: "Portfolio", URL: "https://avery.example.com"},
			},
		},
		Experience: []Experience{
			{ID: 1, Title: "Backend Developer", Company: "Lakeside Parcel Co.", Location: "Remote", Start: "Mar 2022", End: "Present",
				Summary: "Built the parcel tracking API in Go and PostgreSQL."},
			{ID: 2, Title: "Support Engineer", Company: "Brightline Clinics", Location: "Springfield, IL", Start: "Jun 2020", End: "Feb 2022",
				Summary: "Kept the booking system running and wrote its runbooks."},
		},
		Projects: []Project{
			{ID: 3, Name: "Shelf Scanner", URL: "https://github.com/example-avery/shelf-scanner",
				Summary: "A barcode app for a community food pantry.", Stack: []string{"Go", "SQLite"}},
		},
		Skills:    []Skill{{ID: 4, Name: "Go"}, {ID: 5, Name: "PostgreSQL"}, {ID: 6, Name: "Docker"}, {ID: 7, Name: "Linux"}},
		Education: []Education{{ID: 8, School: "Springfield Community College", Degree: "Associate", Field: "Computer Science", Start: "2018", End: "2020"}},
	}
}

func newPersonalStub(emit func(string, any)) *personalStub {
	return &personalStub{
		emit:   emit,
		next:   100,
		fb:     stubFactBank(),
		status: ImportStatus{Files: []ImportedFile{}, Reading: ReadingIdle},
		files:  []ImportedFile{},
		consent: CloudConsent{Models: []ConsentModel{
			{SlotID: 2, Name: "claude-sonnet-5-5 (Anthropic)"},
		}},
	}
}

func (s *personalStub) id() int64 { s.next++; return s.next }

func (s *personalStub) factBank(context.Context) (FactBank, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneFactBank(s.fb), nil
}

func (s *personalStub) saveContact(_ context.Context, c Contact) (Contact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.Links == nil {
		c.Links = []ContactLink{}
	}
	s.fb.Contact = c
	return c, nil
}

// saveIn adds v to list (ID 0) or replaces the entry with v's ID.
func saveIn[T any](list []T, v T, idOf func(*T) *int64, next func() int64) ([]T, T, error) {
	id := idOf(&v)
	if *id == 0 {
		*id = next()
		return append(list, v), v, nil
	}
	for i := range list {
		if *idOf(&list[i]) == *id {
			list[i] = v
			return list, v, nil
		}
	}
	var zero T
	return list, zero, fmt.Errorf("no entry %d", *id)
}

func (s *personalStub) saveExperience(_ context.Context, e Experience) (Experience, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var err error
	s.fb.Experience, e, err = saveIn(s.fb.Experience, e, func(x *Experience) *int64 { return &x.ID }, s.id)
	return e, err
}

func (s *personalStub) saveProject(_ context.Context, p Project) (Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.Stack == nil {
		p.Stack = []string{}
	}
	var err error
	s.fb.Projects, p, err = saveIn(s.fb.Projects, p, func(x *Project) *int64 { return &x.ID }, s.id)
	return p, err
}

func (s *personalStub) saveSkill(_ context.Context, sk Skill) (Skill, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var err error
	s.fb.Skills, sk, err = saveIn(s.fb.Skills, sk, func(x *Skill) *int64 { return &x.ID }, s.id)
	return sk, err
}

func (s *personalStub) saveEducation(_ context.Context, e Education) (Education, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var err error
	s.fb.Education, e, err = saveIn(s.fb.Education, e, func(x *Education) *int64 { return &x.ID }, s.id)
	return e, err
}

func deleteFrom[T any](list []T, id int64, idOf func(*T) int64) ([]T, error) {
	for i := range list {
		if idOf(&list[i]) == id {
			return append(list[:i], list[i+1:]...), nil
		}
	}
	return list, fmt.Errorf("no entry %d", id)
}

func (s *personalStub) deleteEntry(_ context.Context, section string, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var err error
	switch section {
	case "experience":
		s.fb.Experience, err = deleteFrom(s.fb.Experience, id, func(x *Experience) int64 { return x.ID })
	case "project":
		s.fb.Projects, err = deleteFrom(s.fb.Projects, id, func(x *Project) int64 { return x.ID })
	case "skill":
		s.fb.Skills, err = deleteFrom(s.fb.Skills, id, func(x *Skill) int64 { return x.ID })
	case "education":
		s.fb.Education, err = deleteFrom(s.fb.Education, id, func(x *Education) int64 { return x.ID })
	default:
		err = fmt.Errorf("unknown section %q", section)
	}
	return err
}

func (s *personalStub) importStatus(context.Context) (ImportStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statusLocked(), nil
}

func (s *personalStub) statusLocked() ImportStatus {
	st := s.status
	st.Files = append([]ImportedFile{}, s.files...)
	if st.Draft != nil {
		d := cloneFactBank(*st.Draft)
		st.Draft = &d
	}
	return st
}

// chooseFiles imports one made-up file of the kind asked for, as if the
// user picked it. Every third import is a scanned PDF with no text.
func (s *personalStub) chooseFiles(_ context.Context, kind FileKind) ([]ImportedFile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch kind {
	case FileResume, FileCoverLetter:
	default:
		return nil, fmt.Errorf("unknown file kind %q", kind)
	}
	n := len(s.files) + 1
	f := ImportedFile{ID: s.id(), Kind: kind, Format: FormatPDF, Size: 48_213, TextFound: n%3 != 0,
		ImportedAt: time.Now().UTC().Format(time.RFC3339)}
	if kind == FileResume {
		f.Name = fmt.Sprintf("avery-quinn-resume-%d.pdf", n)
	} else {
		f.Name, f.Format, f.Size = fmt.Sprintf("cover-letter-%d.docx", n), FormatDOCX, 12_087
	}
	s.files = append(s.files, f)
	return []ImportedFile{f}, nil
}

func (s *personalStub) removeFile(_ context.Context, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var err error
	s.files, err = deleteFrom(s.files, id, func(x *ImportedFile) int64 { return x.ID })
	return err
}

// readFiles cycles through every outcome so each state can be built:
// done, needs_consent, no_model, failed, then done again. Done and failed
// arrive 1.5 seconds later through import:reading.
func (s *personalStub) readFiles(context.Context) (ImportStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.files) == 0 {
		return ImportStatus{}, fmt.Errorf("import a resume or cover letter first")
	}
	outcome := []ReadingState{ReadingDone, ReadingNeedsConsent, ReadingNoModel, ReadingFailed}[s.reads%4]
	s.reads++
	s.status.Draft, s.status.Error, s.status.Model = nil, "", ""
	if outcome == ReadingNeedsConsent || outcome == ReadingNoModel {
		s.status.Reading = outcome
		return s.statusLocked(), nil
	}
	s.status.Reading = ReadingRunning
	go func() {
		time.Sleep(1500 * time.Millisecond)
		s.mu.Lock()
		s.status.Reading = outcome
		if outcome == ReadingDone {
			d := stubFactBank()
			d.Skills = append(d.Skills, Skill{ID: 0, Name: "Kubernetes"})
			s.status.Draft, s.status.Model = &d, "qwen3.5:9b (this computer)"
		} else {
			s.status.Error = "qwen3.5:9b (this computer): the model gave no answer within 10 minutes"
		}
		ev := ImportReadingEvent{State: s.status.Reading, Error: s.status.Error}
		s.mu.Unlock()
		if s.emit != nil {
			s.emit(EventImportReading, ev)
		}
	}()
	return s.statusLocked(), nil
}

func (s *personalStub) confirmDraft(_ context.Context, fb FactBank) (FactBank, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fb = cloneFactBank(fb)
	for i := range fb.Experience {
		fb.Experience[i].ID = s.id()
	}
	for i := range fb.Projects {
		fb.Projects[i].ID = s.id()
	}
	for i := range fb.Skills {
		fb.Skills[i].ID = s.id()
	}
	for i := range fb.Education {
		fb.Education[i].ID = s.id()
	}
	s.fb = fb
	s.status = ImportStatus{Reading: ReadingIdle}
	return cloneFactBank(fb), nil
}

func (s *personalStub) discardDraft(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status = ImportStatus{Reading: ReadingIdle}
	return nil
}

func (s *personalStub) cloudConsent(context.Context) (CloudConsent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.consent
	c.Models = append([]ConsentModel{}, c.Models...)
	return c, nil
}

func (s *personalStub) giveConsent(context.Context) (CloudConsent, error) {
	s.mu.Lock()
	s.consent.Given = true
	s.consent.GivenAt = time.Now().UTC().Format(time.RFC3339)
	for i := range s.consent.Models {
		s.consent.Models[i].Covered = true
	}
	s.mu.Unlock()
	return s.cloudConsent(context.Background())
}

func (s *personalStub) withdrawConsent(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.consent.Given, s.consent.GivenAt = false, ""
	for i := range s.consent.Models {
		s.consent.Models[i].Covered = false
	}
	return nil
}

func (s *personalStub) copyPanel(context.Context) (CopyPanel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	text := ""
	for _, f := range s.files {
		if f.Kind == FileResume && f.TextFound {
			text = stubResumeText
			break
		}
	}
	return copyPanelOf(s.fb, text), nil
}

// copyPanelOf lays the fact bank out as copyable groups, or falls back to
// the resume's plain text when the fact bank is empty.
func copyPanelOf(fb FactBank, plainText string) CopyPanel {
	var groups []CopyGroup
	add := func(g *CopyGroup, label, value string) {
		if v := strings.TrimSpace(value); v != "" {
			g.Fields = append(g.Fields, CopyField{Label: label, Value: v})
		}
	}
	keep := func(g CopyGroup) {
		if len(g.Fields) > 0 {
			groups = append(groups, g)
		}
	}

	c := CopyGroup{Title: "Contact"}
	add(&c, "Full name", fb.Contact.FullName)
	if first, last, ok := strings.Cut(strings.TrimSpace(fb.Contact.FullName), " "); ok {
		add(&c, "First name", first)
		add(&c, "Last name", last)
	}
	add(&c, "Email", fb.Contact.Email)
	add(&c, "Phone", fb.Contact.Phone)
	add(&c, "Location", fb.Contact.Location)
	for _, l := range fb.Contact.Links {
		add(&c, l.Label, l.URL)
	}
	keep(c)

	for _, e := range fb.Experience {
		g := CopyGroup{Title: joinNonEmpty(" · ", e.Title, e.Company)}
		add(&g, "Job title", e.Title)
		add(&g, "Company", e.Company)
		add(&g, "Location", e.Location)
		add(&g, "Start", e.Start)
		add(&g, "End", e.End)
		add(&g, "Summary", e.Summary)
		keep(g)
	}
	for _, e := range fb.Education {
		g := CopyGroup{Title: joinNonEmpty(" · ", e.School, e.Degree)}
		add(&g, "School", e.School)
		add(&g, "Degree", e.Degree)
		add(&g, "Field of study", e.Field)
		add(&g, "Start", e.Start)
		add(&g, "End", e.End)
		keep(g)
	}
	for _, p := range fb.Projects {
		g := CopyGroup{Title: p.Name}
		add(&g, "Name", p.Name)
		add(&g, "Link", p.URL)
		add(&g, "Summary", p.Summary)
		add(&g, "Stack", strings.Join(p.Stack, ", "))
		keep(g)
	}
	if len(fb.Skills) > 0 {
		names := make([]string, 0, len(fb.Skills))
		for _, s := range fb.Skills {
			names = append(names, s.Name)
		}
		g := CopyGroup{Title: "Skills"}
		add(&g, "Skills", strings.Join(names, ", "))
		keep(g)
	}

	switch {
	case len(groups) > 0:
		return CopyPanel{Source: CopyFromFactBank, Groups: groups}
	case strings.TrimSpace(plainText) != "":
		return CopyPanel{Source: CopyFromPlainText, Groups: []CopyGroup{}, PlainText: plainText}
	default:
		return CopyPanel{Source: CopyEmpty, Groups: []CopyGroup{}}
	}
}

func joinNonEmpty(sep string, parts ...string) string {
	var out []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, sep)
}

func cloneFactBank(fb FactBank) FactBank {
	out := fb
	out.Contact.Links = append([]ContactLink{}, fb.Contact.Links...)
	out.Experience = append([]Experience{}, fb.Experience...)
	out.Projects = make([]Project, len(fb.Projects))
	for i, p := range fb.Projects {
		p.Stack = append([]string{}, p.Stack...)
		out.Projects[i] = p
	}
	out.Skills = append([]Skill{}, fb.Skills...)
	out.Education = append([]Education{}, fb.Education...)
	return out
}
