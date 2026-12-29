package agent

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/config"
	"agent-watch/internal/persona"
	"agent-watch/internal/tmux"
	"agent-watch/internal/tmux/tmuxtest"
)

func setup(t *testing.T, team string) (*Manager, *tmuxtest.Fake) {
	t.Helper()
	ps, err := persona.Builtins()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Parse([]byte("[settings]\nproject = \"acme\"\n"+team), ps)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	f := tmuxtest.New()
	return &Manager{Root: root, Home: filepath.Join(root, ".aw"), Config: cfg, Tmux: f, AwBin: "/bin/aw"}, f
}

const mainOnlyTeam = "[team]\norchestrator = 1\narchitect = 1\n"

// G1 + G2 + W3
func TestSpawnRendersPromptAndStartsSession(t *testing.T) {
	m, f := setup(t, mainOnlyTeam)
	if err := m.Spawn("orchestrator"); err != nil {
		t.Fatal(err)
	}
	prompt, err := os.ReadFile(filepath.Join(m.Home, "prompts", "orchestrator.md"))
	if err != nil {
		t.Fatal(err)
	}
	p := string(prompt)
	for _, want := range []string{"You are orchestrator", "acme", "architect (architect)", "orchestrator (orchestrator, you)", "## How this team works"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt missing %q", want)
		}
	}
	if strings.Contains(p, "{{") {
		t.Error("prompt has unrendered template markers")
	}
	if len(f.Created) != 1 {
		t.Fatalf("created %d sessions", len(f.Created))
	}
	c := f.Created[0]
	if c.Name != "aw-orchestrator" || c.Dir != m.Root || c.Env["AW_AGENT"] != "orchestrator" ||
		c.Env["AW_PERSONA"] != "orchestrator" || c.Env["AW_HOME"] != m.Home {
		t.Fatalf("session: %+v", c)
	}
	if !strings.Contains(c.Cmd, "--disallowedTools") || !strings.Contains(c.Cmd, filepath.Join(m.Home, "prompts", "orchestrator.md")) {
		t.Fatalf("cmd: %s", c.Cmd)
	}
	if _, err := os.Stat(filepath.Join(m.Home, "state", "orchestrator.settings.json")); err != nil {
		t.Fatalf("settings file: %v", err)
	}
}

// W3 with cwd override
func TestMainWorkspaceUsesAgentCwd(t *testing.T) {
	m, f := setup(t, "[[agent]]\nname = \"ops\"\npersona = \"devops\"\ncwd = \"infra\"\n")
	os.MkdirAll(filepath.Join(m.Root, "infra"), 0o755)
	if err := m.Spawn("ops"); err != nil {
		t.Fatal(err)
	}
	if f.Created[0].Dir != filepath.Join(m.Root, "infra") {
		t.Fatalf("dir = %s", f.Created[0].Dir)
	}
}

// G3 + G3b
func TestSpawnRunningAndDead(t *testing.T) {
	m, f := setup(t, mainOnlyTeam)
	if err := m.Spawn("architect"); err != nil {
		t.Fatal(err)
	}
	if err := m.Spawn("architect"); !errors.Is(err, ErrRunning) {
		t.Fatalf("want ErrRunning, got %v", err)
	}
	f.Sessions["aw-architect"].Dead = true
	if err := m.Spawn("architect"); err != nil {
		t.Fatalf("dead session should be replaced: %v", err)
	}
	if len(f.Killed) != 1 || len(f.Created) != 2 {
		t.Fatalf("killed %v created %d", f.Killed, len(f.Created))
	}
}

