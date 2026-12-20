package ollama

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// DefaultAddr is where a user's own Ollama listens unless configured
// otherwise.
const DefaultAddr = "127.0.0.1:11434"

// API errors.
var (
	// ErrNotLocal means an address is not this computer. Zelverra speaks
	// plain http only to 127.0.0.1.
	ErrNotLocal = errors.New("ollama must be on this computer (127.0.0.1)")
	// ErrBadModelName means a model name has characters Ollama does not
	// use.
	ErrBadModelName = errors.New("that is not an ollama model name")
)

const (
	maxJSONBody   = 4 << 20
	maxPullLine   = 1 << 20
	pullIdleLimit = 5 * time.Minute
)

// apiClient talks to Ollama on this computer: no proxy, no redirects.
var apiClient = &http.Client{
	Transport: &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		ResponseHeaderTimeout: 60 * time.Second,
		IdleConnTimeout:       30 * time.Second,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// baseURL checks that addr ("host:port") is a loopback address and returns
// its http base URL. "localhost" counts as 127.0.0.1.
func baseURL(addr string) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrNotLocal, err)
	}
	if strings.EqualFold(host, "localhost") {
		host = "127.0.0.1"
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.Unmap().IsLoopback() || ip.Zone() != "" {
		return "", ErrNotLocal
	}
	// Digits only: strconv.Atoi would take "+80", which no URL parser
	// reads as a port.
	if port == "" || len(port) > 5 || strings.Trim(port, "0123456789") != "" {
		return "", fmt.Errorf("%w: bad port %q", ErrNotLocal, port)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("%w: bad port %q", ErrNotLocal, port)
	}
	return "http://" + net.JoinHostPort(ip.Unmap().String(), port), nil
}

