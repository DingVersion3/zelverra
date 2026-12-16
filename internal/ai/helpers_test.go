package ai

import (
	"crypto/x509"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

// Made-up keys: never a real one.
const (
	testKey      = "sk-test-123"
	testLongKey  = "sk-test-aaaaaaaaaaaaaaaaaaaa"
	testSchemaJS = `{"type":"object","properties":{"title":{"type":"string"}},"required":["title"],"additionalProperties":false}`
)

func testRequest() Request {
	return Request{
		System:     "You read job postings.",
		Prompt:     "Posting: Made-up Corp is hiring a pretend engineer.",
		SchemaName: "posting_facts",
		Schema:     []byte(testSchemaJS),
		MaxTokens:  2000,
	}
}

// tlsServer starts an httptest TLS server and returns it with a production
// client that trusts its certificate (and nothing weaker).
func tlsServer(t *testing.T, h http.Handler) (*httptest.Server, *http.Client) {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	return srv, newHTTPClient(pool)
}

// kindOf names the error kind of err, for table tests.
func kindOf(err error) string {
	var (
		le *LimitError
		ae *AuthError
		ue *UnavailableError
		oe *OutputError
		ce *ConfigError
		re *RejectedError
	)
	switch {
	case err == nil:
		return "nil"
	case errors.As(err, &le):
		return "limit"
	case errors.As(err, &ae):
		return "auth"
	case errors.As(err, &ue):
		return "unavailable"
	case errors.As(err, &oe):
		return "output"
	case errors.As(err, &ce):
		return "config"
	case errors.As(err, &re):
		return "rejected"
	default:
		return "other"
	}
}

func retryAfter(err error) time.Duration {
	var le *LimitError
	if errors.As(err, &le) {
		return le.RetryAfter
	}
	return -1
}

func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
