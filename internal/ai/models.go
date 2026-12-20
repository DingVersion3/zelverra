package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

const (
	// MaxModels caps a provider's model list. OpenRouter, the longest,
	// lists about 500.
	MaxModels = 1000
	// maxModelID is the longest model name kept; a slot's model name has
	// the same cap.
	maxModelID = 200
	// maxModelItems bounds how many entries are read across all pages, so
	// a server that pages forever can't keep the list going.
	maxModelItems = 4 * MaxModels
	// anthropicModelPage is how many models one Anthropic page asks for
	// (the API allows 1 to 1000).
	anthropicModelPage = 1000
)

// ListModels asks a provider which models it offers and returns their IDs,
// sorted, without duplicates, at most MaxModels. An OpenAI-compatible
// server is asked GET {BaseURL}/models; Anthropic is asked through its SDK,
// page by page. cfg.Model is not used.
//
// hc should be the shared client from NewHTTPClient: it allows https, or
// plain http to this computer only, and never follows a redirect to
// another host, so the key goes nowhere but cfg's address. The caller
// bounds the time with ctx. Errors never contain the key. opts are extra
// Anthropic SDK options; tests use them to point the SDK at a test server.
func ListModels(ctx context.Context, cfg SlotConfig, hc *http.Client, opts ...option.RequestOption) ([]string, error) {
	if hc == nil {
		hc = NewHTTPClient()
	}
	switch cfg.Adapter {
	case AdapterOpenAI:
		return listOpenAIModels(ctx, cfg, hc)
	case AdapterAnthropic:
		return listAnthropicModels(ctx, cfg, hc, opts...)
	default:
		return nil, &ConfigError{Err: fmt.Errorf("unknown provider type %q", cfg.Adapter)}
	}
}

// openAIModelList is the OpenAI list models reply: {"data":[{"id":...}]}.
type openAIModelList struct {
	Data []struct {
		ID string `json:"id"`
	} `json:"data"`
}

func listOpenAIModels(ctx context.Context, cfg SlotConfig, hc *http.Client) ([]string, error) {
	p, err := newOpenAI(cfg, hc)
	if err != nil {
		return nil, err
	}
	endpoint := strings.TrimSuffix(p.endpoint, "/chat/completions") + "/models"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, &ConfigError{Err: redactErr(err, p.key)}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", UserAgent)
	if p.key != "" {
		req.Header.Set("Authorization", "Bearer "+p.key)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, transportError(ctx, err, p.key)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, transportError(ctx, err, p.key)
	}
	if resp.StatusCode/100 != 2 {
		return nil, p.statusError(resp.StatusCode, resp.Header, body)
	}
	return parseOpenAIModels(body, p.key)
}

// parseOpenAIModels reads an OpenAI list models reply and tidies the IDs.
func parseOpenAIModels(body []byte, key string) ([]string, error) {
	var list openAIModelList
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, &OutputError{Err: errors.New("the model list is not the expected JSON")}
	}
	if len(list.Data) > maxModelItems {
		list.Data = list.Data[:maxModelItems]
	}
	ids := make([]string, 0, len(list.Data))
	for _, m := range list.Data {
		ids = append(ids, m.ID)
	}
	return tidyModels(ids, key)
}

func listAnthropicModels(ctx context.Context, cfg SlotConfig, hc *http.Client, opts ...option.RequestOption) ([]string, error) {
	p, err := newAnthropic(cfg, hc, opts...)
	if err != nil {
		return nil, err
	}
	// Only active models: a deprecated one is closed to new users.
	pager := p.client.Models.ListAutoPaging(ctx, anthropic.ModelListParams{
		Limit:     anthropic.Int(anthropicModelPage),
		Lifecycle: []string{"active"},
	})
	var ids []string
	for pager.Next() {
		ids = append(ids, pager.Current().ID)
		if len(ids) >= maxModelItems {
			break
		}
	}
	if err := pager.Err(); err != nil {
		return nil, p.mapError(ctx, err)
	}
	return tidyModels(ids, p.key)
}

// tidyModels drops blank, overlong and odd IDs, and anything that looks
// like the key, then sorts, removes duplicates and caps the list. A list
// with nothing left is an error: the screen then asks for a name.
func tidyModels(ids []string, key string) ([]string, error) {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || len(id) > maxModelID || strings.ContainsFunc(id, oddModelRune) {
			continue
		}
		// A server could echo the key back as a "model"; never show it.
		if redactKey(id, key, "") != id {
			continue
		}
		out = append(out, id)
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) > MaxModels {
		out = out[:MaxModels]
	}
	if len(out) == 0 {
		return nil, &OutputError{Err: errors.New("the provider listed no models")}
	}
	return out, nil
}

// oddModelRune is a rune no model ID may hold: a control character, a line
// or paragraph separator, an invisible format character such as a
// right-to-left override (which could make one name look like another on
// screen), or U+FFFD, which marks bytes that weren't UTF-8.
func oddModelRune(r rune) bool {
	return unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp, unicode.Cf) || r == utf8.RuneError
}
