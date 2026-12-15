package services

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DingVersion3/zelverra/internal/sources"
)

func TestListAndGetPostings(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	src := e.addBoard(t)
	if _, err := e.sources.CheckSource(ctx, src.ID); err != nil {
		t.Fatal(err)
	}

	page, err := e.postings.ListPostings(ctx, PostingQuery{Sort: SortByTitle})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 2 || len(page.Postings) != 2 || page.Postings[0].Title != "Junior Robot Wrangler" {
		t.Fatalf("page = %+v", page)
	}
	p := page.Postings[0]
	if p.Company != "Acme Robotics" || p.Status != StatusFound || p.SourceName != "Acme Robotics" ||
		p.FoundAt == "" || p.PostedAt != "2026-12-01T09:00:00Z" || len(p.WorkModes) != 1 || p.WorkModes[0] != WorkModeRemote {
		t.Errorf("summary = %+v", p)
	}

	remote, err := e.postings.ListPostings(ctx, PostingQuery{WorkModes: []WorkMode{WorkModeRemote}})
	if err != nil || remote.Total != 1 {
		t.Errorf("remote filter = %+v %v", remote, err)
	}
	if _, err := e.postings.ListPostings(ctx, PostingQuery{Statuses: []PostingStatus{"bogus"}}); err == nil {
		t.Error("unknown status should fail")
	}

	d, err := e.postings.GetPosting(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if d.Description != "Wrangle robots." || d.ApplyURL == "" || d.Facts.State != stubFacts(p.ID).State {
		t.Errorf("detail = %+v", d)
	}
	if again, err := e.postings.ReadPostingAgain(ctx, p.ID); err != nil || again.Summary.ID != p.ID {
		t.Errorf("ReadPostingAgain = %+v, %v", again.Summary, err)
	}
	if len(d.Versions) != 1 || d.Versions[0].Kind != VersionFirstSeen || d.Versions[0].SeenAt == "" {
		t.Errorf("versions = %+v", d.Versions)
	}
	if _, err := e.postings.GetPosting(ctx, 9999); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("missing posting err = %v", err)
	}
}

func TestFilteredOutHiddenByDefault(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	src := e.addBoard(t)
	e.sources.CheckSource(ctx, src.ID)
	page, _ := e.postings.ListPostings(ctx, PostingQuery{})
	if err := e.postings.store.SetStatus(ctx, page.Postings[0].ID, string(StatusFilteredOut)); err != nil {
		t.Fatal(err)
	}
	if page, _ := e.postings.ListPostings(ctx, PostingQuery{}); page.Total != 1 {
		t.Errorf("filtered-out posting listed by default: %d", page.Total)
	}
	if page, _ := e.postings.ListPostings(ctx, PostingQuery{Statuses: []PostingStatus{StatusFilteredOut}}); page.Total != 1 {
		t.Errorf("asking for filtered-out should list it: %d", page.Total)
	}
}

func TestAddPostingLink(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()

	// A Greenhouse link is read through the board API.
	p, err := e.postings.AddPostingLink(ctx, PostingLinkInput{URL: "https://job-boards.greenhouse.io/acmerobotics/jobs/8"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Title != "Office Clerk" || p.Company != "Acme Robotics" || p.SourceName != "Pasted links" {
		t.Errorf("resolved = %+v", p)
	}

	// Adding the board later finds the same posting, not a second one.
	src := e.addBoard(t)
	e.sources.CheckSource(ctx, src.ID)
	if page, _ := e.postings.ListPostings(ctx, PostingQuery{}); page.Total != 2 {
		t.Errorf("total = %d, want 2 (the pasted job is the board's job 8)", page.Total)
	}

	// Any other site needs a title and company, and is never fetched.
	_, err = e.postings.AddPostingLink(ctx, PostingLinkInput{URL: "https://www.linkedin.com/jobs/view/123"})
	if !errors.Is(err, sources.ErrInvalidConfig) {
		t.Errorf("err = %v, want a request for title and company", err)
	}
	p, err = e.postings.AddPostingLink(ctx, PostingLinkInput{URL: "https://www.linkedin.com/jobs/view/123", Title: " Cashier ", Company: "Bolt Grocers"})
	if err != nil || p.Title != "Cashier" || p.URL != "https://www.linkedin.com/jobs/view/123" {
		t.Fatalf("manual = %+v %v", p, err)
	}
	// Pasting it again doesn't duplicate it.
	if _, err := e.postings.AddPostingLink(ctx, PostingLinkInput{URL: "https://www.linkedin.com/jobs/view/123", Title: "Cashier", Company: "Bolt Grocers"}); err != nil {
		t.Fatal(err)
	}
	if page, _ := e.postings.ListPostings(ctx, PostingQuery{}); page.Total != 3 {
		t.Errorf("total = %d, want 3", page.Total)
	}

	if _, err := e.postings.AddPostingLink(ctx, PostingLinkInput{URL: "job-boards.greenhouse.io/x"}); err == nil {
		t.Error("a link without https:// should be refused")
	}
	if _, err := e.postings.AddPostingLink(ctx, PostingLinkInput{URL: "https://job-boards.greenhouse.io/acmerobotics/jobs/404"}); err == nil {
		t.Error("a board link that 404s should fail")
	}
	// The pasted-links source is not a source the user manages.
	if list, _ := e.sources.ListSources(ctx); len(list) != 1 {
		t.Errorf("sources = %+v", list)
	}
}

func TestShortlist(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	p, err := e.postings.AddPostingLink(ctx, PostingLinkInput{URL: "https://example.com/jobs/1", Title: "Clerk", Company: "Acme"})
	if err != nil {
		t.Fatal(err)
	}
	if !p.CanShortlist {
		t.Error("a found posting can be shortlisted")
	}
	p, err = e.postings.Shortlist(ctx, p.ID)
	if err != nil || p.Status != StatusShortlisted || p.CanShortlist {
		t.Fatalf("shortlist = %+v %v", p, err)
	}
	if p, err = e.postings.Shortlist(ctx, p.ID); err != nil || p.Status != StatusShortlisted {
		t.Errorf("shortlisting twice should be a no-op: %+v %v", p, err)
	}
	e.postings.store.SetStatus(ctx, p.ID, string(StatusApplied))
	if d, _ := e.postings.GetPosting(ctx, p.ID); d.Summary.CanShortlist {
		t.Error("an applied posting cannot be shortlisted")
	}
	if _, err := e.postings.Shortlist(ctx, p.ID); err == nil || !strings.Contains(err.Error(), "already applied") {
		t.Errorf("err = %v", err)
	}
	if _, err := e.postings.Shortlist(ctx, 9999); err == nil {
		t.Error("missing posting should fail")
	}
}

// Until extraction lands, the stub covers every state with lists never nil.
func TestStubFacts(t *testing.T) {
	seen := map[ExtractionState]bool{}
	for id := int64(1); id <= 5; id++ {
		f := stubFacts(id)
		seen[f.State] = true
		if f.Stack == nil || f.WorkModes == nil || f.Locations == nil || f.Ambiguities == nil {
			t.Errorf("stub %d has a nil list: %+v", id, f)
		}
		if (f.State == ExtractionDone) != (f.Salary != nil) || (f.State == ExtractionFailed) != (f.Error != "") {
			t.Errorf("stub %d facts don't fit its state: %+v", id, f)
		}
	}
	if len(seen) != 5 {
		t.Errorf("stub states = %v", seen)
	}
}
