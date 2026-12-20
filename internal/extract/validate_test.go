package extract

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

var sampleInput = Input{
	Title:    "Cashier - Store 12",
	Company:  "Bolt Grocers",
	Location: "Springfield, IL",
	Text: "Bolt Grocers is hiring an entry-level cashier.\nPay: $16–$18 an hour. At least 1 year of retail experience; 2 years preferred.\n" +
		"Must have a food handler “certificate”. Occasional   travel between our two stores. Competitive benefits.",
}

const validReply = `{
  "title": "Cashier",
  "seniority": "entry",
  "years_required": 1,
  "stack": ["Point-of-sale systems", "Food handler certificate"],
  "work_modes": ["onsite"],
  "locations": ["Springfield, IL"],
  "salary": {"min": 16, "max": 18, "currency": "USD", "period": "hour"},
  "ambiguities": [{"field": "work_modes", "phrase": "occasional travel between our two stores", "question": "Is some travel between stores fine for you?"}]
}`

func TestValidateAcceptsAGoodReply(t *testing.T) {
	f, err := Validate(json.RawMessage(validReply), sampleInput)
	if err != nil {
		t.Fatal(err)
	}
	lo, hi, one := 16.0, 18.0, 1.0
	want := Facts{
		Title: "Cashier", Seniority: "entry", YearsRequired: &one,
		Stack: []string{"Point-of-sale systems", "Food handler certificate"}, WorkModes: []string{"onsite"},
		Locations: []string{"Springfield, IL"}, Salary: &Salary{Min: &lo, Max: &hi, Currency: "USD", Period: "hour"},
		Ambiguities: []Ambiguity{{Field: "work_modes", Phrase: "occasional travel between our two stores", Question: "Is some travel between stores fine for you?"}},
	}
	if !reflect.DeepEqual(f, want) {
		t.Errorf("facts = %+v\nwant   %+v", f, want)
	}
}

// edit returns validReply with one key replaced (or removed, for "").
func edit(key, value string) json.RawMessage {
	var m map[string]json.RawMessage
	json.Unmarshal([]byte(validReply), &m)
	if value == "" {
		delete(m, key)
	} else {
		m[key] = json.RawMessage(value)
	}
	b, _ := json.Marshal(m)
	return b
}

func TestValidateRejects(t *testing.T) {
	tests := []struct {
		name string
		raw  json.RawMessage
		want string
	}{
		{"not JSON", json.RawMessage(`Sure! Here are the facts.`), "not a JSON object"},
		{"an array", json.RawMessage(`[1]`), "not a JSON object"},
		{"null", json.RawMessage(`null`), "not a JSON object"},
		{"text after the JSON", json.RawMessage(validReply + ` and more`), "text after"},
		{"two objects", json.RawMessage(validReply + validReply), "text after"},
		{"missing key", edit("stack", ""), "no stack"},
		{"extra key", edit("fit_score", `9`), "keys the schema does not allow"},
		{"empty title", edit("title", `"  "`), "title is empty"},
		{"title of wrong type", edit("title", `7`), "wrong type"},
		{"unknown seniority", edit("seniority", `"rockstar"`), "seniority"},
		{"years below zero", edit("years_required", `-1`), "years_required"},
		{"years above 50", edit("years_required", `51`), "years_required"},
		{"negative years", edit("years_required", `-0.5`), "years_required"},
		{"years as text", edit("years_required", `"3"`), "wrong type"},
		{"unknown work mode", edit("work_modes", `["remote", "beach"]`), "work mode"},
		{"stack not a list", edit("stack", `"Python"`), "wrong type"},
		{"salary min above max", edit("salary", `{"min": 20, "max": 18, "currency": "USD", "period": "hour"}`), "minimum is above"},
		{"zero salary", edit("salary", `{"min": 0, "max": 18, "currency": "USD", "period": "hour"}`), "positive"},
		{"negative salary", edit("salary", `{"min": null, "max": -5, "currency": "USD", "period": "hour"}`), "positive"},
		{"absurd salary", edit("salary", `{"min": 1e12, "max": 1e12, "currency": "USD", "period": "year"}`), "positive"},
		{"currency symbol", edit("salary", `{"min": 16, "max": 18, "currency": "$", "period": "hour"}`), "three-letter"},
		{"currency too long", edit("salary", `{"min": 16, "max": 18, "currency": "USDT", "period": "hour"}`), "three-letter"},
		{"currency with digits", edit("salary", `{"min": 16, "max": 18, "currency": "US1", "period": "hour"}`), "three-letter"},
		{"unknown period", edit("salary", `{"min": 16, "max": 18, "currency": "USD", "period": "shift"}`), "period"},
		{"salary missing a key", edit("salary", `{"min": 16, "max": 18, "currency": "USD"}`), "salary has no period"},
		{"salary with an extra key", edit("salary", `{"min": 16, "max": 18, "currency": "USD", "period": "hour", "bonus": 1}`), "keys the schema"},
		{"salary as text", edit("salary", `"$16-$18"`), "salary is not an object"},
		{"unknown ambiguity field", edit("ambiguities", `[{"field": "vibes", "phrase": "Competitive benefits", "question": "?"}]`), "field that does not exist"},
		{"ambiguity missing a key", edit("ambiguities", `[{"field": "other", "phrase": "Competitive benefits"}]`), "no question"},
		{"ambiguity not an object", edit("ambiguities", `["Competitive benefits"]`), "not an object"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Validate(tt.raw, sampleInput)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to mention %q", err, tt.want)
			}
		})
	}
}

