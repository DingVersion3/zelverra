package services

import (
	"context"
	"errors"
	"net/url"
	"strings"
)

// Phase 8 contract: named AI providers. Add provider offers a list of
// well-known providers; picking one fills in the adapter and address and
// links to the provider's key page. Once a key is entered,
// ListProviderModels asks the provider which models it has, so the app
// never ships a model name that goes stale.

// ProviderPreset is one provider in Add provider's picker.
type ProviderPreset struct {
	// ID is stable: "openai", "anthropic", "xai", "gemini", "mistral",
	// "deepseek", "meta", "openrouter", "groq", "ollama", "custom".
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

// providerPresets is the picker's list, in the order shown. Addresses and
// key pages are checked against each provider's own documentation.
var providerPresets = []ProviderPreset{
	{ID: "openai", Name: "ChatGPT (OpenAI)", Adapter: SlotAdapterOpenAI, BaseURL: "https://api.openai.com/v1",
		KeyURL: "https://platform.openai.com/api-keys", NeedsKey: true},
	{ID: "anthropic", Name: "Claude (Anthropic)", Adapter: SlotAdapterAnthropic,
		KeyURL: "https://platform.claude.com/keys/api-keys", NeedsKey: true},
	{ID: "gemini", Name: "Gemini (Google)", Adapter: SlotAdapterOpenAI, BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai",
		KeyURL: "https://aistudio.google.com/apikey", NeedsKey: true, FreeTier: true},
	{ID: "xai", Name: "Grok (xAI)", Adapter: SlotAdapterOpenAI, BaseURL: "https://api.x.ai/v1",
		KeyURL: "https://console.x.ai", NeedsKey: true},
	{ID: "mistral", Name: "Mistral", Adapter: SlotAdapterOpenAI, BaseURL: "https://api.mistral.ai/v1",
		KeyURL: "https://console.mistral.ai/api-keys", NeedsKey: true, FreeTier: true},
	{ID: "deepseek", Name: "DeepSeek", Adapter: SlotAdapterOpenAI, BaseURL: "https://api.deepseek.com",
		KeyURL: "https://platform.deepseek.com/api_keys", NeedsKey: true},
	{ID: "meta", Name: "Llama (Meta)", Adapter: SlotAdapterOpenAI, BaseURL: "https://api.llama.com/compat/v1",
		KeyURL: "https://llama.developer.meta.com", NeedsKey: true},
	{ID: "groq", Name: "Groq", Adapter: SlotAdapterOpenAI, BaseURL: "https://api.groq.com/openai/v1",
		KeyURL: "https://console.groq.com/keys", NeedsKey: true, FreeTier: true},
	{ID: "openrouter", Name: "OpenRouter", Adapter: SlotAdapterOpenAI, BaseURL: "https://openrouter.ai/api/v1",
		KeyURL: "https://openrouter.ai/keys", NeedsKey: true, FreeTier: true},
	{ID: "ollama", Name: "Ollama (on this computer)", Adapter: SlotAdapterOpenAI, BaseURL: "http://127.0.0.1:11434/v1",
		Local: true},
	{ID: "custom", Name: "Other (OpenAI-compatible)", Adapter: SlotAdapterOpenAI, NeedsKey: false},
}

// ListProviderPresets returns the providers for Add provider, "custom" last.
func (s *RouterService) ListProviderPresets() []ProviderPreset {
	return append([]ProviderPreset(nil), providerPresets...)
}

// ListProviderModels asks the provider for the models it offers, sorted by
// name. It follows the same address rules as a slot (https, or http to
// localhost only) and never sends the key anywhere else.
func (s *RouterService) ListProviderModels(ctx context.Context, in ModelListInput) ([]string, error) {
	// Contract stub: the real method calls the provider's model list.
	switch {
	case in.Adapter == SlotAdapterAnthropic:
		return []string{"claude-haiku-5-5", "claude-opus-5-5", "claude-sonnet-5-5"}, nil
	case strings.Contains(in.BaseURL, "generativelanguage.googleapis.com"):
		return []string{"gemini-flash-latest", "gemini-pro-latest"}, nil
	case in.Adapter == SlotAdapterOpenAI && in.BaseURL != "":
		return []string{"model-a", "model-b"}, nil
	}
	return nil, ErrModelList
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
	for _, p := range providerPresets {
		if p.BaseURL == "" || p.Adapter != adapter {
			continue
		}
		pu, err := url.Parse(p.BaseURL)
		if err == nil && strings.EqualFold(pu.Host, u.Host) {
			return p.Name
		}
	}
	return ""
}
