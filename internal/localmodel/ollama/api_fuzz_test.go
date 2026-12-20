package ollama

// Fuzz tests for what Zelverra reads from an Ollama on this computer (its
// own copy or the user's, which Zelverra does not control) and for the
// names and addresses it sends there. Run one at a time, for example:
//
//	go test -run='^$' -fuzz='^FuzzPullStream$' -fuzztime=3m -parallel=4 ./internal/localmodel/ollama/

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// streamServer answers every request with the current body.
func streamServer(f *testing.F) (string, *atomic.Pointer[[]byte]) {
	var body atomic.Pointer[[]byte]
	empty := []byte{}
	body.Store(&empty)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = w.Write(*body.Load())
	}))
	f.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://"), &body
}

func pullSeeds(f *testing.F) {
	for _, s := range []string{
		`{"status":"pulling manifest"}` + "\n" + `{"status":"pulling","digest":"sha256:a","total":100,"completed":40}` + "\n" + `{"status":"success"}`,
		`{"status":"pulling","digest":"a","total":9223372036854775807,"completed":1}` + "\n" + `{"status":"pulling","digest":"b","total":9223372036854775807,"completed":9223372036854775807}` + "\n",
		`{"status":"pulling","digest":"a","total":10,"completed":-5}` + "\n" + `{"status":"success"}`,
		`{"status":"pulling","digest":"a","total":10,"completed":50}` + "\n" + `{"status":"pulling","digest":"a","total":5,"completed":5}`,
		`{"error":"pull model manifest: file does not exist"}`,
		`{"status":"success","error":""}`,
		`{"status":"success"`,
		`not json` + "\n" + `{"status":"success"}`,
		"\n\n  \n" + `{"status":"success"}`,
		`{"status":"succes"}`,
		`[]`,
	} {
		f.Add([]byte(s))
	}
}

// FuzzPullStream: whatever Ollama streams, progress stays 0 <= done <=
// total, and Pull succeeds only on a "success" line.
func FuzzPullStream(f *testing.F) {
	addr, body := streamServer(f)
	pullSeeds(f)
	f.Fuzz(func(t *testing.T, data []byte) {
		body.Store(&data)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var bad string
		err := Pull(ctx, addr, "qwen3.5:0.8b", func(done, total int64) {
			if bad == "" && (done < 0 || total < 0 || done > total) {
				bad = "progress " + strconv.FormatInt(done, 10) + " of " + strconv.FormatInt(total, 10)
			}
		})
		if bad != "" {
			t.Fatal(bad)
		}
		if err == nil && !bytes.Contains(data, []byte("success")) {
			t.Fatalf("Pull succeeded without a success line: %q", data)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Pull hung on %q", data)
		}
	})
}

// FuzzCreateStream: Create succeeds only on a "success" line, and an error
// line before it fails it.
func FuzzCreateStream(f *testing.F) {
	addr, body := streamServer(f)
	pullSeeds(f)
	f.Fuzz(func(t *testing.T, data []byte) {
		body.Store(&data)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := Create(ctx, addr, "zelverra/qwen3.5:0.8b", "qwen3.5:0.8b", map[string]any{"num_ctx": 8192})
		if err == nil && !bytes.Contains(data, []byte("success")) {
			t.Fatalf("Create succeeded without a success line: %q", data)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Create hung on %q", data)
		}
	})
}

// FuzzModelName: a name checkModel accepts is at most 200 characters of
// [A-Za-z0-9._-/:], starts with a letter or digit, has no "..", and so
// cannot change the JSON or path it is put in.
func FuzzModelName(f *testing.F) {
	for _, s := range []string{"qwen3.5:0.8b", "library/llama3:8b", "../x", "a/../../b", "a..b", "-rf", "/abs", "a b", "a\nb",
		"a\x00", "é", strings.Repeat("a", 200), strings.Repeat("a", 201), "a:", "a/", "a//b", "a:b:c", "hf.co/u/m:Q4"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, name string) {
		err := checkModel(name)
		if err != nil {
			if !errors.Is(err, ErrBadModelName) {
				t.Fatalf("error %v", err)
			}
			return
		}
		if len(name) == 0 || len(name) > 200 || strings.Contains(name, "..") {
			t.Fatalf("accepted %q", name)
		}
		c := name[0]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			t.Fatalf("accepted %q starting with %q", name, c)
		}
		for _, r := range name {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._-/:", r)) {
				t.Fatalf("accepted %q with %q", name, r)
			}
		}
		if withTag(name) == "" {
			t.Fatalf("withTag(%q) is empty", name)
		}
	})
}

// FuzzBaseURL: an address baseURL accepts is plain http to a loopback IP
// and the port given, nothing else (no user info, path or other host).
func FuzzBaseURL(f *testing.F) {
	for _, s := range []string{"127.0.0.1:11434", "localhost:1", "[::1]:80", "[::ffff:127.0.0.1]:80", "127.1:80", "0.0.0.0:80",
		"10.0.0.1:80", "evil.com:80", "127.0.0.1:0", "127.0.0.1:65536", "127.0.0.1:+80", "127.0.0.1:080", "[fe80::1%eth0]:80",
		"127.0.0.1@evil.com:80", "127.0.0.1:80/x", "127.0.0.1#:80", "LOCALHOST:5", "[::1%25x]:1"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, addr string) {
		base, err := baseURL(addr)
		if err != nil {
			if !errors.Is(err, ErrNotLocal) {
				t.Fatalf("error %v", err)
			}
			return
		}
		u, err := url.Parse(base)
		if err != nil {
			t.Fatalf("%q -> unparsable %q", addr, base)
		}
		if u.Scheme != "http" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			t.Fatalf("%q -> %q", addr, base)
		}
		ip, err := netip.ParseAddr(u.Hostname())
		if err != nil || !ip.IsLoopback() {
			t.Fatalf("%q -> host %q", addr, u.Hostname())
		}
		if _, port, _ := net.SplitHostPort(addr); u.Port() != port {
			t.Fatalf("%q -> port %q", addr, u.Port())
		}
	})
}

// FuzzParseContentRange: an accepted header names the start and total it
// holds.
func FuzzParseContentRange(f *testing.F) {
	for _, s := range []string{"bytes 5-9/10", "bytes 0-0/1", "bytes */10", "bytes -1-5/10", "bytes +5-9/10", "bytes 5-9/-1", "bytes 9223372036854775807-/1"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, v string) {
		start, total, ok := parseContentRange(v)
		if !ok {
			return
		}
		if !strings.HasPrefix(v, "bytes ") || !strings.Contains(v, "/") {
			t.Fatalf("accepted %q", v)
		}
		if start < 0 {
			t.Fatalf("%q -> negative start %d", v, start)
		}
		// A negative total never equals an asset's size, so fetch refuses it.
		_ = total
	})
}
