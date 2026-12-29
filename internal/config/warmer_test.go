package config

import (
	"strings"
	"testing"
	"time"
)

func TestCacheWarmerIsOffByDefault(t *testing.T) {
	c := parse(t, "[team]\nbuilder = 1\n[endpoints.anthropic]\nslots = 2\ncache_life = \"1h\"\n")
	if c.WarmerOn() || c.CacheWarmer("builder", "anthropic").On {
		t.Fatal("the cache warmer is on without a setting")
	}
}

// The project's settings, then the endpoint's, then the agent's: each only where it says something.
func TestCacheWarmerOverrides(t *testing.T) {
	c := parse(t, `
[team]
builder = 2
reviewer = 1
[cache_warmer]
on = true
max_beats = 4
min_context = 60000
[endpoints.anthropic]
cache_life = "1h"
[endpoints.anthropic.cache_warmer]
margin = "7m"
max_beats = 5
[endpoints.hosted.cache_warmer]
on = false
[[agent]]
name = "builder-2"
cache_life = "5m"
[agent.cache_warmer]
max_context = 0
max_beats = 6
margin = "2m"
[[agent]]
name = "reviewer"
[agent.cache_warmer]
on = false
`)
	if !c.WarmerOn() {
		t.Error("WarmerOn = false")
	}
	w := c.CacheWarmer("builder-1", "anthropic")
	if !w.On || w.Life != time.Hour || w.Beats(w.Life) != 5 || w.MinContext != 60000 || w.MaxContext != nil || w.Margin(w.Life) != 7*time.Minute {
		t.Errorf("builder-1 on anthropic: %+v", w)
	}
	w = c.CacheWarmer("builder-2", "anthropic")
	if !w.On || w.Life != 5*time.Minute || w.Beats(w.Life) != 6 || w.MaxContext == nil || *w.MaxContext != 0 || w.Margin(w.Life) != 2*time.Minute {
		t.Errorf("builder-2 on anthropic: %+v", w)
	}
	if w = c.CacheWarmer("builder-1", "hosted"); w.On {
		t.Errorf("hosted turns it off: %+v", w)
	}
	if w = c.CacheWarmer("builder-1", ""); !w.On || w.Life != 0 || w.Beats(time.Hour) != 4 {
		t.Errorf("no endpoint: %+v", w)
	}
	if w = c.CacheWarmer("reviewer", "anthropic"); w.On {
		t.Errorf("reviewer turns it off: %+v", w)
	}
}

func TestCacheWarmerDefaultsGoByLifetime(t *testing.T) {
	w := parse(t, "[cache_warmer]\non = true\n").CacheWarmer("x", "")
	if w.MinContext != 50000 {
		t.Errorf("min_context = %d", w.MinContext)
	}
	for _, x := range []struct {
		life, margin time.Duration
		beats        int
	}{{time.Minute, 30 * time.Second, 10}, {5 * time.Minute, time.Minute, 10}, {30 * time.Minute, 150 * time.Second, 10},
		{time.Hour, 5 * time.Minute, 3}, {24 * time.Hour, 5 * time.Minute, 3}} {
		if m, b := w.Margin(x.life), w.Beats(x.life); m != x.margin || b != x.beats {
			t.Errorf("lifetime %s: margin %s, %d beats; want %s, %d", x.life, m, b, x.margin, x.beats)
		}
	}
}

