package cli

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"agent-watch/internal/config"
	"agent-watch/internal/persona"
	"agent-watch/internal/tmux"
	"agent-watch/internal/ui"
	"agent-watch/internal/usage"
)

func (e *env) backend(as string) *tuiBackend {
	e.t.Helper()
	var out, errb bytes.Buffer
	b, err := newTUIBackend(e.deps(as, &out, &errb, ""))
	if err != nil {
		e.t.Fatal(err)
	}
	return b
}

// load is a Load with the Loops of the list it started, if it did (D228).
func load(t *testing.T, b *tuiBackend) ui.Snapshot {
	t.Helper()
	s, err := b.Load()
	if err == nil && s.LoopsBusy {
		b.AwaitLoops()
		s, err = b.Load()
	}
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func agentRow(t *testing.T, s ui.Snapshot, name string) ui.AgentRow {
	t.Helper()
	for _, a := range s.Agents {
		if a.Name == name {
			return a
		}
	}
	t.Fatalf("no agent %s in %+v", name, s.Agents)
	return ui.AgentRow{}
}

// one is the single message in box.
func one(t *testing.T, s ui.Snapshot, box string) ui.MailRow {
	t.Helper()
	ms := mailIn(t, s, box)
	if len(ms) != 1 {
		t.Fatalf("%s has %d messages, want 1", box, len(ms))
	}
	return ms[0]
}

func mailIn(t *testing.T, s ui.Snapshot, box string) []ui.MailRow {
	var out []ui.MailRow
	for _, m := range s.Mail {
		if m.Box == box {
			out = append(out, m)
		}
	}
	return out
}

// C1
func TestTUIBackendLoad(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.tmux.Sessions[tmux.SessionName("reviewer")] = &tmux.Session{Name: tmux.SessionName("reviewer")}
	e.tmux.Sessions[tmux.SessionName("builder-2")] = &tmux.Session{Name: tmux.SessionName("builder-2"), Dead: true, ExitStatus: 1}
	e.run("reviewer", "status", "busy")
	e.run("", "task", "new", "-s", "Login")
	e.run("", "task", "new", "-s", "Other")
	e.run("", "task", "assign", "T-2", "builder-1")
	e.run("", "task", "assign", "T-1", "builder-1") // most recently updated: T-1
	e.run("", "task", "close", "T-2")
	e.run("reviewer", "mail", "send", "human", "-s", "Question", "-m", "x")
	e.run("", "mail", "send", "orchestrator", "-s", "Plan", "-m", "y")

	s := load(t, e.backend(""))
	if s.Project == "" || s.WatcherUp {
		t.Fatalf("project %q watcher %v", s.Project, s.WatcherUp)
	}
	if r := agentRow(t, s, "reviewer"); r.State != "running" || r.Status != "busy" || r.Persona != "reviewer" || r.Model == "" {
		t.Fatalf("reviewer row %+v", r)
	}
	if r := agentRow(t, s, "builder-2"); r.State != "exited" || r.ExitStatus != 1 {
		t.Fatalf("builder-2 row %+v", r)
	}
	if r := agentRow(t, s, "builder-1"); r.State != "stopped" || r.Task != "T-1" || r.Unread != 2 {
		t.Fatalf("builder-1 row %+v (two unread assign mails; T-2 is closed)", r)
	}
	if len(s.Tasks) != 2 {
		t.Fatalf("tasks %d", len(s.Tasks))
	}
	if h := mailIn(t, s, "human"); len(h) != 1 || h[0].From != "reviewer" || h[0].Seen || h[0].Subject != "Question" {
		t.Fatalf("human mail %+v", h)
	}
	if o := mailIn(t, s, "orchestrator"); len(o) != 1 || o[0].Subject != "Plan" {
		t.Fatalf("orchestrator mail %+v", o)
	}
	e.tmux.Sessions[tmux.WatcherSession] = &tmux.Session{Name: tmux.WatcherSession}
	if s := load(t, e.backend("")); !s.WatcherUp {
		t.Fatal("watcher session not seen")
	}
}

// C2: actions on a main-checkout agent (no git needed, rule 23).
func TestTUIBackendActions(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	b := e.backend("")
	if err := b.Prompt("devops", "hi"); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Fatalf("prompt to stopped agent: %v", err)
	}
	if err := b.Kill("devops"); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Fatalf("kill stopped agent: %v", err)
	}
	if len(e.tmux.Sent)+len(e.tmux.Killed) != 0 {
		t.Fatalf("refused actions did something: sent %v killed %v", e.tmux.Sent, e.tmux.Killed)
	}

	if err := b.Restart("devops"); err != nil || len(e.tmux.Created) != 1 {
		t.Fatalf("restart of a stopped agent should start it: %v (created %d)", err, len(e.tmux.Created))
	}
	if err := b.Prompt("devops", "hi"); err != nil || !reflect.DeepEqual(e.tmux.Sent["aw-devops"], []string{"hi"}) {
		t.Fatalf("prompt: %v %v", err, e.tmux.Sent)
	}
	e.tmux.Screens["aw-devops"] = "$ ls"
	if out, err := b.Capture("devops", 10); err != nil || out != "$ ls" {
		t.Fatalf("capture %q %v", out, err)
	}
	if err := b.Restart("devops"); err != nil || len(e.tmux.Created) != 2 || len(e.tmux.Killed) != 1 {
		t.Fatalf("restart: %v created %d killed %v", err, len(e.tmux.Created), e.tmux.Killed)
	}

	e.run("devops", "status", "busy")
	if err := b.Kill("devops"); err != nil || e.tmux.HasSession("aw-devops") {
		t.Fatalf("kill: %v", err)
	}
	if r := agentRow(t, load(t, b), "devops"); r.State != "stopped" || r.Status != "" {
		t.Fatalf("after kill: %+v (hook status should be cleared)", r)
	}

	// D22: the same argv as aw attach.
	e.run("", "attach", "qa")
	cmd, err := b.Attach("qa")
	if err != nil || !reflect.DeepEqual(cmd.Args, e.execd[0]) {
		t.Fatalf("attach argv %v, aw attach %v (%v)", cmd, e.execd, err)
	}
	// Inside tmux both use the nested form (M20: the E2E can't see this, because tmux only
	// refuses an attach from one of the same server's own panes).
	e.vars["TMUX"] = "/tmp/tmux-1000/default,1,0"
	e.run("", "attach", "qa")
	cmd, err = e.backend("").Attach("qa")
	if err != nil || !reflect.DeepEqual(cmd.Args, e.execd[1]) || strings.Join(cmd.Args[:3], " ") != "env -u TMUX" {
		t.Fatalf("nested attach argv %v, aw attach %v (%v)", cmd, e.execd, err)
	}
	delete(e.vars, "TMUX")
	if _, err := b.Attach("ghost"); err == nil || !strings.Contains(err.Error(), "ghost") {
		t.Fatalf("attach ghost: %v", err)
	}
}

