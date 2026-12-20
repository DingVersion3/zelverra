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
	answers := checkSetAnswers()
	shifted := append(answers[1:], answers[0]) // each posting gets the next one's facts
	score, err = c.Check(context.Background(), &fakeDoer{replies: shifted})
	if err != nil || score >= c.PassMark() {
		t.Errorf("bad answers: score %v, err %v", score, err)
	}

	// Some replies unreadable, the rest right: a score, no error.
	mixed := checkSetAnswers()
	mixed[0] = json.RawMessage(`"nonsense"`)
	score, err = c.Check(context.Background(), &fakeDoer{replies: mixed})
	if err != nil || score <= 0 || score >= 1 {
		t.Errorf("mixed answers: score %v, err %v", score, err)
	}

	// Not one usable reply: the check says why instead of scoring 0.
	var noReply *ai.NoReplyError
	_, err = c.Check(context.Background(), &fakeDoer{replies: []any{json.RawMessage(`"nonsense"`)}})
	var out *ai.OutputError
	if !errors.As(err, &noReply) || !errors.As(err, &out) {
		t.Errorf("unreadable answers: err = %v", err)
	}
	_, err = c.Check(context.Background(), &fakeDoer{replies: []any{&ai.ConfigError{Err: errors.New("HTTP 404: model not found")}}})
	var cfg *ai.ConfigError
	if !errors.As(err, &noReply) || !errors.As(err, &cfg) || !strings.Contains(err.Error(), "model not found") {
		t.Errorf("rejected requests: err = %v", err)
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
