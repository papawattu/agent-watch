package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"agent-watch/internal/procs"
	"agent-watch/internal/task"
	"agent-watch/internal/tmux"
	"agent-watch/internal/tmux/tmuxtest"
)

type env struct {
	t     *testing.T
	root  string
	vars  map[string]string
	tmux  *tmuxtest.Fake
	pane  Tmux // stands in for tmux, if set (T-54)
	execd [][]string
	tuis  []tea.Model // models passed to Deps.RunTUI
	clk   time.Time   // shared across invocations, +1s per Now() call
	clkMu sync.Mutex  // the TUI's Load calls Now from several goroutines (T-4)
	path  []string    // the agent CLIs the fake PATH holds (D28)
	// A fake cluster for kubectl and kubectl-cox (D94): stdout by argv; every argv run is in ran.
	cluster    map[string][]byte
	clusterErr error
	ran        [][]string
	respond    func(argv []string) ([]byte, error) // if set, answers before cluster
	procs      []procs.Proc                        // D132: the processes the doctor sees; nil = no scan
	signalled  []int
	slept      []time.Duration // every Deps.Sleep, in order
}

func newEnv(t *testing.T) *env {
	// D200: Claude Code's scratchpads are read (never removed) under CLAUDE_CODE_TMPDIR; never the real /tmp.
	return &env{t: t, root: t.TempDir(), vars: map[string]string{"CLAUDE_CODE_TMPDIR": t.TempDir()}, tmux: tmuxtest.New(),
		clk: time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC), path: []string{"claude", "bash"}}
}

// run executes aw with args as agent `as` ("" = human), feeding stdin.
func (e *env) runIn(as, stdin string, args ...string) (string, error) {
	e.t.Helper()
	var out, errb bytes.Buffer
	root := NewRoot(e.deps(as, &out, &errb, stdin))
	root.SetArgs(args)
	root.SetOut(&out)
	root.SetErr(&errb)
	err := root.Execute()
	return out.String(), err
}

// deps are the injected dependencies for one invocation as agent `as` ("" = human).
func (e *env) deps(as string, out, errb *bytes.Buffer, stdin string) Deps {
	vars := map[string]string{}
	for k, v := range e.vars {
		vars[k] = v
	}
	if as != "" {
		vars["AW_AGENT"] = as
	}
	return Deps{
		Stdout: out, Stderr: errb, Stdin: strings.NewReader(stdin),
		Getenv: func(k string) string { return vars[k] },
		Getwd:  func() (string, error) { return e.root, nil },
		Tmux: func(string) Tmux {
			if e.pane != nil {
				return e.pane
			}
			return e.tmux
		},
		Exec: func(argv []string) error { e.execd = append(e.execd, argv); return nil },
		Now: func() time.Time {
			e.clkMu.Lock()
			defer e.clkMu.Unlock()
			e.clk = e.clk.Add(time.Second)
			return e.clk
		},
		AwBin:  "/bin/aw",
		RunTUI: func(m tea.Model) error { e.tuis = append(e.tuis, m); return nil },
		Procs:  func() ([]procs.Proc, error) { return e.procs, nil },
		Signal: func(pid int, _ syscall.Signal) error { e.signalled = append(e.signalled, pid); return nil },
		Sleep:  func(d time.Duration) { e.slept = append(e.slept, d); e.clk = e.clk.Add(d) },
		Run: func(argv []string) ([]byte, error) {
			e.ran = append(e.ran, argv)
			if e.respond != nil {
				return e.respond(argv)
			}
			if e.clusterErr != nil {
				return nil, e.clusterErr
			}
			return e.cluster[strings.Join(argv, " ")], nil
		},
		LookPath: func(p string) error {
			for _, have := range e.path {
				if p == have {
					return nil
				}
			}
			return errors.New("not found")
		},
	}
}

