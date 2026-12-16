package evals

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/DingVersion3/zelverra/internal/extract"
)

// Case is one labelled posting, stored as one JSON file:
// postings/<occupation>/<id>.json in the eval set, checkset/<id>.json here.
type Case struct {
	ID         string        `json:"id"`
	Occupation string        `json:"occupation"`
	SourceURL  string        `json:"source_url"`
	Input      CaseInput     `json:"input"`
	Labels     extract.Facts `json:"labels"`
	// CI marks the cases in the small subset CI runs on every push.
	CI bool `json:"ci"`
}

// CaseInput is the posting as a source gives it.
type CaseInput struct {
	Title    string `json:"title"`
	Company  string `json:"company"`
	Location string `json:"location"`
	Text     string `json:"text"`
	// Salary is the job board's own pay field, when it has one.
	Salary string `json:"salary,omitempty"`
}

// Extract returns the posting as extraction takes it.
func (in CaseInput) Extract() extract.Input {
	return extract.Input{Title: in.Title, Company: in.Company, Location: in.Location, Text: in.Text, Salary: in.Salary}
}

// LoadDir reads an eval set: every .json file under dir/postings, or under
// dir itself when it has no postings folder. With subsetOnly it keeps only
// the cases marked "ci". Every bad file is reported, by path, in one error.
func LoadDir(dir string, subsetOnly bool) ([]Case, error) {
	root := dir
	if st, err := os.Stat(filepath.Join(dir, "postings")); err == nil && st.IsDir() {
		root = filepath.Join(dir, "postings")
	}
	cases, err := loadFS(os.DirFS(root), subsetOnly)
	if err != nil {
		return nil, fmt.Errorf("load eval set %s: %w", root, err)
	}
	return cases, nil
}

// loadFS reads every .json file in fsys, skipping hidden folders.
func loadFS(fsys fs.FS, subsetOnly bool) ([]Case, error) {
	var cases []Case
	var errs []error
	seen := map[string]string{}
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != "." && strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			return nil
		}
		if path.Ext(p) != ".json" {
			return nil
		}
		if !d.Type().IsRegular() {
			// A link could pull in a file from outside the set, and a
			// rejected label value would then show in the CI log.
			errs = append(errs, fmt.Errorf("%s: not a regular file (links are not followed)", p))
			return nil
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		c, err := parseCase(data)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", p, err))
			return nil
		}
		if prev, ok := seen[c.ID]; ok {
			errs = append(errs, fmt.Errorf("%s: id %q is also used by %s", p, c.ID, prev))
			return nil
		}
		seen[c.ID] = p
		if !subsetOnly || c.CI {
			cases = append(cases, c)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	if len(cases) == 0 {
		if subsetOnly {
			return nil, errors.New(`no cases are marked "ci": true`)
		}
		return nil, errors.New("no cases found")
	}
	sort.Slice(cases, func(i, j int) bool {
		if cases[i].Occupation != cases[j].Occupation {
			return cases[i].Occupation < cases[j].Occupation
		}
		return cases[i].ID < cases[j].ID
	})
	return cases, nil
}

// parseCase decodes one case file and checks it. Unknown fields inside the
// labels are errors, so a misspelt label is never silently read as empty.
func parseCase(data []byte) (Case, error) {
	var raw struct {
		Case
		Labels json.RawMessage `json:"labels"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return Case{}, fmt.Errorf("not valid case JSON: %w", err)
	}
	c := raw.Case
	if len(raw.Labels) == 0 || string(raw.Labels) == "null" {
		return Case{}, errors.New(`"labels" is missing`)
	}
	dec := json.NewDecoder(bytes.NewReader(raw.Labels))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c.Labels); err != nil {
		return Case{}, fmt.Errorf("labels: %w", err)
	}
	if err := checkCase(c); err != nil {
		return Case{}, err
	}
	return c, nil
}

func checkCase(c Case) error {
	switch {
	case strings.TrimSpace(c.ID) == "":
		return errors.New(`"id" is missing`)
	case strings.TrimSpace(c.Occupation) == "":
		return errors.New(`"occupation" is missing`)
	case strings.TrimSpace(c.Input.Text) == "":
		return errors.New(`"input.text" is missing`)
	}
	l := c.Labels
	if !slices.Contains(extract.Seniorities, l.Seniority) {
		return fmt.Errorf("labels: seniority %q is not one of %v", l.Seniority, extract.Seniorities)
	}
	for _, m := range l.WorkModes {
		if !slices.Contains(extract.WorkModes, m) {
			return fmt.Errorf("labels: work mode %q is not one of %v", m, extract.WorkModes)
		}
	}
	if l.YearsRequired != nil && (*l.YearsRequired < 0 || *l.YearsRequired > 50) {
		return fmt.Errorf("labels: years_required %v is out of range", *l.YearsRequired)
	}
	if s := l.Salary; s != nil {
		if !slices.Contains(extract.SalaryPeriods, s.Period) {
			return fmt.Errorf("labels: salary period %q is not one of %v", s.Period, extract.SalaryPeriods)
		}
		if s.Min == nil && s.Max == nil {
			return errors.New("labels: salary has neither min nor max; use null for no salary")
		}
		if len(s.Currency) != 3 {
			return fmt.Errorf("labels: salary currency %q is not an ISO 4217 code", s.Currency)
		}
	}
	for _, a := range l.Ambiguities {
		if !slices.Contains(extract.AmbiguityFields, a.Field) {
			return fmt.Errorf("labels: ambiguity field %q is not one of %v", a.Field, extract.AmbiguityFields)
		}
		if a.Phrase == "" {
			return errors.New("labels: an ambiguity has no phrase")
		}
	}
	return nil
}
