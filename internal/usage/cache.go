package usage

import (
	"slices"
	"strings"
	"time"
)

// Why a turn wrote the context again that the turn before it had in the prompt cache (T-39, D245).
const (
	Expired     = "expired"    // a cold start: it came later than the cache's lifetime
	Compaction  = "compaction" // the context was summarized
	ModelSwitch = "model"      // each model has a cache of its own
	Unknown     = "unknown"    // none of these is certain
)

// cacheState is what a transcript's next turn is compared with.
type cacheState struct {
	// Last is the last turn that used the main conversation's cache, as its index + 1 (0 = none yet).
	Last      int       `json:"last,omitempty"`
	Compacted bool      `json:"compacted,omitempty"` // since Last
	Before    time.Time `json:"before,omitzero"`     // the main conversation's last line: the next turn's request went out then
	// What Last's endpoint has reported in this transcript so far. Many report only what was read (D252).
	Reads  bool `json:"reads,omitempty"`
	Writes bool `json:"writes,omitempty"`
}

// compacted notes that the context was summarized after the last turn.
func (f *file) compacted() {
	f.state.Compacted = true
	if f.state.Last > 0 {
		f.turns[f.state.Last-1].Compacted = true
		f.touch(f.state.Last - 1)
	}
}

// warmed notes that the harness itself used the cache of the last turn again.
func (f *file) warmed(endpoint string, at time.Time) {
	if i := f.state.Last - 1; i >= 0 && f.turns[i].Endpoint == endpoint {
		f.turns[i].Warmed = at
		f.touch(i)
	}
}

// cache sets CacheLife, CacheSet, Rebuild and Rewritten of the turn just added to f. life is the
// lifetime of what the turn wrote, 0 when its transcript doesn't say; set is aw.toml's, 0 for none.
func (f *file) cache(life, set time.Duration) {
	t := &f.turns[len(f.turns)-1]
	if t.In+t.CacheWrite+t.CacheRead == 0 {
		return // no request was made: Claude Code's own <synthetic> messages
	}
	t.CacheLife, t.CacheSet = life, set
	is := cacheState{Last: len(f.turns), Before: f.state.Before}
	if f.state.Last > 0 {
		p := f.turns[f.state.Last-1]
		if life == 0 && t.CacheWrite == 0 && t.Model == p.Model {
			t.CacheLife = p.CacheLife // it only read, which starts that lifetime again
		}
		if t.Endpoint == p.Endpoint {
			is.Reads, is.Writes = f.state.Reads, f.state.Writes
		}
		is.Writes = is.Writes || t.CacheWrite > 0
		t.Rebuild, t.Rewritten = rebuild(p, *t, f.state.Compacted, is.Reads && !is.Writes)
	}
	is.Reads, is.Writes = is.Reads || t.CacheRead > 0, is.Writes || t.CacheWrite > 0
	f.state = is
}

// rebuild says whether t wrote again what p, the turn before it, had in the cache, why, and how
// many tokens of it. The start of the prompt is often still cached, as other sessions share it, so
// a rebuild is a turn that found less than half. readsOnly: the endpoint reports what it read from
// the cache but not what it wrote, so the whole prompt counts as written.
func rebuild(p, t Turn, compacted, readsOnly bool) (cause string, again int64) {
	had, wrote := p.CacheWrite+p.CacheRead, t.CacheWrite
	if readsOnly {
		had, wrote = p.In+p.CacheRead, t.In
	}
	if wrote == 0 || t.CacheRead*2 >= had || t.CacheRead*2 >= t.In+t.CacheWrite+t.CacheRead {
		return "", 0
	}
	again = min(wrote, had-t.CacheRead)
	switch {
	case compacted:
		return Compaction, again
	case t.Model != p.Model:
		return ModelSwitch, again
	case p.Life() > 0 && t.Time.Sub(later(p.Time, p.Warmed)) > p.Life() && wrote*2 >= had:
		return Expired, again
	}
	return Unknown, again
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// CacheRow is what became of the prompt cache in a group of turns.
type CacheRow struct {
	Lifetimes  []string       `json:"cache_lifetimes"` // such as 5m and 1h, shortest first, then unknown: those that occur
	ColdStarts *int           `json:"cold_starts"`     // nil when no lifetime is known
	ColdTokens int64          `json:"cold_tokens"`     // written again by the cold starts
	Rebuilds   map[string]int `json:"rebuilds"`        // the other rebuilds, by cause
}

// SumCache groups the turns at or after since, as Sum does.
func SumCache(turns []Turn, since time.Time, by func(Turn) string) map[string]CacheRow {
	lives := map[string][]time.Duration{}
	out := map[string]CacheRow{}
	for _, t := range turns {
		if t.Time.Before(since) {
			continue
		}
		k := by(t)
		r, ok := out[k]
		if !ok {
			r = CacheRow{Lifetimes: []string{}, Rebuilds: map[string]int{}}
		}
		if t.In+t.CacheWrite+t.CacheRead > 0 && !slices.Contains(lives[k], t.Life()) {
			lives[k] = append(lives[k], t.Life())
		}
		if (t.Life() > 0 || t.Rebuild == Expired) && r.ColdStarts == nil {
			r.ColdStarts = new(int)
		}
		switch t.Rebuild {
		case "":
		case Expired:
			*r.ColdStarts++
			r.ColdTokens += t.Rewritten
		default:
			r.Rebuilds[t.Rebuild]++
		}
		out[k] = r
	}
	for k, r := range out {
		slices.Sort(lives[k])
		for _, l := range lives[k] {
			if l > 0 {
				r.Lifetimes = append(r.Lifetimes, short(l))
			}
		}
		if slices.Contains(lives[k], 0) {
			r.Lifetimes = append(r.Lifetimes, "unknown")
		}
		out[k] = r
	}
	return out
}

// short is a duration without its zero parts at the end: 5m, 1h, 1h30m.
func short(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}
