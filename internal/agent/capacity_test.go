package agent

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent-watch/internal/config"
	"agent-watch/internal/persona"
	"agent-watch/internal/tmux"
	"agent-watch/internal/tmux/tmuxtest"
)

const qwenPool = "[pools]\nqwen = [\"vllm/qwen3.8-27b\", \"vllm-pi6/qwen3.8-27b\", \"vllm-pi8/qwen3.8-27b\"]\n"

const models = `{"providers": {
  "vllm": {"baseUrl": "http://192.168.1.20:8000/v1"},
  "vllm-pi6": {"baseUrl": "http://192.168.1.36:8000/v1"},
  "box": {"baseUrl": "http://localhost:8000/v1"},
  "lan": {"baseUrl": "http://gpu.local:8000/v1"},
  "ten": {"baseUrl": "http://10.1.2.3/v1"},
  "hosted": {"baseUrl": "https://api.example.com/v1"}
}}`

// capSetup builds a manager from aw.toml text and persona front matter, with pi and claude on
// the PATH and a pi agent dir holding models.
func capSetup(t *testing.T, toml string, fronts map[string]string) (*Manager, *tmuxtest.Fake) {
	t.Helper()
	ps, err := persona.Builtins()
	if err != nil {
		t.Fatal(err)
	}
	for name, front := range fronts {
		p, err := persona.Parse([]byte("---\nname: " + name + "\nworkspace: main\n" + front + "---\nYou are {{.Agent}}.\n"))
		if err != nil {
			t.Fatalf("persona %s: %v", name, err)
		}
		ps[name] = p
	}
	cfg, err := config.Parse([]byte(toml), ps)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	pi := filepath.Join(root, "pi")
	if err := os.MkdirAll(pi, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pi, "models.json"), []byte(models), 0o644); err != nil {
		t.Fatal(err)
	}
	f := tmuxtest.New()
	m := &Manager{Root: root, Home: filepath.Join(root, ".aw"), Config: cfg, Tmux: f, AwBin: "/bin/aw", PiHome: pi,
		LookPath: func(p string) error {
			if p == "pi" || p == "claude" {
				return nil
			}
			return errors.New("not found")
		}}
	return m, f
}

func pooled(model string) string { return "harnesses:\n  - runtime: pi\n    model: " + model + "\n" }

// P1 (D151, AC 1): six agents on a three-member pool spread 2/2/2, in pool order; each records
// the pool. A restart keeps the spread, and a tie goes to the member the agent ran on before.
func TestPoolSpreads(t *testing.T) {
	m, f := capSetup(t, "[team]\nb = 6\n"+qwenPool, map[string]string{"b": pooled("pool:qwen")})
	if _, err := m.Up(); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"b-1": "vllm/qwen3.8-27b", "b-2": "vllm-pi6/qwen3.8-27b", "b-3": "vllm-pi8/qwen3.8-27b",
		"b-4": "vllm/qwen3.8-27b", "b-5": "vllm-pi6/qwen3.8-27b", "b-6": "vllm-pi8/qwen3.8-27b"}
	for name, model := range want {
		if e := record(t, m, name); e.Model != model || e.Pool != "qwen" {
			t.Errorf("%s: %+v, want %s", name, e, model)
		}
	}
	for _, c := range f.Created {
		if strings.Contains(c.Cmd, "pool:") {
			t.Fatalf("a pool reached the command: %s", c.Cmd)
		}
	}
	// b-2 (pi6) and b-4 (vllm) stop: both have one agent left. b-2 restarts on pi6, where it
	// was, not on vllm, which comes first in the pool.
	for _, n := range []string{"b-2", "b-4"} {
		if err := f.Kill(tmux.SessionName(n)); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Spawn("b-2"); err != nil {
		t.Fatal(err)
	}
	if e := record(t, m, "b-2"); e.Model != "vllm-pi6/qwen3.8-27b" {
		t.Fatalf("b-2 restarted on %s", e.Model)
	}
	if err := m.Spawn("b-4"); err != nil {
		t.Fatal(err)
	}
	if e := record(t, m, "b-4"); e.Model != "vllm/qwen3.8-27b" {
		t.Fatalf("b-4 restarted on %s", e.Model)
	}
}

// P2 (D151): an unknown pool is an error naming it; Resolve of a stopped agent previews a pick.
func TestPoolErrors(t *testing.T) {
	m, _ := capSetup(t, "[team]\nb = 1\nc = 1\n"+qwenPool, map[string]string{"b": pooled("pool:nope"), "c": pooled("pool:qwen")})
	if err := m.Spawn("b"); err == nil || !strings.Contains(err.Error(), `pool "nope"`) {
		t.Fatalf("unknown pool: %v", err)
	}
	if e, err := m.Resolve("c"); err != nil || e.Model != "vllm/qwen3.8-27b" || e.Pool != "qwen" {
		t.Fatalf("resolve: %+v %v", e, err)
	}
}

