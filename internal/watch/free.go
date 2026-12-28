package watch

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"agent-watch/internal/agent"
	"agent-watch/internal/mail"
	"agent-watch/internal/task"
)

// The topics of the watcher's rolling mail (D235): a newer one replaces the unread older one.
const (
	freeTopic   = "free-builders"
	dryTopic    = "dry-board"
	nobodyTopic = "nobodys-move"
)

// taskTopic is every kind of reminder about one task.
func taskTopic(id string) string { return "task:" + id }

// holdsBuilder reports whether t keeps its owner from taking another task: until it is approved.
func holdsBuilder(t *task.Task) bool {
	switch t.State {
	case task.Assigned, task.InProgress, task.ChangesRequested, task.InReview:
		return true
	}
	return false
}

// slots is how many more tasks each running builder can take: a local one works on one at a time,
// a remote one on [coxswain] max_loops.
func (w *Watcher) slots(statuses []agent.Status, tasks []*task.Task) map[string]int {
	holds := map[string]int{}
	for _, t := range tasks {
		if holdsBuilder(t) {
			holds[t.Owner]++
		}
	}
	out := map[string]int{}
	for _, s := range statuses {
		if s.Persona != "builder" || s.State != agent.Running && s.State != agent.Remote {
			continue
		}
		n := 1
		if x := w.Manager.Config.Coxswain; s.State == agent.Remote && x != nil {
			n = max(x.MaxLoops, 1)
		}
		out[s.Agent] = max(n-holds[s.Agent], 0)
	}
	return out
}

var waitedTask = regexp.MustCompile(`\bT-[1-9][0-9]*\b`)

// freed tells the managers, once and at once, that a builder can take a task while new ones wait
// for an owner (D235). It also works out whether new tasks are anybody's business now: while every
// running builder has work nobody can take them, so nobody is reminded of them (st.NewHeld), and
// their age for task_stale counts from when that ended.
func (w *Watcher) freed(st *state, statuses []agent.Status, tasks []*task.Task, now time.Time, r *Report) error {
	slots := w.slots(statuses, tasks)
	var free []string
	for _, s := range statuses { // in config order
		if slots[s.Agent] > 0 {
			free = append(free, s.Agent)
		}
	}
	switch held := len(slots) > 0 && len(free) == 0; {
	case held:
		st.NewHeld = true
	case st.NewHeld:
		st.NewHeld, st.NewFrom = false, now
	}
	first, more := st.Slots == nil, false // the first look only learns who is free
	if first {
		st.Slots = map[string]int{}
	}
	for name, n := range slots { // a builder that isn't running keeps its last count
		more = more || n > st.Slots[name]
		st.Slots[name] = n
	}
	if first || !more {
		return nil
	}
	var ready, waiting []string
	state := map[string]string{}
	for _, t := range tasks {
		state[t.ID] = t.State
	}
	for _, t := range tasks {
		if t.State != task.New || t.Owner != "" {
			continue
		}
		line := "  " + t.ID
		if t.Priority != "" {
			line += " (" + t.Priority + ")"
		}
		line += " " + oneLine(t.Title, maxSubject)
		wait := t.Waiting()
		if wait == "" {
			ready = append(ready, line)
			continue
		}
		if _, human := t.WaitsForHuman(); human {
			continue
		}
		var on []string
		for _, id := range waitedTask.FindAllString(wait, -1) {
			if s := state[id]; s != "" && id != t.ID {
				on = append(on, id+" is "+s)
			}
		}
		if len(on) > 0 {
			waiting = append(waiting, line+": waits for "+oneLine(wait, maxSubject)+" ("+strings.Join(slices.Compact(on), ", ")+")")
		}
	}
	if len(ready)+len(waiting) == 0 {
		return nil
	}
	is := "is"
	if len(free) > 1 {
		is = "are"
	}
	who := strings.Join(free, ", ") + " " + is + " free"
	what := fmt.Sprintf("%d new task%s to assign", len(ready), plural(len(ready)))
	if len(ready) == 0 {
		what = fmt.Sprintf("%d new task%s waiting for another", len(waiting), plural(len(waiting)))
	}
	body := who + ": no task to work on, or room for one more.\n"
	if len(ready) > 0 {
		body += "\nNew, with no owner:\n" + capped(ready) + "\n"
	}
	if len(waiting) > 0 {
		body += "\nNew, waiting for another task (see whether it still does):\n" + capped(waiting) + "\n"
	}
	body += fmt.Sprintf("\nAssign one: aw task assign T-n %s --reviewer <reviewer>\n", free[0])
	if _, err := w.Store.Send(&mail.Message{From: mail.Watcher, To: w.managers(), Kind: "status", Topic: freeTopic,
		Priority: "urgent", // status mail waits for the next wake (D204); this is the wake
		Subject:  who + ": " + what, Body: body}); err != nil {
		return fmt.Errorf("free builder mail: %w", err)
	}
	r.Free = free
	return nil
}

// capped joins lines, at most 20 of them.
func capped(lines []string) string {
	const most = 20
	if n := len(lines) - most; n > 0 {
		lines = append(slices.Clone(lines[:most]), fmt.Sprintf("  and %d more: aw task list --state new", n))
	}
	return strings.Join(lines, "\n")
}

// nobodys are the tasks that haven't changed for task_stale and that nobody on the team can move
// (D235), such as one in QA with no qa agent. One that waits for something was left on purpose.
func (w *Watcher) nobodys(tasks []*task.Task, now time.Time) []*task.Task {
	var out []*task.Task
	for _, t := range tasks {
		if t.Open() && t.State != task.Blocked && t.Waiting() == "" && now.Sub(t.Updated) >= or(w.TaskStale, time.Hour) && len(w.movers(t)) == 0 {
			out = append(out, t)
		}
	}
	return out
}

// nobodysLine lists them for the human in one line; "" for none.
func nobodysLine(tasks []*task.Task, now time.Time) string {
	if len(tasks) == 0 {
		return ""
	}
	var xs []string
	for _, t := range tasks {
		xs = append(xs, fmt.Sprintf("%s %s (%s)", t.ID, t.State, ago(now.Sub(t.Updated))))
	}
	return fmt.Sprintf("Nobody on the team can move (%d): %s", len(tasks), strings.Join(xs, ", "))
}
