package ai

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
)

func TestCheckBaseURL(t *testing.T) {
	ok := map[string]string{
		"https://openrouter.ai/api/v1/":   "https://openrouter.ai/api/v1",
		" http://localhost:11434/v1 ":     "http://localhost:11434/v1",
		"http://127.0.0.1:1234/v1":        "http://127.0.0.1:1234/v1",
		"http://[::1]:8000/v1":            "http://[::1]:8000/v1",
		"https://192.168.1.20:8443/v1":    "https://192.168.1.20:8443/v1",
		"https://gpu-box.tail1234.ts.net": "https://gpu-box.tail1234.ts.net",
	}
	for in, want := range ok {
		got, err := CheckBaseURL(in)
		if err != nil || got != want {
			t.Errorf("CheckBaseURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", "openrouter.ai", "http://192.168.1.20:11434/v1", "http://gpu-box.lan/v1",
		"http://localhost.evil.com/v1", "ftp://localhost/v1", "file:///etc/passwd",
		"https://user:key@api.example.com/v1", "https://api.example.com/v1?key=abc",
	} {
		if _, err := CheckBaseURL(in); err == nil {
			t.Errorf("CheckBaseURL(%q) accepted", in)
		}
	}
}

func TestIsLocal(t *testing.T) {
	local := []string{"http://localhost:11434/v1", "https://10.0.0.5/v1", "https://gpu.lan/v1", "https://100.101.102.103/v1", "https://box.tail1.ts.net/v1"}
	for _, u := range local {
		if !IsLocal(AdapterOpenAI, u) {
			t.Errorf("IsLocal(%q) = false", u)
		}
	}
	for _, u := range []string{"https://openrouter.ai/api/v1", "https://8.8.8.8/v1", "https://lan.example.com/v1"} {
		if IsLocal(AdapterOpenAI, u) {
			t.Errorf("IsLocal(%q) = true", u)
		}
	}
	if IsLocal(AdapterAnthropic, "http://localhost") {
		t.Error("an Anthropic slot is never local")
	}
}

func TestCheckBaseURLLength(t *testing.T) {
	long := "https://example.com/" + strings.Repeat("a", maxBaseURL)
	if _, err := CheckBaseURL(long); err == nil {
		t.Error("CheckBaseURL accepted a very long URL")
	}
	if _, err := CheckBaseURL("sk-abcdefghijk"); err == nil || strings.Contains(err.Error(), "sk-abc") {
		t.Errorf("CheckBaseURL on a pasted key = %v, want an error that doesn't repeat it", err)
	}
}

// TestDialLoopbackLocalhost: "localhost" is dialled as 127.0.0.1, then
// ::1, with no lookup; other names pass through.
func TestDialLoopbackLocalhost(t *testing.T) {
	var got []string
	dial := dialLoopbackLocalhost(func(_ context.Context, _, addr string) (net.Conn, error) {
		got = append(got, addr)
		return nil, errors.New("refused")
	})
	_, _ = dial(context.Background(), "tcp", "LocalHost.:11434")
	_, _ = dial(context.Background(), "tcp", "api.example.com:443")
	want := []string{"127.0.0.1:11434", "[::1]:11434", "api.example.com:443"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("dialled %v, want %v", got, want)
	}
}
