package evals

import (
	"math"
	"testing"

	"github.com/DingVersion3/zelverra/internal/extract"
)

func ip(n float64) *float64  { return &n }
func fp(f float64) *float64  { return &f }
func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }
func sal(mn, mx *float64, cur, per string) *extract.Salary {
	return &extract.Salary{Min: mn, Max: mx, Currency: cur, Period: per}
}

func TestScoreTitle(t *testing.T) {
	for _, tc := range []struct {
		got, want string
		score     float64
	}{
		{"Registered Nurse", "registered nurse", 1},
		{"  Registered   Nurse ", "Registered Nurse", 1},
		{"Registered Nurse, Medical-Surgical", "Registered Nurse - Medical Surgical", 1},
		{"Driver's Helper", "Drivers Helper", 1},
		{"Senior Software Engineer", "Software Engineer", 0},
		{"", "Cashier", 0},
	} {
		s := Score(extract.Facts{Title: tc.got}, extract.Facts{Title: tc.want})
		if s.Title != tc.score {
			t.Errorf("title %q vs %q = %v, want %v", tc.got, tc.want, s.Title, tc.score)
		}
	}
}

func TestScoreSeniorityAndYears(t *testing.T) {
	if s := Score(extract.Facts{Seniority: "senior"}, extract.Facts{Seniority: "senior"}); s.Seniority != 1 {
		t.Error("equal seniority should score 1")
	}
	if s := Score(extract.Facts{Seniority: "mid"}, extract.Facts{Seniority: "senior"}); s.Seniority != 0 {
		t.Error("different seniority should score 0")
	}
	for _, tc := range []struct {
		got, want *float64
		score     float64
	}{
		{nil, nil, 1},
		{ip(3), ip(3), 1},
		{ip(0), ip(0), 1},
		{ip(2), ip(3), 0},
		{nil, ip(0), 0},
		{ip(1), nil, 0},
		{ip(0.5), ip(0.5), 1},
		{ip(0.5), ip(0), 0},
	} {
		if s := Score(extract.Facts{YearsRequired: tc.got}, extract.Facts{YearsRequired: tc.want}); s.YearsRequired != tc.score {
			t.Errorf("years %v vs %v = %v, want %v", tc.got, tc.want, s.YearsRequired, tc.score)
		}
	}
}

func TestScoreWorkModes(t *testing.T) {
	for _, tc := range []struct {
		got, want []string
		score     float64
	}{
		{nil, nil, 1},
		{[]string{}, nil, 1},
		{[]string{"remote", "hybrid"}, []string{"hybrid", "remote"}, 1},
		{[]string{"remote"}, []string{"remote", "hybrid"}, 0.5},
		{[]string{"remote", "onsite"}, []string{"remote", "hybrid"}, 1.0 / 3},
		{[]string{"onsite"}, nil, 0},
		{[]string{"remote", "remote"}, []string{"remote"}, 1},
	} {
		if s := Score(extract.Facts{WorkModes: tc.got}, extract.Facts{WorkModes: tc.want}); !near(s.WorkModes, tc.score) {
			t.Errorf("work modes %v vs %v = %v, want %v", tc.got, tc.want, s.WorkModes, tc.score)
		}
	}
}

