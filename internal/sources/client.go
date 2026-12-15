package sources

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"time"
)

// UserAgent identifies Zelverra to the APIs it calls.
const UserAgent = "Zelverra/0.1 (+https://github.com/DingVersion3/zelverra)"

const maxBodyBytes = 20 << 20 // 20 MiB: large company boards run to a few MiB

// maxRedirects is the most redirects one request may follow.
const maxRedirects = 5

// Client is the HTTP client every adapter shares. It waits a minimum gap
// between requests to the same host, so polling never hammers an API.
type Client struct {
	hc     *http.Client
	minGap time.Duration
	// strict is set on the production client: only https links, and no
	// connections to local or private network addresses.
	strict bool

	mu   sync.Mutex
	next map[string]time.Time // host -> earliest time of the next request
}

// NewClient returns the production client: a 30 second timeout, a one
// second gap between requests to the same host, https links only, and no
// connections to loopback, private, link-local or other non-public
// addresses (checked when connecting, after DNS lookup). Redirects are
// limited as described on checkRedirect.
func NewClient() *Client {
	return newClient(time.Second, true, nil)
}

// NewClientWithGap returns a permissive client with a custom gap between
// requests to the same host. It is meant for tests and local use only: it
// allows plain http and connections to loopback and private addresses, so
// it can talk to httptest servers on 127.0.0.1. It still applies the
// redirect rules described on checkRedirect. Production code must use
// NewClient.
func NewClientWithGap(gap time.Duration) *Client {
	return newClient(gap, false, nil)
}

// newClient builds a client. tlsConfig, when not nil, replaces the
// transport's TLS settings; tests use it to trust an httptest TLS server.
func newClient(gap time.Duration, strict bool, tlsConfig *tls.Config) *Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ForceAttemptHTTP2 = true
	if strict {
		dialer := &net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
			Control:   refuseBlockedAddress,
		}
		tr.DialContext = dialer.DialContext
		// A proxy would make the dial-time address check meaningless (the
		// dial would go to the proxy, not the target), so the strict client
		// always connects directly.
		tr.Proxy = nil
	}
	if tlsConfig != nil {
		tr.TLSClientConfig = tlsConfig
	}
	c := &Client{
		minGap: gap,
		strict: strict,
		next:   map[string]time.Time{},
	}
	c.hc = &http.Client{
		Timeout:       30 * time.Second,
		Transport:     tr,
		CheckRedirect: c.checkRedirect,
	}
	return c
}

// callerHeadersKey marks a request whose caller passed its own headers
// (such as an API key or a User-Agent carrying the user's email).
type callerHeadersKey struct{}

// checkRedirect decides whether to follow a redirect. It refuses:
//   - links that are not http or https (and, on the strict client, not https);
//   - a step down from https to http;
//   - more than maxRedirects redirects;
//   - a move to a different host when the caller passed its own headers,
//     because Go forwards custom headers (such as Authorization-Key) and the
//     User-Agent to the new host.
//
// Error messages name hosts only, never query strings.
func (c *Client) checkRedirect(req *http.Request, via []*http.Request) error {
	from := via[len(via)-1].URL
	to := req.URL
	switch {
	case to.Scheme != "https" && to.Scheme != "http":
		return fmt.Errorf("%s redirected to a %q link, which cannot be fetched", from.Host, to.Scheme)
	case c.strict && to.Scheme != "https":
		return fmt.Errorf("only https links can be fetched: %s redirected to a plain http link on %s", from.Host, to.Host)
	case from.Scheme == "https" && to.Scheme == "http":
		return fmt.Errorf("%s redirected from https to plain http on %s, which is not allowed", from.Host, to.Host)
	case len(via) > maxRedirects:
		return fmt.Errorf("too many redirects: %s redirected more than %d times", via[0].URL.Host, maxRedirects)
	}
	orig := via[0]
	if has, _ := orig.Context().Value(callerHeadersKey{}).(bool); has && hostKey(orig.URL) != hostKey(to) {
		return fmt.Errorf("%s redirected to a different site (%s); refused so the key and details sent with the request do not go there", orig.URL.Host, to.Host)
	}
	return nil
}

