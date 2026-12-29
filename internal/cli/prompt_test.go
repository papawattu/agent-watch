package cli

import (
	"strings"
	"testing"
	"time"

	"agent-watch/internal/tmux/tmuxtest"
	"agent-watch/internal/usage"
)

// T-54 (D256): aw prompt and the TUI's prompt look whether their line was taken.

// promptPane is an agent's input line: typed text goes in and Enter submits it, but for the first drop
// Enters.
type promptPane struct {
	*tmuxtest.Fake
	pi        bool
	text      string
	drop      int
	late      int // captures before typed text is drawn
	enters    int // Enters pressed alone
	submitted []string
	onEnter   func() // after each Enter
	draw      func(text string) string
}

func (b *promptPane) SendText(name, text string) error {
	if text == "" {
		b.enters++
	}
	b.text += text
	if b.drop > 0 {
		b.drop--
	} else if b.text != "" {
		b.submitted, b.text = append(b.submitted, b.text), ""
	}
	if b.onEnter != nil {
		b.onEnter()
	}
	return nil
}

func (b *promptPane) Capture(string, int, bool) (string, error) {
	in := b.text
	if b.late > 0 {
		b.late--
		in = ""
	}
	if b.draw != nil {
		in = b.draw(in)
	}
	const rule = "────────────\n"
	if b.pi {
		return "● ok\n" + rule + in + "\x1b[7m \x1b[0m\n" + rule + "~/p (main)\n", nil
	}
	return "● ok\n" + rule + "❯\u00a0" + in + "\n" + rule + "  auto mode on\n", nil
}

// promptEnv is a team whose devops runs on rt and is idle.
func promptEnv(t *testing.T, rt string, drop int) (*env, *promptPane) {
	t.Helper()
	e := initialised(t)
	e.path = append(e.path, "pi")
	e.writeFile(".aw/aw.toml", "[[agent]]\nname = \"devops\"\npersona = \"devops\"\nruntime = \""+rt+"\"\n")
	e.run("", "up")
	e.run("devops", "status", "idle")
	b := &promptPane{Fake: e.tmux, pi: rt == "pi", drop: drop}
	e.pane = b
	return e, b
}

// promptWays are the two ways a person's line goes to an agent.
var promptWays = map[string]func(e *env, text string) error{
	"aw prompt": func(e *env, text string) error {
		_, err := e.runIn("", "", "prompt", "devops", text)
		return err
	},
	"tui": func(e *env, text string) error { return e.backend("").Prompt("devops", text) },
}

func eachPrompt(t *testing.T, drop int, f func(t *testing.T, e *env, b *promptPane, send func(string) error)) {
	for way, send := range promptWays {
		for _, rt := range []string{"claude-code", "pi"} {
			t.Run(way+"/"+rt, func(t *testing.T) {
				e, b := promptEnv(t, rt, drop)
				f(t, e, b, func(text string) error { return send(e, text) })
			})
		}
	}
}

func TestPromptLostEnter(t *testing.T) {
	eachPrompt(t, 1, func(t *testing.T, e *env, b *promptPane, send func(string) error) {
		if err := send("run the tests"); err != nil {
			t.Fatal(err)
		}
		if b.enters != 1 || strings.Join(b.submitted, "|") != "run the tests" {
			t.Errorf("%d Enters, submitted %q", b.enters, b.submitted)
		}
		if n := len(e.slept); n != 15 {
			t.Errorf("%d looks 200ms apart; want 3 s before the Enter, none after it", n)
		}
		wakes, err := usage.ReadWakes(e.root + "/.aw/state/typed.jsonl")
		if err != nil || len(wakes) != 1 || wakes[0].Kind != "prompt" {
			t.Errorf("wakes %+v, %v; want the prompt once", wakes, err)
		}
	})
}

// A line that went through gets no second Enter, also when no report comes or it is drawn late.
func TestPromptTaken(t *testing.T) {
	eachPrompt(t, 0, func(t *testing.T, e *env, b *promptPane, send func(string) error) {
		for range 2 {
			if err := send("run the tests"); err != nil {
				t.Fatal(err)
			}
		}
		if b.enters != 0 || len(b.submitted) != 2 {
			t.Errorf("%d Enters, submitted %q", b.enters, b.submitted)
		}
	})
}

// A report beside an empty input ends the check at once.
func TestPromptReported(t *testing.T) {
	eachPrompt(t, 0, func(t *testing.T, e *env, b *promptPane, send func(string) error) {
		b.onEnter = func() { e.run("devops", "status", "busy") }
		if err := send("run the tests"); err != nil {
			t.Fatal(err)
		}
		if b.enters != 0 || len(e.slept) != 0 {
			t.Errorf("%d Enters, slept %v", b.enters, e.slept)
		}
	})
}