// C2: D26 and describe.
func TestTUIBackendOpenAndDescribe(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.run("", "task", "new", "-s", "Login")
	e.run("", "task", "assign", "T-1", "builder-1")
	e.run("reviewer", "mail", "send", "human", "-s", "Question", "-m", "is it email-only?")
	b := e.backend("")
	s := load(t, b)
	h, bl := one(t, s, "human"), one(t, s, "builder-1")

	if txt, err := b.Open("builder-1", bl.ID); err != nil || !strings.Contains(txt, "Subject: T-1: Login") {
		t.Fatalf("open: %q %v", txt, err)
	}
	if txt, err := b.Open("human", h.ID); err != nil || !strings.Contains(txt, "is it email-only?") {
		t.Fatalf("open: %q %v", txt, err)
	}
	s = load(t, b)
	if one(t, s, "builder-1").Seen {
		t.Fatal("D26: opening an agent's mail must not mark it read")
	}
	if !one(t, s, "human").Seen {
		t.Fatal("D26: opening the human's mail marks it read")
	}

	if txt, err := b.Describe("task", "T-1"); err != nil || txt != e.run("", "task", "show", "T-1") {
		t.Fatalf("describe task should match aw task show:\n%s\n%v", txt, err)
	}
	txt, err := b.Describe("agent", "builder-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Name: builder-1", "Persona: builder", "Model: ", "Workspace: worktree", "Capabilities: ", "State: stopped", "Mail: 1 (1 unread)", "Tasks: T-1"} {
		if !strings.Contains(txt, want) {
			t.Errorf("describe agent missing %q:\n%s", want, txt)
		}
	}
	txt, err = b.Describe("mail", "human/"+h.ID)
	if err != nil || !strings.Contains(txt, "Path: ") || !strings.Contains(txt, "/.aw/mail/human/") || !strings.Contains(txt, "Subject: Question") {
		t.Fatalf("describe mail:\n%s\n%v", txt, err)
	}
	for _, bad := range [][2]string{{"agent", "ghost"}, {"task", "T-9"}, {"mail", "human/nope"}, {"mail", "nobox"}, {"pod", "x"}} {
		if _, err := b.Describe(bad[0], bad[1]); err == nil {
			t.Errorf("describe %v: no error", bad)
		}
	}
}