// D247: every variable an agent gets is in EnvKeys, so the human's shell can be kept free of them.
func TestEnvKeys(t *testing.T) {
	m, f := setup(t, mainOnlyTeam)
	sh := *m.Config.Agents[0].Persona // one of them on the shell runtime, which sets variables of its own
	sh.Runtime, sh.Harnesses = "shell", []persona.Harness{{Runtime: "shell"}}
	m.Config.Agents[0].Persona = &sh
	if _, err := m.Up(); err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, c := range f.Created {
		seen += len(c.Env)
		for k := range c.Env {
			if !slices.Contains(EnvKeys, k) {
				t.Errorf("%s gets %s, which isn't in EnvKeys", c.Name, k)
			}
		}
	}
	if seen < 7 { // 3 for the one, and 2 more for the shell runtime
		t.Fatalf("only %d variables seen", seen)
	}
}

// G7
func TestSpawnUnknownAgent(t *testing.T) {
	m, f := setup(t, mainOnlyTeam)
	if err := m.Spawn("ghost"); err == nil || !strings.Contains(err.Error(), "ghost") {
		t.Fatalf("want error naming ghost, got %v", err)
	}
	if len(f.Created) != 0 {
		t.Fatal("tmux should not be called")
	}
}

// G4
func TestUpAndDown(t *testing.T) {
	m, f := setup(t, mainOnlyTeam)
	if err := m.Spawn("architect"); err != nil {
		t.Fatal(err)
	}
	f.Sessions["user-session"] = &tmux.Session{Name: "user-session"}
	started, err := m.Up()
	if err != nil || strings.Join(started, ",") != "orchestrator" {
		t.Fatalf("Up started %v, %v", started, err)
	}
	stopped, err := m.Down()
	if err != nil || strings.Join(stopped, ",") != "architect,orchestrator" {
		t.Fatalf("Down stopped %v, %v", stopped, err)
	}
	if !f.HasSession("user-session") {
		t.Fatal("Down must not kill non-aw sessions")
	}
}

// G5
func TestStatus(t *testing.T) {
	m, f := setup(t, mainOnlyTeam)
	for _, a := range []string{"architect", "orchestrator"} {
		if err := m.Spawn(a); err != nil {
			t.Fatalf("setup: Spawn(%s): %v", a, err)
		}
	}
	f.Sessions["aw-old-agent"] = &tmux.Session{Name: "aw-old-agent", Dead: true, ExitStatus: 1}
	f.Sessions["aw-orchestrator"].Dead = true
	f.Sessions["aw-orchestrator"].ExitStatus = 2

	st, err := m.Status()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Status{}
	for _, s := range st {
		got[s.Agent] = s
	}
	if got["architect"].State != Running || got["architect"].Persona != "architect" {
		t.Errorf("architect: %+v", got["architect"])
	}
	if got["orchestrator"].State != Exited || got["orchestrator"].ExitStatus != 2 {
		t.Errorf("orchestrator: %+v", got["orchestrator"])
	}
	if got["old-agent"].State != Orphan {
		t.Errorf("old-agent: %+v", got["old-agent"])
	}
	if len(st) != 3 {
		t.Errorf("want 3 statuses, got %+v", st)
	}

	m2, _ := setup(t, mainOnlyTeam)
	st2, _ := m2.Status()
	if len(st2) != 2 || st2[0].State != Stopped {
		t.Errorf("fresh team should be stopped: %+v", st2)
	}
}

// --- git worktrees (real git) ---

func gitRepo(t *testing.T, root string) {
	t.Helper()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "init"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
}

func needGit(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test (-short)")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	t.Parallel()
}

// W1
func TestWorktreeWorkspace(t *testing.T) {
	needGit(t)
	m, f := setup(t, "[team]\nbuilder = 1\n")
	gitRepo(t, m.Root)
	if err := m.Spawn("builder"); err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(m.Home, "worktrees", "builder")
	if f.Created[0].Dir != ws {
		t.Fatalf("dir = %s, want %s", f.Created[0].Dir, ws)
	}
	out, err := exec.Command("git", "-C", ws, "branch", "--show-current").Output()
	if err != nil || strings.TrimSpace(string(out)) != "aw/builder/base" {
		t.Fatalf("branch: %q %v", out, err)
	}
	prompt, _ := os.ReadFile(filepath.Join(m.Home, "prompts", "builder.md"))
	if !strings.Contains(string(prompt), "aw/builder/base") || !strings.Contains(string(prompt), ws) {
		t.Errorf("prompt should mention branch and workspace")
	}
	// second spawn after kill reuses the worktree
	f.Kill("aw-builder")
	if err := m.Spawn("builder"); err != nil {
		t.Fatalf("respawn with existing worktree: %v", err)
	}
}

