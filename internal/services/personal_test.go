package services

import "testing"

// Every person in these tests is made up.

func averyFactBank() FactBank {
	return FactBank{
		Contact: Contact{FullName: "Avery Quinn", Email: "avery.quinn@example.com", Phone: "(555) 010-0142",
			Links: []ContactLink{{Label: "GitHub", URL: "https://github.com/example-avery"}}},
		Experience: []Experience{{ID: 1, Title: "Backend Developer", Company: "Lakeside Parcel Co.", Start: "Mar 2022", End: "Present"}},
		Skills:     []Skill{{ID: 4, Name: "Go"}, {ID: 5, Name: "PostgreSQL"}, {ID: 6, Name: "Docker"}, {ID: 7, Name: "Linux"}},
	}
}

func TestCopyPanelOf(t *testing.T) {
	p := copyPanelOf(averyFactBank(), "")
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
