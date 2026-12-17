package ai

import (
	"context"
	"errors"
	"net/netip"
	"net/url"
	"strings"
	"testing"

	"golang.org/x/net/idna"
)

// Personal requests (a resume, the fact bank) may go only to a model on
// this computer or the user's own network unless the user opted in for
// that slot. IsLocal makes that call from the base URL alone, so odd ways
// of writing a host must never make a remote server look local.

// dialedHost is the host net/http actually dials for u: the URL's host
// name, mapped to ASCII the way the transport maps it (UTS #46 lookup).
func dialedHost(u *url.URL) string {
	h := strings.ToLower(u.Hostname())
	if a, err := idna.Lookup.ToASCII(h); err == nil {
		h = a
	}
	return h
}

// localOracle is an independent statement of what "local" may mean: the
// literal name localhost, a loopback, private, link-local or CGNAT address
// literal, or a name under a suffix that only resolves inside a home
// network.
func localOracle(host string) bool {
	if host == "localhost" {
		return true
	}
	if a, err := netip.ParseAddr(host); err == nil {
		a = a.Unmap()
		return a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || netip.MustParsePrefix("100.64.0.0/10").Contains(a)
	}
	for _, s := range []string{".local", ".lan", ".home.arpa", ".internal", ".ts.net"} {
		// A bare suffix (".local") counts too: it has an empty label,
		// which the resolver refuses, so nothing is dialled.
		if strings.HasSuffix(host, s) {
			return true
		}
	}
	return false
}

// oddHosts are base URLs that write a host in an unusual way, with whether
// IsLocal may call them local. "false" for something that is in fact this
// computer (0.0.0.0, localhost.) is the safe direction: the user is asked.
var oddHosts = []struct {
	url   string
	local bool
}{
	{"http://LOCALHOST:11434/v1", true},
	{"https://LocalHost/v1", true},
	{"http://localhost.:11434/v1", false},
	{"https://localhost.evil.example/v1", false},
	{"https://evil.example/localhost", false},
	{"https://localhost@evil.example/v1", false},
	{"https://evil.example#@localhost", false},
	{"https://evil.example/.local", false},
	{"https://evil.example?x=.local", false},
	{"https://evil.example%2elocal/v1", false},
	{"https://evil.example\uff0elocal/v1", false}, // a full-width dot: the transport dials evil.example.local, still a .local name
	{"https://evil.local./v1", false},
	{"https://EVIL.LOCAL/v1", true},
	{"https://local/v1", false},
	{"https://lan/v1", false},
	{"https://xn--localhost-.example/v1", false},
	{"https://xn--80ak6aa92e.com/v1", false},
	{"https://127.0.0.1.nip.io/v1", false},
	{"https://10.0.0.1.evil.example/v1", false},
	{"https://0.0.0.0/v1", false},
	{"https://2130706433/v1", false},
	{"https://0x7f000001/v1", false},
	{"https://0177.0.0.1/v1", false},
	{"https://127.1/v1", false},
	{"https://10.1/v1", false},
	{"https://[::1]/v1", true},
	{"https://[::]/v1", false},
	{"https://[::ffff:127.0.0.1]/v1", true},
	{"https://[::ffff:10.0.0.1]/v1", true},
	{"https://[::ffff:8.8.8.8]/v1", false},
	{"https://[::ffff:100.64.0.1]/v1", true},
	{"https://[64:ff9b::a00:1]/v1", false}, // NAT64 of 10.0.0.1: leaves the computer
	{"https://[2002:a00:1::]/v1", false},   // 6to4 of 10.0.0.1
	{"https://[fe80::1%25eth0]/v1", true},
	{"https://[FE80::1%25ETH0]/v1", true},
	{"https://[fc00::1]/v1", true},
	{"https://[2001:db8::1]/v1", false},
	{"https://169.254.169.254/v1", true}, // link-local: also cloud metadata, but https only and never with a cloud key in it
	{"https://100.63.255.255/v1", false},
	{"https://100.128.0.0/v1", false},
	{"https://172.32.0.1/v1", false},
	{"https://192.169.0.1/v1", false},
	{"https://8.8.8.8/v1", false},
}

func TestIsLocalOddHosts(t *testing.T) {
	for _, tt := range oddHosts {
		if got := IsLocal(AdapterOpenAI, tt.url); got != tt.local {
			t.Errorf("IsLocal(%q) = %t, want %t", tt.url, got, tt.local)
		}
		if IsLocal(AdapterAnthropic, tt.url) {
			t.Errorf("IsLocal(Anthropic, %q) = true", tt.url)
		}
	}
}

