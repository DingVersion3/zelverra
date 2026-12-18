package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// chatReply is a minimal chat completions reply carrying content.
func chatReply(content, finish string) string {
	c, _ := json.Marshal(content)
	return fmt.Sprintf(`{"id":"x","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":%s},"finish_reason":%q}]}`, c, finish)
}

func newTestOpenAI(t *testing.T, baseURL, key string, hc *http.Client) Provider {
	t.Helper()
	p, err := NewProvider(SlotConfig{Adapter: AdapterOpenAI, BaseURL: baseURL, Model: "qwen3:8b", APIKey: key}, hc)
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	return p
}

func TestOpenAIRequestShape(t *testing.T) {
	for _, key := range []string{testKey, ""} {
		t.Run(fmt.Sprintf("key=%t", key != ""), func(t *testing.T) {
			var got map[string]any
			var auth, path, method, ctype string
			srv, hc := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				auth, path, method, ctype = r.Header.Get("Authorization"), r.URL.Path, r.Method, r.Header.Get("Content-Type")
				body, _ := io.ReadAll(r.Body)
				if err := json.Unmarshal(body, &got); err != nil {
					t.Errorf("request body: %v", err)
				}
				io.WriteString(w, chatReply(`{"title":"Pretend engineer"}`, "stop"))
			}))
			out, err := newTestOpenAI(t, srv.URL+"/v1/", key, hc).Complete(context.Background(), testRequest())
			if err != nil {
				t.Fatalf("Complete: %v", err)
			}
			if string(out) != `{"title":"Pretend engineer"}` {
				t.Errorf("reply = %s", out)
			}
			if method != http.MethodPost || path != "/v1/chat/completions" || ctype != "application/json" {
				t.Errorf("sent %s %s (%s)", method, path, ctype)
			}
			wantAuth := ""
			if key != "" {
				wantAuth = "Bearer " + key
			}
			if auth != wantAuth {
				t.Errorf("Authorization = %q, want %q", auth, wantAuth)
			}
			if got["model"] != "qwen3:8b" || got["max_tokens"] != float64(2000) || got["temperature"] != float64(0) {
				t.Errorf("model/max_tokens/temperature = %v/%v/%v", got["model"], got["max_tokens"], got["temperature"])
			}
			msgs, _ := got["messages"].([]any)
			if len(msgs) != 2 {
				t.Fatalf("messages = %v", got["messages"])
			}
			m0, m1 := msgs[0].(map[string]any), msgs[1].(map[string]any)
			if m0["role"] != "system" || m0["content"] != testRequest().System || m1["role"] != "user" || m1["content"] != testRequest().Prompt {
				t.Errorf("messages = %v", msgs)
			}
			rf, _ := got["response_format"].(map[string]any)
			js, _ := rf["json_schema"].(map[string]any)
			if rf["type"] != "json_schema" || js["name"] != "posting_facts" || js["strict"] != false {
				t.Errorf("response_format = %v", rf)
			}
			schema, _ := json.Marshal(js["schema"])
			var want any
			_ = json.Unmarshal([]byte(testSchemaJS), &want)
			wantJS, _ := json.Marshal(want)
			if string(schema) != string(wantJS) {
				t.Errorf("schema sent = %s, want %s", schema, wantJS)
			}
		})
	}
}

