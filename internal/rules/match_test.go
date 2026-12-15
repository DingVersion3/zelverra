package rules

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/DingVersion3/zelverra/internal/sources"
)

func TestContainsWord(t *testing.T) {
	long := strings.Repeat("a", 40)
	tests := []struct {
		text, phrase string
		want         bool
	}{
		{"Java developer", "java", true},
		{"Senior JavaScript Engineer", "java", false},
		{"Java/JavaScript", "javascript", true},
		{"Go engineer", "go", true},
		{"a good engineer", "go", false},
		{"Google", "go", false},
		{"Golang, Go.", "go", true},
		{"ago", "go", false},
		{"C++ developer", "c++", true},
		{"C/C++", "C++", true},
		{"Experience with C# and .NET", "c#", true},
		{"ASP.NET Core", ".net", true},
		{"C#/.NET", ".NET", true},
		{"dotnet", ".net", false},
		{"Node.js", "node.js", true},
		{"nodejs", "node.js", false},
		{"Entry-Level Analyst", "entry level", true},
		{"entry   level", "entry level", true},
		{"entry\t-\nlevel", "entry level", true},
		{"Entry Level", "entry-level", true},
		{"entrylevel", "entry level", false},
		{"Co op student", "co-op", true},
		{"entry – level", "entry level", true}, // en dash
		{"Nurse", "  nurse  ", true},
		{"Nurse", "-nurse-", true},
		{"anything", "", false},
		{"anything", "   ", false},
		{"anything", " - ", false},
		{"", "go", false},
		{"", "", false},
		{"GO", "go", true},
		{"Développeur SENIOR", "senior", true},
		{"Développeur", "DÉVELOPPEUR", true},
		{"ingénieur", "ingenieur", false},
		{"Straße", "STRASSE", false}, // no full case folding
		{"ΣΊΣΥΦΟΣ", "σίσυφος", true}, // final sigma folds with sigma
		{"Kelvin sign: K8s", "k8s", true},
		{"naïve", "na", false},
		{"café", "cafe", false}, // a combining mark is part of the word
		{"東京 engineer", "engineer", true},
		{"東京engineer", "engineer", false},
		{"エンジニア募集", "エンジニア", false}, // glued to more letters
		{"Rust_dev", "rust", true},
		{"rust2", "rust", false},
		{"2rust", "rust", false},
		{"aab", "ab", false},
		{"aab ab", "ab", true},
		{"abab abc", "abc", true},
		{"aaaaaaaaab", "aaab", false},
		{"x aaab", "aaab", true},
		{strings.Repeat("ab ", 10) + long, long, true},
		{long + "b", long, false},
		{"bad \xff utf8 go", "go", true},
		{"\xffgo", "go", true},
		{"go\xff", "go", true},
		{"a\xffb", "a\xffb", true},
		{"sk8 SK8 ſk8", "SK8", true},
	}
	for _, tt := range tests {
		if got := ContainsWord(tt.text, tt.phrase); got != tt.want {
			t.Errorf("ContainsWord(%q, %q) = %v, want %v", tt.text, tt.phrase, got, tt.want)
		}
	}
}

func TestFindWord(t *testing.T) {
	tests := []struct {
		text      string
		from      int
		phrase    string
		fold      bool
		wantStart int
		wantEnd   int
	}{
		{"go go", 0, "go", true, 0, 2},
		{"go go", 1, "go", true, 3, 5},
		{"Austin, tx, TX", 0, "TX", false, 12, 14},
		{"Austin, tx", 0, "TX", false, -1, -1},
		{"Texarkana", 0, "TX", true, -1, -1},
		{"entry  -  level!", 0, "entry level", true, 0, 15},
		{"xgo", 1, "go", true, -1, -1}, // bytes before from still count
	}
	for _, tt := range tests {
		s, e := findWord(tt.text, tt.from, tt.phrase, tt.fold)
		if s != tt.wantStart || e != tt.wantEnd {
			t.Errorf("findWord(%q, %d, %q, %v) = %d, %d, want %d, %d", tt.text, tt.from, tt.phrase, tt.fold, s, e, tt.wantStart, tt.wantEnd)
		}
	}
}

