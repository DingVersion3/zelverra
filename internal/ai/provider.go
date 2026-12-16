package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// quotaCooldown is how long a slot rests when its quota or credits are used
// up: they rarely come back within the day.
const quotaCooldown = 24 * time.Hour

// maxQuoteBytes caps how much of a provider's error text an error quotes.
const maxQuoteBytes = 300

// NewProvider returns the adapter for one slot. hc is the shared client from
// NewHTTPClient; nil builds a new one.
func NewProvider(cfg SlotConfig, hc *http.Client) (Provider, error) {
	if hc == nil {
		hc = NewHTTPClient()
	}
	if strings.TrimSpace(cfg.Model) == "" {
		return nil, &ConfigError{Err: errors.New("enter the model's name")}
	}
	switch cfg.Adapter {
	case AdapterOpenAI:
		return newOpenAI(cfg, hc)
	case AdapterAnthropic:
		return newAnthropic(cfg, hc)
	default:
		return nil, &ConfigError{Err: fmt.Errorf("unknown provider type %q", cfg.Adapter)}
	}
}

// keyLike matches strings shaped like API keys, so a key the provider
// echoes back is hidden even when it is not this slot's.
var keyLike = regexp.MustCompile(`\b(sk|pk|rk|xai|gsk|csk|sk-ant|sk-or)[-_][A-Za-z0-9_\-]{8,}|\bAIza[0-9A-Za-z_\-]{20,}|(?i:bearer)\s+[A-Za-z0-9._\-]{8,}`)

// quote returns provider text safe to put in an error: the key removed,
// control characters dropped, and at most maxQuoteBytes long.
func quote(text, key string) string {
	text = redactKey(text, key, "[redacted]")
	text = keyLike.ReplaceAllString(text, "[redacted]")
	text = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) || r == utf8.RuneError {
			return -1
		}
		return r
	}, text)
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > maxQuoteBytes {
		cut := maxQuoteBytes
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		text = text[:cut] + "…"
	}
	return text
}

// keyRun is the shortest run of a key's characters that redactKey hides:
// long enough not to hide ordinary words, short enough to catch a key the
// server cut short.
const keyRun = 12

// redactKey hides key in text, also when the server echoed it in another
// case, cut short, or with invisible characters between its letters: any
// run of keyRun or more of the key's characters (ignoring case) becomes
// mask. Invisible format characters are dropped from the text first.
func redactKey(text, key, mask string) string {
	if strings.TrimSpace(key) == "" {
		return text
	}
	// Characters that show nothing could split the key; drop them
	// first, so the pieces can't join up again later.
	text = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) || r == utf8.RuneError ||
			(unicode.IsControl(r) && r != '\n' && r != '\t') {
			return -1
		}
		return r
	}, text)
	lk := []rune(strings.ToLower(key))
	if len(lk) < keyRun {
		return regexp.MustCompile(`(?i)`+regexp.QuoteMeta(key)).ReplaceAllLiteralString(text, mask)
	}
	windows := make(map[string]bool, len(lk))
	for i := 0; i+keyRun <= len(lk); i++ {
		windows[string(lk[i:i+keyRun])] = true
	}
	rs := []rune(text)
	lower := []rune(strings.ToLower(text))
	if len(lower) != len(rs) {
		lower = rs // a case change altered the length: compare as is
	}
	hide := make([]bool, len(rs))
	for i := 0; i+keyRun <= len(lower); i++ {
		if windows[string(lower[i:i+keyRun])] {
			for j := i; j < i+keyRun; j++ {
				hide[j] = true
			}
		}
	}
	var b strings.Builder
	for i := 0; i < len(rs); i++ {
		if !hide[i] {
			b.WriteRune(rs[i])
			continue
		}
		b.WriteString(mask)
		for i+1 < len(rs) && hide[i+1] {
			i++
		}
	}
	return b.String()
}

// redactErr returns err's text with the key removed, as a new error.
func redactErr(err error, key string) error {
	return errors.New(quote(err.Error(), key))
}

// errorText pulls the human-readable message out of an error body: the
// usual {"error":{"message":...}}, {"error":"..."}, {"message":...} or
// {"detail":...} shapes, else the raw body.
func errorText(body []byte) string {
	var v struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
		Detail  json.RawMessage `json:"detail"`
	}
	if json.Unmarshal(body, &v) == nil {
		var s string
		if json.Unmarshal(v.Error, &s) == nil && s != "" {
			return s
		}
		var obj struct {
			Message string          `json:"message"`
			Code    json.RawMessage `json:"code"`
		}
		if json.Unmarshal(v.Error, &obj) == nil && obj.Message != "" {
			return obj.Message
		}
		if v.Message != "" {
			return v.Message
		}
		if json.Unmarshal(v.Detail, &s) == nil && s != "" {
			return s
		}
	}
	return string(body)
}

