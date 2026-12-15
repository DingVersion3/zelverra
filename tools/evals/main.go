// Command evals runs a set of labelled postings through one AI model, scores
// the extracted facts, and writes a report. CI runs it on the private eval
// set's subset with a small local model; it also runs on the built-in check
// set (internal/evals/checkset) for a quick local try.
//
//	go run ./tools/evals -set ../zelverra-evals -subset \
//	    -adapter openai -base-url http://localhost:11434/v1 -model qwen3:1.7b \
//	    -pass-mark 0.6 -out report.json -md summary.md
//
// The API key, when the provider needs one, is read from the environment
// variable named by -api-key-env, never from a flag value. The log holds
// case ids and scores only, never posting text or keys.
//
// It exits 1 when the overall score is below -pass-mark or more than 10% of
// cases fail, and 2 when it cannot run. It is a maintenance tool; the app
// never imports it.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"time"

	"github.com/DingVersion3/zelverra/internal/ai"
	"github.com/DingVersion3/zelverra/internal/evals"
)

// maxErrorRate is the share of failed cases above which a run fails.
const maxErrorRate = 0.10

type config struct {
	set         string
	subset      bool
	slot        ai.SlotConfig
	apiKeyEnv   string
	passMark    float64
	out         string
	md          string
	redact      bool
	caseTimeout time.Duration
}

var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// parseFlags reads the command line. getenv supplies the API key from the
// variable -api-key-env names. Errors never repeat a flag's value, in case
// a key was pasted where a name belongs.
func parseFlags(args []string, getenv func(string) string, stderr io.Writer) (config, error) {
	var cfg config
	var adapter string
	fs := flag.NewFlagSet("evals", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&cfg.set, "set", "", "eval set `folder`: postings/<occupation>/<id>.json, or a folder of case files")
	fs.BoolVar(&cfg.subset, "subset", false, `run only the cases marked "ci": true`)
	fs.StringVar(&adapter, "adapter", "openai", "provider API: openai (OpenAI-compatible, including Ollama) or anthropic")
	fs.StringVar(&cfg.slot.BaseURL, "base-url", "", "OpenAI-compatible base `URL`, e.g. http://localhost:11434/v1")
	fs.StringVar(&cfg.slot.Model, "model", "", "model `name`")
	fs.StringVar(&cfg.apiKeyEnv, "api-key-env", "", "`NAME` of the environment variable holding the API key (optional for local models)")
	fs.Float64Var(&cfg.passMark, "pass-mark", 0, "overall `score` from 0 to 1 the run must reach")
	fs.StringVar(&cfg.out, "out", "", "write the JSON report to this `file`")
	fs.StringVar(&cfg.md, "md", "", "write a Markdown summary to this `file`")
	fs.BoolVar(&cfg.redact, "redact", false, "keep only ids, field names and scores in the report and summary, for public CI")
	fs.DurationVar(&cfg.caseTimeout, "case-timeout", 10*time.Minute, "longest one posting may take")
	if err := fs.Parse(args); err != nil {
		return config{}, err
	}
	if fs.NArg() > 0 {
		return config{}, errors.New("unexpected arguments after the flags")
	}
	if cfg.set == "" {
		return config{}, errors.New("-set is required")
	}
	if cfg.slot.Model == "" {
		return config{}, errors.New("-model is required")
	}
	if cfg.passMark < 0 || cfg.passMark > 1 {
		return config{}, errors.New("-pass-mark must be between 0 and 1")
	}
	if cfg.caseTimeout <= 0 {
		return config{}, errors.New("-case-timeout must be positive")
	}
	if cfg.apiKeyEnv != "" {
		if !envName.MatchString(cfg.apiKeyEnv) {
			return config{}, errors.New("-api-key-env takes the name of an environment variable, not the key itself")
		}
		cfg.slot.APIKey = getenv(cfg.apiKeyEnv)
		if cfg.slot.APIKey == "" {
			return config{}, fmt.Errorf("environment variable %s is empty", cfg.apiKeyEnv)
		}
	}
	switch ai.Adapter(adapter) {
	case ai.AdapterOpenAI:
		u, err := ai.CheckBaseURL(cfg.slot.BaseURL)
		if err != nil {
			return config{}, fmt.Errorf("-base-url: %w", err)
		}
		cfg.slot.Adapter, cfg.slot.BaseURL = ai.AdapterOpenAI, u
	case ai.AdapterAnthropic:
		if cfg.slot.APIKey == "" {
			return config{}, errors.New("the anthropic adapter needs -api-key-env")
		}
		cfg.slot.Adapter, cfg.slot.BaseURL = ai.AdapterAnthropic, ai.AnthropicBaseURL
	default:
		return config{}, errors.New("-adapter must be openai or anthropic")
	}
	return cfg, nil
}

