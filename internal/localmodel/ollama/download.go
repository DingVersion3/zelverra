package ollama

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Download errors. Each comes wrapped with the asset's name.
var (
	// ErrSizeMismatch means the server sent a file of the wrong size. The
	// partial file is deleted.
	ErrSizeMismatch = errors.New("the downloaded file has the wrong size")
	// ErrHashMismatch means the file's SHA-256 is not the one built into
	// Zelverra. The file is deleted and never run.
	ErrHashMismatch = errors.New("the downloaded file failed its SHA-256 check")
	// ErrDisallowedHost means the download led to a server other than
	// GitHub's release servers, or away from https.
	ErrDisallowedHost = errors.New("the download was sent to a server Zelverra does not trust")
	// ErrTooManyRedirects means the download was redirected more than
	// maxRedirects times.
	ErrTooManyRedirects = errors.New("the download was redirected too many times")
	// ErrDiskFull means the disk filled up while saving or unpacking.
	ErrDiskFull = errors.New("the disk is full")
	// ErrStalled means the server stopped sending data for idleTimeout.
	ErrStalled = errors.New("the download stalled")
)

// releaseHosts are the servers a release download may reach: github.com
// answers with a redirect to release-assets.githubusercontent.com (checked
// December 2026); objects.githubusercontent.com is the host GitHub used
// before that and may still hand out.
var releaseHosts = []string{
	"github.com",
	"release-assets.githubusercontent.com",
	"objects.githubusercontent.com",
}

const (
	maxRedirects = 5
	// idleTimeout fails a download that receives nothing for this long.
	// There is no whole-download timeout: a slow connection may take hours.
	idleTimeout      = 60 * time.Second
	progressInterval = 100 * time.Millisecond
	userAgent        = "Zelverra"
)

// downloader fetches release assets over https from allowed hosts.
type downloader struct {
	client *http.Client
	hosts  []string
	idle   time.Duration
}

func newDownloader(hosts []string, tlsConfig *tls.Config) *downloader {
	d := &downloader{hosts: hosts, idle: idleTimeout}
	if tlsConfig == nil {
		tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig:       tlsConfig,
		TLSHandshakeTimeout:   20 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		ExpectContinueTimeout: time.Second,
		IdleConnTimeout:       90 * time.Second,
		ForceAttemptHTTP2:     true,
	}
	d.client = &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return ErrTooManyRedirects
			}
			return d.checkURL(req.URL)
		},
	}
	return d
}

// checkURL allows only https to the downloader's hosts.
func (d *downloader) checkURL(u *url.URL) error {
	if u.Scheme != "https" || u.User != nil {
		return ErrDisallowedHost
	}
	host := strings.ToLower(u.Hostname())
	for _, h := range d.hosts {
		if host == h {
			return nil
		}
	}
	return ErrDisallowedHost
}

