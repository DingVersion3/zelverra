package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DingVersion3/zelverra/internal/ai"
)

const fakeKey = "sk-made-up-0123456789"

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestParseFlags(t *testing.T) {
	var stderr bytes.Buffer
	cfg, err := parseFlags([]string{
		"-set", "data", "-subset", "-adapter", "openai", "-base-url", "http://localhost:11434/v1/",
		"-model", "qwen3:1.7b", "-api-key-env", "EVAL_KEY", "-pass-mark", "0.62",
		"-out", "r.json", "-md", "s.md", "-redact",
	}, env(map[string]string{"EVAL_KEY": fakeKey}), &stderr)
	if err != nil {
		t.Fatal(err)
	}
	want := ai.SlotConfig{Adapter: ai.AdapterOpenAI, BaseURL: "http://localhost:11434/v1", Model: "qwen3:1.7b", APIKey: fakeKey}
	if cfg.slot != want || cfg.set != "data" || !cfg.subset || cfg.passMark != 0.62 ||
		cfg.out != "r.json" || cfg.md != "s.md" || !cfg.redact || cfg.apiKeyEnv != "EVAL_KEY" {
		t.Errorf("cfg = %+v", cfg)
	}

	cfg, err = parseFlags([]string{"-set", "d", "-adapter", "anthropic", "-model", "claude-x", "-api-key-env", "K"},
		env(map[string]string{"K": fakeKey}), &stderr)
	if err != nil || cfg.slot.Adapter != ai.AdapterAnthropic || cfg.slot.BaseURL != ai.AnthropicBaseURL || cfg.slot.APIKey != fakeKey {
		t.Errorf("anthropic: cfg %+v, err %v", cfg, err)
	}

	// A local model needs no key.
	cfg, err = parseFlags([]string{"-set", "d", "-base-url", "http://127.0.0.1:11434/v1", "-model", "m"}, env(nil), &stderr)
	if err != nil || cfg.slot.APIKey != "" || cfg.passMark != 0 {
		t.Errorf("no key: cfg %+v, err %v", cfg, err)
	}
}

func TestParseFlagsErrors(t *testing.T) {
	base := []string{"-set", "d", "-base-url", "http://localhost:11434/v1", "-model", "m"}
	for name, tc := range map[string]struct {
		args []string
		env  map[string]string
		want string
	}{
		"no set":            {[]string{"-model", "m", "-base-url", "http://localhost/v1"}, nil, "-set is required"},
		"no model":          {[]string{"-set", "d", "-base-url", "http://localhost/v1"}, nil, "-model is required"},
		"pass mark high":    {append(base, "-pass-mark", "1.5"), nil, "between 0 and 1"},
		"pass mark low":     {append(base, "-pass-mark", "-0.1"), nil, "between 0 and 1"},
		"bad adapter":       {append(base, "-adapter", "gemini"), nil, "openai or anthropic"},
		"no base url":       {[]string{"-set", "d", "-model", "m"}, nil, "-base-url"},
		"remote http":       {[]string{"-set", "d", "-model", "m", "-base-url", "http://example.com/v1"}, nil, "https"},
		"empty key var":     {append(base, "-api-key-env", "MISSING"), nil, "MISSING is empty"},
		"anthropic no key":  {[]string{"-set", "d", "-model", "m", "-adapter", "anthropic"}, nil, "needs -api-key-env"},
		"stray argument":    {append(base, "extra"), nil, "unexpected arguments"},
		"key in env flag":   {append(base, "-api-key-env", fakeKey), nil, "not the key itself"},
		"no api-key flag":   {append(base, "-api-key", fakeKey), nil, "not defined: -api-key"},
		"no api-key= flag":  {append(base, "-api-key="+fakeKey), nil, "not defined: -api-key"},
		"zero case timeout": {append(base, "-case-timeout", "0s"), nil, "-case-timeout"},
	} {
		var stderr bytes.Buffer
		_, err := parseFlags(tc.args, env(tc.env), &stderr)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
			continue
		}
		// A key pasted into the wrong place is never echoed back.
		if out := err.Error() + stderr.String(); strings.Contains(out, fakeKey) {
			t.Errorf("%s: output repeats the key: %s", name, out)
		}
	}
}

