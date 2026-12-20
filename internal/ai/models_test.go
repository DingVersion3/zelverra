package ai

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

func TestListModelsOpenAI(t *testing.T) {
	var auth atomic.Value
	srv, hc := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		auth.Store(r.Header.Get("Authorization"))
		// Unsorted, with a duplicate, a blank, an overlong ID, a control
		// character and the key echoed back as a "model".
		fmt.Fprintf(w, `{"object":"list","data":[{"id":"model-b"},{"id":"model-a"},{"id":"model-b"},{"id":"  "},
{"id":%q},{"id":"bad\u0007id"},{"id":%q},{"id":"model-c","owned_by":"x"}]}`, strings.Repeat("m", 201), testLongKey)
	}))
	got, err := ListModels(context.Background(), SlotConfig{Adapter: AdapterOpenAI, BaseURL: srv.URL + "/v1/", APIKey: testLongKey}, hc)
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if want := []string{"model-a", "model-b", "model-c"}; !slices.Equal(got, want) {
		t.Errorf("models = %q, want %q", got, want)
	}
	if a, _ := auth.Load().(string); a != "Bearer "+testLongKey {
		t.Errorf("Authorization = %q", a)
	}
}

// TestListModelsNoKey: a local server (Ollama) is asked without a key.
func TestListModelsNoKey(t *testing.T) {
	var sawAuth atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth.Store(r.Header.Get("Authorization") != "")
		w.Write([]byte(`{"object":"list","data":[{"id":"qwen3:8b"},{"id":"llama3.2:3b"}]}`))
	}))
	t.Cleanup(srv.Close)
	got, err := ListModels(context.Background(), SlotConfig{Adapter: AdapterOpenAI, BaseURL: srv.URL + "/v1"}, NewHTTPClient())
	if err != nil || !slices.Equal(got, []string{"llama3.2:3b", "qwen3:8b"}) {
		t.Fatalf("models = %q, %v", got, err)
	}
	if sawAuth.Load() {
		t.Error("sent an Authorization header with no key")
	}
}

func TestListModelsCap(t *testing.T) {
	srv, hc := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b strings.Builder
		b.WriteString(`{"data":[`)
		for i := range MaxModels + 500 {
			if i > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, `{"id":"m-%05d"}`, i)
		}
		b.WriteString(`]}`)
		w.Write([]byte(b.String()))
	}))
	got, err := ListModels(context.Background(), SlotConfig{Adapter: AdapterOpenAI, BaseURL: srv.URL, APIKey: testKey}, hc)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != MaxModels || !slices.IsSorted(got) || got[0] != "m-00000" {
		t.Errorf("got %d models, first %q", len(got), got[0])
	}
}

func TestListModelsFailures(t *testing.T) {
	big := `{"data":[{"id":"` + strings.Repeat("x", maxReplyBytes) + `"}]}`
	cases := []struct {
		name   string
		status int
		body   string
		kind   string
	}{
		{"bad JSON", 200, `{"data":[{"id":`, "output"},
		{"not a list", 200, `{"data":"nope"}`, "output"},
		{"no models", 200, `{"data":[]}`, "output"},
		{"too large", 200, big, "output"},
		{"key refused", 401, `{"error":{"message":"Incorrect API key provided: ` + testLongKey + `"}}`, "auth"},
		{"not found", 404, `{"error":"no such route"}`, "config"},
		{"server error", 500, `oops ` + testLongKey, "unavailable"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv, hc := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(c.status)
				w.Write([]byte(c.body))
			}))
			_, err := ListModels(context.Background(), SlotConfig{Adapter: AdapterOpenAI, BaseURL: srv.URL + "/v1", APIKey: testLongKey}, hc)
			if kindOf(err) != c.kind {
				t.Errorf("err = %v (%s), want %s", err, kindOf(err), c.kind)
			}
			if err != nil && strings.Contains(err.Error(), "aaaaaaaaaaaa") {
				t.Errorf("error shows the key: %v", err)
			}
		})
	}
}

// TestListModelsRedirect: a redirect to another host is refused, so the
// key never reaches it.
func TestListModelsRedirect(t *testing.T) {
	var other atomic.Int32
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		other.Add(1)
		w.Write([]byte(`{"data":[{"id":"stolen"}]}`))
	}))
	t.Cleanup(elsewhere.Close)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+"/v1/models", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(srv.Close)
	_, err := ListModels(context.Background(), SlotConfig{Adapter: AdapterOpenAI, BaseURL: srv.URL + "/v1", APIKey: testLongKey}, NewHTTPClient())
	if err == nil || !strings.Contains(err.Error(), "different site") {
		t.Fatalf("err = %v, want a refused redirect", err)
	}
	if other.Load() != 0 {
		t.Error("the request followed the redirect to another host")
	}
	if strings.Contains(err.Error(), testLongKey) {
		t.Errorf("error shows the key: %v", err)
	}
}

