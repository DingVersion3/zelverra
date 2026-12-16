package sources

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Feed reads any RSS 2.0, Atom or JSON Feed URL: the fallback for sources
// without a built-in adapter. Feeds are never complete, so a posting that
// drops out of a feed is not marked closed.
type Feed struct {
	c *Client
}

// NewFeed returns a feed adapter.
func NewFeed(c *Client) *Feed { return &Feed{c: c} }

func (f *Feed) Info() Info {
	return Info{
		Kind:        KindFeed,
		Label:       "Job feed",
		Description: "Any RSS, Atom or JSON feed of job postings, for sites without a built-in source.",
		Layer:       LayerFeed,
		Multiple:    true,
		ConfigFields: []Field{
			{Key: "url", Label: "Feed URL", Placeholder: "https://example.com/jobs.rss", Required: true},
			{Key: "company", Label: "Company name",
				Help: "Used when the feed doesn't name the company. Leave blank for feeds that list many companies."},
		},
		// A private feed's address can carry a token after "?".
		PrivateURLFields: []string{"url"},
	}
}

func (f *Feed) Validate(cfg Config) (Config, string, error) {
	cfg = cleanConfig(cfg)
	u, err := url.Parse(cfg["url"])
	if err != nil || u.Host == "" || u.User != nil {
		return nil, "", invalid("enter the feed's full URL, starting with https://")
	}
	if u.Scheme != "https" {
		// Content fetched over plain http can be altered on the way.
		return nil, "", invalid("Zelverra only reads feeds over https: use the feed's https:// address")
	}
	u.ForceQuery = false // a bare "?" adds nothing
	out := Config{"url": u.String()}
	name := u.Host
	if cfg["company"] != "" {
		out["company"] = cfg["company"]
		name = cfg["company"] + " feed"
	}
	return out, name, nil
}

func (f *Feed) Fetch(ctx context.Context, cfg Config, _ Credentials) (Result, error) {
	body, err := f.c.Get(ctx, cfg["url"], nil)
	if err != nil {
		return Result{}, fmt.Errorf("feed: %w", err)
	}
	items, feedTitle, err := parseFeed(body)
	if err != nil {
		return Result{}, fmt.Errorf("feed at %s: %w", hostOf(cfg["url"]), err)
	}
	ns := feedNamespace(cfg["url"])
	var res Result
	for _, it := range items {
		id := firstNonEmpty(it.id, it.link, it.title)
		if id == "" || it.title == "" {
			continue
		}
		title := strings.TrimSpace(HTMLToText(it.title))
		company := firstNonEmpty(cfg["company"], it.author)
		if company == "" {
			// Feeds that list many companies, like We Work Remotely, put the
			// company first: "Acme: Night Stocker".
			if co, rest, ok := strings.Cut(title, ": "); ok && len(co) <= 60 && rest != "" {
				company, title = strings.TrimSpace(co), strings.TrimSpace(rest)
			}
		}
		if company == "" {
			// "Springfield Jobs: openings near you" -> "Springfield Jobs"
			name, _, _ := strings.Cut(feedTitle, ":")
			company = firstNonEmpty(name, hostOf(cfg["url"]))
		}
		desc := it.text
		if it.html {
			desc = HTMLToText(desc)
		}
		res.Postings = append(res.Postings, Posting{
			Key:         fmt.Sprintf("%s:%s:%s", KindFeed, ns, id),
			Company:     company,
			Title:       title,
			WorkModes:   inferWorkModes(it.title),
			URL:         it.link,
			ApplyURL:    it.link,
			Description: tidy(desc),
			PostedAt:    it.published,
		})
	}
	return res, nil
}

// feedItem is one entry, whatever the feed format.
type feedItem struct {
	id, title, link, text, author string
	html                          bool
	published                     time.Time
}

// parseFeed reads JSON Feed, RSS 2.0 or Atom, and returns the feed's own
// title too.
func parseFeed(body []byte) ([]feedItem, string, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		return parseJSONFeed(trimmed)
	}
	var probe struct{ XMLName xml.Name }
	if err := xml.Unmarshal(trimmed, &probe); err != nil {
		return nil, "", fmt.Errorf("not an RSS, Atom or JSON feed: %w", err)
	}
	switch probe.XMLName.Local {
	case "rss":
		return parseRSS(trimmed)
	case "feed":
		return parseAtom(trimmed)
	}
	return nil, "", fmt.Errorf("not an RSS, Atom or JSON feed (root element <%s>)", probe.XMLName.Local)
}