// TestRouterNeverSendsPersonalToOddHosts: a personal request with no
// consent never reaches a slot whose base URL only looks local.
func TestRouterNeverSendsPersonalToOddHosts(t *testing.T) {
	e := newRouterEnv(t)
	for _, tt := range oddHosts {
		if tt.local {
			continue
		}
		e.slot(t, AdapterOpenAI, tt.url, "odd")
	}
	e.slot(t, AdapterAnthropic, "http://localhost:11434", "claude")
	_, err := e.do(t, Request{Personal: true})
	if !errors.Is(err, ErrNoSlot) {
		t.Errorf("personal request = %v, want ErrNoSlot", err)
	}
	if c := e.ai.count("odd") + e.ai.count("claude"); c != 0 {
		t.Errorf("a personal request reached %d non-local slots", c)
	}
	// Consent for one origin does not cover another.
	e.r.SetCloudConsent(func(_ context.Context, c SlotConfig) bool {
		return Fingerprint(c) == "openai|https://8.8.8.8/v1|odd"
	})
	if rep, err := e.do(t, Request{Personal: true}); err != nil || e.row(t, rep.SlotID).BaseUrl != "https://8.8.8.8/v1" {
		t.Errorf("with consent for one slot = %+v, %v", rep, err)
	}
	if e.ai.count("odd") != 1 {
		t.Errorf("odd slots asked %d times, want 1", e.ai.count("odd"))
	}
}

// FuzzIsLocalTarget: when IsLocal says a base URL is local, the host the
// HTTP transport would dial for it is local by an independent reading.
func FuzzIsLocalTarget(f *testing.F) {
	for _, tt := range oddHosts {
		f.Add(tt.url)
	}
	f.Add("https://box.tail1.ts.net/v1")
	f.Add("https://gpu.home.arpa/v1")
	f.Add("https://\u24c1ocalhost/v1")
	f.Add("https://evil.example\u3002local/")
	f.Add("https://a\u00ad.local/")
	f.Fuzz(func(t *testing.T, raw string) {
		check := func(s string) {
			if !IsLocal(AdapterOpenAI, s) {
				return
			}
			u, err := url.Parse(s)
			if err != nil {
				t.Fatalf("IsLocal(%q) = true for a URL that does not parse", s)
			}
			if h := dialedHost(u); !localOracle(h) {
				t.Fatalf("IsLocal(%q) = true, but the transport dials %q", s, h)
			}
		}
		check(raw)
		// The router reads the stored, tidied URL. Tidying may turn local
		// into not local (the user is then asked), never the reverse.
		if got, err := CheckBaseURL(raw); err == nil {
			check(got)
			if IsLocal(AdapterOpenAI, got) && !IsLocal(AdapterOpenAI, strings.TrimSpace(raw)) {
				t.Fatalf("tidying %q into %q made it local", raw, got)
			}
		}
	})
}

// FuzzFingerprint: consent is given per fingerprint, so two slots share one
// only if they send to the same server and model with the same adapter.
func FuzzFingerprint(f *testing.F) {
	f.Add("https://api.example.com/v1", "gpt", "https://API.example.com:443/other", "gpt")
	f.Add("https://a.example", "x|y", "https://a.example|x", "y")
	f.Add("https://a.example:8443", "m", "https://a.example", "8443|m")
	f.Add("https://[fe80::1%25eth0]/", "m", "https://[fe80::1%25ETH0]/", "m")
	f.Add("http://localhost:80/v1", "m", "http://localhost/v1", "m")
	f.Fuzz(func(t *testing.T, base1, model1, base2, model2 string) {
		b1, err1 := CheckBaseURL(base1)
		b2, err2 := CheckBaseURL(base2)
		if err1 != nil || err2 != nil {
			return
		}
		for _, a := range []Adapter{AdapterOpenAI, AdapterAnthropic} {
			c1 := SlotConfig{Adapter: a, BaseURL: b1, Model: model1}
			c2 := SlotConfig{Adapter: a, BaseURL: b2, Model: model2}
			if Fingerprint(c1) != Fingerprint(c2) {
				continue
			}
			if model1 != model2 {
				t.Fatalf("slots for models %q and %q share a fingerprint %q", model1, model2, Fingerprint(c1))
			}
			u1, u2 := mustParse(t, b1), mustParse(t, b2)
			if hostKey(u1) != hostKey(u2) {
				t.Fatalf("%q and %q share a fingerprint but reach %s and %s", b1, b2, hostKey(u1), hostKey(u2))
			}
			if u1.Scheme != u2.Scheme {
				t.Fatalf("%q and %q share a fingerprint but use %s and %s", b1, b2, u1.Scheme, u2.Scheme)
			}
		}
	})
}

func mustParse(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatalf("parse %q: %v", s, err)
	}
	return u
}

// TestIsLocalTailscaleFunnel: a *.ts.net name is the user's own device only
// when it is on the user's own tailnet. Tailscale Funnel publishes devices
// from anybody's tailnet under *.ts.net, on public addresses with valid
// certificates, so a Funnel URL for someone else's model server counts as
// local today and the user's resume goes there with no cloud opt-in.
//
// IsLocal goes by the name alone, so the router also resolves a name
// that is local only by its suffix before personal data goes to it
// (staysLocal), and refuses it unless every address is local.
func TestIsLocalTailscaleFunnel(t *testing.T) {
	r := &Router{lookup: func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("203.0.113.40")}, nil // Funnel answers publicly
	}}
	cfg := SlotConfig{Adapter: AdapterOpenAI, BaseURL: "https://free-llm.tail9f2c1.ts.net/v1"}
	if r.staysLocal(context.Background(), cfg) {
		t.Error("a Funnel URL on someone else's tailnet counts as local")
	}
	r.lookup = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("100.88.1.9")}, nil
	}
	if !r.staysLocal(context.Background(), cfg) {
		t.Error("a host on the user's own tailnet does not count as local")
	}
}