// E1 (D151): each running agent's endpoint, slots and locality.
func TestEndpoints(t *testing.T) {
	fronts := map[string]string{
		"lb": pooled("vllm/qwen3.8-27b"), "six": pooled("vllm-pi6/qwen3.8-27b"), "box": pooled("box/m"),
		"lan": pooled("lan/m"), "ten": pooled("ten/m"), "hosted": pooled("hosted/m"), "builtin": pooled("openai/gpt"),
		"cc": "harnesses:\n  - runtime: claude-code\n    model: claude-opus-5-5\n", "off": pooled("vllm/qwen3.8-27b"),
	}
	team := "[team]\n"
	for n := range fronts {
		team += n + " = 1\n"
	}
	m, _ := capSetup(t, team+"[endpoints.vllm]\nslots = 2\n[endpoints.vllm-pi6]\nslots = 0\n", fronts)
	for n := range fronts {
		if n != "off" {
			if err := m.Spawn(n); err != nil {
				t.Fatal(err)
			}
		}
	}
	got, err := m.Endpoints()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Endpoint{
		"lb":      {Name: "vllm", Slots: 2, Local: true},
		"six":     {Name: "vllm-pi6", Slots: 0, Local: true}, // explicitly unlimited
		"box":     {Name: "box", Slots: 1, Local: true},
		"lan":     {Name: "lan", Slots: 1, Local: true},
		"ten":     {Name: "ten", Slots: 1, Local: true},
		"hosted":  {Name: "hosted", Slots: 0},
		"builtin": {Name: "openai", Slots: 0}, // not in models.json: one of pi's own, hosted
		"cc":      {Name: "anthropic", Slots: 0},
	}
	if len(got) != len(want) {
		t.Errorf("got %d endpoints, want %d (a stopped agent has none): %+v", len(got), len(want), got)
	}
	for n, e := range want {
		if got[n] != e {
			t.Errorf("%s: %+v, want %+v", n, got[n], e)
		}
	}
}

// E2 (D151): which addresses are local.
func TestLocalURL(t *testing.T) {
	for u, want := range map[string]bool{
		"http://127.0.0.1:8000/v1": true, "http://[::1]:8000": true, "http://localhost/v1": true,
		"http://192.168.1.20:8000/v1": true, "http://10.0.0.5": true, "http://172.16.3.4": true, "http://gpu.local:1": true,
		"https://api.anthropic.com": false, "http://172.32.0.1": false, "http://8.8.8.8": false, "": false, "::bad": false,
	} {
		if got := LocalURL(u); got != want {
			t.Errorf("%q: %v", u, got)
		}
	}
}

// P4 (D151): resolving a running agent doesn't count the agent against its own member, so
// `aw who` shows the member it would keep.
func TestPoolResolveRunning(t *testing.T) {
	m, _ := capSetup(t, "[team]\nb = 3\n[pools]\nq = [\"vllm-pi6/m\", \"vllm-pi8/m\"]\n", map[string]string{"b": pooled("pool:q")})
	if _, err := m.Up(); err != nil {
		t.Fatal(err)
	}
	if e := record(t, m, "b-3"); e.Model != "vllm-pi6/m" {
		t.Fatalf("b-3 started on %s", e.Model)
	}
	if e, err := m.Resolve("b-3"); err != nil || e.Model != "vllm-pi6/m" {
		t.Fatalf("resolve b-3: %+v %v", e, err)
	}
}

// D201: the endpoint each local agent uses, running or not, with its base URL for the health
// check; Claude Code's (anthropic) has none.
func TestUses(t *testing.T) {
	m, _ := capSetup(t, "[team]\nsix = 1\noff = 1\ncc = 1\n", map[string]string{"six": pooled("vllm-pi6/m"), "off": pooled("vllm/m"),
		"cc": "harnesses:\n  - runtime: claude-code\n    model: claude-opus-5-5\n"})
	if err := m.Spawn("six"); err != nil {
		t.Fatal(err)
	}
	got, err := m.Uses()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Use{"six": {Endpoint: "vllm-pi6", URL: "http://192.168.1.36:8000/v1"}, "off": {Endpoint: "vllm", URL: "http://192.168.1.20:8000/v1"},
		"cc": {Endpoint: "anthropic"}}
	if len(got) != len(want) {
		t.Fatalf("uses: %+v", got)
	}
	for n, u := range want {
		if got[n] != u {
			t.Errorf("%s: %+v, want %+v", n, got[n], u)
		}
	}
}
