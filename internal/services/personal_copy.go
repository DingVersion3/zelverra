package services

import "strings"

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
