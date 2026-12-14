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
	// Gates gate groups with metrics on their servers' real load (D180), by group name.
	Gates    map[string]*Gate
	reserved map[string]int // group (or endpoint, with none) -> urgent waiters (D180)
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

// Full is FullFor at Normal priority.
func (l *Ledger) Full(ep string) (string, bool) { return l.FullFor(ep, Normal) }

// FullFor says why ep can take no new request at priority p now, if it can't (D151, D161,
// D180). A group with a live gate is judged on its servers' load alone. Otherwise ep is full at
// its own slots, or its group at the group's slots; below Urgent, urgent waiters' reserved
// starts count as busy.
func (l *Ledger) FullFor(ep string, p Priority) (string, bool) {
	g, grouped := l.groupOf[ep]
	if gate := l.Gates[g]; grouped && gate != nil {
		if why, full, live := gate.Full(p, l.reserved[g]); live {
			return why, full
		}
	}
	res := func(name string) int {
		if p >= Urgent {
			return 0
		}
		return l.reserved[name]
	}
	if s := l.slots[ep]; s > 0 && l.busy[ep]+res(ep) >= s {
		return l.why(ep, s), true
	}
	if grouped {
		if s := l.groups[g].Slots; s > 0 && l.Busy(g)+res(g) >= s {
			return l.why(g, s), true
		}
	}
	return "", false
}

// StartLoop counts a Loop starting on ep: a running Loop, and a start against its group's burst.
func (l *Ledger) StartLoop(ep string) {
	l.AddLoop(ep)
	if gate := l.Gates[l.groupOf[ep]]; gate != nil {
		gate.Start()
	}
}

// Reserve holds n starts on ep (on its group, if it has one) for urgent waiters (D180).
func (l *Ledger) Reserve(ep string, n int) {
	if l.reserved == nil {
		l.reserved = map[string]int{}
	}
	if g, ok := l.groupOf[ep]; ok {
		l.reserved[g] += n
		return
	}
	l.reserved[ep] += n
}

// Start counts a turn or Loop starting on ep: one more request, and one start against its
// group's burst (D180). An urgent waiter that starts gives back its reservation.
func (l *Ledger) Start(ep string, p Priority) {
	l.Add(ep, 1)
	g, ok := l.groupOf[ep]
	key := ep
	if ok {
		key = g
		if gate := l.Gates[g]; gate != nil {
			gate.Start()
		}
	}
	if p >= Urgent && l.reserved[key] > 0 {
		l.reserved[key]--
	}
}

func (l *Ledger) why(name string, slots int) string {
	if n := l.loopsOn(name); n > 0 {
		return fmt.Sprintf("%s is full (%d of %d slots busy, %d by Loops)", name, l.Busy(name), slots, n)
	}
	return fmt.Sprintf("%s is full (%d of %d slots busy)", name, l.Busy(name), slots)
}
