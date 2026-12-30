// Package assign decides which new tasks are ready, and which builder gets each (D261). It reads and
// changes nothing itself: aw task next shows its answer, and the watcher acts on it with
// [auto] assign = "rules".
package assign

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"agent-watch/internal/plan"
	"agent-watch/internal/task"
)

// Builder is an agent that takes tasks, and how many it may have under way at once.
type Builder struct {
	Name string
	Room int
}

// Row is a new task without an owner: the builder it goes to, or why it is held.
type Row struct {
	Task  *task.Task
	Owner string
	Why   string
}

// underWay reports whether a task takes up its owner's room. One in review does, as it may come back.
// So does an approved one until it is merged (D267): the next task would start without its work, and
// conflict with it. A blocked one doesn't: it can wait for days, and what depends on it is held anyway.
func underWay(t *task.Task) bool {
	switch t.State {
	case task.Assigned, task.InProgress, task.InReview, task.ChangesRequested, task.Approved, task.QAFailed:
		return true
	}
	return false
}

// Next lists the new tasks that nobody owns, by priority and then the oldest first, each with the
// builder that gets it or the reason it is held. The builder with the most room is picked, ties going
// to the order of builders. While maxBlocked tasks or more are blocked, nobody gets one (D262); 0 = no limit.
func Next(tasks []*task.Task, plans []*plan.Plan, builders []Builder, maxBlocked int) []Row {
	free := slices.Clone(builders)
	blocked := 0
	for _, t := range tasks {
		if t.State == task.Blocked {
			blocked++
		}
		for i := range free {
			if t.Owner == free[i].Name && underWay(t) {
				free[i].Room--
			}
		}
	}
	var rows []Row
	for _, t := range tasks {
		if t.State == task.New && t.Owner == "" {
			rows = append(rows, Row{Task: t})
		}
	}
	slices.SortStableFunc(rows, func(a, b Row) int {
		if d := a.Task.Rank() - b.Task.Rank(); d != 0 {
			return d
		}
		return a.Task.Created.Compare(b.Task.Created)
	})
	for i := range rows {
		r := &rows[i]
		if r.Why = held(r.Task, tasks, plans); r.Why != "" {
			continue
		}
		if maxBlocked > 0 && blocked >= maxBlocked {
			r.Why = fmt.Sprintf("%d tasks are blocked, so aw hands out no more (max_blocked = %d)", blocked, maxBlocked)
			continue
		}
		best := -1
		for j, b := range free {
			if b.Room > 0 && (best < 0 || b.Room > free[best].Room) {
				best = j
			}
		}
		switch {
		case best >= 0:
			r.Owner = free[best].Name
			free[best].Room--
		case len(free) == 0:
			r.Why = "the team has no builder"
		default:
			r.Why = "every builder is busy"
		}
	}
	return rows
}

// held is why a task isn't ready, or "".
func held(t *task.Task, tasks []*task.Task, plans []*plan.Plan) string {
	if w := t.Waiting(); w != "" {
		return "waits for " + w
	}
	var why []string
	for _, id := range t.After {
		i := slices.IndexFunc(tasks, func(o *task.Task) bool { return o.ID == id })
		if i < 0 {
			why = append(why, id+", which is gone")
		} else if !tasks[i].Merged() {
			why = append(why, describe(tasks[i]))
		}
	}
	why = append(why, slices.DeleteFunc(sliceNeeds(t, tasks, plans), func(s string) bool { return slices.Contains(why, s) })...)
	if len(why) == 0 {
		return ""
	}
	return "needs " + strings.Join(why, "; ")
}

func describe(t *task.Task) string { return fmt.Sprintf("%s (%s)", t.ID, t.StateWord()) }

// needSep splits what a slice needs: "S4, S5", "S4 and S5".
var needSep = regexp.MustCompile(`(?:\s*(?:,|;|&|\+)\s*|\s+and\s+)+`)

// sliceNeeds are the unmet needs of the slice t was made from: "Needs **S1**" in its heading. Something
// aw can't follow, such as a decision (Needs **D59**), stays unmet: only a person can tell.
func sliceNeeds(t *task.Task, tasks []*task.Task, plans []*plan.Plan) []string {
	file, id, ok := strings.Cut(t.Spec, "#")
	if !ok {
		return nil
	}
	i := slices.IndexFunc(plans, func(p *plan.Plan) bool { return strings.EqualFold(p.Path, file) })
	if i < 0 {
		return nil
	}
	pl := plans[i]
	sl := find(pl, id)
	if sl == nil {
		return nil
	}
	var why []string
	for _, m := range sl.Markers {
		needs, ok := strings.CutPrefix(m, "needs ")
		if !ok {
			continue
		}
		for _, n := range needSep.Split(strings.TrimSpace(needs), -1) {
			if n == "" {
				continue
			}
			dep := find(pl, n)
			if dep == nil {
				why = append(why, fmt.Sprintf("%s, which isn't a slice of %s", n, pl.Name))
				continue
			}
			if slices.Contains(dep.Markers, "dropped") {
				continue
			}
			switch lt := pl.Linked(tasks, dep.ID); {
			case lt == nil:
				why = append(why, dep.ID+", which has no task")
			case !lt.Merged():
				why = append(why, describe(lt))
			}
		}
	}
	return why
}

func find(p *plan.Plan, id string) *plan.Slice {
	for i := range p.Slices {
		if strings.EqualFold(p.Slices[i].ID, id) {
			return &p.Slices[i]
		}
	}
	return nil
}