// W2
func TestWorktreeNeedsGit(t *testing.T) {
	needGit(t)
	m, _ := setup(t, "[team]\nbuilder = 1\n")
	if err := m.Spawn("builder"); err == nil || !strings.Contains(err.Error(), "git") {
		t.Fatalf("want git error, got %v", err)
	}
}

// G6: end to end with real tmux and the shell runtime.
func TestIntegrationShellAgent(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test (-short)")
	}
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	t.Parallel()
	ps, _ := persona.Builtins()
	sh := *ps["architect"]
	sh.Runtime, sh.Harnesses = "shell", []persona.Harness{{Runtime: "shell"}} // Harnesses is what starts (cycle 10)
	ps["architect"] = &sh
	cfg, err := config.Parse([]byte("[team]\narchitect = 1\n[[agent]]\nname = \"architect\"\ncmd = \"bash --norc --noprofile\"\n"), ps)
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 4)
	rand.Read(b)
	tc := tmux.New("aw-test-" + hex.EncodeToString(b))
	t.Cleanup(func() { exec.Command("tmux", "-L", tc.Socket, "kill-server").Run() })
	root := t.TempDir()
	// A fake aw binary: the agent must be able to run plain `aw` (G8, observed from inside the session).
	binDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(binDir, "aw"), []byte("#!/bin/sh\necho fake-aw-ran\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	m := &Manager{Root: root, Home: filepath.Join(root, ".aw"), Config: cfg, Tmux: tc, AwBin: filepath.Join(binDir, "aw")}

	if _, err := m.Up(); err != nil {
		t.Fatal(err)
	}
	if err := tc.SendText("aw-architect", "echo \"$AW_AGENT|$AW_PERSONA|$(head -c 30 $AW_PERSONA_PROMPT)\"; aw"); err != nil {
		t.Fatal(err)
	}
	want := []string{"architect|architect|You are architect", "fake-aw-ran"}
	var out string
	for i := 0; i < 50 && !(strings.Contains(out, want[0]) && strings.Contains(out, want[1])); i++ {
		time.Sleep(100 * time.Millisecond)
		out, _ = tc.Capture("aw-architect", 20, false)
	}
	for _, w := range want {
		if !strings.Contains(out, w) {
			t.Fatalf("pane output missing %q:\n%s", w, out)
		}
	}
	if stopped, err := m.Down(); err != nil || len(stopped) != 1 {
		t.Fatalf("Down: %v %v", stopped, err)
	}
}

// W4 (test-after, cycle 3b coverage review): missing cwd is a clear error; workspace "none" gets a scratch dir.
func TestWorkspaceEdgeCases(t *testing.T) {
	m, _ := setup(t, "[[agent]]\nname = \"ops\"\npersona = \"devops\"\ncwd = \"nope\"\n")
	if err := m.Spawn("ops"); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("want error naming missing cwd, got %v", err)
	}
	p, _ := persona.Parse([]byte("---\nname: scribe\nworkspace: none\n---\n{{.Workspace}}\n"))
	dir, err := m.Workspace(&config.Agent{Name: "scribe", Persona: p})
	if err != nil || dir != filepath.Join(m.Home, "scratch", "scribe") {
		t.Fatalf("none workspace: %s %v", dir, err)
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		t.Fatalf("scratch dir not created: %v", err)
	}
}

