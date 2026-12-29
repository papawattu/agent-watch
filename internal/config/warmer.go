package config

import (
	"fmt"
	"time"

	"agent-watch/internal/usage"
)

// CacheWarmer is a [cache_warmer] table (D249): how an idle agent's prompt cache is kept from running
// out with a small heartbeat. It stands at the top of aw.toml for the project, in [endpoints.<name>]
// for a provider and in [[agent]] for an agent. A key left out is the wider table's.
type CacheWarmer struct {
	On         *bool    `toml:"on"`          // off unless set
	MaxBeats   *int     `toml:"max_beats"`   // heartbeats in a row, without work in between; nil = by the lifetime
	MinContext *int64   `toml:"min_context"` // tokens; a smaller context isn't worth it (50,000)
	MaxContext *int64   `toml:"max_context"` // tokens; 0 = no limit; nil = where the harness itself compacts an idle conversation
	Margin     Duration `toml:"margin"`      // how long before the lifetime ends; 0 = by the lifetime
}

const defaultMinContext = 50_000

// Warmth is a CacheWarmer worked out for one agent on one endpoint.
type Warmth struct {
	On         bool
	Life       time.Duration // cache_life; 0 = not set, so the transcript says
	MinContext int64
	MaxContext *int64
	maxBeats   int
	margin     time.Duration
}

// Beats is the most heartbeats in a row. Without max_beats a lifetime of an hour or more gets 3, a
// shorter one 10: about 4 hours and 50 minutes of warmth for Claude's two. By its list prices (read
// 2026-12-29) both cost less than writing the context again.
func (w Warmth) Beats(life time.Duration) int {
	switch {
	case w.maxBeats > 0:
		return w.maxBeats
	case life >= time.Hour:
		return 3
	}
	return 10
}

// Margin is how long before the end of the lifetime a heartbeat is due. Without margin it is a twelfth
// of the lifetime, but 1 to 5 minutes, and never more than half of it.
func (w Warmth) Margin(life time.Duration) time.Duration {
	if w.margin > 0 {
		return w.margin
	}
	return min(max(life/12, time.Minute), 5*time.Minute, life/2)
}

// over is c with o's keys on top.
func (c CacheWarmer) over(o CacheWarmer) CacheWarmer {
	if o.On != nil {
		c.On = o.On
	}
	if o.MaxBeats != nil {
		c.MaxBeats = o.MaxBeats
	}
	if o.MinContext != nil {
		c.MinContext = o.MinContext
	}
	if o.MaxContext != nil {
		c.MaxContext = o.MaxContext
	}
	if o.Margin.D > 0 {
		c.Margin = o.Margin
	}
	return c
}

func (c CacheWarmer) minContext() int64 {
	if c.MinContext != nil {
		return *c.MinContext
	}
	return defaultMinContext
}

// CacheWarmer is what holds for an agent on an endpoint ("" = none that aw knows): the project's
// settings, the endpoint's over them, the agent's over both.
func (c *Config) CacheWarmer(agent, endpoint string) Warmth {
	ep := c.Endpoints[endpoint]
	s, life := c.Warmer.over(ep.Warmer), ep.CacheLife.D
	if a, ok := c.Agent(agent); ok {
		s = s.over(a.Warmer)
		if a.CacheLife > 0 {
			life = a.CacheLife
		}
	}
	w := Warmth{On: s.On != nil && *s.On, Life: life, MinContext: s.minContext(), MaxContext: s.MaxContext, margin: s.Margin.D}
	if s.MaxBeats != nil {
		w.maxBeats = *s.MaxBeats
	}
	return w
}

// CacheLives are the cache lifetimes set in aw.toml, for the usage: it judges by them which turns
// were cold starts, with the cache warmer off too (D252).
func (c *Config) CacheLives() usage.Lives {
	l := usage.Lives{Agents: map[string]time.Duration{}, Endpoints: map[string]time.Duration{}}
	for _, a := range c.Agents {
		if a.CacheLife > 0 {
			l.Agents[a.Name] = a.CacheLife
		}
	}
	for name, e := range c.Endpoints {
		if e.CacheLife.D > 0 {
			l.Endpoints[name] = e.CacheLife.D
		}
	}
	return l
}

// WarmerOn says whether the cache warmer is on for any agent or endpoint.
func (c *Config) WarmerOn() bool {
	on := func(w CacheWarmer) bool { return w.On != nil && *w.On }
	if on(c.Warmer) {
		return true
	}
	for _, e := range c.Endpoints {
		if on(e.Warmer) {
			return true
		}
	}
	for _, a := range c.Agents {
		if on(a.Warmer) {
			return true
		}
	}
	return false
}

// checkWarmer refuses w, the table at key, when a value makes no sense by itself, or with the wider
// table's: base, nil when that isn't known. life is the cache_life beside it, at lifeKey; 0 = none.
func checkWarmer(key string, w CacheWarmer, base *CacheWarmer, life time.Duration, lifeKey string) error {
	if w.MaxBeats != nil && *w.MaxBeats < 1 {
		return fmt.Errorf("%s.max_beats must be at least 1 (on = false turns it off), got %d", key, *w.MaxBeats)
	}
	if w.MinContext != nil && *w.MinContext < 0 {
		return fmt.Errorf("%s.min_context is a number of tokens, got %d", key, *w.MinContext)
	}
	if w.MaxContext != nil && *w.MaxContext < 0 {
		return fmt.Errorf("%s.max_context is a number of tokens, or 0 for no limit; got %d", key, *w.MaxContext)
	}
	all, minKnown := w, w.MinContext != nil
	if base != nil {
		all, minKnown = base.over(w), true
	}
	if m := all.MaxContext; m != nil && *m > 0 && minKnown && all.minContext() >= *m {
		return fmt.Errorf("%s.min_context (%d) is not below max_context (%d): no context would be kept warm", key, all.minContext(), *m)
	}
	if life > 0 && all.Margin.D >= life {
		if w.Margin.D == 0 {
			key = "cache_warmer" // it comes from the project's table
		}
		return fmt.Errorf("%s.margin (%s) must be shorter than %s (%s)", key, all.Margin.D, lifeKey, life)
	}
	return nil
}
