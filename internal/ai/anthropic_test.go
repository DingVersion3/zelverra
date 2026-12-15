package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

func newTestAnthropic(t *testing.T, baseURL, key string, hc *http.Client) Provider {
	t.Helper()
	p, err := newAnthropic(SlotConfig{Adapter: AdapterAnthropic, Model: "claude-test-1", APIKey: key}, hc, option.WithBaseURL(baseURL))
	if err != nil {
		t.Fatalf("newAnthropic: %v", err)
	}
	return p
}

// anthropicMessage is a Messages API reply with a thinking block and then
// a text block.
func anthropicMessage(text, stop string) string {
	t, _ := json.Marshal(text)
	return fmt.Sprintf(`{"id":"msg_test","type":"message","role":"assistant","model":"claude-test-1",
"content":[{"type":"thinking","thinking":"","signature":"sig"},{"type":"text","text":%s}],
"stop_reason":%q,"stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":5}}`, t, stop)
}

func anthropicError(typ, msg string) string {
	return fmt.Sprintf(`{"type":"error","error":{"type":%q,"message":%q},"request_id":"req_test"}`, typ, msg)
}

func TestAnthropicRequestShape(t *testing.T) {
	t.Setenv("ANTHROPIC_CUSTOM_HEADERS", "X-Leak: yes")
	t.Setenv("ANTHROPIC_BASE_URL", "https://wrong.example.invalid")
	for _, tc := range []struct {
		name      string
		maxTokens int
		want      float64
	}{
		{"default cap", 2000, 16000},
		{"larger request", 32000, 32000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got map[string]any
			var path, auth, leak string
			srv, hc := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path, leak = r.URL.Path, r.Header.Get("X-Leak")
				auth = r.Header.Get("X-Api-Key") + r.Header.Get("Authorization")
				body, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(body, &got)
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, anthropicMessage(`{"title":"Pretend engineer"}`, "end_turn"))
			}))
			req := testRequest()
			req.MaxTokens = tc.maxTokens
			out, err := newTestAnthropic(t, srv.URL, testKey, hc).Complete(context.Background(), req)
			if err != nil {
				t.Fatalf("Complete: %v", err)
			}
			if string(out) != `{"title":"Pretend engineer"}` {
				t.Errorf("reply = %s", out)
			}
			if path != "/v1/messages" || !strings.Contains(auth, testKey) || leak != "" {
				t.Errorf("path %q, auth %q, leaked header %q", path, auth, leak)
			}
			if got["model"] != "claude-test-1" || got["max_tokens"] != tc.want {
				t.Errorf("model/max_tokens = %v/%v", got["model"], got["max_tokens"])
			}
			for _, banned := range []string{"thinking", "temperature", "tool_choice", "tools", "top_p", "top_k"} {
				if _, ok := got[banned]; ok {
					t.Errorf("request sets %q", banned)
				}
			}
			sys, _ := json.Marshal(got["system"])
			if !strings.Contains(string(sys), testRequest().System) {
				t.Errorf("system = %s", sys)
			}
			msgs, _ := json.Marshal(got["messages"])
			if !strings.Contains(string(msgs), `"role":"user"`) || !strings.Contains(string(msgs), "Made-up Corp") {
				t.Errorf("messages = %s", msgs)
			}
			oc, _ := got["output_config"].(map[string]any)
			format, _ := oc["format"].(map[string]any)
			if format["type"] != "json_schema" {
				t.Fatalf("output_config = %v", got["output_config"])
			}
			schema, _ := json.Marshal(format["schema"])
			var want any
			_ = json.Unmarshal([]byte(testSchemaJS), &want)
			wantJS, _ := json.Marshal(want)
			if string(schema) != string(wantJS) {
				t.Errorf("schema sent = %s, want %s", schema, wantJS)
			}
		})
	}
}

