package watch

import (
	"strings"
	"testing"
	"time"

	"agent-watch/internal/agent"
	"agent-watch/internal/config"
	"agent-watch/internal/mail"
	"agent-watch/internal/task"
	"agent-watch/internal/tmux/tmuxtest"
	"agent-watch/internal/usage"
)

// A line's Enter can be lost, just after a harness starts (D141) or ends a turn (D251): the line then
// stands in its input, and the agent isn't woken.

// inputBox is a tmux whose one agent has an input line: typed text goes in, and Enter submits it, but
// for the first drop Enters.
type inputBox struct {
	*tmuxtest.Fake
	name      string
	pi        bool
	text      string
	drop      int
	enters    int      // Enters pressed alone
	submitted []string // what went through
	onSubmit  func()
}

func (b *inputBox) SendText(name, text string) error {
	if name != "aw-"+b.name {
		return b.Fake.SendText(name, text)
	}
	if text == "" {
		b.enters++
	}
	b.text += text
	if b.drop > 0 {
		b.drop--
		return nil
	}
	if b.text != "" {
		b.submitted, b.text = append(b.submitted, b.text), ""
		b.onSubmit()
	}
	return nil
}

func (b *inputBox) Capture(name string, lines int, ansi bool) (string, error) {
	if name != "aw-"+b.name {
		return b.Fake.Capture(name, lines, ansi)
	}
	in := b.text
	if rs := []rune(in); len(rs) > 50 { // the box wraps, also inside a word
		in = string(rs[:50]) + "\n  " + string(rs[50:])
	}
	const rule = "\x1b[38;5;244m────────────\x1b[39m\n"
	if b.pi {
		return "● ok\n" + rule + in + "\x1b[7m \x1b[0m\n" + rule + "~/p (main)\n", nil
	}
	return "❯ an earlier prompt\n● ok\n" + rule + "❯\u00a0" + in + "\n" + rule + "  auto mode on\n", nil
}

type enterFixture struct {
	*fixture
	box *inputBox
}

// enterSetup is an idle builder past its first line, unless first; what is typed next loses drop Enters.
func enterSetup(t *testing.T, runtime string, first bool, drop int) *enterFixture {
	t.Helper()
	fx := &enterFixture{fixture: setup(t, "[team]\nreviewer = 1\norchestrator = 1\n"+warmerOn+
		"[[agent]]\nname = \"builder\"\npersona = \"builder\"\nruntime = \""+runtime+"\"\n")}
	fx.w.ReportTo = []string{"orchestrator"}
	fx.box = &inputBox{Fake: fx.f, name: "builder", pi: runtime == "pi", onSubmit: func() { fx.status("builder", "busy") }}
	fx.w.Tmux = fx.box
	fx.w.WakeLog = fx.m.Home + "/state/typed.jsonl"
	fx.spawn("builder")
	fx.status("builder", "idle")
	if !first {
		fx.tick()
		fx.idle()
		fx.box.submitted = nil
	}
	fx.box.drop = drop
	return fx
}

// idle ends the builder's turn.
func (fx *enterFixture) idle() {
	fx.t.Helper()
	fx.tick()
	fx.clk.Add(time.Second)
	fx.status("builder", "idle")
	fx.tick()
}

func (fx *enterFixture) pass(d time.Duration) Report {
	fx.t.Helper()
	fx.clk.Add(d)
	return fx.tick()
}

func (fx *enterFixture) managerMail() (out []*mail.Message) {
	for _, m := range fx.inbox("orchestrator") {
		if m.From == mail.Watcher {
			out = append(out, m)
		}
	}
	return out
}

