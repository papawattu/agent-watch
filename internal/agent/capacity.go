package agent

// Capacity (D151): which serving endpoint an agent's harness uses, how many concurrent requests
// it takes well, and pools of interchangeable models spread across endpoints
// (docs/specs/subagents.md §1).

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"agent-watch/internal/runtime"
	"agent-watch/internal/tmux"
)

// Endpoint is the serving endpoint an agent runs on, and its slots.
type Endpoint struct {
	Name  string // a pi provider, "anthropic", or "" (nothing aw can count, such as shell)
	Slots int    // concurrent requests it takes well; 0 = no limit
	Local bool   // served from a loopback, private or .local address
}

// Endpoints is each running local agent's endpoint, read from the harness it was started with.
// An endpoint without an [endpoints] entry gets 1 slot when local, and no limit when hosted.
func (m *Manager) Endpoints() (map[string]Endpoint, error) {
	urls, err := m.piURLs()
	if err != nil {
		return nil, err
	}
	out := map[string]Endpoint{}
	for _, a := range m.Config.Agents {
		if a.Remote() || !m.Tmux.HasSession(tmux.SessionName(a.Name)) {
			continue
		}
		e, ok := m.record(a.Name)
		if !ok {
			continue
		}
		ep := Endpoint{Name: endpointOf(e.Runtime, e.Model)}
		if ep.Name == "" {
			continue
		}
		ep.Local = e.Runtime == "pi" && LocalURL(urls[ep.Name])
		if ep.Local {
			ep.Slots = 1
		}
		if c, ok := m.Config.Endpoints[ep.Name]; ok && c.Slots != nil {
			ep.Slots = *c.Slots
		}
		out[a.Name] = ep
	}
	return out, nil
}

// Use is the endpoint an agent's harness sends its requests to, and that endpoint's base URL
// from pi's models.json ("" for Claude Code's, or a provider pi knows by itself) (D201).
type Use struct {
	Endpoint string
	URL      string
}

// Uses is each local agent's endpoint, running or not: the harness it runs on, else the one it
// would start on. An agent whose harness can't be resolved is left out.
func (m *Manager) Uses() (map[string]Use, error) {
	urls, err := m.piURLs()
	if err != nil {
		return nil, err
	}
	out := map[string]Use{}
	for _, a := range m.Config.Agents {
		if a.Remote() {
			continue
		}
		e, err := m.Effective(a.Name)
		if err != nil {
			continue
		}
		u := Use{Endpoint: endpointOf(e.Runtime, e.Model)}
		if u.Endpoint == "" {
			continue
		}
		if e.Runtime == "pi" {
			u.URL = urls[u.Endpoint]
		}
		out[a.Name] = u
	}
	return out, nil
}

// endpointOf is the endpoint a harness sends its requests to: pi's provider, or anthropic for
// Claude Code.
func endpointOf(runtime, model string) string {
	switch runtime {
	case "pi":
		if p, _, ok := strings.Cut(model, "/"); ok {
			return p
		}
	case "claude-code":
		return "anthropic"
	}
	return ""
}

// Warming is how the harness an agent runs on takes the cache warmer's heartbeat, or why it can't
// (D249).
func (m *Manager) Warming(name string) (runtime.Warming, error) {
	e, ok := m.record(name)
	if !ok {
		return runtime.Warming{}, fmt.Errorf("aw has no record of what %s was started on", name)
	}
	a, err := runtime.For(e.Runtime)
	if err != nil {
		return runtime.Warming{}, err
	}
	return a.Warming()
}

// Input is what stands in an agent's input line on a screen captured with its colours; seen is false
// when aw finds no input line there (D251).
func (m *Manager) Input(name, screen string) (text string, seen bool) {
	e, ok := m.record(name)
	if !ok {
		return "", false
	}
	a, err := runtime.For(e.Runtime)
	if err != nil {
		return "", false
	}
	return a.Input(screen)
}

// ShowsInput is whether aw knows the input line of what an agent runs on (D256).
func (m *Manager) ShowsInput(name string) bool {
	e, ok := m.record(name)
	if !ok {
		return false
	}
	a, err := runtime.For(e.Runtime)
	return err == nil && a.ShowsInput()
}

// piURLs is each pi provider's baseUrl, from the models.json pi reads. No file: none.
func (m *Manager) piURLs() (map[string]string, error) {
	out := map[string]string{}
	if m.PiHome == "" {
		return out, nil
	}
	path := filepath.Join(m.PiHome, "models.json")
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return out, nil
	} else if err != nil {
		return nil, err
	}
	var f struct {
		Providers map[string]struct {
			BaseURL string `json:"baseUrl"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for name, p := range f.Providers {
		out[name] = p.BaseURL
	}
	return out, nil
}

// LocalURL reports whether a base URL's host is loopback, private or .local.
func LocalURL(u string) bool {
	parsed, err := url.Parse(u)
	if err != nil {
		return false
	}
	host := parsed.Hostname()
	if host == "localhost" || strings.HasSuffix(host, ".local") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate())
}

// record is the harness an agent was last started with, from its record.
func (m *Manager) record(name string) (Effective, bool) {
	raw, err := os.ReadFile(m.harnessFile(name))
	if err != nil {
		return Effective{}, false
	}
	var e Effective
	if json.Unmarshal(raw, &e) != nil {
		return Effective{}, false
	}
	return e, true
}

// pick is the member of pool with the fewest running agents on it, other than self. A tie goes
// to the member self ran on last, so a restart keeps its place, then to pool order.
func (m *Manager) pick(self, pool string) (string, error) {
	members, ok := m.Config.Pools[pool]
	if !ok {
		return "", fmt.Errorf("unknown pool %q: define it under [pools] in aw.toml", pool)
	}
	on := map[string]int{}
	for _, a := range m.Config.Agents {
		if a.Name == self || a.Remote() || !m.Tmux.HasSession(tmux.SessionName(a.Name)) {
			continue
		}
		if e, ok := m.record(a.Name); ok {
			on[e.Model]++
		}
	}
	prev := ""
	if e, ok := m.record(self); ok && e.Pool == pool {
		prev = e.Model
	}
	best := members[0]
	for _, mb := range members[1:] {
		if on[mb] < on[best] || on[mb] == on[best] && mb == prev {
			best = mb
		}
	}
	return best, nil
}
