package ui

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"agent-watch/internal/task"
	"agent-watch/internal/usage"
)

var update = flag.Bool("update", false, "rewrite golden files")

func TestMain(m *testing.M) {
	lipgloss.SetColorProfile(termenv.Ascii) // goldens have no colour (D20)
	os.Exit(m.Run())
}

var t0 = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

// fake records every call (rules 20 and 25).
type fake struct {
	snap    Snapshot
	loadErr error
	actErr  error
	// reasonErr is BlockReason's error.
	reasonErr error
	screens   map[string]string
	capErr    map[string]error
	texts     map[string]string
	calls     []string
	// Turns waits for turnsGate when it is set (a slow transcript parse); turnsCalls counts the calls.
	turnsGate  chan struct{}
	turnsCalls atomic.Int32
	turnsErr   error
	// loopsGate and loopsCalls are the same for AwaitLoops.
	loopsGate  chan struct{}
	loopsCalls atomic.Int32
	// switchTo is the snapshot Load returns after a successful Switch (D134).
	switchTo *Snapshot
}

func fixture() *fake {
	return &fake{
		snap: Snapshot{
			Project: "acme", WatcherUp: true,
			Agents: []AgentRow{
				{Name: "builder-1", Persona: "builder", State: "running", Status: "busy", Task: "T-1", Model: "sonnet-5-5", Runtime: "claude-code", Activity: t0.Add(-2 * time.Second)},
				{Name: "builder-2", Persona: "builder", State: "exited", ExitStatus: 1, Model: "sonnet-5-5", Runtime: "claude-code (fallback)", Unread: 1, Activity: t0.Add(-5 * time.Minute)},
				{Name: "reviewer", Persona: "reviewer", State: "running", Status: "idle", Model: "opus-5-5", Runtime: "pi", Activity: t0.Add(-4 * time.Minute)},
			},
			Tasks: []*task.Task{
				{ID: "T-1", Title: "Login form", State: task.InProgress, Owner: "builder-1", Reviewer: "reviewer", Branch: "aw/builder-1/T-1", Created: t0.Add(-time.Hour)},
				{ID: "T-2", Title: "Signup", State: task.InReview, Owner: "builder-2", Reviewer: "reviewer", Branch: "aw/builder-2/T-2", Created: t0.Add(-30 * time.Minute)},
			},
			Mail: []MailRow{
				{Box: "reviewer", ID: "m1", From: "builder-2", To: []string{"reviewer"}, Subject: "Review T-2", Kind: "review-request", Task: "T-2", Date: t0.Add(-10 * time.Minute), Seen: true},
				{Box: "human", ID: "m2", From: "reviewer", To: []string{"human"}, Subject: "Question about T-1", Kind: "question", Task: "T-1", Date: t0.Add(-time.Minute)},
			},
		},
		screens: map[string]string{}, capErr: map[string]error{}, texts: map[string]string{},
	}
}

func (f *fake) Load() (Snapshot, error) {
	f.calls = append(f.calls, "load")
	s := f.snap
	s.Turns = nil
	return s, f.loadErr
}

// Turns is what Load used to carry; like the real backend, Load itself returns none.
func (f *fake) Turns() ([]usage.Turn, error) {
	turns, err, gate := slices.Clone(f.snap.Turns), f.turnsErr, f.turnsGate
	slices.SortStableFunc(turns, func(a, b usage.Turn) int { return a.Time.Compare(b.Time) })
	f.turnsCalls.Add(1) // after the reads: a test that saw the call may change them
	if gate != nil {
		<-gate
	}
	return turns, err
}

// AwaitLoops ends when loopsGate closes; a snapshot with LoopsBusy needs one.
func (f *fake) AwaitLoops() {
	gate := f.loopsGate
	f.loopsCalls.Add(1)
	if gate != nil {
		<-gate
	}
}
func (f *fake) Switch(home string) error {
	f.calls = append(f.calls, "switch "+home)
	if f.actErr == nil && f.switchTo != nil {
		f.snap = *f.switchTo
	}
	return f.actErr
}
func (f *fake) SaveHarness(a string) (string, error) {
	f.calls = append(f.calls, "save-harness "+a)
	return "saved " + a + "'s harness to aw.toml", f.actErr
}

