package services

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/DingVersion3/zelverra/internal/ai"
)

// Phase 8 contracts: alerts, first-run setup and named providers. These pin
// the shapes and rules the frontend builds against; the real services must
// keep passing them.

func TestAlertsContract(t *testing.T) {
	ctx := context.Background()
	var events []AlertsView
	e := newEnv(t)
	s := NewAlertService(e.conn, e.sec, func(name string, data any) {
		if name == EventAlerts {
			events = append(events, data.(AlertsView))
		}
	})
	s.mail = acceptAllMail{}

	v, err := s.GetAlerts(ctx)
	if err != nil || v.Status != AlertStatusNoEmail || v.Email != nil || v.DigestTime != "08:00" {
		t.Fatalf("fresh alerts = %+v, %v", v, err)
	}
	if _, err := s.SetAlertsOn(ctx, true); !errors.Is(err, ErrNoEmail) {
		t.Errorf("turning on with no account = %v, want ErrNoEmail", err)
	}
	if _, err := s.SendTestEmail(ctx); !errors.Is(err, ErrNoEmail) {
		t.Errorf("test with no account = %v, want ErrNoEmail", err)
	}

	presets := s.ListEmailPresets()
	if len(presets) < 2 || presets[len(presets)-1].ID != "other" {
		t.Fatalf("presets = %+v, want other last", presets)
	}
	for _, p := range presets {
		if p.ID != "other" && (p.Host == "" || !strings.HasPrefix(p.HelpURL, "https://")) {
			t.Errorf("preset %s lacks a host or an https help link", p.ID)
		}
		if p.Security != EmailSecurityTLS && p.Security != EmailSecurityStartTLS {
			t.Errorf("preset %s security %q", p.ID, p.Security)
		}
	}

	bad := []struct {
		in   EmailAccountInput
		want error
	}{
		{EmailAccountInput{PresetID: "nope", Username: "pat@example.com", AppPassword: "x"}, ErrEmailPreset},
		{EmailAccountInput{PresetID: "gmail", Username: "pat", AppPassword: "x"}, ErrEmailAddress},
		{EmailAccountInput{PresetID: "gmail", Username: "Pat <pat@example.com>", AppPassword: "x"}, ErrEmailAddress},
		{EmailAccountInput{PresetID: "gmail", Username: "pat@example.com", To: "a@b.c\r\nBcc: x@y.z", AppPassword: "x"}, ErrEmailAddress},
		{EmailAccountInput{PresetID: "gmail", Username: "pat@example.com"}, ErrEmailPassword},
		{EmailAccountInput{PresetID: "other", Host: "", Port: 587, Security: EmailSecurityStartTLS, Username: "pat@example.com", AppPassword: "x"}, ErrEmailServer},
		{EmailAccountInput{PresetID: "other", Host: "mail.example.com", Port: 0, Security: EmailSecurityStartTLS, Username: "pat@example.com", AppPassword: "x"}, ErrEmailServer},
		{EmailAccountInput{PresetID: "other", Host: "mail.example.com", Port: 25, Security: "none", Username: "pat@example.com", AppPassword: "x"}, ErrEmailServer},
	}
	for _, b := range bad {
		if _, err := s.SaveEmail(ctx, b.in); !errors.Is(err, b.want) {
			t.Errorf("SaveEmail(%+v) = %v, want %v", b.in, err, b.want)
		}
	}

	v, err = s.SaveEmail(ctx, EmailAccountInput{PresetID: "gmail", Host: "ignored.example.com", Username: "pat@example.com", AppPassword: "made-up"})
	if err != nil || v.Email == nil || v.Email.Host != "smtp.gmail.com" || v.Email.To != "pat@example.com" ||
		!v.Email.HasPassword || v.Status != AlertStatusOff {
		t.Fatalf("after saving = %+v, %v", v, err)
	}
	// An empty password on a later save keeps the saved one.
	if v, err = s.SaveEmail(ctx, EmailAccountInput{PresetID: "gmail", Username: "pat@example.com", To: "pat.alerts@example.com"}); err != nil ||
		v.Email.To != "pat.alerts@example.com" || !v.Email.HasPassword {
		t.Fatalf("resave without a password = %+v, %v", v, err)
	}
	// Another server needs the password again: the saved one is never sent
	// anywhere else.
	other := EmailAccountInput{PresetID: "other", Host: "Mail.Example.com", Port: 465, Security: EmailSecurityTLS, Username: "pat@example.com"}
	if _, err = s.SaveEmail(ctx, other); !errors.Is(err, ErrEmailPassword) {
		t.Fatalf("other server without a password = %v, want ErrEmailPassword", err)
	}
	other.AppPassword = "made-up-2"
	if v, err = s.SaveEmail(ctx, other); err != nil ||
		v.Email.Host != "mail.example.com" || v.Email.Port != 465 {
		t.Fatalf("other server = %+v, %v", v, err)
	}

	if v, err = s.SendTestEmail(ctx); err != nil || v.LastSentAt == "" {
		t.Errorf("test email = %+v, %v", v, err)
	}
	if v, err = s.SetAlertsOn(ctx, true); err != nil || v.Status != AlertStatusOn {
		t.Errorf("turn on = %+v, %v", v, err)
	}
	for _, bad := range []string{"8:00", "24:00", "07:60", "noon", ""} {
		if _, err := s.SetDigestTime(ctx, bad); !errors.Is(err, ErrDigestTime) {
			t.Errorf("SetDigestTime(%q) = %v", bad, err)
		}
	}
	if v, err = s.SetDigestTime(ctx, "18:30"); err != nil || v.DigestTime != "18:30" {
		t.Errorf("digest time = %+v, %v", v, err)
	}
	if v, err = s.RemoveEmail(ctx); err != nil || v.Status != AlertStatusNoEmail || v.Email != nil {
		t.Errorf("remove = %+v, %v", v, err)
	}
	if len(events) == 0 || events[len(events)-1].Status != AlertStatusNoEmail {
		t.Errorf("events = %d, last %+v", len(events), events)
	}
}

