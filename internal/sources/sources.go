// Package sources holds the source adapters: one per place postings come
// from. Each adapter turns its source's format into the one Posting model, so
// nothing downstream cares where a job came from.
//
// Adapters call public APIs only: no logins, no scraping, no LinkedIn or
// Indeed. Adding or removing a source never touches the rest of the app.
package sources

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Kind names an adapter.
type Kind string

const (
	KindGreenhouse      Kind = "greenhouse"
	KindLever           Kind = "lever"
	KindAshby           Kind = "ashby"
	KindSmartRecruiters Kind = "smartrecruiters"
	KindUSAJobs         Kind = "usajobs"
	KindFeed            Kind = "feed"
	// KindLink is the manual-link source: postings the user pasted. It is
	// never polled.
	KindLink Kind = "link"
)

// Layer groups sources the way the Sources screen shows them.
type Layer string

const (
	LayerBoard      Layer = "board"      // a company's own job board
	LayerAggregator Layer = "aggregator" // one search across many companies
	LayerFeed       Layer = "feed"       // any JSON or RSS feed
)

// WorkMode is where the work happens. A posting can have several.
type WorkMode string

const (
	WorkModeRemote WorkMode = "remote"
	WorkModeHybrid WorkMode = "hybrid"
	WorkModeOnsite WorkMode = "onsite"
)

// Posting is one job as a source returned it, already normalized.
type Posting struct {
	// Key identifies the posting across polls and sources, for example
	// "greenhouse:gitlab:4821733". The same job reached through a board and
	// through a pasted link has the same key.
	Key       string
	Company   string
	Title     string
	Locations []string
	WorkModes []WorkMode
	// Salary is display text, for example "$120,000 – $150,000 a year".
	Salary   string
	URL      string
	ApplyURL string
	// Description is the posting's plain text.
	Description string
	// PostedAt is when the source says it was published; zero if unknown.
	PostedAt time.Time
	// Partial means the adapter saw this posting in a list but did not
	// fetch its details, because it is already stored with the same title.
	// The store keeps the content it has and only records the sighting.
	Partial bool
}

// Result is what one fetch returned.
type Result struct {
	Postings []Posting
	// Complete is true when Postings is the source's whole list (a company
	// board), so a posting missing from it has closed. Searches and feeds
	// are never complete.
	Complete bool
	// More is true when the source has postings left to read that the
	// adapter skipped to stay polite; the poller checks again soon.
	More bool
}

// Known reports the stored title of a posting by key, and whether it is
// stored at all.
type Known func(key string) (title string, ok bool)

// Incremental is an adapter that needs one request per posting for details.
// The poller calls FetchIncremental instead of Fetch, so the adapter fetches
// details only for postings that are new or whose title changed.
type Incremental interface {
	FetchIncremental(ctx context.Context, cfg Config, creds Credentials, known Known) (Result, error)
}

// Config is an adapter's settings, as entered on the Sources screen.
type Config map[string]string

// Credentials are an adapter's secrets, read from the credential store just
// before a fetch. Never log them or put them in an error.
type Credentials map[string]string

// Field describes one setting or credential an adapter needs.
type Field struct {
	Key         string
	Label       string
	Placeholder string
	Help        string
	Required    bool
}

// Info describes an adapter to the Sources screen.
type Info struct {
	Kind        Kind
	Label       string
	Description string
	Layer       Layer
	// Multiple is true when the user can add many of this source, such as
	// one Greenhouse board per company. Aggregators are added once.
	Multiple         bool
	ConfigFields     []Field
	CredentialFields []Field
	// SignupURL is where the user gets a key, if the source needs one.
	SignupURL string
	// PrivateURLFields are config fields holding a URL whose part after "?"
	// may carry a secret, such as a private feed's token. That part is kept
	// in the credential store, never in the saved settings, and joined back
	// on just before a fetch.
	PrivateURLFields []string
}

