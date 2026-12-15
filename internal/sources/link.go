package sources

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// ErrLinkNotRecognized means a pasted link is not on a job board Zelverra can
// read through a public API. The posting is still tracked, with the title and
// company the user types.
var ErrLinkNotRecognized = errors.New("link is not on a supported job board")

// boardLink is a pasted link on a known board.
type boardLink struct {
	kind  Kind
	board string
	job   string
}

// parseBoardLink recognizes job links on Greenhouse, Lever, Ashby and
// SmartRecruiters.
func parseBoardLink(u *url.URL) (boardLink, bool) {
	host := strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
	parts := strings.FieldsFunc(u.Path, func(r rune) bool { return r == '/' })
	switch host {
	case "boards.greenhouse.io", "job-boards.greenhouse.io", "job-boards.eu.greenhouse.io":
		// /<board>/jobs/<id>
		if len(parts) >= 3 && parts[1] == "jobs" {
			return boardLink{KindGreenhouse, parts[0], parts[2]}, true
		}
	case "jobs.lever.co":
		// /<company>/<id>[/apply]
		if len(parts) >= 2 {
			return boardLink{KindLever, parts[0], parts[1]}, true
		}
	case "jobs.smartrecruiters.com":
		// /<company ID>/<id>-<title slug>
		if len(parts) >= 2 {
			id, _, _ := strings.Cut(parts[1], "-")
			if id != "" {
				return boardLink{KindSmartRecruiters, parts[0], id}, true
			}
		}
	case "jobs.ashbyhq.com":
		// /<board>/<id>[/application]
		if len(parts) >= 2 {
			return boardLink{KindAshby, parts[0], parts[1]}, true
		}
	}
	return boardLink{}, false
}

// NormalizeLink checks a pasted link and returns it without its fragment.
func NormalizeLink(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("%w: enter a full link starting with https://", ErrInvalidConfig)
	}
	u.Fragment = ""
	return u, nil
}

// LinkKey is the identity of a pasted link that is not on a known board.
func LinkKey(u *url.URL) string {
	return fmt.Sprintf("%s:%s", KindLink, u.String())
}

// oneFetcher fetches a single posting from a board.
type oneFetcher interface {
	FetchOne(ctx context.Context, board, jobID string) (Posting, error)
}

// ResolveLink fetches a pasted link through its board's public API. It
// returns ErrLinkNotRecognized for any other site: those pages are never
// scraped.
func (r *Registry) ResolveLink(ctx context.Context, u *url.URL) (Posting, error) {
	bl, ok := parseBoardLink(u)
	if !ok {
		return Posting{}, ErrLinkNotRecognized
	}
	a, ok := r.adapters[bl.kind]
	if !ok {
		return Posting{}, ErrLinkNotRecognized
	}
	f, ok := a.(oneFetcher)
	if !ok {
		return Posting{}, ErrLinkNotRecognized
	}
	p, err := f.FetchOne(ctx, bl.board, bl.job)
	if err != nil {
		return Posting{}, err
	}
	return p, nil
}
