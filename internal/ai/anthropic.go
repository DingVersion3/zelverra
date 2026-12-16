package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// anthropicMaxTokens is the reply cap unless the request asks for more.
const anthropicMaxTokens = 16000

// anthropicProvider talks to the Anthropic Messages API through the
// official SDK.
type anthropicProvider struct {
	client anthropic.Client
	model  string
	key    string
}

func newAnthropic(cfg SlotConfig, hc *http.Client, extra ...option.RequestOption) (*anthropicProvider, error) {
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, &AuthError{Err: errors.New("enter an Anthropic API key")}
	}
	opts := []option.RequestOption{
		// Read nothing from the environment (ANTHROPIC_BASE_URL, other
		// keys, custom headers): the slot's settings are the whole truth.
		option.WithoutEnvironmentDefaults(),
		option.WithAPIKey(cfg.APIKey),
		option.WithHTTPClient(hc),
		// The router owns retries and cooldowns.
		option.WithMaxRetries(0),
		// The shared client already bounds each request; this also stops
		// the SDK refusing a large MaxTokens without streaming.
		option.WithRequestTimeout(cloudTimeout),
	}
	opts = append(opts, extra...)
	return &anthropicProvider{
		client: anthropic.NewClient(opts...),
		model:  strings.TrimSpace(cfg.Model),
		key:    cfg.APIKey,
	}, nil
}

// Complete asks for JSON through structured outputs (output_config.format)
// and returns the reply's text block.
func (p *anthropicProvider) Complete(ctx context.Context, req Request) (json.RawMessage, error) {
	maxTokens := anthropicMaxTokens
	if req.MaxTokens > maxTokens {
		maxTokens = req.MaxTokens
	}
	params := anthropic.MessageNewParams{
		Model:     anthropic.Model(p.model),
		MaxTokens: int64(maxTokens),
		Messages: []anthropic.MessageParam{
			anthropic.NewUserMessage(anthropic.NewTextBlock(req.Prompt)),
		},
	}
	if req.System != "" {
		params.System = []anthropic.TextBlockParam{{Text: req.System}}
	}
	if len(req.Schema) > 0 {
		var schema map[string]any
		if err := json.Unmarshal(req.Schema, &schema); err != nil {
			return nil, &ConfigError{Err: fmt.Errorf("the request's JSON schema is not a JSON object: %w", err)}
		}
		params.OutputConfig = anthropic.OutputConfigParam{
			Format: anthropic.JSONOutputFormatParam{Schema: schema},
		}
	}

	msg, err := p.client.Messages.New(ctx, params)
	if err != nil {
		return nil, p.mapError(ctx, err)
	}

	switch msg.StopReason {
	case anthropic.StopReasonRefusal:
		return nil, &OutputError{Err: errors.New("the model declined")}
	case anthropic.StopReasonMaxTokens:
		return nil, &OutputError{Err: errors.New("the reply was cut off at the token limit")}
	}
	var text strings.Builder
	for _, block := range msg.Content {
		if b, ok := block.AsAny().(anthropic.TextBlock); ok {
			text.WriteString(b.Text)
		}
	}
	out, err := cleanReply(text.String())
	if err != nil {
		return nil, &OutputError{Err: err}
	}
	return out, nil
}

// mapError turns an SDK error into an error kind. The message quotes the
// API's own message, never the request or the key.
func (p *anthropicProvider) mapError(ctx context.Context, err error) error {
	var apierr *anthropic.Error
	if !errors.As(err, &apierr) {
		return transportError(ctx, err, p.key)
	}
	text := apierr.Message
	if text == "" {
		text = http.StatusText(apierr.StatusCode)
	}
	msg := fmt.Errorf("HTTP %d: %s", apierr.StatusCode, quote(text, p.key))
	switch apierr.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return &AuthError{Err: msg}
	case http.StatusTooManyRequests, http.StatusPaymentRequired:
		var h http.Header
		if apierr.Response != nil {
			h = apierr.Response.Header
		}
		wait := retryHint(h, time.Now())
		if apierr.StatusCode == http.StatusPaymentRequired ||
			apierr.ErrorCode() == anthropic.ErrorCodeEnforcedSpendLimitReached {
			wait = quotaCooldown
		}
		return &LimitError{RetryAfter: wait, Err: msg}
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge:
		return &RejectedError{Err: msg}
	case http.StatusNotFound:
		return &ConfigError{Err: msg}
	default: // 529 overloaded, other 5xx, anything unexpected
		return &UnavailableError{Err: msg}
	}
}
