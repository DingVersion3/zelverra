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
// SmartRecruiters. A board or job that is "." or "..", even escaped as
// "%2e%2e", is refused: url.PathEscape leaves dots alone, so it would walk up
// the board's API path.
func parseBoardLink(u *url.URL) (boardLink, bool) {
	bl, ok := matchBoardLink(u)
	if !ok || dotSegment(bl.board) || dotSegment(bl.job) {
		return boardLink{}, false
	}
	return bl, true
}

// dotSegment reports whether a path segment is "." or "..".
func dotSegment(s string) bool {
	return s == "." || s == ".."
}

// matchBoardLink reads the board and job out of a link on a known board.
func matchBoardLink(u *url.URL) (boardLink, bool) {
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
// http:// links are upgraded to https://, like a browser's HTTPS-only mode.
func NormalizeLink(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return nil, fmt.Errorf("%w: enter a full link starting with https://", ErrInvalidConfig)
	}
	u.Scheme = "https"
	u.Fragment = ""
	return u, nil
}

// SafeLink returns raw as an https link that is safe to open in the user's
// browser, or "" if it is not a web link. Links come from third-party sources:
// a hostile feed could send search-ms:, smb:, file: or other schemes that
// make the operating system open an attacker's share or run a program. Plain
// http links are upgraded to https, so the app never opens an insecure page.
func SafeLink(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil || u.Opaque != "" {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "https", "http":
		u.Scheme = "https"
		return u.String()
	}
	return ""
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