// C3
// Not parallel: aw tui sets the skin and the colours, which the whole package shares.
func TestTUICommand(t *testing.T) {
	e := newEnv(t)
	e.fails("", "aw init", "tui")
	if len(e.tuis) != 0 {
		t.Fatal("tui started outside a project")
	}
	e.run("", "init")
	e.run("", "tui")
	if len(e.tuis) != 1 {
		t.Fatalf("RunTUI called %d times", len(e.tuis))
	}
	if _, ok := e.tuis[0].(*ui.App); !ok {
		t.Fatalf("model is %T", e.tuis[0])
	}
}

// D220: aw tui draws with [ui] color_profile, or with what the environment says, while it runs.
// Not parallel: aw tui sets the skin and the colours, which the whole package shares.
func TestTUIColorProfile(t *testing.T) {
	e := newEnv(t)
	e.run("", "init")
	toml := filepath.Join(e.root, ".aw", "aw.toml")
	base, err := os.ReadFile(toml)
	if err != nil {
		t.Fatal(err)
	}
	before := lipgloss.ColorProfile()
	for _, c := range []struct {
		conf, footer string
		want         termenv.Profile
	}{
		{"", "", termenv.TrueColor},
		{"\n[ui]\ncolor_profile = \"auto\"\n", "", termenv.TrueColor},
		{"\n[ui]\ncolor_profile = \"256\"\n", "Colors: 256", termenv.ANSI256},
	} {
		if err := os.WriteFile(toml, append(slices.Clone(base), c.conf...), 0o644); err != nil {
			t.Fatal(err)
		}
		var out, errb bytes.Buffer
		d := e.deps("", &out, &errb, "")
		d.Getenv = func(k string) string { return map[string]string{"TERM": "xterm-256color", "COLORTERM": "truecolor"}[k] }
		ran := false
		d.RunTUI = func(m tea.Model) error {
			ran = true
			if got := lipgloss.ColorProfile(); got != c.want {
				t.Errorf("%q: %s, want %s", c.conf, got.Name(), c.want.Name())
			}
			m, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
			if v := ansi.Strip(m.View()); strings.Contains(v, "Colors:") != (c.footer != "") || !strings.Contains(v, c.footer) {
				t.Errorf("%q: footer, want %q:\n%s", c.conf, c.footer, v)
			}
			return nil
		}
		root := NewRoot(d)
		root.SetArgs([]string{"tui"})
		if err := root.Execute(); err != nil || !ran {
			t.Fatalf("%q: ran %v: %v %s", c.conf, ran, err, errb.String())
		}
		if lipgloss.ColorProfile() != before {
			t.Fatalf("%q: the profile wasn't put back", c.conf)
		}
	}
}