func TestCacheWarmerRefusesBadValues(t *testing.T) {
	const team = "[team]\nbuilder = 1\n"
	for doc, want := range map[string][]string{
		"[cache_warmer]\nmax_beats = 0\n":                                                             {"cache_warmer.max_beats"},
		"[cache_warmer]\nmin_context = -1\n":                                                          {"cache_warmer.min_context"},
		"[cache_warmer]\nmax_context = -1\n":                                                          {"cache_warmer.max_context"},
		"[cache_warmer]\nmargin = \"-1m\"\n":                                                          {"cache_warmer.margin"},
		"[cache_warmer]\nmargin = \"soon\"\n":                                                         {"cache_warmer.margin"},
		"[cache_warmer]\nevery = 3\n":                                                                 {"unknown keys", "cache_warmer.every"},
		"[cache_warmer]\nmin_context = 9\nmax_context = 8\n":                                          {"cache_warmer.min_context", "max_context"},
		"[cache_warmer]\nmin_context = 9\nmax_context = 9\n":                                          {"cache_warmer.min_context", "max_context"},
		"[[agent]]\nname = \"builder\"\n[agent.cache_warmer]\nmin_context = 9\nmax_context = 8\n":     {"agent builder", "min_context", "max_context"},
		"[cache_warmer]\nmax_context = 40000\n":                                                       {"cache_warmer.min_context", "max_context"},
		"[endpoints.x]\ncache_life = \"0s\"\n":                                                        {"endpoints.x.cache_life"},
		"[endpoints.x.cache_warmer]\nmax_beats = -2\n":                                                {"endpoints.x.cache_warmer.max_beats"},
		"[endpoints.x]\ncache_life = \"5m\"\n[endpoints.x.cache_warmer]\nmargin = \"5m\"\n":           {"endpoints.x.cache_warmer.margin", "cache_life"},
		"[cache_warmer]\nmargin = \"6m\"\n[endpoints.x]\ncache_life = \"5m\"\n":                       {"cache_warmer.margin", "endpoints.x.cache_life"},
		"[cache_warmer]\nmax_context = 70000\n[endpoints.x.cache_warmer]\nmin_context = 80000\n":      {"endpoints.x.cache_warmer.min_context", "max_context"},
		"[[agent]]\nname = \"builder\"\n[agent.cache_warmer]\nmax_beats = 0\n":                        {"agent builder", "cache_warmer.max_beats"},
		"[[agent]]\nname = \"builder\"\ncache_life = \"5m\"\n[agent.cache_warmer]\nmargin = \"9m\"\n": {"agent builder", "cache_warmer.margin", "cache_life"},
	} {
		_, err := Parse([]byte(team+doc), personas(t))
		if err == nil {
			t.Errorf("accepted:\n%s", doc)
			continue
		}
		for _, x := range want {
			if !strings.Contains(err.Error(), x) {
				t.Errorf("%q doesn't name %q, for:\n%s", err, x, doc)
			}
		}
	}
}

// An agent's table goes over others that aren't known when it is read: only what it says itself counts.
func TestAgentWarmerLeansOnTheProjects(t *testing.T) {
	c := parse(t, "[team]\nbuilder = 1\n[cache_warmer]\nmin_context = 30000\n[[agent]]\nname = \"builder\"\n[agent.cache_warmer]\nmax_context = 40000\n")
	if w := c.CacheWarmer("builder", ""); w.MinContext != 30000 || w.MaxContext == nil || *w.MaxContext != 40000 {
		t.Errorf("%+v", w)
	}
}

// cluster.toml holds what projects share, the slots; a warmer there would be ignored.
func TestClusterRefusesCacheKeys(t *testing.T) {
	for _, doc := range []string{"[endpoints.x]\ncache_life = \"5m\"\n", "[endpoints.x.cache_warmer]\non = true\n"} {
		if _, err := ParseCluster([]byte(doc)); err == nil || !strings.Contains(err.Error(), "aw.toml") {
			t.Errorf("err = %v, for %s", err, doc)
		}
	}
}

// D252: what the usage judges cold starts by.
func TestCacheLives(t *testing.T) {
	c, err := Parse([]byte("[endpoints.openai]\ncache_life = \"30m\"\n[endpoints.vllm]\nslots = 2\n[[agent]]\nname = \"qa\"\npersona = \"qa\"\ncache_life = \"10m\"\n[[agent]]\nname = \"dev\"\npersona = \"qa\"\n"), personas(t))
	if err != nil {
		t.Fatal(err)
	}
	l := c.CacheLives()
	if len(l.Endpoints) != 1 || l.Endpoints["openai"] != 30*time.Minute || len(l.Agents) != 1 || l.Agents["qa"] != 10*time.Minute {
		t.Errorf("lives = %+v", l)
	}
}
