package factread

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
)

// Limits on a reply's lists and strings. Real resumes are far within them;
// longer text is cut and extra items dropped. Email, phone and URLs are
// dropped instead of cut, since a cut one would be wrong.
const (
	maxName     = 200 // names, titles, places, labels, skills, stack items
	maxDate     = 100
	maxSummary  = 1000
	maxURL      = 500
	maxEmail    = 254
	maxPhone    = 50
	maxJobs     = 30
	maxSchools  = 20
	maxProjects = 30
	maxSkills   = 100
	maxLinks    = 10
	maxStack    = 30

	// maxReplyBytes refuses a reply far over any real one before it is
	// parsed: the request allows 8,192 tokens, about 32 KiB of JSON.
	maxReplyBytes  = 256 << 10
	minPhoneDigits = 7
	maxPhoneDigits = 20 // a long international number with an extension
)

// Validate checks a reply and returns the cleaned draft. It rejects a reply
// that is not one JSON object with exactly the schema's keys, at every
// level, or that has a value of the wrong type (null counts as an empty
// string or list). It cleans the rest: invisible characters, whitespace,
// overlong strings and lists, entries with nothing in them and repeated
// skills.
//
// The draft is the user's identity, so the email, phone, full name and
// every URL must be found in the documents' text as sent to the model; a
// value that is not is dropped, not an error, as the user reviews the
// draft anyway. URLs must be http or https (a bare domain gets https://).
//
// Error messages never quote the reply or the documents.
func Validate(raw json.RawMessage, docs []Doc) (Draft, error) {
	if len(raw) > maxReplyBytes {
		return Draft{}, errors.New("the reply is too long")
	}
	var top map[string]json.RawMessage
	if err := decodeOne(stripFence(raw), &top); err != nil {
		return Draft{}, fmt.Errorf("the reply is not a JSON object: %w", err)
	}
	if err := hasKeys(top, "reply", "contact", "experience", "education", "projects", "skills"); err != nil {
		return Draft{}, err
	}
	g := newGround(docs)
	var d Draft
	var err error
	if d.Contact, err = contact(top["contact"], g); err != nil {
		return Draft{}, err
	}
	if d.Experience, err = experience(top["experience"]); err != nil {
		return Draft{}, err
	}
	if d.Education, err = education(top["education"]); err != nil {
		return Draft{}, err
	}
	if d.Projects, err = projects(top["projects"], g); err != nil {
		return Draft{}, err
	}
	skills, err := texts(top["skills"], "skills")
	if err != nil {
		return Draft{}, err
	}
	d.Skills = cleanList(skills, maxName, maxSkills)
	return d, nil
}

func contact(raw json.RawMessage, g ground) (Contact, error) {
	const what = "contact"
	m, err := object(raw, what, "full_name", "email", "phone", "location", "links")
	if err != nil {
		return Contact{}, err
	}
	s, err := fields(m, what, "full_name", "email", "phone", "location")
	if err != nil {
		return Contact{}, err
	}
	c := Contact{
		FullName: g.name(s[0]),
		Email:    g.email(s[1]),
		Phone:    g.phone(s[2]),
		Location: clean(s[3], maxName),
		Links:    []Link{},
	}
	links, err := array(m["links"], "links")
	if err != nil {
		return Contact{}, err
	}
	seen := map[string]bool{}
	for i, raw := range links {
		if len(c.Links) == maxLinks {
			break
		}
		what := fmt.Sprintf("link %d", i+1)
		m, err := object(raw, what, "label", "url")
		if err != nil {
			return Contact{}, err
		}
		s, err := fields(m, what, "label", "url")
		if err != nil {
			return Contact{}, err
		}
		u := g.url(s[1])
		if u == "" || seen[strings.ToLower(u)] {
			continue
		}
		seen[strings.ToLower(u)] = true
		c.Links = append(c.Links, Link{Label: clean(s[0], maxName), URL: u})
	}
	return c, nil
}

