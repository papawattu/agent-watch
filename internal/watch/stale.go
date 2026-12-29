package watch

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"agent-watch/internal/mail"
	"agent-watch/internal/task"
)

// The reminders of tasks that haven't moved for task_stale (D54) roll as one mail per recipient
// (D253): a newer one replaces the unread one before it, and takes over the tasks in that which still
// haven't moved.

// staleTopic is on every such mail, beside the taskTopic of each task in it.
const staleTopic = "stale"

// remindStale mails each recipient about the tasks that became due for it in this pass, in one mail,
// with those it hasn't read about yet.
func (w *Watcher) remindStale(due, tasks []*task.Task, now time.Time) error {
	var boxes []string
	for _, t := range due {
		for _, to := range w.managers(w.movers(t)...) {
			if !slices.Contains(boxes, to) {
				boxes = append(boxes, to)
			}
		}
	}
	for _, box := range boxes {
		unread, _, err := w.unreadStale(box, tasks)
		if err != nil {
			return err
		}
		var about []*task.Task
		for _, t := range tasks { // in the board's order
			if slices.Contains(unread, t) || slices.Contains(due, t) && has(w.managers(w.movers(t)...), box) {
				about = append(about, t)
			}
		}
		if err := w.sendStale(box, about, now); err != nil {
			return err
		}
	}
	return nil
}

// unreadStale is the tasks that box has an unread reminder of, and of which that is still true.
// names is every task in those reminders, by its topic.
func (w *Watcher) unreadStale(box string, tasks []*task.Task) (out []*task.Task, names []string, err error) {
	es, err := w.Store.List(box, true)
	if err != nil {
		return nil, nil, err
	}
	for _, e := range es {
		topics := strings.Fields(e.Message.Topic)
		if e.Message.From != mail.Watcher || e.Flagged || e.Replied || !slices.Contains(topics, staleTopic) {
			continue // a flagged or answered one isn't replaced, so it goes on saying it
		}
		names = append(names, topics...)
		for _, t := range tasks {
			if slices.Contains(topics, taskTopic(t.ID)) && t.State != task.Blocked && !t.Updated.After(e.Sent()) &&
				len(w.movers(t)) > 0 && has(w.managers(w.movers(t)...), box) {
				out = append(out, t)
			}
		}
	}
	return out, names, nil
}

func (w *Watcher) sendStale(box string, ts []*task.Task, now time.Time) error {
	m := &mail.Message{From: mail.Watcher, To: []string{box}, Kind: "status", Topic: staleTopic}
	for _, t := range ts {
		m.Topic += " " + taskTopic(t.ID)
	}
	if len(ts) == 1 {
		t := ts[0]
		m.Task = t.ID
		m.Subject = fmt.Sprintf("%s has been %s for %s", t.ID, t.State, ago(now.Sub(t.Updated)))
		m.Body = fmt.Sprintf("%s (%s) hasn't changed for %s. It's %s's move.\nCheck it with `aw task show %s`, then reassign, block or unblock it.\n",
			t.ID, oneLine(t.Title, maxSubject), ago(now.Sub(t.Updated)), strings.Join(w.movers(t), ", "), t.ID)
	} else {
		var states, lines []string
		count := map[string]int{}
		for _, t := range ts {
			if count[t.State]++; count[t.State] == 1 {
				states = append(states, t.State)
			}
			lines = append(lines, fmt.Sprintf("  %s %s: %s for %s, %s's move\n", t.ID, oneLine(t.Title, maxSubject), t.State, ago(now.Sub(t.Updated)), strings.Join(w.movers(t), ", ")))
		}
		if len(states) > 1 {
			for i, s := range states {
				states[i] = fmt.Sprintf("%d %s", count[s], s)
			}
		}
		m.Subject = fmt.Sprintf("%d tasks haven't moved: %s", len(ts), strings.Join(states, ", "))
		m.Body = "These tasks haven't changed for a while:\n\n" + strings.Join(lines, "") +
			"\nCheck one with `aw task show T-n`, then reassign, block or unblock it.\n"
	}
	_, err := w.Store.Send(m)
	return err
}

// sendAbout sends m, another kind of reminder, which is about t alone. It replaces an unread mail that
// lists t among others, so those others are said again first.
func (w *Watcher) sendAbout(t *task.Task, m *mail.Message, tasks []*task.Task, now time.Time) error {
	for _, box := range m.To {
		unread, names, err := w.unreadStale(box, tasks)
		if err != nil {
			return err
		}
		rest := slices.DeleteFunc(unread, func(x *task.Task) bool { return x.ID == t.ID })
		if len(rest) > 0 && slices.Contains(names, taskTopic(t.ID)) {
			if err := w.sendStale(box, rest, now); err != nil {
				return err
			}
		}
	}
	_, err := w.Store.Send(m)
	return err
}
