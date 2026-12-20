package services

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DingVersion3/zelverra/internal/ai"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// Made-up keys: never real ones.
const (
	listKey  = "sk-made-up-list-key-0123456789"
	savedKey = "sk-made-up-saved-key-9876543210"
)

// modelServer is an OpenAI-compatible test server on 127.0.0.1 (plain
// http to this computer is allowed). It records the Authorization headers
// it was sent.
type modelServer struct {
	*httptest.Server
	mu    sync.Mutex
	auths []string
}

func newModelServer(t *testing.T, models ...string) *modelServer {
	t.Helper()
	ms := &modelServer{}
	ms.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ms.mu.Lock()
		ms.auths = append(ms.auths, r.Header.Get("Authorization"))
		ms.mu.Unlock()
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		var data []string
		for _, m := range models {
			data = append(data, fmt.Sprintf(`{"id":%q,"object":"model"}`, m))
		}
		fmt.Fprintf(w, `{"object":"list","data":[%s]}`, strings.Join(data, ","))
	}))
	t.Cleanup(ms.Close)
	return ms
}

func (ms *modelServer) seen() []string {
	ms.mu.Lock()
	defer ms.mu.Unlock()
	return slices.Clone(ms.auths)
}

// lockedBuffer collects log output from any goroutine.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// captureLog sends the standard logger to a buffer for the test.
func captureLog(t *testing.T) *lockedBuffer {
	t.Helper()
	buf := &lockedBuffer{}
	log.SetOutput(buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return buf
}

func newProviderRouter(t *testing.T) (*RouterService, *testEnv) {
	t.Helper()
	e := newEnv(t)
	rs := NewRouterService(e.conn, e.sec, func(string, any) {}, ai.NewRouter(e.conn, e.sec, nil), nil)
	t.Cleanup(func() { _ = rs.ServiceShutdown() })
	return rs, e
}

func TestListProviderModels(t *testing.T) {
	ctx := context.Background()
	rs, _ := newProviderRouter(t)
	srv := newModelServer(t, "model-b", "model-a", "model-b")

	got, err := rs.ListProviderModels(ctx, ModelListInput{Adapter: SlotAdapterOpenAI, BaseURL: srv.URL + "/v1", APIKey: " " + listKey + " "})
	if err != nil || !slices.Equal(got, []string{"model-a", "model-b"}) {
		t.Fatalf("models = %q, %v", got, err)
	}
	if a := srv.seen(); len(a) != 1 || a[0] != "Bearer "+listKey {
		t.Errorf("Authorization = %q", a)
	}

	// No key: an Ollama-style server is asked without one.
	if _, err := rs.ListProviderModels(ctx, ModelListInput{Adapter: SlotAdapterOpenAI, BaseURL: srv.URL + "/v1"}); err != nil {
		t.Fatal(err)
	}
	if a := srv.seen(); a[len(a)-1] != "" {
		t.Errorf("sent %q with no key", a[len(a)-1])
	}

	// Bad input never reaches the network.
	for _, in := range []ModelListInput{
		{Adapter: SlotAdapterOpenAI},
		{Adapter: SlotAdapterOpenAI, BaseURL: "http://api.example.com/v1", APIKey: listKey},
		{Adapter: "other", BaseURL: srv.URL + "/v1"},
		{Adapter: SlotAdapterOpenAI, BaseURL: srv.URL + "/v1", APIKey: strings.Repeat("k", 4097)},
		{Adapter: SlotAdapterAnthropic},
		{Adapter: SlotAdapterOpenAI, BaseURL: srv.URL + "/v1", SlotID: 999},
	} {
		if _, err := rs.ListProviderModels(ctx, in); err != ErrModelList {
			t.Errorf("%+v: err = %v, want ErrModelList itself", in.Adapter, err)
		}
	}
	if n := len(srv.seen()); n != 2 {
		t.Errorf("%d requests, want 2", n)
	}
}

// TestListProviderModelsSavedKey: an empty key on an edited slot uses the
// saved key, but only at the slot's own address.
func TestListProviderModelsSavedKey(t *testing.T) {
	ctx := context.Background()
	logs := captureLog(t)
	rs, _ := newProviderRouter(t)
	home := newModelServer(t, "model-a")
	other := newModelServer(t, "model-x")

	sl, err := rs.AddSlot(ctx, SlotInput{Adapter: SlotAdapterOpenAI, BaseURL: home.URL + "/v1", Model: "model-a", APIKey: savedKey})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("same address", func(t *testing.T) {
		// Another path on the same scheme, host and port is the same
		// server, as UpdateSlot sees it.
		got, err := rs.ListProviderModels(ctx, ModelListInput{Adapter: SlotAdapterOpenAI, BaseURL: home.URL + "/v1/", SlotID: sl.ID})
		if err != nil || !slices.Equal(got, []string{"model-a"}) {
			t.Fatalf("models = %q, %v", got, err)
		}
		if a := home.seen(); a[len(a)-1] != "Bearer "+savedKey {
			t.Errorf("Authorization = %q, want the saved key", a[len(a)-1])
		}
	})

	t.Run("another host refused", func(t *testing.T) {
		_, err := rs.ListProviderModels(ctx, ModelListInput{Adapter: SlotAdapterOpenAI, BaseURL: other.URL + "/v1", SlotID: sl.ID})
		if !errors.Is(err, ErrModelList) {
			t.Fatalf("err = %v, want ErrModelList", err)
		}
		if len(other.seen()) != 0 {
			t.Error("a request went to the other server")
		}
	})

	t.Run("another adapter refused", func(t *testing.T) {
		var hit atomic.Bool
		anth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit.Store(true) }))
		t.Cleanup(anth.Close)
		rs.anthropicOpts = []option.RequestOption{option.WithBaseURL(anth.URL)}
		t.Cleanup(func() { rs.anthropicOpts = nil })
		if _, err := rs.ListProviderModels(ctx, ModelListInput{Adapter: SlotAdapterAnthropic, SlotID: sl.ID}); !errors.Is(err, ErrModelList) {
			t.Fatalf("err = %v, want ErrModelList", err)
		}
		if hit.Load() {
			t.Error("the saved key went to Anthropic")
		}
	})

	t.Run("a typed key wins", func(t *testing.T) {
		if _, err := rs.ListProviderModels(ctx, ModelListInput{Adapter: SlotAdapterOpenAI, BaseURL: other.URL + "/v1", APIKey: listKey, SlotID: sl.ID}); err != nil {
			t.Fatal(err)
		}
		if a := other.seen(); len(a) != 1 || a[0] != "Bearer "+listKey {
			t.Errorf("Authorization = %q", a)
		}
	})

	for _, k := range []string{savedKey, listKey} {
		if strings.Contains(logs.String(), k) {
			t.Errorf("the log shows a key: %s", logs.String())
		}
	}
}