// hostKey is the lower-cased host and port of u, with the scheme's default
// port filled in, so "example.com" and "example.com:443" compare equal.
func hostKey(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	return net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

// cgnat is the carrier-grade NAT range, 100.64.0.0/10.
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// thisNetwork is 0.0.0.0/8, which some systems route to the local machine.
var thisNetwork = netip.MustParsePrefix("0.0.0.0/8")

// blockedAddr reports whether connecting to ip must be refused: loopback,
// private (RFC 1918 and fc00::/7), link-local, unspecified, multicast,
// broadcast, 0.0.0.0/8 and carrier-grade NAT addresses. IPv4 addresses
// written as IPv6 (::ffff:a.b.c.d) are checked as IPv4.
func blockedAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	return !ip.IsValid() ||
		ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsUnspecified() ||
		ip == netip.AddrFrom4([4]byte{255, 255, 255, 255}) ||
		cgnat.Contains(ip) ||
		thisNetwork.Contains(ip)
}

// refuseBlockedAddress is a net.Dialer Control function. It runs after DNS
// lookup, just before connecting, so it also catches DNS rebinding.
func refuseBlockedAddress(network, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("refusing to connect to %q: not a plain IP address and port: %w", address, err)
	}
	if blockedAddr(ap.Addr()) {
		return fmt.Errorf("refusing to connect to %s: it is a local or private network address", ap.Addr().Unmap())
	}
	return nil
}

// HTTPError is a non-2xx response. Its message never includes the query
// string, which can carry API keys.
type HTTPError struct {
	Status int
	Host   string
	Path   string
}

func (e *HTTPError) Error() string {
	reason := ""
	switch {
	case e.Status == http.StatusUnauthorized || e.Status == http.StatusForbidden:
		reason = ": the source rejected the key or blocked the request"
	case e.Status == http.StatusNotFound:
		reason = ": not found, check the board name or URL"
	case e.Status == http.StatusTooManyRequests:
		reason = ": rate limited, will retry later"
	case e.Status >= 500:
		reason = ": the source's server had an error"
	}
	return fmt.Sprintf("%s%s returned HTTP %d%s", e.Host, e.Path, e.Status, reason)
}

// Get fetches rawURL and returns the body. headers may override the
// User-Agent. When headers is not empty, redirects to a different host are
// refused so those headers are never sent there.
func (c *Client) Get(ctx context.Context, rawURL string, headers map[string]string) ([]byte, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("parse URL: %w", err)
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, fmt.Errorf("only http and https URLs can be fetched, not %q", u.Scheme)
	}
	if c.strict && u.Scheme != "https" {
		return nil, fmt.Errorf("only https links can be fetched, not %s links (%s)", u.Scheme, u.Host)
	}
	if err := c.wait(ctx, u.Host); err != nil {
		return nil, err
	}
	if len(headers) > 0 {
		ctx = context.WithValue(ctx, callerHeadersKey{}, true)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, fmt.Errorf("build request to %s: %w", u.Host, err)
	}
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", "application/json, application/rss+xml, application/atom+xml, application/xml;q=0.9, */*;q=0.8")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		var uerr *url.Error
		if errors.As(err, &uerr) {
			// url.Error repeats the full URL, query string included.
			err = uerr.Err
		}
		return nil, fmt.Errorf("request to %s failed: %w", u.Host, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, &HTTPError{Status: resp.StatusCode, Host: u.Host, Path: u.Path}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read response from %s: %w", u.Host, err)
	}
	if len(body) > maxBodyBytes {
		return nil, fmt.Errorf("response from %s is larger than %d MiB", u.Host, maxBodyBytes>>20)
	}
	return body, nil
}

// GetJSON fetches rawURL and decodes its JSON body into out.
func (c *Client) GetJSON(ctx context.Context, rawURL string, headers map[string]string, out any) error {
	body, err := c.Get(ctx, rawURL, headers)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, out); err != nil {
		host := rawURL
		if u, perr := url.Parse(rawURL); perr == nil {
			host = u.Host + u.Path
		}
		return fmt.Errorf("%s sent a response in an unexpected format: %w", host, err)
	}
	return nil
}

// wait blocks until host may be called again, then books the next slot.
func (c *Client) wait(ctx context.Context, host string) error {
	c.mu.Lock()
	now := time.Now()
	at := c.next[host]
	if at.Before(now) {
		at = now
	}
	c.next[host] = at.Add(c.minGap)
	c.mu.Unlock()

	if d := time.Until(at); d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
	return nil
}
