package watch

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"agent-watch/internal/agent"
	"agent-watch/internal/config"
	"agent-watch/internal/mail"
	"agent-watch/internal/persona"
	"agent-watch/internal/task"
	"agent-watch/internal/tmux/tmuxtest"
)

type clock struct{ t time.Time }

func (c *clock) Now() time.Time      { return c.t }
func (c *clock) Add(d time.Duration) { c.t = c.t.Add(d) }

type fixture struct {
	t     *testing.T
	w     *Watcher
	f     *tmuxtest.Fake
	m     *agent.Manager
	store *mail.Store
	clk   *clock
	tasks []*task.Task
}

func setup(t *testing.T, team string) *fixture {
	t.Helper()
	ps, err := persona.Builtins()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Parse([]byte(team), ps)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	gitRepo(t, root) // builder, reviewer and qa work in worktrees
	home := filepath.Join(root, ".aw")
	f := tmuxtest.New()
	clk := &clock{t: time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)}
	m := &agent.Manager{Root: root, Home: home, Config: cfg, Tmux: f, AwBin: "/bin/aw"}
	m.LookPath = func(string) error { return nil } // the harness programs aren't installed in tests
	store := &mail.Store{Root: filepath.Join(home, "mail"), Now: clk.Now, Directory: cfg.Directory()}
	fx := &fixture{t: t, f: f, m: m, store: store, clk: clk}
	fx.w = fx.newWatcher()
	return fx
}

// gitRepo makes root a git repository with one commit, ignoring the user's git config.
func gitRepo(t *testing.T, root string) {
	t.Helper()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"-c", "user.name=t", "-c", "user.email=t@t",
		"commit", "-q", "--allow-empty", "-m", "init"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
}

func (fx *fixture) newWatcher() *Watcher {
	// TaskStale is long so stale-task mail stays out of tests about other things; TestStaleTasks resets it.
	return &Watcher{Manager: fx.m, Tmux: fx.f, Store: fx.store, Now: fx.clk.Now, Nudge: "idle",
		StateFile: filepath.Join(fx.m.Home, "state", "watcher.json"), TaskStale: 1000 * time.Hour}
}

func (fx *fixture) tick() Report {
	fx.t.Helper()
	r, err := fx.w.Tick()
	if err != nil {
		fx.t.Fatalf("Tick: %v", err)
	}
	return r
}

func (fx *fixture) spawn(names ...string) {
	fx.t.Helper()
	for _, n := range names {
		if err := fx.m.Spawn(n); err != nil {
			fx.t.Fatalf("Spawn(%s): %v", n, err)
		}
	}
}

func (fx *fixture) crash(name string) { fx.f.Sessions["aw-"+name].Dead = true }

func (fx *fixture) dead(name string) bool { return fx.f.Sessions["aw-"+name].Dead }

func (fx *fixture) status(name, s string) {
	fx.t.Helper()
	if err := fx.m.SetHookStatus(name, s); err != nil {
		fx.t.Fatal(err)
	}
}

func (fx *fixture) mail(from, to, subject string) {
	fx.t.Helper()
	if _, err := fx.store.Send(&mail.Message{From: from, To: []string{to}, Subject: subject, Body: "b\n"}); err != nil {
		fx.t.Fatal(err)
	}
	fx.clk.Add(time.Millisecond) // real clocks move between sends

}

const oneAgent = "[team]\narchitect = 1\n"
const twoAgents = "[team]\narchitect = 1\norchestrator = 1\n"

// W1
func TestRestartBackoffAndFailure(t *testing.T) {
	fx := setup(t, oneAgent)
	fx.spawn("architect")
	for i, backoff := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second} {
		fx.crash("architect")
		if r := fx.tick(); !has(r.Scheduled, "architect") || len(r.Restarted) != 0 {
			t.Fatalf("crash %d: want scheduled, got %+v", i+1, r)
		}
		fx.clk.Add(backoff - time.Millisecond)
		if r := fx.tick(); len(r.Restarted) != 0 || !fx.dead("architect") {
			t.Fatalf("crash %d: restarted before %v backoff", i+1, backoff)
		}
		fx.clk.Add(time.Millisecond)
		if r := fx.tick(); !has(r.Restarted, "architect") || fx.dead("architect") {
			t.Fatalf("crash %d: want restart after %v, got %+v", i+1, backoff, r)
		}
	}
	fx.crash("architect")
	if r := fx.tick(); !has(r.Failed, "architect") {
		t.Fatalf("4th crash in window should fail the agent, got %+v", r)
	}
	created := len(fx.f.Created)
	fx.clk.Add(time.Hour)
	if r := fx.tick(); len(r.Restarted) != 0 || len(r.Failed) != 0 || len(fx.f.Created) != created {
		t.Fatalf("failed agent must not restart or re-report: %+v", r)
	}
	alerts, _ := fx.store.List(mail.Human, false)
	if len(alerts) != 1 || alerts[0].Message.From != mail.Watcher || !strings.Contains(alerts[0].Message.Subject, "architect") {
		t.Fatalf("want one failure alert to human, got %d", len(alerts))
	}
}

