package config

import (
	"strings"
	"testing"

	"agent-watch/internal/persona"
)

func pickyPersonas(t *testing.T) map[string]*persona.Persona {
	t.Helper()
	ps := personas(t)
	two, err := persona.Parse([]byte("---\nname: picky\nharnesses:\n  - runtime: pi\n    model: vllm/q\n  - runtime: claude-code\n    model: claude-sonnet-5-5\n---\nb\n"))
	if err != nil {
		t.Fatal(err)
	}
	ps["picky"] = two
	return ps
}

// G1 (D139): an agent's own local runtime pins it to that one harness; its persona's other agents
// keep the persona's harnesses.
func TestAgentLocalRuntime(t *testing.T) {
	ps := pickyPersonas(t)
	c, err := Parse([]byte("[team]\npicky = 2\n[[agent]]\nname = \"picky-2\"\nruntime = \"claude-code\"\n"), ps)
	if err != nil {
		t.Fatal(err)
	}
	one, _ := c.Agent("picky-1")
	two, _ := c.Agent("picky-2")
	if len(one.Persona.Harnesses) != 2 {
		t.Fatalf("picky-1 lost its persona's harnesses: %+v", one.Persona.Harnesses)
	}
	if h := two.Persona.Harnesses; len(h) != 1 || h[0].Runtime != "claude-code" || h[0].Model != "claude-sonnet-5-5" || two.Model != "claude-sonnet-5-5" {
		t.Fatalf("picky-2: %+v model %q", h, two.Model)
	}
	if two.Remote() {
		t.Fatal("a local runtime made it remote")
	}
	c, err = Parse([]byte("[team]\npicky = 1\n[[agent]]\nname = \"picky\"\nruntime = \"pi\"\nmodel = \"vllm/big\"\n"), ps)
	if err != nil {
		t.Fatalf("model with a pinned runtime: %v", err)
	}
	if a, _ := c.Agent("picky"); a.Persona.Harnesses[0].Model != "vllm/big" || a.Model != "vllm/big" {
		t.Fatalf("model: %+v %q", a.Persona.Harnesses, a.Model)
	}
	for doc, want := range map[string]string{
		"runtime = \"gpt-cli\"\n":                    "unknown runtime",
		"runtime = \"pi\"\ntemplate = \"builder\"\n": "template is for runtime coxswain",
	} {
		if _, err := Parse([]byte("[team]\npicky = 1\n[[agent]]\nname = \"picky\"\n"+doc), ps); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: want %q, got %v", doc, want, err)
		}
	}
}

const savedDoc = `# team config
[team]
builder = 2   # two builders

# a remote builder
[[agent]]
name    = "builder-2"
persona = "builder"
runtime = "coxswain"        # template: .aw/loops/builder.yaml

# the reviewer's own model
[[agent]]
name  = 'reviewer'
model = "claude-opus-5-5"

[coxswain]
context = "kc"
`

// G2 (D139): the edit changes only the agent's block, keeping comments and other blocks.
func TestSetAgentHarness(t *testing.T) {
	cases := []struct {
		name, rt, model string
		want, lacks     []string
	}{
		{"builder-2", "pi", "vllm/q",
			[]string{"persona = \"builder\"\nruntime = \"pi\"\nmodel   = \"vllm/q\"\n\n# the reviewer's own model"},
			[]string{"coxswain\"", "# template"}},
		{"reviewer", "claude-code", "claude-sonnet-5-5",
			[]string{"name  = 'reviewer'\nmodel = \"claude-sonnet-5-5\"\nruntime = \"claude-code\"\n"},
			[]string{"claude-opus-5-5"}},
		{"reviewer", "coxswain", "",
			[]string{"model = \"claude-opus-5-5\"\nruntime = \"coxswain\""}, nil},
		{"builder-1", "coxswain", "",
			[]string{"context = \"kc\"\n\n# builder-1's harness, saved with aw harness --save (D139).\n[[agent]]\nname    = \"builder-1\"\nruntime = \"coxswain\"\n"},
			[]string{"builder-1\"\nmodel"}},
	}
	for _, c := range cases {
		out, err := SetAgentHarness([]byte(savedDoc), c.name, c.rt, c.model)
		if err != nil {
			t.Fatal(err)
		}
		s := string(out)
		for _, w := range c.want {
			if !strings.Contains(s, w) {
				t.Errorf("%s %s: missing %q in:\n%s", c.name, c.rt, w, s)
			}
		}
		for _, l := range c.lacks {
			if strings.Contains(s, l) {
				t.Errorf("%s %s: still has %q in:\n%s", c.name, c.rt, l, s)
			}
		}
		for _, keep := range []string{"# team config", "builder = 2   # two builders", "# a remote builder", "[coxswain]"} {
			if !strings.Contains(s, keep) {
				t.Errorf("%s %s: lost %q", c.name, c.rt, keep)
			}
		}
	}
	// A local runtime with no model drops the block's model, so the persona's applies.
	out, _ := SetAgentHarness([]byte(savedDoc), "reviewer", "claude-code", "")
	if strings.Contains(string(out), "model =") {
		t.Fatalf("model kept:\n%s", out)
	}
}
