package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent-watch/internal/task"
	"agent-watch/internal/tmux"
)

// D135: aw harness shows, switches and clears an agent's harness; only the human may switch.
func TestHarnessCmd(t *testing.T) {
	t.Parallel()
	e := harnessProject(t, map[string]string{"pib": piThenClaude})
	e.path = []string{"pi", "claude"}
	e.run("", "up", "--no-watch")
	if out := e.run("", "harness", "pib"); !strings.Contains(out, "pib: pi vllm/qwen3.8-27b") {
		t.Fatalf("show: %s", out)
	}
	e.fails("pib", "only the human", "harness", "pib", "claude-code")
	e.fails("", "unknown runtime", "harness", "pib", "gpt-cli")
	if out := e.run("", "harness", "pib", "claude-code", "claude-opus-5-5"); !strings.Contains(out, "pib restarted on claude-code claude-opus-5-5") {
		t.Fatalf("switch: %s", out)
	}
	if out := e.run("", "harness", "pib"); !strings.Contains(out, "claude-code (switched) claude-opus-5-5") {
		t.Fatalf("show after switch: %s", out)
	}
	if out := e.run("", "who"); !strings.Contains(out, "claude-code (switched)") {
		t.Fatalf("who: %s", out)
	}
	if out := e.run("", "harness", "pib", "--clear"); !strings.Contains(out, "persona's harnesses") {
		t.Fatalf("clear: %s", out)
	}
	if out := e.run("", "harness", "pib"); !strings.Contains(out, "pib: pi vllm/qwen3.8-27b") {
		t.Fatalf("show after clear: %s", out)
	}
}