// Errors never quote the reply or the posting, so they are safe to store.
func TestValidateErrorsQuoteNothing(t *testing.T) {
	for _, raw := range []string{
		`{"title": "SECRET-ONE"`,
		string(edit("seniority", `"SECRET-ONE"`)),
		string(edit("ambiguities", `[{"field": "SECRET-ONE", "phrase": "x", "question": "y"}]`)),
		string(edit("SECRET-ONE", `1`)),
		string(edit("years_required", `"SECRET-ONE"`)),
	} {
		_, err := Validate(json.RawMessage(raw), sampleInput)
		if err == nil || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("err = %v", err)
		}
	}
}

func TestValidateCleansUp(t *testing.T) {
	raw := `{
  "title": "  Cashier\n\tlead ",
  "seniority": " Entry ",
  "years_required": 2.0,
  "stack": ["Excel", "excel", " ", "Point-of-sale\u0007 systems", "` + strings.Repeat("x", 500) + `"],
  "work_modes": ["Remote", "remote", "hybrid"],
  "locations": ["Springfield, IL", "springfield, il", ""],
  "salary": {"min": null, "max": null, "currency": "usd", "period": "hour"},
  "ambiguities": [
    {"field": "Other", "phrase": "competitive  BENEFITS", "question": "  What benefits?  "},
    {"field": "other", "phrase": "Competitive benefits", "question": "Again?"},
    {"field": "stack", "phrase": "food handler \"certificate\"", "question": "Do you have one?"},
    {"field": "salary", "phrase": "$16-$18 an hour", "question": "Is this enough?"}
  ]
}`
	f, err := Validate(json.RawMessage(raw), sampleInput)
	if err != nil {
		t.Fatal(err)
	}
	if f.Title != "Cashier lead" || f.Seniority != "entry" || f.YearsRequired == nil || *f.YearsRequired != 2 {
		t.Errorf("facts = %+v", f)
	}
	if len(f.Stack) != 3 || f.Stack[0] != "Excel" || f.Stack[1] != "Point-of-sale systems" || runeLen(f.Stack[2]) != maxStackItem {
		t.Errorf("stack = %q", f.Stack)
	}
	if !reflect.DeepEqual(f.WorkModes, []string{"remote", "hybrid"}) || !reflect.DeepEqual(f.Locations, []string{"Springfield, IL"}) {
		t.Errorf("modes %q, locations %q", f.WorkModes, f.Locations)
	}
	if f.Salary != nil {
		t.Errorf("a salary with no figure is no salary: %+v", f.Salary)
	}
	if len(f.Ambiguities) != 3 || f.Ambiguities[0].Field != "other" || f.Ambiguities[0].Question != "What benefits?" ||
		f.Ambiguities[0].Phrase != "competitive BENEFITS" {
		t.Errorf("ambiguities = %+v", f.Ambiguities)
	}
}