// D260: aw tui draws in [ui] theme while it runs, under the keys of a skin file.
// Not parallel, as TestTUIColorProfile.
func TestTUITheme(t *testing.T) {
	e := newEnv(t)
	e.run("", "init")
	home := filepath.Join(e.root, ".aw")
	base, err := os.ReadFile(filepath.Join(home, "aw.toml"))
	if err != nil {
		t.Fatal(err)
	}
	const darkFrame, lightFrame, ownFrame, darkLabel, lightLabel = "38;2;0;175;255m", "38;2;0;95;175m", "38;2;1;2;3m", "38;2;255;135;0m", "38;2;175;95;0m"
	for _, c := range []struct{ conf, skin, frame, label string }{
		{"", "", darkFrame, darkLabel},
		{"\n[ui]\ntheme = \"light\"\n", "", lightFrame, lightLabel},
		{"\n[ui]\ntheme = \"light\"\n", "frame.border: \"#010203\"\n", ownFrame, lightLabel},
		{"\n[ui]\ntheme = \"light\"\n", "extends: dark\n", darkFrame, darkLabel},
	} {
		if err := os.WriteFile(filepath.Join(home, "aw.toml"), append(slices.Clone(base), c.conf...), 0o644); err != nil {
			t.Fatal(err)
		}
		if c.skin != "" {
			if err := os.WriteFile(filepath.Join(home, "skin.yaml"), []byte(c.skin), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		var out, errb bytes.Buffer
		d := e.deps("", &out, &errb, "")
		d.Getenv = func(k string) string { return map[string]string{"TERM": "xterm-256color", "COLORTERM": "truecolor"}[k] }
		ran := false
		d.RunTUI = func(m tea.Model) error {
			ran = true
			m, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
			if v := m.View(); !strings.Contains(v, c.frame) || !strings.Contains(v, c.label) {
				t.Errorf("%q with skin %q: want %s and %s in %q", c.conf, c.skin, c.frame, c.label, v)
			}
			return nil
		}
		root := NewRoot(d)
		root.SetArgs([]string{"tui"})
		if err := root.Execute(); err != nil || !ran {
			t.Fatalf("%q: ran %v: %v %s", c.conf, ran, err, errb.String())
		}
	}
}

// D222: the ACTIVITY settings reach the TUI.
func TestUIOptionsActivity(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		window, scale string
		want          time.Duration
		burn          bool
	}{{"1h", "peak", time.Hour, false}, {"24h", "burn", 24 * time.Hour, true}} {
		o, err := uiOptions(config.UI{Activity: "column", ActivityWindow: c.window, ActivityScale: c.scale})
		if err != nil || o.Activity != "column" || o.ActivityWindow != c.want || o.ActivityBurn != c.burn {
			t.Errorf("%s %s: %s %v %v", c.window, c.scale, o.ActivityWindow, o.ActivityBurn, err)
		}
	}
}

// D237: task_list reaches the TUI.
func TestUIOptionsTaskList(t *testing.T) {
	t.Parallel()
	if o, err := uiOptions(config.UI{ActivityWindow: "1h", TaskList: "off"}); err != nil || o.TaskList != "off" {
		t.Errorf("%q %v", o.TaskList, err)
	}
}

// C1 (cycle 18): personas, nudges, restarts and age reach the TUI.
func TestTUIBackendTeamData(t *testing.T) {
	t.Parallel()
	e := mainTeam(t)
	e.run("", "up")
	state := filepath.Join(e.root, ".aw", "state")
	os.WriteFile(filepath.Join(state, "architect.sessions.jsonl"), []byte(
		`{"id":"a","runtime":"claude-code","started":"2026-12-03T07:00:00Z"}`+"\n"+
			`{"id":"b","runtime":"claude-code","started":"2026-12-03T08:00:00Z"}`+"\n"), 0o644)
	e.run("orchestrator", "mail", "send", "architect", "-s", "one", "-m", "x")
	e.run("orchestrator", "mail", "send", "architect", "-s", "two", "-m", "x")
	e.run("orchestrator", "mail", "send", "architect", "-s", "three", "-m", "x")
	ids := mailIDs(t, e, "architect")
	ws, _ := json.Marshal(map[string]any{"agents": map[string]any{"architect": map[string]any{"nudged": ids[:1]}}})
	os.WriteFile(filepath.Join(state, "watcher.json"), ws, 0o644)
	usage.LogWake(filepath.Join(state, "typed.jsonl"), usage.Wake{At: e.clk, Agent: "architect", Kind: "mail", Detail: "-"})
	usage.LogWake(filepath.Join(state, "typed.jsonl"), usage.Wake{At: e.clk.Add(time.Second), Agent: "architect", Kind: usage.Heartbeat}) // D249: no wake
	b, err := newTUIBackend(e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, ""))
	if err != nil {
		t.Fatal(err)
	}
	s, err := b.Load()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range s.Personas {
		names = append(names, p.Name)
	}
	if !strings.Contains(strings.Join(names, ","), "builder") || !strings.Contains(strings.Join(names, ","), "qa") {
		t.Fatalf("personas: %v", names)
	}
	for _, a := range s.Agents {
		switch a.Name {
		case "architect":
			if a.Restarts != 1 || !a.Started.Equal(time.Date(2026, 12, 3, 8, 0, 0, 0, time.UTC)) {
				t.Fatalf("architect: restarts %d started %v", a.Restarts, a.Started)
			}
		case "orchestrator":
			// rule 37: the architect's log isn't the orchestrator's (up wrote one start for it)
			if a.Restarts != 0 || a.Started.IsZero() {
				t.Fatalf("orchestrator restarts %d started %v", a.Restarts, a.Started)
			}
		}
	}
	var n *ui.NudgeRow
	for i := range s.Nudges {
		if s.Nudges[i].Agent == "architect" {
			n = &s.Nudges[i]
		}
	}
	if n == nil || n.Queued != 2 || n.Told != 1 || n.LastWake != "mail: -" {
		t.Fatalf("nudges: %+v", s.Nudges)
	}
}