// D135: the TUI backend parses "<runtime> [model]" and "" (clear).
func TestParseHarness(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{"": "<nil>", "persona": "<nil>", "pi": "pi/", " claude-code  claude-opus-5-5 ": "claude-code/claude-opus-5-5"} {
		o, err := parseHarness(in)
		got := "<nil>"
		if o != nil {
			got = o.Runtime + "/" + o.Model
		}
		if err != nil || got != want {
			t.Errorf("%q: %s, %v; want %s", in, got, err, want)
		}
	}
	for _, bad := range []string{"gpt-cli", "pi a b"} {
		if _, err := parseHarness(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

// D136: --handoff needs the watcher for a running agent; with it, the switch waits, and aw harness
// says so.
func TestHarnessCmdHandoff(t *testing.T) {
	t.Parallel()
	e := harnessProject(t, map[string]string{"pib": piThenClaude})
	e.path = []string{"pi", "claude"}
	e.run("", "up", "--no-watch")
	e.fails("", "watcher isn't running", "harness", "pib", "claude-code", "--handoff")
	e.tmux.Sessions["aw-watcher"] = &tmux.Session{Name: "aw-watcher"}
	if out := e.run("", "harness", "pib", "claude-code", "--handoff"); !strings.Contains(out, "asked for a hand-off, then moved to claude-code") {
		t.Fatalf("handoff: %s", out)
	}
	if out := e.run("", "harness", "pib"); !strings.Contains(out, "pib: pi ") || !strings.Contains(out, "waiting for its hand-off to move it to claude-code") {
		t.Fatalf("show: %s", out)
	}
	if out := e.run("", "harness", "pib", "--clear"); !strings.Contains(out, "restarted") {
		t.Fatalf("clear now: %s", out)
	}
	if out := e.run("", "harness", "pib"); strings.Contains(out, "waiting") {
		t.Fatalf("a switch now left the pending one: %s", out)
	}
}

// D137: aw harness <agent> coxswain stops it and says which tasks carry over; it shows as
// switched; switching back is refused while a task is in progress there, then starts it.
func TestHarnessCmdCoxswain(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	home := filepath.Join(e.root, ".aw")
	os.WriteFile(filepath.Join(home, "aw.toml"), []byte("[team]\norchestrator = 1\n[coxswain]\ncontext = \"kc\"\n"+
		"namespaces = [\"aw-cox\"]\nrepo = \"https://example.invalid/r.git\"\ngit_remote = \"cox\"\n"), 0o644)
	e.fails("", "Loop template", "harness", "orchestrator", "coxswain")
	os.MkdirAll(filepath.Join(home, "loops"), 0o755)
	os.WriteFile(filepath.Join(home, "loops", "orchestrator.yaml"), []byte("spec: {}\n"), 0o644)
	e.fails("", "takes no model", "harness", "orchestrator", "coxswain", "big-model")
	e.run("", "up", "--no-watch")
	p := e.project()
	tk, err := p.Tasks.New(task.Human, task.Task{Title: "Plan it"})
	if err != nil {
		t.Fatal(err)
	}
	p.Tasks.Assign(task.Human, tk.ID, "orchestrator", "")
	if _, err := p.Tasks.Start("orchestrator", tk.ID, func(t *task.Task) error { t.Branch = "aw/orchestrator/T-1"; return nil }); err != nil {
		t.Fatal(err)
	}
	out := e.run("", "harness", "orchestrator", "coxswain")
	for _, want := range []string{"now runs on coxswain (its session was stopped)", "T-1 (in-progress, from aw/orchestrator/T-1) carry over as Loops",
		"once the watcher runs"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %s", want, out)
		}
	}
	if e.tmux.HasSession("aw-orchestrator") {
		t.Fatal("session still running")
	}
	if out := e.run("", "harness", "orchestrator"); !strings.Contains(out, "coxswain (switched)") {
		t.Fatalf("show: %s", out)
	}
	if out := e.run("", "who"); !strings.Contains(out, "coxswain (switched)") || strings.Contains(out, "(switched) (switched)") {
		t.Fatalf("who: %s", out)
	}
	e.fails("", "already runs on coxswain", "harness", "orchestrator", "coxswain")
	e.fails("", "T-1 in progress on coxswain", "harness", "orchestrator", "--clear")
	if _, err := p.Tasks.Block(task.Human, tk.ID, "parked"); err != nil {
		t.Fatal(err)
	}
	if out := e.run("", "harness", "orchestrator", "--clear"); !strings.Contains(out, "orchestrator started on its persona's harnesses") {
		t.Fatalf("back: %s", out)
	}
	if !e.tmux.HasSession("aw-orchestrator") {
		t.Fatal("not started")
	}
}

// D139: --save writes the switched harness into aw.toml as the agent's own, drops the switch
// without restarting the agent, and restarts the watcher so it reads the new aw.toml.
func TestHarnessSave(t *testing.T) {
	t.Parallel()
	e := harnessProject(t, map[string]string{"pib": piThenClaude})
	e.path = []string{"pi", "claude"}
	e.run("", "up", "--no-watch")
	e.fails("", "isn't switched", "harness", "pib", "--save")
	e.run("", "harness", "pib", "claude-code", "claude-opus-5-5")
	e.fails("pib", "only the human", "harness", "pib", "--save")
	e.fails("", "takes only an agent", "harness", "pib", "pi", "--save")

	e.tmux.Sessions["aw-watcher"] = &tmux.Session{Name: "aw-watcher"}
	e.run("", "harness", "pib", "pi", "--handoff")
	e.fails("", "waiting for its hand-off", "harness", "pib", "--save")
	e.run("", "harness", "pib", "claude-code", "claude-opus-5-5") // supersedes the pending switch

	killed, created := len(e.tmux.Killed), len(e.tmux.Created)
	out := e.run("", "harness", "pib", "--save")
	for _, want := range []string{"saved pib's harness to aw.toml: claude-code claude-opus-5-5", "watcher restarted"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %s", want, out)
		}
	}
	if got := e.tmux.Killed[killed:]; len(got) != 1 || got[0] != "aw-watcher" {
		t.Fatalf("killed %v, want only the watcher", got)
	}
	if got := len(e.tmux.Created) - created; got != 1 || !e.tmux.HasSession("aw-watcher") || !e.tmux.HasSession("aw-pib") {
		t.Fatalf("created %d; watcher %v pib %v", got, e.tmux.HasSession("aw-watcher"), e.tmux.HasSession("aw-pib"))
	}
	toml, _ := os.ReadFile(filepath.Join(e.root, ".aw", "aw.toml"))
	if !strings.Contains(string(toml), "[[agent]]\nname    = \"pib\"\nruntime = \"claude-code\"\nmodel   = \"claude-opus-5-5\"\n") {
		t.Fatalf("aw.toml:\n%s", toml)
	}
	if out := e.run("", "harness", "pib"); !strings.Contains(out, "pib: claude-code claude-opus-5-5") || strings.Contains(out, "switched") {
		t.Fatalf("show after save: %s", out)
	}
	e.fails("", "isn't switched", "harness", "pib", "--save")
}

// #28: an agent whose block carries a template can be saved to a local runtime. Config refuses
// a template with a local runtime, so the save comments the template line out instead of leaving
// it to break aw.toml — and the agent shows no longer switched.
func TestHarnessSaveTemplate(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	home := filepath.Join(e.root, ".aw")
	doc := "---\nname: pib\nworkspace: main\nmodel: claude-opus-5-5\n---\nYou are {{.Agent}}.\n"
	if err := os.WriteFile(filepath.Join(home, "personas", "pib.md"), []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(home, "aw.toml"), []byte("[[agent]]\nname    = \"pib\"\npersona = \"pib\"\nruntime = \"coxswain\"\ntemplate = \"builder\"\n\n[coxswain]\ncontext = \"kc\"\nnamespaces = [\"aw-cox\"]\nrepo = \"https://example.invalid/r.git\"\ngit_remote = \"cox\"\n"), 0o644)
	e.run("", "harness", "pib", "claude-code", "claude-opus-5-6") // back from coxswain: it starts as a local agent
	out := e.run("", "harness", "pib", "--save")
	for _, want := range []string{"saved pib's harness to aw.toml: claude-code claude-opus-5-6", "template line is commented out"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %s", want, out)
		}
	}
	toml, _ := os.ReadFile(filepath.Join(home, "aw.toml"))
	s := string(toml)
	if !strings.Contains(s, "# template = \"builder\"") || !strings.Contains(s, "runtime = \"claude-code\"") || !strings.Contains(s, "model   = \"claude-opus-5-6\"") {
		t.Fatalf("aw.toml:\n%s", s)
	}
	if strings.Contains(s, "\ntemplate = ") {
		t.Fatalf("template still live:\n%s", s)
	}
	if out := e.run("", "harness", "pib"); !strings.Contains(out, "pib: claude-code claude-opus-5-6") || strings.Contains(out, "switched") {
		t.Fatalf("show after save: %s", out)
	}
}