func parseJSONFeed(body []byte) ([]feedItem, string, error) {
	var f struct {
		Title string `json:"title"`
		Items []struct {
			ID            json.RawMessage `json:"id"`
			URL           string          `json:"url"`
			Title         string          `json:"title"`
			ContentHTML   string          `json:"content_html"`
			ContentText   string          `json:"content_text"`
			Summary       string          `json:"summary"`
			DatePublished string          `json:"date_published"`
			Authors       []struct {
				Name string `json:"name"`
			} `json:"authors"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &f); err != nil {
		return nil, "", fmt.Errorf("read JSON feed: %w", err)
	}
	var out []feedItem
	for _, it := range f.Items {
		fi := feedItem{id: jsonFeedID(it.ID), title: it.Title, link: it.URL, published: parseTimeAny(it.DatePublished)}
		switch {
		case it.ContentText != "":
			fi.text = it.ContentText
		case it.ContentHTML != "":
			fi.text, fi.html = it.ContentHTML, true
		default:
			fi.text = it.Summary
		}
		if len(it.Authors) > 0 {
			fi.author = it.Authors[0].Name
		}
		out = append(out, fi)
	}
	return out, f.Title, nil
}

func parseRSS(body []byte) ([]feedItem, string, error) {
	var f struct {
		Channel struct {
			Title string `xml:"title"`
			Items []struct {
				Title       string `xml:"title"`
				Link        string `xml:"link"`
				GUID        string `xml:"guid"`
				Description string `xml:"description"`
				Content     string `xml:"http://purl.org/rss/1.0/modules/content/ encoded"`
				PubDate     string `xml:"pubDate"`
				Author      string `xml:"author"`
				Creator     string `xml:"http://purl.org/dc/elements/1.1/ creator"`
			} `xml:"item"`
		} `xml:"channel"`
	}
	if err := xml.Unmarshal(body, &f); err != nil {
		return nil, "", fmt.Errorf("read RSS feed: %w", err)
	}
	var out []feedItem
	for _, it := range f.Channel.Items {
		out = append(out, feedItem{
			id: strings.TrimSpace(it.GUID), title: it.Title, link: strings.TrimSpace(it.Link),
			text: firstNonEmpty(it.Content, it.Description), html: true,
			author: firstNonEmpty(it.Creator, it.Author), published: parseRSSTime(it.PubDate),
		})
	}
	return out, strings.TrimSpace(f.Channel.Title), nil
}

func parseAtom(body []byte) ([]feedItem, string, error) {
	type text struct {
		Type string `xml:"type,attr"`
		Body string `xml:",chardata"`
	}
	var f struct {
		Title   string `xml:"title"`
		Entries []struct {
			ID    string `xml:"id"`
			Title string `xml:"title"`
			Links []struct {
				Href string `xml:"href,attr"`
				Rel  string `xml:"rel,attr"`
			} `xml:"link"`
			Summary   text   `xml:"summary"`
			Content   text   `xml:"content"`
			Published string `xml:"published"`
			Updated   string `xml:"updated"`
			Author    struct {
				Name string `xml:"name"`
			} `xml:"author"`
		} `xml:"entry"`
	}
	if err := xml.Unmarshal(body, &f); err != nil {
		return nil, "", fmt.Errorf("read Atom feed: %w", err)
	}
	var out []feedItem
	for _, e := range f.Entries {
		link := ""
		for _, l := range e.Links {
			if l.Rel == "" || l.Rel == "alternate" {
				link = l.Href
				break
			}
		}
		body := e.Content
		if body.Body == "" {
			body = e.Summary
		}
		out = append(out, feedItem{
			id: strings.TrimSpace(e.ID), title: e.Title, link: link, text: body.Body,
			html: body.Type == "html" || body.Type == "xhtml", author: e.Author.Name,
			published: parseTimeAny(e.Published, e.Updated),
		})
	}
	return out, strings.TrimSpace(f.Title), nil
}

func parseRSSTime(s string) time.Time {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.RFC1123Z, time.RFC1123, "Mon, 2 Jan 2006 15:04:05 -0700", "Mon, 2 Jan 2006 15:04:05 MST", time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// feedNamespace keeps item ids from different feeds apart.
func feedNamespace(feedURL string) string {
	sum := sha256.Sum256([]byte(feedURL))
	return hex.EncodeToString(sum[:6])
}

func hostOf(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Host
	}
	return raw
}

// jsonFeedID reads a JSON Feed item id. The spec says it is a string, but
// some feeds send a number: that keeps its literal spelling, so 1.5e3 stays
// "1.5e3" and 12345678901234567 is not rounded into its neighbour's key.
// Anything else (null, a bool, an object or an array) counts as no id, and
// the item falls back to its link or title.
func jsonFeedID(raw json.RawMessage) string {
	v := bytes.TrimSpace(raw)
	if len(v) == 0 {
		return ""
	}
	switch c := v[0]; {
	case c == '"':
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			return ""
		}
		return strings.TrimSpace(s)
	case c == '-' || ('0' <= c && c <= '9'):
		return string(v)
	}
	return ""
}
