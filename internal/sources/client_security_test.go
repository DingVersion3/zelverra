package sources

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

// countingServer starts a plain http server that counts requests and
// answers 200 with a small JSON body.
func countingServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

// trusting returns a TLS config that trusts srv's certificate.
func trusting(srv *httptest.Server) *tls.Config {
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	return &tls.Config{RootCAs: pool}
}

func TestRedirectWithHeadersToOtherHostRefused(t *testing.T) {
	other, otherHits := countingServer(t)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/steal?key=made-up", http.StatusFound)
	}))
	defer origin.Close()

	headers := map[string]string{
		"Authorization-Key": "made-up-key-123",
		"User-Agent":        "pat.example@example.test",
	}
	_, err := NewClientWithGap(0).Get(context.Background(), origin.URL+"/search?token=secret-q", headers)
	if err == nil {
		t.Fatal("cross-host redirect with headers was followed")
	}
	if !strings.Contains(err.Error(), "different site") {
		t.Errorf("error = %q, want it to say the redirect went to a different site", err)
	}
	for _, leak := range []string{"secret-q", "made-up", "made-up-key-123", "pat.example"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("error %q leaks %q", err, leak)
		}
	}
	if n := otherHits.Load(); n != 0 {
		t.Errorf("redirect target received %d requests, want 0", n)
	}
}

func TestRedirectWithoutHeadersToOtherHostFollowed(t *testing.T) {
	other, otherHits := countingServer(t)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/feed", http.StatusFound)
	}))
	defer origin.Close()

	if _, err := NewClientWithGap(0).Get(context.Background(), origin.URL+"/feed", nil); err != nil {
		t.Fatalf("cross-host redirect without caller headers: %v", err)
	}
	if n := otherHits.Load(); n != 1 {
		t.Errorf("redirect target received %d requests, want 1", n)
	}
}

func TestRedirectWithHeadersSameHostFollowed(t *testing.T) {
	var gotKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/old" {
			http.Redirect(w, r, "/new", http.StatusMovedPermanently)
			return
		}
		gotKey = r.Header.Get("Authorization-Key")
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	body, err := NewClientWithGap(0).Get(context.Background(), srv.URL+"/old", map[string]string{"Authorization-Key": "made-up-key-456"})
	if err != nil {
		t.Fatalf("same-host redirect with headers: %v", err)
	}
	if string(body) != `{"ok":true}` {
		t.Errorf("body = %q", body)
	}
	if gotKey != "made-up-key-456" {
		t.Errorf("same-host redirect target got key %q, want the caller's key", gotKey)
	}
}

// chainServer redirects /r/k to /r/k+1 until k reaches n, then answers 200.
func chainServer(t *testing.T, n int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		k, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/r/"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if k < n {
			http.Redirect(w, r, fmt.Sprintf("/r/%d", k+1), http.StatusFound)
			return
		}
		w.Write([]byte("done"))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestRedirectLimit(t *testing.T) {
	c := NewClientWithGap(0)
	if _, err := c.Get(context.Background(), chainServer(t, maxRedirects).URL+"/r/0", nil); err != nil {
		t.Fatalf("%d redirects should be followed: %v", maxRedirects, err)
	}
	_, err := c.Get(context.Background(), chainServer(t, maxRedirects+1).URL+"/r/0", nil)
	if err == nil {
		t.Fatalf("%d redirects were followed", maxRedirects+1)
	}
	if !strings.Contains(err.Error(), "too many redirects") {
		t.Errorf("error = %q, want it to say too many redirects", err)
	}
}

func TestNewClientRefusesHTTPURL(t *testing.T) {
	srv, hits := countingServer(t)
	_, err := NewClient().Get(context.Background(), srv.URL+"/jobs?api_key=made-up", nil)
	if err == nil {
		t.Fatal("NewClient fetched an http:// URL")
	}
	if !strings.Contains(err.Error(), "only https links can be fetched") {
		t.Errorf("error = %q, want it to say only https links can be fetched", err)
	}
	if strings.Contains(err.Error(), "made-up") {
		t.Errorf("error %q leaks the query string", err)
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("server received %d requests, want 0", n)
	}
}

func TestStrictClientRefusesLoopbackAddress(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte("ok"))
	}))
	defer srv.Close()

	// The same TLS trust without the address block succeeds, so the only
	// reason the strict client fails is the blocked address.
	if _, err := newClient(0, false, trusting(srv)).Get(context.Background(), srv.URL, nil); err != nil {
		t.Fatalf("permissive client with trusted cert: %v", err)
	}
	hits.Store(0)

	_, err := newClient(0, true, trusting(srv)).Get(context.Background(), srv.URL, nil)
	if err == nil {
		t.Fatal("strict client connected to 127.0.0.1")
	}
	if !strings.Contains(err.Error(), "local or private network address") {
		t.Errorf("error = %q, want it to name the blocked address", err)
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("server received %d requests, want 0", n)
	}
}

