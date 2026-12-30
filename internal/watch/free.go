package watch

import (
	"fmt"
	"maps"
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

// taskTopic is on every kind of reminder about one task.
func taskTopic(id string) string { return "task:" + id }

// holdsBuilder reports whether t keeps its owner from taking another task: until it is approved.
func holdsBuilder(t *task.Task) bool {
	switch t.State {
	case task.Assigned, task.InProgress, task.ChangesRequested, task.InReview:
		return true
	}
	return false
}

// moving reports whether t gets on without a manager: somebody has it, or it is on its way to accepted.
func moving(t *task.Task) bool {
	return holdsBuilder(t) || slices.Contains([]string{task.Approved, task.InQA, task.QAPassed, task.QAFailed}, t.State)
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

// freed tells the managers, once and at once, that a builder can take a task while new ones wait
// for an owner (D235), or that the tasks another one waited for have got there (D238). One mail says
// all there is to set going now, so that replacing an unread one loses nothing. It also works out whether new tasks are anybody's business now: while every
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
	// D266: with aw assigning, a free builder is news only once nothing moves: until then a new task without
	// an owner is held behind one that does. The count stays as it was, so the news isn't lost.
	aw := w.Assign != nil && slices.ContainsFunc(tasks, moving)
	for name, n := range slots { // a builder that isn't running keeps its last count
		if aw && !first && n > st.Slots[name] {
			continue
		}
		more = more || n > st.Slots[name]
		st.Slots[name] = n
	}
	freed := more && !first
	b := w.board(tasks)
	if aw {
		b.unowned = nil
	}
	began := false // a task's wait ended since the last pass
	told := map[string]string{}
	for id, wait := range b.waits {
		_, over := b.over[id]
		if st.WaitOver[id] == wait {
			told[id] = wait // also when what it waits for went back since: once is enough
		} else if over {
			began, told[id] = true, wait
		}
	}
	st.WaitOver = told
	if !(freed && len(b.unowned)+len(b.waiting)+len(b.ended) > 0) && !began {
		return nil
	}
	var subject, what []string
	body := ""
	if len(free) > 0 {
		is := "is"
		if len(free) > 1 {
			is = "are"
		}
		who := strings.Join(free, ", ") + " " + is + " free"
		subject = []string{who}
		body = who + ": no task to work on, or room for one more.\n\n"
	}
	if len(b.over) > 0 {
		who := fmt.Sprintf("%d waiting tasks", len(b.over))
		if len(b.over) == 1 {
			who = slices.Collect(maps.Keys(b.over))[0]
		}
		what = append(what, who+" can go on")
		body += "What these waited for is there:\n" + capped(b.ended) + "\nCheck that nothing else holds them. Then assign a new one, and aw task unblock T-n a blocked one.\n\n"
	}
	if n := len(b.unowned); n > 0 && len(free) > 0 {
		what = append(what, fmt.Sprintf("%d new task%s to assign", n, plural(n)))
		body += "New, with no owner:\n" + capped(b.unowned) + "\n\n"
	}
	if n := len(b.waiting); n > 0 && len(free) > 0 {
		if len(what) == 0 {
			what = append(what, fmt.Sprintf("%d new task%s waiting for another", n, plural(n)))
		}
		body += "New, still waiting for another task:\n" + capped(b.waiting) + "\n\n"
	}
	to := "<builder>"
	if len(free) > 0 {
		to = free[0]
	}
	body += fmt.Sprintf("Assign one: aw task assign T-n %s --reviewer <reviewer>\n", to)
	if _, err := w.Store.Send(&mail.Message{From: mail.Watcher, To: w.managers(), Kind: "status", Topic: freeTopic,
		Priority: "urgent", // status mail waits for the next wake (D204); this is the wake
		Subject:  strings.Join(append(subject, strings.Join(what, ", ")), ": "), Body: body}); err != nil {
		return fmt.Errorf("free builder mail: %w", err)
	}
	if freed {
		r.Free = free
	}
	if began {
		r.WaitOver = slices.Sorted(maps.Keys(b.over))
	}
	return nil
}

// board is what a manager can set going, a line for each task: new ones with no owner (unowned),
// new and blocked ones whose wait for other tasks is over (ended), and new ones it isn't (waiting).
// waits is each wait for other tasks, by the ID of who waits, with when it was set; over is those
// of the tasks in ended.
type board struct {
	unowned, ended, waiting []string
	waits, over             map[string]string
}

func (w *Watcher) board(tasks []*task.Task) board {
	b := board{waits: map[string]string{}, over: map[string]string{}}
	state := map[string]string{}
	for _, t := range tasks {
		state[t.ID] = t.State
	}
	for _, t := range tasks {
		if t.State != task.New && t.State != task.Blocked {
			continue
		}
		line := "  " + t.ID
		if t.State == task.Blocked {
			line += " (blocked)"
		}
		if t.Priority != "" {
			line += " (" + t.Priority + ")"
		}
		line += " " + oneLine(t.Title, maxSubject)
		wait := t.Waiting()
		if wait == "" {
			if t.State == task.New && t.Owner == "" {
				b.unowned = append(b.unowned, line)
			}
			continue
		}
		on, over := waitsOn(t, state)
		if len(on) == 0 {
			continue
		}
		line += ": waits for " + oneLine(wait, maxSubject) + " (" + strings.Join(on, ", ") + ")"
		b.waits[t.ID] = t.History[len(t.History)-1].At.UTC().Format(time.RFC3339Nano) + " " + wait
		switch {
		case over:
			b.ended = append(b.ended, line)
			b.over[t.ID] = b.waits[t.ID]
		case t.State == task.New && t.Owner == "":
			b.waiting = append(b.waiting, line)
		}
	}
	return b
}

var (
	waitedTask = regexp.MustCompile(`\bT-[1-9][0-9]*\b`)
	waitMerged = regexp.MustCompile(`(?i)\bmerged\b`)
)

// waitsOn is the tasks that t's wait text names, each with its state, and whether t need wait for
// them no longer (D238): every one is approved or further, or merged or further when the text says
// merged. One that was closed or rejected, or that doesn't exist, won't come: it holds nothing up,
// and its state in the mail says so. None for a wait that names no other task, or is on the human.
func waitsOn(t *task.Task, state map[string]string) (on []string, over bool) {
	if _, human := t.WaitsForHuman(); human {
		return nil, false
	}
	wait := t.Waiting()
	merged := waitMerged.MatchString(wait)
	over = true
	seen := map[string]bool{t.ID: true}
	for _, id := range waitedTask.FindAllString(wait, -1) {
		if seen[id] {
			continue
		}
		seen[id] = true
		s, ok := state[id]
		if !ok {
			on = append(on, id+" doesn't exist")
			continue
		}
		on = append(on, id+" is "+s)
		switch s {
		case task.InQA, task.QAPassed, task.QAFailed, task.Accepted, task.Rejected, task.Closed:
		case task.Approved:
			over = over && !merged
		default:
			over = false
		}
	}
	return on, over && len(on) > 0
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
		if t.Open() && t.State != task.Blocked && t.Waiting() == "" && now.Sub(t.Updated) >= or(w.TaskStale, time.Hour) && len(w.movers(t)) == 0 && !w.noReviewer(t) {
			out = append(out, t)
		}
	}
	return out
}

// noReviewer: t is in review and has no reviewer, so it is nobody's move, but a manager can give it
// one (D238).
func (w *Watcher) noReviewer(t *task.Task) bool {
	return t.State == task.InReview && t.Reviewer == "" && len(w.ReportTo) > 0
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