func TestLevelOf(t *testing.T) {
	tests := []struct {
		title string
		want  Level
	}{
		{"Software Engineering Intern", LevelIntern},
		{"Summer Internship - Data", LevelIntern},
		{"Co-op Student, Finance", LevelIntern},
		{"Summer Student", LevelIntern},
		{"Senior Software Engineer Intern", LevelIntern},
		{"Internal Tools Engineer", ""},
		{"International Sales Rep", ""},
		{"Entry-Level Analyst", LevelEntry},
		{"Entry Level Analyst", LevelEntry},
		{"Junior Developer", LevelEntry},
		{"Jr. Developer", LevelEntry},
		{"Jr Developer", LevelEntry},
		{"Graduate Software Engineer", LevelEntry},
		{"New Grad Engineer", LevelEntry},
		{"Trainee Accountant", LevelEntry},
		{"Electrician Apprentice", LevelEntry},
		{"Software Engineer I", LevelEntry},
		{"Software Engineer I, Payments", LevelEntry},
		{"Software Engineer I - Payments", LevelEntry},
		{"Software Engineer I (Remote)", LevelEntry},
		{"Mid-Level Engineer", LevelMid},
		{"Intermediate Designer", LevelMid},
		{"Software Engineer II", LevelMid},
		{"Software Engineer II – Backend", LevelMid},
		{"Senior Engineer", LevelSenior},
		{"Sr. Engineer", LevelSenior},
		{"SR Engineer", LevelSenior},
		{"Software Engineer III", LevelSenior},
		{"Software Engineer II/III", LevelSenior},
		{"Mid-Senior Engineer", LevelSenior},
		{"Tech Lead", LevelLead},
		{"Staff Engineer", LevelLead},
		{"Senior Staff Engineer", LevelLead},
		{"Principal Engineer", LevelLead},
		{"Distinguished Engineer", LevelLead},
		{"Shift Supervisor", LevelLead},
		{"Software Engineer IV", LevelLead},
		{"Software Engineer V", LevelLead},
		{"Director of Engineering", LevelDirector},
		{"Senior Director, Product", LevelDirector},
		{"Head of Data", LevelDirector},
		{"Vice President, Sales", LevelDirector},
		{"VP Engineering", LevelDirector},
		{"SVP Marketing", LevelDirector},
		{"EVP, Operations", LevelDirector},
		{"Chief of Staff", LevelDirector},
		{"CTO", LevelDirector},
		{"Interim CFO", LevelDirector},
		{"COO", LevelDirector},
		{"CIO", LevelDirector},
		{"Founding CEO", LevelDirector},
		{"Product Manager", ""},
		{"Account Manager", ""},
		{"Case Manager", ""},
		{"Engineering Manager", ""},
		{"Software Engineer", ""},
		{"", ""},
		{"   ", ""},
		{"I", ""},
		{"I/O Engineer", ""},
		{"IV Therapy Nurse", ""},
		{"Nurse - IV Team", ""},
		{"Phase I Trials Coordinator", ""},
		{"Engineer i", ""},
		{"Engineer ii", ""},
		{"Engineer Iv", ""},
		{"Engineer VI", ""},
		{"Leader of Things", ""},
		{"Staffing Coordinator", ""},
		{"Seniority Analyst", ""},
		{"Développeur Senior", LevelSenior},
		{"Ingénieur logiciel junior", LevelEntry},
		{"Desarrollador Sr.", LevelSenior},
		{"Ingeniero de software II", LevelMid},
		{"シニアエンジニア", ""},
		{"Ведущий инженер", ""},
		{"Lead 東京 Engineer", LevelLead},
	}
	for _, tt := range tests {
		got, known := LevelOf(tt.title)
		if got != tt.want || known != (tt.want != "") {
			t.Errorf("LevelOf(%q) = %q, %v, want %q", tt.title, got, known, tt.want)
		}
	}
}

func TestRomanEnds(t *testing.T) {
	for rest, want := range map[string]bool{"": true, "   ": true, ", x": true, " - x": true, " (x)": true, "/III": true, " x": false, ".": false} {
		if got := romanEnds(rest); got != want {
			t.Errorf("romanEnds(%q) = %v, want %v", rest, got, want)
		}
	}
}

func TestCanonPlace(t *testing.T) {
	tests := map[string]string{
		"Austin, TX, United States":      "Austin, TX, US",
		"United States of America":       "US",
		"U.S.A.":                         "US",
		"Remote (USA only)":              "Remote (US only)",
		"London, United Kingdom":         "London, UK",
		"Great Britain / GB":             "UK / UK",
		"Dubai, United Arab Emirates":    "Dubai, UAE",
		"Busan":                          "Busan",
		"Gaborone, GBR":                  "Gaborone, GBR",
		"usa usa":                        "US US",
		"Minneapolis, MN, united-states": "Minneapolis, MN, US",
	}
	for in, want := range tests {
		if got := canonPlace(in); got != want {
			t.Errorf("canonPlace(%q) = %q, want %q", in, got, want)
		}
	}
}

var (
	remote = sources.WorkModeRemote
	hybrid = sources.WorkModeHybrid
	onsite = sources.WorkModeOnsite
)

