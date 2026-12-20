package ai

import (
	"context"
	"crypto/x509"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// FuzzParseOpenAIModels reads any model list body and checks that it never
// panics, keeps at most MaxModels IDs, sorted and unique, each trimmed, at
// most maxModelID bytes of valid UTF-8 with no control, separator or
// invisible format character, and never the key.
//
//	go test -run='^$' -fuzz='^FuzzParseOpenAIModels$' -fuzztime=60s ./internal/ai/
func FuzzParseOpenAIModels(f *testing.F) {
	f.Add([]byte(`{"object":"list","data":[{"id":"model-b"},{"id":"model-a"},{"id":"model-b"}]}`))
	f.Add([]byte(`{"data":[{"id":"gpt\u202e-4o"},{"id":"a\u2028b"},{"id":"\ufeffx"},{"id":"bad\u0007"}]}`))
	f.Add([]byte("{\"data\":[{\"id\":\"\xff\xfe\"},{\"id\":\" " + testLongKey + " \"}]}"))
	f.Add([]byte(`{"data":[{"id":` + strconv.Quote(strings.Repeat("m", 300)) + `}]}`))
	f.Add([]byte(`{"data":null}`))
	f.Add([]byte(`[`))
	f.Fuzz(func(t *testing.T, body []byte) {
		ids, err := parseOpenAIModels(body, testLongKey)
		if err != nil {
			var oe *OutputError
			if !errors.As(err, &oe) {
				t.Fatalf("err = %T %v, want an OutputError", err, err)
			}
			return
		}
		if len(ids) == 0 || len(ids) > MaxModels || !slices.IsSorted(ids) || len(slices.Compact(slices.Clone(ids))) != len(ids) {
			t.Fatalf("ids = %q", ids)
		}
		for _, id := range ids {
			if id == "" || len(id) > maxModelID || id != strings.TrimSpace(id) || !utf8.ValidString(id) ||
				strings.ContainsFunc(id, oddModelRune) || strings.Contains(id, testLongKey) {
				t.Fatalf("bad id %q", id)
			}
		}
	})
}

// TestModelIDsDropInvisibleCharacters: an ID with a right-to-left
// override, a zero-width space, a line separator or bytes that weren't
// UTF-8 could look like another model on screen, so it is dropped.
func TestModelIDsDropInvisibleCharacters(t *testing.T) {
	got, err := parseOpenAIModels([]byte("{\"data\":[{\"id\":\"gpt\\u202e-4o\"},{\"id\":\"gpt\\u200b-4o\"},"+
		"{\"id\":\"a\\u2028b\"},{\"id\":\"\xffx\"},{\"id\":\"llama3.2:3b\"}]}"), testLongKey)
	if err != nil || !slices.Equal(got, []string{"llama3.2:3b"}) {
		t.Fatalf("ids = %q, %v", got, err)
	}
}

// TestListModelsEndlessBody: a server that streams a model list forever
// is cut off at the reply cap, quickly, without the whole stream held.
func TestListModelsEndlessBody(t *testing.T) {
	var wrote atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"data":[`))
		chunk := []byte(strings.Repeat(`{"id":"m"},`, 1000))
		for r.Context().Err() == nil {
			n, err := w.Write(chunk)
			wrote.Add(int64(n))
			if err != nil {
				return
			}
			w.(http.Flusher).Flush()
		}
	}))
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	start := time.Now()
	_, err := ListModels(ctx, SlotConfig{Adapter: AdapterOpenAI, BaseURL: srv.URL + "/v1"}, NewHTTPClient())
	if kindOf(err) != "output" || !errors.Is(err, errReplyTooLarge) && !strings.Contains(err.Error(), "larger") {
		t.Fatalf("err = %v (%s), want the reply cap", err, kindOf(err))
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("took %s", d)
	}
}

// TestListModelsTenMegabytes: a 10 MB list with a length header is
// refused at the reply cap.
func TestListModelsTenMegabytes(t *testing.T) {
	body := `{"data":[` + strings.Repeat(`{"id":"model-x"},`, 10<<20/17) + `{"id":"model-y"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	_, err := ListModels(context.Background(), SlotConfig{Adapter: AdapterOpenAI, BaseURL: srv.URL + "/v1"}, NewHTTPClient())
	if kindOf(err) != "output" {
		t.Fatalf("err = %v (%s), want output", err, kindOf(err))
	}
}

// TestListModelsAnthropicRedirect: the Anthropic model list, too, never
// follows a redirect to another host with the key.
func TestListModelsAnthropicRedirect(t *testing.T) {
	var other atomic.Int32
	elsewhere := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		other.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"data":[{"type":"model","id":"stolen","display_name":"x","created_at":"2026-01-01T00:00:00Z"}],"has_more":false}`))
	}))
	t.Cleanup(elsewhere.Close)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL+r.URL.RequestURI(), http.StatusTemporaryRedirect)
	}))
	t.Cleanup(srv.Close)
	// Trust both test servers' certificates, so only the redirect rule
	// stands in the way.
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	pool.AddCert(elsewhere.Certificate())
	_, err := ListModels(context.Background(), SlotConfig{Adapter: AdapterAnthropic, APIKey: testLongKey}, newHTTPClient(pool),
		option.WithBaseURL(srv.URL), option.WithMaxRetries(0))
	if err == nil {
		t.Fatal("followed a redirect to another host")
	}
	if other.Load() != 0 {
		t.Error("the key went to another host")
	}
	if strings.Contains(err.Error(), testLongKey) {
		t.Errorf("error shows the key: %v", err)
	}
}
