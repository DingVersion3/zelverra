package services

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strings"
	"time"

	"github.com/DingVersion3/zelverra/internal/ai"
	"github.com/DingVersion3/zelverra/internal/secrets"
)

// Phase 8 contract: named AI providers. Add provider offers a list of
// well-known providers; picking one fills in the adapter and address and
// links to the provider's key page. Once a key is entered,
// ListProviderModels asks the provider which models it has, so the app
// never ships a model name that goes stale.

// ProviderPreset is one provider in Add provider's picker.
type ProviderPreset struct {
	// ID is stable: "openai", "anthropic", "xai", "gemini", "mistral",
	// "deepseek", "meta", "openrouter", "groq", "ollama", "custom". An ID
	// stays when a provider renames: "meta" is now Meta's Muse models.
	ID string `json:"id"`
	// Name is what the picker shows, e.g. "ChatGPT (OpenAI)".
	Name    string      `json:"name"`
	Adapter SlotAdapter `json:"adapter"`
	// BaseURL is filled into the slot; empty for Anthropic (the adapter
	// knows its address) and for "custom", where the user types one.
	BaseURL string `json:"baseUrl"`
	// KeyURL is the provider's page for making an API key; open it in the
	// system browser. Empty when no key is needed (Ollama) or for custom.
	KeyURL string `json:"keyUrl"`
	// NeedsKey: the provider needs an API key.
	NeedsKey bool `json:"needsKey"`
	// FreeTier: the provider offers some use without paying. The screen
	// says so; limits change, so it names none.
	FreeTier bool `json:"freeTier"`
	// Local: runs on this computer (Ollama).
	Local bool `json:"local"`
}

// ModelListInput asks a provider for its models. For a slot being edited,
// SlotID lets an empty APIKey use the saved key.
type ModelListInput struct {
	Adapter SlotAdapter `json:"adapter"`
	BaseURL string      `json:"baseUrl"`
	APIKey  string      `json:"apiKey"`
	SlotID  int64       `json:"slotId"`
}

// ErrModelList is returned when the provider's model list can't be read;
// the screen then lets the user type a model name.
var ErrModelList = errors.New("Couldn't get the model list from this provider. Check the key, or type the model name.")

// providerPresets is the picker's list, in the order shown. Addresses, key
// pages and free tiers were checked against each provider's own
// documentation in December 2026:
//   - OpenAI: https://developers.openai.com/api/reference/resources/models/methods/list
//   - Anthropic: https://platform.claude.com/docs/en/api/models/list
//   - Gemini: https://ai.google.dev/gemini-api/docs/openai (free tier:
//     https://ai.google.dev/gemini-api/docs/pricing)
//   - xAI: https://docs.x.ai/developers/api-reference (now docs.grok.com;
//     inference moved to api.grok.com; no free tier: "load it with credits")
//   - Mistral: https://docs.mistral.ai/api/endpoint/models (no free API use:
//     https://docs.mistral.ai/deployment/ai-studio/tier)
//   - DeepSeek: https://api-docs.deepseek.com/ and /api/list-models
//   - Meta: https://dev.meta.ai/docs/quickstart (the Llama API at
//     api.llama.com was retired in July 2026 for the Meta Model API)
//   - Groq: https://console.groq.com/docs/openai, /docs/models (free plan:
//     /docs/rate-limits)
//   - OpenRouter: https://openrouter.ai/docs/api-reference/list-available-models
//     (":free" models: /docs/api-reference/limits)
//   - Ollama: https://docs.ollama.com/api/openai-compatibility
var providerPresets = []ProviderPreset{
	{ID: "openai", Name: "ChatGPT (OpenAI)", Adapter: SlotAdapterOpenAI, BaseURL: "https://api.openai.com/v1",
		KeyURL: "https://platform.openai.com/api-keys", NeedsKey: true},
	{ID: "anthropic", Name: "Claude (Anthropic)", Adapter: SlotAdapterAnthropic,
		KeyURL: "https://platform.claude.com/keys/api-keys", NeedsKey: true},
	{ID: "gemini", Name: "Gemini (Google)", Adapter: SlotAdapterOpenAI, BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai",
		KeyURL: "https://aistudio.google.com/apikey", NeedsKey: true, FreeTier: true},
	{ID: "xai", Name: "Grok (xAI)", Adapter: SlotAdapterOpenAI, BaseURL: "https://api.grok.com/v1",
		KeyURL: "https://console.x.ai/team/default/api-keys", NeedsKey: true},
	{ID: "mistral", Name: "Mistral", Adapter: SlotAdapterOpenAI, BaseURL: "https://api.mistral.ai/v1",
		KeyURL: "https://console.mistral.ai/api-keys", NeedsKey: true},
	{ID: "deepseek", Name: "DeepSeek", Adapter: SlotAdapterOpenAI, BaseURL: "https://api.deepseek.com",
		KeyURL: "https://platform.deepseek.com/api_keys", NeedsKey: true},
	{ID: "meta", Name: "Muse (Meta)", Adapter: SlotAdapterOpenAI, BaseURL: "https://api.meta.ai/v1",
		KeyURL: "https://dev.meta.ai/", NeedsKey: true},
	{ID: "groq", Name: "Groq", Adapter: SlotAdapterOpenAI, BaseURL: "https://api.groq.com/openai/v1",
		KeyURL: "https://console.groq.com/keys", NeedsKey: true, FreeTier: true},
	{ID: "openrouter", Name: "OpenRouter", Adapter: SlotAdapterOpenAI, BaseURL: "https://openrouter.ai/api/v1",
		KeyURL: "https://openrouter.ai/keys", NeedsKey: true, FreeTier: true},
	{ID: "ollama", Name: "Ollama (on this computer)", Adapter: SlotAdapterOpenAI, BaseURL: "http://127.0.0.1:11434/v1",
		Local: true},
	{ID: "custom", Name: "Other (OpenAI-compatible)", Adapter: SlotAdapterOpenAI, NeedsKey: false},
}