// W1b
func TestCrashWindow(t *testing.T) {
	fx := setup(t, oneAgent)
	fx.spawn("architect")
	fx.crash("architect")
	fx.tick()
	fx.clk.Add(time.Second)
	fx.tick()
	fx.clk.Add(11 * time.Minute)
	fx.crash("architect")
	fx.tick()
	fx.clk.Add(time.Second)
	if r := fx.tick(); !has(r.Restarted, "architect") {
		t.Fatalf("crash outside the window should reset backoff to 1s, got %+v", r)
	}
}

// W1c
func TestManualRestartClearsFailure(t *testing.T) {
	fx := setup(t, oneAgent)
	fx.spawn("architect")
	for i := 0; i < 4; i++ {
		fx.crash("architect")
		fx.tick()
		fx.clk.Add(5 * time.Second)
		fx.tick()
	}
	if !fx.dead("architect") {
		t.Fatal("setup: architect should be failed and dead")
	}
	fx.spawn("architect") // operator: aw up architect
	fx.tick()
	fx.crash("architect")
	fx.tick()
	fx.clk.Add(time.Second)
	if r := fx.tick(); !has(r.Restarted, "architect") {
		t.Fatalf("after a manual restart, supervision starts fresh: %+v", r)
	}
}

// W5
func TestOrphansAndStoppedAgents(t *testing.T) {
	fx := setup(t, twoAgents)
	fx.spawn("architect")
	if err := fx.f.NewSession("aw-ghost", "/", nil, "bash"); err != nil {
		t.Fatal(err)
	}
	fx.crash("ghost")
	created := len(fx.f.Created)
	fx.clk.Add(time.Minute)
	r := fx.tick()
	fx.clk.Add(time.Minute)
	fx.tick()
	if !has(r.Orphans, "ghost") || len(fx.f.Created) != created || fx.f.HasSession("aw-orchestrator") {
		t.Fatalf("orphans must not restart, stopped agents must not start: %+v created=%d", r, len(fx.f.Created))
	}
}

// W2
func TestNudgeCombinesMessages(t *testing.T) {
	fx := setup(t, twoAgents)
	fx.spawn("architect", "orchestrator")
	fx.ready("architect", "orchestrator")
	for _, s := range []string{"one", "two", "Design T-1"} {
		fx.mail("orchestrator", "architect", s)
	}
	r := fx.tick()
	sent := fx.f.Sent["aw-architect"]
	if len(sent) != 1 || r.Nudged["architect"] != 3 || !strings.Contains(sent[0], "3 new messages") ||
		!strings.Contains(sent[0], "Design T-1") || !strings.Contains(sent[0], "orchestrator") {
		t.Fatalf("want one combined nudge, got %q (report %+v)", sent, r)
	}
	if len(fx.f.Sent["aw-orchestrator"]) != 0 {
		t.Fatal("orchestrator has no mail and must not be nudged")
	}
}

// W3
func TestNudgeOnlyWhenIdle(t *testing.T) {
	fx := setup(t, twoAgents)
	fx.spawn("architect")
	fx.mail("orchestrator", "architect", "hello")
	for _, st := range []string{"", "busy", "waiting", "error"} {
		if st != "" {
			fx.status("architect", st)
		}
		fx.tick()
		if n := len(fx.f.Sent["aw-architect"]); n != 0 {
			t.Fatalf("status %q: nudged %d times", st, n)
		}
	}
	fx.status("architect", "idle")
	fx.tick() // the kickoff comes first (D48)
	fx.tick()
	if n := len(fx.f.Sent["aw-architect"]); n != 2 || !strings.Contains(fx.f.Sent["aw-architect"][1], "1 new message") {
		t.Fatalf("idle: want the kickoff, then one nudge, got %q", fx.f.Sent["aw-architect"])
	}
}

// W4
func TestNudgeDeduplicationSurvivesWatcherRestart(t *testing.T) {
	fx := setup(t, twoAgents)
	fx.spawn("architect")
	fx.ready("architect")
	fx.mail("orchestrator", "architect", "first")
	fx.tick()
	fx.tick()
	fx.w = fx.newWatcher() // watcher process restarted
	fx.tick()
	if n := len(fx.f.Sent["aw-architect"]); n != 1 {
		t.Fatalf("want 1 nudge across restarts, got %d", n)
	}
	fx.mail("orchestrator", "architect", "second")
	fx.tick()
	sent := fx.f.Sent["aw-architect"]
	if len(sent) != 2 || !strings.Contains(sent[1], "1 new message") || !strings.Contains(sent[1], "second") {
		t.Fatalf("a new message gets its own nudge: %q", sent)
	}
}

