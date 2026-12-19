package ai

import (
	"errors"
	"net"
	"net/netip"
	"net/url"
	"strings"
)

// maxBaseURL caps a base URL's length in bytes.
const maxBaseURL = 2048

// CheckBaseURL validates and tidies an OpenAI-compatible base URL. It must
// be https, except plain http to this computer (localhost, 127.0.0.1, ::1):
// Ollama speaks only plain http, and that traffic never leaves the machine.
// It returns the URL without a trailing slash.
func CheckBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("enter the provider's base URL")
	}
	if len(raw) > maxBaseURL {
		return "", errors.New("the base URL is too long")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		// The input isn't repeated: a key pasted into the wrong field
		// would end up in the error.
		return "", errors.New("that is not a web address: enter one like https://api.example.com/v1")
	}
	if u.User != nil {
		return "", errors.New("put the API key in its own field, not in the address")
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" || strings.Contains(raw, "#") {
		return "", errors.New("the base URL can't have a ? or # part")
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopback(u.Hostname()) {
			return "", errors.New("use https: plain http is allowed only for a model on this computer (localhost)")
		}
	default:
		return "", errors.New("the base URL must start with https://")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	return u.String(), nil
}

// IsLocal reports whether a slot's traffic stays on this computer or the
// user's own network: a loopback or private address, or a name that only
// resolves inside a home network. Anthropic slots are never local.
func IsLocal(adapter Adapter, baseURL string) bool {
	if adapter != AdapterOpenAI {
		return false
	}
	u, err := url.Parse(baseURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if isLoopback(host) {
		return true
	}
	if a, err := netip.ParseAddr(host); err == nil {
		return localAddr(a)
	}
	for _, suffix := range []string{".local", ".lan", ".home.arpa", ".internal", ".ts.net"} {
		if strings.HasSuffix(host, suffix) {
			return true
		}
	}
	return false
}

// localAddr reports whether an address is on this computer or a private
// network: loopback, private, link-local, or Tailscale's range.
func localAddr(a netip.Addr) bool {
	a = a.Unmap()
	return a.IsLoopback() || a.IsPrivate() || a.IsLinkLocalUnicast() || cgnat.Contains(a)
}

// cgnat is 100.64.0.0/10, which Tailscale uses for devices on the user's
// own network.
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Origin is a base URL's scheme, host and port, lower-cased, without a
// default port: "https://API.example.com:443/v1" gives
// "https://api.example.com". Two addresses with the same origin reach the
// same server.
func Origin(base string) string {
	u, err := url.Parse(base)
	if err != nil {
		return base
	}
	scheme, host, port := strings.ToLower(u.Scheme), strings.ToLower(u.Hostname()), u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return scheme + "://" + host
}

// Fingerprint names where a slot sends requests: its adapter, origin,
// path and model. Consent to send personal data is given per fingerprint,
// so a slot edited to a new server, path or model needs a new opt-in. The
// path counts because some gateways serve several providers from one host
// and pick the provider by path.
func Fingerprint(c SlotConfig) string {
	return string(c.Adapter) + "|" + Origin(c.BaseURL) + basePath(c.BaseURL) + "|" + c.Model
}

// basePath is a base URL's path without a trailing slash, as sent: paths
// are case-sensitive, so case is kept.
func basePath(base string) string {
	u, err := url.Parse(base)
	if err != nil {
		return ""
	}
	return strings.TrimRight(u.EscapedPath(), "/")
}