// typing makes the watcher type each kind of line it has.
var typing = map[string]struct {
	sign string
	do   func(*testing.T, *enterFixture)
}{
	"kickoff": {"👋", func(t *testing.T, fx *enterFixture) { fx.tick() }},
	"mail": {"📬", func(t *testing.T, fx *enterFixture) {
		fx.mail("reviewer", "builder", "hello")
		fx.tick()
	}},
	"work": {"⏰", func(t *testing.T, fx *enterFixture) {
		fx.setTasks(fx.task("T-1", task.InProgress, "builder", 0))
		fx.pass(4 * time.Minute)
	}},
	"context hand-off": {"🧠", func(t *testing.T, fx *enterFixture) {
		fx.w.ContextHandoff, fx.w.ContextWindow = 80, func(string) int64 { return 100_000 }
		fx.w.Usage = func() ([]usage.Turn, error) {
			return []usage.Turn{{Agent: "builder", Time: fx.clk.Now(), CacheRead: 90_000}}, nil
		}
		fx.pass(time.Second)
	}},
	"failed compaction": {"🧠", func(t *testing.T, fx *enterFixture) {
		fx.clk.Add(time.Second)
		fx.compactFailed("builder", fx.clk.Now())
		fx.tick()
	}},
	"switch": {"🔀", func(t *testing.T, fx *enterFixture) {
		if pending, err := fx.m.RequestHarness("builder", &agent.Override{Runtime: "pi", Model: "vllm/other"}, fx.clk.Now()); err != nil || !pending {
			t.Fatalf("RequestHarness: pending=%v err=%v", pending, err)
		}
		fx.tick()
	}},
	"heartbeat": {"💓", func(t *testing.T, fx *enterFixture) {
		fx.w.IdleAfter = 1000 * time.Hour
		fx.setTasks(fx.task("T-1", task.InProgress, "builder", 0))
		turn := usage.Turn{Agent: "builder", Time: fx.clk.Now(), CacheRead: 80_000, CacheLife: time.Hour}
		fx.w.Usage = func() ([]usage.Turn, error) { return []usage.Turn{turn}, nil }
		fx.pass(56 * time.Minute)
	}},
}

func TestLostEnter(t *testing.T) {
	for kind, x := range typing {
		for _, rt := range []string{"claude-code", "pi"} {
			if kind == "heartbeat" && rt == "pi" {
				continue // pi gets none yet
			}
			t.Run(kind+"/"+rt, func(t *testing.T) {
				fx := enterSetup(t, rt, kind == "kickoff", 1)
				x.do(t, fx)
				line := fx.box.text
				if !strings.HasPrefix(line, x.sign) || len(fx.box.submitted) != 0 {
					t.Fatalf("want a %s line in the input, got %q, submitted %q", x.sign, line, fx.box.submitted)
				}
				// Nothing else is typed after it.
				fx.mail("reviewer", "builder", "more")
				fx.pass(lineWait - 2*time.Second)
				if fx.box.enters != 0 || fx.box.text != line {
					t.Fatalf("before lineWait: %d Enters, input %q", fx.box.enters, fx.box.text)
				}
				fx.pass(2 * time.Second)
				if fx.box.enters != 1 || len(fx.box.submitted) != 1 || fx.box.submitted[0] != line {
					t.Fatalf("%d Enters, submitted %q; want the line once", fx.box.enters, fx.box.submitted)
				}
				fx.idle()
				for range 3 {
					fx.pass(lineWait)
				}
				if fx.box.enters != 1 {
					t.Errorf("%d Enters for a line that went through", fx.box.enters)
				}
				if ms := fx.managerMail(); len(ms) != 0 {
					t.Errorf("the manager was told: %q", ms[0].Subject)
				}
			})
		}
	}
}

func TestLineTakenGetsNoEnter(t *testing.T) {
	for kind, x := range typing {
		t.Run(kind, func(t *testing.T) {
			fx := enterSetup(t, "claude-code", kind == "kickoff", 0)
			x.do(t, fx)
			if len(fx.box.submitted) != 1 {
				t.Fatalf("submitted %q", fx.box.submitted)
			}
			for range 4 {
				fx.pass(lineWait)
			}
			fx.idle()
			for range 4 {
				fx.pass(lineWait)
			}
			if fx.box.enters != 0 {
				t.Errorf("%d Enters", fx.box.enters)
			}
		})
	}
}