// G8 (found by smoke test): agents call plain `aw`, so the session PATH must include the aw binary's dir.
func TestSpawnPutsAwOnPath(t *testing.T) {
	m, f := setup(t, mainOnlyTeam)
	m.AwBin = "/opt/agent-watch/bin/aw"
	if err := m.Spawn("architect"); err != nil {
		t.Fatal(err)
	}
	// Not via the session env: tmux replaces PATH with the client's (see TestIntegrationShellAgent).
	if got := f.Created[0].Cmd; !strings.HasPrefix(got, `export PATH='/opt/agent-watch/bin':"$PATH"; claude `) {
		t.Fatalf("cmd = %q", got)
	}
}

// G9 (found by smoke test): hook status is per session, so spawning or stopping clears it.
func TestHookStatusLifecycle(t *testing.T) {
	m, _ := setup(t, mainOnlyTeam)
	if got := m.HookStatus("architect"); got != "" {
		t.Fatalf("fresh status = %q", got)
	}
	if err := m.SetHookStatus("architect", "busy"); err != nil {
		t.Fatal(err)
	}
	if got := m.HookStatus("architect"); got != "busy" {
		t.Fatalf("status = %q", got)
	}
	if err := m.SetHookStatus("architect", "dancing"); err == nil || !strings.Contains(err.Error(), "idle") {
		t.Fatalf("invalid status should list valid ones, got %v", err)
	}
	if err := m.Spawn("architect"); err != nil {
		t.Fatal(err)
	}
	if got := m.HookStatus("architect"); got != "" {
		t.Fatalf("status after spawn = %q, want cleared", got)
	}
	if err := m.SetHookStatus("architect", "idle"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Down(); err != nil {
		t.Fatal(err)
	}
	if got := m.HookStatus("architect"); got != "" {
		t.Fatalf("status after down = %q, want cleared", got)
	}
}

// W13b (lifecycle, rule 11): the watcher session is started once, replaced if it died, and stopped.
func TestWatcherSessionLifecycle(t *testing.T) {
	m, f := setup(t, mainOnlyTeam)
	if started, err := m.EnsureWatcher("aw watch"); err != nil || !started {
		t.Fatalf("first EnsureWatcher: %v %v", started, err)
	}
	if started, err := m.EnsureWatcher("aw watch"); err != nil || started {
		t.Fatalf("live watcher must not be restarted: %v %v", started, err)
	}
	f.Sessions["aw-watcher"].Dead = true
	if started, err := m.EnsureWatcher("aw watch"); err != nil || !started || f.Sessions["aw-watcher"].Dead {
		t.Fatalf("dead watcher should be replaced: %v %v", started, err)
	}
	if st, err := m.Status(); err != nil || len(st) != 2 {
		t.Fatalf("the watcher is not an agent or orphan: %+v %v", st, err)
	}
	if stopped, err := m.StopWatcher(); err != nil || !stopped || f.HasSession("aw-watcher") {
		t.Fatalf("StopWatcher: %v %v", stopped, err)
	}
	if stopped, err := m.StopWatcher(); err != nil || stopped {
		t.Fatalf("StopWatcher with none running: %v %v", stopped, err)
	}
}

// K1 (cycle 13, D46): each Spawn writes a new session id with the kickoff and restart lines.
func TestSpawnWritesSession(t *testing.T) {
	m, _ := setup(t, mainOnlyTeam)
	if err := m.Spawn("architect"); err != nil {
		t.Fatal(err)
	}
	s1, err := m.Session("architect")
	if err != nil {
		t.Fatal(err)
	}
	prompt := filepath.Join(m.Home, "prompts", "architect.md")
	for _, want := range []string{"architect", "acme", prompt, "aw task mine", "aw mail inbox"} {
		if !strings.Contains(s1.Kickoff, want) {
			t.Errorf("kickoff %q is missing %q", s1.Kickoff, want)
		}
	}
	if notes := filepath.Join(m.Home, "notes", "architect.md"); !strings.Contains(s1.Restart, notes) || !strings.Contains(s1.Restart, "restarted") {
		t.Errorf("restart line %q should say restarted and name %s", s1.Restart, notes)
	}
	if s1.ID == "" {
		t.Fatal("empty session id")
	}
	// The shell runtime types these lines into bash: an unbalanced quote would leave it waiting.
	if strings.ContainsAny(s1.Kickoff+s1.Restart, `'"`+"`") {
		t.Errorf("default lines must hold no quotes: %q / %q", s1.Kickoff, s1.Restart)
	}
	if err := m.Stop("architect"); err != nil {
		t.Fatal(err)
	}
	if err := m.Spawn("architect"); err != nil {
		t.Fatal(err)
	}
	if s2, _ := m.Session("architect"); s2.ID == s1.ID || s2.ID == "" {
		t.Fatalf("a new start needs a new id: %q then %q", s1.ID, s2.ID)
	}
	if s, err := m.Session("orchestrator"); err != nil || s.ID != "" {
		t.Fatalf("never started: want the zero session, got %+v, %v", s, err)
	}
}

// K6 (D49): kickoff "" turns off both lines; a template replaces the first-start line.
func TestSpawnSessionKickoffFromPersona(t *testing.T) {
	m, _ := setup(t, mainOnlyTeam)
	a, _ := m.Config.Agent("architect")
	off := ""
	a.Persona.Kickoff = &off
	if err := m.Spawn("architect"); err != nil {
		t.Fatal(err)
	}
	if s, _ := m.Session("architect"); s.ID == "" || s.Kickoff != "" || s.Restart != "" {
		t.Fatalf(`kickoff "": want an id and no lines, got %+v`, s)
	}
	o, _ := m.Config.Agent("orchestrator")
	custom := "Go, {{.Agent}} on {{.Project}}"
	o.Persona.Kickoff = &custom
	if err := m.Spawn("orchestrator"); err != nil {
		t.Fatal(err)
	}
	if s, _ := m.Session("orchestrator"); s.Kickoff != "Go, orchestrator on acme" || !strings.Contains(s.Restart, "restarted") {
		t.Fatalf("custom kickoff: %+v", s)
	}
}

// D50: the status stamp changes on every report, even with the same status.
func TestHookStatusStamp(t *testing.T) {
	m, _ := setup(t, mainOnlyTeam)
	if st, stamp := m.HookStatusStamp("architect"); st != "" || stamp != "" {
		t.Fatalf("no status yet: %q %q", st, stamp)
	}
	if err := m.SetHookStatus("architect", "idle"); err != nil {
		t.Fatal(err)
	}
	st1, s1 := m.HookStatusStamp("architect")
	if err := m.SetHookStatus("architect", "idle"); err != nil {
		t.Fatal(err)
	}
	st2, s2 := m.HookStatusStamp("architect")
	if st1 != "idle" || st2 != "idle" || s1 == "" || s1 == s2 {
		t.Fatalf("want idle twice with different stamps: %q %q / %q %q", st1, s1, st2, s2)
	}
}

// S7 (cycle 14, D57-D61): the skill is installed per agent under .aw/state, follows the
// persona's capabilities across restarts, and skills: [] inlines the how-to instead.
func TestSpawnInstallsSkill(t *testing.T) {
	m, f := setup(t, mainOnlyTeam)
	if err := m.Spawn("orchestrator"); err != nil {
		t.Fatal(err)
	}
	ref := func(name string) string {
		return filepath.Join(m.Home, "state", "orchestrator.plugin", "skills", "agent-watch", "references", name)
	}
	if _, err := os.Stat(ref("manage.md")); err != nil {
		t.Fatalf("orchestrator should get manage.md: %v", err)
	}
	if !strings.Contains(f.Created[0].Cmd, "--plugin-dir "+filepath.Join(m.Home, "state", "orchestrator.plugin")) {
		t.Fatalf("cmd: %s", f.Created[0].Cmd)
	}
	prompt, _ := os.ReadFile(filepath.Join(m.Home, "prompts", "orchestrator.md"))
	if !strings.Contains(string(prompt), "agent-watch skill") || strings.Contains(string(prompt), "aw mail send <to>") {
		t.Fatalf("with the skill the prompt keeps only the rules:\n%s", prompt)
	}
	if s, _ := m.Session("orchestrator"); !strings.Contains(s.Kickoff, "agent-watch skill") {
		t.Fatalf("kickoff should point at the skill: %q", s.Kickoff)
	}
	// Nothing outside .aw is written (no ~/.claude, no repo files).
	filepath.WalkDir(m.Root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !strings.HasPrefix(p, m.Home+string(filepath.Separator)) {
			t.Errorf("file outside .aw: %s", p)
		}
		return nil
	})

	// A restart after the persona loses task.manage drops manage.md (rule 11).
	o, _ := m.Config.Agent("orchestrator")
	o.Persona.Capabilities = nil
	if err := m.Stop("orchestrator"); err != nil {
		t.Fatal(err)
	}
	if err := m.Spawn("orchestrator"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ref("manage.md")); !os.IsNotExist(err) {
		t.Fatalf("stale manage.md should be gone: %v", err)
	}
	if _, err := os.Stat(ref("mail.md")); err != nil {
		t.Fatalf("mail.md should still be there: %v", err)
	}
}

