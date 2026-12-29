package watch

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"agent-watch/internal/agent"
	"agent-watch/internal/tmux"
)

// Pane is what typing a line and looking at it needs from tmux.
type Pane interface {
	SendText(name, text string) error
	Capture(name string, lines int, ansi bool) (string, error)
}

// Line is a line typed into an agent's input, whose Enter may have been lost (D251). The watcher looks
// at its own from pass to pass (confirmLine); Confirm waits, for a sender who is there (D256).
type Line struct {
	m     *agent.Manager
	pane  Pane
	agent string
	text  string
	stamp string // the agent's last report when the line was typed
	owed  bool   // the reports up to the end of a turn may be an earlier line's
}

// TypeLine types a line into an agent's pane and presses Enter.
func TypeLine(m *agent.Manager, pane Pane, name, text string) (Line, error) {
	// A report that an earlier line still has to bring isn't this line's: pi's can take 25 s (D259).
	// Asked before the status is read: that report may come in between. This way round it is still owed;
	// the other way it would be taken for this line's.
	owed := m.NoteTyped(name)
	// Read here, just before typing: a turn that ends earlier brings a report that isn't this line's.
	// Nor is the end of the turn that a busy agent is in.
	status, stamp := m.HookStatusStamp(name)
	return Line{m, pane, name, text, stamp, owed || status != "idle"}, pane.SendText(tmux.SessionName(name), text)
}

// reported is whether a hook report shows that the line was taken, and the agent's status. While
// reports are owed to an earlier line, none does; the end of that line's turn is the last of them.
func (l *Line) reported() (status string, taken bool) {
	status, stamp := l.m.HookStatusStamp(l.agent)
	changed := status != "idle" || stamp != l.stamp
	if !l.owed {
		return status, changed
	}
	if status == "idle" && changed {
		l.stamp, l.owed = stamp, false
	}
	return status, false
}

// inputLook is what the agent's input line says about a typed line.
type inputLook struct {
	seen  bool   // the screen shows an input line
	text  string // what stands in it, without white space
	there bool   // the line stands in it
	alone bool   // and nothing else does: only then may Enter be pressed again
}

func (l Line) look() (inputLook, error) {
	text, seen, err := inputOf(l.m, l.pane, l.agent)
	line := squash(l.text)
	there := seen && line != "" && strings.Contains(text, line)
	return inputLook{seen, text, there, there && text == line}, err
}

// enter presses Enter alone.
func (l Line) enter() error { return l.pane.SendText(tmux.SessionName(l.agent), "") }

// inputOf is what stands in an agent's input line, without its white space; seen is false when the
// screen shows none.
func inputOf(m *agent.Manager, pane Pane, name string) (text string, seen bool, err error) {
	screen, err := pane.Capture(tmux.SessionName(name), 0, true)
	if err != nil {
		return "", false, err
	}
	text, seen = m.Input(name, screen)
	return squash(text), seen, nil
}

// squash drops all white space, so a line that the pane wrapped still matches.
func squash(s string) string {
	return strings.Join(strings.Fields(s), "")
}

const (
	confirmWait = 3 * time.Second // from typing the line, or the last Enter, to the next Enter
	confirmPoll = 200 * time.Millisecond
)

// hidden is an input that isn't shown whole, squashed: Claude Code names a long text instead of
// showing it, and pi scrolls it.
var hidden = regexp.MustCompile(`\[Pastedtext#\d|[↑↓]\d+more`)

// ErrUnsent is Confirm's when the line stays in the input.
var ErrUnsent = errors.New("not sent")

// Confirm waits until the line was taken, which empties the input: an agent in a turn queues it, and
// shows it elsewhere. A line that stays gets Enter again, up to lineEnters times
// and only when nothing else stands there; then, or beside other text, Confirm says that it wasn't
// sent. Where aw finds no input line, nothing is known, and it says nothing.
func (l *Line) Confirm(sleep func(time.Duration)) error {
	if !l.m.ShowsInput(l.agent) {
		return nil
	}
	for tries := 0; ; tries++ {
		in, taken, err := l.await(sleep, tries > 0) // a second Enter goes only to a line that was seen
		if err != nil {
			return fmt.Errorf("the line was typed for %s, but aw can't see whether it was sent: %w", l.agent, err)
		}
		why := ""
		switch {
		case taken:
			return nil
		case !in.there:
			why = "its input holds text that isn't shown whole"
		case !in.alone:
			why = "other text stands in the input with it"
		case tries == lineEnters:
			why = fmt.Sprintf("it stays in the input after %d more Enters", lineEnters)
		}
		if why != "" {
			return fmt.Errorf("%w to %s: %s (aw attach %s to send or clear it)", ErrUnsent, l.agent, why, l.agent)
		}
		if err := l.enter(); err != nil {
			return err
		}
	}
}

// await looks at the line for confirmWait, or until it was taken. drawn: it was seen in the input before.
func (l *Line) await(sleep func(time.Duration), drawn bool) (in inputLook, taken bool, err error) {
	for waited := time.Duration(0); ; waited += confirmPoll {
		_, reported := l.reported() // before looking: a report that comes in between says nothing of the screen
		if in, err = l.look(); err != nil {
			return in, false, err
		}
		drawn = drawn || in.there
		gone := !in.there && !hidden.MatchString(in.text)
		// A line that stands there wasn't taken, whatever the report: pi's can come 25 s late, and be an
		// earlier line's. Not there may mean not drawn yet, unless it was seen before or a report came.
		if gone && (reported || drawn && in.seen || waited >= confirmWait) {
			return in, true, nil
		}
		if waited >= confirmWait {
			return in, false, nil
		}
		sleep(confirmPoll)
	}
}
