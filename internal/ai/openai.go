package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// openAI talks to any server that speaks the OpenAI chat completions API.
type openAI struct {
	hc       *http.Client
	endpoint string // {BaseURL}/chat/completions
	model    string
	key      string
	// local: the server runs on the user's own computer or network
	// (IsLocal). It gets localTimeout instead of cloudTimeout, and is
	// asked not to think first.
	local   bool
	timeout time.Duration
}

func newOpenAI(cfg SlotConfig, hc *http.Client) (*openAI, error) {
	base, err := CheckBaseURL(cfg.BaseURL)
	if err != nil {
		return nil, &ConfigError{Err: err}
	}
	p := &openAI{hc: hc, endpoint: base + "/chat/completions", model: strings.TrimSpace(cfg.Model), key: cfg.APIKey, timeout: cloudTimeout}
	if IsLocal(AdapterOpenAI, base) {
		p.local, p.timeout = true, localTimeout
	}
	return p, nil
}

// Output formats, from the strictest down. Servers support different
// subsets, so a rejected format steps down to the next.
const (
	formatSchema = iota // response_format json_schema
	formatObject        // response_format json_object
	formatNone          // no response_format: the prompt alone asks for JSON
)

// openAIAttempt is what can change between tries of one request.
type openAIAttempt struct {
	format        int
	maxCompletion bool // send max_completion_tokens instead of max_tokens
	noTemperature bool // the model accepts only its default temperature
	noReasoning   bool // the server rejects reasoning_effort
	tries         int
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model               string          `json:"model"`
	Messages            []chatMessage   `json:"messages"`
	MaxTokens           int             `json:"max_tokens,omitempty"`
	MaxCompletionTokens int             `json:"max_completion_tokens,omitempty"`
	Temperature         *float64        `json:"temperature,omitempty"`
	ResponseFormat      json.RawMessage `json:"response_format,omitempty"`
	// ReasoningEffort "none" asks a thinking model (such as Qwen3 on
	// Ollama) to answer straight away. Sent only to local servers:
	// extraction copies facts out and gains little from thinking, which
	// on a CPU takes minutes.
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content json.RawMessage `json:"content"`
			Refusal string          `json:"refusal"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Error json.RawMessage `json:"error"`
}

// Complete sends the request, stepping down through the output formats
// when the server rejects one.
func (p *openAI) Complete(ctx context.Context, req Request) (json.RawMessage, error) {
	a := openAIAttempt{}
	if len(req.Schema) == 0 {
		a.format = formatObject
	}
	for {
		a.tries++
		status, header, body, err := p.send(ctx, req, a)
		if err != nil {
			return nil, err
		}
		if status/100 == 2 {
			return p.parse(body)
		}
		if (status == http.StatusBadRequest || status == http.StatusUnprocessableEntity) && a.tries < 6 && p.adjust(&a, body) {
			continue
		}
		return nil, p.statusError(status, header, body)
	}
}

// adjust changes the attempt after a 400 or 422, and reports whether there
// is something left to try. A parameter the server names is fixed first;
// any other rejection steps the output format down.
func (p *openAI) adjust(a *openAIAttempt, body []byte) bool {
	text := strings.ToLower(errorText(body))
	switch {
	case !a.maxCompletion && strings.Contains(text, "max_completion_tokens"):
		a.maxCompletion = true
	case !a.noTemperature && strings.Contains(text, "temperature"):
		a.noTemperature = true
	case p.local && !a.noReasoning && strings.Contains(text, "reasoning"):
		a.noReasoning = true
	case a.format < formatNone:
		a.format++
	default:
		return false
	}
	return true
}

func (p *openAI) send(ctx context.Context, req Request, a openAIAttempt) (int, http.Header, []byte, error) {
	creq, err := p.request(req, a)
	if err != nil {
		return 0, nil, nil, err
	}
	body, err := json.Marshal(creq)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("encode the request: %w", err)
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, &ConfigError{Err: redactErr(err, p.key)}
	}
	hreq.Header.Set("Content-Type", "application/json")
	hreq.Header.Set("Accept", "application/json")
	hreq.Header.Set("User-Agent", UserAgent)
	if p.key != "" {
		hreq.Header.Set("Authorization", "Bearer "+p.key)
	}
	resp, err := p.hc.Do(hreq)
	if err != nil {
		return 0, nil, nil, p.sendError(parent, ctx, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, nil, p.sendError(parent, ctx, err)
	}
	return resp.StatusCode, resp.Header, data, nil
}

// sendError classifies a failed send. Running out of this request's own
// time says so in plain words; the caller's cancellation passes through.
func (p *openAI) sendError(parent, ctx context.Context, err error) error {
	if parent.Err() == nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &UnavailableError{Err: fmt.Errorf("the model gave no answer within %s", plainDuration(p.timeout))}
	}
	return transportError(parent, err, p.key)
}

// plainDuration writes a whole number of minutes or seconds.
func plainDuration(d time.Duration) string {
	if d >= time.Minute && d%time.Minute == 0 {
		if d == time.Minute {
			return "1 minute"
		}
		return fmt.Sprintf("%d minutes", int(d/time.Minute))
	}
	return fmt.Sprintf("%d seconds", int(d/time.Second))
}

func (p *openAI) request(req Request, a openAIAttempt) (chatRequest, error) {
	out := chatRequest{Model: p.model}
	if p.local && !a.noReasoning {
		out.ReasoningEffort = "none"
	}
	if req.System != "" {
		out.Messages = append(out.Messages, chatMessage{Role: "system", Content: req.System})
	}
	out.Messages = append(out.Messages, chatMessage{Role: "user", Content: req.Prompt})
	if req.MaxTokens > 0 {
		if a.maxCompletion {
			out.MaxCompletionTokens = req.MaxTokens
		} else {
			out.MaxTokens = req.MaxTokens
		}
	}
	if !a.noTemperature {
		zero := 0.0
		out.Temperature = &zero
	}
	switch a.format {
	case formatSchema:
		name := req.SchemaName
		if name == "" {
			name = "reply"
		}
		if !json.Valid(req.Schema) {
			return out, &ConfigError{Err: errors.New("the request's JSON schema is not valid JSON")}
		}
		rf, err := json.Marshal(map[string]any{
			"type": "json_schema",
			"json_schema": map[string]any{
				"name":   name,
				"schema": req.Schema,
				"strict": false,
			},
		})
		if err != nil {
			return out, fmt.Errorf("encode the response format: %w", err)
		}
		out.ResponseFormat = rf
	case formatObject:
		out.ResponseFormat = json.RawMessage(`{"type":"json_object"}`)
	}
	return out, nil
}

// parse reads a 2xx reply.
func (p *openAI) parse(body []byte) (json.RawMessage, error) {
	var r chatResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, &OutputError{Err: errors.New("the server's reply was not chat completions JSON")}
	}
	if len(r.Choices) == 0 {
		// Some gateways (OpenRouter) report an upstream failure inside a
		// 200 reply.
		if len(r.Error) > 0 && string(r.Error) != "null" {
			return nil, &UnavailableError{Err: errors.New(quote(errorText(body), p.key))}
		}
		return nil, &OutputError{Err: errors.New("the reply had no choices")}
	}
	c := r.Choices[0]
	switch c.FinishReason {
	case "length":
		return nil, &OutputError{Err: errors.New("the reply was cut off at the token limit")}
	case "content_filter":
		return nil, &OutputError{Err: errors.New("the provider's content filter stopped the reply")}
	}
	if c.Message.Refusal != "" {
		return nil, &OutputError{Err: errors.New("the model declined")}
	}
	text, err := contentText(c.Message.Content)
	if err != nil {
		return nil, &OutputError{Err: err}
	}
	out, err := cleanReply(text)
	if err != nil {
		return nil, &OutputError{Err: err}
	}
	return out, nil
}

// contentText reads message.content: a string, or (on some servers) a list
// of {"type":"text","text":...} parts.
func contentText(raw json.RawMessage) (string, error) {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s, nil
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err == nil {
		var b strings.Builder
		for _, part := range parts {
			if part.Type == "text" {
				b.WriteString(part.Text)
			}
		}
		return b.String(), nil
	}
	return "", errors.New("the reply had no text")
}

// statusError maps a non-2xx reply to an error kind.
func (p *openAI) statusError(status int, h http.Header, body []byte) error {
	msg := fmt.Errorf("HTTP %d: %s", status, quote(errorText(body), p.key))
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return &AuthError{Err: msg}
	case status == http.StatusTooManyRequests || status == http.StatusPaymentRequired:
		return limitError(status, h, body, p.key)
	case status == http.StatusBadRequest || status == http.StatusUnprocessableEntity ||
		status == http.StatusRequestEntityTooLarge:
		return &RejectedError{Err: msg}
	case status == http.StatusNotFound || status == http.StatusMethodNotAllowed:
		return &ConfigError{Err: msg}
	default:
		return &UnavailableError{Err: msg}
	}
}
