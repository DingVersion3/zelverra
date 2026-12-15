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

// serve answers each path with a fixed body and records every request.
func serve(t *testing.T, routes map[string]string) (*httptest.Server, *[]*http.Request) {
	t.Helper()
	var reqs []*http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs = append(reqs, r.Clone(context.Background()))
		body, ok := routes[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, &reqs
}

func modes(p Posting) string {
	var s []string
	for _, m := range p.WorkModes {
		s = append(s, string(m))
	}
	return strings.Join(s, ",")
}

// Made-up companies and jobs throughout.

const leverBoard = `[{
 "id":"abc-1","text":" Stock Clerk ","hostedUrl":"https://jobs.lever.co/boltgrocers/abc-1",
 "applyUrl":"https://jobs.lever.co/boltgrocers/abc-1/apply","createdAt":1764590400000,"workplaceType":"onsite",
 "categories":{"location":"Springfield, IL","allLocations":["Springfield, IL","Peoria, IL"]},
 "descriptionPlain":"Keep shelves full.","additionalPlain":"Equal opportunity employer.",
 "lists":[{"text":"What you'll do","content":"<li>Unload trucks</li><li>Stock shelves</li>"}],
 "salaryRange":{"currency":"USD","interval":"per-hour-wage","min":17,"max":19.5}
}]`

func TestLeverFetch(t *testing.T) {
	srv, reqs := serve(t, map[string]string{"/boltgrocers": leverBoard})
	l := NewLeverAt(NewClientWithGap(0), srv.URL+"/")
	res, err := l.Fetch(context.Background(), Config{"board": "boltgrocers", "company": "Bolt Grocers"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Complete || len(res.Postings) != 1 {
		t.Fatalf("res = %+v", res)
	}
	if q := (*reqs)[0].URL.RawQuery; q != "mode=json" {
		t.Errorf("query = %q", q)
	}
	p := res.Postings[0]
	if p.Key != "lever:boltgrocers:abc-1" || p.Title != "Stock Clerk" || p.Company != "Bolt Grocers" {
		t.Errorf("posting = %+v", p)
	}
	if strings.Join(p.Locations, "|") != "Springfield, IL|Peoria, IL" || modes(p) != "onsite" {
		t.Errorf("locations %v modes %s", p.Locations, modes(p))
	}
	if p.Salary != "$17 – $19.50 an hour" {
		t.Errorf("salary = %q", p.Salary)
	}
	want := "Keep shelves full.\n\nWhat you'll do\n- Unload trucks\n- Stock shelves\n\nEqual opportunity employer."
	if p.Description != want {
		t.Errorf("description = %q\nwant %q", p.Description, want)
	}
	if p.ApplyURL != "https://jobs.lever.co/boltgrocers/abc-1/apply" || !p.PostedAt.Equal(time.UnixMilli(1764590400000)) {
		t.Errorf("apply %s posted %v", p.ApplyURL, p.PostedAt)
	}
}

func TestLeverFetchOne(t *testing.T) {
	one := strings.TrimSuffix(strings.TrimPrefix(leverBoard, "["), "]")
	srv, _ := serve(t, map[string]string{"/boltgrocers/abc-1": one})
	r := NewRegistryWith(NewLeverAt(NewClientWithGap(0), srv.URL+"/"))
	u, _ := url.Parse("https://jobs.lever.co/boltgrocers/abc-1/apply")
	p, err := r.ResolveLink(context.Background(), u)
	if err != nil || p.Key != "lever:boltgrocers:abc-1" || p.Company != "boltgrocers" {
		t.Fatalf("p = %+v err = %v", p, err)
	}
}

const ashbyBoard = `{"apiVersion":"1","jobs":[
 {"id":"j-1","title":" Registered Nurse ","location":"Springfield, IL","secondaryLocations":[{"location":"Remote (US)"}],
  "isRemote":false,"isListed":true,"workplaceType":"Hybrid","jobUrl":"https://jobs.ashbyhq.com/carehealth/j-1",
  "applyUrl":"https://jobs.ashbyhq.com/carehealth/j-1/application","publishedAt":"2026-12-03T10:00:00.000+00:00",
  "descriptionPlain":"Care for patients.","compensation":{"scrapeableCompensationSalarySummary":"$80K - $95K","compensationTierSummary":"$80K – $95K • Offers Bonus"}},
 {"id":"j-2","title":"Hidden","isListed":false,"jobUrl":"x","descriptionPlain":"no"},
 {"id":"j-3","title":"Front Desk","location":"Peoria, IL","isListed":true,"workplaceType":"OnSite","jobUrl":"https://jobs.ashbyhq.com/carehealth/j-3",
  "descriptionHtml":"<p>Greet visitors.</p>"}
]}`

func TestAshbyFetch(t *testing.T) {
	srv, reqs := serve(t, map[string]string{"/carehealth": ashbyBoard})
	a := NewAshbyAt(NewClientWithGap(0), srv.URL+"/")
	res, err := a.Fetch(context.Background(), Config{"board": "carehealth", "company": "Care Health"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Complete || len(res.Postings) != 2 {
		t.Fatalf("unlisted jobs must be skipped: %+v", res)
	}
	if q := (*reqs)[0].URL.RawQuery; q != "includeCompensation=true" {
		t.Errorf("query = %q", q)
	}
	nurse, desk := res.Postings[0], res.Postings[1]
	if nurse.Title != "Registered Nurse" || nurse.Salary != "$80K - $95K" || nurse.PostedAt.IsZero() {
		t.Errorf("nurse = %+v", nurse)
	}
	if strings.Join(nurse.Locations, "|") != "Springfield, IL|Remote (US)" || modes(nurse) != "remote,hybrid" {
		t.Errorf("nurse locations %v modes %s", nurse.Locations, modes(nurse))
	}
	if desk.Description != "Greet visitors." || modes(desk) != "onsite" || desk.ApplyURL != desk.URL {
		t.Errorf("desk = %+v", desk)
	}
}

func TestAshbyFetchOne(t *testing.T) {
	srv, _ := serve(t, map[string]string{"/carehealth": ashbyBoard})
	a := NewAshbyAt(NewClientWithGap(0), srv.URL+"/")
	p, err := a.FetchOne(context.Background(), "carehealth", "j-3")
	if err != nil || p.Title != "Front Desk" {
		t.Fatalf("p = %+v err = %v", p, err)
	}
	if _, err := a.FetchOne(context.Background(), "carehealth", "nope"); err == nil {
		t.Error("a job not on the board should fail")
	}
}

const adzunaPage = `{"count":2,"results":[
 {"id":"501","title":"<strong>Cashier</strong> - Evenings","description":"Run the <strong>till</strong>&hellip;",
  "created":"2026-12-04T08:00:00Z","redirect_url":"https://www.adzuna.com/details/501",
  "company":{"display_name":"Bolt Grocers"},"location":{"display_name":"Springfield, Sangamon County"},
  "salary_min":31000,"salary_max":35000,"salary_is_predicted":"0"},
 {"id":"502","title":"Cashier","description":"Remote-friendly.","created":"2026-12-05T08:00:00Z",
  "redirect_url":"https://www.adzuna.com/details/502","company":{"display_name":""},"location":{"display_name":"Peoria"},
  "salary_min":20000,"salary_max":25000,"salary_is_predicted":"1"}
]}`

func TestAdzunaFetch(t *testing.T) {
	srv, reqs := serve(t, map[string]string{"/us/search/1": adzunaPage})
	a := NewAdzunaAt(NewClientWithGap(0), srv.URL+"/")
	cfg, name, err := a.Validate(Config{"what": "cashier", "where": "Springfield, IL"})
	if err != nil || name != "Adzuna" || cfg["country"] != "us" {
		t.Fatalf("validate: %v %q %v", cfg, name, err)
	}
	res, err := a.Fetch(context.Background(), cfg, Credentials{"app_id": "made-up-id", "app_key": "made-up-key"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Complete {
		t.Error("search results are never complete")
	}
	if len(*reqs) != 1 {
		t.Errorf("a short first page should stop paging, made %d requests", len(*reqs))
	}
	q := (*reqs)[0].URL.Query()
	if q.Get("app_id") != "made-up-id" || q.Get("app_key") != "made-up-key" || q.Get("what") != "cashier" ||
		q.Get("where") != "Springfield, IL" || q.Get("results_per_page") != "50" {
		t.Errorf("query = %v", q)
	}
	p := res.Postings[0]
	if p.Key != "adzuna:us:501" || p.Title != "Cashier - Evenings" || p.Company != "Bolt Grocers" {
		t.Errorf("p = %+v", p)
	}
	if p.Salary != "$31,000 – $35,000" || p.Description != "Run the till…" {
		t.Errorf("salary %q description %q", p.Salary, p.Description)
	}
	if res.Postings[1].Salary != "" {
		t.Error("Adzuna's predicted salaries must not be shown as the employer's")
	}
	if res.Postings[1].Company != "Unknown company" {
		t.Errorf("blank company = %q", res.Postings[1].Company)
	}
}

func TestAdzunaNeedsKeysAndValidCountry(t *testing.T) {
	a := &Adzuna{c: NewClientWithGap(0), base: "http://127.0.0.1:1/"}
	_, err := a.Fetch(context.Background(), Config{"what": "x", "country": "us"}, Credentials{"app_id": "id"})
	if err == nil || !strings.Contains(err.Error(), "App key") {
		t.Errorf("err = %v, want a request for the App key", err)
	}
	if _, _, err := a.Validate(Config{"what": "x", "country": "zz"}); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("bad country err = %v", err)
	}
	if _, _, err := a.Validate(Config{"country": "us"}); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("missing search err = %v", err)
	}
}

const usajobsPage = `{"SearchResult":{"SearchResultItems":[{"MatchedObjectId":"900","MatchedObjectDescriptor":{
 "PositionID":"VA-1","PositionTitle":"Registered Nurse","PositionURI":"https://www.usajobs.gov/job/900",
 "ApplyURI":["https://www.usajobs.gov/job/900/apply"],"PositionLocationDisplay":"Multiple Locations",
 "PositionLocation":[{"LocationName":"Denver, Colorado"},{"LocationName":"Aurora, Colorado"}],
 "OrganizationName":"Veterans Health Administration","DepartmentName":"Department of Veterans Affairs",
 "QualificationSummary":"Active RN license.",
 "PositionRemuneration":[{"MinimumRange":"75000.0","MaximumRange":"98000.0","RateIntervalCode":"Per Year"}],
 "PublicationStartDate":"2026-12-02T00:00:00.0000",
 "UserArea":{"Details":{"JobSummary":"Provide patient care.","MajorDuties":["Assess patients","Give medication"],"TeleworkEligible":true,"RemoteIndicator":false}}
}}]}}`

func TestUSAJobsFetch(t *testing.T) {
	srv, reqs := serve(t, map[string]string{"/": usajobsPage})
	u := NewUSAJobsAt(NewClientWithGap(0), srv.URL+"/")
	cfg, _, err := u.Validate(Config{"keyword": "registered nurse", "location": "Denver, Colorado"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := u.Fetch(context.Background(), cfg, Credentials{"api_key": "made-up-key", "email": "pat@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	r := (*reqs)[0]
	if r.Header.Get("Authorization-Key") != "made-up-key" || r.Header.Get("User-Agent") != "pat@example.com" {
		t.Errorf("headers = %v", r.Header)
	}
	if q := r.URL.Query(); q.Get("Keyword") != "registered nurse" || q.Get("LocationName") != "Denver, Colorado" {
		t.Errorf("query = %v", q)
	}
	p := res.Postings[0]
	if p.Key != "usajobs:900" || p.Company != "Veterans Health Administration" || p.Salary != "$75,000 – $98,000 a year" {
		t.Errorf("p = %+v", p)
	}
	if strings.Join(p.Locations, "|") != "Denver, Colorado|Aurora, Colorado" || modes(p) != "hybrid" {
		t.Errorf("locations %v modes %s", p.Locations, modes(p))
	}
	want := "Provide patient care.\n\nDuties\n- Assess patients\n- Give medication\n\nQualifications\nActive RN license."
	if p.Description != want {
		t.Errorf("description = %q\nwant %q", p.Description, want)
	}
	if p.ApplyURL != "https://www.usajobs.gov/job/900/apply" || p.PostedAt.Year() != 2026 {
		t.Errorf("apply %s posted %v", p.ApplyURL, p.PostedAt)
	}
}

func TestUSAJobsNeedsKeyAndEmail(t *testing.T) {
	u := NewUSAJobsAt(NewClientWithGap(0), "http://127.0.0.1:1/")
	if _, err := u.Fetch(context.Background(), Config{"keyword": "x"}, Credentials{"api_key": "k"}); err == nil {
		t.Error("missing email should fail before any request")
	}
	if _, err := u.Fetch(context.Background(), Config{"keyword": "x"}, Credentials{"api_key": "k", "email": "not an email"}); err == nil || strings.Contains(err.Error(), "not an email") {
		t.Errorf("bad email err = %v (must not echo the value)", err)
	}
}

const rssFeed = `<?xml version="1.0"?>
<rss version="2.0" xmlns:dc="http://purl.org/dc/elements/1.1/"><channel><title>Springfield Jobs</title>
<item><title>Night Stocker</title><link>https://jobs.example.com/1</link><guid>job-1</guid>
<description>&lt;p&gt;Stock at night.&lt;/p&gt;</description><pubDate>Thu, 03 Dec 2026 10:00:00 +0000</pubDate>
<dc:creator>Bolt Grocers</dc:creator></item>
<item><title></title><link>https://jobs.example.com/blank</link></item>
</channel></rss>`

const atomFeed = `<?xml version="1.0" encoding="utf-8"?>
<feed xmlns="http://www.w3.org/2005/Atom"><title>Acme Careers</title>
<entry><id>urn:acme:7</id><title>Remote Support Agent</title><link rel="alternate" href="https://acme.example.com/jobs/7"/>
<summary type="html">&lt;b&gt;Help&lt;/b&gt; customers.</summary><updated>2026-12-05T12:00:00Z</updated></entry>
</feed>`

const jsonFeed = `{"version":"https://jsonfeed.org/version/1.1","title":"Care Health Jobs","items":[
 {"id":42,"url":"https://care.example.com/42","title":"Home Health Aide","content_text":"Visit clients at home.","date_published":"2026-12-06T09:00:00Z"}]}`

func TestFeedFormats(t *testing.T) {
	srv, _ := serve(t, map[string]string{"/rss": rssFeed, "/atom": atomFeed, "/json": jsonFeed, "/html": "<html><body>hi</body></html>"})
	f := NewFeed(NewClientWithGap(0))
	ctx := context.Background()

	res, err := f.Fetch(ctx, Config{"url": srv.URL + "/rss"}, nil)
	if err != nil || len(res.Postings) != 1 || res.Complete {
		t.Fatalf("rss: %+v %v (items without a title are skipped)", res, err)
	}
	p := res.Postings[0]
	if p.Title != "Night Stocker" || p.Company != "Bolt Grocers" || p.Description != "Stock at night." || p.PostedAt.IsZero() {
		t.Errorf("rss posting = %+v", p)
	}
	if !strings.HasPrefix(p.Key, "feed:") || !strings.HasSuffix(p.Key, ":job-1") {
		t.Errorf("rss key = %q", p.Key)
	}

	res, err = f.Fetch(ctx, Config{"url": srv.URL + "/atom"}, nil)
	if err != nil || len(res.Postings) != 1 {
		t.Fatalf("atom: %+v %v", res, err)
	}
	p = res.Postings[0]
	if p.Company != "Acme Careers" || p.URL != "https://acme.example.com/jobs/7" || p.Description != "Help customers." || modes(p) != "remote" {
		t.Errorf("atom posting = %+v", p)
	}

	res, err = f.Fetch(ctx, Config{"url": srv.URL + "/json", "company": "Care Health"}, nil)
	if err != nil || len(res.Postings) != 1 {
		t.Fatalf("json: %+v %v", res, err)
	}
	if p = res.Postings[0]; p.Company != "Care Health" || !strings.HasSuffix(p.Key, ":42") || p.Description != "Visit clients at home." {
		t.Errorf("json posting = %+v", p)
	}

	if _, err := f.Fetch(ctx, Config{"url": srv.URL + "/html"}, nil); err == nil || !strings.Contains(err.Error(), "not an RSS, Atom or JSON feed") {
		t.Errorf("html page err = %v", err)
	}
}

func TestFeedKeysDifferAcrossFeeds(t *testing.T) {
	if feedNamespace("https://a.example.com/rss") == feedNamespace("https://b.example.com/rss") {
		t.Error("two feeds must not share item keys")
	}
}

func TestFeedValidate(t *testing.T) {
	f := NewFeed(nil)
	cfg, name, err := f.Validate(Config{"url": " https://jobs.example.com/rss ", "company": "Bolt Grocers"})
	if err != nil || cfg["url"] != "https://jobs.example.com/rss" || name != "Bolt Grocers feed" {
		t.Errorf("cfg %v name %q err %v", cfg, name, err)
	}
	if _, name, _ := f.Validate(Config{"url": "https://jobs.example.com/rss"}); name != "jobs.example.com" {
		t.Errorf("name without company = %q", name)
	}
	for _, bad := range []string{"", "jobs.example.com/rss", "file:///etc/passwd"} {
		if _, _, err := f.Validate(Config{"url": bad}); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("Validate(%q) err = %v", bad, err)
		}
	}
}

func TestFormatRange(t *testing.T) {
	cases := []struct {
		cur      string
		lo, hi   float64
		interval string
		want     string
	}{
		{"USD", 120000, 150000, "per-year-salary", "$120,000 – $150,000 a year"},
		{"USD", 0, 25, "PH", "$25 an hour"},
		{"GBP", 30000, 30000, "", "£30,000"},
		{"SEK", 1000, 2000, "per-month-salary", "SEK 1,000 – SEK 2,000 a month"},
		{"", 31000, 35000, "", "31,000 – 35,000"},
	}
	for _, c := range cases {
		if got := formatRange(c.cur, c.lo, c.hi, c.interval); got != c.want {
			t.Errorf("formatRange(%q,%v,%v,%q) = %q, want %q", c.cur, c.lo, c.hi, c.interval, got, c.want)
		}
	}
}

func TestBuiltInRegistry(t *testing.T) {
	r := NewRegistry(NewClient())
	for _, k := range []Kind{KindGreenhouse, KindLever, KindAshby, KindAdzuna, KindUSAJobs, KindFeed} {
		if _, ok := r.Get(k); !ok {
			t.Errorf("missing adapter %s", k)
		}
	}
	infos := r.Infos()
	if infos[0].Layer != LayerBoard || infos[len(infos)-1].Layer != LayerFeed {
		t.Errorf("order = %+v", infos)
	}
	for _, info := range infos {
		if info.Layer == LayerAggregator && (info.Multiple || info.SignupURL == "" || len(info.CredentialFields) == 0) {
			t.Errorf("aggregator %s should be single, keyed and link to signup", info.Kind)
		}
	}
}
