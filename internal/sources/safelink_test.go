package sources

import (
	"errors"
	"testing"
)

func TestSafeLink(t *testing.T) {
	cases := map[string]string{
		"https://jobs.example.com/1":                                "https://jobs.example.com/1",
		" http://jobs.example.com/1?x=y ":                           "https://jobs.example.com/1?x=y",
		"HTTPS://Jobs.Example.com/a":                                "https://Jobs.Example.com/a",
		"search-ms:query=job&crumb=location:%5C%5Cattacker.example": "",
		"smb://attacker.example/share/job.pdf.lnk":                  "",
		"file:///C:/Windows/System32/calc.exe":                      "",
		"javascript:alert(1)":                                       "",
		"data:text/html,<script>alert(1)</script>":                  "",
		"ms-msdt:/id PCWDiagnostic":                                 "",
		"vscode://file/etc/passwd":                                  "",
		"mailto:hr@example.com":                                     "",
		"/relative/path":                                            "",
		"https://user:pass@jobs.example.com/":                       "",
		"https:opaque":                                              "",
		"":                                                          "",
	}
	for in, want := range cases {
		if got := SafeLink(in); got != want {
			t.Errorf("SafeLink(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeLinkUpgradesToHTTPS(t *testing.T) {
	u, err := NormalizeLink("http://jobs.example.com/apply#top")
	if err != nil || u.String() != "https://jobs.example.com/apply" {
		t.Errorf("u = %v err = %v", u, err)
	}
	if _, err := NormalizeLink("smb://attacker.example/share"); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("smb link err = %v", err)
	}
}

func TestFeedValidateRequiresHTTPS(t *testing.T) {
	if _, _, err := NewFeed(nil).Validate(Config{"url": "http://jobs.example.com/rss"}); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("an http feed must be refused: %v", err)
	}
}
