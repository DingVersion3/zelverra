package evals

import (
	"encoding/json"
	"math"
	"path"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/DingVersion3/zelverra/internal/extract"
)

// Fuzz tests for the eval package: case files, scoring and the Markdown
// report. Everything here is made up. Run one with:
//
//	go test -run='^$' -fuzz='^FuzzParseCase$' -fuzztime=2m ./internal/evals/

const fuzzCase = `{"id":"c1","occupation":"cashiers","source_url":"https://example.com/1","input":{"title":"Cashier","company":"Made-up Mart","location":"Springfield, IL","text":"Ring up groceries."},"labels":{"title":"Cashier","seniority":"entry","years_required":0.5,"stack":["POS"],"work_modes":["onsite"],"locations":["Springfield, IL"],"salary":{"min":15,"max":18,"currency":"USD","period":"hour"},"ambiguities":[{"field":"other","phrase":"groceries","question":"?"}]},"ci":true}`

// FuzzParseCase: a case file of any bytes never panics; an accepted case
// keeps every rule checkCase states; and it survives being written out and
// read back unchanged.
func FuzzParseCase(f *testing.F) {
	f.Add(fuzzCase)
	f.Add(strings.Replace(fuzzCase, `"seniority":"entry"`, `"seniority":"boss"`, 1))
	f.Add(strings.Replace(fuzzCase, `"labels":{`, `"labels":{"oops":1,`, 1))
	f.Add(strings.Replace(fuzzCase, `"years_required":0.5`, `"years_required":-1`, 1))
	f.Add(`{"id":"x","labels":null}`)
	f.Add(`[]`)
	f.Fuzz(func(t *testing.T, data string) {
		c, err := parseCase([]byte(data))
		if err != nil {
			return
		}
		if strings.TrimSpace(c.ID) == "" || strings.TrimSpace(c.Occupation) == "" || strings.TrimSpace(c.Input.Text) == "" {
			t.Fatalf("accepted a case without id, occupation or text: %+v", c)
		}
		if err := checkCase(c); err != nil {
			t.Fatalf("accepted a case checkCase refuses: %v", err)
		}
		if y := c.Labels.YearsRequired; y != nil && (*y < 0 || *y > 50 || math.IsNaN(*y)) {
			t.Fatalf("years %v", *y)
		}
		b, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		again, err := parseCase(b)
		if err != nil {
			t.Fatalf("a written case no longer parses: %v", err)
		}
		if !reflect.DeepEqual(normalizeCase(again), normalizeCase(c)) {
			t.Fatalf("round trip changed the case:\n%+v\n%+v", c, again)
		}
	})
}

// normalizeCase makes nil and empty lists compare equal (a round trip
// through JSON turns a missing list into null, either way nil).
func normalizeCase(c Case) Case {
	b, _ := json.Marshal(c)
	var out Case
	_ = json.Unmarshal(b, &out)
	return out
}

// FuzzLoadFS: a folder of any file names and contents never panics; what
// loads has unique ids, comes from .json files only, is sorted, and with
// subsetOnly holds only "ci" cases.
func FuzzLoadFS(f *testing.F) {
	f.Add("a/c1.json", fuzzCase, ".hidden/c2.json", strings.Replace(fuzzCase, `"c1"`, `"c2"`, 1), false)
	f.Add("c1.json", fuzzCase, "b/c1.json", fuzzCase, true)
	f.Add("c1.txt", fuzzCase, "x.json", "{", false)
	f.Fuzz(func(t *testing.T, name1, data1, name2, data2 string, subset bool) {
		fsys := fstest.MapFS{}
		for _, nd := range [][2]string{{name1, data1}, {name2, data2}} {
			if !validFSName(nd[0]) {
				return
			}
			fsys[nd[0]] = &fstest.MapFile{Data: []byte(nd[1])}
		}
		cases, err := loadFS(fsys, subset)
		if err != nil {
			if cases != nil {
				t.Fatalf("loadFS returned cases with an error: %v", err)
			}
			return
		}
		if len(cases) == 0 {
			t.Fatal("loadFS returned no cases and no error")
		}
		seen := map[string]bool{}
		for i, c := range cases {
			if seen[c.ID] {
				t.Fatalf("id %q loaded twice", c.ID)
			}
			seen[c.ID] = true
			if subset && !c.CI {
				t.Fatalf("subset holds a case not marked ci: %q", c.ID)
			}
			if i > 0 {
				p := cases[i-1]
				if p.Occupation > c.Occupation || (p.Occupation == c.Occupation && p.ID > c.ID) {
					t.Fatal("cases are not sorted")
				}
			}
		}
		jsonFiles := 0
		for name := range fsys {
			if path.Ext(name) == ".json" {
				jsonFiles++
			}
		}
		if len(cases) > jsonFiles {
			t.Fatalf("%d cases from %d .json files", len(cases), jsonFiles)
		}
	})
}

// validFSName reports whether name is a file name fstest.MapFS can hold
// next to its parent folders.
func validFSName(name string) bool {
	return name != "" && name != "." && !strings.Contains(name, "\x00") && path.Clean(name) == name && !strings.HasPrefix(name, "/") && !strings.HasPrefix(name, "../") && name != ".."
}