func TestListModelsAddress(t *testing.T) {
	for _, base := range []string{"", "http://api.example.com/v1", "ftp://example.com", "https://user:pw@example.com"} {
		if _, err := ListModels(context.Background(), SlotConfig{Adapter: AdapterOpenAI, BaseURL: base, APIKey: testKey}, nil); kindOf(err) != "config" {
			t.Errorf("%q: err = %v, want config", base, err)
		}
	}
	if _, err := ListModels(context.Background(), SlotConfig{Adapter: "other"}, nil); kindOf(err) != "config" {
		t.Errorf("unknown adapter: %v", err)
	}
	if _, err := ListModels(context.Background(), SlotConfig{Adapter: AdapterAnthropic}, nil); kindOf(err) != "auth" {
		t.Errorf("anthropic with no key: %v", err)
	}
}

func TestListModelsContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := ListModels(ctx, SlotConfig{Adapter: AdapterOpenAI, BaseURL: srv.URL, APIKey: testLongKey}, NewHTTPClient())
	if err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("err = %v after %s", err, time.Since(start))
	}
}

func TestListModelsAnthropicPaging(t *testing.T) {
	var calls atomic.Int32
	var badReq atomic.Value
	srv, hc := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		q := r.URL.Query()
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer "+testLongKey || q.Get("limit") != "1000" ||
			!strings.Contains(r.URL.RawQuery, "active") {
			badReq.Store(r.URL.String())
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		model := func(id string) string {
			return fmt.Sprintf(`{"type":"model","id":%q,"display_name":%q,"created_at":"2026-01-01T00:00:00Z","lifecycle":"active"}`, id, id)
		}
		switch q.Get("after_id") {
		case "":
			fmt.Fprintf(w, `{"data":[%s,%s],"has_more":true,"first_id":"claude-c","last_id":"claude-a"}`, model("claude-c"), model("claude-a"))
		case "claude-a":
			fmt.Fprintf(w, `{"data":[%s,%s],"has_more":false,"first_id":"claude-b","last_id":"claude-a"}`, model("claude-b"), model("claude-a"))
		default:
			badReq.Store(r.URL.String())
			http.NotFound(w, r)
		}
	}))
	got, err := ListModels(context.Background(), SlotConfig{Adapter: AdapterAnthropic, APIKey: testLongKey}, hc, option.WithBaseURL(srv.URL))
	if err != nil {
		t.Fatalf("ListModels: %v (bad request %v)", err, badReq.Load())
	}
	if want := []string{"claude-a", "claude-b", "claude-c"}; !slices.Equal(got, want) {
		t.Errorf("models = %q, want %q", got, want)
	}
	if calls.Load() != 2 {
		t.Errorf("%d requests, want 2 pages", calls.Load())
	}
}

func TestListModelsAnthropicErrors(t *testing.T) {
	srv, hc := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(anthropicError("authentication_error", "invalid x-api-key "+testLongKey)))
	}))
	_, err := ListModels(context.Background(), SlotConfig{Adapter: AdapterAnthropic, APIKey: testLongKey}, hc, option.WithBaseURL(srv.URL))
	if kindOf(err) != "auth" || strings.Contains(err.Error(), "aaaaaaaaaaaa") {
		t.Errorf("err = %v", err)
	}
}

// TestListModelsAnthropicEndless: a server that pages forever stops at the
// item bound.
func TestListModelsAnthropicEndless(t *testing.T) {
	var n atomic.Int64
	srv, hc := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var b strings.Builder
		b.WriteString(`{"data":[`)
		for i := range 1000 {
			if i > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, `{"type":"model","id":"m-%07d","display_name":"m","created_at":"2026-01-01T00:00:00Z"}`, n.Add(1))
		}
		fmt.Fprintf(&b, `],"has_more":true,"first_id":"x","last_id":"m-%07d"}`, n.Load())
		w.Write([]byte(b.String()))
	}))
	got, err := ListModels(context.Background(), SlotConfig{Adapter: AdapterAnthropic, APIKey: testKey}, hc, option.WithBaseURL(srv.URL))
	if err != nil || len(got) != MaxModels {
		t.Fatalf("got %d models, %v", len(got), err)
	}
	if n.Load() > maxModelItems+1000 {
		t.Errorf("read %d items, want at most about %d", n.Load(), maxModelItems)
	}
}
