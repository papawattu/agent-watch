package ui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/charmbracelet/x/ansi"

	"agent-watch/internal/progress"
	"agent-watch/internal/task"
)

// The task list under :agents (D237): a line for each open task, with who has the next move. It is
// drawn from the snapshot alone and has no keys: :tasks is where a task is opened.

// taskGroup is what a task is doing, as the list tells it.
type taskGroup int

const (
	groupActive taskGroup = iota
	groupStuck
	groupWaiting
	groupQA
	numGroups
)

// taskGroups are the icon, the style and the name in the totals of each group.
var taskGroups = [numGroups]struct{ icon, style, name string }{
	groupActive:  {"●", "busy", "active"},
	groupStuck:   {"✗", "error", "stuck"},
	groupWaiting: {"○", "stopped", "waiting"},
	groupQA:      {"◆", "waiting", "in QA"},
}

// groupOf is an open task's group, and the plain word for where it is.
func groupOf(t *task.Task) (taskGroup, string) {
	switch t.State {
	case task.Blocked:
		return groupStuck, "blocked"
	case task.ChangesRequested:
		return groupStuck, "changes requested"
	case task.QAFailed:
		return groupStuck, "QA failed"
	case task.InQA:
		return groupQA, "in QA"
	}
	if t.Waiting() != "" {
		return groupWaiting, "waiting"
	}
	switch t.State {
	case task.New:
		return groupWaiting, "new"
	case task.Assigned:
		return groupActive, "assigned"
	case task.InProgress:
		return groupActive, "building"
	case task.InReview:
		return groupActive, "in review"
	case task.Approved:
		if t.NotPushed() != nil { // D233
			return groupActive, t.StateWord()
		}
		return groupActive, "to merge"
	case task.QAPassed:
		return groupActive, "to accept"
	}
	return groupActive, t.State
}

// nextMove is who has a task's next move, as the watcher's movers has it, or what the task waits for.
// Where nobody on the team can make the move, it is the human's.
func (a *App) nextMove(t *task.Task) string {
	if _, ok := t.WaitsForHuman(); ok {
		return task.Human
	}
	if w := t.Waiting(); w != "" {
		if strings.HasPrefix(w, "T-") {
			w = "after " + w
		}
		return w
	}
	switch t.State {
	case task.Assigned, task.InProgress, task.ChangesRequested:
		return cmp.Or(t.Owner, task.Human)
	case task.InReview:
		return cmp.Or(t.Reviewer, task.Human)
	case task.Approved:
		if who := a.holders("merge"); who != task.Human || !a.snap.AwMerges {
			return who
		}
		return "aw" // D265
	case task.InQA:
		return a.holders("qa")
	case task.QAPassed:
		return a.holders("accept")
	}
	if t.State == task.New && a.snap.AwAssigns { // D265: the watcher gives it to a builder
		return "aw"
	}
	return a.holders("task.manage")
}

// holders are the agents of the team with a capability, or the human when there are none.
func (a *App) holders(capability string) string {
	var out []string
	for _, ag := range a.snap.Agents {
		if ag.State != "orphan" && slices.ContainsFunc(a.snap.Personas, func(p PersonaRow) bool {
			return p.Name == ag.Persona && slices.Contains(p.Caps, capability)
		}) {
			out = append(out, ag.Name)
		}
	}
	return cmp.Or(strings.Join(out, ", "), task.Human)
}

// inStateSince is when a task came into the state it is in, or was merged without a push.
func inStateSince(t *task.Task) time.Time {
	if m := t.NotPushed(); m != nil && t.State == task.Approved {
		return m.At
	}
	for i := len(t.History) - 1; i >= 0; i-- {
		if e := t.History[i]; e.From != e.To {
			return e.At
		}
	}
	return t.Created
}

