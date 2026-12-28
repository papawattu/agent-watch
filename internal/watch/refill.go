package watch

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"agent-watch/internal/decisions"
	"agent-watch/internal/mail"
	"agent-watch/internal/task"
)

// dryState is a dry spell of the task board (D205): since when, when the product owner was
// asked for work and reminded, and whether the human was told.
type dryState struct {
	Since     time.Time `json:"since"`
	Mailed    time.Time `json:"mailed,omitzero"`
	Reminded  time.Time `json:"reminded,omitzero"`
	Escalated bool      `json:"escalated,omitempty"`
}

// builderWork reports whether a task holds work a builder can pick up or is doing (D205).
func builderWork(t *task.Task) bool {
	if t.Waiting() != "" {
		return false
	}
	switch t.State {
	case task.New, task.Assigned, task.InProgress, task.ChangesRequested:
		return true
	}
	return false
}

// refillTo is who is asked for work when the board runs dry: the agents that accept work (the
// product owner), with the task.manage holders on cc; the managers when nobody accepts.
func (w *Watcher) refillTo() (to, cc []string) {
	for _, a := range w.Manager.Config.Agents {
		if a.Persona != nil && a.Persona.Has("accept") && !a.Remote() {
			to = append(to, a.Name)
		}
	}
	if len(to) == 0 {
		return w.managers(), nil
	}
	for _, m := range w.ReportTo {
		if !slices.Contains(to, m) {
			cc = append(cc, m)
		}
	}
	return to, cc
}

// refill watches for a dry task board (D205): while fewer than RefillMin open tasks hold builder
// work for RefillAfter, the product owner is asked once to cut the next work, reminded once after
// RefillRemind, and the human is told after RefillEscalate. Quiet hours don't hold it: an idle
// night is when work is most wanted. Work arriving ends the spell, and the next one starts over.
func (w *Watcher) refill(st *state, tasks []*task.Task, now time.Time, r *Report) error {
	if w.RefillMin <= 0 {
		return w.endDry(st)
	}
	ready := 0
	var stuck []string
	for _, t := range tasks {
		switch {
		case !t.Open():
		case builderWork(t):
			ready++
		case t.State == task.Blocked || t.Waiting() != "":
			why := t.State
			if wt := t.Waiting(); wt != "" {
				why = "waiting for " + wt
			}
			stuck = append(stuck, fmt.Sprintf("  %s %s: %s", t.ID, why, oneLine(t.Title, maxSubject)))
		}
	}
	if ready >= w.RefillMin {
		return w.endDry(st)
	}
	if st.Dry == nil {
		st.Dry = &dryState{Since: now}
	}
	d := st.Dry
	dry := now.Sub(d.Since)
	if dry < or(w.RefillAfter, 30*time.Minute) {
		return nil
	}
	to, cc := w.refillTo()
	state := fmt.Sprintf("The task board has had %d open task%s with work for builders for %s; the team can take %d at once. "+
		"So builders, and the GPUs they run on, sit idle.", ready, plural(ready), ago(dry), w.RefillMin)
	ask := "Cut the next work now. Read the plans (aw plan), the backlog (aw backlog), open issues and your notes; pick the most valuable " +
		"items that don't wait on a decision from the human; and turn them into ready tasks with acceptance criteria " +
		"(aw task new, or a request to the orchestrator to file and assign them). Aim for at least " + fmt.Sprint(w.RefillMin) +
		" tasks that can run at once. Anything only the human can decide goes to the human in one mail; it doesn't hold up the rest."
	if len(stuck) > 0 {
		ask += "\n\nBlocked or waiting (not counted; leave them unless you can unblock them):\n" + strings.Join(stuck, "\n")
	}
	switch {
	case d.Mailed.IsZero():
		if _, err := w.Store.Send(&mail.Message{From: mail.Watcher, To: to, Cc: cc, Kind: "request", Priority: "normal", Topic: dryTopic,
			Subject: "The task board is dry: cut the next work", Body: state + "\n\n" + ask + "\n"}); err != nil {
			return fmt.Errorf("refill mail: %w", err)
		}
		d.Mailed, r.Refill = now, "asked"
	case d.Reminded.IsZero() && now.Sub(d.Mailed) >= or(w.RefillRemind, 2*time.Hour):
		if _, err := w.Store.Send(&mail.Message{From: mail.Watcher, To: to, Cc: cc, Kind: "request", Priority: "normal", Topic: dryTopic,
			Subject: "Still dry: the task board needs work", Body: state + " You were asked " + ago(now.Sub(d.Mailed)) + " ago.\n\n" + ask + "\n"}); err != nil {
			return fmt.Errorf("refill reminder: %w", err)
		}
		d.Reminded, r.Refill = now, "reminded"
	case !d.Escalated && w.RefillEscalate > 0 && now.Sub(d.Mailed) >= w.RefillEscalate:
		if _, err := w.Store.Send(&mail.Message{From: mail.Watcher, To: []string{mail.Human}, Kind: "status", Topic: dryTopic,
			Subject: fmt.Sprintf("The task board has been dry for %s", ago(dry)),
			Body: state + "\n\n" + strings.Join(to, ", ") + " were asked for work " + ago(now.Sub(d.Mailed)) +
				" ago and reminded, and no work has come. Check their inbox and notes (aw peek " + to[0] + "), or give them the next goal.\n"}); err != nil {
			return fmt.Errorf("refill escalation: %w", err)
		}
		if w.Decide != nil { // a decision in aw decisions and the summary until work arrives
			if err := decisions.Note(w.Decide.StateDir, refillKey, decisions.Pending{Kind: decisions.Board, At: now,
				Text:    fmt.Sprintf("the task board has had too little builder work since %s; %s didn't refill it", d.Since.Local().Format("Jan 2 15:04"), strings.Join(to, ", ")),
				Command: "aw peek " + to[0] + " | aw mail send " + to[0] + " -s \"next goal\""}); err != nil {
				return fmt.Errorf("recording the dry board: %w", err)
			}
		}
		d.Escalated, r.Refill = true, "escalated"
	}
	return nil
}

// refillKey is the dry board's decision key (D205).
const refillKey = "board:dry"

// endDry ends a dry spell, and forgets its decision if it was escalated.
func (w *Watcher) endDry(st *state) error {
	if st.Dry != nil && st.Dry.Escalated && w.Decide != nil {
		if err := decisions.Forget(w.Decide.StateDir, refillKey); err != nil {
			return fmt.Errorf("forgetting the dry board: %w", err)
		}
	}
	st.Dry = nil
	return nil
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
