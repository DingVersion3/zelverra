package ai

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// UserAgent identifies Zelverra to model servers.
const UserAgent = "Zelverra/0.1 (+https://github.com/DingVersion3/zelverra)"

const (
	// cloudTimeout bounds one whole request to a cloud model.
	cloudTimeout = 120 * time.Second
	// localTimeout bounds one whole request to a model on the user's own
	// computer or network (IsLocal). Run on a CPU, a small model can take
	// several minutes on one long posting; it costs nothing to wait.
	localTimeout = 10 * time.Minute
	// connectTimeout bounds dialling and the TLS handshake.
	connectTimeout = 10 * time.Second
	// maxReplyBytes caps a reply body. A structured answer is a few KiB.
	maxReplyBytes = 4 << 20
	// maxRedirects is the most redirects one request may follow.
	maxRedirects = 3
)

// errReplyTooLarge is returned while reading a reply body past maxReplyBytes.
var errReplyTooLarge = fmt.Errorf("the reply is larger than %d MiB", maxReplyBytes>>20)

// NewHTTPClient returns the client every adapter shares:
//   - 10 seconds to connect and finish the TLS handshake (each adapter
//     bounds the whole request: see cloudTimeout and localTimeout);
//   - https only, except plain http to this computer (as CheckBaseURL
//     allows), checked on every request including each redirect;
//   - at most 3 redirects, never to another host and never from https to
//     http, so the API key is never sent anywhere else;
//   - reply bodies capped at 4 MiB.
//
// Unlike the job-source client, it may connect to private network
// addresses: a model server on the user's own network is expected.
func NewHTTPClient() *http.Client {
	return newHTTPClient(nil)
}

// newHTTPClient builds the client. roots, when not nil, replaces the system
// certificate pool; tests use it to trust an httptest TLS server.
func newHTTPClient(roots *x509.CertPool) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = dialLoopbackLocalhost((&net.Dialer{Timeout: connectTimeout, KeepAlive: 30 * time.Second}).DialContext)
	tr.TLSHandshakeTimeout = connectTimeout
	tr.ForceAttemptHTTP2 = true
	tr.MaxResponseHeaderBytes = 64 << 10
	tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}
	return &http.Client{
		Transport:     guardTransport{base: tr},
		CheckRedirect: checkRedirect,
	}
}

// guardTransport checks every request's address before it is sent and caps
// every reply body.
type guardTransport struct{ base http.RoundTripper }

func (g guardTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := checkRequestURL(req.URL); err != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}
	resp, err := g.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.Body != nil {
		resp.Body = &cappedBody{rc: resp.Body, r: io.LimitReader(resp.Body, maxReplyBytes+1)}
	}
	return resp, nil
}

// cappedBody reads at most maxReplyBytes, then fails with errReplyTooLarge.
type cappedBody struct {
	rc io.ReadCloser
	r  io.Reader
	n  int64
}

func (b *cappedBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	b.n += int64(n)
	if b.n > maxReplyBytes {
		return n - int(b.n-maxReplyBytes), errReplyTooLarge
	}
	return n, err
}

func (b *cappedBody) Close() error { return b.rc.Close() }

// checkRequestURL allows https anywhere and plain http only to this
// computer. The message names the host only.
func checkRequestURL(u *url.URL) error {
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if isLoopback(u.Hostname()) {
			return nil
		}
		return fmt.Errorf("refused a plain http request to %s: only a model on this computer may use http", u.Host)
	default:
		return fmt.Errorf("refused a %q request to %s: only https is allowed", u.Scheme, u.Host)
	}
}

// checkRedirect refuses more than maxRedirects redirects, a move to another
// host (the key would follow it) and a step down from https to http.
func checkRedirect(req *http.Request, via []*http.Request) error {
	from, to := via[len(via)-1].URL, req.URL
	switch {
	case len(via) > maxRedirects:
		return fmt.Errorf("too many redirects: %s redirected more than %d times", via[0].URL.Host, maxRedirects)
	case from.Scheme == "https" && to.Scheme != "https":
		return fmt.Errorf("%s redirected from https to %s on %s, which is not allowed", from.Host, to.Scheme, to.Host)
	case hostKey(via[0].URL) != hostKey(to):
		return fmt.Errorf("%s redirected to a different site (%s); refused so the API key does not go there", via[0].URL.Host, to.Host)
	}
	return checkRequestURL(to)
}

// hostKey is the lower-cased host and port of u, with the scheme's default
// port filled in.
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

// isTooLarge reports whether err comes from a reply over the size cap.
func isTooLarge(err error) bool { return errors.Is(err, errReplyTooLarge) }

type dialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// dialLoopbackLocalhost makes "localhost" always mean this computer. Plain
// http is allowed only to localhost; looked up through the hosts file or
// DNS, a broken setup could send that request, key and all, to another
// machine. It dials 127.0.0.1, then ::1, without a lookup.
func dialLoopbackLocalhost(dial dialFunc) dialFunc {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil || !strings.EqualFold(strings.TrimSuffix(host, "."), "localhost") {
			return dial(ctx, network, addr)
		}
		var firstErr error
		for _, ip := range []string{"127.0.0.1", "::1"} {
			c, err := dial(ctx, network, net.JoinHostPort(ip, port))
			if err == nil {
				return c, nil
			}
			if firstErr == nil {
				firstErr = err
			}
		}
		return nil, firstErr
	}
}
