package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// D159 (auto-loops A1): ~/.config/aw/cluster.toml holds the limits every project shares.
func TestParseCluster(t *testing.T) {
	c, err := ParseCluster([]byte(`
[loops]
max_active     = 3
tokens_per_day = 50_000_000
endpoint       = "vllm"

[endpoints.vllm]
slots = 2
[endpoints.vllm-pi6]
slots = 1

[groups.qwen-gpus]
endpoints = ["vllm", "vllm-pi6", "vllm-pi8"]
slots     = 2
`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Loops.MaxActive != 3 || c.Loops.TokensPerDay != 50_000_000 || c.Loops.Endpoint != "vllm" {
		t.Fatalf("loops: %+v", c.Loops)
	}
	if s := c.Endpoints["vllm"].Slots; s == nil || *s != 2 {
		t.Fatalf("endpoints: %+v", c.Endpoints)
	}
	if g := c.Groups["qwen-gpus"]; len(g.Endpoints) != 3 || g.Endpoints[2] != "vllm-pi8" || g.Slots != 2 {
		t.Fatalf("groups: %+v", c.Groups)
	}
}

func TestParseClusterRejects(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"unknown key", "[loops]\nmax_activ = 3\n", "unknown keys: loops.max_activ"},
		{"negative max_active", "[loops]\nmax_active = -1\n", "max_active"},
		{"negative budget", "[loops]\ntokens_per_day = -5\n", "tokens_per_day"},
		{"endpoint in two groups", "[groups.a]\nendpoints = [\"x\", \"y\"]\n[groups.b]\nendpoints = [\"y\"]\n", `"y" is in groups a and b`},
		{"negative group slots", "[groups.a]\nendpoints = [\"x\"]\nslots = -1\n", "groups.a.slots"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseCluster([]byte(tc.in))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want an error with %q, got %v", tc.want, err)
			}
		})
	}
}

// A missing file means no shared limits: every project keeps its own behaviour.
func TestLoadClusterMissing(t *testing.T) {
	c, err := LoadCluster(filepath.Join(t.TempDir(), "cluster.toml"))
	if err != nil || c == nil || c.Loops.MaxActive != 0 || len(c.Endpoints) != 0 {
		t.Fatalf("missing file: %+v, %v", c, err)
	}
	p := filepath.Join(t.TempDir(), "cluster.toml")
	os.WriteFile(p, []byte("[loops]\nmax_active = 2\n"), 0o644)
	if c, err := LoadCluster(p); err != nil || c.Loops.MaxActive != 2 {
		t.Fatalf("file: %+v, %v", c, err)
	}
	os.WriteFile(p, []byte("[loops\n"), 0o644)
	if _, err := LoadCluster(p); err == nil || !strings.Contains(err.Error(), p) {
		t.Fatalf("a broken file names itself: %v", err)
	}
}

func TestClusterPath(t *testing.T) {
	env := map[string]string{"HOME": "/h"}
	get := func(k string) string { return env[k] }
	if p := ClusterPath(get); p != "/h/.config/aw/cluster.toml" {
		t.Fatalf("default: %s", p)
	}
	env["XDG_CONFIG_HOME"] = "/x"
	if p := ClusterPath(get); p != "/x/aw/cluster.toml" {
		t.Fatalf("xdg: %s", p)
	}
	env["AW_CLUSTER_CONFIG"] = "/c.toml"
	if p := ClusterPath(get); p != "/c.toml" {
		t.Fatalf("override: %s", p)
	}
}

// D180: a group can name its servers' vLLM metrics, which turn on the load-aware gate, with
// defaults for the limits.
func TestClusterLoadGate(t *testing.T) {
	c, err := ParseCluster([]byte("[groups.q]\nendpoints = [\"vllm\"]\nslots = 4\nmetrics = [\"http://a:8000/metrics\", \"http://b:8000/metrics\"]\n"))
	if err != nil {
		t.Fatal(err)
	}
	g := c.Groups["q"]
	if len(g.Metrics) != 2 || g.MaxWaiting != 0 || g.MaxKV != 0.9 || g.Burst != 2 || g.Window.D != 30*time.Second {
		t.Fatalf("defaults: %+v", g)
	}
	c, err = ParseCluster([]byte("[groups.q]\nendpoints = [\"vllm\"]\nmetrics = [\"http://a/metrics\"]\nmax_waiting = 1\nmax_kv = 0.8\nburst = 3\nwindow = \"1m\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if g = c.Groups["q"]; g.MaxWaiting != 1 || g.MaxKV != 0.8 || g.Burst != 3 || g.Window.D != time.Minute {
		t.Fatalf("set: %+v", g)
	}
	for _, bad := range []string{"max_kv = 1.5", "max_kv = -0.1", "burst = -1", "max_waiting = -1"} {
		if _, err := ParseCluster([]byte("[groups.q]\nendpoints = [\"vllm\"]\nmetrics = [\"http://a/metrics\"]\n" + bad + "\n")); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}
