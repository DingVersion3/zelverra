package services

import (
	"context"
	"errors"
	"testing"

	"github.com/DingVersion3/zelverra/internal/browser"
)

type stubOpener struct {
	err    error
	opened []string
}

func (s *stubOpener) Open(_ context.Context, link string) error {
	s.opened = append(s.opened, link)
	return s.err
}

func TestSystemServiceOpenURL(t *testing.T) {
	ctx := context.Background()
	o := &stubOpener{}
	s := &SystemService{opener: o}
	if err := s.OpenURL(ctx, "https://example.com/jobs/1"); err != nil || len(o.opened) != 1 {
		t.Errorf("err = %v, opened %v", err, o.opened)
	}

	// No browser: a plain error, not the openers' details.
	o.err = errors.New("open the link in a browser: xdg-open: exit status 3")
	if err := s.OpenURL(ctx, "https://example.com/jobs/1"); err == nil || err.Error() != "no browser could be opened: copy the link instead" {
		t.Errorf("no browser: err = %v", err)
	}

	// A link that is not https is refused as such, with the real opener.
	real := NewSystemService()
	if err := real.OpenURL(ctx, "file:///etc/passwd"); !errors.Is(err, browser.ErrNotWeb) {
		t.Errorf("file link: err = %v", err)
	}
}