func TestParseFlagsHelp(t *testing.T) {
	var stderr bytes.Buffer
	if _, err := parseFlags([]string{"-h"}, env(nil), &stderr); !errors.Is(err, flag.ErrHelp) {
		t.Errorf("err = %v", err)
	}
	if code := run(context.Background(), []string{"-h"}, env(nil), &stderr); code != 0 {
		t.Errorf("-h exits %d", code)
	}
}

// fakeProvider answers every request with the next reply in turn.
type fakeProvider struct {
	replies []any // string JSON or error
	calls   int
}

func (f *fakeProvider) Complete(context.Context, ai.Request) (json.RawMessage, error) {
	r := f.replies[f.calls%len(f.replies)]
	f.calls++
	if err, ok := r.(error); ok {
		return nil, err
	}
	return json.RawMessage(r.(string)), nil
}

const goodFacts = `{"title":"Cashier","seniority":"unknown","years_required":null,"stack":["POS system"],"work_modes":["onsite"],"locations":["Wichita, KS"],"salary":{"min":13.75,"max":13.75,"currency":"USD","period":"hour"},"ambiguities":[]}`

func TestSlotDoer(t *testing.T) {
	isValid := func(raw json.RawMessage) error {
		if string(raw) != goodFacts {
			return errors.New("invalid")
		}
		return nil
	}
	// One invalid reply is retried.
	p := &fakeProvider{replies: []any{`{"bad":1}`, goodFacts}}
	r, err := slotDoer{p: p, model: "m"}.Do(context.Background(), ai.Request{}, isValid)
	if err != nil || string(r.JSON) != goodFacts || r.Model != "m" || p.calls != 2 {
		t.Errorf("retry: reply %s, err %v, calls %d", r.JSON, err, p.calls)
	}
	// Two invalid replies fail as an OutputError.
	p = &fakeProvider{replies: []any{`{"bad":1}`}}
	_, err = slotDoer{p: p}.Do(context.Background(), ai.Request{}, isValid)
	var out *ai.OutputError
	if !errors.As(err, &out) || p.calls != 2 {
		t.Errorf("two bad replies: err %v, calls %d", err, p.calls)
	}
	// Other errors are not retried.
	p = &fakeProvider{replies: []any{&ai.AuthError{Err: errors.New("no")}}}
	_, err = slotDoer{p: p}.Do(context.Background(), ai.Request{}, isValid)
	var auth *ai.AuthError
	if !errors.As(err, &auth) || p.calls != 1 {
		t.Errorf("auth: err %v, calls %d", err, p.calls)
	}
}

const secretText = "SECRET-POSTING-TEXT"

