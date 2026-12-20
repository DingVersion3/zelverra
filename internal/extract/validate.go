package extract

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"unicode"
)

// Limits on a reply's lists and strings. Real postings are far within them;
// longer values are cut, extra items dropped.
const (
	maxTitle       = 200
	maxStackItem   = 80
	maxStack       = 60
	maxLocation    = 200
	maxLocations   = 50
	maxPhrase      = 300 // characters; rules.MaxPhrase must match
	maxQuestion    = 300
	maxAmbiguities = 20
	maxYears       = 50
	maxPay         = 100_000_000
)

// Validate checks a reply beyond what the JSON Schema says and returns the
// cleaned facts. It rejects a reply that is not one JSON object with every
// key, has a value outside the allowed ones, years outside 0 to 50, pay that is
// not positive or has min above max, a currency that is not three letters,
// or an ambiguity whose phrase is not in the posting. It cleans the rest:
// whitespace and control characters, overlong strings and lists, and
// repeated items; and a seniority level the posting does not state becomes
// "unknown" (statedSeniority). Error messages never quote the reply or the
// posting.
func Validate(raw json.RawMessage, in Input) (Facts, error) {
	body := stripFence(raw)
	var keys map[string]json.RawMessage
	if err := decodeOne(body, &keys); err != nil {
		return Facts{}, fmt.Errorf("the reply is not a JSON object: %w", err)
	}
	if err := hasKeys(keys, "reply", "title", "seniority", "years_required", "stack", "work_modes", "locations", "salary", "ambiguities"); err != nil {
		return Facts{}, err
	}
	var r struct {
		Title         string            `json:"title"`
		Seniority     string            `json:"seniority"`
		YearsRequired *float64          `json:"years_required"`
		Stack         []string          `json:"stack"`
		WorkModes     []string          `json:"work_modes"`
		Locations     []string          `json:"locations"`
		Salary        json.RawMessage   `json:"salary"`
		Ambiguities   []json.RawMessage `json:"ambiguities"`
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return Facts{}, fmt.Errorf("the reply does not match the schema: %w", typeOnly(err))
	}

	f := Facts{Stack: []string{}, WorkModes: []string{}, Locations: []string{}, Ambiguities: []Ambiguity{}}
	if f.Title = clean(r.Title, maxTitle); f.Title == "" {
		return Facts{}, errors.New("the title is empty")
	}
	f.Seniority = strings.ToLower(strings.TrimSpace(r.Seniority))
	if !slices.Contains(Seniorities, f.Seniority) {
		return Facts{}, errors.New("seniority is not one of the allowed levels")
	}
	f.Seniority = statedSeniority(f.Seniority, in)
	if y := r.YearsRequired; y != nil {
		if math.IsNaN(*y) || *y < 0 || *y > maxYears {
			return Facts{}, fmt.Errorf("years_required must be a number from 0 to %d", maxYears)
		}
		n := math.Round(*y*100) / 100
		f.YearsRequired = &n
	}
	f.Stack = cleanList(r.Stack, maxStackItem, maxStack)
	for _, m := range r.WorkModes {
		m = strings.ToLower(strings.TrimSpace(m))
		if !slices.Contains(WorkModes, m) {
			return Facts{}, errors.New("a work mode is not remote, hybrid or onsite")
		}
		if !slices.Contains(f.WorkModes, m) {
			f.WorkModes = append(f.WorkModes, m)
		}
	}
	f.Locations = cleanList(r.Locations, maxLocation, maxLocations)
	s, err := salary(r.Salary)
	if err != nil {
		return Facts{}, err
	}
	f.Salary = s
	if f.Ambiguities, err = ambiguities(r.Ambiguities, in); err != nil {
		return Facts{}, err
	}
	return f, nil
}