// fetch downloads rawURL into part, checks its size and SHA-256 against
// want, and reports progress as bytes done of want.Size. If part already
// holds the start of the file (an earlier download that lost its
// connection), fetch hashes that and asks the server for the rest.
//
// A wrong size or hash deletes part. So does a cancelled context or a full
// disk; a network error keeps it, so the next try can resume.
func (d *downloader) fetch(ctx context.Context, rawURL string, want Asset, part string, progress func(done, total int64)) (err error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("parse download address: %w", err)
	}
	if err := d.checkURL(u); err != nil {
		return err
	}
	f, err := os.OpenFile(part, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("open download file: %w", diskErr(err))
	}
	discard := false
	defer func() {
		if cerr := f.Close(); cerr != nil && err == nil {
			err = fmt.Errorf("close download file: %w", diskErr(cerr))
		}
		if err != nil && (discard || ctx.Err() != nil || errors.Is(err, ErrDiskFull)) {
			_ = os.Remove(part)
		}
	}()

	h := sha256.New()
	offset, err := resumeOffset(ctx, f, h, want.Size)
	if err != nil {
		return err
	}
	if offset == want.Size {
		if got := hex.EncodeToString(h.Sum(nil)); got != want.SHA256 {
			discard = true
			return ErrHashMismatch
		}
		report(progress, want.Size, want.Size)
		return nil
	}

	// reqCtx also ends when the body stalls; ctx stays the caller's, so
	// the cleanup above can tell a cancel from a network problem.
	reqCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, u.String(), nil)
	if err != nil {
		return fmt.Errorf("build download request: %w", err)
	}
	req.Header.Set("User-Agent", userAgent)
	if offset > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(offset, 10)+"-")
	}
	resp, err := d.client.Do(req)
	if err != nil {
		if errors.Is(err, ErrDisallowedHost) || errors.Is(err, ErrTooManyRedirects) {
			discard = true
		}
		return fmt.Errorf("download: %w", err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusPartialContent && offset > 0:
		if start, total, ok := parseContentRange(resp.Header.Get("Content-Range")); !ok || start != offset || total != want.Size {
			discard = true
			return ErrSizeMismatch
		}
	case resp.StatusCode == http.StatusOK:
		// A server that ignores Range sends the whole file again.
		if offset > 0 {
			if err := f.Truncate(0); err != nil {
				return fmt.Errorf("restart download: %w", diskErr(err))
			}
			offset = 0
			h.Reset()
		}
		if resp.ContentLength >= 0 && resp.ContentLength != want.Size {
			discard = true
			return ErrSizeMismatch
		}
	default:
		if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
			discard = true
		}
		return fmt.Errorf("download: the server answered %s", resp.Status)
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return fmt.Errorf("seek download file: %w", err)
	}

	body := &idleReader{r: resp.Body, timer: time.AfterFunc(d.idle, func() { cancel(ErrStalled) }), idle: d.idle}
	defer body.timer.Stop()
	w := &progressWriter{w: io.MultiWriter(f, h), done: offset, total: want.Size, fn: progress}
	// One byte more than expected shows a file that is too long.
	n, err := io.Copy(w, io.LimitReader(body, want.Size-offset+1))
	if err != nil {
		if cause := context.Cause(reqCtx); errors.Is(cause, ErrStalled) {
			return fmt.Errorf("download: %w", ErrStalled)
		}
		return fmt.Errorf("download: %w", diskErr(err))
	}
	if offset+n != want.Size {
		discard = true
		return ErrSizeMismatch
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want.SHA256 {
		discard = true
		return ErrHashMismatch
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("save download file: %w", diskErr(err))
	}
	report(progress, want.Size, want.Size)
	return nil
}

// resumeOffset hashes what f already holds and returns its length. A file
// longer than the asset is truncated and started again.
func resumeOffset(ctx context.Context, f *os.File, h hash.Hash, size int64) (int64, error) {
	info, err := f.Stat()
	if err != nil {
		return 0, fmt.Errorf("check download file: %w", err)
	}
	n := info.Size()
	if n > size {
		if err := f.Truncate(0); err != nil {
			return 0, fmt.Errorf("restart download: %w", diskErr(err))
		}
		return 0, nil
	}
	if n == 0 {
		return 0, nil
	}
	if _, err := io.Copy(h, &ctxReader{ctx: ctx, r: io.LimitReader(f, n)}); err != nil {
		return 0, fmt.Errorf("check partial download: %w", err)
	}
	return n, nil
}

// parseContentRange reads "bytes start-end/total".
func parseContentRange(v string) (start, total int64, ok bool) {
	rest, found := strings.CutPrefix(v, "bytes ")
	if !found {
		return 0, 0, false
	}
	span, totalStr, found := strings.Cut(rest, "/")
	if !found {
		return 0, 0, false
	}
	startStr, _, found := strings.Cut(span, "-")
	if !found {
		return 0, 0, false
	}
	start, err1 := strconv.ParseInt(startStr, 10, 64)
	total, err2 := strconv.ParseInt(totalStr, 10, 64)
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return start, total, true
}

// idleReader resets timer on every read, so the request is cancelled only
// when no data arrives for idle.
type idleReader struct {
	r     io.Reader
	timer *time.Timer
	idle  time.Duration
}

func (r *idleReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if n > 0 {
		r.timer.Reset(r.idle)
	}
	return n, err
}

// progressWriter reports bytes written at most every progressInterval.
type progressWriter struct {
	w           io.Writer
	done, total int64
	fn          func(done, total int64)
	last        time.Time
}

func (p *progressWriter) Write(b []byte) (int, error) {
	n, err := p.w.Write(b)
	p.done += int64(n)
	if p.fn != nil && time.Since(p.last) >= progressInterval {
		p.last = time.Now()
		p.fn(p.done, p.total)
	}
	return n, err
}

func report(fn func(done, total int64), done, total int64) {
	if fn != nil {
		fn(done, total)
	}
}

// ctxReader stops reading once ctx is done.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *ctxReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// diskErr marks an out-of-space error with ErrDiskFull.
func diskErr(err error) error {
	if err != nil && isDiskFull(err) && !errors.Is(err, ErrDiskFull) {
		return fmt.Errorf("%w: %w", ErrDiskFull, err)
	}
	return err
}