// TestOpenAIFormatFallback: a server that rejects json_schema gets
// json_object, and one that rejects that too gets no response_format.
func TestOpenAIFormatFallback(t *testing.T) {
	for _, tc := range []struct {
		name     string
		accepts  string // the response_format type the server takes; "" = none
		wantSeen []string
	}{
		{"schema", "json_schema", []string{"json_schema"}},
		{"object", "json_object", []string{"json_schema", "json_object"}},
		{"none", "", []string{"json_schema", "json_object", ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var seen []string
			srv, hc := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					ResponseFormat *struct {
						Type string `json:"type"`
					} `json:"response_format"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				typ := ""
				if body.ResponseFormat != nil {
					typ = body.ResponseFormat.Type
				}
				seen = append(seen, typ)
				if typ != tc.accepts {
					w.WriteHeader(http.StatusBadRequest)
					fmt.Fprintf(w, `{"error":{"message":"response_format type %s is not supported"}}`, typ)
					return
				}
				io.WriteString(w, chatReply(`{"title":"x"}`, "stop"))
			}))
			if _, err := newTestOpenAI(t, srv.URL, "", hc).Complete(context.Background(), testRequest()); err != nil {
				t.Fatalf("Complete: %v", err)
			}
			if strings.Join(seen, ",") != strings.Join(tc.wantSeen, ",") {
				t.Errorf("formats tried = %q, want %q", seen, tc.wantSeen)
			}
		})
	}
}

// TestOpenAIParameterFallback: reasoning models that reject max_tokens or a
// non-default temperature get the request adjusted once each.
func TestOpenAIParameterFallback(t *testing.T) {
	var calls int
	srv, hc := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, ok := body["max_tokens"]; ok {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":{"message":"Unsupported parameter: 'max_tokens'. Use 'max_completion_tokens' instead."}}`)
			return
		}
		if _, ok := body["temperature"]; ok {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":{"message":"Unsupported value: 'temperature' does not support 0 with this model."}}`)
			return
		}
		if body["max_completion_tokens"] != float64(2000) {
			t.Errorf("max_completion_tokens = %v", body["max_completion_tokens"])
		}
		io.WriteString(w, chatReply(`{"title":"x"}`, "stop"))
	}))
	if _, err := newTestOpenAI(t, srv.URL, testKey, hc).Complete(context.Background(), testRequest()); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if calls != 3 {
		t.Errorf("calls = %d, want 3", calls)
	}
}

func TestCleanReply(t *testing.T) {
	ok := map[string]string{
		`{"a":1}`:          `{"a":1}`,
		"  \n{\"a\":1}\n ": `{"a":1}`,
		"<think>\nthe user wants {json}\n</think>\n\n{\"a\":1}":   `{"a":1}`,
		"<THINK>x</THINK><think>y</think>{\"a\":1}":               `{"a":1}`,
		"reasoning with no opening tag</think>{\"a\":1}":          `{"a":1}`,
		"```json\n{\"a\":1}\n```":                                 `{"a":1}`,
		"```\n{\"a\":1}\n```\n":                                   `{"a":1}`,
		"<think>hmm</think>\n```json\n{\"a\":{\"b\":[1,2]}}\n```": `{"a":{"b":[1,2]}}`,
	}
	for in, want := range ok {
		got, err := cleanReply(in)
		if err != nil || string(got) != want {
			t.Errorf("cleanReply(%q) = %s, %v; want %s", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", "   ", "<think>only thinking</think>", "Here it is: {\"a\":1}", "[1,2]", `"text"`,
		`{"a":1} {"b":2}`, `{"a":1`, "<think>cut off before the answer", "```json\n{\"a\":1}\n``` and more",
	} {
		if got, err := cleanReply(in); err == nil {
			t.Errorf("cleanReply(%q) = %s, want an error", in, got)
		}
	}
}

func TestOpenAIReplies(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       string // JSON, or an error kind
	}{
		{"think and fence", chatReply("<think>Let me see.</think>\n```json\n{\"title\":\"x\"}\n```", "stop"), `{"title":"x"}`},
		{"content parts", `{"choices":[{"message":{"content":[{"type":"text","text":"{\"title\":"},{"type":"text","text":"\"x\"}"}]},"finish_reason":"stop"}]}`, `{"title":"x"}`},
		{"length", chatReply(`{"title":"x`, "length"), "output"},
		{"length with valid json", chatReply(`{"title":"x"}`, "length"), "output"},
		{"content filter", chatReply("", "content_filter"), "output"},
		{"refusal", `{"choices":[{"message":{"content":null,"refusal":"I can't help with that."},"finish_reason":"stop"}]}`, "output"},
		{"prose", chatReply("Sure! The title is x.", "stop"), "output"},
		{"no choices", `{"choices":[]}`, "output"},
		{"not json", `<html>hello</html>`, "output"},
		{"error inside 200", `{"error":{"message":"Upstream provider returned 502","code":502}}`, "unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, hc := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.WriteString(w, tc.body)
			}))
			out, err := newTestOpenAI(t, srv.URL, "", hc).Complete(context.Background(), testRequest())
			if strings.HasPrefix(tc.want, "{") {
				if err != nil || string(out) != tc.want {
					t.Errorf("got %s, %v; want %s", out, err, tc.want)
				}
				return
			}
			if kindOf(err) != tc.want {
				t.Errorf("error = %v (%s), want %s", err, kindOf(err), tc.want)
			}
		})
	}
}

