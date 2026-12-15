package evals

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/DingVersion3/zelverra/internal/ai"
	"github.com/DingVersion3/zelverra/internal/extract"
)

func TestCheckSet(t *testing.T) {
	cs := CheckSet()
	if len(cs) != 16 || (CheckSetChecker{}).Size() != len(cs) {
		t.Fatalf("check set has %d cases, Size says %d", len(cs), CheckSetChecker{}.Size())
	}
	occupations := map[string]bool{}
	ambiguities := 0
	email := regexp.MustCompile(`[\w.+-]+@[\w-]+(\.[\w-]+)+`)
	for _, c := range cs {
		occupations[c.Occupation] = true
		in := c.Input.Extract()
		raw, err := json.Marshal(c.Labels)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := extract.Validate(raw, in); err != nil {
			t.Errorf("%s: labels fail extract.Validate: %v", c.ID, err)
		}
		for _, a := range c.Labels.Ambiguities {
			if !strings.Contains(c.Input.Text, a.Phrase) {
				t.Errorf("%s: ambiguity phrase %q is not in the text", c.ID, a.Phrase)
			}
			if a.Question == "" {
				t.Errorf("%s: ambiguity %q has no question", c.ID, a.Phrase)
			}
		}
		ambiguities += len(c.Labels.Ambiguities)
		if n := len(strings.Fields(c.Input.Text)); n < 150 || n > 500 {
			t.Errorf("%s: %d words, want 150 to 500", c.ID, n)
		}
		for _, e := range email.FindAllString(c.Input.Text, -1) {
			if !strings.HasSuffix(e, "@example.com") {
				t.Errorf("%s: email %s is not at example.com", c.ID, e)
			}
		}
		if c.Input.Title == "" || c.Input.Company == "" || c.Labels.Title == "" {
			t.Errorf("%s: title or company missing", c.ID)
		}
	}
	if len(occupations) != 11 {
		t.Errorf("check set covers %d occupations, want 11: %v", len(occupations), occupations)
	}
	if ambiguities < 4 {
		t.Errorf("check set has %d ambiguities, want at least 4", ambiguities)
	}
	// CheckSet hands out copies.
	cs[0].ID = "changed"
	if CheckSet()[0].ID == "changed" {
		t.Error("CheckSet returned shared memory")
	}
}

func checkSetAnswers() []any {
	var out []any
	for _, c := range CheckSet() {
		out = append(out, c.Labels)
	}
	return out
}

func TestCheckSetChecker(t *testing.T) {
	var c CheckSetChecker
	if c.PassMark() != CheckPassMark {
		t.Error("PassMark")
	}
	score, err := c.Check(context.Background(), &fakeDoer{replies: checkSetAnswers()})
	if err != nil || score != 1 {
		t.Errorf("perfect answers: score %v, err %v", score, err)
	}

	// A model that answers badly scores low but the check itself succeeds.
	score, err = c.Check(context.Background(), &fakeDoer{replies: []any{json.RawMessage(`"nonsense"`)}})
	if err != nil || score != 0 {
		t.Errorf("bad answers: score %v, err %v", score, err)
	}

	// A refused key means the check could not be judged.
	_, err = c.Check(context.Background(), &fakeDoer{replies: []any{&ai.AuthError{Err: errors.New("no")}}})
	var auth *ai.AuthError
	if !errors.As(err, &auth) {
		t.Errorf("auth failure: err = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Check(ctx, &fakeDoer{replies: checkSetAnswers()}); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: err = %v", err)
	}
}
