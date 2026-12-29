package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent-watch/internal/mail"
	"agent-watch/internal/tmux"
)

// harnessProject replaces the team with personas written as files, all in the main checkout.
func harnessProject(t *testing.T, fronts map[string]string) *env {
	t.Helper()
	e := initialised(t)
	home := filepath.Join(e.root, ".aw")
	team := "[team]\n"
	for name, front := range fronts {
		doc := "---\nname: " + name + "\nworkspace: main\n" + front + "---\nYou are {{.Agent}}.\n"
		if err := os.WriteFile(filepath.Join(home, "personas", name+".md"), []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
		team += name + " = 1\n"
	}
	if err := os.WriteFile(filepath.Join(home, "aw.toml"), []byte(team), 0o644); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(home, "mcp.json"), []byte(`{"mcpServers":{"honcho":{"command":"honcho-mcp"}}}`), 0o644)
	return e
}

const piThenClaude = "harnesses:\n  - runtime: pi\n    model: vllm/qwen3.8-27b\n  - runtime: claude-code\n    model: claude-sonnet-5-5\n"

func (e *env) project() *project {
	e.t.Helper()
	var out, errb bytes.Buffer
	p, err := e.deps("", &out, &errb, "").load()
	if err != nil {
		e.t.Fatal(err)
	}
	return p
}

// C5 (D30): a fallback start leaves exactly one status mail from the watcher for the human.
func TestFallbackMailsHuman(t *testing.T) {
	t.Parallel()
	e := harnessProject(t, map[string]string{"pib": piThenClaude})
	e.path = []string{"claude"}
	e.run("", "up", "--no-watch")
	got, err := e.project().Store.List(mail.Human, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("want one mail, got %d", len(got))
	}
	m := got[0].Message
	if m.From != mail.Watcher || m.Kind != "status" || !strings.Contains(m.Subject, "pib") || !strings.Contains(m.Subject+m.Body, "pi") {
		t.Fatalf("mail: %+v", m)
	}
}

// C4 (D34): aw up starts what it can and fails naming the broken agent and server.
func TestUpKeepsGoing(t *testing.T) {
	t.Parallel()
	e := harnessProject(t, map[string]string{"bad": "mcp: [nope]\n", "good": "mcp: [honcho]\n"})
	out, err := e.runIn("", "", "up", "--no-watch")
	if err == nil || !strings.Contains(err.Error(), "bad") || !strings.Contains(err.Error(), `"nope"`) {
		t.Fatalf("want error naming bad and nope, got %v", err)
	}
	if !strings.Contains(out, "started: good") || !e.tmux.HasSession(tmux.SessionName("good")) || e.tmux.HasSession(tmux.SessionName("bad")) {
		t.Fatalf("out %q", out)
	}
}

