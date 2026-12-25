// Package skill renders the agent-watch skill: the how-to for the aw command, installed per
// agent at launch (D57, D59).
package skill

import (
	"bytes"
	"embed"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
	"text/template"

	"agent-watch/internal/persona"
)

// Name is the skill's name and directory.
const Name = "agent-watch"

//go:embed agent-watch operator
var files embed.FS

// OperatorName is the human's own skill (D211): its name and directory.
const OperatorName = "aw"

// Operator returns the human's skill, for their own Claude sessions: how to run the team, and the
// same list of every command the agents have.
func Operator() (map[string][]byte, error) {
	main, err := files.ReadFile("operator/SKILL.md")
	if err != nil {
		return nil, err
	}
	cmds, err := files.ReadFile(Name + "/references/commands.md")
	if err != nil {
		return nil, err
	}
	return map[string][]byte{"SKILL.md": main, "references/commands.md": cmds}, nil
}

// Render returns the skill's files (path relative to the skill dir -> content) for one agent.
// can reports the agent's capabilities; references it can't use are left out.
func Render(v persona.Vars, can func(capability string) bool) (map[string][]byte, error) {
	out := map[string][]byte{}
	err := fs.WalkDir(files, Name, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel := strings.TrimPrefix(p, Name+"/")
		if c, gated := gates[path.Base(rel)]; gated && !can(c) {
			return nil
		}
		src, err := files.ReadFile(p)
		if err != nil {
			return err
		}
		t, err := template.New(rel).Option("missingkey=error").Funcs(template.FuncMap{"can": can}).Parse(string(src))
		if err != nil {
			return fmt.Errorf("skill %s: %w", rel, err)
		}
		var b bytes.Buffer
		if err := t.Execute(&b, v); err != nil {
			return fmt.Errorf("skill %s: %w", rel, err)
		}
		out[rel] = b.Bytes()
		return nil
	})
	return out, err
}

// gates are the references that need a capability (D57).
var gates = map[string]string{
	"review.md": "review", "merge.md": "merge", "qa.md": "qa", "accept.md": "accept",
	"manage.md": "task.manage", "bugs.md": "task.report", "test-strategy.md": "qa",
}

// OnDemand are references too long for every session: Inline leaves them out and names them,
// and an agent reads one with `aw guide <topic>` when the work calls for it (D191).
var OnDemand = map[string]bool{"test-strategy.md": true, "protocol.md": true, "commands.md": true}

// Inline is the rendered skill as one text without frontmatter, for a persona without skills.
func Inline(v persona.Vars, can func(capability string) bool) (string, error) {
	fs, err := Render(v, can)
	if err != nil {
		return "", err
	}
	main := string(fs["SKILL.md"])
	if _, body, ok := strings.Cut(strings.TrimPrefix(main, "---\n"), "\n---\n"); ok {
		main = body
	}
	var refs, later []string
	for n := range fs {
		switch {
		case n == "SKILL.md":
		case OnDemand[path.Base(n)]:
			later = append(later, "`aw guide "+strings.TrimSuffix(path.Base(n), ".md")+"`")
		default:
			refs = append(refs, n)
		}
	}
	sort.Strings(refs)
	sort.Strings(later)
	parts := []string{strings.TrimSpace(main)}
	for _, n := range refs {
		parts = append(parts, strings.TrimSpace(string(fs[n])))
	}
	if len(later) > 0 {
		parts = append(parts, "More, when the work calls for it: "+strings.Join(later, ", ")+".")
	}
	return strings.Join(parts, "\n\n") + "\n", nil
}

// Guide is one reference by topic ("test-strategy"), rendered for an agent who can use it (D191).
func Guide(v persona.Vars, can func(capability string) bool, topic string) (string, error) {
	fs, err := Render(v, can)
	if err != nil {
		return "", err
	}
	if b, ok := fs["references/"+topic+".md"]; ok {
		return string(b), nil
	}
	return "", fmt.Errorf("no guide %q for you; there are: %s", topic, strings.Join(Topics(fs), ", "))
}

// Topics are the references in fs, by topic.
func Topics(fs map[string][]byte) []string {
	var out []string
	for n := range fs {
		if strings.HasPrefix(n, "references/") {
			out = append(out, strings.TrimSuffix(strings.TrimPrefix(n, "references/"), ".md"))
		}
	}
	sort.Strings(out)
	return out
}