func mailIDs(t *testing.T, e *env, box string) []string {
	t.Helper()
	var rows []map[string]any
	if err := json.Unmarshal([]byte(e.run(box, "mail", "inbox", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range rows {
		ids = append(ids, r["id"].(string))
	}
	return ids
}

// C2 (cycle 19, D88): Edit copies a built-in persona once and picks the editor.
func TestTUIBackendEdit(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	b, err := newTUIBackend(e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, ""))
	if err != nil {
		t.Fatal(err)
	}
	if c, err := b.Edit("persona", "builder"); err != nil || filepath.Base(c.Args[0]) != "vi" || c.Args[len(c.Args)-1] != filepath.Join(e.root, ".aw", "personas", "builder.md") {
		t.Fatalf("no editor set: %v %v", c, err)
	}
	path := filepath.Join(e.root, ".aw", "personas", "builder.md")
	got, _ := os.ReadFile(path)
	want, _ := fs.ReadFile(persona.BuiltinFiles(), "builder.md")
	if len(want) == 0 || string(got) != string(want) {
		t.Fatalf("the built-in is copied byte for byte (%d vs %d bytes)", len(got), len(want))
	}
	os.WriteFile(path, append(got, []byte("\nmine\n")...), 0o644)
	e.vars["EDITOR"] = "nano"
	b, _ = newTUIBackend(e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, ""))
	if c, _ := b.Edit("persona", "builder"); c == nil || c.Args[0] != "nano" {
		t.Fatalf("EDITOR: %v", c)
	}
	if again, _ := os.ReadFile(path); !strings.HasSuffix(string(again), "mine\n") {
		t.Fatal("a second edit overwrote the changed file")
	}
	e.vars["VISUAL"] = "code -w"
	b, _ = newTUIBackend(e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, ""))
	c, err := b.Edit("config", "")
	if err != nil || strings.Join(c.Args, " ") != "code -w "+filepath.Join(e.root, ".aw", "aw.toml") {
		t.Fatalf("config with VISUAL: %v %v", c, err)
	}
	rev, _ := fs.ReadFile(persona.BuiltinFiles(), "reviewer.md")
	os.WriteFile(filepath.Join(e.root, ".aw", "personas", "qa.md"), rev, 0o644) // defines reviewer, not qa
	b, _ = newTUIBackend(e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, ""))
	if _, err := b.Edit("persona", "qa"); err == nil || !strings.Contains(err.Error(), "qa.md") {
		t.Fatalf("a file named for another persona isn't overwritten: %v", err)
	}
	if after, _ := os.ReadFile(filepath.Join(e.root, ".aw", "personas", "qa.md")); string(after) != string(rev) {
		t.Fatal("qa.md was overwritten")
	}
	if _, err := b.Edit("persona", "nobody"); err == nil {
		t.Fatal("an unknown persona is an error")
	}
}