func TestAnthropicReplies(t *testing.T) {
	future := time.Now().Add(2 * time.Minute).UTC().Format(http.TimeFormat)
	for _, tc := range []struct {
		name    string
		status  int
		headers map[string]string
		body    string
		want    string // JSON, or an error kind
		retry   time.Duration
	}{
		{"text", 200, nil, anthropicMessage(`{"title":"x"}`, "end_turn"), `{"title":"x"}`, 0},
		{"refusal", 200, nil, anthropicMessage("", "refusal"), "output", 0},
		{"max_tokens", 200, nil, anthropicMessage(`{"title":"x`, "max_tokens"), "output", 0},
		{"not json", 200, nil, anthropicMessage("The title is x.", "end_turn"), "output", 0},
		{"429 retry-after", 429, map[string]string{"retry-after": "30"}, anthropicError("rate_limit_error", "Number of request tokens has exceeded your per-minute rate limit"), "limit", 30 * time.Second},
		{"429 retry-after date", 429, map[string]string{"retry-after": future}, anthropicError("rate_limit_error", "slow down"), "limit", -1},
		{"429 spend limit", 429, nil, `{"type":"error","error":{"type":"rate_limit_error","message":"You have reached your spend limit.","details":{"error_code":"enforced_spend_limit_reached"}},"request_id":"req_test"}`, "limit", 24 * time.Hour},
		{"402 billing", 402, nil, anthropicError("billing_error", "Your credit balance is too low"), "limit", 24 * time.Hour},
		{"529", 529, nil, anthropicError("overloaded_error", "Overloaded"), "unavailable", 0},
		{"500", 500, nil, anthropicError("api_error", "Internal server error"), "unavailable", 0},
		{"401", 401, nil, anthropicError("authentication_error", "invalid x-api-key"), "auth", 0},
		{"403", 403, nil, anthropicError("permission_error", "no access"), "auth", 0},
		{"400", 400, nil, anthropicError("invalid_request_error", "output_config.format.schema: unsupported keyword"), "config", 0},
		{"404", 404, nil, anthropicError("not_found_error", "model: claude-nope"), "config", 0},
		{"413", 413, nil, anthropicError("request_too_large", "too large"), "unavailable", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			srv, hc := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.Header().Set("Content-Type", "application/json")
				for k, v := range tc.headers {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			}))
			out, err := newTestAnthropic(t, srv.URL, testKey, hc).Complete(context.Background(), testRequest())
			if calls != 1 {
				t.Errorf("calls = %d: the SDK must not retry", calls)
			}
			if strings.HasPrefix(tc.want, "{") {
				if err != nil || string(out) != tc.want {
					t.Errorf("got %s, %v; want %s", out, err, tc.want)
				}
				return
			}
			if kindOf(err) != tc.want {
				t.Fatalf("error = %v (%s), want %s", err, kindOf(err), tc.want)
			}
			if tc.want != "limit" {
				return
			}
			got := retryAfter(err)
			if tc.retry == -1 {
				if got < 110*time.Second || got > 121*time.Second {
					t.Errorf("RetryAfter = %v, want about 2m", got)
				}
			} else if got != tc.retry {
				t.Errorf("RetryAfter = %v, want %v", got, tc.retry)
			}
		})
	}
}

func TestAnthropicTransportErrors(t *testing.T) {
	t.Run("connection refused", func(t *testing.T) {
		srv, hc := tlsServer(t, http.NotFoundHandler())
		url := srv.URL
		srv.Close()
		_, err := newTestAnthropic(t, url, testKey, hc).Complete(context.Background(), testRequest())
		if kindOf(err) != "unavailable" {
			t.Errorf("error = %v (%s), want unavailable", err, kindOf(err))
		}
	})
	t.Run("size cap", func(t *testing.T) {
		big := `{"title":"` + strings.Repeat("a", maxReplyBytes) + `"}`
		srv, hc := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, anthropicMessage(big, "end_turn"))
		}))
		_, err := newTestAnthropic(t, srv.URL, testKey, hc).Complete(context.Background(), testRequest())
		if kindOf(err) != "output" {
			t.Errorf("error = %v (%s), want output", err, kindOf(err))
		}
	})
	t.Run("redirect to another host", func(t *testing.T) {
		var srvURL string
		srv, hc := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, strings.Replace(srvURL, "127.0.0.1", "localhost", 1)+r.URL.Path, http.StatusTemporaryRedirect)
		}))
		srvURL = srv.URL
		_, err := newTestAnthropic(t, srv.URL, testKey, hc).Complete(context.Background(), testRequest())
		if kindOf(err) != "unavailable" || !strings.Contains(err.Error(), "different site") {
			t.Errorf("error = %v (%s)", err, kindOf(err))
		}
	})
}

func TestAnthropicKeyRedaction(t *testing.T) {
	for _, status := range []int{400, 401, 429, 529} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			srv, hc := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				io.WriteString(w, anthropicError("error", "bad key "+testLongKey))
			}))
			_, err := newTestAnthropic(t, srv.URL, testLongKey, hc).Complete(context.Background(), testRequest())
			if err == nil || strings.Contains(err.Error(), testLongKey) || strings.Contains(err.Error(), "aaaaaaaa") {
				t.Errorf("error = %v", err)
			}
		})
	}
}