func TestOpenAIErrorMapping(t *testing.T) {
	date := time.Now().Add(90 * time.Second).UTC().Format(http.TimeFormat)
	for _, tc := range []struct {
		name    string
		status  int
		headers map[string]string
		body    string
		kind    string
		retry   time.Duration // checked for limit errors; -1 means about 90s
	}{
		{"401", 401, nil, `{"error":{"message":"Incorrect API key provided"}}`, "auth", 0},
		{"403", 403, nil, `{"error":"forbidden"}`, "auth", 0},
		{"429 seconds", 429, map[string]string{"Retry-After": "7"}, `{"error":{"message":"Rate limit reached"}}`, "limit", 7 * time.Second},
		{"429 date", 429, map[string]string{"Retry-After": date}, `{"error":{"message":"Rate limit reached"}}`, "limit", -1},
		{"429 openai reset headers", 429, map[string]string{"x-ratelimit-reset-requests": "1s", "x-ratelimit-reset-tokens": "6m0s"}, `{"error":{"message":"Rate limit reached for requests"}}`, "limit", 6 * time.Minute},
		{"429 no hint", 429, nil, `{"error":{"message":"slow down"}}`, "limit", 0},
		{"429 quota used up", 429, map[string]string{"x-ratelimit-reset-requests": "1s"}, `{"error":{"message":"You exceeded your current quota.","type":"insufficient_quota","code":"insufficient_quota"}}`, "limit", 24 * time.Hour},
		{"429 credits", 429, nil, `{"error":{"message":"Insufficient credits. Add more using https://example.com/credits"}}`, "limit", 24 * time.Hour},
		{"429 gemini per-minute quota", 429, nil, `{"error":{"message":"Quota exceeded for metric requests per minute. Please retry in 41.2s."}}`, "limit", 41 * time.Second},
		{"402", 402, nil, `{"error":{"message":"Insufficient Balance"}}`, "limit", 24 * time.Hour},
		{"404", 404, nil, `{"error":{"message":"model 'qwen9' not found"}}`, "config", 0},
		{"400", 400, nil, `{"error":{"message":"prompt is too long"}}`, "rejected", 0},
		{"422", 422, nil, `{"detail":"field required"}`, "rejected", 0},
		{"500", 500, nil, `internal error`, "unavailable", 0},
		{"502", 502, nil, `<html>bad gateway</html>`, "unavailable", 0},
		{"503", 503, nil, ``, "unavailable", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, hc := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				for k, v := range tc.headers {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			}))
			_, err := newTestOpenAI(t, srv.URL, testKey, hc).Complete(context.Background(), testRequest())
			if kindOf(err) != tc.kind {
				t.Fatalf("error = %v (%s), want %s", err, kindOf(err), tc.kind)
			}
			if !strings.Contains(err.Error(), fmt.Sprintf("HTTP %d", tc.status)) {
				t.Errorf("error %q does not name the status", err)
			}
			if tc.kind != "limit" {
				return
			}
			got := retryAfter(err)
			if tc.retry == -1 {
				if got < 80*time.Second || got > 91*time.Second {
					t.Errorf("RetryAfter = %v, want about 90s", got)
				}
			} else if got != tc.retry {
				t.Errorf("RetryAfter = %v, want %v", got, tc.retry)
			}
		})
	}
}

