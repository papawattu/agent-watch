package skill

import (
	"regexp"
	"sort"
	"strings"
	"testing"

	"agent-watch/internal/persona"
)

func caps(have ...string) func(string) bool {
	return func(c string) bool {
		for _, h := range have {
			if h == c {
				return true
			}
		}
		return false
	}
}

func render(t *testing.T, agent, p string, have ...string) map[string][]byte {
	t.Helper()
	fs, err := Render(persona.Vars{Agent: agent, Persona: p, Project: "acme"}, caps(have...))
	if err != nil {
		t.Fatal(err)
	}
	return fs
}

func names(fs map[string][]byte) []string {
	var out []string
	for n := range fs {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

var linkRE = regexp.MustCompile(`\]\((references/[a-z]+\.md)\)`)

// S1: each agent's copy holds only the references its capabilities can use, all linked.
func TestRender(t *testing.T) {
	cases := []struct {
		agent, persona string
		caps           []string
		want, not      []string
	}{
		{"builder-1", "builder", nil, []string{"references/mail.md", "references/tasks.md"},
			[]string{"references/merge.md", "references/manage.md", "references/review.md", "references/qa.md"}},
		{"devops", "devops", []string{"merge"}, []string{"references/merge.md"}, []string{"references/manage.md"}},
		{"orchestrator", "orchestrator", []string{"task.manage", "team.scale"}, []string{"references/manage.md"}, []string{"references/merge.md"}},
		{"qa", "qa", []string{"task.report", "qa"}, []string{"references/qa.md", "references/bugs.md"}, []string{"references/accept.md"}},
		{"reviewer", "reviewer", []string{"review"}, []string{"references/review.md"}, []string{"references/bugs.md"}},
		{"product-owner", "product-owner", []string{"task.report", "accept"}, []string{"references/accept.md", "references/bugs.md"}, []string{"references/qa.md"}},
	}
	for _, c := range cases {
		fs := render(t, c.agent, c.persona, c.caps...)
		for _, w := range append([]string{"SKILL.md"}, c.want...) {
			if fs[w] == nil {
				t.Errorf("%s: missing %s (have %v)", c.agent, w, names(fs))
			}
		}
		for _, n := range c.not {
			if fs[n] != nil {
				t.Errorf("%s: shouldn't have %s", c.agent, n)
			}
		}
		main := string(fs["SKILL.md"])
		if !strings.HasPrefix(main, "---\nname: agent-watch\ndescription: ") || !strings.Contains(main, "**"+c.agent+"**") {
			t.Errorf("%s: SKILL.md frontmatter or name:\n%.300s", c.agent, main)
		}
		_, after, _ := strings.Cut(main, "description: ")
		desc, _, _ := strings.Cut(after, "\n")
		if len(desc) == 0 || len(desc) > 1024 {
			t.Errorf("%s: description length %d", c.agent, len(desc))
		}
		linked := map[string]bool{}
		for _, m := range linkRE.FindAllStringSubmatch(main, -1) {
			linked[m[1]] = true
			if fs[m[1]] == nil {
				t.Errorf("%s: SKILL.md links %s, which isn't there", c.agent, m[1])
			}
		}
		for n, b := range fs {
			if strings.Contains(string(b), "{{") {
				t.Errorf("%s: %s has an unrendered template", c.agent, n)
			}
			if n != "SKILL.md" && !linked[n] {
				t.Errorf("%s: %s isn't linked from SKILL.md", c.agent, n)
			}
		}
	}
}

// S1: the builder's own branch name is spelled out.
func TestRenderUsesAgentName(t *testing.T) {
	fs := render(t, "builder-2", "builder")
	if !strings.Contains(string(fs["references/tasks.md"]), "aw/builder-2/T-n") {
		t.Fatalf("tasks.md should use the agent's branch:\n%s", fs["references/tasks.md"])
	}
}

// S2 (D58): Inline is the how-to as one text for personas without the skill: no frontmatter,
// the main text and each reference.
func TestInline(t *testing.T) {
	text, err := Inline(persona.Vars{Agent: "devops", Persona: "devops"}, caps("merge"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"aw mail send <to>", "aw merge T-n", "## Kinds that move a task"} {
		if !strings.Contains(text, want) {
			t.Errorf("inline text missing %q", want)
		}
	}
	if strings.Contains(text, "name: agent-watch") || strings.Contains(text, "aw task assign") {
		t.Errorf("inline text has frontmatter or another role's reference:\n%.400s", text)
	}
}

// R5 (D154): the skill sends heavy commands to aw run only when [run] is configured.
func TestRenderRun(t *testing.T) {
	if s := string(render(t, "qa", "qa")["SKILL.md"]); strings.Contains(s, "aw run") {
		t.Fatalf("no [run], no aw run:\n%s", s)
	}
	fs, err := Render(persona.Vars{Agent: "qa", Persona: "qa", RunImage: "golang:1.26"}, caps())
	if err != nil {
		t.Fatal(err)
	}
	s := string(fs["SKILL.md"])
	for _, want := range []string{"aw run -- make test-e2e", "`golang:1.26`", "exits with the command's exit code", "## Kinds that move a task"} {
		if !strings.Contains(s, want) {
			t.Fatalf("lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "{{") || strings.Contains(s, "\n\n\n") {
		t.Fatalf("template residue or a gap:\n%s", s)
	}
}