func TestNormalizeLocation(t *testing.T) {
	for in, want := range map[string]string{
		"Austin, TX":                  "austin tx",
		"austin, texas":               "austin tx",
		"Austin, Texas, USA":          "austin tx",
		"Austin TX, United States":    "austin tx",
		"United States":               "us",
		"U.S.A.":                      "us",
		"US":                          "us",
		"United States of America":    "us",
		"West Virginia":               "wv",
		"Charleston, West Virginia":   "charleston wv",
		"Washington, D.C.":            "wa dc",
		"New York, NY":                "ny ny",
		"New York, New York":          "ny ny",
		"St. Louis, Missouri":         "st louis mo",
		"Toronto, ON, Canada":         "toronto on canada",
		"  Kansas City ,  Missouri  ": "ks city mo",
	} {
		if got := normalizeLocation(in); got != want {
			t.Errorf("normalizeLocation(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestScoreLocations(t *testing.T) {
	for _, tc := range []struct {
		got, want []string
		score     float64
	}{
		{nil, nil, 1},
		{[]string{"Dayton, Ohio"}, []string{"Dayton, OH"}, 1},
		{[]string{"USA"}, []string{"United States"}, 1},
		{[]string{"Dayton, OH"}, []string{"Dayton, OH", "Springfield, OH"}, 2.0 / 3},
		{[]string{"Dayton, OH", "Columbus, OH"}, []string{"Dayton, OH", "Springfield, OH"}, 0.5},
		{[]string{"Dayton, OH"}, nil, 0},
		{nil, []string{"Dayton, OH"}, 0},
		{[]string{"Dayton, OH", "Dayton, Ohio"}, []string{"Dayton, OH"}, 1},
	} {
		if s := Score(extract.Facts{Locations: tc.got}, extract.Facts{Locations: tc.want}); !near(s.Locations, tc.score) {
			t.Errorf("locations %v vs %v = %v, want %v", tc.got, tc.want, s.Locations, tc.score)
		}
	}
}

func TestScoreStack(t *testing.T) {
	for _, tc := range []struct {
		got, want []string
		score     float64
	}{
		{nil, nil, 1},
		{[]string{"python", "GO"}, []string{"Go", "Python"}, 1},
		{[]string{"CNA"}, []string{"CNA license"}, 1},
		{[]string{"Forklift certification"}, []string{"Forklift"}, 1},
		{[]string{"Python 3"}, []string{"Python"}, 1},
		// Whole words only: "Java" is not in "JavaScript", "SQL" not in "PostgreSQL".
		{[]string{"Java"}, []string{"JavaScript"}, 0},
		{[]string{"SQL"}, []string{"PostgreSQL"}, 0},
		// C++ and C# keep their symbols.
		{[]string{"C"}, []string{"C++"}, 0},
		{[]string{"C#"}, []string{"c#"}, 1},
		// One got item matches one want item at most.
		{[]string{"license"}, []string{"CNA license", "Driver's license"}, 2.0 / 3},
		{[]string{"Go", "Docker"}, []string{"Go", "Kubernetes"}, 0.5},
		{[]string{"Go"}, nil, 0},
		// Duplicates are counted once.
		{[]string{"Go", "go"}, []string{"Go"}, 1},
	} {
		if s := Score(extract.Facts{Stack: tc.got}, extract.Facts{Stack: tc.want}); !near(s.Stack, tc.score) {
			t.Errorf("stack %v vs %v = %v, want %v", tc.got, tc.want, s.Stack, tc.score)
		}
	}
}

// The matching must find the best pairing, not the first one it sees.
func TestScoreStackBestPairing(t *testing.T) {
	got := []string{"license", "CNA"}
	want := []string{"CNA license", "Driver's license"}
	if s := Score(extract.Facts{Stack: got}, extract.Facts{Stack: want}); s.Stack != 1 {
		t.Errorf("stack = %v, want 1", s.Stack)
	}
}

func TestScoreSalary(t *testing.T) {
	for name, tc := range map[string]struct {
		got, want *extract.Salary
		score     float64
	}{
		"both missing":       {nil, nil, 1},
		"got missing":        {nil, sal(fp(15), fp(15), "USD", "hour"), 0},
		"want missing":       {sal(fp(15), fp(15), "USD", "hour"), nil, 0},
		"exact":              {sal(fp(15), fp(18), "USD", "hour"), sal(fp(15), fp(18), "USD", "hour"), 1},
		"within 1%":          {sal(fp(99500), fp(120000), "usd", "year"), sal(fp(100000), fp(120000), "USD", "year"), 1},
		"open max both":      {sal(fp(14), nil, "USD", "hour"), sal(fp(14), nil, "USD", "hour"), 1},
		"open max vs number": {sal(fp(14), fp(14), "USD", "hour"), sal(fp(14), nil, "USD", "hour"), 0.5},
		"one bound off":      {sal(fp(15), fp(20), "USD", "hour"), sal(fp(15), fp(18), "USD", "hour"), 0.5},
		"currency differs":   {sal(fp(95000), fp(120000), "USD", "year"), sal(fp(95000), fp(120000), "CAD", "year"), 0.5},
		"both bounds off":    {sal(fp(16), fp(20), "USD", "hour"), sal(fp(15), fp(18), "USD", "hour"), 0},
		"period differs":     {sal(fp(15), fp(18), "USD", "year"), sal(fp(15), fp(18), "USD", "hour"), 0},
		"2% off":             {sal(fp(102), fp(102), "USD", "day"), sal(fp(100), fp(100), "USD", "day"), 0},
	} {
		if s := Score(extract.Facts{Salary: tc.got}, extract.Facts{Salary: tc.want}); s.Salary != tc.score {
			t.Errorf("%s: salary = %v, want %v", name, s.Salary, tc.score)
		}
	}
}

func TestScoreOverall(t *testing.T) {
	want := extract.Facts{
		Title: "Cashier", Seniority: "entry", YearsRequired: nil,
		Stack: []string{"POS system"}, WorkModes: []string{"onsite"}, Locations: []string{"Wichita, KS"},
		Salary:      sal(fp(13.75), fp(13.75), "USD", "hour"),
		Ambiguities: []extract.Ambiguity{{Field: "other", Phrase: "x", Question: "y"}},
	}
	if s := Score(want, want); s.Overall() != 1 {
		t.Errorf("identical facts overall = %v", s.Overall())
	}
	got := want
	got.Title = "Clerk"
	got.Ambiguities = nil // not scored
	if s := Score(got, want); !near(s.Overall(), 6.0/7) {
		t.Errorf("overall = %v, want 6/7", s.Overall())
	}
}
