package ollama

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeOllama is an Ollama HTTP API with models in memory.
type fakeOllama struct {
	mu     sync.Mutex
	models map[string]bool
	pull   func(w http.ResponseWriter, model string)
	// create replaces the default create; created records each request.
	create  func(w http.ResponseWriter)
	created []createRequest
}

// createRequest is the body of a POST /api/create.
type createRequest struct {
	Model      string         `json:"model"`
	From       string         `json:"from"`
	Parameters map[string]any `json:"parameters"`
	Stream     bool           `json:"stream"`
}

func newFakeOllama(t *testing.T) (*fakeOllama, string) {
	t.Helper()
	f := &fakeOllama{models: map[string]bool{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/version", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"version":"0.40.24"}`)
	})
	mux.HandleFunc("GET /api/tags", func(w http.ResponseWriter, _ *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		type m struct {
			Name  string `json:"name"`
			Model string `json:"model"`
		}
		out := struct {
			Models []m `json:"models"`
		}{Models: []m{}}
		for name := range f.models {
			out.Models = append(out.Models, m{name, name})
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("POST /api/pull", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model  string `json:"model"`
			Stream bool   `json:"stream"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !req.Stream {
			http.Error(w, `{"error":"bad request"}`, http.StatusBadRequest)
			return
		}
		if f.pull != nil {
			f.pull(w, req.Model)
			return
		}
		lines := []string{
			`{"status":"pulling manifest"}`,
			`{"status":"pulling aaa","digest":"sha256:aaa","total":1000}`,
			`{"status":"pulling aaa","digest":"sha256:aaa","total":1000,"completed":400}`,
			`{"status":"pulling bbb","digest":"sha256:bbb","total":24,"completed":24}`,
			`{"status":"pulling aaa","digest":"sha256:aaa","total":1000,"completed":1000}`,
			`{"status":"verifying sha256 digest"}`,
			`{"status":"writing manifest"}`,
			`{"status":"success"}`,
		}
		// Real Ollama writes the manifest before it reports success, so the
		// model is listed by the time the client reads the last line.
		f.mu.Lock()
		f.models[withTag(req.Model)] = true
		f.mu.Unlock()
		for _, l := range lines {
			fmt.Fprintln(w, l)
			w.(http.Flusher).Flush()
		}
	})
	mux.HandleFunc("POST /api/create", func(w http.ResponseWriter, r *http.Request) {
		var req createRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !req.Stream {
			http.Error(w, `{"error":"bad request"}`, http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.created = append(f.created, req)
		hook, have := f.create, f.models[withTag(req.From)]
		f.mu.Unlock()
		if hook != nil {
			hook(w)
			return
		}
		if !have {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprintf(w, `{"error":"model '%s' not found"}`, req.From)
			return
		}
		for _, l := range []string{
			`{"status":"using existing layer sha256:aaa"}`,
			`{"status":"creating new layer sha256:ccc"}`,
			`{"status":"writing manifest"}`,
		} {
			fmt.Fprintln(w, l)
			w.(http.Flusher).Flush()
		}
		f.mu.Lock()
		f.models[withTag(req.Model)] = true
		f.mu.Unlock()
		fmt.Fprintln(w, `{"status":"success"}`)
	})
	mux.HandleFunc("DELETE /api/delete", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		defer f.mu.Unlock()
		if !f.models[withTag(req.Model)] {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprintf(w, `{"error":"model '%s' not found"}`, req.Model)
			return
		}
		delete(f.models, withTag(req.Model))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return f, strings.TrimPrefix(srv.URL, "http://")
}

func TestPullHasDelete(t *testing.T) {
	_, addr := newFakeOllama(t)
	ctx := t.Context()
	if ok, err := Has(ctx, addr, "qwen3.5:0.8b"); err != nil || ok {
		t.Fatalf("Has before pull = %v, %v", ok, err)
	}
	type step struct{ done, total int64 }
	var steps []step
	if err := Pull(ctx, addr, "qwen3.5:0.8b", func(d, n int64) { steps = append(steps, step{d, n}) }); err != nil {
		t.Fatalf("pull: %v", err)
	}
	want := []step{{0, 1000}, {400, 1000}, {424, 1024}, {1024, 1024}, {1024, 1024}}
	if fmt.Sprint(steps) != fmt.Sprint(want) {
		t.Fatalf("progress = %v, want %v", steps, want)
	}
	if ok, err := Has(ctx, addr, "qwen3.5:0.8b"); err != nil || !ok {
		t.Fatalf("Has after pull = %v, %v", ok, err)
	}
	if err := Delete(ctx, addr, "qwen3.5:0.8b"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if ok, _ := Has(ctx, addr, "qwen3.5:0.8b"); ok {
		t.Fatal("still there after delete")
	}
	// Deleting a model that is gone is not an error.
	if err := Delete(ctx, addr, "qwen3.5:0.8b"); err != nil {
		t.Fatalf("second delete: %v", err)
	}
}

func TestHasMatchesLatestTag(t *testing.T) {
	f, addr := newFakeOllama(t)
	f.models["llama3:latest"] = true
	for _, name := range []string{"llama3", "llama3:latest", "LLAMA3"} {
		if ok, err := Has(t.Context(), addr, name); err != nil || !ok {
			t.Errorf("Has(%q) = %v, %v", name, ok, err)
		}
	}
	if ok, _ := Has(t.Context(), addr, "llama3:8b"); ok {
		t.Error("llama3:8b should not match llama3:latest")
	}
}

func TestPullErrorLine(t *testing.T) {
	f, addr := newFakeOllama(t)
	f.pull = func(w http.ResponseWriter, _ string) {
		fmt.Fprintln(w, `{"status":"pulling manifest"}`)
		fmt.Fprintln(w, `{"error":"pull model manifest: file does not exist"}`)
	}
	err := Pull(t.Context(), addr, "nope:1b", nil)
	if err == nil || !strings.Contains(err.Error(), "file does not exist") {
		t.Fatalf("err = %v, want Ollama's error", err)
	}
}

func TestPullHTTPError(t *testing.T) {
	f, addr := newFakeOllama(t)
	f.pull = func(w http.ResponseWriter, _ string) {
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `{"error":"disk is full"}`)
	}
	err := Pull(t.Context(), addr, "x:1b", nil)
	if err == nil || !strings.Contains(err.Error(), "disk is full") {
		t.Fatalf("err = %v", err)
	}
}

func TestPullEndsEarly(t *testing.T) {
	f, addr := newFakeOllama(t)
	f.pull = func(w http.ResponseWriter, _ string) {
		fmt.Fprintln(w, `{"status":"pulling aaa","digest":"sha256:aaa","total":10,"completed":5}`)
	}
	if err := Pull(t.Context(), addr, "x:1b", nil); err == nil || !strings.Contains(err.Error(), "before it finished") {
		t.Fatalf("err = %v", err)
	}
}

func TestPullBadJSON(t *testing.T) {
	f, addr := newFakeOllama(t)
	f.pull = func(w http.ResponseWriter, _ string) { fmt.Fprintln(w, `not json`) }
	if err := Pull(t.Context(), addr, "x:1b", nil); err == nil {
		t.Fatal("want an error")
	}
}

func TestPullCancelled(t *testing.T) {
	f, addr := newFakeOllama(t)
	ctx, cancel := context.WithCancel(t.Context())
	release := make(chan struct{})
	defer close(release)
	f.pull = func(w http.ResponseWriter, _ string) {
		fmt.Fprintln(w, `{"status":"pulling manifest"}`)
		w.(http.Flusher).Flush()
		cancel()
		<-release
	}
	start := time.Now()
	if err := Pull(ctx, addr, "x:1b", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("cancel did not stop the pull promptly")
	}
}

func TestCreate(t *testing.T) {
	f, addr := newFakeOllama(t)
	f.models["qwen3.5:0.8b"] = true
	ctx := t.Context()
	if err := Create(ctx, addr, "zelverra/qwen3.5:0.8b", "qwen3.5:0.8b", map[string]any{"num_ctx": 8192}); err != nil {
		t.Fatalf("create: %v", err)
	}
	if ok, err := Has(ctx, addr, "zelverra/qwen3.5:0.8b"); err != nil || !ok {
		t.Fatalf("Has after create = %v, %v", ok, err)
	}
	f.mu.Lock()
	got := f.created
	f.mu.Unlock()
	if len(got) != 1 || got[0].Model != "zelverra/qwen3.5:0.8b" || got[0].From != "qwen3.5:0.8b" ||
		fmt.Sprint(got[0].Parameters) != "map[num_ctx:8192]" {
		t.Fatalf("requests = %+v", got)
	}
}

func TestCreateErrors(t *testing.T) {
	f, addr := newFakeOllama(t)
	ctx := t.Context()

	// The base model is missing: Ollama's error, from the status code.
	err := Create(ctx, addr, "zelverra/x:1b", "x:1b", nil)
	if err == nil || !strings.Contains(err.Error(), "model 'x:1b' not found") {
		t.Fatalf("missing base: err = %v", err)
	}

	// An error line in the stream.
	f.create = func(w http.ResponseWriter) {
		fmt.Fprintln(w, `{"status":"using existing layer sha256:aaa"}`)
		fmt.Fprintln(w, `{"error":"write manifest: no space left on device"}`)
	}
	err = Create(ctx, addr, "zelverra/x:1b", "x:1b", nil)
	if err == nil || !strings.Contains(err.Error(), "no space left on device") {
		t.Fatalf("error line: err = %v", err)
	}

	// The stream ends before success.
	f.create = func(w http.ResponseWriter) { fmt.Fprintln(w, `{"status":"writing manifest"}`) }
	if err := Create(ctx, addr, "zelverra/x:1b", "x:1b", nil); err == nil || !strings.Contains(err.Error(), "before it finished") {
		t.Fatalf("early end: err = %v", err)
	}

	// Bad names and addresses never reach Ollama.
	for _, c := range [][3]string{{"127.0.0.1:1", "a b", "x"}, {"127.0.0.1:1", "x", "../x"}} {
		if err := Create(ctx, c[0], c[1], c[2], nil); !errors.Is(err, ErrBadModelName) {
			t.Errorf("Create(%q, %q) = %v", c[1], c[2], err)
		}
	}
	if err := Create(ctx, "192.168.1.5:11434", "x", "y", nil); !errors.Is(err, ErrNotLocal) {
		t.Errorf("remote address: %v", err)
	}
}

func TestServerVersion(t *testing.T) {
	_, addr := newFakeOllama(t)
	v, err := ServerVersion(t.Context(), addr)
	if err != nil || v != "0.40.24" {
		t.Fatalf("version = %q, %v", v, err)
	}
	if _, err := ServerVersion(t.Context(), "127.0.0.1:1"); err == nil {
		t.Fatal("want an error when nothing listens")
	}
}

func TestOnlyLoopbackAllowed(t *testing.T) {
	for _, addr := range []string{"192.168.1.5:11434", "example.com:11434", "0.0.0.0:11434", "[fe80::1%eth0]:11434", "127.0.0.1", "127.0.0.1:0", "127.0.0.1:99999",
		"127.0.0.1:+80", "127.0.0.1:-1", "127.0.0.1: 80", "127.0.0.1:0x50", "127.0.0.1:000080"} {
		if _, err := baseURL(addr); !errors.Is(err, ErrNotLocal) {
			t.Errorf("%q: err = %v, want ErrNotLocal", addr, err)
		}
		if err := Pull(t.Context(), addr, "x", nil); !errors.Is(err, ErrNotLocal) {
			t.Errorf("Pull %q: err = %v", addr, err)
		}
		if _, err := Has(t.Context(), addr, "x"); !errors.Is(err, ErrNotLocal) {
			t.Errorf("Has %q: err = %v", addr, err)
		}
		if err := Delete(t.Context(), addr, "x"); !errors.Is(err, ErrNotLocal) {
			t.Errorf("Delete %q: err = %v", addr, err)
		}
	}
	for addr, want := range map[string]string{
		"127.0.0.1:11434": "http://127.0.0.1:11434",
		"localhost:8080":  "http://127.0.0.1:8080",
		"[::1]:11434":     "http://[::1]:11434",
	} {
		if got, err := baseURL(addr); err != nil || got != want {
			t.Errorf("%q = %q, %v; want %q", addr, got, err, want)
		}
	}
}

func TestModelNames(t *testing.T) {
	for _, ok := range []string{"qwen3.5:0.8b", "llama3", "library/llama3:8b", "hf.co/org/model:Q4_K_M", "localhost:5000/x/y:tag1"} {
		if err := checkModel(ok); err != nil {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"", ":x", "a b", "a\"b", "../x", strings.Repeat("a", 201), "x?y",
		// an empty name, tag or part, or a colon where none belongs
		"a:", "a/", "a//b", "a/:b", "a:b:c", "a/b:c/d", "h:/a", "a/b/:latest"} {
		if err := checkModel(bad); !errors.Is(err, ErrBadModelName) {
			t.Errorf("%q allowed", bad)
		}
	}
}

func TestNoRedirectsFollowed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://example.com/api/version", http.StatusFound)
	}))
	defer srv.Close()
	if _, err := ServerVersion(t.Context(), strings.TrimPrefix(srv.URL, "http://")); err == nil {
		t.Fatal("a redirect should not be followed")
	}
}

func TestFindExisting(t *testing.T) {
	_, addr := newFakeOllama(t)
	t.Setenv("OLLAMA_HOST", "http://"+addr)
	t.Setenv("PATH", t.TempDir())
	e := FindExisting(t.Context())
	if !e.Running || e.Addr != addr || e.Version != "0.40.24" {
		t.Fatalf("FindExisting = %+v", e)
	}
	if !e.Installed() {
		t.Fatal("a running Ollama counts as installed")
	}
	// A non-local OLLAMA_HOST is never probed.
	t.Setenv("OLLAMA_HOST", "10.0.0.1:11434")
	if got := probeAddrs(); len(got) != 1 || got[0] != DefaultAddr {
		t.Fatalf("probeAddrs = %v", got)
	}
}

// TestWarm: Warm sends an empty generate request that keeps the model
// loaded, reports Ollama's errors, and stops when ctx ends.
func TestWarm(t *testing.T) {
	var got map[string]any
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/generate" {
			http.NotFound(w, r)
			return
		}
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch req["model"] {
		case "made-up:1b":
			got = req
			fmt.Fprint(w, `{"model":"made-up:1b","response":"","done":true}`)
		case "slow:1b":
			select {
			case <-block:
			case <-r.Context().Done():
			}
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":"model not found"}`)
		}
	}))
	defer srv.Close()
	defer close(block)
	addr := strings.TrimPrefix(srv.URL, "http://")

	if err := Warm(t.Context(), addr, "made-up:1b"); err != nil {
		t.Fatal(err)
	}
	if got["prompt"] != "" || got["stream"] != false || got["keep_alive"] != WarmKeepAlive {
		t.Errorf("request = %v", got)
	}
	if err := Warm(t.Context(), addr, "missing:1b"); err == nil || !strings.Contains(err.Error(), "model not found") {
		t.Errorf("missing model: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := Warm(ctx, addr, "slow:1b"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("cancelled warm-up: %v", err)
	}
	if err := Warm(t.Context(), "10.0.0.1:11434", "made-up:1b"); !errors.Is(err, ErrNotLocal) {
		t.Errorf("remote address: %v", err)
	}
}