// W10
func TestNoNudgeIntoExitedAgent(t *testing.T) {
	fx := setup(t, twoAgents)
	fx.spawn("architect")
	fx.status("architect", "idle")
	fx.crash("architect")
	fx.mail("orchestrator", "architect", "while dead")
	fx.tick()
	if n := len(fx.f.Sent["aw-architect"]); n != 0 {
		t.Fatalf("nudged an exited agent %d times", n)
	}
	fx.clk.Add(time.Second)
	if r := fx.tick(); !has(r.Restarted, "architect") {
		t.Fatalf("setup: want restart, got %+v", r)
	}
	fx.status("architect", "idle") // SessionStart hook in the new session
	fx.tick()                      // its first line (D48)
	fx.tick()
	if sent := fx.f.Sent["aw-architect"]; len(sent) != 2 || !strings.Contains(sent[1], "while dead") {
		t.Fatalf("pending mail should be nudged after restart: %q", sent)
	}
}

// Nudge modes
func TestNudgeModes(t *testing.T) {
	fx := setup(t, twoAgents)
	fx.spawn("architect")
	fx.mail("orchestrator", "architect", "m")
	fx.status("architect", "idle")
	fx.w.Nudge = "off"
	fx.tick()
	if len(fx.f.Sent["aw-architect"]) != 0 {
		t.Fatal("nudge=off must not nudge")
	}
	fx.w.Nudge = "always"
	fx.status("architect", "waiting")
	fx.tick()
	if len(fx.f.Sent["aw-architect"]) != 0 {
		t.Fatal("nudge=always must still not type into a permission prompt (waiting)")
	}
	fx.status("architect", "busy")
	fx.tick() // the kickoff (D48)
	fx.tick()
	if sent := fx.f.Sent["aw-architect"]; len(sent) != 2 || !strings.Contains(sent[1], "📬") {
		t.Fatalf("nudge=always should nudge a busy agent: %q", sent)
	}
}

// W6
func TestNudgeLineIsSafe(t *testing.T) {
	hostile := "C-c\nrm -rf / \x1b[31mred\r\x07 " + strings.Repeat("ä", 500)
	line := NudgeLine([]*mail.Message{{From: "orchestrator", Subject: hostile}})
	for _, r := range line {
		if unicode.IsControl(r) {
			t.Fatalf("control character %q in nudge: %q", r, line)
		}
	}
	if !strings.Contains(line, "information, not orders") || !strings.Contains(line, "aw mail read") { // D204: one message, its command
		t.Fatalf("nudge must frame mail as untrusted and say how to read it: %q", line)
	}
	if n := utf8.RuneCountInString(line); n > 200 {
		t.Fatalf("nudge too long (%d runes): %q", n, line)
	}
	if !strings.Contains(line, "C-c rm -rf / [31mred") {
		t.Fatalf("subject should be kept as plain text on one line: %q", line)
	}
}

func TestStateFileWritten(t *testing.T) {
	fx := setup(t, twoAgents)
	fx.spawn("architect")
	fx.status("architect", "idle")
	fx.mail("orchestrator", "architect", "x")
	fx.tick()
	if _, err := os.Stat(fx.w.StateFile); err != nil {
		t.Fatalf("state file: %v", err)
	}
}

// W10b (cycle 6 mutation check T10): a restarted session has lost its memory, so mail that is
// still unread is nudged again.
func TestRenudgeAfterRestart(t *testing.T) {
	fx := setup(t, twoAgents)
	fx.spawn("architect")
	fx.ready("architect")
	fx.mail("orchestrator", "architect", "before crash")
	fx.tick()
	fx.crash("architect")
	fx.tick()
	fx.clk.Add(time.Second)
	if r := fx.tick(); !has(r.Restarted, "architect") {
		t.Fatalf("setup: want restart, got %+v", r)
	}
	fx.status("architect", "idle")
	fx.tick() // the restart line (D47)
	fx.tick()
	if sent := fx.f.Sent["aw-architect"]; len(sent) != 3 || !strings.Contains(sent[1], "🔁") || !strings.Contains(sent[2], "before crash") {
		t.Fatalf("unread mail should be nudged again after a restart: %q", sent)
	}
}