func (f *fake) SetHarness(a, h string, handoff bool) (string, error) {
	if handoff {
		f.calls = append(f.calls, "harness-handoff "+a+" "+h)
		return a + " will be asked for a hand-off, then moved to " + h, f.actErr
	}
	f.calls = append(f.calls, "harness "+a+" "+h)
	return a + " restarted on " + h, f.actErr
}
func (f *fake) Capture(a string, n int) (string, error) {
	f.calls = append(f.calls, "capture "+a)
	if err := f.capErr[a]; err != nil {
		return "", err
	}
	return f.screens[a], nil
}
func (f *fake) Prompt(a, text string) error {
	f.calls = append(f.calls, "prompt "+a+" "+text)
	return f.actErr
}
func (f *fake) Kill(a string) error    { f.calls = append(f.calls, "kill "+a); return f.actErr }
func (f *fake) Restart(a string) error { f.calls = append(f.calls, "restart "+a); return f.actErr }
func (f *fake) Start(a string) error   { f.calls = append(f.calls, "start "+a); return f.actErr }
func (f *fake) Attach(a string) (*exec.Cmd, error) {
	f.calls = append(f.calls, "attach "+a)
	if f.actErr != nil {
		return nil, f.actErr
	}
	return exec.Command("true"), nil
}
func (f *fake) Terminal() (*exec.Cmd, error) {
	f.calls = append(f.calls, "terminal")
	if f.actErr != nil {
		return nil, f.actErr
	}
	return exec.Command("true"), nil
}
func (f *fake) Loop(ns, name string, args ...string) (string, error) {
	k := strings.TrimSpace("loop " + ns + " " + name + " " + strings.Join(args, " "))
	f.calls = append(f.calls, k)
	return f.texts[k], f.actErr
}

func (f *fake) Describe(kind, id string) (string, error) {
	k := "describe " + kind + " " + id
	f.calls = append(f.calls, k)
	return f.texts[k], nil
}
func (f *fake) Open(box, id string) (string, error) {
	k := "open " + box + " " + id
	f.calls = append(f.calls, k)
	return f.texts[k], nil
}

func (f *fake) Send(m Outgoing) error {
	f.calls = append(f.calls, fmt.Sprintf("send to=%s subject=%s kind=%s task=%s body=%q",
		strings.Join(m.To, ","), m.Subject, m.Kind, m.Task, m.Body))
	return f.actErr
}
func (f *fake) Reply(box, id, kind, body string) error {
	f.calls = append(f.calls, fmt.Sprintf("reply %s %s kind=%s body=%q", box, id, kind, body))
	return f.actErr
}
func (f *fake) Assign(id, owner, reviewer string) error {
	f.calls = append(f.calls, "assign "+id+" "+owner+" "+reviewer)
	return f.actErr
}
func (f *fake) Block(id, note string) error {
	f.calls = append(f.calls, fmt.Sprintf("block %s %q", id, note))
	return f.actErr
}
func (f *fake) FromBlocked(x BlockedAction) (string, error) {
	f.calls = append(f.calls, strings.TrimRight(fmt.Sprintf("from-blocked %s %s events=%d %s %s %s", x.Do, x.ID, x.Events, x.Text, x.Owner, x.Reviewer), " "))
	if f.actErr != nil {
		return "", f.actErr
	}
	return x.ID + " done: " + x.Do, nil
}
func (f *fake) BlockReason(id string) (string, error) {
	f.calls = append(f.calls, "reason "+id)
	return f.texts["reason "+id], f.reasonErr
}
func (f *fake) Diff(id string) (string, error) {
	k := "diff " + id
	f.calls = append(f.calls, k)
	return f.texts[k], nil
}