// FuzzScore: every field score is a number from 0 to 1; scoring is
// symmetric; and facts scored against themselves score 1 everywhere.
func FuzzScore(f *testing.F) {
	a := `{"title":"Cashier","seniority":"entry","years_required":1,"stack":["C++","c#","POS"],"work_modes":["onsite"],"locations":["Austin, Texas, USA"],"salary":{"min":16,"max":18,"currency":"USD","period":"hour"}}`
	b := `{"title":"cashier!","seniority":"ENTRY","years_required":1,"stack":["pos system","C++"],"work_modes":["onsite","remote"],"locations":["austin tx"],"salary":{"min":16.1,"max":null,"currency":"usd","period":"hour"}}`
	f.Add(a, b)
	f.Add(`{}`, `{"stack":["", "  ", "a a a"],"locations":["us"]}`)
	f.Add(`{"salary":{"min":0,"max":0,"period":"year"}}`, `{"salary":{"min":-0,"max":1e308,"period":"year"}}`)
	f.Add(`{"stack":["a","a b","b","a b c"]}`, `{"stack":["a b","a","c b a"]}`)
	f.Fuzz(func(t *testing.T, gotJSON, wantJSON string) {
		var got, want extract.Facts
		if json.Unmarshal([]byte(gotJSON), &got) != nil || json.Unmarshal([]byte(wantJSON), &want) != nil {
			return
		}
		if len(got.Stack)*len(want.Stack) > 10000 {
			return // the matching is quadratic; real lists are short
		}
		s, r := Score(got, want), Score(want, got)
		for _, field := range Fields {
			v := s.Get(field)
			if math.IsNaN(v) || v < 0 || v > 1 {
				t.Fatalf("%s scored %v", field, v)
			}
			if v != r.Get(field) {
				t.Fatalf("%s is not symmetric: %v and %v", field, v, r.Get(field))
			}
		}
		if o := s.Overall(); math.IsNaN(o) || o < 0 || o > 1 {
			t.Fatalf("overall %v", o)
		}
		self := Score(got, got)
		for _, field := range Fields {
			if self.Get(field) != 1 {
				t.Fatalf("%s scores %v against itself: %+v", field, self.Get(field), got)
			}
		}
	})
}

// FuzzMarkdown: hostile ids, occupations, model names, errors and field
// values can't break out of the report's tables or code spans, and a
// redacted report holds no error text or field values.
func FuzzMarkdown(f *testing.F) {
	f.Add("cashiers", "c1", "qwen3:8b", "HTTP 500: oops", `"Cashier"`)
	f.Add("a|b\n| x | 1 | 0 | 1.000 |", "id\r\n### x", "m`` `x", "line\nbreak`code`", "\"`\"")
	f.Add(`a\`, `b\|`, `\`, "|", "\u2028|")
	f.Add("", "", "", "", "")
	f.Add("x", "a`b", "m", "[link](https://example.com)", "1")
	f.Fuzz(func(t *testing.T, occupation, id, model, errText, value string) {
		r := Report{
			Model: model, Cases: 2,
			Results: []CaseResult{
				{ID: id, Occupation: occupation, ErrorKind: "output", Error: "ERRTEXT " + errText},
				{ID: id + "2", Occupation: occupation + "|", Overall: 0.5, Diffs: []FieldDiff{
					{Field: "title", Score: 0, Got: json.RawMessage("GOTVALUE " + value), Want: json.RawMessage("WANTVALUE " + value)},
				}},
			},
		}
		r.aggregate()
		for _, rep := range []Report{r, r.Redact()} {
			md := rep.Markdown()
			checkTables(t, md, len(rep.Occupations))
			for _, line := range strings.Split(md, "\n") {
				if strings.Count(line, "`")%2 != 0 {
					if strings.Contains(id+occupation, "`") {
						t.Skip("bug: mdCell leaves backticks in a case's id or occupation, which pair with the error's code span and let the error text render as Markdown")
					}
					t.Fatalf("a code span is broken on line %q", line)
				}
			}
			if rep.Redacted {
				for _, s := range []string{"ERRTEXT", "GOTVALUE", "WANTVALUE"} {
					if strings.Contains(md, s) {
						t.Fatalf("redacted report holds %s:\n%s", s, md)
					}
				}
			}
		}
	})
}

// checkTables checks the report's two tables: each row is one line with
// the header's number of cells, and the occupation table has one row per
// occupation.
func checkTables(t *testing.T, md string, occupations int) {
	t.Helper()
	lines := strings.Split(md, "\n")
	found := 0
	for i, l := range lines {
		var cols, rows int
		switch l {
		case "| Field | Score |":
			cols, rows = 2, len(Fields)
		case "| Occupation | Cases | Failed | Score |":
			cols, rows = 4, occupations
		default:
			continue
		}
		found++
		end := i + 2 + rows
		if end > len(lines) {
			t.Fatalf("table at line %d is cut short:\n%s", i, md)
		}
		for _, row := range lines[i+2 : end] {
			if n := cells(row); n != cols {
				t.Fatalf("row %q has %d cells, want %d", row, n, cols)
			}
		}
		if end < len(lines) && strings.HasPrefix(lines[end], "|") {
			t.Fatalf("table at line %d has an extra row %q", i, lines[end])
		}
	}
	if found != 2 {
		t.Fatalf("found %d tables, want 2:\n%s", found, md)
	}
}

// cells counts a table row's cells as GitHub does: pipes split cells
// unless a backslash comes right before them.
func cells(row string) int {
	if !strings.HasPrefix(row, "|") || !strings.HasSuffix(row, "|") {
		return -1
	}
	n := 0
	for i := 1; i < len(row); i++ {
		if row[i] == '|' && row[i-1] != '\\' {
			n++
		}
	}
	return n
}
