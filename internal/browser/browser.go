// Package browser opens web links in the user's own browser and says when
// it could not.
package browser

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// ErrNotWeb is returned for a link that is not an https address.
var ErrNotWeb = errors.New("only https links can be opened")

// settle is how long an opener has to fail before it counts as working:
// an opener that hands the link off exits at once, and one that runs the
// browser itself keeps running.
const settle = 3 * time.Second

// Opener opens links. Its fields are for tests; the zero value is ready.
type Opener struct {
	// GOOS and WSL default to the running system.
	GOOS string
	WSL  *bool
	// Start runs a command; it defaults to exec.CommandContext.
	Start func(ctx context.Context, name string, args ...string) *exec.Cmd
	// Settle defaults to three seconds.
	Settle time.Duration
}

// Check returns the link as https, or ErrNotWeb.
func Check(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil {
		return "", ErrNotWeb
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
	case "http":
		u.Scheme = "https"
	default:
		return "", ErrNotWeb
	}
	return u.String(), nil
}

// Open opens an https link in the browser, trying each way this system
// has in turn, and returns an error if none of them worked.
func (o Opener) Open(ctx context.Context, raw string) error {
	link, err := Check(raw)
	if err != nil {
		return err
	}
	var errs []error
	for _, c := range o.commands(link) {
		err := o.run(ctx, c[0], c[1:]...)
		if err == nil {
			return nil
		}
		errs = append(errs, fmt.Errorf("%s: %w", c[0], err))
	}
	return fmt.Errorf("open the link in a browser: %w", errors.Join(errs...))
}

// commands lists the ways to open a link, best first. The link is always a
// single argument: no shell reads it.
func (o Opener) commands(link string) [][]string {
	switch o.goos() {
	case "windows":
		return [][]string{{"rundll32", "url.dll,FileProtocolHandler", link}}
	case "darwin":
		return [][]string{{"open", link}}
	}
	var out [][]string
	if o.wsl() {
		// Linux inside Windows usually has no browser of its own: give the
		// link to Windows' default browser.
		out = append(out, []string{"wslview", link}, []string{"rundll32.exe", "url.dll,FileProtocolHandler", link})
	}
	return append(out, []string{"xdg-open", link})
}

// run starts an opener and waits up to Settle for it to fail.
func (o Opener) run(ctx context.Context, name string, args ...string) error {
	if _, err := exec.LookPath(name); err != nil {
		return errors.New("not installed")
	}
	start := o.Start
	if start == nil {
		start = exec.CommandContext
	}
	// The browser outlives this call, so it must not be tied to ctx.
	cmd := start(context.WithoutCancel(ctx), name, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	wait := o.Settle
	if wait == 0 {
		wait = settle
	}
	select {
	case err := <-done:
		return err
	case <-time.After(wait):
		return nil
	case <-ctx.Done():
		return nil
	}
}

func (o Opener) goos() string {
	if o.GOOS != "" {
		return o.GOOS
	}
	return runtime.GOOS
}

func (o Opener) wsl() bool {
	if o.WSL != nil {
		return *o.WSL
	}
	if os.Getenv("WSL_DISTRO_NAME") != "" {
		return true
	}
	_, err := os.Stat("/proc/sys/fs/binfmt_misc/WSLInterop")
	return err == nil
}