func (f *fake) SetSeen(box, id string, seen bool) error {
	f.calls = append(f.calls, fmt.Sprintf("seen %s/%s %v", box, id, seen))
	return f.actErr
}
func (f *fake) SetFlagged(box, id string, on bool) error {
	f.calls = append(f.calls, fmt.Sprintf("flag %s/%s %v", box, id, on))
	return f.actErr
}
func (f *fake) Delete(box, id string) error {
	f.calls = append(f.calls, "delete "+box+"/"+id)
	return f.actErr
}
func (f *fake) OlderMail(box string) error {
	f.calls = append(f.calls, "older-mail "+box)
	return f.actErr
}
func (f *fake) Thread(box, id string) (string, error) {
	k := "thread " + box + "/" + id
	f.calls = append(f.calls, k)
	return f.texts[k], nil
}

func (f *fake) PlanTask(name, id string) error {
	f.calls = append(f.calls, "plantask "+name+" "+id)
	return f.actErr
}
func (f *fake) PlanFile(path string) (string, error) {
	f.calls = append(f.calls, "planfile "+path)
	return "# " + path + "\nthe whole plan", nil
}

func (f *fake) Edit(kind, name string) (*exec.Cmd, error) {
	f.calls = append(f.calls, "edit "+kind+" "+name)
	if f.actErr != nil {
		return nil, f.actErr
	}
	return exec.Command("true"), nil
}

