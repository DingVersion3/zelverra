package services

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/DingVersion3/zelverra/internal/ai"
)

// replyDoer answers every request with one reply, checked by the
// validator as the router does, and keeps the request.
type replyDoer struct {
	reply string
	req   ai.Request
}

func (d *replyDoer) Do(_ context.Context, req ai.Request, validate ai.Validator) (ai.Reply, error) {
	d.req = req
	if err := validate(json.RawMessage(d.reply)); err != nil {
		return ai.Reply{}, &ai.OutputError{Err: err}
	}
	return ai.Reply{JSON: json.RawMessage(d.reply), Model: "qwen3.5:9b"}, nil
}

// TestPersonalEndToEnd imports a made-up resume through the real text
// extractor and reads it through the real resume reader.
func TestPersonalEndToEnd(t *testing.T) {
	ctx := context.Background()
	e := newPersonalEnv(t)
	doer := &replyDoer{reply: `{
  "contact": {"full_name": "Robin Vale", "email": "robin.vale@example.com", "phone": "(555) 010-0199", "location": "Springfield, IL",
              "links": [{"label": "Site", "url": "https://robin.example.com"}, {"label": "Made up", "url": "https://not-in-the-resume.example.com"}]},
  "experience": [{"title": "Baker", "company": "Made-up Bakery", "location": "", "start": "2021", "end": "Present", "summary": "Bakes bread."}],
  "education": [],
  "projects": [],
  "skills": ["Sourdough", "sourdough", "Inventory"]
}`}
	deps := AppPersonalDeps(doer, func(context.Context) ([]string, error) {
		return []string{e.file(t, "robin.txt", "Robin Vale\nrobin.vale@example.com | (555) 010-0199 | https://robin.example.com\n\nBaker, Made-up Bakery, 2021 - Present\nBakes bread.\n\nSkills: Sourdough, Inventory")}, nil
	})
	e.s.deps = deps
	if _, err := e.im.ChooseFiles(ctx, FileResume); err != nil {
		t.Fatal(err)
	}
	e.slot(t, "openai", "http://localhost:11434/v1", "qwen3.5:9b")
	if st, err := e.im.ReadFiles(ctx); err != nil || st.Reading != ReadingRunning {
		t.Fatalf("ReadFiles = %+v, %v", st, err)
	}
	e.s.wait()
	st, _ := e.im.GetImport(ctx)
	if st.Reading != ReadingDone || st.Draft == nil {
		t.Fatalf("status = %+v", st)
	}
	d := st.Draft
	if !doer.req.Personal || !strings.Contains(doer.req.Prompt, "<resume>") {
		t.Errorf("request = personal %v", doer.req.Personal)
	}
	if d.Contact.FullName != "Robin Vale" || d.Contact.Email != "robin.vale@example.com" || len(d.Contact.Links) != 1 ||
		len(d.Experience) != 1 || len(d.Skills) != 2 {
		t.Errorf("draft = %+v", d)
	}

	// Phase 4 is done when an imported resume fills the copy panel.
	if _, err := e.im.ConfirmDraft(ctx, *d); err != nil {
		t.Fatal(err)
	}
	p, err := e.cp.GetCopyPanel(ctx)
	if err != nil || p.Source != CopyFromFactBank {
		t.Fatalf("copy panel = %+v, %v", p, err)
	}
	got := map[string]string{}
	for _, g := range p.Groups {
		for _, f := range g.Fields {
			got[g.Title+" / "+f.Label] = f.Value
		}
	}
	for k, v := range map[string]string{
		"Contact / First name":             "Robin",
		"Contact / Last name":              "Vale",
		"Contact / Email":                  "robin.vale@example.com",
		"Contact / Phone":                  "(555) 010-0199",
		"Baker · Made-up Bakery / Company": "Made-up Bakery",
	} {
		if got[k] != v {
			t.Errorf("copy panel %q = %q, want %q (all: %v)", k, got[k], v, got)
		}
	}
}
