package services

import (
	"context"
	"sync"
	"testing"
	"time"
)

// Every person in these tests is made up.

func TestFactBankServiceStub(t *testing.T) {
	ctx := context.Background()
	fbs, _, _, _ := NewPersonalServices(nil)

	fb, err := fbs.GetFactBank(ctx)
	if err != nil || fb.Contact.FullName != "Avery Quinn" || len(fb.Experience) != 2 {
		t.Fatalf("GetFactBank = %+v, %v", fb, err)
	}

	c, err := fbs.SaveContact(ctx, Contact{FullName: "Robin Vale", Email: "robin@example.com"})
	if err != nil || c.Links == nil {
		t.Errorf("SaveContact = %+v, %v", c, err)
	}

	e, err := fbs.SaveExperience(ctx, Experience{Title: "Cook", Company: "Made-up Diner"})
	if err != nil || e.ID == 0 {
		t.Fatalf("add experience = %+v, %v", e, err)
	}
	e.Title = "Head cook"
	if got, err := fbs.SaveExperience(ctx, e); err != nil || got.Title != "Head cook" {
		t.Errorf("update experience = %+v, %v", got, err)
	}
	if _, err := fbs.SaveExperience(ctx, Experience{ID: 9999}); err == nil {
		t.Error("updating a missing entry worked")
	}
	if err := fbs.DeleteExperience(ctx, e.ID); err != nil {
		t.Error(err)
	}
	if err := fbs.DeleteExperience(ctx, e.ID); err == nil {
		t.Error("deleting twice worked")
	}

	p, err := fbs.SaveProject(ctx, Project{Name: "Garden map"})
	if err != nil || p.ID == 0 || p.Stack == nil {
		t.Errorf("SaveProject = %+v, %v", p, err)
	}
	if err := fbs.DeleteProject(ctx, p.ID); err != nil {
		t.Error(err)
	}
	sk, err := fbs.SaveSkill(ctx, Skill{Name: "Rust"})
	if err != nil || sk.ID == 0 {
		t.Errorf("SaveSkill = %+v, %v", sk, err)
	}
	if err := fbs.DeleteSkill(ctx, sk.ID); err != nil {
		t.Error(err)
	}
	ed, err := fbs.SaveEducation(ctx, Education{School: "Made-up College"})
	if err != nil || ed.ID == 0 {
		t.Errorf("SaveEducation = %+v, %v", ed, err)
	}
	if err := fbs.DeleteEducation(ctx, ed.ID); err != nil {
		t.Error(err)
	}

	fb, _ = fbs.GetFactBank(ctx)
	fb.Skills[0].Name = "changed outside"
	if again, _ := fbs.GetFactBank(ctx); again.Skills[0].Name == "changed outside" {
		t.Error("GetFactBank hands out its own slices")
	}
}