func TestListProviderModelsAnthropic(t *testing.T) {
	ctx := context.Background()
	rs, _ := newProviderRouter(t)
	var auth atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.Store(r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		after := r.URL.Query().Get("after_id")
		switch after {
		case "":
			w.Write([]byte(`{"data":[{"type":"model","id":"claude-z","display_name":"Z","created_at":"2026-01-01T00:00:00Z"}],"has_more":true,"first_id":"claude-z","last_id":"claude-z"}`))
		case "claude-z":
			w.Write([]byte(`{"data":[{"type":"model","id":"claude-a","display_name":"A","created_at":"2026-01-01T00:00:00Z"}],"has_more":false,"first_id":"claude-a","last_id":"claude-a"}`))
		}
	}))
	t.Cleanup(srv.Close)
	rs.anthropicOpts = []option.RequestOption{option.WithBaseURL(srv.URL)}

	sl, err := rs.AddSlot(ctx, SlotInput{Adapter: SlotAdapterAnthropic, Model: "claude-a", APIKey: savedKey})
	if err != nil {
		t.Fatal(err)
	}
	got, err := rs.ListProviderModels(ctx, ModelListInput{Adapter: SlotAdapterAnthropic, SlotID: sl.ID})
	if err != nil || !slices.Equal(got, []string{"claude-a", "claude-z"}) {
		t.Fatalf("models = %q, %v", got, err)
	}
	if a, _ := auth.Load().(string); a != "Bearer "+savedKey {
		t.Errorf("Authorization = %q, want the saved key", a)
	}

	// An Anthropic slot's key is never sent to an OpenAI-compatible
	// address.
	other := newModelServer(t, "model-x")
	if _, err := rs.ListProviderModels(ctx, ModelListInput{Adapter: SlotAdapterOpenAI, BaseURL: other.URL + "/v1", SlotID: sl.ID}); !errors.Is(err, ErrModelList) {
		t.Errorf("err = %v, want ErrModelList", err)
	}
	if len(other.seen()) != 0 {
		t.Error("a request went to the other server")
	}
}

