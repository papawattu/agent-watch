package persona

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const builderDoc = `---
name: builder
description: Implements tasks
runtime: claude-code
model: claude-sonnet-5-5
workspace: worktree
writes: ["**"]
readonly: false
mail:
  allow_from: [orchestrator, reviewer]
  default_to: orchestrator
capabilities: []
---
You are {{.Agent}} ({{.Persona}}) on {{.Project}}.
Branch {{.Branch}} in {{.Workspace}}.
{{.Roster}}
{{.MailProtocol}}
`

// P1
func TestParse(t *testing.T) {
	p, err := Parse([]byte(builderDoc))
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "builder" || p.Runtime != "claude-code" || p.Model != "claude-sonnet-5-5" ||
		p.Workspace != "worktree" || p.Readonly || strings.Join(p.Writes, ",") != "**" ||
		strings.Join(p.Mail.AllowFrom, ",") != "orchestrator,reviewer" || p.Mail.DefaultTo != "orchestrator" {
		t.Fatalf("fields: %+v", p)
	}
	if !strings.HasPrefix(p.Body, "You are {{.Agent}}") {
		t.Fatalf("body: %q", p.Body)
	}
}

// P2
func TestParseValidation(t *testing.T) {
	cases := map[string]string{
		"no frontmatter": "just text\n",
		"no name":        "---\ndescription: x\n---\nbody\n",
		"bad workspace":  "---\nname: x\nworkspace: cloud\n---\nbody\n",
		"unterminated":   "---\nname: x\n",
	}
	for name, doc := range cases {
		if _, err := Parse([]byte(doc)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
	p, err := Parse([]byte("---\nname: x\n---\nbody\n"))
	if err != nil || p.Runtime != "claude-code" || p.Workspace != "main" {
		t.Fatalf("defaults: %+v %v", p, err)
	}
}

// P6
func TestParseRejectsBadNames(t *testing.T) {
	for _, n := range []string{"a/b", ".x", "human"} {
		_, err := Parse([]byte("---\nname: " + n + "\n---\nbody\n"))
		if err == nil || !strings.Contains(err.Error(), "invalid name") {
			t.Errorf("name %q: want 'invalid name' error, got %v", n, err)
		}
	}
}

// P3
func TestBuiltins(t *testing.T) {
	ps, err := Builtins()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for n, p := range ps {
		got = append(got, n)
		if !strings.Contains(p.Body, "{{.MailProtocol}}") || !strings.Contains(p.Body, "{{.Roster}}") {
			t.Errorf("%s: body must include {{.MailProtocol}} and {{.Roster}}", n)
		}
		if p.Description == "" {
			t.Errorf("%s: missing description", n)
		}
	}
	sort.Strings(got)
	want := "architect,builder,coach,devops,orchestrator,product-owner,qa,reviewer" // coach: D203
	if strings.Join(got, ",") != want {
		t.Fatalf("builtins = %v, want %s", got, want)
	}
}

// P4
func TestBuiltinPolicy(t *testing.T) {
	ps, err := Builtins()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"reviewer", "orchestrator"} {
		if !ps[n].Readonly {
			t.Errorf("%s should be readonly", n)
		}
	}
	// The product owner commits its own specs and docs, so it needs write tools,
	// but only under docs/.
	if ps["product-owner"].Readonly {
		t.Errorf("product-owner should not be readonly")
	}
	if got := strings.Join(ps["product-owner"].Writes, ","); got != "docs/**" {
		t.Errorf("product-owner writes = %s", got)
	}
	if got := strings.Join(ps["qa"].Writes, ","); got != "tests/e2e/**,tests/integration/**,qa/**" {
		t.Errorf("qa writes = %s", got)
	}
	for n, p := range ps {
		if p.Has("merge") != (n == "devops") {
			t.Errorf("%s: merge capability = %v", n, p.Has("merge"))
		}
		if p.Has("task.manage") != (n == "orchestrator") {
			t.Errorf("%s: task.manage = %v", n, p.Has("task.manage"))
		}
		if p.Has("task.report") != (n == "qa" || n == "product-owner") {
			t.Errorf("%s: task.report = %v", n, p.Has("task.report"))
		}
		wantWT := n == "builder" || n == "reviewer" || n == "qa"
		if (p.Workspace == "worktree") != wantWT {
			t.Errorf("%s: workspace = %s", n, p.Workspace)
		}
	}
}

// P5
func TestRender(t *testing.T) {
	p, _ := Parse([]byte(builderDoc))
	out, err := p.Render(Vars{Agent: "builder-1", Persona: "builder", Project: "acme", Branch: "aw/builder-1/base",
		Workspace: "/w/b1", Roster: "ROSTER", MailProtocol: "PROTOCOL"})
	if err != nil {
		t.Fatal(err)
	}
	want := "You are builder-1 (builder) on acme.\nBranch aw/builder-1/base in /w/b1.\nROSTER\nPROTOCOL\n"
	if out != want {
		t.Fatalf("render:\n%q\nwant\n%q", out, want)
	}
}

// P8
func TestRenderUnknownFieldFails(t *testing.T) {
	p, _ := Parse([]byte("---\nname: x\n---\nhello {{.Nope}}\n"))
	if _, err := p.Render(Vars{}); err == nil || !strings.Contains(err.Error(), "Nope") {
		t.Fatalf("unknown template field should fail naming it, got %v", err)
	}
}

// P7 + P9
func TestLoadOverridesAndAdds(t *testing.T) {
	dir := t.TempDir()
	write := func(name, doc string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("qa.md", "---\nname: qa\ndescription: custom qa\nmodel: m-x\n---\n{{.Roster}}{{.MailProtocol}}\n")
	write("security.md", "---\nname: security\ndescription: sec\n---\n{{.Roster}}{{.MailProtocol}}\n")
	write("notes.txt", "ignored, not .md")
	ps, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if ps["qa"].Description != "custom qa" || ps["security"] == nil || ps["builder"] == nil || len(ps) != 9 {
		t.Fatalf("load result: %d personas, qa=%+v", len(ps), ps["qa"])
	}

	write("broken.md", "no frontmatter")
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "broken.md") {
		t.Fatalf("expected error naming broken.md, got %v", err)
	}

	if ps, err := Load(filepath.Join(dir, "missing")); err != nil || len(ps) != 8 {
		t.Fatalf("missing dir should give builtins: %d %v", len(ps), err)
	}
}

// H1: an ordered harness list; the legacy pair is a one-entry list; both forms is an error.
func TestHarnesses(t *testing.T) {
	p, err := Parse([]byte("---\nname: b\nharnesses:\n  - runtime: pi\n    model: vllm/qwen3.8-27b\n  - runtime: claude-code\n    model: claude-sonnet-5-5\n---\nbody\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Harnesses) != 2 || p.Harnesses[0] != (Harness{"pi", "vllm/qwen3.8-27b"}) || p.Harnesses[1] != (Harness{"claude-code", "claude-sonnet-5-5"}) {
		t.Fatalf("harnesses: %+v", p.Harnesses)
	}
	if p.Runtime != "pi" || p.Model != "vllm/qwen3.8-27b" {
		t.Fatalf("Runtime/Model must be the first entry: %q %q", p.Runtime, p.Model)
	}
	legacy, err := Parse([]byte(builderDoc))
	if err != nil || len(legacy.Harnesses) != 1 || legacy.Harnesses[0] != (Harness{"claude-code", "claude-sonnet-5-5"}) {
		t.Fatalf("legacy pair: %+v %v", legacy, err)
	}
	bare, err := Parse([]byte("---\nname: x\n---\nbody\n"))
	if err != nil || len(bare.Harnesses) != 1 || bare.Harnesses[0] != (Harness{Runtime: "claude-code"}) {
		t.Fatalf("default: %+v %v", bare, err)
	}
	for name, c := range map[string]struct{ doc, mention string }{
		"both runtime": {"---\nname: x\nruntime: pi\nharnesses:\n  - runtime: pi\n---\nb\n", "harnesses and runtime/model"},
		"both model":   {"---\nname: x\nmodel: m\nharnesses:\n  - runtime: pi\n---\nb\n", "harnesses and runtime/model"},
		"empty list":   {"---\nname: x\nharnesses: []\n---\nb\n", "harnesses is empty"},
		"no runtime":   {"---\nname: x\nharnesses:\n  - model: m\n---\nb\n", "harnesses[0] has no runtime"},
	} {
		if _, err := Parse([]byte(c.doc)); err == nil || !strings.Contains(err.Error(), c.mention) {
			t.Errorf("%s: want error mentioning %q, got %v", name, c.mention, err)
		}
	}
}

// H2: mcp absent, [] and a list stay distinct; tools parse.
func TestMCPAndTools(t *testing.T) {
	parse := func(front string) *Persona {
		t.Helper()
		p, err := Parse([]byte("---\nname: x\n" + front + "---\nbody\n"))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := parse(""); p.MCP != nil {
		t.Fatalf("absent mcp must be nil: %v", *p.MCP)
	}
	if p := parse("mcp: []\n"); p.MCP == nil || len(*p.MCP) != 0 {
		t.Fatalf("mcp: [] must be an empty, non-nil list: %v", p.MCP)
	}
	if p := parse("mcp: [honcho, github]\n"); p.MCP == nil || strings.Join(*p.MCP, ",") != "honcho,github" {
		t.Fatalf("mcp list: %v", p.MCP)
	}
	p := parse("tools:\n  allow: [read, bash]\n  deny: [web]\n")
	if strings.Join(p.Tools.Allow, ",") != "read,bash" || strings.Join(p.Tools.Deny, ",") != "web" {
		t.Fatalf("tools: %+v", p.Tools)
	}
}

// K6 (cycle 13, D49): kickoff is absent, a template, or "" (off); a bad template fails at load.
func TestKickoff(t *testing.T) {
	doc := func(line string) []byte {
		return []byte(strings.Replace(builderDoc, "capabilities: []\n", "capabilities: []\n"+line+"\n", 1))
	}
	p, err := Parse([]byte(builderDoc))
	if err != nil || p.Kickoff != nil {
		t.Fatalf("absent: want nil, got %v (%v)", p.Kickoff, err)
	}
	if p, err = Parse(doc(`kickoff: ""`)); err != nil || p.Kickoff == nil || *p.Kickoff != "" {
		t.Fatalf(`kickoff "": want empty, got %v (%v)`, p.Kickoff, err)
	}
	if p, err = Parse(doc(`kickoff: "Hi {{.Agent}}, start with T-1"`)); err != nil {
		t.Fatal(err)
	}
	if got, err := p.RenderKickoff(Vars{Agent: "builder-2"}); err != nil || got != "Hi builder-2, start with T-1" {
		t.Fatalf("render: %q, %v", got, err)
	}
	if _, err := Parse(doc(`kickoff: "{{.Nope}}"`)); err == nil || !strings.Contains(err.Error(), "kickoff") {
		t.Fatalf("unknown field: want error naming kickoff, got %v", err)
	}
}

// S6 (cycle 14, D60): skills is absent (the agent-watch skill), [] (none) or a list of known names.
func TestSkills(t *testing.T) {
	doc := func(line string) []byte {
		return []byte(strings.Replace(builderDoc, "capabilities: []\n", "capabilities: []\n"+line+"\n", 1))
	}
	for line, want := range map[string]bool{"": true, "skills: []": false, "skills: [agent-watch]": true} {
		p, err := Parse(doc(line))
		if err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		if p.HasSkill() != want {
			t.Errorf("%q: HasSkill = %v, want %v", line, p.HasSkill(), want)
		}
	}
	if _, err := Parse(doc("skills: [agent-watch, nope]")); err == nil || !strings.Contains(err.Error(), `"nope"`) {
		t.Fatalf("unknown skill: want error naming nope, got %v", err)
	}
}

// D203: the coach reads and files lessons; it has no capability and may write nothing.
func TestCoachPersona(t *testing.T) {
	ps, err := Builtins()
	if err != nil {
		t.Fatal(err)
	}
	c := ps["coach"]
	if c == nil || len(c.Capabilities) != 0 || !c.Readonly || len(c.Writes) != 0 || c.Model != "claude-sonnet-5-5" {
		t.Fatalf("coach: %+v", c)
	}
	for _, want := range []string{"aw lesson new --target", "aw lessons read", "aw lesson list", "never change anything yourself", "Accept or reject lessons: only the human can"} {
		if !strings.Contains(c.Body, want) {
			t.Errorf("coach.md lacks %q", want)
		}
	}
}

// D212: edit_notes is off unless a persona asks for it, built-in ones included.
func TestEditNotes(t *testing.T) {
	p, err := Parse([]byte("---\nname: x\nreadonly: true\nedit_notes: true\n---\nbody\n"))
	if err != nil || !p.EditNotes || !p.Readonly {
		t.Fatalf("%v %+v", err, p)
	}
	ps, err := Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for n, p := range ps {
		if p.EditNotes {
			t.Errorf("%s has it by default", n)
		}
	}
}