// TestOpenAIBadRequestTriesEachFormat: a 400 that no format change fixes is
// a RejectedError after one try per format.
func TestOpenAIBadRequestTriesEachFormat(t *testing.T) {
	var calls int
	srv, hc := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":{"message":"bad request"}}`)
	}))
	_, err := newTestOpenAI(t, srv.URL, "", hc).Complete(context.Background(), testRequest())
	if kindOf(err) != "rejected" || calls != 3 {
		t.Errorf("error = %v (%s) after %d calls; want rejected after 3", err, kindOf(err), calls)
	}
}

func TestOpenAITransportErrors(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		release := make(chan struct{})
		srv, hc := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-release
		}))
		defer close(release)
		p := newTestOpenAI(t, srv.URL, "", hc).(*openAI)
		p.timeout = 200 * time.Millisecond
		_, err := p.Complete(context.Background(), testRequest())
		if kindOf(err) != "unavailable" || !strings.Contains(err.Error(), "no answer within") {
			t.Errorf("error = %v (%s), want unavailable: no answer within", err, kindOf(err))
		}
	})
	t.Run("connection refused", func(t *testing.T) {
		srv, hc := tlsServer(t, http.NotFoundHandler())
		url := srv.URL
		srv.Close()
		_, err := newTestOpenAI(t, url, "", hc).Complete(context.Background(), testRequest())
		if kindOf(err) != "unavailable" {
			t.Errorf("error = %v (%s), want unavailable", err, kindOf(err))
		}
	})
	t.Run("caller cancelled", func(t *testing.T) {
		// The server never answers while the test runs. Waiting on its own
		// request context was flaky: on a slow runner that context could end
		// early, and the empty reply then beat the caller's cancel.
		done := make(chan struct{})
		srv, hc := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			<-done
		}))
		t.Cleanup(func() { close(done) }) // runs before the server closes
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(50*time.Millisecond, cancel)
		_, err := newTestOpenAI(t, srv.URL, "", hc).Complete(ctx, testRequest())
		if !errors.Is(err, context.Canceled) || kindOf(err) != "other" {
			t.Errorf("error = %v (%s), want a plain cancellation", err, kindOf(err))
		}
	})
}

func TestReplySizeCap(t *testing.T) {
	big := `{"title":"` + strings.Repeat("a", maxReplyBytes) + `"}`
	srv, hc := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, chatReply(big, "stop"))
	}))
	_, err := newTestOpenAI(t, srv.URL, "", hc).Complete(context.Background(), testRequest())
	if kindOf(err) != "output" || !errors.Is(err, errReplyTooLarge) {
		t.Errorf("error = %v (%s), want the size cap", err, kindOf(err))
	}

	// Just under the cap is read in full.
	body := strings.Repeat(" ", maxReplyBytes-len(chatReply(`{"title":"x"}`, "stop"))) + chatReply(`{"title":"x"}`, "stop")
	srv2, hc2 := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, body)
	}))
	if _, err := newTestOpenAI(t, srv2.URL, "", hc2).Complete(context.Background(), testRequest()); err != nil {
		t.Errorf("a reply of exactly the cap: %v", err)
	}
}