func TestFirstRunContract(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	s := NewFirstRunService(e.conn)
	v, err := s.GetFirstRun(ctx)
	if err != nil || v.Done || v.Step != FirstRunRules || len(v.Steps) != 5 {
		t.Fatalf("fresh = %+v, %v", v, err)
	}
	if !slices.Equal(v.Steps, []FirstRunStep{FirstRunRules, FirstRunSources, FirstRunAI, FirstRunResume, FirstRunAlerts}) {
		t.Errorf("steps = %v", v.Steps)
	}
	if _, err := s.SkipStep(ctx, FirstRunRules); !errors.Is(err, ErrRulesNotSkipped) {
		t.Errorf("skip rules = %v", err)
	}
	if _, err := s.FinishStep(ctx, "bogus"); !errors.Is(err, ErrFirstRunStep) {
		t.Errorf("bogus step = %v", err)
	}
	if _, err := s.FinishStep(ctx, FirstRunRules); !errors.Is(err, ErrFirstRunNotRules) {
		t.Errorf("rules with none saved = %v", err)
	}
	if _, err := NewRulesService(e.conn, e.postings.store).AddRule(ctx, RuleInput{Kind: RuleTitleInclude, Value: "Engineer"}); err != nil {
		t.Fatal(err)
	}
	if v, _ = s.FinishStep(ctx, FirstRunRules); v.Step != FirstRunSources {
		t.Fatalf("after rules = %+v", v)
	}
	if v, _ = s.SkipStep(ctx, FirstRunSources); v.Step != FirstRunAI || !slices.Equal(v.Skipped, []FirstRunStep{FirstRunSources}) {
		t.Fatalf("after skipping sources = %+v", v)
	}
	if v, _ = s.GoBack(ctx, FirstRunSources); v.Step != FirstRunSources || len(v.Skipped) != 0 {
		t.Fatalf("back to sources = %+v", v)
	}
	for _, st := range []FirstRunStep{FirstRunSources, FirstRunAI, FirstRunResume} {
		v, _ = s.FinishStep(ctx, st)
	}
	if v, _ = s.SkipStep(ctx, FirstRunAlerts); !v.Done || v.Step != "" {
		t.Fatalf("after the last step = %+v", v)
	}
}

func TestProviderPresetsContract(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	rs := NewRouterService(e.conn, e.sec, func(string, any) {}, ai.NewRouter(e.conn, e.sec, nil), nil)
	t.Cleanup(func() { _ = rs.ServiceShutdown() })

	ps := rs.ListProviderPresets()
	ids := map[string]bool{}
	for _, p := range ps {
		ids[p.ID] = true
		if p.ID == "custom" || p.Adapter == SlotAdapterAnthropic {
			continue
		}
		if p.Local {
			if !strings.HasPrefix(p.BaseURL, "http://127.0.0.1:") {
				t.Errorf("local preset %s = %q", p.ID, p.BaseURL)
			}
			continue
		}
		if !strings.HasPrefix(p.BaseURL, "https://") || !strings.HasPrefix(p.KeyURL, "https://") || !p.NeedsKey {
			t.Errorf("preset %s: %+v", p.ID, p)
		}
	}
	for _, want := range []string{"openai", "anthropic", "gemini", "xai", "mistral", "deepseek", "meta", "groq", "openrouter", "ollama", "custom"} {
		if !ids[want] {
			t.Errorf("no %s preset", want)
		}
	}
	if ps[len(ps)-1].ID != "custom" {
		t.Errorf("custom is not last")
	}

	if got := providerName(SlotAdapterOpenAI, "https://generativelanguage.googleapis.com/v1beta/openai"); got != "Gemini (Google)" {
		t.Errorf("gemini name = %q", got)
	}
	if got := providerName(SlotAdapterOpenAI, "https://example.com/v1"); got != "" {
		t.Errorf("custom name = %q", got)
	}

	if got := providerName(SlotAdapterOpenAI, "https://API.x.ai/v1"); got != "Grok (xAI)" {
		t.Errorf("xai's old host name = %q", got)
	}

	srv := newModelServer(t, "model-b", "model-a")
	if ms, err := rs.ListProviderModels(ctx, ModelListInput{Adapter: SlotAdapterOpenAI, BaseURL: srv.URL + "/v1", APIKey: "made-up"}); err != nil || len(ms) != 2 || !slices.IsSorted(ms) {
		t.Errorf("models = %v, %v", ms, err)
	}
	if _, err := rs.ListProviderModels(ctx, ModelListInput{Adapter: SlotAdapterOpenAI}); !errors.Is(err, ErrModelList) {
		t.Errorf("no address = %v", err)
	}
}