// retryHint reads how long the provider asks the caller to wait: the
// largest of Retry-After (seconds or an HTTP date) and OpenAI's
// x-ratelimit-reset-requests / -tokens (durations such as "1s" or "6m0s").
// Zero means no hint.
func retryHint(h http.Header, now time.Time) time.Duration {
	var best time.Duration
	keep := func(d time.Duration) {
		if d > best {
			best = d
		}
	}
	if v := strings.TrimSpace(h.Get("Retry-After")); v != "" {
		if secs, err := strconv.ParseFloat(v, 64); err == nil && secs > 0 {
			keep(time.Duration(secs * float64(time.Second)))
		} else if t, err := http.ParseTime(v); err == nil {
			keep(t.Sub(now))
		}
	}
	for _, name := range []string{"x-ratelimit-reset-requests", "x-ratelimit-reset-tokens"} {
		if d, err := time.ParseDuration(strings.TrimSpace(h.Get(name))); err == nil {
			keep(d)
		}
	}
	if best > quotaCooldown {
		best = quotaCooldown
	}
	return best.Round(time.Second)
}

// bodyRetry finds a wait the provider wrote in the body ("retry in 41.2s",
// "retryDelay": "41s"), as Gemini does.
var bodyRetry = regexp.MustCompile(`(?i)(?:retry in|retrydelay"?\s*:\s*")\s*([0-9]+(?:\.[0-9]+)?)\s*s`)

// quotaSpent reports whether a limit error's body (message and code) says
// the account's quota or credits are used up, as opposed to a per-minute
// rate limit. hinted says the provider gave a wait time; "quota" alone is
// then a rate limit (Gemini words its per-minute limits that way).
func quotaSpent(text string, hinted bool) bool {
	t := strings.ToLower(text)
	for _, s := range []string{"insufficient_quota", "credit", "insufficient balance", "insufficient_balance", "spend limit", "spend_limit"} {
		if strings.Contains(t, s) {
			return true
		}
	}
	return !hinted && strings.Contains(t, "quota")
}

// limitError builds the LimitError for a 429 or 402 reply.
func limitError(status int, h http.Header, body []byte, key string) error {
	text := errorText(body)
	wait := retryHint(h, time.Now())
	if wait == 0 {
		if m := bodyRetry.FindSubmatch(body); m != nil {
			if secs, err := strconv.ParseFloat(string(m[1]), 64); err == nil {
				// Bounded like a header's wait; a huge number would
				// overflow.
				wait = time.Duration(min(max(secs, 0), quotaCooldown.Seconds()) * float64(time.Second)).Round(time.Second)
			}
		}
	}
	if status == http.StatusPaymentRequired || quotaSpent(string(body), wait > 0) {
		wait = quotaCooldown
	}
	return &LimitError{RetryAfter: wait, Err: fmt.Errorf("HTTP %d: %s", status, quote(text, key))}
}

// cleanReply turns a model's text into one JSON object: it drops <think>
// blocks and a surrounding Markdown code fence, then checks that what is
// left is exactly one JSON object.
func cleanReply(text string) (json.RawMessage, error) {
	text = stripThink(text)
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "```") {
		if nl := strings.IndexByte(text, '\n'); nl >= 0 {
			text = text[nl+1:]
		} else {
			text = strings.TrimPrefix(text, "```")
		}
		text = strings.TrimSpace(text)
		text = strings.TrimSpace(strings.TrimSuffix(text, "```"))
	}
	if text == "" {
		return nil, errors.New("the reply was empty")
	}
	if text[0] != '{' || !json.Valid([]byte(text)) {
		return nil, errors.New("the reply was not a single JSON object")
	}
	return json.RawMessage(bytes.Clone([]byte(text))), nil
}

var thinkBlock = regexp.MustCompile(`(?is)<think>.*?</think>`)

// stripThink removes reasoning blocks some models (Qwen3, DeepSeek R1) put
// before their answer. When the opening tag was part of the prompt
// template, only the closing tag appears, so everything up to it goes too.
//
// The cut is found in text itself, not in a lower-cased copy: lower-casing
// changes some characters' byte length, and an offset from the copy could
// cut in the wrong place or past the end.
func stripThink(text string) string {
	text = thinkBlock.ReplaceAllString(text, "")
	return upToThinkEnd.ReplaceAllString(text, "")
}

// upToThinkEnd matches everything up to the last closing think tag.
var upToThinkEnd = regexp.MustCompile(`(?is)^.*</think>`)

// transportError classifies an error from sending a request or reading its
// reply. The caller's own cancellation is returned as is, so the router
// does not hold it against the slot.
func transportError(ctx context.Context, err error, key string) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return fmt.Errorf("the request was cancelled: %w", ctx.Err())
	}
	if isTooLarge(err) {
		return &OutputError{Err: errReplyTooLarge}
	}
	return &UnavailableError{Err: redactErr(err, key)}
}