func (f *fake) count(prefix string) int {
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

type harness struct {
	t    *testing.T
	a    *App
	f    *fake
	now  time.Time
	w, h int
	quit bool
}

func newH(t *testing.T, w, h int) *harness {
	return newWith(t, fixture(), w, h)
}

func newWith(t *testing.T, f *fake, w, h int) *harness {
	hs := &harness{t: t, f: f, now: t0, w: w, h: h}
	hs.a = New(f, Options{Now: func() time.Time { return hs.now }, Version: "v0.2.0"})
	hs.send(tea.WindowSizeMsg{Width: w, Height: h})
	hs.run(hs.a.Init())
	hs.send(tickMsg{})
	return hs
}

// send delivers msg and runs the resulting commands synchronously.
func (h *harness) send(msg tea.Msg) {
	h.t.Helper()
	_, cmd := h.a.Update(msg)
	h.run(cmd)
}

func (h *harness) run(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch m := cmd().(type) {
	case nil:
	case tea.QuitMsg:
		h.quit = true
	case tea.BatchMsg:
		for _, c := range m {
			h.run(c)
		}
	default:
		h.send(m)
	}
}

func (h *harness) keys(s string) {
	h.t.Helper()
	for _, r := range s {
		h.send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
}

func (h *harness) key(k tea.KeyType) { h.t.Helper(); h.send(tea.KeyMsg{Type: k}) }

// cmd types ":"+line and enter.
func (h *harness) cmd(line string) { h.t.Helper(); h.keys(":" + line); h.key(tea.KeyEnter) }

func (h *harness) view() string { return h.a.View() }

func (h *harness) has(want ...string) {
	h.t.Helper()
	v := h.view()
	for _, w := range want {
		if !strings.Contains(v, w) {
			h.t.Fatalf("view missing %q:\n%s", w, v)
		}
	}
}

func (h *harness) lacks(bad ...string) {
	h.t.Helper()
	v := h.view()
	for _, b := range bad {
		if strings.Contains(v, b) {
			h.t.Fatalf("view should not contain %q:\n%s", b, v)
		}
	}
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	p := filepath.Join("testdata", name+".golden")
	if *update {
		os.MkdirAll("testdata", 0o755)
		if err := os.WriteFile(p, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("%v (run with -update to create)", err)
	}
	if got != string(want) {
		t.Fatalf("%s differs from golden\n--- got:\n%s\n--- want:\n%s", name, got, want)
	}
}

// V1
func TestFrameGolden(t *testing.T) {
	h := newH(t, 100, 20)
	h.has("acme", "3 (1 busy)", "2 (1 in review)", "watcher: ok", "Agents(all)[3]", "<agents>",
		"<ctrl-d>", "Kill", "<s>", "Attach", "exited(1)", "sonnet-5-5", "T-1")
	golden(t, "agents", h.view())
	newH(t, 160, 20).has("RUNTIME", "claude-code (fallback)") // D2: the effective runtime; too wide for 100 columns (D223)

	h.f.snap.WatcherUp = false
	h.send(tickMsg{})
	h.has("watcher: down")
}

// V2
func TestRowStyles(t *testing.T) {
	cases := []struct {
		r     AgentRow
		style string
		bold  bool
	}{
		{AgentRow{State: "running", Status: "busy"}, "busy", false},
		{AgentRow{State: "running", Status: "idle"}, "idle", false},
		{AgentRow{State: "running"}, "idle", false},
		{AgentRow{State: "running", Status: "waiting", Unread: 2}, "waiting", true},
		{AgentRow{State: "running", Status: "error"}, "error", false},
		{AgentRow{State: "exited", Status: "busy"}, "error", false},
		{AgentRow{State: "stopped", Status: "idle"}, "stopped", false},
		{AgentRow{State: "orphan"}, "error", false},
	}
	for _, c := range cases {
		if s, b := agentStyle(c.r); s != c.style || b != c.bold {
			t.Errorf("%+v: got %s/%v, want %s/%v", c.r, s, b, c.style, c.bold)
		}
	}
	for state, want := range map[string]string{
		task.ChangesRequested: "error", task.QAFailed: "error", task.Blocked: "error",
		task.InReview: "waiting", task.InQA: "waiting",
		task.Accepted: "stopped", task.Closed: "stopped", task.Rejected: "stopped",
		task.InProgress: "busy", task.New: "idle", task.Assigned: "idle",
	} {
		if got := taskStyle(state); got != want {
			t.Errorf("task %s: %s, want %s", state, got, want)
		}
	}
	if mailBold(MailRow{Seen: false}) != true || mailBold(MailRow{Seen: true}) != false {
		t.Error("unread mail should be bold, read mail not")
	}
}

// V3 + D25
func TestNavigation(t *testing.T) {
	h := newH(t, 100, 20)
	steps := []struct {
		key  any
		want string
	}{
		{"j", "builder-2"}, {"G", "reviewer"}, {"j", "reviewer"}, {"g", "builder-1"},
		{"k", "builder-1"}, {tea.KeyDown, "builder-2"}, {tea.KeyUp, "builder-1"}, {tea.KeyDown, "builder-2"},
	}
	for _, s := range steps {
		if k, ok := s.key.(string); ok {
			h.keys(k)
		} else {
			h.key(s.key.(tea.KeyType))
		}
		if got := h.a.selected(); got != s.want {
			t.Fatalf("after %v: selected %q, want %q", s.key, got, s.want)
		}
	}
	// D25: a row inserted above the cursor doesn't move the selection.
	h.f.snap.Agents = append([]AgentRow{{Name: "architect", Persona: "architect", State: "running"}}, h.f.snap.Agents...)
	h.send(tickMsg{})
	if got := h.a.selected(); got != "builder-2" {
		t.Fatalf("after insert: selected %q", got)
	}
	// The selected row disappears: the cursor clamps to a real row.
	h.f.snap.Agents = []AgentRow{h.f.snap.Agents[0], h.f.snap.Agents[1], h.f.snap.Agents[3]}
	h.send(tickMsg{})
	if got := h.a.selected(); got == "" || got == "builder-2" {
		t.Fatalf("after removal: selected %q", got)
	}
}

// V4
func TestFilter(t *testing.T) {
	h := newOpts(t, fixture(), 100, 20, Options{TaskList: "off"}) // it names agents too
	h.keys("/build")
	h.key(tea.KeyEnter)
	h.has("Agents(/build)[2]")
	h.lacks("reviewer")
	h.keys("/BUILDER-2")
	h.key(tea.KeyEnter)
	h.has("Agents(/BUILDER-2)[1]")
	if h.a.selected() != "builder-2" {
		t.Fatalf("selected %q", h.a.selected())
	}
	h.keys("/!build")
	h.key(tea.KeyEnter)
	h.has("Agents(/!build)[1]", "reviewer")
	h.lacks("builder-1")

	h.keys("/[")
	h.key(tea.KeyEnter)
	h.has(`invalid filter "["`, "Agents(/!build)[1]") // rule 25: nothing changed

	h.key(tea.KeyEsc)
	h.has("Agents(all)[3]")
	h.key(tea.KeyEsc)
	h.has("Agents(all)[3]", "<agents>")
	if h.quit {
		t.Fatal("esc at the root quit")
	}
}

// V5 + D27
func TestCommands(t *testing.T) {
	h := newH(t, 100, 20)
	for _, c := range []struct{ line, want string }{
		{"tasks", "Tasks(all)[2]"}, {"t", "Tasks(all)[2]"},
		{"mail", "Mail(all)[2]"}, {"m reviewer", "Mail(reviewer)[1]"},
		{"inbox", "Mail(human)[1]"}, {"i", "Mail(human)[1]"},
		{"agents build", "Agents(/build)[2]"}, {"ag", "Agents(all)[3]"},
	} {
		h.cmd(c.line)
		h.has(c.want)
	}
	h.cmd("t")
	h.has("<tasks>", "Login form")
	h.lacks("<agents>")

	h.cmd("nope")
	h.has(`unknown command "nope"`, "Tasks(all)[2]")
	h.keys(":ag")
	h.has(":ag")
	h.key(tea.KeyEsc)
	h.has("Tasks(all)[2]")
	h.lacks(":ag")
	if h.quit {
		t.Fatal("quit early")
	}
	h.cmd("q")
	if !h.quit {
		t.Fatal(":q didn't quit")
	}
}

// V6 + V7
func TestStackAndPane(t *testing.T) {
	h := newH(t, 100, 20)
	h.f.screens["builder-2"] = "$ make test\nok  agent-watch 1.2s"
	h.keys("j")
	h.key(tea.KeyEnter)
	h.has("<agents> > <builder-2>", "Pane(builder-2)", "ok  agent-watch 1.2s", "following")

	h.f.screens["builder-2"] = "$ make test\nFAIL agent-watch"
	h.send(tickMsg{})
	h.has("FAIL agent-watch")

	h.keys("f")
	h.has("paused")
	n := h.f.count("capture builder-2")
	h.send(tickMsg{})
	h.send(tickMsg{})
	if got := h.f.count("capture builder-2"); got != n {
		t.Fatalf("paused pane captured %d more times", got-n)
	}
	h.keys("f") // resuming fetches at once, then on every refresh
	h.send(tickMsg{})
	if got := h.f.count("capture builder-2"); got != n+2 {
		t.Fatalf("following pane: %d captures, want %d", got, n+2)
	}

	h.key(tea.KeyEsc)
	h.has("<agents>", "Agents(all)[3]")
	h.lacks("<builder-2>")
	if h.a.selected() != "builder-2" {
		t.Fatalf("cursor lost after esc: %q", h.a.selected())
	}

	// A pane that can't be captured shows the error.
	h.f.capErr["reviewer"] = errors.New("agent reviewer is not running")
	h.keys("G")
	h.key(tea.KeyEnter)
	h.has("Pane(reviewer)", "agent reviewer is not running")

	// A command from a pushed view resets the stack.
	h.cmd("tasks")
	h.has("<tasks>")
	h.lacks("<agents>", "<reviewer>")
	h.key(tea.KeyEsc)
	h.has("Tasks(all)[2]")
}

// V8
func TestDescribe(t *testing.T) {
	h := newH(t, 100, 20)
	h.f.texts["describe agent builder-1"] = "Persona: builder\nCapabilities: none"
	h.keys("d")
	h.has("Persona: builder", "<agents> > <describe>")
	h.key(tea.KeyEsc)

	// Long text scrolls with j/k/g/G.
	var long []string
	for i := 0; i < 40; i++ {
		long = append(long, fmt.Sprintf("line-%02d", i))
	}
	h.f.texts["describe agent builder-1"] = strings.Join(long, "\n")
	h.keys("d")
	h.has("line-00")
	h.lacks("line-39")
	h.keys("jj")
	h.lacks("line-01")
	h.has("line-02")
	h.keys("G")
	h.has("line-39")
	h.keys("k")
	h.lacks("line-39")
	h.keys("g")
	h.has("line-00")
	h.key(tea.KeyEsc)

	h.cmd("t")
	h.keys("d")
	if h.f.count("describe task T-1") != 1 {
		t.Fatalf("calls %v", h.f.calls)
	}
	h.cmd("m")
	h.keys("d")
	if h.f.count("describe mail human/m2") != 1 {
		t.Fatalf("calls %v", h.f.calls)
	}
}

// V9
func TestMailView(t *testing.T) {
	h := newH(t, 100, 20)
	h.f.texts["open human m2"] = "From: reviewer\n\nIs the login form email-only?"
	h.cmd("m")
	h.has("MAILBOX", "FROM", "SUBJECT", "KIND", "TASK", "FLAGS", "AGE", "Question about T-1", "review-request")
	if h.a.selected() != "human/m2" {
		t.Fatalf("newest mail should be first, selected %q", h.a.selected())
	}
	loads := h.f.count("load")
	h.key(tea.KeyEnter)
	h.has("email-only?", "<mail> > <message>")
	if h.f.count("load") != loads+1 {
		t.Fatal("opening a message should reload, so the unread count updates (D26)")
	}
	if h.f.count("open human m2") != 1 {
		t.Fatalf("calls %v", h.f.calls)
	}
}

// V10
func TestTasksView(t *testing.T) {
	h := newH(t, 100, 20)
	h.f.snap.Tasks = append(h.f.snap.Tasks, &task.Task{ID: "T-3", Title: "Unowned", State: task.New, Created: t0})
	h.send(tickMsg{})
	h.cmd("t")
	h.has("ID", "TITLE", "STATE", "OWNER", "REVIEWER", "BRANCH", "AGE", "aw/builder-1/T-1", "in-review")
	h.keys("o")
	h.has("<tasks> > <builder-1>", "Pane(builder-1)")
	h.key(tea.KeyEsc)
	h.keys("G")
	h.keys("o")
	h.has("T-3 has no owner", "Tasks(all)[3]")
	h.lacks("Pane(")

	h.key(tea.KeyEnter)
	if h.f.count("describe task T-3") != 1 {
		t.Fatalf("enter on a task should describe it: %v", h.f.calls)
	}

	h.cmd("ag")
	h.keys("t")
	h.has("Tasks(builder-1)[1]", "<agents> > <tasks>", "Login form")
	h.lacks("Signup")
}

// V11
func TestPrompt(t *testing.T) {
	h := newH(t, 100, 20)
	h.keys("p")
	h.has("prompt builder-1>")
	h.keys("make test")
	h.key(tea.KeyEnter)
	if h.f.count("prompt builder-1 make test") != 1 {
		t.Fatalf("calls %v", h.f.calls)
	}
	h.has("sent to builder-1")
	h.lacks("prompt builder-1>")

	h.keys("p")
	h.keys("oops")
	h.key(tea.KeyEsc)
	h.keys("p")
	h.key(tea.KeyEnter)
	if n := h.f.count("prompt "); n != 1 {
		t.Fatalf("cancelled or empty prompts were sent: %v", h.f.calls)
	}

	h.f.actErr = errors.New("agent builder-1 is not running")
	h.keys("px")
	h.key(tea.KeyEnter)
	h.has("agent builder-1 is not running")
}

// The line is looked at until the agent took it: the UI says so, and goes on meanwhile (D256).
func TestPromptWaits(t *testing.T) {
	h := newH(t, 100, 20)
	h.keys("p")
	h.keys("make test")
	_, cmd := h.a.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if n := h.f.count("prompt "); n != 0 || cmd == nil {
		t.Fatalf("%d prompts sent on the UI's own goroutine, cmd %v", n, cmd != nil)
	}
	h.has("sending to builder-1…")
	h.keys("?")
	h.keys("?")
	h.a.Update(actionMsg{done: "sent to builder-1", err: errors.New("not sent to builder-1: it stays")})
	h.has("not sent to builder-1: it stays")
	h.lacks("sending to builder-1…")
}

// V12 + D23
func TestKillAndRestartAskFirst(t *testing.T) {
	h := newH(t, 100, 20)
	for _, c := range []struct {
		key      tea.KeyMsg
		question string
		call     string
		done     string
	}{
		{tea.KeyMsg{Type: tea.KeyCtrlD}, "Kill builder-1?", "kill builder-1", "killed builder-1"},
		{tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("r")}, "Restart builder-1?", "restart builder-1", "restarted builder-1"},
		{tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("s")}, "Start builder-1?", "start builder-1", "started builder-1"}, // D148
	} {
		for _, cancel := range []tea.KeyMsg{
			{Type: tea.KeyRunes, Runes: []rune("n")}, {Type: tea.KeyEsc}, {Type: tea.KeyEnter},
		} {
			h.send(c.key)
			h.has(c.question)
			h.send(cancel)
			h.lacks(c.question)
			if n := h.f.count(c.call); n != 0 {
				t.Fatalf("%s after cancelling with %v", c.call, cancel)
			}
		}
		loads := h.f.count("load")
		h.send(c.key)
		h.keys("y")
		if n := h.f.count(c.call); n != 1 {
			t.Fatalf("%s: %d calls", c.call, n)
		}
		h.has(c.done)
		if h.f.count("load") <= loads {
			t.Fatal("no reload after the action")
		}
	}
}

// V13
func TestAttach(t *testing.T) {
	h := newH(t, 100, 20)
	_, cmd := h.a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if cmd == nil || h.f.count("attach builder-1") != 1 {
		t.Fatalf("attach: cmd=%v calls=%v", cmd != nil, h.f.calls)
	}
	loads := h.f.count("load")
	h.send(attachedMsg{})
	if h.f.count("load") != loads+1 {
		t.Fatal("no reload after attach")
	}

	h.f.actErr = errors.New("agent builder-1 is not running")
	_, cmd = h.a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if cmd != nil {
		t.Fatal("attach to a stopped agent should exec nothing")
	}
	h.has("agent builder-1 is not running")
}

// D123: s in an agent's pane view attaches to that agent, as it does on the Agents row;
// esc still goes back from the pane.
func TestAttachFromPane(t *testing.T) {
	h := newH(t, 100, 20)
	h.keys("j") // the second row: the pane's agent, not the first row, is the one attached
	h.key(tea.KeyEnter)
	v, ok := h.a.top().(*textView)
	if !ok || v.pane == "" {
		t.Fatalf("enter didn't open a pane: %T", h.a.top())
	}
	_, cmd := h.a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if cmd == nil || h.f.count("attach "+v.pane) != 1 {
		t.Fatalf("s in %s's pane: cmd=%v calls=%v", v.pane, cmd != nil, h.f.calls)
	}
	h.send(attachedMsg{})
	if h.a.top() != v {
		t.Fatal("after detaching, the TUI should be back on the pane")
	}
	h.has("Attach")
	h.key(tea.KeyEsc)
	if _, ok := h.a.top().(*tableView); !ok {
		t.Fatalf("esc from the pane: top is %T", h.a.top())
	}

	// A describe view has no agent to attach to.
	h.keys("d")
	before := len(h.f.calls)
	h.keys("s")
	for _, c := range h.f.calls[before:] {
		if strings.HasPrefix(c, "attach") {
			t.Fatalf("s in a describe view attached: %v", h.f.calls[before:])
		}
	}
}

// V14
func TestRefreshErrorsAndFlashFade(t *testing.T) {
	h := newH(t, 100, 20)
	h.f.loadErr = errors.New("disk on fire")
	h.f.snap = Snapshot{}
	h.send(tickMsg{})
	h.has("disk on fire", "builder-1", "Agents(all)[3]")
	h.now = h.now.Add(4 * time.Second)
	h.has("disk on fire")
	h.now = h.now.Add(2 * time.Second)
	h.lacks("disk on fire")
}

// V15
func TestSizes(t *testing.T) {
	long := strings.Repeat("x", 300)
	for _, sz := range [][2]int{{60, 12}, {100, 20}, {40, 8}, {200, 50}} {
		f := fixture()
		f.screens["builder-1"] = long + "\n" + strings.Repeat("line\n", 100)
		f.texts["describe agent builder-1"] = long
		f.snap.Tasks[0].Title = long
		h := newWith(t, f, sz[0], sz[1])
		check := func(what string) {
			t.Helper()
			lines := strings.Split(h.view(), "\n")
			if len(lines) != sz[1] {
				t.Fatalf("%v %s: %d lines", sz, what, len(lines))
			}
			for i, l := range lines {
				if w := ansi.StringWidth(l); w > sz[0] {
					t.Fatalf("%v %s: line %d is %d wide: %q", sz, what, i, w, l)
				}
			}
		}
		check("agents")
		h.keys("p")
		check("prompt input")
		h.key(tea.KeyEsc)
		h.key(tea.KeyCtrlD)
		check("confirm")
		h.key(tea.KeyEsc)
		h.keys("?")
		check("help")
		h.key(tea.KeyEsc)
		h.keys("d")
		check("describe")
		h.key(tea.KeyEsc)
		h.key(tea.KeyEnter)
		check("pane")
		h.key(tea.KeyEsc)
		h.cmd("t")
		check("tasks")
		h.cmd("m")
		check("mail")
		h.cmd("nope")
		check("flash")
	}

	// The cursor row stays visible when the table scrolls.
	f := fixture()
	f.snap.Agents = nil
	for i := 0; i < 30; i++ {
		f.snap.Agents = append(f.snap.Agents, AgentRow{Name: fmt.Sprintf("agent-%02d", i), State: "running"})
	}
	h := newWith(t, f, 80, 12)
	h.keys(strings.Repeat("j", 25))
	h.has("agent-25")
	h.lacks("agent-00")
	h.keys("g")
	h.has("agent-00")
}

// Coloured pane output (captured with ANSI codes) is cut without letting the colour leak
// into the frame: a truncated coloured line ends with a reset.
func TestPaneColoursAreClosed(t *testing.T) {
	f := fixture()
	f.screens["builder-1"] = "\x1b[31m" + strings.Repeat("r", 200)
	h := newWith(t, f, 60, 12)
	h.key(tea.KeyEnter)
	for _, l := range strings.Split(h.view(), "\n") {
		if strings.Contains(l, "\x1b[31m") {
			if ansi.StringWidth(l) > 60 || !strings.Contains(l, "\x1b[0m") {
				t.Fatalf("coloured line not closed or too wide: %q", l)
			}
			return
		}
	}
	t.Fatal("coloured line not shown")
}

// V16
func TestHelp(t *testing.T) {
	h := newH(t, 100, 30)
	h.keys("?")
	h.has("Help(agents)", "<ctrl-d>", "Kill", "<:>", "Command", "</>", "Filter", "<esc>", "Back")
	h.keys("?") // help doesn't stack on help
	h.key(tea.KeyEsc)
	h.has("Agents(all)[3]")
	h.lacks("Help(agents)")
}

// V2 (cycle 13): an alert shows in the STATUS column.
func TestAgentAlertShown(t *testing.T) {
	f := fixture()
	f.snap.Agents[0].Alert = "stalled 25m"
	h := newWith(t, f, 200, 30)
	h.has("busy (stalled 25m)")
}

// D149: while an action is under way, a spinner turns beside it on the crumbs line; it stops
// when the action reports.
func TestSpinnerWhileDoing(t *testing.T) {
	f := fixture()
	hs := &harness{t: t, f: f, now: t0, w: 120, h: 20}
	hs.a = New(f, Options{Now: func() time.Time { return hs.now }, Version: "v0.2.0", Spin: time.Millisecond})
	hs.send(tea.WindowSizeMsg{Width: 120, Height: 20})
	hs.run(hs.a.Init())
	hs.send(tickMsg{})
	hs.send(tea.KeyMsg{Type: tea.KeyCtrlD})
	_, action := hs.a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")}) // not run yet: the kill is under way
	if !hs.a.spinning || !strings.Contains(hs.view(), spinFrames[0]+" ") {
		t.Fatalf("no spinner while killing:\n%s", hs.view())
	}
	if _, next := hs.a.Update(spinMsg{}); next == nil || !strings.Contains(hs.view(), spinFrames[1]+" ") {
		t.Fatalf("the spinner didn't turn:\n%s", hs.view())
	}
	hs.run(action) // the kill reports
	if _, next := hs.a.Update(spinMsg{}); next != nil || hs.a.spinning {
		t.Fatal("the spinner kept turning after the action reported")
	}
	for _, fr := range spinFrames {
		if strings.Contains(hs.view(), fr) {
			t.Fatalf("a spinner frame is left:\n%s", hs.view())
		}
	}
}