func TestSpawnWithoutSkill(t *testing.T) {
	m, f := setup(t, mainOnlyTeam)
	a, _ := m.Config.Agent("architect")
	none := []string{}
	a.Persona.Skills = &none
	if err := m.Spawn("architect"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(f.Created[0].Cmd, "--plugin-dir") {
		t.Fatalf("skills: [] must add no flag: %s", f.Created[0].Cmd)
	}
	if _, err := os.Stat(filepath.Join(m.Home, "state", "architect.plugin")); !os.IsNotExist(err) {
		t.Fatalf("no plugin dir expected: %v", err)
	}
	prompt, _ := os.ReadFile(filepath.Join(m.Home, "prompts", "architect.md"))
	if !strings.Contains(string(prompt), "aw mail send <to>") || !strings.Contains(string(prompt), "## How this team works") {
		t.Fatalf("without the skill the prompt carries the how-to:\n%s", prompt)
	}
	if s, _ := m.Session("architect"); strings.Contains(s.Kickoff, "skill") {
		t.Fatalf("no skill, no mention: %q", s.Kickoff)
	}
}

// S1 (D69): every start gets a UUID, passed to the harness and logged in sessions.jsonl.
func TestSpawnLogsSessions(t *testing.T) {
	m, f := setup(t, mainOnlyTeam)
	uuid := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	var ids []string
	for i := 0; i < 2; i++ {
		if i > 0 {
			if err := m.Stop("orchestrator"); err != nil {
				t.Fatal(err)
			}
		}
		if err := m.Spawn("orchestrator"); err != nil {
			t.Fatal(err)
		}
		s, _ := m.Session("orchestrator")
		if !uuid.MatchString(s.ID) {
			t.Fatalf("session id %q isn't a UUIDv4", s.ID)
		}
		if cmd := f.Created[len(f.Created)-1].Cmd; !strings.Contains(cmd, "--session-id "+s.ID) {
			t.Fatalf("claude command lacks the id: %s", cmd)
		}
		ids = append(ids, s.ID)
	}
	recs, err := m.Sessions("orchestrator")
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 2 || recs[0].ID != ids[0] || recs[1].ID != ids[1] || recs[0].Runtime != "claude-code" || recs[0].Started.IsZero() {
		t.Fatalf("sessions log: %+v (ids %v)", recs, ids)
	}
	if recs, err := m.Sessions("architect"); err != nil || len(recs) != 0 {
		t.Fatalf("never started: %+v %v", recs, err)
	}
}

// S1: pi agents keep their sessions in one dir under .aw/state; the log records runtime and model.
func TestSpawnPiSessionDir(t *testing.T) {
	m, f, _ := harnessSetup(t, []string{"pi", "claude"}, map[string]string{"b": piFirst})
	if err := m.Spawn("b"); err != nil {
		t.Fatal(err)
	}
	cmd := f.Created[len(f.Created)-1].Cmd
	if !strings.Contains(cmd, "--session-dir "+filepath.Join(m.Home, "state", "b.sessions")) || strings.Contains(cmd, "--session-id") {
		t.Fatalf("pi command: %s", cmd)
	}
	recs, err := m.Sessions("b")
	if err != nil || len(recs) != 1 || recs[0].Runtime != "pi" || recs[0].Model != "vllm/qwen3.8-27b" {
		t.Fatalf("sessions: %+v %v", recs, err)
	}
}

const remoteTeam = mainOnlyTeam + "[[agent]]\nname = \"cox-builder-1\"\npersona = \"builder\"\nruntime = \"coxswain\"\n" +
	"[coxswain]\ncontext = \"kc\"\nrepo = \"http://gitea/x.git\"\ngit_remote = \"cox\"\nnamespaces = [\"aw\"]\n"

// R2 (cycle 24, D106)
func TestRemoteAgentHasNoSession(t *testing.T) {
	m, f := setup(t, remoteTeam)
	started, err := m.Up()
	if err != nil || strings.Join(started, ",") != "architect,orchestrator" || f.HasSession("aw-cox-builder-1") {
		t.Fatalf("Up: %v %v (sessions %v)", started, err, f.Sessions)
	}
	if err := m.Spawn("cox-builder-1"); !errors.Is(err, ErrRemote) {
		t.Fatalf("Spawn: %v", err)
	}
	if err := m.Restart("cox-builder-1"); !errors.Is(err, ErrRemote) {
		t.Fatalf("Restart: %v", err)
	}
	ss, err := m.Status()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]State{}
	for _, s := range ss {
		got[s.Agent] = s.State
	}
	if got["cox-builder-1"] != Remote || got["architect"] != Running || got["orchestrator"] != Running {
		t.Fatalf("status: %v", got)
	}
}

