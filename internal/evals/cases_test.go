package evals

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const goodLabels = `{"title":"Cashier","seniority":"entry","years_required":null,"stack":[],"work_modes":["onsite"],"locations":["Wichita, KS"],"salary":null,"ambiguities":[]}`

func caseJSON(id, occ string, ci bool) string {
	c := "false"
	if ci {
		c = "true"
	}
	return `{"id":"` + id + `","occupation":"` + occ + `","source_url":"https://example.com/` + id + `",` +
		`"input":{"title":"Cashier","company":"Made Up Co","location":"Wichita, KS","text":"Made-up posting text."},` +
		`"labels":` + goodLabels + `,"ci":` + c + `}`
}

func writeFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestLoadDir(t *testing.T) {
	dir := writeFiles(t, map[string]string{
		"postings/cashiers/c-2.json":  caseJSON("c-2", "cashiers", false),
		"postings/cashiers/c-1.json":  caseJSON("c-1", "cashiers", true),
		"postings/nurses/n-1.json":    caseJSON("n-1", "nurses", true),
		"postings/nurses/README.md":   "not a case",
		"README.md":                   "about the set",
		"tools/schema.json":           `{"not":"a case"}`, // outside postings/, ignored
		"postings/.drafts/bad.json":   "{",                // hidden folder, ignored
		"postings/nurses/n-2.json":    caseJSON("n-2", "nurses", false),
		"postings/cashiers/c-3.json":  caseJSON("c-3", "cashiers", false),
		"postings/managers/m-1.json":  caseJSON("m-1", "managers", false),
		"postings/managers/m-2.json":  caseJSON("m-2", "managers", true),
		"postings/managers/notes.txt": "ignored",
	})
	all, err := LoadDir(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if ids := caseIDs(all); ids != "c-1 c-2 c-3 m-1 m-2 n-1 n-2" {
		t.Errorf("all = %s", ids)
	}
	sub, err := LoadDir(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	if ids := caseIDs(sub); ids != "c-1 m-2 n-1" {
		t.Errorf("subset = %s", ids)
	}
	c := sub[0]
	if c.Occupation != "cashiers" || c.Input.Company != "Made Up Co" || c.Labels.Title != "Cashier" || !c.CI {
		t.Errorf("case decoded wrong: %+v", c)
	}
}

// A folder without postings/ is read as the postings folder itself.
func TestLoadDirFlat(t *testing.T) {
	dir := writeFiles(t, map[string]string{"a.json": caseJSON("a", "cashiers", false)})
	cs, err := LoadDir(dir, false)
	if err != nil || len(cs) != 1 {
		t.Fatalf("got %d cases, %v", len(cs), err)
	}
}

func TestLoadDirBadFiles(t *testing.T) {
	dir := writeFiles(t, map[string]string{
		"postings/a/good.json":     caseJSON("good", "a", true),
		"postings/a/broken.json":   `{"id": "broken",`,
		"postings/a/misspelt.json": strings.Replace(caseJSON("misspelt", "a", true), `"years_required"`, `"year_required"`, 1),
		"postings/a/badmode.json":  strings.Replace(caseJSON("badmode", "a", true), `["onsite"]`, `["office"]`, 1),
		"postings/a/noid.json":     strings.Replace(caseJSON("x", "a", true), `"id":"x"`, `"id":""`, 1),
		"postings/a/nolabels.json": `{"id":"nolabels","occupation":"a","input":{"text":"t"}}`,
		"postings/b/dup.json":      caseJSON("good", "b", true),
	})
	_, err := LoadDir(dir, false)
	if err == nil {
		t.Fatal("want an error")
	}
	msg := err.Error()
	for _, want := range []string{
		"a/broken.json: not valid case JSON",
		`a/misspelt.json: labels: json: unknown field "year_required"`,
		`a/badmode.json: labels: work mode "office"`,
		`a/noid.json: "id" is missing`,
		`a/nolabels.json: "labels" is missing`,
		`b/dup.json: id "good" is also used by a/good.json`,
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("error lacks %q:\n%s", want, msg)
		}
	}
}

func TestLoadDirEmptySubset(t *testing.T) {
	dir := writeFiles(t, map[string]string{"postings/a/x.json": caseJSON("x", "a", false)})
	if _, err := LoadDir(dir, true); err == nil || !strings.Contains(err.Error(), `"ci": true`) {
		t.Errorf("err = %v", err)
	}
	if _, err := LoadDir(t.TempDir(), false); err == nil {
		t.Error("an empty folder should be an error")
	}
}

func caseIDs(cs []Case) string {
	var ids []string
	for _, c := range cs {
		ids = append(ids, c.ID)
	}
	return strings.Join(ids, " ")
}

// TestLoadDirSkipsLinks: a linked .json file is refused, not read.
func TestLoadDirSkipsLinks(t *testing.T) {
	outside := writeFiles(t, map[string]string{"secret.json": caseJSON("outside", "a", true)})
	dir := writeFiles(t, map[string]string{"good.json": caseJSON("good", "a", true)})
	if err := os.Symlink(filepath.Join(outside, "secret.json"), filepath.Join(dir, "link.json")); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	_, err := LoadDir(dir, false)
	if err == nil || !strings.Contains(err.Error(), "link.json: not a regular file") {
		t.Errorf("LoadDir with a linked case = %v", err)
	}
}
