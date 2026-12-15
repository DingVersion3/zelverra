package sources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// UserAgent identifies Zelverra to the APIs it calls.
const UserAgent = "Zelverra/0.1 (+https://github.com/DingVersion3/zelverra)"

const maxBodyBytes = 20 << 20 // 20 MiB: large company boards run to a few MiB

// Client is the HTTP client every adapter shares. It waits a minimum gap
// between requests to the same host, so polling never hammers an API.
type Client struct {
	hc     *http.Client
	minGap time.Duration

	mu   sync.Mutex
	next map[string]time.Time // host -> earliest time of the next request
}

// NewClient returns a client with a 30 second timeout and a one second gap
// between requests to the same host.
func NewClient() *Client {
	return NewClientWithGap(time.Second)
}

// NewClientWithGap returns a client with a custom gap between requests to
// the same host. Tests use a zero gap.
func NewClientWithGap(gap time.Duration) *Client {
	return &Client{
		hc:     &http.Client{Timeout: 30 * time.Second},
		minGap: gap,
		next:   map[string]time.Time{},
	}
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
// User-Agent.
func (c *Client) Get(ctx context.Context, rawURL string, headers map[string]string) ([]byte, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("parse URL: %w", err)
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, fmt.Errorf("only http and https URLs can be fetched, not %q", u.Scheme)
	}
	if err := c.wait(ctx, u.Host); err != nil {
		return nil, err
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
