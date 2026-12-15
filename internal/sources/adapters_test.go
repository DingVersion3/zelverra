package sources

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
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

func TestFormatRangeDropsUnusableAmounts(t *testing.T) {
	inf, nan := math.Inf(1), math.NaN()
	cases := []struct {
		lo, hi float64
		want   string
	}{
		{0, 0, ""},
		{inf, inf, ""},
		{nan, nan, ""},
		{math.Inf(-1), 0, ""},
		{1e20, 1e21, ""},
		{1e15, 0, ""},
		{-922, -1, ""},
		{-5000, 60000, "$60,000 a year"},
		{50000, inf, "$50,000 a year"},
		{nan, 70000, "$70,000 a year"},
		{100e9, 0, "$100,000,000,000 a year"},
		{100e9 + 1, 0, ""},
		{50000, 100e9 + 1, "$50,000 a year"},
	}
	for _, c := range cases {
		if got := formatRange("USD", c.lo, c.hi, "PA"); got != c.want {
			t.Errorf("formatRange(%v, %v) = %q, want %q", c.lo, c.hi, got, c.want)
		}
	}
}

func TestGroupThousands(t *testing.T) {
	cases := map[float64]string{
		0: "0", 7: "7", 922: "922", 1922: "1,922", 120000: "120,000", 18.5: "18.50",
		-922: "-922", -1922: "-1,922", -120000: "-120,000", -18.5: "-18.50",
		100e9: "100,000,000,000", -100e9: "-100,000,000,000", 100e9 + 1: "", -100e9 - 1: "", 1e15: "", -1e15: "", 1e19: "", math.Inf(1): "", math.Inf(-1): "", math.NaN(): "",
	}
	for v, want := range cases {
		if got := groupThousands(v); got != want {
			t.Errorf("groupThousands(%v) = %q, want %q", v, got, want)
		}
	}
}

