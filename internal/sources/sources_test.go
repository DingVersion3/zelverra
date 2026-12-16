package sources

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// A made-up company's board. Not real postings.
const ghBoard = `{"jobs":[
 {"id":101,"title":"Junior Robot Wrangler","absolute_url":"https://job-boards.greenhouse.io/acmerobotics/jobs/101",
  "updated_at":"2026-12-10T09:00:00-05:00","first_published":"2026-12-01T09:00:00-05:00","company_name":"Acme Robotics",
  "location":{"name":"Remote, US; Springfield, IL"},
  "content":"&lt;p&gt;Wrangle robots.&lt;/p&gt;&lt;ul&gt;&lt;li&gt;Two years of wrangling&lt;/li&gt;&lt;li&gt;Patience&lt;/li&gt;&lt;/ul&gt;"},
 {"id":102,"title":"Office Clerk","absolute_url":"https://job-boards.greenhouse.io/acmerobotics/jobs/102",
  "updated_at":"2026-12-11T09:00:00Z","first_published":"","company_name":"Acme Robotics",
  "location":{"name":"Springfield, IL (Hybrid)"},"content":"&lt;p&gt;File things.&lt;/p&gt;"}
]}`

func ghServer(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.RequestURI())
		if ua := r.Header.Get("User-Agent"); ua != UserAgent {
			t.Errorf("User-Agent = %q", ua)
		}
		switch r.URL.Path {
		case "/acmerobotics/jobs":
			w.Write([]byte(ghBoard))
		case "/acmerobotics/jobs/102":
			w.Write([]byte(`{"id":102,"title":"Office Clerk","absolute_url":"https://job-boards.greenhouse.io/acmerobotics/jobs/102","company_name":"Acme Robotics","location":{"name":"Springfield, IL"},"content":"&lt;p&gt;File things.&lt;/p&gt;"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &paths
}

func TestGreenhouseFetch(t *testing.T) {
	srv, paths := ghServer(t)
	g := NewGreenhouseAt(NewClientWithGap(0), srv.URL+"/")
	res, err := g.Fetch(context.Background(), Config{"board": "acmerobotics", "company": "Acme"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Complete {
		t.Error("a board's result should be complete")
	}
	if len(res.Postings) != 2 {
		t.Fatalf("got %d postings, want 2", len(res.Postings))
	}
	if (*paths)[0] != "/acmerobotics/jobs?content=true" {
		t.Errorf("requested %q", (*paths)[0])
	}
	p := res.Postings[0]
	if p.Key != "greenhouse:acmerobotics:101" {
		t.Errorf("key = %q", p.Key)
	}
	if p.Company != "Acme" {
		t.Errorf("company = %q, want the configured name", p.Company)
	}
	if got := strings.Join(p.Locations, " / "); got != "Remote, US / Springfield, IL" {
		t.Errorf("locations = %q", got)
	}
	if len(p.WorkModes) != 1 || p.WorkModes[0] != WorkModeRemote {
		t.Errorf("work modes = %v", p.WorkModes)
	}
	if p.Description != "Wrangle robots.\n\n- Two years of wrangling\n- Patience" {
		t.Errorf("description = %q", p.Description)
	}
	if want := time.Date(2026, 12, 1, 14, 0, 0, 0, time.UTC); !p.PostedAt.Equal(want) {
		t.Errorf("posted at = %v, want %v", p.PostedAt, want)
	}
	if res.Postings[1].PostedAt.IsZero() {
		t.Error("should fall back to updated_at when first_published is empty")
	}
	if m := res.Postings[1].WorkModes; len(m) != 1 || m[0] != WorkModeHybrid {
		t.Errorf("work modes = %v, want hybrid", m)
	}
}

func TestGreenhouseMissingBoard(t *testing.T) {
	srv, _ := ghServer(t)
	g := NewGreenhouseAt(NewClientWithGap(0), srv.URL+"/")
	_, err := g.Fetch(context.Background(), Config{"board": "nope", "company": "Nope"}, nil)
	var herr *HTTPError
	if !errors.As(err, &herr) || herr.Status != 404 {
		t.Fatalf("err = %v, want HTTP 404", err)
	}
	if !strings.Contains(err.Error(), "check the board name") {
		t.Errorf("error should say what to check: %v", err)
	}
}

func TestValidateBoard(t *testing.T) {
	g := &Greenhouse{}
	cfg, name, err := g.Validate(Config{"company": "  Acme Robotics ", "board": "acmerobotics", "extra": "x"})
	if err != nil || name != "Acme Robotics" || cfg["board"] != "acmerobotics" || len(cfg) != 2 {
		t.Fatalf("cfg=%v name=%q err=%v", cfg, name, err)
	}
	for _, bad := range []Config{
		{"company": "Acme", "board": ""},
		{"company": "Acme", "board": "has space"},
		{"company": "Acme", "board": "../etc"},
		{"company": "", "board": "acme"},
	} {
		if _, _, err := g.Validate(bad); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("Validate(%v) err = %v, want ErrInvalidConfig", bad, err)
		}
	}
}

func TestResolveLink(t *testing.T) {
	srv, _ := ghServer(t)
	r := NewRegistryWith(NewGreenhouseAt(NewClientWithGap(0), srv.URL+"/"))
	ctx := context.Background()

	u, _ := NormalizeLink("https://job-boards.greenhouse.io/acmerobotics/jobs/102#apply")
	p, err := r.ResolveLink(ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	if p.Key != "greenhouse:acmerobotics:102" || p.Company != "Acme Robotics" || p.Description != "File things." {
		t.Errorf("got %+v", p)
	}

	for _, link := range []string{
		"https://www.linkedin.com/jobs/view/123",
		"https://example.com/careers/clerk",
		"https://jobs.lever.co/acme/abc", // no Lever adapter in this registry
	} {
		u, _ := NormalizeLink(link)
		if _, err := r.ResolveLink(ctx, u); !errors.Is(err, ErrLinkNotRecognized) {
			t.Errorf("%s: err = %v, want ErrLinkNotRecognized", link, err)
		}
	}
}

func TestParseBoardLink(t *testing.T) {
	cases := map[string]boardLink{
		"https://boards.greenhouse.io/acme/jobs/1":             {KindGreenhouse, "acme", "1"},
		"https://job-boards.greenhouse.io/acme/jobs/1?gh_src=": {KindGreenhouse, "acme", "1"},
		"https://jobs.lever.co/acme/1a2b/apply":                {KindLever, "acme", "1a2b"},
		"https://jobs.ashbyhq.com/acme/9f/application":         {KindAshby, "acme", "9f"},
	}
	for raw, want := range cases {
		u, _ := url.Parse(raw)
		got, ok := parseBoardLink(u)
		if !ok || got != want {
			t.Errorf("%s: got %+v %v, want %+v", raw, got, ok, want)
		}
	}
	u, _ := url.Parse("https://boards.greenhouse.io/acme")
	if _, ok := parseBoardLink(u); ok {
		t.Error("a board link without a job should not be recognized")
	}
}

func TestNormalizeLink(t *testing.T) {
	for _, bad := range []string{"", "not a url", "ftp://example.com/x", "javascript:alert(1)", "/relative"} {
		if _, err := NormalizeLink(bad); err == nil {
			t.Errorf("NormalizeLink(%q) should fail", bad)
		}
	}
	u, err := NormalizeLink(" https://example.com/jobs/1#top ")
	if err != nil || u.String() != "https://example.com/jobs/1" {
		t.Errorf("got %v, %v", u, err)
	}
}

func TestHTTPErrorHidesQuery(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	c := NewClientWithGap(0)
	_, err := c.Get(context.Background(), srv.URL+"/search?app_key=SECRET123", nil)
	if err == nil || strings.Contains(err.Error(), "SECRET123") {
		t.Fatalf("error must not contain the key: %v", err)
	}
	if !strings.Contains(err.Error(), "rejected the key") {
		t.Errorf("error should explain a 401: %v", err)
	}
}

func TestNetworkErrorHidesQuery(t *testing.T) {
	c := NewClientWithGap(0)
	// Port 1 on localhost refuses connections.
	_, err := c.Get(context.Background(), "http://127.0.0.1:1/search?app_key=SECRET123", nil)
	if err == nil || strings.Contains(err.Error(), "SECRET123") {
		t.Fatalf("error must not contain the key: %v", err)
	}
}

func TestClientRejectsOtherSchemes(t *testing.T) {
	if _, err := NewClientWithGap(0).Get(context.Background(), "file:///etc/passwd", nil); err == nil {
		t.Fatal("file URLs must be refused")
	}
}

func TestClientWaitsBetweenRequestsToOneHost(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	c := NewClientWithGap(150 * time.Millisecond)
	start := time.Now()
	for range 3 {
		if _, err := c.Get(context.Background(), srv.URL, nil); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d < 300*time.Millisecond {
		t.Errorf("3 requests took %v, want at least 300ms of gaps", d)
	}
}

func TestClientWaitHonoursCancel(t *testing.T) {
	c := NewClientWithGap(time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	c.wait(ctx, "example.com") // books the next slot an hour out
	cancel()
	if err := c.wait(ctx, "example.com"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestHTMLToText(t *testing.T) {
	in := `<div><h2>About</h2><p>We&nbsp;make   <b>robots</b>.</p><script>alert(1)</script><style>p{}</style>
<ul><li>One</li><li>Two</li></ul><p></p><p>End<br>line</p></div>`
	want := "About\n\nWe make robots.\n\n- One\n- Two\n\nEnd\nline"
	if got := HTMLToText(in); got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestHTMLToTextDropsRawAndForeignElements(t *testing.T) {
	cases := map[string]string{
		"<noscript><img src=x></noscript>shown":                "shown",
		"<title><i>t</i></title>shown":                         "shown",
		"<textarea><b>raw</b></textarea>shown":                 "shown",
		"<xmp><p>raw</p></xmp>shown":                           "shown",
		"<iframe><p>raw</p></iframe>shown":                     "shown",
		"<noembed>x</noembed><noframes>y</noframes>shown":      "shown",
		"<template><p>inert</p></template>shown":               "shown",
		"<object><p>fallback</p></object>shown":                "shown",
		"<svg><text>chart</text><svg>in</svg>still</svg>shown": "shown",
		"<math><mi>x</mi></math>shown":                         "shown",
		"<svg/>shown":                                          "shown",
		"<noscript/><img src=x></noscript>shown":               "shown",
		"<p>before</p><plaintext><p>rest</p></plaintext>after": "before",
		"<PlainText>everything":                                "",
		"<svg><title>t</title></svg><p>shown</p></svg>more":    "shown\nmore",
		"<svg><p>block</p></svg><li>one":                       "- one",
		"<template></object></template>shown":                  "shown",
	}
	for in, want := range cases {
		if got := HTMLToText(in); got != want {
			t.Errorf("HTMLToText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHTMLToTextIsPlainText(t *testing.T) {
	// "<" is an ordinary character in the plain text, so text around a
	// dropped tag can spell one. Callers show the result as text, never HTML.
	cases := map[string]string{
		"pay < $50k":              "pay < $50k",
		"<<b>script>":             "<script>",
		"&lt;b&gt;bold&lt;/b&gt;": "<b>bold</b>",
		"<p>a</p><<i>/p>":         "a\n</p>",
	}
	for in, want := range cases {
		if got := HTMLToText(in); got != want {
			t.Errorf("HTMLToText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseBoardLinkRefusesDotSegments(t *testing.T) {
	for _, raw := range []string{
		"https://jobs.lever.co/%2e%2e/%2e%2e",
		"https://jobs.lever.co/acme/%2E%2E/apply",
		"https://jobs.lever.co/acme/./apply",
		"https://jobs.ashbyhq.com/../1",
		"https://boards.greenhouse.io/%2e/jobs/1",
		"https://boards.greenhouse.io/acme/jobs/..",
		"https://jobs.smartrecruiters.com/../1-clerk",
		"https://jobs.smartrecruiters.com/acme/..-clerk",
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if bl, ok := parseBoardLink(u); ok || bl != (boardLink{}) {
			t.Errorf("parseBoardLink(%s) = %+v %v, want refused", raw, bl, ok)
		}
	}
	// Dots inside a segment are fine.
	u, _ := url.Parse("https://jobs.lever.co/acme.co/..1")
	if bl, ok := parseBoardLink(u); !ok || bl.board != "acme.co" || bl.job != "..1" {
		t.Errorf("got %+v %v", bl, ok)
	}
}

func TestRegistryInfosOrder(t *testing.T) {
	r := NewRegistry(NewClient())
	infos := r.Infos()
	if len(infos) == 0 || infos[0].Layer != LayerBoard {
		t.Fatalf("boards should come first: %+v", infos)
	}
}

func TestPrivateURL(t *testing.T) {
	for _, raw := range []string{
		"https://example.com/jobs.rss",
		"https://example.com/jobs.rss?token=s3cret&q=go",
		"https://example.com/jobs.rss?token=a?b#frag",
		"https://example.com/jobs.rss#frag",
		"https://example.com/jobs.rss?",
	} {
		pub, priv := SplitPrivateURL(raw)
		if strings.Contains(pub, "token") || strings.Contains(pub, "?") {
			t.Errorf("%q kept a private part in %q", raw, pub)
		}
		if got := JoinPrivateURL(pub, priv); got != raw && !(strings.HasSuffix(raw, "?") && got+"?" == raw) {
			t.Errorf("%q round-trips to %q", raw, got)
		}
	}
}