func writeSet(t *testing.T, n int) string {
	t.Helper()
	dir := t.TempDir()
	for i := range n {
		id := "c" + string(rune('a'+i))
		c := `{"id":"` + id + `","occupation":"cashiers","source_url":"https://example.com/x",` +
			`"input":{"title":"Cashier","company":"Made Up Co","location":"Wichita, KS","text":"` + secretText + `"},` +
			`"labels":` + goodFacts + `,"ci":true}`
		p := filepath.Join(dir, "postings", "cashiers", id+".json")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func useProvider(t *testing.T, p ai.Provider) {
	t.Helper()
	old := newProvider
	newProvider = func(ai.SlotConfig) (ai.Provider, error) { return p, nil }
	t.Cleanup(func() { newProvider = old })
}

func TestRunExitCodes(t *testing.T) {
	wrong := strings.Replace(goodFacts, `"Cashier"`, `"Clerk"`, 1)
	for name, tc := range map[string]struct {
		replies  []any
		passMark string
		code     int
	}{
		"all right":       {[]any{goodFacts}, "0.9", 0},
		"below pass mark": {[]any{wrong}, "0.9", 1},
		"at pass mark":    {[]any{wrong}, "0.857", 0},
		// 1 of 10 cases failing is allowed; 2 of 10 is not.
		"10% errors": {append([]any{&ai.UnavailableError{Err: errors.New("down")}}, repeat(goodFacts, 9)...), "0", 0},
		"20% errors": {append([]any{&ai.UnavailableError{Err: errors.New("down")}, &ai.UnavailableError{Err: errors.New("down")}}, repeat(goodFacts, 8)...), "0", 1},
	} {
		dir := writeSet(t, 10)
		useProvider(t, &fakeProvider{replies: tc.replies})
		var stderr bytes.Buffer
		code := run(context.Background(), []string{"-set", dir, "-subset", "-base-url", "http://localhost:11434/v1", "-model", "m", "-pass-mark", tc.passMark}, env(nil), &stderr)
		if code != tc.code {
			t.Errorf("%s: exit %d, want %d\n%s", name, code, tc.code, stderr.String())
		}
	}
}

func repeat(s string, n int) []any {
	out := make([]any, n)
	for i := range out {
		out[i] = s
	}
	return out
}

func TestRunOutputsRedacted(t *testing.T) {
	dir := writeSet(t, 2)
	outDir := t.TempDir()
	useProvider(t, &fakeProvider{replies: []any{
		strings.Replace(goodFacts, `"Cashier"`, `"LABEL-VALUE"`, 1),
		// Fails twice: the first try and the retry.
		&ai.OutputError{Err: errors.New("reply quoted " + secretText)},
		&ai.OutputError{Err: errors.New("reply quoted " + secretText)},
	}})
	var stderr bytes.Buffer
	out, md := filepath.Join(outDir, "r.json"), filepath.Join(outDir, "s.md")
	code := run(context.Background(), []string{"-set", dir, "-base-url", "http://localhost:11434/v1", "-model", "m",
		"-api-key-env", "K", "-redact", "-out", out, "-md", md}, env(map[string]string{"K": fakeKey}), &stderr)
	if code != 1 { // one of two cases failed
		t.Errorf("exit %d", code)
	}
	report, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	summary, err := os.ReadFile(md)
	if err != nil {
		t.Fatal(err)
	}
	all := string(report) + string(summary) + stderr.String()
	for _, leak := range []string{secretText, "LABEL-VALUE", fakeKey, "Wichita", "POS system"} {
		if strings.Contains(all, leak) {
			t.Errorf("output holds %q:\n%s", leak, all)
		}
	}
	var r struct {
		Redacted bool `json:"redacted"`
		Cases    int  `json:"cases"`
		Results  []struct {
			ID    string `json:"id"`
			Diffs []struct {
				Field string `json:"field"`
			} `json:"diffs"`
		} `json:"results"`
	}
	if err := json.Unmarshal(report, &r); err != nil {
		t.Fatal(err)
	}
	if !r.Redacted || r.Cases != 2 || r.Results[0].ID != "ca" || r.Results[0].Diffs[0].Field != "title" {
		t.Errorf("report = %+v", r)
	}
	if !strings.Contains(stderr.String(), "[1/2] ca 0.857") || !strings.Contains(stderr.String(), "[2/2] cb failed (output)") {
		t.Errorf("log:\n%s", stderr.String())
	}
}

func TestRunBadSet(t *testing.T) {
	var stderr bytes.Buffer
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "broken.json"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	code := run(context.Background(), []string{"-set", dir, "-base-url", "http://localhost/v1", "-model", "m"}, env(nil), &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "broken.json") {
		t.Errorf("exit %d:\n%s", code, stderr.String())
	}
}