// Enter is pressed at most lineEnters times; then the manager is told, once.
func TestLostEnterGivesUp(t *testing.T) {
	fx := enterSetup(t, "claude-code", false, 1000)
	typing["mail"].do(t, fx)
	line := fx.box.text
	for i := 1; i <= lineEnters; i++ {
		fx.pass(lineWait)
		if fx.box.enters != i || len(fx.managerMail()) != 0 {
			t.Fatalf("after %d waits: %d Enters, %d mails", i, fx.box.enters, len(fx.managerMail()))
		}
		if fx.pass(time.Second); fx.box.enters != i {
			t.Fatalf("Enter %d came a second after the one before", i+1)
		}
	}
	n := 0
	for _, k := range fx.wakes() {
		if k.Kind == usage.Enter {
			n++
		}
	}
	if n != lineEnters {
		t.Errorf("%d Enters in the wake log", n)
	}
	r := fx.pass(lineWait)
	m := one(t, "mail to the manager", fx.managerMail())
	if r.Unsent["builder"] == "" || !strings.Contains(m.Subject, "builder") || !strings.Contains(m.Body, line) {
		t.Errorf("report %v, mail %q\n%s", r.Unsent, m.Subject, m.Body)
	}
	fx.w = fx.restarted()
	fx.mail("reviewer", "builder", "more")
	for range 5 {
		fx.pass(time.Minute)
	}
	if fx.box.enters != lineEnters || fx.box.text != line || len(fx.managerMail()) != 1 {
		t.Errorf("later: %d Enters, input %q, %d mails", fx.box.enters, fx.box.text, len(fx.managerMail()))
	}
	// Someone presses Enter: the agent is itself again, and gets the mail that waited.
	fx.box.drop = 0
	if err := fx.box.SendText("aw-builder", ""); err != nil {
		t.Fatal(err)
	}
	fx.idle()
	if n := len(fx.box.submitted); n != 2 || !strings.Contains(fx.box.submitted[1], "more") {
		t.Errorf("submitted %q", fx.box.submitted)
	}
}

// The manager itself stuck: the human is told.
func TestLostEnterOfTheManager(t *testing.T) {
	fx := enterSetup(t, "claude-code", false, 1000)
	fx.w.ReportTo = []string{"builder"}
	typing["mail"].do(t, fx)
	for range lineEnters + 1 {
		fx.pass(lineWait)
	}
	if one(t, "mail to the human", fx.inbox(mail.Human)); fx.box.enters != lineEnters {
		t.Errorf("%d Enters", fx.box.enters)
	}
}

// What a person typed is never sent for them.
func TestNoEnterOnAPersonsText(t *testing.T) {
	for name, x := range map[string]struct {
		edit func(line string) string
		held bool // the watcher's line still stands there: nothing more is typed to it
	}{
		"their own text":     {func(string) string { return "please look at this" }, false},
		"before the line":    {func(l string) string { return "please " + l }, true},
		"after the line":     {func(l string) string { return l + " and hurry" }, true},
		"one letter after":   {func(l string) string { return l + "x" }, true},
		"part of the line":   {func(l string) string { return string([]rune(l)[:30]) }, false},
		"nothing any longer": {func(string) string { return "" }, false},
	} {
		for _, rt := range []string{"claude-code", "pi"} {
			t.Run(name+"/"+rt, func(t *testing.T) {
				fx := enterSetup(t, rt, false, 1)
				typing["mail"].do(t, fx)
				fx.box.text = x.edit(fx.box.text)
				in := fx.box.text
				for range lineEnters + 3 {
					fx.pass(lineWait)
				}
				if fx.box.enters != 0 || fx.box.text != in {
					t.Fatalf("%d Enters, input %q, submitted %q", fx.box.enters, fx.box.text, fx.box.submitted)
				}
				want := 0
				if x.held {
					want = 1
					fx.mail("reviewer", "builder", "more")
					fx.pass(time.Minute)
					if fx.box.text != in {
						t.Errorf("typed into it: %q", fx.box.text)
					}
				}
				if n := len(fx.managerMail()); n != want {
					t.Errorf("%d mails to the manager, want %d", n, want)
				}
			})
		}
	}
}