func TestShowAndDigest(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/tags", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"models":[{"name":"zelverra/qwen3.5:9b","model":"zelverra/qwen3.5:9b","digest":"abc123"},{"name":"nodigest:latest"}]}`)
	})
	mux.HandleFunc("POST /api/show", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Model string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Model != "zelverra/qwen3.5:9b" {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprintf(w, `{"error":"model '%s' not found"}`, req.Model)
			return
		}
		fmt.Fprint(w, `{"modelfile":"FROM /blobs/sha256-aaa\nADAPTER /blobs/sha256-lora\nTEMPLATE {{ .Prompt }}\n",`+
			`"parameters":"num_ctx                        8192\nstop                           \"<|im_start|>\"\nstop                           \"<|im_end|>\"",`+
			`"template":"{{ .Prompt }}","system":"Be brief.","messages":[{"role":"user","content":"hi"}]}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	addr := strings.TrimPrefix(srv.URL, "http://")

	info, err := Show(t.Context(), addr, "zelverra/qwen3.5:9b")
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Parameters["num_ctx"]; len(got) != 1 || got[0] != "8192" {
		t.Errorf("num_ctx = %q", got)
	}
	if got := info.Parameters["stop"]; len(got) != 2 || got[0] != `"<|im_start|>"` || got[1] != `"<|im_end|>"` {
		t.Errorf("stop = %q", got)
	}
	if info.Template != "{{ .Prompt }}" || info.System != "Be brief." {
		t.Errorf("template, system = %q, %q", info.Template, info.System)
	}
	if len(info.Messages) != 1 || info.Messages[0] != "user: hi" {
		t.Errorf("messages = %q", info.Messages)
	}
	if len(info.Adapters) != 1 || info.Adapters[0] != "/blobs/sha256-lora" {
		t.Errorf("adapters = %q", info.Adapters)
	}
	if _, err := Show(t.Context(), addr, "other:1b"); !errors.Is(err, ErrModelNotFound) {
		t.Errorf("show a missing model = %v, want ErrModelNotFound", err)
	}
	if _, err := Show(t.Context(), addr, "../x"); !errors.Is(err, ErrBadModelName) {
		t.Errorf("show a bad name = %v", err)
	}

	if d, err := Digest(t.Context(), addr, "zelverra/qwen3.5:9b"); err != nil || d != "abc123" {
		t.Errorf("digest = %q, %v", d, err)
	}
	if _, err := Digest(t.Context(), addr, "other:1b"); !errors.Is(err, ErrModelNotFound) {
		t.Errorf("digest of a missing model = %v, want ErrModelNotFound", err)
	}
	if _, err := Digest(t.Context(), addr, "nodigest"); err == nil {
		t.Error("a model listed without a digest was accepted")
	}
	if !ValidModelName("qwen3.5:9b") || ValidModelName("../etc") || ValidModelName("") {
		t.Error("ValidModelName disagrees with checkModel")
	}
}

// TestPullProgressFromHostileOllama: whatever counts Ollama sends,
// progress stays 0 <= done <= total, without overflowing.
func TestPullProgressFromHostileOllama(t *testing.T) {
	for name, tc := range map[string]struct {
		lines []string
		want  string
	}{
		"negative completed": {[]string{`{"status":"pulling","digest":"a","total":10,"completed":-5}`}, "[{0 10} {10 10}]"},
		"negative total":     {[]string{`{"status":"pulling","digest":"a","total":-10,"completed":5}`}, "[{0 0}]"},
		"done past total":    {[]string{`{"status":"pulling","digest":"a","total":10,"completed":50}`}, "[{10 10} {10 10}]"},
		"totals overflow": {[]string{
			`{"status":"pulling","digest":"a","total":9223372036854775807,"completed":9223372036854775807}`,
			`{"status":"pulling","digest":"b","total":9223372036854775807,"completed":1}`,
		}, "[{9223372036854775807 9223372036854775807} {9223372036854775807 9223372036854775807} {9223372036854775807 9223372036854775807}]"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				for _, l := range tc.lines {
					fmt.Fprintln(w, l)
				}
				fmt.Fprintln(w, `{"status":"success"}`)
			}))
			t.Cleanup(srv.Close)
			type step struct{ done, total int64 }
			var steps []step
			err := Pull(t.Context(), strings.TrimPrefix(srv.URL, "http://"), "qwen3.5:0.8b", func(d, n int64) { steps = append(steps, step{d, n}) })
			if err != nil {
				t.Fatal(err)
			}
			if got := fmt.Sprint(steps); got != tc.want {
				t.Fatalf("progress = %s, want %s", got, tc.want)
			}
		})
	}
}