func TestImportServiceStub(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	var events []ImportReadingEvent
	emit := func(name string, data any) {
		mu.Lock()
		defer mu.Unlock()
		if name == EventImportReading {
			events = append(events, data.(ImportReadingEvent))
		}
	}
	_, is, _, _ := NewPersonalServices(emit)

	if _, err := is.ReadFiles(ctx); err == nil {
		t.Error("reading with no files worked")
	}
	if _, err := is.ChooseFiles(ctx, "photo"); err == nil {
		t.Error("an unknown kind was accepted")
	}
	files, err := is.ChooseFiles(ctx, FileResume)
	if err != nil || len(files) != 1 || files[0].Kind != FileResume || !files[0].TextFound {
		t.Fatalf("ChooseFiles = %+v, %v", files, err)
	}

	// done, needs_consent, no_model, failed.
	st, err := is.ReadFiles(ctx)
	if err != nil || st.Reading != ReadingRunning {
		t.Fatalf("first read = %+v, %v", st, err)
	}
	waitFor := func(want ReadingState) ImportStatus {
		t.Helper()
		for range 50 {
			if st, _ := is.GetImport(ctx); st.Reading == want {
				return st
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("reading never reached %s", want)
		return ImportStatus{}
	}
	st = waitFor(ReadingDone)
	if st.Draft == nil || st.Model == "" {
		t.Errorf("done = %+v", st)
	}
	for _, want := range []ReadingState{ReadingNeedsConsent, ReadingNoModel} {
		if st, _ := is.ReadFiles(ctx); st.Reading != want {
			t.Errorf("read = %s, want %s", st.Reading, want)
		}
	}
	is.ReadFiles(ctx)
	if st := waitFor(ReadingFailed); st.Error == "" {
		t.Errorf("failed = %+v", st)
	}
	mu.Lock()
	if len(events) != 2 || events[0].State != ReadingDone || events[1].State != ReadingFailed {
		t.Errorf("events = %+v", events)
	}
	mu.Unlock()

	fb, err := is.ConfirmDraft(ctx, FactBank{Skills: []Skill{{Name: "Go"}}})
	if err != nil || len(fb.Skills) != 1 || fb.Skills[0].ID == 0 {
		t.Errorf("ConfirmDraft = %+v, %v", fb, err)
	}
	if err := is.DiscardDraft(ctx); err != nil {
		t.Error(err)
	}
	if err := is.RemoveFile(ctx, files[0].ID); err != nil {
		t.Error(err)
	}
	if st, _ := is.GetImport(ctx); len(st.Files) != 0 || st.Reading != ReadingIdle {
		t.Errorf("after remove = %+v", st)
	}
}

func TestConsentServiceStub(t *testing.T) {
	ctx := context.Background()
	_, _, cs, _ := NewPersonalServices(nil)
	c, err := cs.GetCloudConsent(ctx)
	if err != nil || c.Given || len(c.Models) == 0 || c.Models[0].Covered {
		t.Fatalf("default = %+v, %v", c, err)
	}
	if c, err = cs.GiveCloudConsent(ctx); err != nil || !c.Given || c.GivenAt == "" || !c.Models[0].Covered {
		t.Errorf("given = %+v, %v", c, err)
	}
	if err := cs.WithdrawCloudConsent(ctx); err != nil {
		t.Error(err)
	}
	if c, _ = cs.GetCloudConsent(ctx); c.Given || c.Models[0].Covered {
		t.Errorf("withdrawn = %+v", c)
	}
}

func TestCopyPanelOf(t *testing.T) {
	p := copyPanelOf(stubFactBank(), "")
	if p.Source != CopyFromFactBank || p.Groups[0].Title != "Contact" {
		t.Fatalf("panel = %+v", p)
	}
	want := map[string]string{"Full name": "Avery Quinn", "First name": "Avery", "Last name": "Quinn", "GitHub": "https://github.com/example-avery"}
	for _, f := range p.Groups[0].Fields {
		if v, ok := want[f.Label]; ok && v != f.Value {
			t.Errorf("%s = %q, want %q", f.Label, f.Value, v)
		}
		delete(want, f.Label)
	}
	if len(want) != 0 {
		t.Errorf("missing contact fields %v", want)
	}
	if p.Groups[1].Title != "Backend Developer · Lakeside Parcel Co." {
		t.Errorf("first job group = %q", p.Groups[1].Title)
	}
	last := p.Groups[len(p.Groups)-1]
	if last.Title != "Skills" || last.Fields[0].Value != "Go, PostgreSQL, Docker, Linux" {
		t.Errorf("skills = %+v", last)
	}
	// Blank fields are left out, and a group with none is dropped.
	p = copyPanelOf(FactBank{Experience: []Experience{{ID: 1, Title: " "}}}, "")
	if p.Source != CopyEmpty || p.Groups == nil {
		t.Errorf("blank = %+v", p)
	}
	p = copyPanelOf(FactBank{}, "Robin Vale\nrobin@example.com")
	if p.Source != CopyFromPlainText || p.PlainText == "" {
		t.Errorf("plain text = %+v", p)
	}
}

func TestCopyPanelServiceStub(t *testing.T) {
	ctx := context.Background()
	fbs, is, _, cps := NewPersonalServices(nil)
	if p, err := cps.GetCopyPanel(ctx); err != nil || p.Source != CopyFromFactBank {
		t.Errorf("panel = %+v, %v", p, err)
	}
	// Empty the fact bank: the panel falls back to the resume's text, or
	// to nothing without a resume.
	if _, err := is.ConfirmDraft(ctx, FactBank{}); err != nil {
		t.Fatal(err)
	}
	if p, _ := cps.GetCopyPanel(ctx); p.Source != CopyEmpty {
		t.Errorf("no resume = %+v", p)
	}
	is.ChooseFiles(ctx, FileResume)
	if p, _ := cps.GetCopyPanel(ctx); p.Source != CopyFromPlainText {
		t.Errorf("resume only = %+v", p)
	}
	fbs.SaveSkill(ctx, Skill{Name: "Go"})
	if p, _ := cps.GetCopyPanel(ctx); p.Source != CopyFromFactBank {
		t.Errorf("one skill = %+v", p)
	}
}
