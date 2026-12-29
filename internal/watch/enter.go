package watch

import (
	"fmt"
	"time"

	"agent-watch/internal/mail"
	"agent-watch/internal/usage"
)

// A harness can take a typed line and lose its Enter: as it starts (D141), and for a moment after
// it reports that a turn has ended (D251). The line then stands in its input, and the agent is
// never woken. So the watcher looks at each line it typed until the harness has taken it.

const (
	lineWait   = 10 * time.Second // from typing a line, or the last Enter, to the next look
	lineEnters = 3                // Enters pressed again for one line
)

// typeLine types a line into an agent's pane, and keeps it for confirmLine.
func (w *Watcher) typeLine(name string, as *agentState, line string, now time.Time) error {
	l, err := TypeLine(w.Manager, w.Tmux, name, line)
	if err != nil {
		return err
	}
	as.taken()
	as.Typed, as.TypedStamp, as.TypedOwed, as.TypedAt = l.text, l.stamp, l.owed, now
	return nil
}

// taken forgets the line typed last.
func (as *agentState) taken() {
	as.Typed, as.TypedStamp, as.TypedOwed, as.TypedTries, as.TypedAt, as.TypedTold = "", "", false, 0, time.Time{}, false
}

// input is what stands in the agent's input line, without its white space; seen is false when the
// screen shows none.
func (w *Watcher) input(name string) (text string, seen bool, err error) {
	return inputOf(w.Manager, w.Tmux, name)
}

// confirmLine makes sure the line typed last was taken. A submitted line always brings a new hook
// report. While none has come and the line stands in the agent's input, Enter is pressed again, up to
// lineEnters times, and then the managers are told, once. Enter is pressed only when nothing but the
// line stands there: what a person typed is theirs to send. It reports whether the agent is held: the
// line is still there, so nothing else may be typed after it.
func (w *Watcher) confirmLine(name string, as *agentState, now time.Time, r *Report) (bool, error) {
	if as.Typed == "" {
		return false, nil
	}
	l := Line{w.Manager, w.Tmux, name, as.Typed, as.TypedStamp,
		as.TypedOwed || as.TypedStamp == ""} // "": how an older aw kept it
	status, reported := l.reported()
	as.TypedStamp, as.TypedOwed = l.stamp, l.owed
	if reported {
		as.taken()
		return false, nil
	}
	if status != "idle" { // still in the turn it was typed in
		return false, nil
	}
	in, err := l.look()
	if err != nil {
		return false, err
	}
	due := now.Sub(as.TypedAt) >= lineWait
	if !in.there {
		if due {
			as.taken()
			return false, nil
		}
		// It may not be drawn yet, and a line typed after it would stand behind it. With no input line
		// to look at, nothing is known, and nothing held.
		return in.seen, nil
	}
	if !due || as.TypedTold || !in.alone && w.attached[name] { // attached: they are at it
		return true, nil
	}
	if as.TypedTries >= lineEnters {
		if err := w.tellUnsent(name, as.Typed, in.alone); err != nil {
			return true, err
		}
		as.TypedTold = true
		r.Unsent[name] = as.Typed
		return true, nil
	}
	if in.alone {
		if err := l.enter(); err != nil {
			return true, err
		}
		w.logWake(r, name, usage.Enter, fmt.Sprint(as.TypedTries+1), "")
	}
	as.TypedTries++
	as.TypedAt = now
	return true, nil
}

// tellUnsent mails the managers that a line stays in an agent's input.
func (w *Watcher) tellUnsent(name, line string, alone bool) error {
	why := fmt.Sprintf("The watcher pressed Enter for it %d more times, and it is still there.", lineEnters)
	if !alone {
		why = "There is other text in the input with it, which may be a person's, so the watcher doesn't press Enter."
	}
	_, err := w.Store.Send(&mail.Message{From: mail.Watcher, To: w.managers(name), Kind: "status",
		Priority: "urgent", // status mail waits for the next wake (D204); this is the wake
		Subject:  fmt.Sprintf("%s isn't woken: a line from aw stays in its input", name),
		Body: fmt.Sprintf("The watcher typed this line for %s, and it wasn't sent:\n\n    %s\n\n%s\n\n"+
			"Until the input is sent or cleared, the watcher types nothing more to %s, so it isn't told of new mail either. "+
			"Look with: aw peek %s. To send or clear it: aw attach %s. To start it afresh: aw restart %s. This is said once.\n",
			name, line, why, name, name, name, name)})
	return err
}