// SplitPrivateURL splits a URL at its first "?" into the part kept in the
// settings and the private part kept in the credential store. private is
// "" when there is nothing after "?". JoinPrivateURL undoes it exactly.
func SplitPrivateURL(raw string) (public, private string) {
	public, private, _ = strings.Cut(raw, "?")
	return public, private
}

// JoinPrivateURL puts a URL split by SplitPrivateURL back together.
func JoinPrivateURL(public, private string) string {
	if private == "" {
		return public
	}
	return public + "?" + private
}

// Adapter is one source.
type Adapter interface {
	Info() Info
	// Validate checks cfg and returns it cleaned up, plus the source's
	// display name.
	Validate(cfg Config) (Config, string, error)
	// Fetch returns the source's current postings.
	Fetch(ctx context.Context, cfg Config, creds Credentials) (Result, error)
}

// ErrInvalidConfig wraps every Validate error.
var ErrInvalidConfig = errors.New("invalid source settings")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidConfig, fmt.Sprintf(format, args...))
}

// Registry holds every adapter by kind.
type Registry struct {
	adapters map[Kind]Adapter
}

// NewRegistry returns the built-in adapters, sharing one HTTP client.
func NewRegistry(c *Client) *Registry {
	return NewRegistryWith(
		&Greenhouse{c: c},
		&Lever{c: c},
		&Ashby{c: c},
		&SmartRecruiters{c: c},
		&USAJobs{c: c},
		NewFeed(c),
	)
}

// NewRegistryWith returns a registry of the given adapters. Tests use it to
// register fakes or adapters pointed at a local server.
func NewRegistryWith(adapters ...Adapter) *Registry {
	r := &Registry{adapters: map[Kind]Adapter{}}
	for _, a := range adapters {
		r.adapters[a.Info().Kind] = a
	}
	return r
}

// Get returns the adapter for kind.
func (r *Registry) Get(kind Kind) (Adapter, bool) {
	a, ok := r.adapters[kind]
	return a, ok
}

// Infos lists every adapter, boards first, then aggregators, then feeds.
func (r *Registry) Infos() []Info {
	order := map[Layer]int{LayerBoard: 0, LayerAggregator: 1, LayerFeed: 2}
	out := make([]Info, 0, len(r.adapters))
	for _, a := range r.adapters {
		out = append(out, a.Info())
	}
	sort.Slice(out, func(i, j int) bool {
		if order[out[i].Layer] != order[out[j].Layer] {
			return order[out[i].Layer] < order[out[j].Layer]
		}
		return out[i].Label < out[j].Label
	})
	return out
}

// requireCreds returns an error naming the first missing required credential.
func requireCreds(info Info, creds Credentials) error {
	for _, f := range info.CredentialFields {
		if f.Required && strings.TrimSpace(creds[f.Key]) == "" {
			return fmt.Errorf("%s needs your %s: add it on the Sources screen", info.Label, f.Label)
		}
	}
	return nil
}

// cleanConfig trims every value and drops empty ones.
func cleanConfig(cfg Config) Config {
	out := Config{}
	for k, v := range cfg {
		if v = strings.TrimSpace(v); v != "" {
			out[k] = v
		}
	}
	return out
}

// inferWorkModes reads explicit work-mode words from location or title text.
// It never guesses onsite: that is left to AI extraction.
func inferWorkModes(texts ...string) []WorkMode {
	var modes []WorkMode
	joined := strings.ToLower(strings.Join(texts, " "))
	if strings.Contains(joined, "remote") {
		modes = append(modes, WorkModeRemote)
	}
	if strings.Contains(joined, "hybrid") {
		modes = append(modes, WorkModeHybrid)
	}
	return modes
}

// addMode appends m to modes unless it is already there.
func addMode(modes []WorkMode, m WorkMode) []WorkMode {
	for _, x := range modes {
		if x == m {
			return modes
		}
	}
	return append(modes, m)
}

// splitLocations splits a location string on semicolons and pipes, which
// boards use to list several places in one field.
func splitLocations(s string) []string {
	var out []string
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == ';' || r == '|' }) {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}