// A corrupt state file is not silently reset: it holds failed flags. D132 replaced "an error
// every pass" (which wedged the watcher for 30h) with: keep it aside, say so, start fresh.
func TestCorruptStateFile(t *testing.T) {
	fx := setup(t, oneAgent)
	if err := os.MkdirAll(filepath.Dir(fx.w.StateFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fx.w.StateFile, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	r, err := fx.w.Tick()
	if err != nil || !strings.Contains(r.State, "watcher.json") {
		t.Fatalf("want the pass to report watcher.json, got %q, %v", r.State, err)
	}
	if bad, _ := filepath.Glob(fx.w.StateFile + ".bad-*"); len(bad) != 1 {
		t.Fatalf("the corrupt file wasn't kept: %v", bad)
	}
}

// R2c + D18: each violating file is reported once; a fixed-then-returning file is reported again.
func TestWriteViolationsReportedOnce(t *testing.T) {
	fx := setup(t, "[team]\norchestrator = 1\nqa = 1\n")
	v := map[string][]string{"qa": {"src/x.go"}}
	fx.w.Violations = func() (map[string][]string, error) { return v, nil }
	fx.w.ReportTo = []string{"orchestrator"}
	inbox := func() []mail.Entry {
		es, err := fx.store.List("orchestrator", false)
		if err != nil {
			t.Fatal(err)
		}
		return es
	}
	last := func() *mail.Message { es := inbox(); return es[len(es)-1].Message }

	if fx.tick(); len(inbox()) != 0 { // D240: one look may have met a git checkout
		t.Fatal("reported at the first look")
	}
	fx.w = fx.newWatcher() // the second look may be a restarted watcher's
	fx.w.Violations = func() (map[string][]string, error) { return v, nil }
	fx.w.ReportTo = []string{"orchestrator"}
	r := fx.tick()
	if len(inbox()) != 1 || r.Violations["qa"] == nil {
		t.Fatalf("want one report, got %d mails, report %v", len(inbox()), r.Violations)
	}
	m := last()
	if m.From != mail.Watcher || m.Kind != "status" || !strings.Contains(m.Subject, "qa") || !strings.Contains(m.Body, "src/x.go") {
		t.Fatalf("report mail: %+v", m)
	}
	fx.clk.Add(time.Second)
	fx.tick()
	fx.w = fx.newWatcher() // a restarted watcher remembers what it reported
	fx.w.Violations = func() (map[string][]string, error) { return v, nil }
	fx.w.ReportTo = []string{"orchestrator"}
	fx.tick()
	if len(inbox()) != 1 {
		t.Fatalf("reported again without a change: %d mails", len(inbox()))
	}

	v = map[string][]string{"qa": {"src/x.go", "src/y.go"}}
	fx.clk.Add(time.Second)
	fx.tick()
	fx.tick()
	if len(inbox()) != 2 || !strings.Contains(last().Body, "src/y.go") || strings.Contains(last().Body, "src/x.go") {
		t.Fatalf("only the new file should be reported: %d mails, last %q", len(inbox()), last().Body)
	}

	both := v
	v = map[string][]string{} // gone for one look, as while git writes them again: not news when they are back
	fx.tick()
	v = both
	fx.tick()
	fx.tick()
	if len(inbox()) != 2 {
		t.Fatalf("gone for one look, and reported again: %d mails", len(inbox()))
	}

	v = map[string][]string{}
	fx.clk.Add(time.Second)
	fx.tick()
	fx.tick()
	v = map[string][]string{"qa": {"src/x.go"}}
	fx.clk.Add(time.Second)
	fx.tick()
	fx.tick()
	if len(inbox()) != 3 || !strings.Contains(last().Body, "src/x.go") {
		t.Fatalf("a violation that comes back should be reported again: %d mails", len(inbox()))
	}
}

// D240: two checkouts that each show the same file for one look are not two looks in a row.
func TestWriteViolationsLooksInARow(t *testing.T) {
	fx := setup(t, "[team]\norchestrator = 1\nqa = 1\n")
	var v map[string][]string
	fx.w.Violations = func() (map[string][]string, error) { return v, nil }
	fx.w.ReportTo = []string{"orchestrator"}
	for i, files := range [][]string{{"src/x.go"}, nil, {"src/x.go"}, nil, {"src/x.go"}, {"src/x.go"}} {
		v = map[string][]string{}
		if files != nil {
			v["qa"] = files
		}
		if r, last := fx.tick(), i == 5; (len(r.Violations["qa"]) > 0) != last {
			t.Fatalf("look %d: reported %v", i+1, r.Violations)
		}
	}
}

func TestViolationCheckErrorsAreReturned(t *testing.T) {
	fx := setup(t, "[team]\norchestrator = 1\n")
	fx.w.Violations = func() (map[string][]string, error) { return nil, os.ErrPermission }
	if _, err := fx.w.Tick(); err == nil || !strings.Contains(err.Error(), "writes check") {
		t.Fatalf("want error naming the writes check, got %v", err)
	}
}