func (e *env) run(as string, args ...string) string {
	e.t.Helper()
	out, err := e.runIn(as, "", args...)
	if err != nil {
		e.t.Fatalf("aw %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func (e *env) fails(as, mention string, args ...string) {
	e.t.Helper()
	_, err := e.runIn(as, "", args...)
	if err == nil || !strings.Contains(err.Error(), mention) {
		e.t.Fatalf("aw %s: want error mentioning %q, got %v", strings.Join(args, " "), mention, err)
	}
}

func initialised(t *testing.T) *env {
	e := newEnv(t)
	e.run("", "init")
	return e
}

// I1
func TestInitAndWho(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	if _, err := os.Stat(filepath.Join(e.root, ".aw", "aw.toml")); err != nil {
		t.Fatal(err)
	}
	ps, _ := filepath.Glob(filepath.Join(e.root, ".aw", "personas", "*.md"))
	if len(ps) != 7 {
		t.Fatalf("want 7 persona files, got %d", len(ps))
	}
	out := e.run("", "who")
	for _, want := range []string{"builder-1", "builder-2", "orchestrator", "product-owner", "qa", "reviewer", "devops", "architect", "stopped"} {
		if !strings.Contains(out, want) {
			t.Errorf("who missing %q:\n%s", want, out)
		}
	}
}

// I2
func TestInitTwice(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	toml := filepath.Join(e.root, ".aw", "aw.toml")
	os.WriteFile(toml, []byte("# edited\n[team]\nqa = 1\n"), 0o644)
	e.fails("", "already initialised", "init")
	if b, _ := os.ReadFile(toml); !strings.HasPrefix(string(b), "# edited") {
		t.Fatal("init must not overwrite an existing aw.toml")
	}
}

// H1 + H2
func TestHomeDiscovery(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.fails("", "aw init", "who")

	e.run("", "init")
	sub := filepath.Join(e.root, "a", "b")
	os.MkdirAll(sub, 0o755)
	e2 := &env{t: t, root: sub, vars: map[string]string{}, tmux: e.tmux, clk: e.clk}
	if out := e2.run("", "who"); !strings.Contains(out, "qa") {
		t.Fatalf("walk-up discovery failed:\n%s", out)
	}

	other := newEnv(t)
	other.vars["AW_HOME"] = filepath.Join(e.root, ".aw")
	if out := other.run("", "who"); !strings.Contains(out, "qa") {
		t.Fatalf("AW_HOME discovery failed:\n%s", out)
	}
}

// U1 + U2 (worktree personas need git, so use a main-only team here)
func TestUpDown(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	os.WriteFile(filepath.Join(e.root, ".aw", "aw.toml"), []byte("[team]\norchestrator = 1\narchitect = 1\ndevops = 1\n"), 0o644)
	if out := e.run("", "up", "--no-watch", "devops"); !strings.Contains(out, "devops") || len(e.tmux.Created) != 1 {
		t.Fatalf("up devops: %s", out)
	}
	out := e.run("", "up", "--no-watch")
	if !strings.Contains(out, "architect") || !strings.Contains(out, "orchestrator") || len(e.tmux.Created) != 3 {
		t.Fatalf("up: %s (created %d)", out, len(e.tmux.Created))
	}
	if out := e.run("", "who"); strings.Count(out, "running") != 3 {
		t.Fatalf("who after up:\n%s", out)
	}
	e.fails("", "ghost", "up", "--no-watch", "ghost")
	if out := e.run("", "down"); !strings.Contains(out, "devops") || len(e.tmux.Sessions) != 0 {
		t.Fatalf("down: %s", out)
	}
}

// E1
func TestMailFlow(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.run("", "task", "new", "-s", "Build it") // D5: --task must name an existing task
	out := e.run("orchestrator", "mail", "send", "builder-1", "-s", "Do T-1", "--kind", "task", "--task", "T-1", "-m", "Please build it.")
	if !strings.Contains(out, "builder-1") {
		t.Fatalf("send output: %s", out)
	}
	inbox := e.run("builder-1", "mail", "inbox")
	if !strings.Contains(inbox, "orchestrator") || !strings.Contains(inbox, "Do T-1") || !strings.Contains(inbox, "T-1") {
		t.Fatalf("inbox:\n%s", inbox)
	}
	msg := e.run("builder-1", "mail", "read", "latest")
	for _, want := range []string{"From: orchestrator", "Subject: Do T-1", "Kind: task", "Task: T-1", "Please build it."} {
		if !strings.Contains(msg, want) {
			t.Errorf("read missing %q:\n%s", want, msg)
		}
	}
	e.run("builder-1", "mail", "reply", "latest", "--kind", "question", "-m", "Which endpoint?")
	reply := e.run("orchestrator", "mail", "read", "latest")
	if !strings.Contains(reply, "Re: Do T-1") || !strings.Contains(reply, "Which endpoint?") || !strings.Contains(reply, "Kind: question") {
		t.Fatalf("reply:\n%s", reply)
	}
	th := e.run("orchestrator", "mail", "thread", "latest")
	if !strings.Contains(th, "Please build it.") || !strings.Contains(th, "Which endpoint?") {
		t.Fatalf("thread:\n%s", th)
	}
}

// E2
func TestMailBodyFromStdin(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	if _, err := e.runIn("qa", "multi\nline body\n", "mail", "send", "orchestrator", "-s", "report"); err != nil {
		t.Fatal(err)
	}
	if msg := e.run("orchestrator", "mail", "read", "latest"); !strings.Contains(msg, "multi\nline body") {
		t.Fatalf("stdin body:\n%s", msg)
	}
}

// E3
func TestJSONOutput(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.run("", "task", "new", "-s", "Something") // D5
	e.run("qa", "mail", "send", "orchestrator", "-s", "hi", "--kind", "bug", "--task", "T-1", "-m", "x")
	var inbox []map[string]any
	if err := json.Unmarshal([]byte(e.run("orchestrator", "mail", "inbox", "--json")), &inbox); err != nil {
		t.Fatal(err)
	}
	if len(inbox) != 1 || inbox[0]["from"] != "qa" || inbox[0]["subject"] != "hi" || inbox[0]["kind"] != "bug" ||
		inbox[0]["task"] != "T-1" || inbox[0]["seen"] != false || inbox[0]["id"] == "" {
		t.Fatalf("inbox json: %v", inbox)
	}
	var who []map[string]any
	if err := json.Unmarshal([]byte(e.run("", "who", "--json")), &who); err != nil {
		t.Fatal(err)
	}
	if len(who) != 8 || who[0]["name"] == "" || who[0]["persona"] == "" || who[0]["state"] != "stopped" {
		t.Fatalf("who json: %v", who)
	}
}

// E4 + E5
func TestMailSenderAndErrors(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.run("", "mail", "send", "orchestrator", "-s", "from the operator", "-m", "x")
	if msg := e.run("orchestrator", "mail", "read", "latest"); !strings.Contains(msg, "From: human") {
		t.Fatalf("no AW_AGENT should send as human:\n%s", msg)
	}
	e.fails("qa", "unknown flag", "mail", "send", "orchestrator", "--from", "orchestrator", "-s", "spoof", "-m", "x")
	e.fails("qa", "nobody", "mail", "send", "nobody", "-s", "x", "-m", "x")
}

// ST1 + ST2
func TestStatusCommand(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.run("qa", "status", "busy")
	b, err := os.ReadFile(filepath.Join(e.root, ".aw", "state", "qa.status"))
	if err != nil || strings.TrimSpace(string(b)) != "busy" {
		t.Fatalf("status file: %q %v", b, err)
	}
	if out := e.run("", "who"); !strings.Contains(out, "busy") {
		t.Fatalf("who should show hook status:\n%s", out)
	}
	e.fails("qa", "idle", "status", "dancing")
	e.fails("", "AW_AGENT", "status", "busy")
}

// D142: Claude Code's Notification hook also fires after ~60s idle. With --notification, aw
// status reads the hook's input and reports waiting only for a prompt or a question.
func TestStatusNotification(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	read := func() string {
		b, _ := os.ReadFile(filepath.Join(e.root, ".aw", "state", "qa.status"))
		return strings.TrimSpace(string(b))
	}
	e.run("qa", "status", "idle")
	for _, typ := range []string{"idle_prompt", "auth_success"} {
		if _, err := e.runIn("qa", `{"hook_event_name":"Notification","notification_type":"`+typ+`","message":"Claude is waiting for your input"}`,
			"status", "waiting", "--notification"); err != nil {
			t.Fatal(err)
		}
		if got := read(); got != "idle" {
			t.Fatalf("%s must leave the status idle, got %q", typ, got)
		}
	}
	for _, typ := range []string{"permission_prompt", "elicitation_dialog"} {
		e.run("qa", "status", "idle")
		if _, err := e.runIn("qa", `{"notification_type":"`+typ+`"}`, "status", "waiting", "--notification"); err != nil {
			t.Fatal(err)
		}
		if got := read(); got != "waiting" {
			t.Fatalf("%s is waiting on the human, got %q", typ, got)
		}
	}
	// No type (an older Claude Code) or no input: waiting, as before.
	e.run("qa", "status", "idle")
	if _, err := e.runIn("qa", `{"message":"needs permission"}`, "status", "waiting", "--notification"); err != nil || read() != "waiting" {
		t.Fatalf("no type: want waiting, got %q %v", read(), err)
	}
	e.run("qa", "status", "idle")
	if _, err := e.runIn("qa", "", "status", "waiting", "--notification"); err != nil || read() != "waiting" {
		t.Fatalf("no input: want waiting, got %q %v", read(), err)
	}
	// Without the flag stdin isn't read: pi's extension leaves it open.
	e.run("qa", "status", "idle")
	if _, err := e.runIn("qa", `{"notification_type":"idle_prompt"}`, "status", "waiting"); err != nil || read() != "waiting" {
		t.Fatalf("without --notification: want waiting, got %q %v", read(), err)
	}
}

// attach replaces the process with tmux attach on the project's socket.
func TestAttach(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.run("", "attach", "qa")
	if len(e.execd) != 1 || !strings.Contains(strings.Join(e.execd[0], " "), "attach-session -t =aw-qa") {
		t.Fatalf("exec: %v", e.execd)
	}
	e.fails("", "ghost", "attach", "ghost")
}

// D124: aw attach runs tmux with tmux.AttachArgs, which bind C-q to come back
// (TestIntegrationDetachKey checks them against real tmux).
func TestAttachDetachKey(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.run("", "attach", "qa")
	want := strings.Join(append([]string{"tmux"}, tmux.AttachArgs(e.execd[0][2], "qa")...), " ")
	if got := strings.Join(e.execd[0], " "); got != want {
		t.Fatalf("exec: %q\nwant %q", got, want)
	}
}

func mainTeam(t *testing.T) *env {
	e := initialised(t)
	if err := os.WriteFile(filepath.Join(e.root, ".aw", "aw.toml"), []byte("[team]\norchestrator = 1\narchitect = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return e
}

// P1
func TestPrompt(t *testing.T) {
	t.Parallel()
	e := mainTeam(t)
	e.fails("", "not running", "prompt", "architect", "hello")
	if len(e.tmux.Sent) != 0 {
		t.Fatal("tmux must not be called for a stopped agent")
	}
	e.fails("", "ghost", "prompt", "ghost", "hello")
	e.run("", "up")
	e.run("", "prompt", "architect", "echo", "hi; C-c")
	e.run("", "prompt", "architect", "ls", "-la", "--help")
	// M7 (cycle 5 mutation check): an exited agent's pane is dead, so typing into it is refused.
	e.tmux.Sessions["aw-orchestrator"].Dead = true
	e.fails("", "not running", "prompt", "orchestrator", "hello")
	if got := strings.Join(e.tmux.Sent["aw-architect"], "|"); got != "echo hi; C-c|ls -la --help" {
		t.Fatalf("sent %q", got)
	}
}

// P2
func TestPeek(t *testing.T) {
	t.Parallel()
	e := mainTeam(t)
	e.fails("", "not running", "peek", "architect")
	e.run("", "up")
	e.tmux.Screens["aw-architect"] = "line one\nline two\n"
	if out := e.run("", "peek", "architect", "-n", "5"); out != "line one\nline two\n" {
		t.Fatalf("peek = %q", out)
	}
	e.fails("", "ghost", "peek", "ghost")
}

// W13
func TestUpStartsWatcherAndDownStopsIt(t *testing.T) {
	t.Parallel()
	e := mainTeam(t)
	e.run("", "up")
	w, ok := e.tmux.Sessions["aw-watcher"]
	if !ok || w.Dead {
		t.Fatalf("up should start aw-watcher: %v", e.tmux.Sessions)
	}
	var cmd string
	for _, c := range e.tmux.Created {
		if c.Name == "aw-watcher" {
			cmd = c.Cmd
		}
	}
	if !strings.Contains(cmd, "/bin/aw") || !strings.Contains(cmd, "watch") {
		t.Fatalf("watcher command: %q", cmd)
	}
	e.run("", "up") // idempotent: still one watcher
	if out := e.run("", "who"); strings.Contains(out, "watcher") {
		t.Fatalf("who must not list the watcher as an agent:\n%s", out)
	}
	e.run("", "down")
	if e.tmux.HasSession("aw-watcher") || len(e.tmux.Sessions) != 0 {
		t.Fatalf("down should stop everything: %v", e.tmux.Sessions)
	}
	e.run("", "up", "--no-watch")
	if e.tmux.HasSession("aw-watcher") {
		t.Fatal("--no-watch must not start the watcher")
	}
}

// W11
func TestWatchOnce(t *testing.T) {
	t.Parallel()
	e := mainTeam(t)
	e.run("", "up", "--no-watch")
	e.tmux.Sessions["aw-architect"].Dead = true
	if out := e.run("", "watch", "--once"); !strings.Contains(out, "architect") || !strings.Contains(out, "restart") {
		t.Fatalf("first pass should schedule a restart:\n%s", out)
	}
	if out := e.run("", "watch", "--once"); !strings.Contains(out, "restarted architect") || e.tmux.Sessions["aw-architect"].Dead {
		t.Fatalf("second pass (later) should restart:\n%s", out)
	}
	e.run("orchestrator", "mail", "send", "architect", "-s", "hello", "-m", "x")
	e.run("architect", "status", "idle")
	// V3 (cycle 13): the session's first line comes first, then the mail nudge (D48).
	if out := e.run("", "watch", "--once"); !strings.Contains(out, "kicked off architect") || len(e.tmux.Sent["aw-architect"]) != 1 ||
		!strings.Contains(e.tmux.Sent["aw-architect"][0], "👋 You are architect") {
		t.Fatalf("kickoff pass:\n%s\nsent %v", out, e.tmux.Sent)
	}
	e.clk = e.clk.Add(20 * time.Second) // D204: nudge_delay
	if out := e.run("", "watch", "--once"); !strings.Contains(out, "nudged architect") || len(e.tmux.Sent["aw-architect"]) != 2 {
		t.Fatalf("nudge pass:\n%s\nsent %v", out, e.tmux.Sent)
	}
}

// V3b: the CLI watcher reads tasks and the aw.toml timings: an idle architect with an
// in-progress task gets a work nudge after idle_after.
func TestWatchWorkNudgeFromConfig(t *testing.T) {
	t.Parallel()
	e := mainTeam(t)
	cfg := filepath.Join(e.root, ".aw", "aw.toml")
	raw, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, append([]byte("[settings]\nidle_after = \"1m\"\n"), raw...), 0o644); err != nil {
		t.Fatal(err)
	}
	e.run("", "up", "--no-watch")
	e.run("orchestrator", "task", "new", "-s", "Design the API", "-m", "x")
	e.run("orchestrator", "task", "assign", "T-1", "architect")
	e.run("architect", "status", "idle")
	e.run("", "watch", "--once")        // kickoff
	e.clk = e.clk.Add(20 * time.Second) // D204: nudge_delay
	e.run("", "watch", "--once")        // the assignment mail
	e.clk = e.clk.Add(2 * time.Minute)
	out := e.run("", "watch", "--once")
	sent := e.tmux.Sent["aw-architect"]
	if !strings.Contains(out, "work nudge architect: T-1") || len(sent) != 3 || !strings.Contains(sent[2], `T-1 "Design the API"`) {
		t.Fatalf("work pass:\n%s\nsent %q", out, sent)
	}
}

// V1: aw who shows a stuck agent's alert.
func TestWhoShowsAlert(t *testing.T) {
	t.Parallel()
	e := mainTeam(t)
	e.run("", "up", "--no-watch")
	e.run("architect", "status", "idle")
	e.run("", "watch", "--once") // kickoff
	e.tmux.Screens["aw-architect"] = "thinking…"
	e.run("architect", "status", "busy")
	e.run("", "watch", "--once")
	e.clk = e.clk.Add(25 * time.Minute)
	if out := e.run("", "watch", "--once"); !strings.Contains(out, "ALERT architect: stalled") {
		t.Fatalf("stall pass:\n%s", out)
	}
	if out := e.run("", "who"); !strings.Contains(out, "busy (stalled 25m)") {
		t.Fatalf("who should show the alert:\n%s", out)
	}
	var rows []struct {
		Name  string
		Alert *struct{ Kind string }
	}
	if err := json.Unmarshal([]byte(e.run("", "who", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if (r.Name == "architect") != (r.Alert != nil && r.Alert.Kind == "stalled") {
			t.Fatalf("json alert for %s: %+v", r.Name, r.Alert)
		}
	}
	// V2: the TUI backend fills the row's alert.
	if a := agentRow(t, load(t, e.backend("")), "architect"); a.Alert != "stalled 25m" {
		t.Fatalf("tui row alert: %q", a.Alert)
	}
}

// W7 wired into the CLI with the default team's personas.
func TestSendRespectsAllowFrom(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.fails("builder-1", "does not accept", "mail", "send", "product-owner", "-s", "hi", "-m", "x")
	e.run("orchestrator", "mail", "send", "product-owner", "-s", "hi", "-m", "x")
}

// aw restart: agents are stopped and started again; the watcher (and anything else in its
// session, such as the TUI) is left alone.
func TestRestart(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	os.WriteFile(filepath.Join(e.root, ".aw", "aw.toml"), []byte("[team]\norchestrator = 1\narchitect = 1\ndevops = 1\n"), 0o644)
	e.run("", "up")
	if !e.tmux.HasSession("aw-watcher") {
		t.Fatal("no watcher to protect")
	}
	n := len(e.tmux.Created)
	e.fails("", "ghost", "restart", "devops", "ghost")
	if len(e.tmux.Created) != n || !e.tmux.HasSession("aw-devops") {
		t.Fatal("an unknown name must restart nothing")
	}
	e.fails("orchestrator", "human", "restart")
	if out := e.run("", "restart", "devops"); !strings.Contains(out, "restarted: devops") || len(e.tmux.Created) != n+1 {
		t.Fatalf("restart devops: %q (created %d, want %d)", out, len(e.tmux.Created), n+1)
	}
	if got := e.tmux.Created[len(e.tmux.Created)-1].Name; got != "aw-devops" {
		t.Fatalf("restarted %s", got)
	}
	e.tmux.Kill("aw-architect") // a stopped agent is started
	out := e.run("", "restart")
	if !strings.Contains(out, "restarted: architect, devops, orchestrator") || len(e.tmux.Created) != n+4 {
		t.Fatalf("restart all: %q (created %d)", out, len(e.tmux.Created)-n)
	}
	for _, c := range e.tmux.Created[n:] {
		if c.Name == "aw-watcher" {
			t.Fatal("restart touched the watcher")
		}
	}
	if !e.tmux.HasSession("aw-watcher") {
		t.Fatal("restart killed the watcher")
	}
}

// D143: owns says whether a task is still the agent's to do: its owner and open.
func TestOwns(t *testing.T) {
	t.Parallel()
	ts := []*task.Task{
		{ID: "T-1", Owner: "cox-1", State: "in-progress"},
		{ID: "T-2", Owner: "builder-2", State: "in-progress"}, // moved
		{ID: "T-3", Owner: "cox-1", State: "closed"},
		{ID: "T-4", Owner: "cox-1", State: "blocked"},
	}
	o := owns(ts, "cox-1")
	for id, want := range map[string]bool{"T-1": true, "T-2": false, "T-3": false, "T-4": true, "T-9": false, "": false} {
		if got := o(id); got != want {
			t.Errorf("owns(%q) = %v, want %v", id, got, want)
		}
	}
}
