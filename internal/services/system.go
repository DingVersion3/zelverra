package services

import (
	"context"
	"errors"
	"log"

	"github.com/DingVersion3/zelverra/internal/browser"
)

// SystemService does things on the user's computer outside the app window.
type SystemService struct {
	opener interface {
		Open(ctx context.Context, link string) error
	}
}

func NewSystemService() *SystemService {
	return &SystemService{opener: browser.Opener{}}
}

// OpenURL opens an https link in the user's default browser, never inside
// the app. It returns an error when the link is not https or no browser
// could be started.
func (s *SystemService) OpenURL(ctx context.Context, link string) error {
	if err := s.opener.Open(ctx, link); err != nil {
		if errors.Is(err, browser.ErrNotWeb) {
			return err
		}
		// Which openers failed and how; the link itself is not logged.
		log.Printf("open link: %v", errors.Unwrap(err))
		return errors.New("no browser could be opened: copy the link instead")
	}
	return nil
}