// R5 (D154): with [run], the installed skill tells the agent to send heavy commands to aw run.
func TestSpawnSkillRun(t *testing.T) {
	m, _ := setup(t, mainOnlyTeam+"[run]\nimage = \"golang:1.26\"\ncontext = \"c\"\nnamespace = \"n\"\nrepo = \"r\"\ngit_remote = \"o\"\n")
	if err := m.Spawn("orchestrator"); err != nil {
		t.Fatal(err)
	}
	s, _ := os.ReadFile(filepath.Join(m.Home, "state", "orchestrator.plugin", "skills", "agent-watch", "SKILL.md"))
	if !strings.Contains(string(s), "aw run -- make test-e2e") || !strings.Contains(string(s), "`golang:1.26`") {
		t.Fatalf("skill lacks aw run:\n%s", s)
	}
}

// D212: a persona's edit_notes lets its agent edit $AW_HOME/notes/<agent>.md; without it, a
// read-only agent has no Edit or Write at all.
func TestSpawnEditNotes(t *testing.T) {
	for _, on := range []bool{false, true} {
		m, f := setup(t, mainOnlyTeam)
		a, _ := m.Config.Agent("orchestrator")
		a.Persona.EditNotes = on
		if err := m.Spawn("orchestrator"); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(m.Home, "state", "orchestrator.settings.json"))
		if err != nil {
			t.Fatal(err)
		}
		guard := strings.Contains(string(raw), "edit-guard "+filepath.Join(m.Home, "notes", "orchestrator.md")+" ")
		if guard != on || strings.Contains(f.Created[0].Cmd, "--disallowedTools Edit,Write") == on {
			t.Fatalf("edit_notes %v: guard %v, %s\n%s", on, guard, f.Created[0].Cmd, raw)
		}
	}
}
