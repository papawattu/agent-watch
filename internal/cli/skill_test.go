package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"agent-watch/internal/persona"
	"agent-watch/internal/skill"
)

// commands are the paths of every command a person can run, such as "aw task new".
func commands(c *cobra.Command) map[string]*cobra.Command {
	out := map[string]*cobra.Command{}
	for _, s := range c.Commands() {
		if s.Name() == "help" || s.Name() == "completion" {
			continue
		}
		if s.Runnable() {
			out[s.CommandPath()] = s
		}
		for k, v := range commands(s) {
			out[k] = v
		}
	}
	return out
}

// D211: the skills name every aw command, and no command or flag that doesn't exist, so neither can
// go stale when a command is added, renamed or dropped.
func TestSkillsCoverEveryCommand(t *testing.T) {
	t.Parallel()
	root := NewRoot(newEnv(t).deps("", nil, nil, ""))
	all := commands(root)
	if len(all) < 50 {
		t.Fatalf("only %d commands found", len(all))
	}
	op, err := skill.Operator()
	if err != nil {
		t.Fatal(err)
	}
	list := string(op["references/commands.md"])
	for path := range all {
		if !regexp.MustCompile("`" + path + "[` ]").MatchString(list) {
			t.Errorf("references/commands.md lacks %s", path)
		}
	}
	agents, err := skill.Render(persona.Vars{Agent: "a", Persona: "p", RunImage: "img"}, func(string) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	if string(agents["references/commands.md"]) != list {
		t.Error("the agents' list of commands isn't the human's")
	}
	// Each command as it's written: in backticks, or a line of a code block.
	written := regexp.MustCompile("(?m)(?:`|^\\s*|; |, then )(aw [a-z][^`\n;#]*)")
	flag := regexp.MustCompile(`(?:^|[\s\[])--([a-z][a-z-]*)`)
	seen := 0
	for _, fs := range []map[string][]byte{op, agents} {
		for name, b := range fs {
			for _, m := range written.FindAllStringSubmatch(string(b), -1) {
				text, _, _ := strings.Cut(m[1], " -- ") // what aw run runs isn't aw's
				c, rest, err := root.Find(strings.Fields(text)[1:])
				if err != nil || c == root {
					t.Errorf("%s: %q isn't a command", name, m[1])
					continue
				}
				if c.HasSubCommands() && len(rest) > 0 && !strings.HasPrefix(rest[0], "-") && !c.Runnable() {
					t.Errorf("%s: %q isn't a command", name, m[1])
				}
				for _, f := range flag.FindAllStringSubmatch(text, -1) {
					if c.Flags().Lookup(f[1]) == nil && f[1] != "help" {
						t.Errorf("%s: %q: %s has no --%s", name, m[1], c.CommandPath(), f[1])
					}
				}
				seen++
			}
		}
	}
	if seen < 100 {
		t.Fatalf("only %d commands read from the skills", seen)
	}
}

// D211: aw skill install writes the human's skill, anywhere, and updates it; agents are refused.
func TestSkillInstall(t *testing.T) {
	t.Parallel()
	e := newEnv(t) // not a project
	home := t.TempDir()
	e.vars["HOME"] = home
	main := filepath.Join(home, ".claude", "skills", "aw", "SKILL.md")
	if out := e.run("", "skill", "install"); !strings.Contains(out, filepath.Dir(main)) {
		t.Fatalf("out: %s", out)
	}
	raw, err := os.ReadFile(main)
	if err != nil || !strings.HasPrefix(string(raw), "---\nname: aw\ndescription: ") {
		t.Fatalf("%v: %.80s", err, raw)
	}
	for _, m := range regexp.MustCompile(`\]\((references/[a-z-]+\.md)\)`).FindAllStringSubmatch(string(raw), -1) {
		if _, err := os.Stat(filepath.Join(filepath.Dir(main), m[1])); err != nil {
			t.Error(err)
		}
	}
	os.WriteFile(main, []byte("old"), 0o644)
	mine := filepath.Join(home, ".claude", "skills", "mine", "SKILL.md")
	os.MkdirAll(filepath.Dir(mine), 0o755)
	os.WriteFile(mine, []byte("mine"), 0o644)
	e.run("", "skill", "install")
	if again, _ := os.ReadFile(main); string(again) != string(raw) {
		t.Error("not updated")
	}
	if b, _ := os.ReadFile(mine); string(b) != "mine" {
		t.Error("another skill changed")
	}
	other := t.TempDir()
	e.run("", "skill", "install", "--dir", other)
	if _, err := os.Stat(filepath.Join(other, "aw", "SKILL.md")); err != nil {
		t.Error(err)
	}
	e.fails("builder-1", "for the human", "skill", "install")
}