// D1 (AC 13): aw who shows the effective runtime, model, MCP and tools.
func TestWhoShowsHarness(t *testing.T) {
	t.Parallel()
	e := harnessProject(t, map[string]string{
		"pib":  piThenClaude + "mcp: []\ntools:\n  deny: [bash]\n",
		"rev":  "model: claude-opus-5-5\nreadonly: true\nmcp: [honcho]\n",
		"plan": "tools:\n  allow: [read]\n",
		"lost": "runtime: gpt-cli\n", // no usable harness: RUNTIME none (rule 24, kept)
	})
	e.path = []string{"claude"}
	e.run("", "up", "--no-watch", "pib")
	out := e.run("", "who")
	for _, want := range []string{"RUNTIME", "MODEL", "MCP", "TOOLS", "claude-code (fallback)", "claude-sonnet-5-5", "none", "deny bash",
		"claude-opus-5-5", "honcho", "deny edit,write,notebook", "allow read", "default"} {
		if !strings.Contains(out, want) {
			t.Errorf("who missing %q:\n%s", want, out)
		}
	}
	var rows []struct {
		Name, Runtime, Model string
		Fallback             bool
		Skipped              []struct{ Runtime, Reason string }
		MCP                  *[]string
		Tools                struct{ Allow, Deny []string }
	}
	if err := json.Unmarshal([]byte(e.run("", "who", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	by := map[string]int{}
	for i, r := range rows {
		by[r.Name] = i
	}
	pib, plan := rows[by["pib"]], rows[by["plan"]]
	if pib.Runtime != "claude-code" || !pib.Fallback || len(pib.Skipped) != 1 || pib.Skipped[0].Runtime != "pi" ||
		pib.MCP == nil || len(*pib.MCP) != 0 || strings.Join(pib.Tools.Deny, ",") != "bash" {
		t.Fatalf("pib json: %+v", pib)
	}
	if plan.MCP != nil || strings.Join(plan.Tools.Allow, ",") != "read" {
		t.Fatalf("plan json: %+v", plan)
	}
	// rev is stopped: it shows what would start now.
	if r := rows[by["rev"]]; r.Runtime != "claude-code" || r.Model != "claude-opus-5-5" {
		t.Fatalf("rev json: %+v", r)
	}
	if r := rows[by["lost"]]; r.Runtime != "none" {
		t.Fatalf("lost json: %+v", r)
	}
}

// D2 (AC 13): the TUI backend carries the runtime, and describe shows the whole harness.
func TestTUIShowsHarness(t *testing.T) {
	t.Parallel()
	e := harnessProject(t, map[string]string{"pib": piThenClaude + "mcp: [honcho]\nreadonly: true\n", "lost": "runtime: gpt-cli\n"})
	e.path = []string{"claude"}
	e.run("", "up", "--no-watch", "pib")
	b := e.backend("")
	if r := agentRow(t, load(t, b), "pib"); r.Runtime != "claude-code (fallback)" || r.Model != "claude-sonnet-5-5" {
		t.Fatalf("row: %+v", r)
	}
	d, err := b.Describe("agent", "pib")
	if err != nil {
		t.Fatal(err)
	}
	if d, _ := b.Describe("agent", "lost"); !strings.Contains(d, `Runtime: none (no usable harness: gpt-cli: unknown runtime "gpt-cli"`) {
		t.Errorf("describe of an agent with no usable harness:\n%s", d)
	}
	for _, want := range []string{"Runtime: claude-code (fallback)", `Skipped: pi ("pi" not found on PATH)`, "Model: claude-sonnet-5-5",
		"MCP: honcho", "Tools: deny edit,write,notebook"} {
		if !strings.Contains(d, want) {
			t.Errorf("describe missing %q:\n%s", want, d)
		}
	}
}

// C6 (rule 29): the pi home is $PI_CODING_AGENT_DIR, else ~/.pi/agent.
func TestPiHome(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.vars["HOME"] = "/home/u"
	if got := e.project().Manager.PiHome; got != "/home/u/.pi/agent" {
		t.Fatalf("default: %q", got)
	}
	e.vars["PI_CODING_AGENT_DIR"] = "/opt/pi-agent"
	if got := e.project().Manager.PiHome; got != "/opt/pi-agent" {
		t.Fatalf("env: %q", got)
	}
}

// P3 (D151): aw who shows the pool member an agent was given, and the pool.
func TestWhoShowsPool(t *testing.T) {
	t.Parallel()
	e := harnessProject(t, map[string]string{"b": "harnesses:\n  - runtime: pi\n    model: pool:qwen\n"})
	toml := filepath.Join(e.root, ".aw", "aw.toml")
	raw, err := os.ReadFile(toml)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(toml, append(raw, "[pools]\nqwen = [\"vllm-pi6/qwen3.8-27b\", \"vllm-pi8/qwen3.8-27b\"]\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	e.path = []string{"pi"}
	if out := e.run("", "who"); !strings.Contains(out, "vllm-pi6/qwen3.8-27b (pool qwen)") {
		t.Fatalf("who:\n%s", out)
	}
}
