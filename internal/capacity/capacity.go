// Package capacity counts requests on serving endpoints, and on groups of endpoints that share
// hardware, and says which are full (D151, D161; docs/specs/auto-loops.md A1).
package capacity

import (
	"fmt"

	"agent-watch/internal/config"
)

// Ledger is one pass's load. Endpoints are counted alone and, when they share hardware, as their
// group, so the vllm balancer and the GPU servers behind it aren't counted as separate capacity.
type Ledger struct {
	slots   map[string]int // endpoint -> slots; 0 = no limit
	groups  map[string]config.Group
	groupOf map[string]string
	busy    map[string]int // endpoint -> requests
	loops   map[string]int // endpoint -> of them, running Loops
}

// New is an empty ledger. slots: each endpoint's slots (0 = no limit); groups: cluster.toml's.
func New(slots map[string]int, groups map[string]config.Group) *Ledger {
	l := &Ledger{slots: slots, groups: groups, groupOf: map[string]string{}, busy: map[string]int{}, loops: map[string]int{}}
	for g, gr := range groups {
		for _, e := range gr.Endpoints {
			l.groupOf[e] = g
		}
	}
	return l
}

// Add counts n requests on endpoint ep.
func (l *Ledger) Add(ep string, n int) { l.busy[ep] += n }

// AddLoop counts a running Loop as a request on ep, the endpoint its model is served from.
func (l *Ledger) AddLoop(ep string) {
	l.busy[ep]++
	l.loops[ep]++
}

// DropLoops takes n running Loops off ep (n < 0 adds them), for a Loop that's about to be
// replaced.
func (l *Ledger) DropLoops(ep string, n int) {
	l.busy[ep] -= n
	l.loops[ep] -= n
}

// Busy is the requests on an endpoint, or on all of a group's endpoints.
func (l *Ledger) Busy(name string) int {
	if gr, ok := l.groups[name]; ok {
		n := 0
		for _, e := range gr.Endpoints {
			n += l.busy[e]
		}
		return n
	}
	return l.busy[name]
}

func (l *Ledger) loopsOn(name string) int {
	if gr, ok := l.groups[name]; ok {
		n := 0
		for _, e := range gr.Endpoints {
			n += l.loops[e]
		}
		return n
	}
	return l.loops[name]
}

// Full says why ep can take no more requests now, if it can't: it's at its own slots, or its
// group is at the group's slots.
func (l *Ledger) Full(ep string) (string, bool) {
	if s := l.slots[ep]; s > 0 && l.busy[ep] >= s {
		return l.why(ep, s), true
	}
	if g, ok := l.groupOf[ep]; ok {
		if s := l.groups[g].Slots; s > 0 && l.Busy(g) >= s {
			return l.why(g, s), true
		}
	}
	return "", false
}

func (l *Ledger) why(name string, slots int) string {
	if n := l.loopsOn(name); n > 0 {
		return fmt.Sprintf("%s is full (%d of %d slots busy, %d by Loops)", name, l.Busy(name), slots, n)
	}
	return fmt.Sprintf("%s is full (%d of %d slots busy)", name, l.Busy(name), slots)
}
