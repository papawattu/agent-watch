package ui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"agent-watch/internal/task"
)

// blockedDialog says why a task is blocked and what can be done about it (D244). It keeps the task as
// it was when it opened: the board refuses a choice made on anything older than the task is.
type blockedDialog struct {
	t      *task.Task
	why    string
	opts   []blockedOption
	sel    int
	off    int // the first line of the reason shown
	page   int // how many the last render showed
	action BlockedAction
}

type blockedOption struct {
	label, help string
	run         func(a *App) tea.Cmd
}

// reasonMsg carries the whole reason for d, "" if the history has all of it.
type reasonMsg struct {
	d    *blockedDialog
	text string
}

// openBlocked opens the dialog at once, from the snapshot, and then looks for the whole reason.
func (a *App) openBlocked(t *task.Task) tea.Cmd {
	_, why, _ := t.BlockedBy()
	d := &blockedDialog{t: t, why: why, action: BlockedAction{ID: t.ID, Events: len(t.History)}}
	d.opts = a.blockedOptions(d)
	a.mode, a.blocked = unblocking, d
	return func() tea.Msg {
		text, err := a.b.BlockReason(t.ID)
		if err != nil {
			text = "" // the history's reason will do
		}
		return reasonMsg{d, text}
	}
}

// blockedOptions are what the board lets the human do with any blocked task.
func (a *App) blockedOptions(d *blockedDialog) []blockedOption {
	t, id := d.t, d.t.ID
	to := t.UnblocksTo(func(id string) (string, bool) {
		if o := a.taskByID(id); o != nil {
			return o.State, true
		}
		return "", false
	})
	goes := "goes back to " + to
	if t.BlockedFrom == task.QAFailed && to == task.InQA { // D188
		goes = "its bugs are resolved: goes to " + to
	}
	if next := a.snap.AfterUnblock[id]; next != "" {
		goes += "; " + next
	}
	tells := "adds your text"
	if o := t.Owner; o != "" && o != task.Human {
		tells += " and tells " + o
		for _, ag := range a.snap.Agents {
			if ag.Name == o && ag.State == "remote" { // D144
				tells = "adds your text, for its next Loop"
			}
		}
	}
	do := func(do, text string) tea.Cmd {
		x := d.action
		x.Do, x.Text = do, strings.TrimSpace(text)
		return a.fromBlocked(x)
	}
	return []blockedOption{
		{"Unblock", goes, func(a *App) tea.Cmd {
			a.doing = "unblocking " + id + "…"
			return do(Unblock, "")
		}},
		{"Answer and unblock", tells, func(a *App) tea.Cmd {
			a.openForm(answerForm(d))
			return nil
		}},
		{"Give to someone else", "stays blocked; the new owner is mailed", func(a *App) tea.Cmd {
			a.assignPrompt("give "+id+" to (owner [reviewer])>", func(owner, reviewer string) tea.Cmd {
				x := d.action
				x.Do, x.Owner, x.Reviewer = Reassign, owner, reviewer
				return a.fromBlocked(x)
			})
			return nil
		}},
		{"Say what it waits for", "stays blocked; no more nudges about it", func(a *App) tea.Cmd {
			a.startPrompt(prompt{label: id + " waits for>", run: func(text string) tea.Cmd { return do(WaitFor, text) }})
			return nil
		}},
		{"Close", "ends it for good; asks for a reason first", func(a *App) tea.Cmd {
			a.startPrompt(prompt{label: "close " + id + " because>", allowEmpty: true, run: func(text string) tea.Cmd {
				x := d.action
				x.Do, x.Text = CloseTask, strings.TrimSpace(text)
				a.ask("Close "+id+" for good?", func() error { _, err := a.b.FromBlocked(x); return err }, "closed "+id)
				a.doingNext = "closing " + id + "…"
				return nil
			}})
			return nil
		}},
	}
}

// fromBlocked does x off the UI goroutine and shows what came of it.
func (a *App) fromBlocked(x BlockedAction) tea.Cmd {
	return func() tea.Msg {
		done, err := a.b.FromBlocked(x)
		return actionMsg{done: done, err: err}
	}
}

// answerForm asks for the answer that a blocked task goes on with. On an error it stays open.
func answerForm(d *blockedDialog) *form {
	f := &form{title: "Answer " + d.t.ID, send: "Add and unblock", fields: []field{{label: "Answer", multi: true}}}
	f.submit = func(a *App, f *form) tea.Cmd {
		x := d.action
		x.Do, x.Text = Answer, strings.TrimSpace(f.value("Answer"))
		if x.Text == "" {
			a.flashError("the answer is empty")
			return nil
		}
		return func() tea.Msg {
			done, err := a.b.FromBlocked(x)
			return formMsg{done: done, err: err}
		}
	}
	return f
}