// newProvider builds the adapter for one slot.
var newProvider = func(cfg ai.SlotConfig) (ai.Provider, error) {
	return ai.NewProvider(cfg, ai.NewHTTPClient())
}

// slotDoer is a router with one slot: it calls the provider, validates the
// reply, and retries once when the reply is not valid.
type slotDoer struct {
	p     ai.Provider
	model string
}

func (s slotDoer) Do(ctx context.Context, req ai.Request, validate ai.Validator) (ai.Reply, error) {
	var lastErr error
	for range 2 {
		raw, err := s.p.Complete(ctx, req)
		if err == nil && validate != nil {
			if verr := validate(raw); verr != nil {
				err = &ai.OutputError{Err: verr}
			}
		}
		if err == nil {
			return ai.Reply{JSON: raw, Model: s.model}, nil
		}
		var out *ai.OutputError
		if !errors.As(err, &out) {
			return ai.Reply{}, err
		}
		lastErr = err
	}
	return ai.Reply{}, lastErr
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := run(ctx, os.Args[1:], os.Getenv, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, getenv func(string) string, stderr io.Writer) int {
	cfg, err := parseFlags(args, getenv, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintln(stderr, "evals:", err)
		return 2
	}
	cases, err := evals.LoadDir(cfg.set, cfg.subset)
	if err != nil {
		fmt.Fprintln(stderr, "evals:", err)
		return 2
	}
	p, err := newProvider(cfg.slot)
	if err != nil {
		fmt.Fprintln(stderr, "evals: set up the provider:", err)
		return 2
	}
	fmt.Fprintf(stderr, "evals: %d cases on %s\n", len(cases), ai.Describe(cfg.slot))
	report := evals.Run(ctx, slotDoer{p: p, model: cfg.slot.Model}, cases, evals.Options{
		Model:       cfg.slot.Model,
		CaseTimeout: cfg.caseTimeout,
		Progress: func(done, total int, r evals.CaseResult) {
			// Ids, scores and error kinds only: messages can quote postings.
			if r.ErrorKind != "" {
				fmt.Fprintf(stderr, "[%d/%d] %s failed (%s) in %.1fs\n", done, total, r.ID, r.ErrorKind, float64(r.DurationMS)/1000)
				return
			}
			fmt.Fprintf(stderr, "[%d/%d] %s %.3f in %.1fs\n", done, total, r.ID, r.Overall, float64(r.DurationMS)/1000)
		},
	})
	if cfg.redact {
		report = report.Redact()
	}
	if err := writeOutputs(cfg, report); err != nil {
		fmt.Fprintln(stderr, "evals:", err)
		return 2
	}
	fmt.Fprintf(stderr, "evals: overall %.3f (pass mark %.3f), %d of %d cases failed\n",
		report.Overall, cfg.passMark, report.Errors, report.Cases)
	code := 0
	if report.Overall < cfg.passMark {
		fmt.Fprintln(stderr, "evals: FAIL: the overall score is below the pass mark")
		code = 1
	}
	if report.ErrorRate() > maxErrorRate {
		fmt.Fprintf(stderr, "evals: FAIL: more than %.0f%% of cases failed\n", 100*maxErrorRate)
		code = 1
	}
	if ctx.Err() != nil {
		code = 1
	}
	return code
}

func writeOutputs(cfg config, r evals.Report) error {
	if cfg.out != "" {
		b, err := json.MarshalIndent(r, "", "  ")
		if err != nil {
			return fmt.Errorf("encode the report: %w", err)
		}
		if err := os.WriteFile(cfg.out, append(b, '\n'), 0o644); err != nil {
			return fmt.Errorf("write the report: %w", err)
		}
	}
	if cfg.md != "" {
		if err := os.WriteFile(cfg.md, []byte(r.Markdown()), 0o644); err != nil {
			return fmt.Errorf("write the summary: %w", err)
		}
	}
	return nil
}
