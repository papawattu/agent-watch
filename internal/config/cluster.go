package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Cluster is ~/.config/aw/cluster.toml: the limits every project on this machine shares,
// because their Loops run on the same sandbox nodes and their models on the same GPUs
// (docs/specs/auto-loops.md A1, D159).
type Cluster struct {
	Loops ClusterLoops `toml:"loops"`
	// Endpoints' slot counts override each project's own [endpoints] entries.
	Endpoints map[string]Endpoint `toml:"endpoints"`
	// Groups name endpoints that share hardware: load on one counts on all of them.
	Groups map[string]Group `toml:"groups"`
}

// Group is endpoints serving from the same hardware, and how many requests it takes in all.
type Group struct {
	Endpoints []string `toml:"endpoints"`
	Slots     int      `toml:"slots"` // the hardware's capacity; 0 = no group limit
	// Metrics are the group's vLLM servers' /metrics URLs (D180). When aw can read them, it
	// gates on the servers' real load, not on busy agents: the group is full while vLLM has
	// more than MaxWaiting requests queued, a server's KV cache is at MaxKV (0-1) or more, or
	// Burst new turns started in the last Window. Unreadable, aw counts slots as before.
	Metrics    []string `toml:"metrics"`
	MaxWaiting int      `toml:"max_waiting"` // default 0
	MaxKV      float64  `toml:"max_kv"`      // default 0.9
	Burst      int      `toml:"burst"`       // default 2
	Window     Duration `toml:"window"`      // default 30s
}

// ClusterLoops limits the coxswain Loops of every project together.
type ClusterLoops struct {
	MaxActive    int    `toml:"max_active"`     // Loops running at once; 0 = no limit
	TokensPerDay int64  `toml:"tokens_per_day"` // all Loops' tokens per UTC day; 0 = no limit
	Endpoint     string `toml:"endpoint"`       // the [endpoints] name the Loops' model counts against
}

// ClusterPath is where the cluster file is: $AW_CLUSTER_CONFIG, else $XDG_CONFIG_HOME/aw, else
// ~/.config/aw.
func ClusterPath(getenv func(string) string) string {
	if p := getenv("AW_CLUSTER_CONFIG"); p != "" {
		return p
	}
	dir := getenv("XDG_CONFIG_HOME")
	if dir == "" {
		dir = filepath.Join(getenv("HOME"), ".config")
	}
	return filepath.Join(dir, "aw", "cluster.toml")
}

// LoadCluster reads the cluster file. A missing file is no shared limits, not an error.
func LoadCluster(path string) (*Cluster, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &Cluster{}, nil
	} else if err != nil {
		return nil, err
	}
	c, err := ParseCluster(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// ParseCluster decodes and checks cluster.toml content.
func ParseCluster(data []byte) (*Cluster, error) {
	var c Cluster
	md, err := toml.NewDecoder(bytes.NewReader(data)).Decode(&c)
	if err != nil {
		return nil, err
	}
	if und := md.Undecoded(); len(und) > 0 {
		keys := make([]string, len(und))
		for i, k := range und {
			keys[i] = k.String()
		}
		return nil, fmt.Errorf("unknown keys: %s", strings.Join(keys, ", "))
	}
	for name, e := range c.Endpoints {
		if e.CacheLife.D != 0 || e.Warmer != (CacheWarmer{}) { // D249
			return nil, fmt.Errorf("endpoints.%s: cache_life and cache_warmer belong in a project's aw.toml", name)
		}
	}
	if c.Loops.MaxActive < 0 {
		return nil, fmt.Errorf("loops.max_active must not be negative")
	}
	if c.Loops.TokensPerDay < 0 {
		return nil, fmt.Errorf("loops.tokens_per_day must not be negative")
	}
	names := make([]string, 0, len(c.Groups))
	for g := range c.Groups {
		names = append(names, g)
	}
	sort.Strings(names)
	in := map[string]string{}
	for _, g := range names {
		gr := c.Groups[g]
		if gr.Slots < 0 {
			return nil, fmt.Errorf("groups.%s.slots must not be negative", g)
		}
		if gr.MaxWaiting < 0 || gr.Burst < 0 || gr.MaxKV < 0 || gr.MaxKV > 1 || gr.Window.D < 0 { // D180
			return nil, fmt.Errorf("groups.%s: max_waiting, burst and window must not be negative, and max_kv is 0 to 1", g)
		}
		if gr.MaxKV == 0 {
			gr.MaxKV = 0.9
		}
		if gr.Burst == 0 {
			gr.Burst = 2
		}
		if gr.Window.D == 0 {
			gr.Window.D = 30 * time.Second
		}
		c.Groups[g] = gr
		for _, e := range c.Groups[g].Endpoints {
			if prev, ok := in[e]; ok {
				return nil, fmt.Errorf("endpoint %q is in groups %s and %s: an endpoint shares hardware with one group", e, prev, g)
			}
			in[e] = g
		}
	}
	return &c, nil
}