// C3 (cycle 19, D85/D86): aw tui reads the skin and [ui].
// Not parallel: aw tui sets the skin and the colours, which the whole package shares.
func TestTUISkinAndUI(t *testing.T) {
	e := initialised(t)
	cfg := filepath.Join(e.root, ".aw", "aw.toml")
	orig, _ := os.ReadFile(cfg)
	skin := filepath.Join(e.root, ".aw", "skin.yaml")
	os.WriteFile(skin, []byte("bdy: \"1\"\n"), 0o644)
	e.fails("", skin, "tui")
	if len(e.tuis) != 0 {
		t.Fatal("a broken skin started the TUI")
	}
	os.WriteFile(skin, []byte("body: \"1\"\n"), 0o644)
	os.WriteFile(cfg, append(append([]byte{}, orig...), []byte("\n[ui]\ndefault_view = \"nope\"\n")...), 0o644)
	e.fails("", "nope", "tui")
	os.WriteFile(cfg, append(append([]byte{}, orig...), []byte("\n[ui]\ndefault_view = \"tasks\"\n")...), 0o644)
	e.run("", "tui")
	if len(e.tuis) != 1 || !strings.HasPrefix(e.tuis[0].(*ui.App).Current(), "Tasks") {
		t.Fatalf("default view: %d models", len(e.tuis))
	}
}

// D152: the snapshot's endpoints: each running agent under its endpoint, who is busy, and the
// nudges the watcher is holding back.
func TestEndpointRows(t *testing.T) {
	t.Parallel()
	pi := "harnesses:\n  - runtime: pi\n    model: vllm-pi6/m\n"
	e := harnessProject(t, map[string]string{"lp": pi, "lq": pi, "cc": "harnesses:\n  - runtime: claude-code\n    model: claude-opus-5-5\n", "off": pi})
	dir := filepath.Join(e.root, "pi")
	os.MkdirAll(dir, 0o755)
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(`{"providers":{"vllm-pi6":{"baseUrl":"http://192.168.1.36:8000/v1"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	e.vars["PI_CODING_AGENT_DIR"] = dir
	e.path = []string{"pi", "claude"}
	e.run("", "up", "--no-watch")
	if err := e.tmux.Kill(tmux.SessionName("off")); err != nil { // a stopped agent has no endpoint
		t.Fatal(err)
	}
	e.run("lq", "status", "busy")
	state := `{"agents":{"lp":{"held":"vllm-pi6 is full (1 of 1 slots busy)"}}}`
	if err := os.WriteFile(filepath.Join(e.root, ".aw", "state", "watcher.json"), []byte(state), 0o644); err != nil {
		t.Fatal(err)
	}
	s := load(t, e.backend(""))
	if len(s.Endpoints) != 2 {
		t.Fatalf("endpoints: %+v", s.Endpoints)
	}
	if a := s.Endpoints[0]; a.Name != "anthropic" || a.Slots != 0 || a.Local || strings.Join(a.Agents, ",") != "cc" || len(a.Busy)+len(a.Held) != 0 {
		t.Errorf("anthropic: %+v", a)
	}
	if v := s.Endpoints[1]; v.Name != "vllm-pi6" || v.Slots != 1 || !v.Local || strings.Join(v.Agents, ",") != "lp,lq" ||
		strings.Join(v.Busy, ",") != "lq" || len(v.Held) != 1 || !strings.Contains(v.Held["lp"], "full") {
		t.Errorf("vllm-pi6: %+v", v)
	}
}

// D224: the panel's context goes by the window and the threshold the watcher uses.
func TestTUIBackendContext(t *testing.T) {
	t.Parallel()
	e := mainTeam(t)
	toml := filepath.Join(e.root, ".aw", "aw.toml")
	os.WriteFile(toml, append(mustRead(t, toml), []byte("\n[context_windows]\n\"claude-opus-5-5\" = 123456\n")...), 0o644)
	e.run("", "up")
	d := e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "")
	b, err := newTUIBackend(d)
	if err != nil {
		t.Fatal(err)
	}
	s, err := b.Load()
	if err != nil {
		t.Fatal(err)
	}
	w := b.p.watcher(d)
	if w.ContextWindow == nil || s.ContextHandoff == 0 || s.ContextHandoff != w.ContextHandoff {
		t.Fatalf("threshold %d, the watcher's %d", s.ContextHandoff, w.ContextHandoff)
	}
	running := 0
	for _, a := range s.Agents {
		if a.State == "running" {
			running++
			if a.ContextWindow == 0 || a.ContextWindow != w.ContextWindow(a.Name) {
				t.Errorf("%s (%s): window %d, the watcher's %d", a.Name, a.Model, a.ContextWindow, w.ContextWindow(a.Name))
			}
		} else if a.ContextWindow != 0 {
			t.Errorf("%s is %s and has a window", a.Name, a.State)
		}
	}
	if running == 0 {
		t.Error("nobody runs")
	}
}
