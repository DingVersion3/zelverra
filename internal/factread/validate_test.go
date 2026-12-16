package factread

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// Made-up people only.
var sampleDocs = []Doc{
	{Kind: KindCoverLetter, Text: "Dear hiring team,\nI would love to join you. Reach me at avery.q@example.org or 555.010.0199.\nAvery"},
	{Kind: KindResume, Text: "Avery Quinn\nSpringfield, IL | Avery.Quinn@example.com | (555) 010-0142\n" +
		"github.com/averyquinn | https://www.averyquinn.dev/\n\nEXPERIENCE\nShift Lead, Bolt Grocers, Springfield, IL, Mar 2021 - Present\n" +
		"Lead a team of six cashiers.\n\nEDUCATION\nLincoln Community College, A.S. Business, 2017 - 2019\n\n" +
		"PROJECTS\nShelf Tracker (github.com/averyquinn/shelf-tracker): tracks stock with Python.\n\nSKILLS: Python, Excel"},
}

const validReply = `{
  "contact": {"full_name": "Avery Quinn", "email": "avery.quinn@example.com", "phone": "(555) 010-0142", "location": "Springfield, IL",
    "links": [{"label": "GitHub", "url": "github.com/averyquinn"}, {"label": "Site", "url": "https://www.averyquinn.dev/"}]},
  "experience": [{"title": "Shift Lead", "company": "Bolt Grocers", "location": "Springfield, IL", "start": "Mar 2021", "end": "Present", "summary": "Lead a team of six cashiers."}],
  "education": [{"school": "Lincoln Community College", "degree": "A.S.", "field": "Business", "start": "2017", "end": "2019"}],
  "projects": [{"name": "Shelf Tracker", "url": "github.com/averyquinn/shelf-tracker", "summary": "Tracks stock.", "stack": ["Python"]}],
  "skills": ["Python", "Excel"]
}`

var validDraft = Draft{
	Contact: Contact{FullName: "Avery Quinn", Email: "avery.quinn@example.com", Phone: "(555) 010-0142", Location: "Springfield, IL",
		Links: []Link{{Label: "GitHub", URL: "https://github.com/averyquinn"}, {Label: "Site", URL: "https://www.averyquinn.dev/"}}},
	Experience: []Experience{{Title: "Shift Lead", Company: "Bolt Grocers", Location: "Springfield, IL", Start: "Mar 2021", End: "Present", Summary: "Lead a team of six cashiers."}},
	Education:  []Education{{School: "Lincoln Community College", Degree: "A.S.", Field: "Business", Start: "2017", End: "2019"}},
	Projects:   []Project{{Name: "Shelf Tracker", URL: "https://github.com/averyquinn/shelf-tracker", Summary: "Tracks stock.", Stack: []string{"Python"}}},
	Skills:     []string{"Python", "Excel"},
}

func TestValidateAcceptsAGoodReply(t *testing.T) {
	d, err := Validate(json.RawMessage(validReply), sampleDocs)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(d, validDraft) {
		t.Errorf("draft = %+v\nwant    %+v", d, validDraft)
	}
	// A fenced reply is fine too, and a stored draft validates again.
	if _, err := Validate(json.RawMessage("```json\n"+validReply+"\n```"), sampleDocs); err != nil {
		t.Errorf("fenced reply: %v", err)
	}
	b, _ := json.Marshal(d)
	if again, err := Validate(b, sampleDocs); err != nil || !reflect.DeepEqual(again, d) {
		t.Errorf("round trip: %+v, %v", again, err)
	}
}