// TestListProviderModelsSlotWithoutKey: a slot with no saved key (a local
// server) may be asked at a new address: there is no key to leak.
func TestListProviderModelsSlotWithoutKey(t *testing.T) {
	ctx := context.Background()
	rs, _ := newProviderRouter(t)
	old := newModelServer(t, "qwen3:8b")
	moved := newModelServer(t, "llama3.2:3b")
	sl, err := rs.AddSlot(ctx, SlotInput{Adapter: SlotAdapterOpenAI, BaseURL: old.URL + "/v1", Model: "qwen3:8b"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := rs.ListProviderModels(ctx, ModelListInput{Adapter: SlotAdapterOpenAI, BaseURL: moved.URL + "/v1", SlotID: sl.ID})
	if err != nil || !slices.Equal(got, []string{"llama3.2:3b"}) {
		t.Fatalf("models = %q, %v", got, err)
	}
	if a := moved.seen(); a[0] != "" {
		t.Errorf("Authorization = %q", a[0])
	}
}

func TestListProviderModelsFailures(t *testing.T) {
	ctx := context.Background()
	logs := captureLog(t)
	rs, _ := newProviderRouter(t)

	t.Run("timeout", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		}))
		t.Cleanup(srv.Close)
		rs.listTimeout = 150 * time.Millisecond
		t.Cleanup(func() { rs.listTimeout = modelListTimeout })
		start := time.Now()
		_, err := rs.ListProviderModels(ctx, ModelListInput{Adapter: SlotAdapterOpenAI, BaseURL: srv.URL, APIKey: listKey})
		if !errors.Is(err, ErrModelList) || time.Since(start) > 5*time.Second {
			t.Fatalf("err = %v after %s", err, time.Since(start))
		}
	})

	t.Run("cancelled", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		}))
		t.Cleanup(srv.Close)
		cctx, cancel := context.WithCancel(ctx)
		time.AfterFunc(50*time.Millisecond, cancel)
		if _, err := rs.ListProviderModels(cctx, ModelListInput{Adapter: SlotAdapterOpenAI, BaseURL: srv.URL, APIKey: listKey}); !errors.Is(err, ErrModelList) {
			t.Fatalf("err = %v", err)
		}
	})

	bodies := map[string]func(w http.ResponseWriter){
		"bad JSON":  func(w http.ResponseWriter) { w.Write([]byte(`{"data":[`)) },
		"oversized": func(w http.ResponseWriter) { w.Write(bytes.Repeat([]byte(" "), 5<<20)) },
		"refused key": func(w http.ResponseWriter) {
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"error":{"message":"Incorrect API key provided: ` + listKey + `"}}`))
		},
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { body(w) }))
			t.Cleanup(srv.Close)
			if _, err := rs.ListProviderModels(ctx, ModelListInput{Adapter: SlotAdapterOpenAI, BaseURL: srv.URL + "/v1", APIKey: listKey}); err != ErrModelList {
				t.Fatalf("err = %v, want ErrModelList", err)
			}
		})
	}

	t.Run("redirect to another host", func(t *testing.T) {
		elsewhere := newModelServer(t, "stolen")
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, elsewhere.URL+"/v1/models", http.StatusFound)
		}))
		t.Cleanup(srv.Close)
		if _, err := rs.ListProviderModels(ctx, ModelListInput{Adapter: SlotAdapterOpenAI, BaseURL: srv.URL + "/v1", APIKey: listKey}); err != ErrModelList {
			t.Fatalf("err = %v, want ErrModelList", err)
		}
		if len(elsewhere.seen()) != 0 {
			t.Error("followed the redirect to another host")
		}
	})

	if out := logs.String(); strings.Contains(out, "0123456789") {
		t.Errorf("the log shows the key: %s", out)
	}
}
