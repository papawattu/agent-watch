package remote

import (
	"fmt"

	"agent-watch/internal/coxswain"
	"agent-watch/internal/task"
)

// AfterUnblock says what the next passes do with the blocked task t once it is unblocked and in state
// to, as far as its Loops tell, or "" (D244). It follows Pass and reviews. A Loop that may be stuck
// isn't told from one that works: only the watcher knows how long it has stood still (D127).
func (d *Dispatcher) AfterUnblock(t *task.Task, to string, loops []coxswain.Loop) string {
	if to == task.InReview {
		if _, ok := d.reviewer(t); ok && t.Branch != "" { // D186: its count starts again
			return "aw reviews it again in a Loop"
		}
		return ""
	}
	a, ok := d.Config.Agent(t.Owner)
	if !ok || !a.Remote() || d.Config.Coxswain == nil {
		return ""
	}
	var l coxswain.Loop
	n, has := 0, false
	for _, x := range loops {
		if x.Labels[coxswain.AgentLabel] != a.Name || x.Labels[TaskLabel] != t.ID {
			continue
		}
		n++
		if !has || round(x.Name) > round(l.Name) {
			l, has = x, true
		}
	}
	n = max(n, d.recorded(a.Name, t.ID))
	const again = "aw starts a new round"
	switch to {
	case task.Assigned:
		return "aw starts a Loop for it"
	case task.ChangesRequested:
		switch {
		case has && !finished(l.Phase), n == 0 && t.Branch == "":
			return ""
		case n-1 >= d.Config.Coxswain.MaxRounds:
			return fmt.Sprintf("aw blocks it again: max_rounds is %d", d.Config.Coxswain.MaxRounds)
		}
		return again
	case task.InProgress:
		switch {
		case has && l.Delivered:
			return "aw asks for its review"
		case has && l.Phase == "Failed", !has && n > 0: // D122, D127
			return again
		case has && l.Phase == "Paused": // D130
			return "aw resumes its Loop"
		case has && l.Phase == "Succeeded" && l.DeliveryFailed: // D128
			return "aw runs its delivery again"
		case !has && t.Branch != "": // D137
			return "aw starts a Loop from its branch"
		}
	}
	return ""
}
