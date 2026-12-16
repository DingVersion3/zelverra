// Package ai sends structured-output requests to AI models through a ranked
// list of slots. Two adapters cover every provider: OpenAI-compatible (most
// cloud services and home-hosted models such as Ollama) and Anthropic.
//
// Every reply is JSON that the caller validates against its schema; a reply
// that does not validate is retried or rejected, never used.
package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Adapter names a provider API shape.
type Adapter string

const (
	// AdapterOpenAI speaks the OpenAI chat completions API: OpenAI,
	// OpenRouter, OpenCode Zen, Gemini, Grok, DeepSeek, Ollama, LM Studio,
	// vLLM and others. Needs a base URL; the API key is optional.
	AdapterOpenAI Adapter = "openai"
	// AdapterAnthropic speaks the Anthropic Messages API. Needs an API key.
	AdapterAnthropic Adapter = "anthropic"
)

// AnthropicBaseURL is the Anthropic adapter's fixed address.
const AnthropicBaseURL = "https://api.anthropic.com"

// SlotConfig is what an adapter needs to reach one model.
type SlotConfig struct {
	Adapter Adapter
	BaseURL string // for AdapterOpenAI, e.g. https://openrouter.ai/api/v1
	Model   string
	APIKey  string // may be empty for a local OpenAI-compatible server
}

// Request is one structured-output call.
type Request struct {
	// System and Prompt are the instructions and the input text.
	System string
	Prompt string
	// SchemaName and Schema describe the JSON the reply must be: a JSON
	// Schema object. Adapters pass it to the provider's structured-output
	// feature where it has one, and always ask for JSON only.
	SchemaName string
	Schema     json.RawMessage
	// MaxTokens caps the reply's length.
	MaxTokens int
	// Personal marks a prompt that holds the user's personal data (a
	// resume). The router then uses local slots only, unless the user has
	// opted in to cloud processing.
	Personal bool
}

// Provider sends one request to one model and returns the reply's JSON
// text, unchecked. Implementations return the error kinds below so the
// router can react.
type Provider interface {
	Complete(ctx context.Context, req Request) (json.RawMessage, error)
}

// LimitError: the provider refused for now (rate limit, quota, lockout).
// The router cools the slot down for RetryAfter, or a default when zero.
type LimitError struct {
	RetryAfter time.Duration
	Err        error
}

func (e *LimitError) Error() string { return "limit reached: " + e.Err.Error() }
func (e *LimitError) Unwrap() error { return e.Err }

// AuthError: the key is missing, wrong or revoked. The slot stays out of
// rotation until the user edits it.
type AuthError struct{ Err error }

func (e *AuthError) Error() string { return "the provider refused the key: " + e.Err.Error() }
func (e *AuthError) Unwrap() error { return e.Err }

// UnavailableError: the provider could not be reached or failed on its
// side (network error, 5xx, timeout). The router cools the slot down
// briefly.
type UnavailableError struct{ Err error }

func (e *UnavailableError) Error() string { return "the provider is unavailable: " + e.Err.Error() }
func (e *UnavailableError) Unwrap() error { return e.Err }

// RejectedError: the provider refused this one request (a 400, 413 or
// 422): a content filter, a prompt longer than the model's context, or a
// parameter it does not take. The router blames the request, not the
// slot; after RecheckAfter different refused requests in a row it has the
// slot's check set run again to tell bad settings from bad postings.
type RejectedError struct{ Err error }

func (e *RejectedError) Error() string { return "the provider refused the request: " + e.Err.Error() }
func (e *RejectedError) Unwrap() error { return e.Err }

// ConfigError: the provider rejected the slot's settings (a 404: an
// unknown model or a wrong address, or repeated refusals). The router cools the slot down for a
// day; editing the slot ends that.
type ConfigError struct{ Err error }

func (e *ConfigError) Error() string {
	return "the provider rejected the settings (check the model name and address): " + e.Err.Error()
}
func (e *ConfigError) Unwrap() error { return e.Err }

// OutputError: the reply was not usable JSON for the schema. The router
// retries once on the same slot, then moves on.
type OutputError struct{ Err error }

func (e *OutputError) Error() string { return "the model's reply was not valid: " + e.Err.Error() }
func (e *OutputError) Unwrap() error { return e.Err }

// ErrNoSlot: no slot can take the request now (none set up, none passed the
// check set, all cooling down, or the request is personal and there is no
// local slot).
var ErrNoSlot = errors.New("no AI model is available")

// Reply is a validated answer and where it came from.
type Reply struct {
	JSON   json.RawMessage
	SlotID int64
	Model  string
}

// Validator checks a reply against the request's schema and the caller's
// own rules. An error makes the router treat the reply as an OutputError.
type Validator func(json.RawMessage) error

// Doer is what callers (extraction, the eval runner) use: the router, or a
// single slot in tests and evals.
type Doer interface {
	Do(ctx context.Context, req Request, validate Validator) (Reply, error)
}

// Describe returns a short, key-free description of a slot for errors and
// logs.
func Describe(c SlotConfig) string {
	if c.Adapter == AdapterAnthropic {
		return fmt.Sprintf("Anthropic %s", c.Model)
	}
	return fmt.Sprintf("%s at %s", c.Model, c.BaseURL)
}