func TestParseAmount(t *testing.T) {
	cases := map[string]float64{"75000.0": 75000, " 18.5 ": 18.5, "": 0, "n/a": 0, "1e400": 0, "-1e400": 0}
	for in, want := range cases {
		if got := parseAmount(in); got != want {
			t.Errorf("parseAmount(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestUSAJobsOutOfRangeSalaryIsMissing(t *testing.T) {
	page := strings.Replace(usajobsPage, `"MaximumRange":"98000.0"`, `"MaximumRange":"1e400"`, 1)
	srv, _ := serve(t, map[string]string{"/": page})
	u := NewUSAJobsAt(NewClientWithGap(0), srv.URL+"/")
	res, err := u.Fetch(context.Background(), Config{"keyword": "nurse"}, Credentials{"api_key": "made-up-key", "email": "pat@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if s := res.Postings[0].Salary; s != "" {
		t.Errorf("salary = %q, want none", s)
	}
}

func TestJSONFeedIDs(t *testing.T) {
	body := `{"items":[
 {"id":" a1 "},{"id":1.5e3},{"id":12345678901234567},{"id":12345678901234568},{"id":-0},
 {"id":{"k":1}},{"id":[1,2]},{"id":true},{"id":null},{}]}`
	items, _, err := parseFeed([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"a1", "1.5e3", "12345678901234567", "12345678901234568", "-0", "", "", "", "", ""}
	if len(items) != len(want) {
		t.Fatalf("%d items, want %d", len(items), len(want))
	}
	for i, it := range items {
		if it.id != want[i] {
			t.Errorf("item %d id = %q, want %q", i, it.id, want[i])
		}
	}
}

func TestJSONFeedObjectIDFallsBackToLink(t *testing.T) {
	body := `{"items":[{"id":{"k":1},"url":"https://jobs.example.com/7","title":"Night Stocker"}]}`
	srv, _ := serve(t, map[string]string{"/json": body})
	res, err := NewFeed(NewClientWithGap(0)).Fetch(context.Background(), Config{"url": srv.URL + "/json", "company": "Bolt Grocers"}, nil)
	if err != nil || len(res.Postings) != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if k := res.Postings[0].Key; !strings.HasSuffix(k, ":https://jobs.example.com/7") {
		t.Errorf("key = %q, want it to end with the link", k)
	}
}

func TestBuiltInRegistry(t *testing.T) {
	r := NewRegistry(NewClient())
	for _, k := range []Kind{KindGreenhouse, KindLever, KindAshby, KindSmartRecruiters, KindUSAJobs, KindFeed} {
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

// Made-up SmartRecruiters company "BoltGrocers" with three postings across
// two list pages of the real format.
func srServer(t *testing.T, pageSize int) (*httptest.Server, *[]*http.Request) {
	t.Helper()
	items := []string{
		`{"id":"101","name":"Stock Clerk","releasedDate":"2026-12-01T10:00:00.000Z","location":{"city":"Springfield","region":"IL","country":"us","remote":false,"hybrid":false,"fullLocation":"Springfield, IL, United States"}}`,
		`{"id":"102","name":"Cashier","releasedDate":"2026-12-02T10:00:00.000Z","location":{"city":"Peoria","region":"IL","country":"us","remote":false,"hybrid":true,"fullLocation":"Peoria, IL, United States"}}`,
		`{"id":"103","name":"Gone Already","location":{}}`,
	}
	detail := func(item string) string {
		return `{` + strings.TrimPrefix(strings.TrimSuffix(item, "}"), "{") + `,"company":{"name":"Bolt Grocers Inc"},
		 "postingUrl":"https://jobs.smartrecruiters.com/BoltGrocers/x","applyUrl":"https://jobs.smartrecruiters.com/BoltGrocers/x?oga=true",
		 "jobAd":{"sections":{"jobDescription":{"title":"Job Description","text":"<p>Help customers.</p>"},
		 "companyDescription":{"title":"Company Description","text":"<p>A made-up grocer.</p>"},"qualifications":{"title":"Qualifications","text":""}}}}`
	}
	var reqs []*http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs = append(reqs, r.Clone(context.Background()))
		switch r.URL.Path {
		case "/BoltGrocers/postings":
			off, _ := strconv.Atoi(r.URL.Query().Get("offset"))
			end := min(off+pageSize, len(items))
			w.Write([]byte(fmt.Sprintf(`{"offset":%d,"limit":%d,"totalFound":%d,"content":[%s]}`, off, pageSize, len(items), strings.Join(items[min(off, end):end], ","))))
		case "/BoltGrocers/postings/101":
			w.Write([]byte(detail(items[0])))
		case "/BoltGrocers/postings/102":
			w.Write([]byte(detail(items[1])))
		case "/Nobody/postings":
			w.Write([]byte(`{"offset":0,"limit":100,"totalFound":0,"content":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &reqs
}

func TestSmartRecruitersFetch(t *testing.T) {
	srv, reqs := srServer(t, 100)
	sr := NewSmartRecruitersAt(NewClientWithGap(0), srv.URL+"/")
	cfg, name, err := sr.Validate(Config{"company": "Bolt Grocers", "board": "BoltGrocers", "country": "US"})
	if err != nil || name != "Bolt Grocers" || cfg["country"] != "us" {
		t.Fatalf("validate %v %q %v", cfg, name, err)
	}
	res, err := sr.Fetch(context.Background(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Complete || res.More || len(res.Postings) != 2 {
		t.Fatalf("a 404 on details is skipped: %+v", res)
	}
	if q := (*reqs)[0].URL.Query(); q.Get("country") != "us" || q.Get("limit") != "100" || q.Has("q") {
		t.Errorf("list query = %v", q)
	}
	clerk, cashier := res.Postings[0], res.Postings[1]
	if clerk.Key != "smartrecruiters:BoltGrocers:101" || clerk.Company != "Bolt Grocers" || clerk.Title != "Stock Clerk" {
		t.Errorf("clerk = %+v", clerk)
	}
	if strings.Join(clerk.Locations, "|") != "Springfield, IL, United States" || modes(clerk) != "onsite" || modes(cashier) != "hybrid" {
		t.Errorf("locations %v modes %s / %s", clerk.Locations, modes(clerk), modes(cashier))
	}
	want := "Company Description\nA made-up grocer.\n\nJob Description\nHelp customers."
	if clerk.Description != want {
		t.Errorf("description = %q\nwant %q", clerk.Description, want)
	}
	if clerk.ApplyURL != "https://jobs.smartrecruiters.com/BoltGrocers/x?oga=true" || clerk.PostedAt.IsZero() {
		t.Errorf("apply %s posted %v", clerk.ApplyURL, clerk.PostedAt)
	}
}

func TestSmartRecruitersPagesAndSkipsKnown(t *testing.T) {
	srv, reqs := srServer(t, 2)
	sr := NewSmartRecruitersAt(NewClientWithGap(0), srv.URL+"/")
	cfg := Config{"company": "Bolt Grocers", "board": "BoltGrocers"}
	known := func(key string) (string, bool) {
		switch key {
		case "smartrecruiters:BoltGrocers:101":
			return "Stock Clerk", true // same title: no details needed
		case "smartrecruiters:BoltGrocers:102":
			return "Old Title", true // retitled: fetch again
		}
		return "", false
	}
	res, err := sr.FetchIncremental(context.Background(), cfg, nil, known)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, r := range *reqs {
		paths = append(paths, r.URL.Path+"?offset="+r.URL.Query().Get("offset"))
	}
	want := "/BoltGrocers/postings?offset=0 /BoltGrocers/postings?offset=2 /BoltGrocers/postings/102?offset= /BoltGrocers/postings/103?offset="
	if strings.Join(paths, " ") != want {
		t.Errorf("requests = %v", paths)
	}
	if len(res.Postings) != 2 || !res.Postings[0].Partial || res.Postings[1].Partial || res.Postings[1].Title != "Cashier" {
		t.Errorf("postings = %+v", res.Postings)
	}
}

func TestSmartRecruitersCapsDetailsAndAsksForMore(t *testing.T) {
	var items []string
	for i := range smartRecruitersDetailCap + 5 {
		items = append(items, fmt.Sprintf(`{"id":"%d","name":"Job %d"}`, i, i))
	}
	details := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/Big/postings" {
			off, _ := strconv.Atoi(r.URL.Query().Get("offset"))
			end := min(off+100, len(items))
			fmt.Fprintf(w, `{"totalFound":%d,"content":[%s]}`, len(items), strings.Join(items[off:end], ","))
			return
		}
		details++
		id := strings.TrimPrefix(r.URL.Path, "/Big/postings/")
		fmt.Fprintf(w, `{"id":%q,"name":"Job %s"}`, id, id)
	}))
	defer srv.Close()
	sr := NewSmartRecruitersAt(NewClientWithGap(0), srv.URL+"/")
	res, err := sr.Fetch(context.Background(), Config{"company": "Big", "board": "Big"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if details != smartRecruitersDetailCap || len(res.Postings) != smartRecruitersDetailCap || !res.More {
		t.Errorf("details %d postings %d more %v", details, len(res.Postings), res.More)
	}
}

func TestSmartRecruitersEmptyAndKeyword(t *testing.T) {
	srv, reqs := srServer(t, 100)
	sr := NewSmartRecruitersAt(NewClientWithGap(0), srv.URL+"/")
	_, err := sr.Fetch(context.Background(), Config{"company": "Nobody", "board": "Nobody"}, nil)
	if err == nil || !strings.Contains(err.Error(), "check the ID") {
		t.Errorf("an empty unfiltered board should look like a typo: %v", err)
	}
	res, err := sr.Fetch(context.Background(), Config{"company": "Nobody", "board": "Nobody", "keyword": "clerk"}, nil)
	if err != nil || res.Complete {
		t.Errorf("an empty keyword search is fine but never complete: %+v %v", res, err)
	}
	res, err = sr.Fetch(context.Background(), Config{"company": "Bolt", "board": "BoltGrocers", "keyword": "clerk"}, nil)
	if err != nil || res.Complete {
		t.Errorf("a keyword search must never close postings: %+v %v", res, err)
	}
	if q := (*reqs)[len(*reqs)-4].URL.Query(); q.Get("q") != "clerk" {
		t.Errorf("keyword not sent: %v", q)
	}
	if _, _, err := sr.Validate(Config{"company": "Bolt", "board": "BoltGrocers", "country": "usa"}); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("bad country err = %v", err)
	}
}

func TestSmartRecruitersLink(t *testing.T) {
	srv, _ := srServer(t, 100)
	r := NewRegistryWith(NewSmartRecruitersAt(NewClientWithGap(0), srv.URL+"/"))
	u, _ := url.Parse("https://jobs.smartrecruiters.com/BoltGrocers/101-stock-clerk?trid=abc")
	p, err := r.ResolveLink(context.Background(), u)
	if err != nil || p.Key != "smartrecruiters:BoltGrocers:101" || p.Company != "Bolt Grocers Inc" {
		t.Fatalf("p = %+v err = %v", p, err)
	}
}

const boardFeed = `<?xml version="1.0"?>
<rss version="2.0"><channel><title>Remote Board: Remote jobs in everything</title>
<item><title>Bolt Grocers: Night Stocker</title><link>https://board.example.com/1</link><guid>1</guid><description>x</description></item>
<item><title>Plain Title</title><link>https://board.example.com/2</link><guid>2</guid><description>y</description></item>
</channel></rss>`

func TestFeedCompanyFromTitle(t *testing.T) {
	srv, _ := serve(t, map[string]string{"/rss": boardFeed})
	res, err := NewFeed(NewClientWithGap(0)).Fetch(context.Background(), Config{"url": srv.URL + "/rss"}, nil)
	if err != nil || len(res.Postings) != 2 {
		t.Fatalf("res %+v err %v", res, err)
	}
	if p := res.Postings[0]; p.Company != "Bolt Grocers" || p.Title != "Night Stocker" {
		t.Errorf("split = %q / %q", p.Company, p.Title)
	}
	if p := res.Postings[1]; p.Company != "Remote Board" || p.Title != "Plain Title" {
		t.Errorf("fallback = %q / %q", p.Company, p.Title)
	}
	// A company set on the source wins, and the title is left whole.
	res, _ = NewFeed(NewClientWithGap(0)).Fetch(context.Background(), Config{"url": srv.URL + "/rss", "company": "Board Co"}, nil)
	if p := res.Postings[0]; p.Company != "Board Co" || p.Title != "Bolt Grocers: Night Stocker" {
		t.Errorf("configured = %q / %q", p.Company, p.Title)
	}
}
