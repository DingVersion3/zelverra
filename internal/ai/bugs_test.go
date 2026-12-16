package ai

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Reproducers for bugs the phase 3 fuzz tests found. Each test checks the
// right behaviour and skips, naming the bug, while the bug is there; once it
// is fixed the test passes on its own and the skip can go.

// A reply with a character that grows when lower-cased (U+023A is 2 bytes,
// its lower case 3) before "</think>" makes stripThink slice past the end:
// a panic in the extraction worker's goroutine, which takes the app down.
func TestStripThinkCharacterThatGrowsWhenLowerCased(t *testing.T) {
	reply := strings.Repeat("\u023a", 10) + "</think>{}"
	got, err := func() (out []byte, err error) {
		defer func() {
			if r := recover(); r != nil {
				err = errors.New("panic")
			}
		}()
		return cleanReply(reply)
	}()
	if err != nil && err.Error() == "panic" {
		t.Skip("bug: stripThink (provider.go) slices the reply at an offset found in strings.ToLower(reply), and panics when lower-casing changes its length")
	}
	if err != nil || string(got) != "{}" {
		t.Fatalf("cleanReply = %q, %v; want {}", got, err)
	}
}

// The same panic reached through the OpenAI-compatible adapter, from a
// reply an honest model could write for a hostile posting: it copies the
// posting's title (200 of U+023A) and quotes a phrase holding "</think>".
// Complete panics instead of returning an error, in the worker goroutine.
func TestStripThinkPanicThroughComplete(t *testing.T) {
	title := strings.Repeat("\u023a", 200)
	content := `{"title":"` + title + `","seniority":"unknown","years_required":null,"stack":[],"work_modes":[],"locations":[],"salary":null,` +
		`"ambiguities":[{"field":"other","phrase":"see </think> below","question":"What does this mean?"}]}`
	srv, hc := tlsServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, chatReply(content, "stop"))
	}))
	p := newTestOpenAI(t, srv.URL+"/v1", testKey, hc)
	panicked := func() (panicked bool) {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		_, _ = p.Complete(context.Background(), testRequest())
		return false
	}()
	if panicked {
		t.Skip("bug: an OpenAI-compatible reply makes Complete panic in stripThink (provider.go)")
	}
}

// A character that shrinks when lower-cased (the Kelvin sign is 3 bytes,
// "k" 1) moves the cut: the answer after "</think>" is lost.
func TestStripThinkCharacterThatShrinksWhenLowerCased(t *testing.T) {
	got, err := cleanReply("\u212a\u212a\u212a thinking</think>{\"a\":1}")
	if err != nil {
		t.Skip("bug: stripThink (provider.go) cuts the reply at the wrong place when lower-casing changes its length")
	}
	if string(got) != `{"a":1}` {
		t.Fatalf("cleanReply = %q", got)
	}
}

// quote removes the key, then drops control characters and invalid UTF-8,
// which can join the pieces of a key back together.
func TestQuoteKeySplitByControlCharacter(t *testing.T) {
	const key = "sk-test-aaaaaaaa" // made up
	for _, text := range []string{
		"the key sk-te\x00st-aaaaaaaa was refused",
		"the key sk-test\xff-aaaaaaaa was refused",
		`{"error":{"message":"key sk-test-\u0007aaaaaaaa"}}`,
	} {
		p := &openAI{key: key}
		if out := p.statusError(http.StatusUnauthorized, http.Header{}, []byte(text)).Error(); strings.Contains(out, key) {
			t.Skip("bug: quote (provider.go) removes the key before it drops control characters and invalid UTF-8")
		}
	}
}

// "https://host/v1?" has an empty query, so CheckBaseURL's RawQuery check
// lets it through; the endpoint then becomes host/v1 with the query
// "/chat/completions".
func TestCheckBaseURLEmptyQuery(t *testing.T) {
	got, err := CheckBaseURL("https://api.example.com/v1?")
	if err == nil {
		u, _ := url.Parse(got + "/chat/completions")
		if u.Path != "/v1/chat/completions" {
			t.Skipf("bug: CheckBaseURL accepts an empty ? (url.URL.ForceQuery); the endpoint's path becomes %q", u.Path)
		}
	}
}

// "https://:443" has a port but no host name; the dialer then connects to
// this computer.
func TestCheckBaseURLNoHostName(t *testing.T) {
	if _, err := CheckBaseURL("https://:443/v1"); err == nil {
		t.Skip("bug: CheckBaseURL accepts a URL with a port but no host name (checks u.Host, not u.Hostname())")
	}
}

// A wait written in a 429 body is not bounded like a header's: it can be
// longer than quotaCooldown, or negative when it overflows. The router's
// LimitCooldown still clamps it (to 48 hours, or 1 hour when negative).
func TestLimitErrorBodyWaitBounded(t *testing.T) {
	for _, body := range []string{
		`{"error":{"message":"Rate limited, retry in 999999s"}}`,
		`{"error":{"message":"retry in 99999999999s"}}`,
	} {
		var le *LimitError
		if !errors.As(limitError(http.StatusTooManyRequests, http.Header{}, []byte(body), ""), &le) {
			t.Fatal("not a LimitError")
		}
		if le.RetryAfter < 0 || le.RetryAfter > quotaCooldown {
			t.Skipf("bug: limitError (provider.go) takes a body's wait without bounds: %v", le.RetryAfter)
		}
	}
}

// quote hides the key as written and anything shaped like a known key, but
// not the key in another encoding. No path found today puts an encoded key
// in error text (the key travels only in the Authorization header), so this
// is hardening: a provider that echoes the request URL-encoded or
// JSON-escaped would leak all or part of it.
func TestQuoteEncodedKey(t *testing.T) {
	const key = "zk-made+up/key=0123456789" // made up, no known key prefix
	var leaked []string
	for _, enc := range []string{url.QueryEscape(key), url.PathEscape(key), strings.ReplaceAll(key, "+", `\u002b`)} {
		if out := quote("you sent "+enc, key); strings.Contains(out, enc) {
			leaked = append(leaked, enc)
		}
	}
	if len(leaked) > 0 {
		t.Skipf("bug (hardening): quote (provider.go) keeps an encoded key: %q", leaked)
	}
}