// presetAliases are other hosts a preset's provider still answers on, so
// a slot saved with one keeps its provider's name.
var presetAliases = map[string]string{
	"api.x.ai": "xai", // xAI's address before api.grok.com
}

// ListProviderPresets returns the providers for Add provider, "custom" last.
func (s *RouterService) ListProviderPresets() []ProviderPreset {
	return append([]ProviderPreset(nil), providerPresets...)
}

// modelListTimeout bounds one ListProviderModels call, paging included.
const modelListTimeout = 15 * time.Second

// ListProviderModels asks the provider for the models it offers, sorted by
// name, at most ai.MaxModels. It follows the same address rules as a slot
// (https, or http to localhost only) and never sends the key anywhere else.
//
// With SlotID set and APIKey empty, the slot's saved key is used, but only
// when the input points where the slot does (the same adapter, and for an
// OpenAI-compatible slot the same scheme, host and port), the rule
// UpdateSlot uses for keeping a key. Anything else is refused, so a saved
// key is never sent to a new address. A slot with no saved key (a local
// server) is asked without one.
func (s *RouterService) ListProviderModels(ctx context.Context, in ModelListInput) ([]string, error) {
	cfg, err := s.modelListConfig(ctx, in)
	if err != nil {
		log.Printf("providers: model list: %v", err)
		return nil, ErrModelList
	}
	ctx, cancel := context.WithTimeout(ctx, s.listTimeout)
	defer cancel()
	models, err := ai.ListModels(ctx, cfg, s.hc, s.anthropicOpts...)
	if err != nil {
		// ai.ListModels keeps the key out of its errors.
		log.Printf("providers: model list from %s: %v", providerHost(cfg), err)
		return nil, ErrModelList
	}
	return models, nil
}

// modelListConfig checks the input and picks the key to send.
func (s *RouterService) modelListConfig(ctx context.Context, in ModelListInput) (ai.SlotConfig, error) {
	cfg := ai.SlotConfig{Adapter: ai.Adapter(in.Adapter), APIKey: strings.TrimSpace(in.APIKey)}
	if len(cfg.APIKey) > 4096 {
		return ai.SlotConfig{}, errors.New("the API key is too long")
	}
	switch in.Adapter {
	case SlotAdapterOpenAI:
		base, err := ai.CheckBaseURL(in.BaseURL)
		if err != nil {
			return ai.SlotConfig{}, err
		}
		cfg.BaseURL = base
	case SlotAdapterAnthropic:
	default:
		return ai.SlotConfig{}, fmt.Errorf("unknown adapter %q", in.Adapter)
	}
	if cfg.APIKey != "" || in.SlotID == 0 {
		return cfg, nil
	}

	// Read the saved key under the same lock as slot edits, so it is
	// the key that belongs with the slot's current address.
	s.writes.RLock()
	defer s.writes.RUnlock()
	row, err := s.row(ctx, in.SlotID)
	if err != nil {
		return ai.SlotConfig{}, err
	}
	key, err := s.secrets.Get(ctx, ai.SlotKeyName(in.SlotID))
	if errors.Is(err, secrets.ErrNotFound) {
		// No saved key (a local server): ask without one.
		return cfg, nil
	}
	if err != nil {
		return ai.SlotConfig{}, fmt.Errorf("read slot %d's key: %w", in.SlotID, err)
	}
	if SlotAdapter(row.Adapter) != in.Adapter ||
		(in.Adapter == SlotAdapterOpenAI && ai.Origin(row.BaseUrl) != ai.Origin(cfg.BaseURL)) {
		return ai.SlotConfig{}, fmt.Errorf("slot %d's saved key is for another address; refused", in.SlotID)
	}
	cfg.APIKey = strings.TrimSpace(key)
	return cfg, nil
}

// providerHost names where a model list request went, for the log.
func providerHost(cfg ai.SlotConfig) string {
	if cfg.Adapter == ai.AdapterAnthropic {
		return "Anthropic"
	}
	if u, err := url.Parse(cfg.BaseURL); err == nil {
		return u.Host
	}
	return "the provider"
}

// providerName is the preset name for a slot's address, or "" when it
// matches none (a custom address).
func providerName(adapter SlotAdapter, baseURL string) string {
	if adapter == SlotAdapterAnthropic {
		return "Claude (Anthropic)"
	}
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" {
		return ""
	}
	alias := presetAliases[strings.ToLower(u.Host)]
	for _, p := range providerPresets {
		if p.BaseURL == "" || p.Adapter != adapter {
			continue
		}
		if p.ID == alias {
			return p.Name
		}
		pu, err := url.Parse(p.BaseURL)
		if err == nil && strings.EqualFold(pu.Host, u.Host) {
			return p.Name
		}
	}
	return ""
}