func TestValidateEmptyAndFenced(t *testing.T) {
	raw := "```json\n" + `{"title": "Cashier", "seniority": "unknown", "years_required": null, "stack": [], "work_modes": [],
"locations": [], "salary": null, "ambiguities": []}` + "\n```"
	f, err := Validate(json.RawMessage(raw), sampleInput)
	if err != nil {
		t.Fatal(err)
	}
	if f.Stack == nil || f.WorkModes == nil || f.Locations == nil || f.Ambiguities == nil || f.Salary != nil || f.YearsRequired != nil {
		t.Errorf("facts = %+v", f)
	}
	// A phrase may come from the title or location as well as the text.
	_, err = Validate(edit("ambiguities", `[{"field": "other", "phrase": "Store 12", "question": "Which store?"}]`), sampleInput)
	if err != nil {
		t.Error(err)
	}
}

func TestValidateCapsLists(t *testing.T) {
	stack := make([]string, 100)
	for i := range stack {
		stack[i] = strings.Repeat("a", i+1)
	}
	b, _ := json.Marshal(stack)
	f, err := Validate(edit("stack", string(b)), sampleInput)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Stack) != maxStack {
		t.Errorf("stack has %d items", len(f.Stack))
	}
	var amb []string
	for i := 0; i < 30; i++ {
		amb = append(amb, `{"field": "other", "phrase": "Competitive benefits", "question": "?"}`, `{"field": "salary", "phrase": "Pay:", "question": "?"}`)
	}
	f, err = Validate(edit("ambiguities", "["+strings.Join(amb, ",")+"]"), sampleInput)
	if err != nil || len(f.Ambiguities) != 2 {
		t.Errorf("repeated ambiguities = %+v, %v", f.Ambiguities, err)
	}
}

// TestCleanDropsInvisible: text-direction overrides and other format
// characters can't reorder what the model wrote; a phrase that quotes
// posting text containing them still matches.
func TestCleanDropsInvisible(t *testing.T) {
	if got := clean("Go\u202e, SQL\u2066x\u2069\U000e0041", 100); got != "Go, SQLx" {
		t.Errorf("clean = %q", got)
	}
	if got := clean("chef \U0001f468\u200d\U0001f373", 100); got != "chef \U0001f468\u200d\U0001f373" {
		t.Errorf("clean dropped the emoji joiner: %q", got)
	}
	if normPhrase("night\u202e shifts") != normPhrase("night shifts") {
		t.Error("normPhrase keeps a direction override")
	}
}

// TestValidateDropsUngroundedAmbiguities: an ambiguity quoting a phrase
// that isn't in the posting, or asking nothing, is dropped; the reply and
// its other ambiguities are kept.
func TestValidateDropsUngroundedAmbiguities(t *testing.T) {
	raw := edit("ambiguities", `[
		{"field": "salary", "phrase": "unlimited vacation", "question": "Is it paid?"},
		{"field": "work_modes", "phrase": "some travel between stores", "question": "How much?"},
		{"field": "other", "phrase": " ", "question": "?"},
		{"field": "other", "phrase": "Competitive benefits", "question": ""},
		{"field": "other", "phrase": "Competitive benefits", "question": "Which benefits?"}
	]`)
	f, err := Validate(raw, sampleInput)
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if len(f.Ambiguities) != 1 || f.Ambiguities[0].Question != "Which benefits?" {
		t.Errorf("ambiguities = %+v, want only the grounded one", f.Ambiguities)
	}
}