// oneLine is s without escapes and with single spaces for line breaks and other control characters: agents
// write the titles and what a task waits for.
func oneLine(s string) string {
	return strings.Join(strings.FieldsFunc(ansi.Strip(s), func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
}

// lastNote is the start of a task's newest progress note (D234), or "-". enter on the task has all of them.
func lastNote(t *task.Task) string {
	if len(t.Notes) == 0 {
		return "-"
	}
	return ansi.Truncate(oneLine(t.Notes[len(t.Notes)-1].Note), 40, "…")
}

// listed is a task as the list has it.
type listed struct {
	group                taskGroup
	id, title, word, who string
	since                time.Time
	detail               string // the round and the calls of a Loop's task, where there is room (D268)
}

// rank puts what is stuck or the human's to move first. The rest keeps the tasks' order (D265).
func (l listed) rank() int {
	if l.group == groupStuck || l.who == task.Human {
		return 0
	}
	return 1
}

// openTasks are the open tasks in the list's order, without those in QA, and how many each group has.
func (a *App) openTasks() (ls []listed, counts [numGroups]int) {
	for _, t := range a.snap.Tasks {
		if !t.Open() {
			continue
		}
		g, word := groupOf(t)
		counts[g]++
		if g != groupQA {
			l := listed{group: g, id: t.ID, title: oneLine(t.Title), word: word, who: oneLine(a.nextMove(t)), since: inStateSince(t)}
			if g == groupActive && a.snap.LoopsErr == "" { // D268; an old list of Loops would show an old stage
				if p, ok := progress.Of(t, a.snap.Loops, a.snap.Project); ok {
					l.word, l.detail = p.Short(), p.Detail()
				}
			}
			ls = append(ls, l)
		}
	}
	slices.SortStableFunc(ls, func(x, y listed) int {
		return cmp.Compare(x.rank(), y.rank()) // stable: the board lists the tasks by number
	})
	return ls, counts
}

// taskList is the list's lines, none when it doesn't show. It has the lines the agents leave, but for a
// spare one that a filter or a prompt is typed on, so neither the list nor the table moves then. A list
// of commands or a form over the table has all the lines.
func (a *App) taskList() []string {
	if t, ok := a.top().(*tableView); !ok || t.res != agentsRes || a.opts.TaskList == "off" ||
		a.mode == command || a.mode == composing || a.choosing() {
		return nil
	}
	ls, counts := a.openTasks()
	room := a.fullBody() - 2 - len(a.snap.Agents) // the table's header, and the spare line
	n := min(len(ls), room-2)                     // the heading and the totals
	if n < 0 || (n == 0 && counts[groupQA] == 0) || (n == 0 && len(ls) > 0) {
		return nil
	}
	head := " " + titleStyle.Render("Tasks")
	if a.snap.Coxswain != "" { // D268
		merged, total := progress.Count(a.snap.Tasks)
		head = clip(head+styles[""].Render("  "+progress.Bar(merged, total, 12)), a.w)
	}
	out := append([]string{head}, a.taskLines(ls)[:n]...)
	if n > 0 && room > n+2 {
		out = append(out, "")
	}
	var totals []string
	for g, look := range taskGroups {
		totals = append(totals, styles[look.style].Render(look.icon)+styles[""].Render(fmt.Sprintf(" %d %s", counts[g], look.name)))
	}
	if more := len(ls) - n; more > 0 {
		totals = append(totals, labelStyle.Render(fmt.Sprintf("+%d more", more)))
	}
	return append(out, clip(" "+strings.Join(totals, "   "), a.w))
}

// detailWidth is the width from which the list has the round and the calls of a Loop's task.
const detailWidth = 120

// taskLines draws the tasks in columns. The title gives way first, then the end of the line: who and
// the age come after the word for the state.
func (a *App) taskLines(ls []listed) []string {
	var idW, titleW, wordW, whoW, ageW int
	ages := make([]string, len(ls))
	for i, l := range ls {
		if l.detail != "" && a.w >= detailWidth {
			ls[i].word += ", " + l.detail
			l = ls[i]
		}
		ages[i] = age(a.now(), l.since)
		idW, titleW = max(idW, ansi.StringWidth(l.id)), max(titleW, ansi.StringWidth(l.title))
		wordW, whoW = max(wordW, ansi.StringWidth(l.word)), max(whoW, ansi.StringWidth(l.who))
		ageW = max(ageW, len(ages[i]))
	}
	whoW = min(whoW, max(16, a.w/5)) // what a task waits for can be long
	titleW = max(min(titleW, a.w-(3+idW+2+2+wordW+2+whoW+2+ageW+1)), 0)
	out := make([]string, len(ls))
	for i, l := range ls {
		look := taskGroups[l.group]
		id := fit(l.id, idW) + "  "
		if titleW > 0 {
			id += fit(l.title, titleW) + "  "
		}
		out[i] = clip(" "+styles[look.style].Render(look.icon)+" "+styles[""].Render(id)+styles[look.style].Render(fit(l.word, wordW))+
			styles[""].Render("  "+fit(l.who, whoW)+"  "+fmt.Sprintf("%*s", ageW, ages[i])), a.w)
	}
	return out
}
