package services

import (
	"context"

	"github.com/DingVersion3/zelverra/internal/ai"
	"github.com/DingVersion3/zelverra/internal/db/store"
	"github.com/DingVersion3/zelverra/internal/factread"
	"github.com/DingVersion3/zelverra/internal/resume"
)

// AppPersonalDeps connects the personal-data store to the text extractor,
// the resume reader and the AI router. pick opens the system's file picker.
// The router's liveness gate (ai.Router.Live) decides whether the managed
// slot counts; a router without one never counts it.
func AppPersonalDeps(router ai.Doer, pick func(ctx context.Context) ([]string, error)) PersonalDeps {
	var live func(store.ProviderSlot) bool
	if l, ok := router.(interface{ Live(store.ProviderSlot) bool }); ok {
		live = l.Live
	}
	return PersonalDeps{
		Live:      live,
		PickFiles: pick,
		ExtractText: func(ctx context.Context, name string, data []byte) (FileFormat, string, error) {
			f, text, err := resume.ExtractText(ctx, name, data)
			return FileFormat(f), text, err
		},
		ReadDraft: readDraft,
		AI:        router,
	}
}

// readDraft has factread read the docs and turns its draft into a fact
// bank draft.
func readDraft(ctx context.Context, d ai.Doer, docs []PersonalDoc) (FactBank, ai.Reply, error) {
	in := make([]factread.Doc, len(docs))
	for i, doc := range docs {
		in[i] = factread.Doc{Kind: string(doc.Kind), Text: doc.Text}
	}
	dr, reply, err := factread.Read(ctx, d, in)
	if err != nil {
		return FactBank{}, reply, err
	}
	fb := FactBank{
		Contact: Contact{FullName: dr.Contact.FullName, Email: dr.Contact.Email, Phone: dr.Contact.Phone,
			Location: dr.Contact.Location, Links: []ContactLink{}},
		Experience: []Experience{}, Education: []Education{}, Projects: []Project{}, Skills: []Skill{},
	}
	for _, l := range dr.Contact.Links {
		fb.Contact.Links = append(fb.Contact.Links, ContactLink{Label: l.Label, URL: l.URL})
	}
	for _, e := range dr.Experience {
		fb.Experience = append(fb.Experience, Experience{Title: e.Title, Company: e.Company, Location: e.Location,
			Start: e.Start, End: e.End, Summary: e.Summary})
	}
	for _, e := range dr.Education {
		fb.Education = append(fb.Education, Education{School: e.School, Degree: e.Degree, Field: e.Field, Start: e.Start, End: e.End})
	}
	for _, p := range dr.Projects {
		fb.Projects = append(fb.Projects, Project{Name: p.Name, URL: p.URL, Summary: p.Summary, Stack: append([]string{}, p.Stack...)})
	}
	for _, s := range dr.Skills {
		fb.Skills = append(fb.Skills, Skill{Name: s})
	}
	return fb, reply, nil
}