// TestKeyRedaction: a key the provider echoes back never reaches an error.
func TestKeyRedaction(t *testing.T) {
	for _, status := range []int{400, 401, 404, 429, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			srv, hc := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
				fmt.Fprintf(w, `{"error":{"message":"Incorrect API key provided: %s. You sent %s"}}`, testLongKey, r.Header.Get("Authorization"))
			}))
			_, err := newTestOpenAI(t, srv.URL, testLongKey, hc).Complete(context.Background(), testRequest())
			if err == nil {
				t.Fatal("no error")
			}
			if strings.Contains(err.Error(), testLongKey) || strings.Contains(err.Error(), "aaaaaaaa") {
				t.Errorf("error leaks the key: %q", err)
			}
			if !strings.Contains(err.Error(), "[redacted]") {
				t.Errorf("error %q does not show the redaction", err)
			}
		})
	}
}

func TestQuote(t *testing.T) {
	long := strings.Repeat("é", 400) // 800 bytes
	got := quote(long, "")
	if len(got) > maxQuoteBytes+len("…") || !strings.HasSuffix(got, "…") {
		t.Errorf("quote did not cut to %d bytes: %d", maxQuoteBytes, len(got))
	}
	if strings.ContainsRune(strings.TrimSuffix(got, "…"), '�') {
		t.Error("quote cut a character in half")
	}
	if got := quote("line one\nline\x00two\ttab", ""); got != "line one linetwo tab" {
		t.Errorf("quote = %q", got)
	}
	// A short key is redacted even where no pattern would catch it.
	if got := quote("your key abc123 is wrong", "abc123"); strings.Contains(got, "abc123") {
		t.Errorf("quote = %q", got)
	}
}

func TestPlainHTTPLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, chatReply(`{"title":"x"}`, "stop"))
	}))
	defer srv.Close()
	if _, err := newTestOpenAI(t, srv.URL+"/v1", "", NewHTTPClient()).Complete(context.Background(), testRequest()); err != nil {
		t.Errorf("plain http to 127.0.0.1: %v", err)
	}
}

func TestNewProviderRejects(t *testing.T) {
	for _, tc := range []struct {
		cfg  SlotConfig
		kind string
	}{
		{SlotConfig{Adapter: AdapterOpenAI, BaseURL: "http://192.168.1.20:11434/v1", Model: "m"}, "config"},
		{SlotConfig{Adapter: AdapterOpenAI, BaseURL: "http://api.example.com/v1", Model: "m"}, "config"},
		{SlotConfig{Adapter: AdapterOpenAI, BaseURL: "https://api.example.com/v1", Model: " "}, "config"},
		{SlotConfig{Adapter: AdapterAnthropic, Model: "claude-x"}, "auth"},
		{SlotConfig{Adapter: "gemini", Model: "m"}, "config"},
	} {
		if _, err := NewProvider(tc.cfg, nil); kindOf(err) != tc.kind {
			t.Errorf("NewProvider(%+v) = %v (%s), want %s", tc.cfg, err, kindOf(err), tc.kind)
		}
	}
}

// TestRedirects: at most 3 redirects, same host only, never down to http.
func TestRedirects(t *testing.T) {
	var mu sync.Mutex
	hits := map[string]int{}
	var srvURL string
	srv, hc := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.URL.Path]++
		mu.Unlock()
		switch r.URL.Path {
		case "/same/chat/completions":
			http.Redirect(w, r, "/v1/chat/completions", http.StatusPermanentRedirect)
		case "/other/chat/completions":
			// Same server, different host name: still another site.
			http.Redirect(w, r, strings.Replace(srvURL, "127.0.0.1", "localhost", 1)+"/v1/chat/completions", http.StatusTemporaryRedirect)
		case "/down/chat/completions":
			http.Redirect(w, r, strings.Replace(srvURL, "https://", "http://", 1)+"/v1/chat/completions", http.StatusTemporaryRedirect)
		case "/loop/chat/completions":
			http.Redirect(w, r, "/loop/chat/completions", http.StatusTemporaryRedirect)
		case "/v1/chat/completions":
			io.WriteString(w, chatReply(`{"title":"x"}`, "stop"))
		}
	}))
	srvURL = srv.URL

	if _, err := newTestOpenAI(t, srv.URL+"/same", testKey, hc).Complete(context.Background(), testRequest()); err != nil {
		t.Errorf("same-host redirect: %v", err)
	}
	for _, tc := range []struct{ path, want string }{
		{"/other", "different site"},
		{"/down", "from https to http"},
		{"/loop", "too many redirects"},
	} {
		_, err := newTestOpenAI(t, srv.URL+tc.path, testKey, hc).Complete(context.Background(), testRequest())
		if kindOf(err) != "unavailable" || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %v, want %q", tc.path, err, tc.want)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if hits["/loop/chat/completions"] != maxRedirects+1 {
		t.Errorf("loop followed %d times, want %d", hits["/loop/chat/completions"], maxRedirects+1)
	}
	if hits["/v1/chat/completions"] != 1 {
		t.Errorf("refused redirects still reached the target: %d hits", hits["/v1/chat/completions"])
	}
}