// While a person is attached and writes on, nobody is told.
func TestPersonAtTheLine(t *testing.T) {
	fx := enterSetup(t, "claude-code", false, 1)
	typing["mail"].do(t, fx)
	fx.box.text += " and"
	fx.f.Sessions["aw-builder"].Attached = true
	for range lineEnters + 3 {
		fx.pass(lineWait)
	}
	if fx.box.enters != 0 || len(fx.managerMail()) != 0 {
		t.Fatalf("%d Enters, %d mails", fx.box.enters, len(fx.managerMail()))
	}
	fx.f.Sessions["aw-builder"].Attached = false
	for range lineEnters + 1 {
		fx.pass(lineWait)
	}
	if fx.box.enters != 0 || len(fx.managerMail()) != 1 {
		t.Errorf("after they left: %d Enters, %d mails", fx.box.enters, len(fx.managerMail()))
	}
}

// The turn before can end between the start of a pass and its typing: that report isn't the line's.
func TestLostEnterAsATurnEnds(t *testing.T) {
	fx := enterSetup(t, "claude-code", false, 1)
	fx.status("builder", "busy")
	fx.mail("reviewer", "builder", "hello")
	fx.w.ContextHandoff = 80
	fx.w.ContextWindow = func(string) int64 { // asked during the pass
		if fx.m.HookStatus("builder") == "busy" {
			fx.status("builder", "idle")
		}
		return 100_000
	}
	fx.tick()
	if fx.box.text == "" {
		t.Fatal("nothing typed as the turn ended")
	}
	fx.pass(time.Second)
	fx.pass(lineWait)
	if fx.box.enters != 1 || len(fx.box.submitted) != 1 {
		t.Errorf("%d Enters, submitted %q", fx.box.enters, fx.box.submitted)
	}
}

// With nudge = "always" a line is typed into a busy agent. The end of that turn doesn't say that the
// line was taken; what stands in the input does.
func TestLostEnterWhileBusy(t *testing.T) {
	fx := enterSetup(t, "claude-code", false, 1)
	fx.w.Nudge = "always"
	fx.status("builder", "busy")
	fx.mail("reviewer", "builder", "hello")
	for range 3 {
		fx.pass(lineWait)
	}
	if fx.box.text == "" || fx.box.enters != 0 {
		t.Fatalf("while busy: %d Enters, input %q", fx.box.enters, fx.box.text)
	}
	fx.status("builder", "idle")
	fx.pass(lineWait)
	if fx.box.enters != 1 || len(fx.box.submitted) != 1 {
		t.Errorf("%d Enters, submitted %q", fx.box.enters, fx.box.submitted)
	}
}

// Both reports of a turn can come between two passes.
func TestWholeTurnBetweenPasses(t *testing.T) {
	fx := enterSetup(t, "claude-code", false, 0)
	typing["mail"].do(t, fx)
	time.Sleep(20 * time.Millisecond) // file times tick in milliseconds
	fx.status("builder", "idle")
	fx.box.text = fx.box.submitted[0] // someone typed the very same line; it isn't the watcher's
	for range 3 {
		fx.pass(lineWait)
	}
	if fx.box.enters != 0 {
		t.Errorf("%d Enters", fx.box.enters)
	}
}

func (fx *enterFixture) restarted() *Watcher {
	w := fx.newWatcher()
	w.Tmux, w.ReportTo, w.WakeLog = fx.w.Tmux, fx.w.ReportTo, fx.w.WakeLog
	return w
}