func TestValidateEmptyReply(t *testing.T) {
	raw := `{"contact": {"full_name": "", "email": "", "phone": "", "location": "", "links": []}, "experience": [], "education": [], "projects": [], "skills": []}`
	d, err := Validate(json.RawMessage(raw), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := Draft{Contact: Contact{Links: []Link{}}, Experience: []Experience{}, Education: []Education{}, Projects: []Project{}, Skills: []string{}}
	if !reflect.DeepEqual(d, want) {
		t.Errorf("draft = %#v", d)
	}
	// null for a string or a list means empty.
	raw = `{"contact": {"full_name": null, "email": null, "phone": null, "location": null, "links": null}, "experience": null, "education": null, "projects": null, "skills": [null]}`
	if d, err = Validate(json.RawMessage(raw), nil); err != nil || !reflect.DeepEqual(d, want) {
		t.Errorf("nulls: %#v, %v", d, err)
	}
}

// edit returns validReply with the value at path (keys, or list indexes)
// replaced, or removed for "".
func edit(value string, path ...any) json.RawMessage {
	return editOn(validReply, value, path...)
}

// editOn is edit on any reply.
func editOn(base, value string, path ...any) json.RawMessage {
	var v any
	json.Unmarshal([]byte(base), &v)
	var nv any
	if value != "" {
		if err := json.Unmarshal([]byte(value), &nv); err != nil {
			panic(err)
		}
	}
	cur := v
	for i, p := range path {
		last := i == len(path)-1
		switch k := p.(type) {
		case string:
			m := cur.(map[string]any)
			if last {
				if value == "" {
					delete(m, k)
				} else {
					m[k] = nv
				}
			}
			cur = m[k]
		case int:
			l := cur.([]any)
			if last {
				l[k] = nv
			}
			cur = l[k]
		}
	}
	b, _ := json.Marshal(v)
	return b
}

func TestValidateRejects(t *testing.T) {
	tests := []struct {
		name string
		raw  json.RawMessage
		want string
	}{
		{"not JSON", json.RawMessage(`Here is the resume.`), "not a JSON object"},
		{"an array", json.RawMessage(`[1]`), "not a JSON object"},
		{"null", json.RawMessage(`null`), "not a JSON object"},
		{"text after the JSON", json.RawMessage(validReply + ` thanks`), "text after"},
		{"two objects", json.RawMessage(validReply + validReply), "text after"},
		{"cut short", json.RawMessage(validReply[:200]), "invalid JSON"},
		{"missing key", edit("", "skills"), "no skills"},
		{"extra key", edit(`9`, "fit_score"), "keys the schema does not allow"},
		{"contact not an object", edit(`"Avery"`, "contact"), "contact is not a JSON object"},
		{"contact missing key", edit("", "contact", "phone"), "contact has no phone"},
		{"contact extra key", edit(`"1990"`, "contact", "birthday"), "contact has keys"},
		{"name of wrong type", edit(`7`, "contact", "full_name"), "full_name in the contact is not a string"},
		{"links not a list", edit(`"github.com/averyquinn"`, "contact", "links"), "links is not a list"},
		{"link not an object", edit(`"github.com/averyquinn"`, "contact", "links", 0), "link 1 is not a JSON object"},
		{"link missing url", edit("", "contact", "links", 1, "url"), "link 2 has no url"},
		{"experience not a list", edit(`{}`, "experience"), "experience is not a list"},
		{"job missing key", edit("", "experience", 0, "end"), "experience 1 has no end"},
		{"job extra key", edit(`"$20"`, "experience", 0, "pay"), "experience 1 has keys"},
		{"job date of wrong type", edit(`2021`, "experience", 0, "start"), "start in the experience 1 is not a string"},
		{"school missing key", edit("", "education", 0, "field"), "education 1 has no field"},
		{"school of wrong type", edit(`[]`, "education", 0), "education 1 is not a JSON object"},
		{"project stack not strings", edit(`[1]`, "projects", 0, "stack"), "project 1 stack is not a list of strings"},
		{"project extra key", edit(`1`, "projects", 0, "stars"), "project 1 has keys"},
		{"skills not a list", edit(`"Python"`, "skills"), "skills is not a list"},
		{"skill of wrong type", edit(`[{"name": "Python"}]`, "skills"), "skills is not a list of strings"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Validate(tt.raw, sampleDocs)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

// Identity facts the documents do not have are dropped; the rest stays.
func TestValidateGrounding(t *testing.T) {
	tests := []struct {
		name  string
		raw   json.RawMessage
		check func(Draft) bool
	}{
		{"invented email", edit(`"avery@example.net"`, "contact", "email"), func(d Draft) bool { return d.Contact.Email == "" }},
		{"cut-short email", edit(`"quinn@example.com"`, "contact", "email"), func(d Draft) bool { return d.Contact.Email == "" }},
		{"email from the cover letter", edit(`"mailto:Avery.Q@Example.org"`, "contact", "email"), func(d Draft) bool { return d.Contact.Email == "Avery.Q@Example.org" }},
		{"not an email", edit(`"avery quinn at example"`, "contact", "email"), func(d Draft) bool { return d.Contact.Email == "" }},
		{"invented phone", edit(`"(555) 010-9999"`, "contact", "phone"), func(d Draft) bool { return d.Contact.Phone == "" }},
		{"phone with dots", edit(`"555.010.0142"`, "contact", "phone"), func(d Draft) bool { return d.Contact.Phone == "555.010.0142" }},
		{"phone with dashes", edit(`"555-010-0199"`, "contact", "phone"), func(d Draft) bool { return d.Contact.Phone == "555-010-0199" }},
		{"phone with words", edit(`"call 555 010 0142"`, "contact", "phone"), func(d Draft) bool { return d.Contact.Phone == "" }},
		{"phone too short", edit(`"0142"`, "contact", "phone"), func(d Draft) bool { return d.Contact.Phone == "" }},
		{"invented name", edit(`"Jordan Lee"`, "contact", "full_name"), func(d Draft) bool { return d.Contact.FullName == "" }},
		{"name in other case and spacing", edit(`"AVERY   quinn"`, "contact", "full_name"), func(d Draft) bool { return d.Contact.FullName == "AVERY quinn" }},
		{"part of a word is not a name", edit(`"Aver"`, "contact", "full_name"), func(d Draft) bool { return d.Contact.FullName == "" }},
		{"invented link", edit(`[{"label": "LinkedIn", "url": "linkedin.com/in/averyquinn"}, {"label": "GitHub", "url": "github.com/averyquinn"}]`, "contact", "links"),
			func(d Draft) bool {
				return reflect.DeepEqual(d.Contact.Links, []Link{{Label: "GitHub", URL: "https://github.com/averyquinn"}})
			}},
		{"cut-short link", edit(`"github.com/avery"`, "contact", "links", 0, "url"), func(d Draft) bool { return len(d.Contact.Links) == 1 }},
		{"link in another case, without www", edit(`"HTTPS://AveryQuinn.dev"`, "contact", "links", 1, "url"), func(d Draft) bool { return d.Contact.Links[1].URL == "HTTPS://AveryQuinn.dev" }},
		{"javascript link", edit(`"javascript:alert(1)"`, "contact", "links", 0, "url"), func(d Draft) bool { return len(d.Contact.Links) == 1 }},
		{"file link", edit(`"file:///etc/passwd"`, "contact", "links", 0, "url"), func(d Draft) bool { return len(d.Contact.Links) == 1 }},
		{"mailto link", edit(`"mailto:avery.quinn@example.com"`, "contact", "links", 0, "url"), func(d Draft) bool { return len(d.Contact.Links) == 1 }},
		{"link with a login", edit(`"https://user@github.com/averyquinn"`, "contact", "links", 0, "url"), func(d Draft) bool { return len(d.Contact.Links) == 1 }},
		{"repeated link", edit(`"https://github.com/averyquinn"`, "contact", "links", 1, "url"), func(d Draft) bool { return len(d.Contact.Links) == 1 }},
		{"invented project link", edit(`"github.com/averyquinn/other"`, "projects", 0, "url"),
			func(d Draft) bool { return d.Projects[0].URL == "" && d.Projects[0].Name == "Shelf Tracker" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, err := Validate(tt.raw, sampleDocs)
			if err != nil {
				t.Fatal(err)
			}
			if !tt.check(d) {
				t.Errorf("draft = %+v", d)
			}
			// Everything else is kept.
			if len(d.Experience) != 1 || len(d.Education) != 1 || len(d.Skills) != 2 || d.Contact.Location != "Springfield, IL" {
				t.Errorf("other facts were lost: %+v", d)
			}
		})
	}
}

// The model only saw the documents' first MaxText characters: a fact past
// the cut is not grounded.
func TestValidateGroundsInTheTextSent(t *testing.T) {
	docs := []Doc{{Kind: KindResume, Text: "Avery Quinn\n" + strings.Repeat("x ", MaxText/2) + "avery.quinn@example.com"}}
	d, err := Validate(edit(`"avery.quinn@example.com"`, "contact", "email"), docs)
	if err != nil || d.Contact.Email != "" || d.Contact.FullName != "Avery Quinn" {
		t.Errorf("draft = %+v, err %v", d.Contact, err)
	}
}

func TestValidateCleans(t *testing.T) {
	long := strings.Repeat("a", 3000)
	raw := edit(`[
		{"title": " Shift Lead‮ ", "company": "Bolt\n\tGrocers", "location": "", "start": "", "end": "", "summary": "`+long+`"},
		{"title": "", "company": " ", "location": "​", "start": "", "end": "", "summary": ""},
		{"title": "`+long+`", "company": "", "location": "", "start": "`+long+`", "end": "", "summary": ""}
	]`, "experience")
	d, err := Validate(raw, sampleDocs)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Experience) != 2 {
		t.Fatalf("an empty job should be dropped: %+v", d.Experience)
	}
	e := d.Experience[0]
	if e.Title != "Shift Lead" || e.Company != "Bolt Grocers" || runeLen(e.Summary) != maxSummary {
		t.Errorf("job = %+v", e)
	}
	if e := d.Experience[1]; runeLen(e.Title) != maxName || runeLen(e.Start) != maxDate {
		t.Errorf("long job = %d, %d", runeLen(e.Title), runeLen(e.Start))
	}
}

func TestValidateDropsEmptyEntries(t *testing.T) {
	raw := edit(`[{"name": " ", "url": "", "summary": "", "stack": ["", " "]}, {"name": "", "url": "github.com/averyquinn/nope", "summary": "", "stack": []}]`, "projects")
	raw = editRaw(raw, `[{"school": "", "degree": "", "field": "", "start": "", "end": ""}]`, "education")
	raw = editRaw(raw, `[{"label": "Blog", "url": ""}]`, "contact", "links")
	d, err := Validate(raw, sampleDocs)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Projects) != 0 || len(d.Education) != 0 || len(d.Contact.Links) != 0 {
		t.Errorf("draft = %+v", d)
	}
}

func TestValidateSkills(t *testing.T) {
	d, err := Validate(edit(`["Python", " python ", "PYTHON", "Excel", "", "Forklift   certification"]`, "skills"), sampleDocs)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"Python", "Excel", "Forklift certification"}; !reflect.DeepEqual(d.Skills, want) {
		t.Errorf("skills = %q", d.Skills)
	}
}

func TestValidateCaps(t *testing.T) {
	many := func(n int, item string) string {
		items := make([]string, n)
		for i := range items {
			items[i] = fmt.Sprintf(item, i)
		}
		return "[" + strings.Join(items, ",") + "]"
	}
	raw := edit(many(maxJobs+5, `{"title": "Job %d", "company": "", "location": "", "start": "", "end": "", "summary": ""}`), "experience")
	raw = editRaw(raw, many(maxSchools+5, `{"school": "School %d", "degree": "", "field": "", "start": "", "end": ""}`), "education")
	raw = editRaw(raw, many(maxProjects+5, `{"name": "Project %d", "url": "", "summary": "", "stack": `+many(maxStack+5, `"Tool %d"`)+`}`), "projects")
	raw = editRaw(raw, many(maxSkills+5, `"Skill %d"`), "skills")
	links := strings.Repeat(`{"label": "GitHub", "url": "github.com/averyquinn"},`, 3) + strings.Repeat(`{"label": "x", "url": "github.com/averyquinn/shelf-tracker"},`, maxLinks)
	raw = editRaw(raw, "["+strings.TrimSuffix(links, ",")+"]", "contact", "links")
	d, err := Validate(raw, sampleDocs)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Experience) != maxJobs || len(d.Education) != maxSchools || len(d.Projects) != maxProjects ||
		len(d.Projects[0].Stack) != maxStack || len(d.Skills) != maxSkills {
		t.Errorf("counts: %d jobs, %d schools, %d projects, %d stack, %d skills",
			len(d.Experience), len(d.Education), len(d.Projects), len(d.Projects[0].Stack), len(d.Skills))
	}
	if len(d.Contact.Links) != 2 { // repeated links collapse
		t.Errorf("links = %+v", d.Contact.Links)
	}

	// Many different grounded links stop at maxLinks.
	var text strings.Builder
	var ls []string
	for i := range maxLinks + 5 {
		fmt.Fprintf(&text, "example%d.com\n", i)
		ls = append(ls, fmt.Sprintf(`{"label": "", "url": "example%d.com"}`, i))
	}
	docs := []Doc{{Kind: KindResume, Text: text.String()}}
	d, err = Validate(edit("["+strings.Join(ls, ",")+"]", "contact", "links"), docs)
	if err != nil || len(d.Contact.Links) != maxLinks {
		t.Errorf("%d links, err %v", len(d.Contact.Links), err)
	}

	// Overlong identity values are dropped, not cut.
	longURL := "example.com/" + strings.Repeat("a", maxURL)
	docs = []Doc{{Kind: KindResume, Text: longURL}}
	if d, err = Validate(edit(`"`+longURL+`"`, "projects", 0, "url"), docs); err != nil || d.Projects[0].URL != "" {
		t.Errorf("long URL = %q, err %v", d.Projects[0].URL, err)
	}
}

