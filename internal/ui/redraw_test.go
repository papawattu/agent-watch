package ui

import (
	"strings"
	"testing"
	"time"

	"agent-watch/internal/usage"
)

// T-44: a refresh brings a tick, the load and the turns. With nothing new only the load is drawn;
// anything else is drawn at once.
func TestRedraw(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.Local)
	turns := []usage.Turn{{Agent: "builder-1", Model: "m", Time: now.Add(-time.Minute), In: 1000}}
	a := New(&fake{}, Options{Now: func() time.Time { return now }})
	a.w, a.h = 120, 30
	a.Update(loadedMsg{snap: Snapshot{Project: "acme", Agents: []AgentRow{{Name: "builder-1", State: "running"}}}, gen: a.gen})
	a.Update(turnsMsg{turns: turns, gen: a.gen})
	a.View()
	redrawn := func(msgs ...any) bool {
		a.View()
		a.frame = "the last frame"
		for _, m := range msgs {
			a.Update(m)
		}
		return a.View() != "the last frame"
	}
	if redrawn(turnsMsg{turns: turns, gen: a.gen}) {
		t.Error("the same turns were drawn again")
	}
	if redrawn(tickMsg{}) {
		t.Error("a tick was drawn before the load it starts")
	}
	a.loads = 0
	today := a.usedToday()
	if a.View(); a.usedToday() != today {
		t.Error("today's turns were summed again with none new")
	}
	for what, msgs := range map[string][]any{
		"a load":                      {loadedMsg{snap: a.snap, gen: a.gen}},
		"a load, then the same turns": {loadedMsg{snap: a.snap, gen: a.gen}, turnsMsg{turns: turns, gen: a.gen}},
		"a load, then a tick":         {loadedMsg{snap: a.snap, gen: a.gen}, tickMsg{}},
		"nothing":                     nil, // View by itself draws what is so now
	} {
		if !redrawn(msgs...) {
			t.Errorf("%s: not drawn", what)
		}
	}
	more := append(turns[:1:1], usage.Turn{Agent: "builder-1", Model: "m", Time: now, In: 5_000_000})
	if !redrawn(turnsMsg{turns: more, gen: a.gen}) || !strings.Contains(a.View(), "5.00M") {
		t.Errorf("new turns not drawn:\n%s", a.View())
	}
	now = now.Add(24 * time.Hour)
	if len(a.usageToday()) != 0 {
		t.Error("yesterday's turns count for today")
	}
}
