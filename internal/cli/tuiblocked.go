package cli

import (
	"fmt"
	"strings"
	"time"

	"agent-watch/internal/mail"
	"agent-watch/internal/remote"
	"agent-watch/internal/task"
	"agent-watch/internal/ui"
)

// FromBlocked does what the human chose for a blocked task, through the CLI's code (D37, D244). The
// board refuses it if anything has happened to the task since the dialog read it.
func (b *tuiBackend) FromBlocked(x ui.BlockedAction) (string, error) {
	p, me := b.p, mail.Human
	board := func(events int) *task.Board {
		return p.Tasks.If(func(t *task.Task) error { return t.StillBlocked(events) })
	}
	unblock := func(events int) (string, error) {
		t, err := board(events).Unblock(me, x.ID)
		if err != nil {
			return "", err
		}
		return t.ID + " is " + t.State, nil
	}
	switch x.Do {
	case ui.Unblock:
		return unblock(x.Events)
	case ui.Answer:
		told, err := amendOn(p, board(x.Events), me, x.ID, x.Text)
		if err != nil {
			return "", err // still blocked
		}
		// The unblock comes last: the dispatcher acts on it only as the latest event (D122, D130, D186).
		now, err := unblock(x.Events + 1)
		if err != nil {
			return "", fmt.Errorf("%s, but not unblocked: %w", told, err)
		}
		return now + "; " + told, nil
	case ui.Reassign:
		return assignOn(p, board(x.Events), me, x.ID, x.Owner, x.Reviewer)
	case ui.WaitFor:
		t, err := board(x.Events).Wait(me, x.ID, x.Text)
		if err != nil {
			return "", err
		}
		return t.ID + " waits for " + t.Waiting(), nil
	case ui.CloseTask:
		t, err := board(x.Events).Close(me, x.ID, x.Text)
		if err != nil {
			return "", err
		}
		return t.ID + " is closed", nil
	}
	return "", fmt.Errorf("%s: unknown action %q", x.ID, x.Do)
}

// BlockReason is the text of the mail that blocked the task, or "" when no mail did or it is no longer
// there: the history has only its subject, which for a remote agent's task is the title (D244).
func (b *tuiBackend) BlockReason(id string) (string, error) {
	b.mu.Lock()
	p, boxes := b.p, b.boxes()
	limits := map[string]int{}
	for _, box := range boxes {
		limits[box] = b.mailLimit(box)
	}
	b.mu.Unlock()
	t, err := p.Tasks.Get(id)
	if err != nil {
		return "", err
	}
	e, subject, ok := t.BlockedBy()
	if !ok {
		return "", nil
	}
	var best *mail.Message
	off := time.Minute // the mail is stamped just before the event
	for _, box := range boxes {
		es, _, err := p.Store.Recent(box, limits[box])
		if err != nil {
			return "", err
		}
		for _, m := range es {
			m := m.Message
			if d := e.At.Sub(m.Date).Abs(); m.Kind == "blocked" && m.Task == id && m.From == e.By && m.Subject == subject && d < off {
				best, off = m, d
			}
		}
	}
	if best == nil || strings.TrimSpace(best.Body) == "" {
		return "", nil
	}
	if subject == id+" blocked: "+t.Title { // aw's own subject says nothing more
		return best.Body, nil
	}
	return subject + "\n" + best.Body, nil
}

// afterUnblock is what aw does next with each blocked task once it is unblocked, where the Loops, as
// last listed, tell (D244).
func (p *project) afterUnblock(s *ui.Snapshot) map[string]string {
	if s.Coxswain == "" || s.LoopsErr != "" || s.LoopsLoading {
		return nil
	}
	rules := &remote.Dispatcher{Config: p.Config, Home: p.Home} // all that AfterUnblock reads
	states := map[string]string{}
	for _, t := range s.Tasks {
		states[t.ID] = t.State
	}
	out := map[string]string{}
	for _, t := range s.Tasks {
		if t.State != task.Blocked {
			continue
		}
		to := t.UnblocksTo(func(id string) (string, bool) { st, ok := states[id]; return st, ok })
		if next := rules.AfterUnblock(t, to, s.Loops); next != "" {
			out[t.ID] = next
		}
	}
	return out
}