// editRaw is edit on a reply other than validReply.
func editRaw(raw json.RawMessage, value string, path ...any) json.RawMessage {
	return editOn(string(raw), value, path...)
}

// Error messages never quote the reply or the documents: they hold the
// user's personal data.
func TestValidateErrorsDoNotQuoteInput(t *testing.T) {
	const canary = "CANARY-7f3a"
	docs := []Doc{{Kind: KindResume, Text: canary + " Avery Quinn"}}
	replies := []json.RawMessage{
		json.RawMessage(canary),
		json.RawMessage(`{"` + canary + `": 1}`),
		json.RawMessage(validReply + canary),
		edit(`"`+canary+`"`, "contact"),
		edit(`"`+canary+`"`, canary),
		edit(`{"`+canary+`": "x"}`, "experience", 0),
		edit(`["`+canary+`", 1]`, "skills"),
		edit(`"`+canary+`"`, "projects", 0, "stack"),
		edit(`{"x": "`+canary+`"}`, "contact", "links", 0, "url"),
		json.RawMessage(`{"education": [` + canary + `]}`),
	}
	for i, raw := range replies {
		_, err := Validate(raw, docs)
		if err == nil {
			t.Errorf("reply %d: no error", i)
			continue
		}
		if strings.Contains(err.Error(), canary) {
			t.Errorf("reply %d: error quotes the input: %v", i, err)
		}
	}
}