// D139: a switch to coxswain is saved as runtime = "coxswain"; the agent stays remote.
func TestHarnessSaveCoxswain(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	home := filepath.Join(e.root, ".aw")
	os.WriteFile(filepath.Join(home, "aw.toml"), []byte("[team]\norchestrator = 1\n[coxswain]\ncontext = \"kc\"\n"+
		"namespaces = [\"aw-cox\"]\nrepo = \"https://example.invalid/r.git\"\ngit_remote = \"cox\"\n"), 0o644)
	os.MkdirAll(filepath.Join(home, "loops"), 0o755)
	os.WriteFile(filepath.Join(home, "loops", "orchestrator.yaml"), []byte("spec: {}\n"), 0o644)
	e.run("", "harness", "orchestrator", "coxswain")
	if out := e.run("", "harness", "orchestrator", "--save"); !strings.Contains(out, "saved orchestrator's harness to aw.toml: coxswain") || strings.Contains(out, "watcher") {
		t.Fatalf("save: %s", out)
	}
	if out := e.run("", "harness", "orchestrator"); !strings.Contains(out, "orchestrator: coxswain: its tasks run as Loops") {
		t.Fatalf("show: %s", out)
	}
	if out := e.run("", "who"); !strings.Contains(out, "remote") || strings.Contains(out, "switched") {
		t.Fatalf("who: %s", out)
	}
}