// pi reports a turn many seconds after its line: the report of the line before isn't this one's.
func TestPromptReportOfTheLineBefore(t *testing.T) {
	eachPrompt(t, 1, func(t *testing.T, e *env, b *promptPane, send func(string) error) {
		b.onEnter = func() { e.run("devops", "status", "busy") }
		if err := send("run the tests"); err != nil {
			t.Fatal(err)
		}
		if b.enters != 1 || len(b.submitted) != 1 {
			t.Errorf("%d Enters, submitted %q, input %q", b.enters, b.submitted, b.text)
		}
	})
}

func TestPromptDrawnLate(t *testing.T) {
	eachPrompt(t, 1, func(t *testing.T, e *env, b *promptPane, send func(string) error) {
		b.late = 5
		if err := send("run the tests"); err != nil {
			t.Fatal(err)
		}
		if b.enters != 1 || len(b.submitted) != 1 {
			t.Errorf("%d Enters, submitted %q", b.enters, b.submitted)
		}
	})
}

func TestPromptGivesUp(t *testing.T) {
	eachPrompt(t, 1000, func(t *testing.T, e *env, b *promptPane, send func(string) error) {
		err := send("run the tests")
		if err == nil || !strings.Contains(err.Error(), "not sent") || !strings.Contains(err.Error(), "aw attach devops") {
			t.Fatalf("err = %v", err)
		}
		if b.enters != 3 || b.text != "run the tests" {
			t.Errorf("%d Enters, input %q", b.enters, b.text)
		}
		var all time.Duration
		for _, d := range e.slept {
			all += d
		}
		if all > 15*time.Second {
			t.Errorf("took %v", all)
		}
		if n := e.mailFiles(); n != 0 {
			t.Errorf("%d mails", n)
		}
	})
}

// What a person typed is never sent for them, and the sender hears that the line stands there.
func TestPromptBesideAPersonsText(t *testing.T) {
	for name, edit := range map[string]func(string) string{
		"before":           func(l string) string { return "please " + l },
		"after":            func(l string) string { return l + " and hurry" },
		"one letter after": func(l string) string { return l + "x" },
	} {
		t.Run(name, func(t *testing.T) {
			eachPrompt(t, 1, func(t *testing.T, e *env, b *promptPane, send func(string) error) {
				b.onEnter = func() { b.text = edit(b.text) }
				err := send("run the tests")
				if err == nil || !strings.Contains(err.Error(), "other text") {
					t.Errorf("err = %v", err)
				}
				if b.enters != 0 || len(b.submitted) != 0 {
					t.Errorf("%d Enters, submitted %q", b.enters, b.submitted)
				}
			})
		})
	}
}

// Long text isn't shown whole: Claude Code names it, pi scrolls it. aw can't tell that nothing else
// stands there, so it presses no Enter, and says so.
func TestPromptLongText(t *testing.T) {
	long := strings.TrimSpace(strings.Repeat("word ", 400))
	eachPrompt(t, 1, func(t *testing.T, e *env, b *promptPane, send func(string) error) {
		b.draw = func(in string) string {
			switch {
			case in == "":
				return ""
			case b.pi:
				return "────── ↑ 9 more ──────\nword word" // the box's upper rule
			}
			return "[Pasted text #1]"
		}
		if err := send(long); err == nil || !strings.Contains(err.Error(), "not sent") || b.enters != 0 {
			t.Errorf("err = %v, %d Enters", err, b.enters)
		}
		b.text = ""
		if err := send(long); err != nil || b.enters != 0 {
			t.Errorf("taken: err = %v, %d Enters", err, b.enters)
		}
	})
}

// An agent in a turn queues the line: it leaves the input and stands above it.
func TestPromptBusyAgent(t *testing.T) {
	eachPrompt(t, 0, func(t *testing.T, e *env, b *promptPane, send func(string) error) {
		e.run("devops", "status", "busy")
		b.draw = func(in string) string {
			if in == "" && !b.pi {
				return "\x1b[2m\x1b[39mPress up to edit queued messages\x1b[0m"
			}
			return in
		}
		if err := send("edit"); err != nil || b.enters != 0 || len(b.submitted) != 1 {
			t.Errorf("queued: err = %v, %d Enters, submitted %q", err, b.enters, b.submitted)
		}
		b.drop = 1
		if err := send("run the tests"); err != nil || b.enters != 1 || len(b.submitted) != 2 {
			t.Errorf("lost: err = %v, %d Enters, submitted %q", err, b.enters, b.submitted)
		}
	})
}

// aw doesn't know a shell's prompt: nothing is looked at, as before.
func TestPromptShell(t *testing.T) {
	for way, send := range promptWays {
		t.Run(way, func(t *testing.T) {
			e, b := promptEnv(t, "shell", 1)
			if err := send(e, "ls"); err != nil || b.enters != 0 || len(e.slept) != 0 {
				t.Errorf("err = %v, %d Enters, slept %v", err, b.enters, e.slept)
			}
		})
	}
}
