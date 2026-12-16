package browser

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestMain lets the test binary stand in for an opener: run with
// FAKE_OPENER set, it exits with that code, or sleeps for "hang".
func TestMain(m *testing.M) {
	switch v := os.Getenv("FAKE_OPENER"); v {
	case "":
		os.Exit(m.Run())
	case "hang":
		time.Sleep(time.Minute)
		os.Exit(0)
	default:
		code := 0
		for _, c := range v {
			code = code*10 + int(c-'0')
		}
		os.Exit(code)
	}
}

// fake returns an Opener whose commands run the test binary, exiting with
// results[name] ("0", "3" or "hang"); it records the commands tried.
func fake(t *testing.T, goos string, wsl bool, results map[string]string, tried *[][]string) Opener {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// The openers must be found on PATH: point PATH at a folder holding
	// a stand-in for each.
	dir := t.TempDir()
	for name := range results {
		if err := os.Symlink(bin, dir+"/"+name); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	return Opener{
		GOOS: goos, WSL: &wsl, Settle: 300 * time.Millisecond,
		Start: func(ctx context.Context, name string, args ...string) *exec.Cmd {
			*tried = append(*tried, append([]string{name}, args...))
			cmd := exec.CommandContext(ctx, bin)
			cmd.Env = append(os.Environ(), "FAKE_OPENER="+results[name])
			return cmd
		},
	}
}

func TestCheck(t *testing.T) {
	for raw, want := range map[string]string{
		"https://boards.greenhouse.io/acme/jobs/1": "https://boards.greenhouse.io/acme/jobs/1",
		"http://example.com/a?b=c&d=e":             "https://example.com/a?b=c&d=e",
		" HTTPS://Example.com ":                    "https://Example.com",
	} {
		if got, err := Check(raw); err != nil || got != want {
			t.Errorf("Check(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	for _, raw := range []string{"", "file:///etc/passwd", "javascript:alert(1)", "smb://host/share",
		"search-ms:query=x", "https://user:pw@example.com", "https:///path", "mailto:a@example.com", "-https://x"} {
		if _, err := Check(raw); !errors.Is(err, ErrNotWeb) {
			t.Errorf("Check(%q) = %v, want ErrNotWeb", raw, err)
		}
	}
}

func TestOpenRefusesNonWeb(t *testing.T) {
	var tried [][]string
	o := fake(t, "linux", false, map[string]string{"xdg-open": "0"}, &tried)
	if err := o.Open(context.Background(), "file:///etc/passwd"); !errors.Is(err, ErrNotWeb) || len(tried) != 0 {
		t.Errorf("err = %v, tried %v", err, tried)
	}
}

func TestOpen(t *testing.T) {
	ctx := context.Background()
	link := "https://example.com/jobs/1"
	tests := []struct {
		name    string
		goos    string
		wsl     bool
		results map[string]string
		want    []string // the openers tried, in order
		fails   bool
	}{
		{"linux opener works", "linux", false, map[string]string{"xdg-open": "0"}, []string{"xdg-open"}, false},
		{"opener runs the browser itself", "linux", false, map[string]string{"xdg-open": "hang"}, []string{"xdg-open"}, false},
		{"no browser on linux", "linux", false, map[string]string{"xdg-open": "3"}, []string{"xdg-open"}, true},
		{"nothing installed", "linux", false, map[string]string{}, nil, true},
		{"wsl uses windows' browser", "linux", true, map[string]string{"rundll32.exe": "0", "xdg-open": "3"}, []string{"rundll32.exe"}, false},
		{"wsl prefers wslview", "linux", true, map[string]string{"wslview": "0", "rundll32.exe": "0"}, []string{"wslview"}, false},
		{"wsl falls back to xdg-open", "linux", true, map[string]string{"rundll32.exe": "1", "xdg-open": "0"}, []string{"rundll32.exe", "xdg-open"}, false},
		{"windows", "windows", false, map[string]string{"rundll32": "0"}, []string{"rundll32"}, false},
		{"macos", "darwin", false, map[string]string{"open": "0"}, []string{"open"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var tried [][]string
			err := fake(t, tt.goos, tt.wsl, tt.results, &tried).Open(ctx, link)
			if (err != nil) != tt.fails {
				t.Errorf("err = %v, want failure %v", err, tt.fails)
			}
			var names []string
			for _, c := range tried {
				names = append(names, c[0])
				// The link is always passed whole, as the last argument.
				if c[len(c)-1] != link {
					t.Errorf("%s got args %q", c[0], c[1:])
				}
			}
			if !slices.Equal(names, tt.want) {
				t.Errorf("tried %v, want %v", names, tt.want)
			}
			if err != nil && strings.Contains(err.Error(), "example.com") {
				t.Errorf("error quotes the link: %v", err)
			}
		})
	}
}