// modelName matches names like "qwen3.5:0.8b" or "library/llama3:8b".
var modelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._\-/:]{0,199}$`)

// checkModel accepts a model name: [host[:port]/][namespace/]model[:tag],
// with every part non-empty, a colon only in the host and before the tag,
// and nothing that could change the JSON or path it is put in.
func checkModel(name string) error {
	if !modelName.MatchString(name) || strings.Contains(name, "..") {
		return ErrBadModelName
	}
	parts := strings.Split(name, "/")
	for i, p := range parts {
		if p == "" {
			return ErrBadModelName
		}
		host, port, hasPort := strings.Cut(p, ":")
		switch {
		case i == len(parts)-1:
			// model[:tag]
			if host == "" || (hasPort && (port == "" || strings.Contains(port, ":"))) {
				return ErrBadModelName
			}
		case i == 0 && len(parts) > 1:
			// host[:port]
			if hasPort && (host == "" || port == "" || strings.Contains(port, ":")) {
				return ErrBadModelName
			}
		case hasPort:
			return ErrBadModelName
		}
	}
	return nil
}

// ServerVersion asks the Ollama at addr for its version.
func ServerVersion(ctx context.Context, addr string) (string, error) {
	base, err := baseURL(addr)
	if err != nil {
		return "", err
	}
	var out struct {
		Version string `json:"version"`
	}
	if err := getJSON(ctx, base+"/api/version", &out); err != nil {
		return "", fmt.Errorf("ask ollama for its version: %w", err)
	}
	if out.Version == "" {
		return "", errors.New("ask ollama for its version: no version in the answer")
	}
	return out.Version, nil
}

// Existing describes an Ollama the user installed themselves.
type Existing struct {
	// Running means an Ollama answers at Addr.
	Running bool
	Addr    string
	Version string
	// Path is the ollama program found on this computer, if any. An
	// Ollama can be installed (Path set) but not running; Zelverra never
	// starts the user's own copy.
	Path string
}

// Installed reports whether any Ollama was found, running or not.
func (e Existing) Installed() bool { return e.Running || e.Path != "" }

// FindExisting looks for the user's own Ollama: one answering at
// OLLAMA_HOST (when that is on this computer) or on 127.0.0.1:11434, and
// an ollama program on PATH or in its usual install folders.
func FindExisting(ctx context.Context) Existing {
	var e Existing
	for _, addr := range probeAddrs() {
		pctx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
		v, err := ServerVersion(pctx, addr)
		cancel()
		if err == nil {
			e.Running, e.Addr, e.Version = true, addr, v
			break
		}
	}
	e.Path = findBinary()
	return e
}

// probeAddrs lists where to look: OLLAMA_HOST first, when it is set and
// on this computer, then the default port.
func probeAddrs() []string {
	var addrs []string
	if h := strings.TrimSpace(os.Getenv("OLLAMA_HOST")); h != "" {
		h = strings.TrimPrefix(strings.TrimPrefix(h, "http://"), "https://")
		h = strings.TrimSuffix(h, "/")
		if _, _, err := net.SplitHostPort(h); err != nil {
			h = net.JoinHostPort(h, "11434")
		}
		if _, err := baseURL(h); err == nil && h != DefaultAddr {
			addrs = append(addrs, h)
		}
	}
	return append(addrs, DefaultAddr)
}

// findBinary returns the user's ollama program, or "". GUI apps often get
// a short PATH, so the usual install folders are checked too.
func findBinary() string {
	if p, err := exec.LookPath("ollama"); err == nil {
		return p
	}
	var candidates []string
	switch runtime.GOOS {
	case "windows":
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			candidates = append(candidates, filepath.Join(d, "Programs", "Ollama", "ollama.exe"))
		}
	case "darwin":
		candidates = append(candidates,
			"/Applications/Ollama.app/Contents/Resources/ollama",
			"/usr/local/bin/ollama", "/opt/homebrew/bin/ollama")
	default:
		candidates = append(candidates, "/usr/local/bin/ollama", "/usr/bin/ollama")
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && info.Mode().IsRegular() {
			return c
		}
	}
	return ""
}

// Has reports whether the Ollama at addr has model. A name without a tag
// means its ":latest" tag, as in Ollama.
func Has(ctx context.Context, addr, model string) (bool, error) {
	if err := checkModel(model); err != nil {
		return false, err
	}
	base, err := baseURL(addr)
	if err != nil {
		return false, err
	}
	var out struct {
		Models []struct {
			Name  string `json:"name"`
			Model string `json:"model"`
		} `json:"models"`
	}
	if err := getJSON(ctx, base+"/api/tags", &out); err != nil {
		return false, fmt.Errorf("list ollama models: %w", err)
	}
	want := withTag(model)
	for _, m := range out.Models {
		if strings.EqualFold(withTag(m.Name), want) || strings.EqualFold(withTag(m.Model), want) {
			return true, nil
		}
	}
	return false, nil
}

// ErrModelNotFound means the Ollama has no model by that name.
var ErrModelNotFound = errors.New("ollama has no such model")

// ValidModelName reports whether name looks like an Ollama model name, as
// every function here requires.
func ValidModelName(name string) bool { return checkModel(name) == nil }

// Digest returns model's digest as the Ollama at addr lists it: it changes
// whenever the model is made again with other settings. A model that is
// not there gives ErrModelNotFound.
func Digest(ctx context.Context, addr, model string) (string, error) {
	if err := checkModel(model); err != nil {
		return "", err
	}
	base, err := baseURL(addr)
	if err != nil {
		return "", err
	}
	var out struct {
		Models []struct {
			Name   string `json:"name"`
			Model  string `json:"model"`
			Digest string `json:"digest"`
		} `json:"models"`
	}
	if err := getJSON(ctx, base+"/api/tags", &out); err != nil {
		return "", fmt.Errorf("list ollama models: %w", err)
	}
	want := withTag(model)
	for _, m := range out.Models {
		if strings.EqualFold(withTag(m.Name), want) || strings.EqualFold(withTag(m.Model), want) {
			if m.Digest == "" {
				return "", fmt.Errorf("list ollama models: %s has no digest", model)
			}
			return m.Digest, nil
		}
	}
	return "", fmt.Errorf("%s: %w", model, ErrModelNotFound)
}

// ModelInfo is what /api/show says about a model, the parts that change
// how it answers: its Modelfile parameters, prompt template, system
// prompt, saved messages and adapters.
type ModelInfo struct {
	// Parameters maps each PARAMETER name to its values, in order (stop
	// can repeat).
	Parameters map[string][]string
	Template   string
	System     string
	// Messages are its MESSAGE lines, "role: content".
	Messages []string
	// Adapters are its ADAPTER lines.
	Adapters []string
}

// Show asks the Ollama at addr about model. A model that is not there
// gives ErrModelNotFound.
func Show(ctx context.Context, addr, model string) (ModelInfo, error) {
	if err := checkModel(model); err != nil {
		return ModelInfo{}, err
	}
	base, err := baseURL(addr)
	if err != nil {
		return ModelInfo{}, err
	}
	body, _ := json.Marshal(map[string]string{"model": model})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/show", bytes.NewReader(body))
	if err != nil {
		return ModelInfo{}, fmt.Errorf("show %s: %w", model, err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := apiClient.Do(req)
	if err != nil {
		return ModelInfo{}, fmt.Errorf("show %s: %w", model, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return ModelInfo{}, fmt.Errorf("show %s: %w", model, ErrModelNotFound)
	}
	if resp.StatusCode != http.StatusOK {
		return ModelInfo{}, fmt.Errorf("show %s: %w", model, apiError(resp))
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONBody+1))
	if err != nil {
		return ModelInfo{}, fmt.Errorf("show %s: %w", model, err)
	}
	if len(b) > maxJSONBody {
		return ModelInfo{}, fmt.Errorf("show %s: ollama's answer is too long", model)
	}
	var out struct {
		Modelfile  string `json:"modelfile"`
		Parameters string `json:"parameters"`
		Template   string `json:"template"`
		System     string `json:"system"`
		Messages   []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return ModelInfo{}, fmt.Errorf("show %s: read ollama's answer: %w", model, err)
	}
	info := ModelInfo{Parameters: map[string][]string{}, Template: out.Template, System: out.System}
	for _, line := range strings.Split(out.Parameters, "\n") {
		name, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		if name == "" {
			continue
		}
		info.Parameters[name] = append(info.Parameters[name], strings.TrimSpace(value))
	}
	for _, m := range out.Messages {
		info.Messages = append(info.Messages, m.Role+": "+m.Content)
	}
	for _, line := range strings.Split(out.Modelfile, "\n") {
		line = strings.TrimSpace(line)
		if len(line) > len("ADAPTER ") && strings.EqualFold(line[:len("ADAPTER ")], "ADAPTER ") {
			info.Adapters = append(info.Adapters, strings.TrimSpace(line[len("ADAPTER "):]))
		}
	}
	return info, nil
}

// addSat adds two counts of zero or more, stopping at math.MaxInt64.
func addSat(a, b int64) int64 {
	if b > math.MaxInt64-a {
		return math.MaxInt64
	}
	return a + b
}

func withTag(name string) string {
	if name == "" {
		return ""
	}
	if i := strings.LastIndex(name, "/"); !strings.Contains(name[i+1:], ":") {
		return name + ":latest"
	}
	return name
}

// Pull downloads model into the Ollama at addr, reporting bytes done and
// total summed over the model's layers. Ollama skips layers it already
// has, so a pull after an interruption resumes.
func Pull(ctx context.Context, addr, model string, progress func(done, total int64)) error {
	if err := checkModel(model); err != nil {
		return err
	}
	base, err := baseURL(addr)
	if err != nil {
		return err
	}
	type layer struct{ done, total int64 }
	layers := map[string]layer{}
	var order []string
	// sum adds up the layers, stopping at math.MaxInt64 rather than
	// wrapping round to a negative total.
	sum := func() (done, total int64) {
		for _, d := range order {
			done = addSat(done, layers[d].done)
			total = addSat(total, layers[d].total)
		}
		return done, total
	}
	err = postStream(ctx, base+"/api/pull", map[string]any{"model": model, "stream": true}, func(line []byte) (bool, error) {
		var msg struct {
			Status    string `json:"status"`
			Digest    string `json:"digest"`
			Total     int64  `json:"total"`
			Completed int64  `json:"completed"`
		}
		if err := json.Unmarshal(line, &msg); err != nil {
			return false, fmt.Errorf("read progress: %w", err)
		}
		if msg.Status == "success" {
			if progress != nil {
				_, total := sum()
				progress(total, total)
			}
			return true, nil
		}
		if msg.Digest != "" && msg.Total > 0 {
			if _, ok := layers[msg.Digest]; !ok {
				order = append(order, msg.Digest)
			}
			// Ollama is not ours to trust: a negative count is 0, and a
			// layer is never more than done.
			layers[msg.Digest] = layer{done: min(max(msg.Completed, 0), msg.Total), total: msg.Total}
			if progress != nil {
				progress(sum())
			}
		}
		return false, nil
	})
	if err != nil {
		return fmt.Errorf("pull %s: %w", model, err)
	}
	return nil
}

// Create makes model in the Ollama at addr from the model from, which it
// must already have, with params (Modelfile parameters such as
// "num_ctx") on top of from's own. The new model shares from's files, so
// nothing downloads; creating it again replaces it.
func Create(ctx context.Context, addr, model, from string, params map[string]any) error {
	if err := checkModel(model); err != nil {
		return err
	}
	if err := checkModel(from); err != nil {
		return err
	}
	base, err := baseURL(addr)
	if err != nil {
		return err
	}
	body := map[string]any{"model": model, "from": from, "stream": true}
	if len(params) > 0 {
		body["parameters"] = params
	}
	err = postStream(ctx, base+"/api/create", body, func(line []byte) (bool, error) {
		var msg struct {
			Status string `json:"status"`
		}
		if err := json.Unmarshal(line, &msg); err != nil {
			return false, fmt.Errorf("read progress: %w", err)
		}
		return msg.Status == "success", nil
	})
	if err != nil {
		return fmt.Errorf("create %s from %s: %w", model, from, err)
	}
	return nil
}

// postStream posts body as JSON to url and hands each line of Ollama's
// streamed answer to line until it reports done. A line with an "error"
// ends it with that error, as does an answer that ends before done or
// sends nothing for pullIdleLimit.
func postStream(ctx context.Context, url string, body any, line func([]byte) (done bool, err error)) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := apiClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return apiError(resp)
	}

	stall := errors.New("ollama stopped sending progress")
	r := &idleReader{r: resp.Body, timer: time.AfterFunc(pullIdleLimit, func() { cancel(stall) }), idle: pullIdleLimit}
	defer r.timer.Stop()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), maxPullLine)
	for sc.Scan() {
		l := bytes.TrimSpace(sc.Bytes())
		if len(l) == 0 {
			continue
		}
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(l, &e) == nil && e.Error != "" {
			return fmt.Errorf("ollama says: %s", e.Error)
		}
		done, err := line(l)
		if err != nil {
			return err
		}
		if done {
			return nil
		}
	}
	if err := sc.Err(); err != nil {
		if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
			return cause
		}
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return errors.New("ollama stopped before it finished")
}

// Delete removes model from the Ollama at addr. A model that is not there
// counts as deleted.
func Delete(ctx context.Context, addr, model string) error {
	if err := checkModel(model); err != nil {
		return err
	}
	base, err := baseURL(addr)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]string{"model": model})
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, base+"/api/delete", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("delete %s: %w", model, err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := apiClient.Do(req)
	if err != nil {
		return fmt.Errorf("delete %s: %w", model, err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK, http.StatusNotFound:
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxJSONBody))
		return nil
	}
	return fmt.Errorf("delete %s: %w", model, apiError(resp))
}

func getJSON(ctx context.Context, url string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := apiClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return apiError(resp)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONBody+1))
	if err != nil {
		return err
	}
	if len(b) > maxJSONBody {
		return errors.New("ollama's answer is too long")
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("read ollama's answer: %w", err)
	}
	return nil
}

// apiError reads Ollama's {"error": "..."} body.
func apiError(resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(b, &e) == nil && e.Error != "" {
		return fmt.Errorf("ollama answered %s: %s", resp.Status, e.Error)
	}
	return fmt.Errorf("ollama answered %s", resp.Status)
}

// WarmKeepAlive is how long Warm asks Ollama to keep the model loaded.
const WarmKeepAlive = keepAlive

// Warm asks the Ollama at addr to load model into memory, so the first
// real request does not wait for it (loading can take a minute on a
// processor). It sends a generate request with an empty prompt, which
// loads the model and answers without generating anything.
func Warm(ctx context.Context, addr, model string) error {
	if err := checkModel(model); err != nil {
		return err
	}
	base, err := baseURL(addr)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]any{"model": model, "prompt": "", "stream": false, "keep_alive": WarmKeepAlive})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/generate", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("warm up %s: %w", model, err)
	}
	req.Header.Set("Content-Type", "application/json")
	// Loading can outlast apiClient's header timeout: no client timeout,
	// ctx bounds it.
	resp, err := warmClient.Do(req)
	if err != nil {
		return fmt.Errorf("warm up %s: %w", model, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("warm up %s: %w", model, apiError(resp))
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxJSONBody))
	return nil
}

// warmClient is apiClient without the header timeout.
var warmClient = &http.Client{
	Transport: &http.Transport{
		Proxy:           nil,
		DialContext:     (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		IdleConnTimeout: 30 * time.Second,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}