// A slow harness draws the line late: it isn't given up before lineWait. After that a line that isn't
// there is done with, and the same text later isn't the watcher's.
func TestLineNotInTheInput(t *testing.T) {
	for _, x := range []struct {
		name  string
		gone  time.Duration
		enter int
	}{{"drawn late", lineWait - time.Second, 1}, {"gone", lineWait, 0}} {
		t.Run(x.name, func(t *testing.T) {
			fx := enterSetup(t, "claude-code", false, 1)
			typing["mail"].do(t, fx)
			line := fx.box.text
			fx.box.text = ""
			fx.pass(x.gone)
			fx.box.text = line
			fx.pass(lineWait)
			if fx.box.enters != x.enter {
				t.Errorf("%d Enters, want %d", fx.box.enters, x.enter)
			}
		})
	}
}

// The mail about a stuck line wakes an idle manager, though its kind doesn't by default: the stuck
// agent hears of nothing until someone acts.
func TestStuckLineWakesTheManager(t *testing.T) {
	fx := enterSetup(t, "claude-code", false, 1000)
	fx.w.NudgeSkip = config.DefaultNudgeSkip
	fx.spawn("orchestrator")
	fx.ready("orchestrator")
	typing["mail"].do(t, fx)
	for range lineEnters + 6 {
		fx.pass(lineWait)
	}
	line := one(t, "lines to the manager", fx.sent("orchestrator"))
	if m := one(t, "mail to the manager", fx.managerMail()); !strings.HasPrefix(line, "📬") || !strings.Contains(line, m.ID) {
		t.Errorf("typed %q for mail %s", line, m.ID)
	}
}

// Nothing is typed after a line that may not be drawn yet: with both in the input, neither is alone.
func TestNothingTypedBeforeTheLineIsDrawn(t *testing.T) {
	fx := enterSetup(t, "claude-code", false, 1)
	typing["mail"].do(t, fx)
	line := fx.box.text
	fx.box.text = "" // not drawn
	fx.mail("reviewer", "builder", "more")
	fx.pass(lineWait - time.Second)
	if fx.box.text != "" || len(fx.box.submitted) != 0 {
		t.Fatalf("typed: input %q, submitted %q", fx.box.text, fx.box.submitted)
	}
	fx.box.text = line
	fx.pass(time.Second)
	if fx.box.enters != 1 || len(fx.box.submitted) != 1 || fx.box.submitted[0] != line {
		t.Errorf("%d Enters, submitted %q", fx.box.enters, fx.box.submitted)
	}
}

// pi can report a line many seconds late. That report, coming after the next line was typed, doesn't
// say that this one was taken (T-57, D259).
func TestLateReportOfTheLineBefore(t *testing.T) {
	for _, rt := range []string{"claude-code", "pi"} {
		t.Run(rt, func(t *testing.T) {
			fx := enterSetup(t, rt, false, 0)
			fx.box.onSubmit = func() {} // no report yet
			time.Sleep(20 * time.Millisecond)
			typing["mail"].do(t, fx)
			if len(fx.box.submitted) != 1 {
				t.Fatalf("submitted %q", fx.box.submitted)
			}
			fx.pass(lineWait)
			fx.box.drop = 1
			fx.mail("reviewer", "builder", "more")
			fx.pass(time.Second)
			line := fx.box.text
			if line == "" {
				t.Fatal("no second line typed")
			}
			fx.pass(time.Second)         // a look before any report
			fx.status("builder", "busy") // the first line's
			fx.pass(time.Second)
			fx.status("builder", "idle")
			fx.pass(lineWait)
			if fx.box.enters != 1 || len(fx.box.submitted) != 2 || fx.box.submitted[1] != line {
				t.Errorf("%d Enters, submitted %q, input %q", fx.box.enters, fx.box.submitted, fx.box.text)
			}
		})
	}
}