// decodeOne decodes exactly one JSON value from b.
func decodeOne(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	if err := dec.Decode(v); err != nil {
		return typeOnly(err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("there is text after the JSON")
	}
	return nil
}

// typeOnly keeps a decoding error's kind without the value that caused it.
func typeOnly(err error) error {
	var te *json.UnmarshalTypeError
	if errors.As(err, &te) {
		if te.Field == "" {
			return errors.New("a value has the wrong type")
		}
		return fmt.Errorf("%s has the wrong type", te.Field)
	}
	var se *json.SyntaxError
	if errors.As(err, &se) {
		return fmt.Errorf("invalid JSON at byte %d", se.Offset)
	}
	if strings.HasPrefix(err.Error(), "json: unknown field") {
		return errors.New("it has a key the schema does not allow")
	}
	return errors.New("invalid JSON")
}

// hasKeys checks that obj has every key named.
func hasKeys(obj map[string]json.RawMessage, what string, keys ...string) error {
	if obj == nil {
		return fmt.Errorf("the %s is not a JSON object", what)
	}
	for _, k := range keys {
		if _, ok := obj[k]; !ok {
			return fmt.Errorf("the %s has no %s", what, k)
		}
	}
	if len(obj) != len(keys) {
		return fmt.Errorf("the %s has keys the schema does not allow", what)
	}
	return nil
}

// stripFence removes a Markdown code fence some models wrap JSON in.
func stripFence(raw []byte) []byte {
	b := bytes.TrimSpace(raw)
	if !bytes.HasPrefix(b, []byte("```")) || !bytes.HasSuffix(b, []byte("```")) || len(b) < 6 {
		return b
	}
	b = b[3 : len(b)-3]
	if i := bytes.IndexByte(b, '\n'); i >= 0 && !bytes.ContainsAny(b[:i], "{[") {
		b = b[i+1:] // the fence's language tag, such as json
	}
	return bytes.TrimSpace(b)
}

func salary(raw json.RawMessage) (*Salary, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		return nil, errors.New("salary is not an object or null")
	}
	if err := hasKeys(keys, "salary", "min", "max", "currency", "period"); err != nil {
		return nil, err
	}
	var s Salary
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil, fmt.Errorf("salary does not match the schema: %w", typeOnly(err))
	}
	if s.Min == nil && s.Max == nil {
		return nil, nil // no figure: no stated pay
	}
	for _, v := range []*float64{s.Min, s.Max} {
		if v != nil && (*v <= 0 || *v > maxPay || math.IsNaN(*v) || math.IsInf(*v, 0)) {
			return nil, errors.New("a salary figure is not a positive amount")
		}
	}
	if s.Min != nil && s.Max != nil && *s.Min > *s.Max {
		return nil, errors.New("the salary minimum is above the maximum")
	}
	s.Currency = strings.ToUpper(strings.TrimSpace(s.Currency))
	if len(s.Currency) != 3 || strings.IndexFunc(s.Currency, func(r rune) bool { return r < 'A' || r > 'Z' }) >= 0 {
		return nil, errors.New("the salary currency is not a three-letter code")
	}
	s.Period = strings.ToLower(strings.TrimSpace(s.Period))
	if !slices.Contains(SalaryPeriods, s.Period) {
		return nil, errors.New("the salary period is not one of the allowed periods")
	}
	return &s, nil
}

func ambiguities(raws []json.RawMessage, in Input) ([]Ambiguity, error) {
	out := []Ambiguity{}
	if len(raws) == 0 {
		return out, nil
	}
	haystack := normPhrase(in.Title) + "\n" + normPhrase(in.Location) + "\n" + normPhrase(in.Text)
	seen := map[string]bool{}
	for i, raw := range raws {
		var keys map[string]json.RawMessage
		if err := json.Unmarshal(raw, &keys); err != nil {
			return nil, fmt.Errorf("ambiguity %d is not an object", i+1)
		}
		if err := hasKeys(keys, fmt.Sprintf("ambiguity %d", i+1), "field", "phrase", "question"); err != nil {
			return nil, err
		}
		var a Ambiguity
		if err := json.Unmarshal(raw, &a); err != nil {
			return nil, fmt.Errorf("ambiguity %d does not match the schema: %w", i+1, typeOnly(err))
		}
		a.Field = strings.ToLower(strings.TrimSpace(a.Field))
		if !slices.Contains(AmbiguityFields, a.Field) {
			return nil, fmt.Errorf("ambiguity %d is about a field that does not exist", i+1)
		}
		// An ambiguity that quotes nothing from the posting, or asks
		// nothing, is dropped: the rest of the reading is still good, and
		// only a phrase really in the posting may become a question.
		phrase := clean(a.Phrase, 1<<20)
		norm := normPhrase(phrase)
		if norm == "" || !strings.Contains(haystack, norm) {
			continue
		}
		if a.Question = clean(a.Question, maxQuestion); a.Question == "" {
			continue
		}
		key := a.Field + "\x00" + norm
		if seen[key] || len(out) == maxAmbiguities {
			continue
		}
		seen[key] = true
		a.Phrase = clean(phrase, maxPhrase)
		out = append(out, a)
	}
	return out, nil
}

// normPhrase makes text comparable for the phrase check: lower case, one
// kind of quote, dash and space.
func normPhrase(s string) string {
	s = strings.Map(func(r rune) rune {
		if invisible(r) && !unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
	s = phraseReplacer.Replace(strings.ToLower(s))
	return strings.Join(strings.Fields(s), " ")
}

var phraseReplacer = strings.NewReplacer(
	"\u2018", "'", "\u2019", "'", "\u201a", "'", "\u201b", "'", "\u2032", "'", "`", "'",
	"\u201c", `"`, "\u201d", `"`, "\u201e", `"`, "\u201f", `"`, "\u2033", `"`, "\u00ab", `"`, "\u00bb", `"`,
	"\u2010", "-", "\u2011", "-", "\u2012", "-", "\u2013", "-", "\u2014", "-", "\u2212", "-",
	"\u00ad", "", "\u200b", "", "\u2026", "...",
)

// invisible reports characters that show nothing themselves: controls,
// and format characters (Unicode Cf) such as text-direction overrides,
// which could make model-written text display in a misleading order.
// The emoji joiner U+200D is kept.
func invisible(r rune) bool {
	return unicode.IsControl(r) || (unicode.Is(unicode.Cf, r) && r != '\u200d')
}

// clean removes invisible characters, collapses whitespace and cuts s to
// max characters.
func clean(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case invisible(r):
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	s, _ = capRunes(s, max)
	return strings.TrimSpace(s)
}

// cleanList cleans each item, drops empty and repeated ones (ignoring case)
// and keeps at most maxItems.
func cleanList(items []string, maxLen, maxItems int) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, it := range items {
		it = clean(it, maxLen)
		k := strings.ToLower(it)
		if it == "" || seen[k] {
			continue
		}
		if len(out) == maxItems {
			break
		}
		seen[k] = true
		out = append(out, it)
	}
	return out
}