func TestFits(t *testing.T) {
	modes := func(ms ...sources.WorkMode) []sources.WorkMode { return ms }
	strs := func(ss ...string) []string { return ss }
	post := func(ms []sources.WorkMode, locs ...string) Posting { return Posting{WorkModes: ms, Locations: locs} }
	tests := []struct {
		name       string
		p          Posting
		modes      []sources.WorkMode
		places     []string
		remoteFrom []string
		want       bool
	}{
		{"no filters", post(modes(onsite), "Berlin"), nil, nil, nil, true},
		{"no filters, empty posting", Posting{}, nil, nil, nil, true},
		{"onsite place matches", post(modes(onsite), "Austin, TX"), nil, strs("Austin"), nil, true},
		{"onsite place misses", post(modes(onsite), "Berlin, Germany"), nil, strs("Austin"), nil, false},
		{"onsite, one of several locations", post(modes(onsite), "Berlin", "Austin, TX"), nil, strs("austin"), nil, true},
		{"onsite not accepted", post(modes(onsite), "Austin"), modes(remote), strs("Austin"), nil, false},
		{"hybrid accepted", post(modes(hybrid), "Austin"), modes(hybrid), strs("Austin"), nil, true},
		{"hybrid not accepted", post(modes(hybrid), "Austin"), modes(onsite), nil, nil, false},
		{"onsite, no locations", post(modes(onsite)), nil, strs("Austin"), nil, true},
		{"blank location ignored", post(modes(onsite), " "), nil, strs("Austin"), nil, true},
		{"blank place ignored", post(modes(onsite), "Berlin"), nil, strs("", "  "), nil, true},
		{"remote by mode", post(modes(remote), "Berlin"), modes(remote), strs("Austin"), nil, true},
		{"remote by location", post(nil, "Remote"), modes(remote), nil, nil, true},
		{"anywhere is remote", post(nil, "Anywhere"), modes(remote), nil, nil, true},
		{"worldwide is remote", post(nil, "Worldwide"), modes(remote), nil, nil, true},
		{"remote not accepted", post(modes(remote), "Remote"), modes(onsite), nil, nil, false},
		{"remote-only posting, hybrid wanted", post(nil, "Remote"), modes(hybrid), strs("Austin"), nil, false},
		{"remotely is not remote", post(nil, "Remotely, Idaho"), modes(remote), strs("Austin"), nil, false},
		{"remote from matches", post(modes(remote), "Remote - US"), nil, nil, strs("US"), true},
		{"remote from alias", post(modes(remote), "Remote, United States"), nil, nil, strs("USA"), true},
		{"remote from alias other way", post(modes(remote), "Remote (USA)"), nil, nil, strs("United States of America"), true},
		{"remote from dotted", post(modes(remote), "Remote, U.S."), nil, nil, strs("US"), true},
		{"remote from misses", post(modes(remote), "Remote - Germany"), nil, nil, strs("US"), false},
		{"remote from, bare remote", post(modes(remote), "Remote"), nil, nil, strs("US"), true},
		{"remote from, bare anywhere", post(nil, "Fully Remote (Worldwide)"), nil, nil, strs("UK"), true},
		{"remote from, bare global", post(nil, "Remote - Global"), nil, nil, strs("UK"), true},
		{"remote from, no locations", post(modes(remote)), nil, nil, strs("UK"), true},
		{"remote from, one bare one regional", post(modes(remote), "Remote", "Berlin"), nil, nil, strs("UK"), false},
		{"remote from, one of several", post(modes(remote), "Remote - Canada", "Remote - UK"), nil, nil, strs("United Kingdom"), true},
		{"remote from GB", post(modes(remote), "London, GB"), nil, nil, strs("Great Britain"), true},
		{"remote from UAE", post(modes(remote), "Remote, United Arab Emirates"), nil, nil, strs("UAE"), true},
		{"remote from does not limit onsite", post(modes(onsite), "Berlin"), nil, nil, strs("US"), true},
		{"places do not limit remote", post(modes(remote), "Berlin"), nil, strs("Austin"), nil, true},
		{"remote and onsite, onsite place matches", post(modes(remote, onsite), "Remote", "Austin, TX"), modes(onsite), strs("TX"), nil, true},
		{"hybrid and remote, remote from blocks, place matches", post(modes(hybrid, remote), "Austin, TX"), nil, strs("Austin"), strs("UK"), true},
		{"onsite with remote-ish only location", post(modes(onsite), "Remote"), modes(onsite), strs("Austin"), nil, true},
		{"unknown mode, places match", post(nil, "Austin, TX"), nil, strs("Austin"), nil, true},
		{"unknown mode, places miss", post(nil, "Berlin"), nil, strs("Austin"), nil, false},
		{"unknown mode, remote only accepted", post(nil, "Berlin"), modes(remote), nil, nil, true},
		{"unknown mode, no locations", Posting{}, modes(remote), strs("Austin"), strs("US"), true},
		{"unrecognized mode is unknown", post([]sources.WorkMode{"contract"}, "Austin"), modes(onsite), strs("Austin"), nil, true},
		{"state code", post(modes(onsite), "Austin, TX"), nil, strs("TX"), nil, true},
		{"state code lower case place", post(modes(onsite), "Austin, TX"), nil, strs("tx"), nil, true},
		{"state code not in word", post(modes(onsite), "Texarkana"), nil, strs("TX"), nil, false},
		{"state code lower case location", post(modes(onsite), "Offices in Canada"), nil, strs("IN"), nil, false},
		{"state code, state name not expanded", post(modes(onsite), "Austin, Texas"), nil, strs("TX"), nil, false},
		{"country alias for place", post(modes(hybrid), "Manchester, United Kingdom"), nil, strs("UK"), nil, true},
		{"city in country place", post(modes(hybrid), "Manchester, UK"), nil, strs("Manchester, United Kingdom"), nil, true},
		{"place whole word", post(modes(onsite), "Portland"), nil, strs("Port"), nil, false},
		{"place non-ASCII", post(modes(onsite), "Zürich, Switzerland"), nil, strs("zürich"), nil, true},
		{"place multi-word", post(modes(onsite), "New York, NY"), nil, strs("new york"), nil, true},
		{"place hyphen", post(modes(onsite), "Saint-Denis"), nil, strs("Saint Denis"), nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Fits(tt.p, tt.modes, tt.places, tt.remoteFrom); got != tt.want {
				t.Errorf("Fits(%+v, %v, %q, %q) = %v, want %v", tt.p, tt.modes, tt.places, tt.remoteFrom, got, tt.want)
			}
		})
	}
}