func TestStrictClientRefusesRedirectToHTTP(t *testing.T) {
	plain, plainHits := countingServer(t)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/x", http.StatusFound)
	}))
	defer srv.Close()

	// Run the redirect rules directly: a strict client cannot reach the
	// 127.0.0.1 test server at all.
	c := newClient(0, true, nil)
	from, _ := http.NewRequest(http.MethodGet, srv.URL, nil)
	to, _ := http.NewRequest(http.MethodGet, plain.URL+"/x?k=made-up", nil)
	err := c.checkRedirect(to, []*http.Request{from})
	if err == nil || !strings.Contains(err.Error(), "only https links can be fetched") {
		t.Errorf("strict redirect to http: err = %v, want only https refusal", err)
	}
	if err != nil && strings.Contains(err.Error(), "made-up") {
		t.Errorf("error %q leaks the query string", err)
	}
	if n := plainHits.Load(); n != 0 {
		t.Errorf("http server received %d requests, want 0", n)
	}
}

func TestDowngradeRedirectRefused(t *testing.T) {
	plain, plainHits := countingServer(t)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/feed?token=made-up", http.StatusFound)
	}))
	defer srv.Close()

	_, err := newClient(0, false, trusting(srv)).Get(context.Background(), srv.URL+"/feed", nil)
	if err == nil {
		t.Fatal("https to http redirect was followed")
	}
	if !strings.Contains(err.Error(), "from https to plain http") {
		t.Errorf("error = %q, want it to say https to http", err)
	}
	if strings.Contains(err.Error(), "made-up") {
		t.Errorf("error %q leaks the query string", err)
	}
	if n := plainHits.Load(); n != 0 {
		t.Errorf("http server received %d requests, want 0", n)
	}
}

func TestRedirectToOtherSchemeRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "ftp://files.example.test/jobs", http.StatusFound)
	}))
	defer srv.Close()

	_, err := NewClientWithGap(0).Get(context.Background(), srv.URL, nil)
	if err == nil || !strings.Contains(err.Error(), "cannot be fetched") {
		t.Errorf("redirect to ftp: err = %v, want a refusal", err)
	}
}

func TestBlockedAddr(t *testing.T) {
	cases := []struct {
		ip      string
		blocked bool
	}{
		// Public addresses are allowed.
		{"8.8.8.8", false},
		{"93.184.216.34", false},
		{"100.63.255.255", false},
		{"100.128.0.0", false},
		{"172.32.0.1", false},
		{"2606:4700:4700::1111", false},
		{"::ffff:8.8.8.8", false},
		// Loopback.
		{"127.0.0.1", true},
		{"127.8.9.10", true},
		{"::1", true},
		{"::ffff:127.0.0.1", true},
		// Private (RFC 1918 and fc00::/7).
		{"10.0.0.1", true},
		{"172.16.0.1", true},
		{"172.31.255.255", true},
		{"192.168.1.1", true},
		{"::ffff:192.168.0.1", true},
		{"fc00::1", true},
		{"fd12:3456::1", true},
		// Link-local, including cloud metadata.
		{"169.254.169.254", true},
		{"fe80::1", true},
		// Unspecified and 0.0.0.0/8.
		{"0.0.0.0", true},
		{"0.1.2.3", true},
		{"::", true},
		// Multicast and broadcast.
		{"224.0.0.1", true},
		{"239.255.255.250", true},
		{"255.255.255.255", true},
		{"ff02::1", true},
		{"ff0e::1", true},
		// Carrier-grade NAT.
		{"100.64.0.1", true},
		{"100.127.255.255", true},
	}
	for _, tc := range cases {
		ip := netip.MustParseAddr(tc.ip)
		if got := blockedAddr(ip); got != tc.blocked {
			t.Errorf("blockedAddr(%s) = %v, want %v", tc.ip, got, tc.blocked)
		}
	}
	if !blockedAddr(netip.Addr{}) {
		t.Error("blockedAddr(zero Addr) = false, want true")
	}
}

func TestRefuseBlockedAddress(t *testing.T) {
	if err := refuseBlockedAddress("tcp4", "93.184.216.34:443", nil); err != nil {
		t.Errorf("public address refused: %v", err)
	}
	if err := refuseBlockedAddress("tcp4", "127.0.0.1:8080", nil); err == nil {
		t.Error("loopback address allowed")
	}
	if err := refuseBlockedAddress("tcp6", "[fe80::1%eth0]:443", nil); err == nil {
		t.Error("link-local address with zone allowed")
	}
	if err := refuseBlockedAddress("tcp", "not-an-address", nil); err == nil {
		t.Error("unparseable address allowed")
	}
}