func (a *App) blockedKey(k tea.KeyMsg) tea.Cmd {
	d := a.blocked
	choose := func(i int) tea.Cmd {
		a.mode, a.blocked = normal, nil
		return d.opts[i].run(a)
	}
	switch s := k.String(); s {
	case "esc":
		a.mode, a.blocked = normal, nil
	case "up", "k", "ctrl+p":
		d.sel = (d.sel + len(d.opts) - 1) % len(d.opts)
	case "down", "j", "ctrl+n":
		d.sel = (d.sel + 1) % len(d.opts)
	case "pgdown":
		d.off += max(d.page, 1)
	case "pgup":
		d.off -= max(d.page, 1)
	case "enter":
		return choose(d.sel)
	default:
		if len(s) == 1 && s[0] >= '1' && int(s[0]-'1') < len(d.opts) {
			return choose(int(s[0] - '1'))
		}
	}
	return nil
}

// box draws the dialog in at most w×h cells. Where that is too little, the reason gives way first, to
// one line, then the empty lines, then the ends of long options.
func (d *blockedDialog) box(a *App, w, h int) []string {
	dw := min(w, 100)
	in := max(dw-4, 1)
	title, head := "─ Blocked ", []string{d.t.ID + "  " + oneLine(d.t.Title)}
	if e, _, ok := d.t.BlockedBy(); ok {
		title = "─ Blocked by " + e.By + ", " + age(a.now(), e.At) + " ago "
	}
	if w := d.t.Waiting(); w != "" { // D171
		head = append(head, "Waits for "+oneLine(w))
	}
	var why []string
	for _, l := range strings.Split(d.why, "\n") {
		if l = oneLine(l); l != "" {
			why = append(why, wrapWords(l, in)...)
		}
	}
	if len(why) == 0 {
		why = []string{"(no reason given)"}
	}
	opts, gap := d.lines(in, true), []string{""}
	room := func() int { return h - 2 - len(head) - len(opts) - len(gap) } // the borders
	if room() < 1 {
		gap = nil
	}
	if room() < 1 {
		opts = d.lines(in, false)
	}
	if room() < 1 {
		head = head[:1]
	}
	n := max(room(), 1)
	d.off = max(min(d.off, len(why)-n), 0)
	d.page = n
	keys := fmt.Sprintf("─ <enter> or <1-%d> Do it   <esc> Cancel ", len(d.opts))
	if len(why) > n {
		keys += fmt.Sprintf("  <pgup/pgdn> Reason %d-%d of %d ", d.off+1, d.off+n, len(why))
		why = why[d.off : d.off+n]
	}
	var ls []string
	for _, part := range [][]string{head, why, gap, opts} {
		ls = append(ls, part...)
	}
	border := func(l, text, r string) string {
		return l + clip(text+strings.Repeat("─", max(dw-2-ansi.StringWidth(text), 0)), dw-2) + r
	}
	out := []string{border("┌", title, "┐")}
	for _, l := range ls {
		out = append(out, "│ "+fit(l, in)+" │")
	}
	out = append(out, border("└", keys, "┘"))
	return out[:min(len(out), max(h, 0))]
}

// wrapWords breaks s into lines of at most w cells, at spaces, and inside a word only when it is wider
// than a line: ansi.Wrap breaks names like builder-2 too.
func wrapWords(s string, w int) (out []string) {
	line := ""
	for _, word := range strings.Fields(s) {
		if line != "" && ansi.StringWidth(line)+1+ansi.StringWidth(word) <= w {
			line += " " + word
			continue
		}
		if line != "" {
			out = append(out, line)
		}
		parts := strings.Split(ansi.Hardwrap(word, w, true), "\n")
		out, line = append(out, parts[:len(parts)-1]...), parts[len(parts)-1]
	}
	return append(out, line)
}

// lines are the options at width w, one line each unless wrap.
func (d *blockedDialog) lines(w int, wrap bool) (out []string) {
	lw := 0
	for _, o := range d.opts {
		lw = max(lw, len(o.label))
	}
	lw += len("> 1 ") + 2
	for i, o := range d.opts {
		mark := " "
		if i == d.sel {
			mark = ">"
		}
		l := fit(fmt.Sprintf("%s %d %s", mark, i+1, o.label), lw)
		if !wrap || w-lw < 10 {
			out = append(out, l+o.help)
			continue
		}
		for _, h := range wrapWords(o.help, w-lw) {
			out = append(out, l+h)
			l = strings.Repeat(" ", lw)
		}
	}
	return out
}

// newTaskPage is a task's own page. While the task is blocked, b opens the dialog there too, and the
// page is read again when the task changes.
func newTaskPage(a *App, id string) *textView {
	v := newDescribe("task", id)
	v.task = id
	v.taskChanged(a)
	return v
}

// taskChanged reports whether the page's task has changed since the last call, and sets its keys.
func (v *textView) taskChanged(a *App) bool {
	t := a.taskByID(v.task)
	if t == nil {
		return false
	}
	v.keys = textKeys
	if t.State == task.Blocked {
		v.keys = append([]hint{{"b", "Unblock"}}, textKeys...)
	}
	n := len(t.History) + len(t.Notes)
	changed := n != v.taskEvents
	v.taskEvents = n
	return changed
}