func TestAllBareRemote(t *testing.T) {
	for loc, want := range map[string]bool{
		"Remote": true, "Anywhere": true, "Worldwide": true, "100% Remote": true, "Remote (Global)": true,
		"Work from anywhere": true, "Remote - US": false, "Berlin": false, "Remote, Canada": false,
	} {
		if got := allBareRemote([]string{loc}); got != want {
			t.Errorf("allBareRemote(%q) = %v, want %v", loc, got, want)
		}
	}
}

// benchTexts returns n made-up postings of about size bytes each.
func benchTexts(n, size int) []string {
	words := strings.Fields(`we are hiring a software engineer to build reliable services our team
		works with distributed systems databases cloud infrastructure and modern tooling you will
		design review and ship features collaborate with product and design mentor others and
		improve observability benefits include health dental vision paid leave and equity
		requirements experience with backend development testing debugging and communication
		nice to have experience with containers queues caching and data pipelines salary range
		depends on location Zürich München São Paulo — résumé naïve coöperate`)
	r := rand.New(rand.NewSource(1))
	out := make([]string, n)
	var b strings.Builder
	for i := range out {
		b.Reset()
		for b.Len() < size {
			b.WriteString(words[r.Intn(len(words))])
			if r.Intn(12) == 0 {
				b.WriteString(".\n")
			} else {
				b.WriteByte(' ')
			}
		}
		out[i] = b.String()
	}
	return out
}

var benchPhrases = []string{"kubernetes", "golang", "rust", "java", "c++", "terraform", "entry level",
	"senior", "security clearance", "on call", "react native", "typescript", "machine learning",
	"sales", "travel required", "relocation", "visa sponsorship", "postgres", ".net", "staff"}

// BenchmarkContainsWord is one pass of 20 rules over 5,000 postings of
// about 6 KB, the size the rules face when every posting is re-checked.
func BenchmarkContainsWord(b *testing.B) {
	texts := benchTexts(5000, 6000)
	b.ResetTimer()
	for b.Loop() {
		for _, text := range texts {
			for _, ph := range benchPhrases {
				ContainsWord(text, ph)
			}
		}
	}
}

func BenchmarkEvaluate(b *testing.B) {
	texts := benchTexts(5000, 6000)
	s := Set{Companies: Companies{BigOn: true, SmallOn: true}, Settings: Settings{Levels: []Level{LevelSenior, LevelMid}}}
	for i, ph := range benchPhrases {
		kind := KindKeywordExclude
		if i%2 == 0 {
			kind = KindTitleExclude
		}
		s.Rules = append(s.Rules, Rule{ID: int64(i + 1), Kind: kind, Value: ph})
	}
	s.Rules = append(s.Rules, Rule{ID: 99, Kind: KindLocation, Value: "Austin"}, Rule{ID: 100, Kind: KindRemoteLocation, Value: "US"})
	ps := make([]Posting, len(texts))
	for i, text := range texts {
		ps[i] = Posting{Company: fmt.Sprintf("Example %d", i%50), Title: "Software Engineer II", Description: text,
			Locations: []string{"Austin, TX, United States", "Remote - US"}, WorkModes: []sources.WorkMode{hybrid}}
	}
	b.ResetTimer()
	for b.Loop() {
		for _, p := range ps {
			Evaluate(p, s)
		}
	}
}
