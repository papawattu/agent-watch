package usage

import (
	"slices"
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
}

// compacted notes that the context was summarized after the last turn.
func (f *file) compacted() {
	f.state.Compacted = true
	if f.state.Last > 0 {
		f.turns[f.state.Last-1].Compacted = true
		f.touch(f.state.Last - 1)
	}
}

// cache sets CacheLife, Rebuild and Rewritten of the turn just added to f. life is the lifetime of
// what the turn wrote, 0 when its transcript doesn't say.
func (f *file) cache(life time.Duration) {
	t := &f.turns[len(f.turns)-1]
	if t.In+t.CacheWrite+t.CacheRead == 0 {
		return // no request was made: Claude Code's own <synthetic> messages
	}
	t.CacheLife = life
	if f.state.Last > 0 {
		p := f.turns[f.state.Last-1]
		if life == 0 && t.CacheWrite == 0 && t.Model == p.Model {
			t.CacheLife = p.CacheLife // it only read, which starts that lifetime again
		}
		t.Rebuild, t.Rewritten = rebuild(p, *t, f.state.Compacted)
	}
	f.state = cacheState{Last: len(f.turns), Before: f.state.Before}
}

// rebuild says whether t wrote again what p, the turn before it, had in the cache, why, and how
// many tokens of it. The start of the prompt is often still cached, as other sessions share it, so
// a rebuild is a turn that found less than half.
func rebuild(p, t Turn, compacted bool) (cause string, again int64) {
	had := p.CacheWrite + p.CacheRead
	if t.CacheWrite == 0 || t.CacheRead*2 >= had || t.CacheRead*2 >= t.In+t.CacheWrite+t.CacheRead {
		return "", 0
	}
	again = min(t.CacheWrite, had-t.CacheRead)
	switch {
	case compacted:
		return Compaction, again
	case t.Model != p.Model:
		return ModelSwitch, again
	case p.CacheLife > 0 && t.Time.Sub(p.Time) > p.CacheLife && t.CacheWrite*2 >= had:
		return Expired, again
	}
	return Unknown, again
}

// CacheRow is what became of the prompt cache in a group of turns.
type CacheRow struct {
	Lifetimes  []string       `json:"cache_lifetimes"` // 5m, 1h, unknown: those that occur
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
		if t.In+t.CacheWrite+t.CacheRead > 0 && !slices.Contains(lives[k], t.CacheLife) {
			lives[k] = append(lives[k], t.CacheLife)
		}
		if (t.CacheLife > 0 || t.Rebuild == Expired) && r.ColdStarts == nil {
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
		for _, l := range []struct {
			life time.Duration
			name string
		}{{5 * time.Minute, "5m"}, {time.Hour, "1h"}, {0, "unknown"}} {
			if slices.Contains(lives[k], l.life) {
				r.Lifetimes = append(r.Lifetimes, l.name)
			}
		}
		out[k] = r
	}
	return out
}