// TestRequestTimeCheck: the client itself refuses plain http to another
// computer, even when the address never went through CheckBaseURL.
func TestRequestTimeCheck(t *testing.T) {
	hc := NewHTTPClient()
	for _, u := range []string{"http://example.com/v1/chat/completions", "http://192.168.1.20:11434/v1", "ftp://localhost/x"} {
		resp, err := hc.Get(u)
		if err == nil {
			resp.Body.Close()
			t.Errorf("GET %s was sent", u)
		} else if !strings.Contains(err.Error(), "refused") {
			t.Errorf("GET %s: %v", u, err)
		}
	}
	if err := checkRequestURL(mustURL(t, "http://[::1]:8080/v1")); err != nil {
		t.Errorf("http to ::1: %v", err)
	}
}

// TestOpenAILocalSlots: a server on this computer or network gets the long
// time limit and is asked not to think; a cloud server gets neither.
func TestOpenAILocalSlots(t *testing.T) {
	for _, tc := range []struct {
		url     string
		local   bool
		timeout time.Duration
	}{
		{"http://localhost:11434/v1", true, localTimeout},
		{"https://192.168.1.20:8080/v1", true, localTimeout},
		{"https://api.example.com/v1", false, cloudTimeout},
	} {
		p, err := newOpenAI(SlotConfig{Adapter: AdapterOpenAI, BaseURL: tc.url, Model: "m"}, NewHTTPClient())
		if err != nil {
			t.Fatalf("%s: %v", tc.url, err)
		}
		if p.local != tc.local || p.timeout != tc.timeout {
			t.Errorf("%s: local %v timeout %v, want %v %v", tc.url, p.local, p.timeout, tc.local, tc.timeout)
		}
		req, err := p.request(testRequest(), openAIAttempt{})
		if err != nil {
			t.Fatal(err)
		}
		if want := map[bool]string{true: "none", false: ""}[tc.local]; req.ReasoningEffort != want {
			t.Errorf("%s: reasoning_effort = %q, want %q", tc.url, req.ReasoningEffort, want)
		}
	}
}

// TestOpenAIReasoningFallback: a local server that rejects reasoning_effort
// gets the request again without it.
func TestOpenAIReasoningFallback(t *testing.T) {
	var calls int
	srv, hc := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, ok := body["reasoning_effort"]; ok {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"error":{"message":"Unrecognized request argument supplied: reasoning_effort"}}`)
			return
		}
		io.WriteString(w, chatReply(`{"title":"x"}`, "stop"))
	}))
	if _, err := newTestOpenAI(t, srv.URL, "", hc).Complete(context.Background(), testRequest()); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if calls != 2 {
		t.Errorf("calls = %d, want 2", calls)
	}
}

func TestPlainDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{time.Minute: "1 minute", 10 * time.Minute: "10 minutes", 120 * time.Second: "2 minutes", 90 * time.Second: "90 seconds"} {
		if got := plainDuration(d); got != want {
			t.Errorf("plainDuration(%v) = %q, want %q", d, got, want)
		}
	}
}