func experience(raw json.RawMessage) ([]Experience, error) {
	out := []Experience{}
	items, err := array(raw, "experience")
	if err != nil {
		return nil, err
	}
	for i, raw := range items {
		if len(out) == maxJobs {
			break
		}
		what := fmt.Sprintf("experience %d", i+1)
		keys := []string{"title", "company", "location", "start", "end", "summary"}
		m, err := object(raw, what, keys...)
		if err != nil {
			return nil, err
		}
		s, err := fields(m, what, keys...)
		if err != nil {
			return nil, err
		}
		e := Experience{
			Title: clean(s[0], maxName), Company: clean(s[1], maxName), Location: clean(s[2], maxName),
			Start: clean(s[3], maxDate), End: clean(s[4], maxDate), Summary: clean(s[5], maxSummary),
		}
		if e != (Experience{}) {
			out = append(out, e)
		}
	}
	return out, nil
}

func education(raw json.RawMessage) ([]Education, error) {
	out := []Education{}
	items, err := array(raw, "education")
	if err != nil {
		return nil, err
	}
	for i, raw := range items {
		if len(out) == maxSchools {
			break
		}
		what := fmt.Sprintf("education %d", i+1)
		keys := []string{"school", "degree", "field", "start", "end"}
		m, err := object(raw, what, keys...)
		if err != nil {
			return nil, err
		}
		s, err := fields(m, what, keys...)
		if err != nil {
			return nil, err
		}
		e := Education{
			School: clean(s[0], maxName), Degree: clean(s[1], maxName), Field: clean(s[2], maxName),
			Start: clean(s[3], maxDate), End: clean(s[4], maxDate),
		}
		if e != (Education{}) {
			out = append(out, e)
		}
	}
	return out, nil
}

func projects(raw json.RawMessage, g ground) ([]Project, error) {
	out := []Project{}
	items, err := array(raw, "projects")
	if err != nil {
		return nil, err
	}
	for i, raw := range items {
		if len(out) == maxProjects {
			break
		}
		what := fmt.Sprintf("project %d", i+1)
		m, err := object(raw, what, "name", "url", "summary", "stack")
		if err != nil {
			return nil, err
		}
		s, err := fields(m, what, "name", "url", "summary")
		if err != nil {
			return nil, err
		}
		stack, err := texts(m["stack"], what+" stack")
		if err != nil {
			return nil, err
		}
		p := Project{
			Name: clean(s[0], maxName), URL: g.url(s[1]), Summary: clean(s[2], maxSummary),
			Stack: cleanList(stack, maxName, maxStack),
		}
		if p.Name != "" || p.URL != "" || p.Summary != "" || len(p.Stack) > 0 {
			out = append(out, p)
		}
	}
	return out, nil
}

// object decodes raw as a JSON object with exactly the keys named.
func object(raw json.RawMessage, what string, keys ...string) (map[string]json.RawMessage, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return nil, fmt.Errorf("the %s is not a JSON object", what)
	}
	return m, hasKeys(m, what, keys...)
}

// fields decodes the named keys of m as strings; null is "".
func fields(m map[string]json.RawMessage, what string, keys ...string) ([]string, error) {
	out := make([]string, len(keys))
	for i, k := range keys {
		var s *string
		if err := json.Unmarshal(m[k], &s); err != nil {
			return nil, fmt.Errorf("%s in the %s is not a string", k, what)
		}
		if s != nil {
			out[i] = *s
		}
	}
	return out, nil
}

// array decodes raw as a JSON array; null is empty.
func array(raw json.RawMessage, what string) ([]json.RawMessage, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("%s is not a list", what)
	}
	return items, nil
}

// texts decodes raw as a JSON array of strings; null items are skipped.
func texts(raw json.RawMessage, what string) ([]string, error) {
	var items []*string
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("%s is not a list of strings", what)
	}
	out := make([]string, 0, len(items))
	for _, s := range items {
		if s != nil {
			out = append(out, *s)
		}
	}
	return out, nil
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
		return errors.New("a value has the wrong type")
	}
	var se *json.SyntaxError
	if errors.As(err, &se) {
		return fmt.Errorf("invalid JSON at byte %d", se.Offset)
	}
	return errors.New("invalid JSON")
}

// hasKeys checks that obj has exactly the keys named.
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
		if len(out) == maxItems {
			break
		}
		it = clean(it, maxLen)
		k := strings.ToLower(it)
		if it == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, it)
	}
	return out
}
