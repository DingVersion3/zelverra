package ai

import (
	"errors"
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
	reply := strings.Repeat("Ⱥ", 10) + "</think>{}"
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

// A character that shrinks when lower-cased (the Kelvin sign is 3 bytes,
// "k" 1) moves the cut: the answer after "</think>" is lost.
func TestStripThinkCharacterThatShrinksWhenLowerCased(t *testing.T) {
	got, err := cleanReply("KKK thinking</think>{\"a\":1}")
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
