// Package persona loads and renders agent personas: markdown files with YAML frontmatter.
package persona

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"text/template"

	"gopkg.in/yaml.v3"

	"agent-watch/internal/names"
)

//go:embed builtin/*.md
var builtinFS embed.FS

//go:embed protocol.md
var mailProtocol string

// MailProtocol is the shared working agreement rendered into every persona as {{.MailProtocol}}.
func MailProtocol() string { return mailProtocol }

type Mail struct {
	AllowFrom []string `yaml:"allow_from"`
	DefaultTo string   `yaml:"default_to"`
}

// Harness is one agent CLI and model a persona can run on.
type Harness struct {
	Runtime string `yaml:"runtime"`
	Model   string `yaml:"model"`
}

// Tools limits a persona's tools by harness-neutral name (read, edit, write, bash, web, notebook).
type Tools struct {
	Allow []string `yaml:"allow"` // empty = the harness default set
	Deny  []string `yaml:"deny"`
}

type Persona struct {
	Name         string    `yaml:"name"`
	Description  string    `yaml:"description"`
	Runtime      string    `yaml:"runtime"` // legacy single harness; also the first entry of Harnesses
	Model        string    `yaml:"model"`
	Harnesses    []Harness `yaml:"harnesses"` // in order of preference
	MCP          *[]string `yaml:"mcp"`       // nil = the harness default; [] = none
	Tools        Tools     `yaml:"tools"`
	Workspace    string    `yaml:"workspace"` // main | worktree | none
	Writes       []string  `yaml:"writes"`
	Readonly     bool      `yaml:"readonly"`
	EditNotes    bool      `yaml:"edit_notes"` // a read-only agent may edit its own notes file, and nothing else (D212)
	Mail         Mail      `yaml:"mail"`
	Capabilities []string  `yaml:"capabilities"`
	Kickoff      *string   `yaml:"kickoff"` // nil = the built-in line; "" = no kickoff (D49)
	Skills       *[]string `yaml:"skills"`  // nil = [agent-watch]; [] = none (D60)
	Body         string    `yaml:"-"`
}

// Vars are the values available to a persona body template.
// Vars fill a persona prompt and the agent-watch skill. RunImage is [run]'s image when aw run is
// configured (D154), so the skill tells agents to send heavy commands to the cluster.
type Vars struct{ Agent, Persona, Project, Roster, MailProtocol, Workspace, Branch, RunImage string }

const delim = "---"

// Parse reads a persona document: "---\n<yaml>\n---\n<body>".
func Parse(raw []byte) (*Persona, error) {
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	rest, ok := strings.CutPrefix(text, delim+"\n")
	if !ok {
		return nil, errors.New("missing frontmatter (file must start with ---)")
	}
	front, body, ok := strings.Cut(rest, "\n"+delim+"\n")
	if !ok {
		return nil, errors.New("unterminated frontmatter (missing closing ---)")
	}
	p := &Persona{}
	dec := yaml.NewDecoder(strings.NewReader(front))
	dec.KnownFields(true)
	if err := dec.Decode(p); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("frontmatter: %w", err)
	}
	if err := names.Valid(p.Name); err != nil {
		return nil, fmt.Errorf("persona: %w", err)
	}
	if err := p.harnesses(); err != nil {
		return nil, fmt.Errorf("persona %s: %w", p.Name, err)
	}
	switch p.Workspace {
	case "":
		p.Workspace = "main"
	case "main", "worktree", "none":
	default:
		return nil, fmt.Errorf("persona %s: workspace %q must be main, worktree or none", p.Name, p.Workspace)
	}
	if p.Skills != nil {
		for _, s := range *p.Skills {
			if s != SkillName {
				return nil, fmt.Errorf("persona %s: unknown skill %q (known: %s)", p.Name, s, SkillName)
			}
		}
	}
	if _, err := p.RenderKickoff(Vars{}); err != nil { // D49: a bad template fails at load
		return nil, err
	}
	p.Body = body
	return p, nil
}

// harnesses normalises the two forms: the legacy runtime/model pair becomes a one-entry list,
// and Runtime/Model always name the first entry.
func (p *Persona) harnesses() error {
	if p.Harnesses == nil {
		if p.Runtime == "" {
			p.Runtime = "claude-code"
		}
		p.Harnesses = []Harness{{Runtime: p.Runtime, Model: p.Model}}
		return nil
	}
	if p.Runtime != "" || p.Model != "" {
		return errors.New("harnesses and runtime/model: set one form, not both")
	}
	if len(p.Harnesses) == 0 {
		return errors.New("harnesses is empty")
	}
	for i, h := range p.Harnesses {
		if h.Runtime == "" {
			return fmt.Errorf("harnesses[%d] has no runtime", i)
		}
	}
	p.Runtime, p.Model = p.Harnesses[0].Runtime, p.Harnesses[0].Model
	return nil
}

// RenderKickoff fills the kickoff template. Call it only when Kickoff is set.
func (p *Persona) RenderKickoff(v Vars) (string, error) {
	if p.Kickoff == nil {
		return "", nil
	}
	t, err := template.New(p.Name + " kickoff").Option("missingkey=error").Parse(*p.Kickoff)
	if err != nil {
		return "", fmt.Errorf("persona %s: kickoff: %w", p.Name, err)
	}
	var b bytes.Buffer
	if err := t.Execute(&b, v); err != nil {
		return "", fmt.Errorf("persona %s: kickoff: %w", p.Name, err)
	}
	return b.String(), nil
}

// HasSkill reports whether the agent-watch skill is installed for this persona (D60).
func (p *Persona) HasSkill() bool {
	if p.Skills == nil {
		return true
	}
	for _, s := range *p.Skills {
		if s == SkillName {
			return true
		}
	}
	return false
}

// SkillName is the one skill aw installs (D60).
const SkillName = "agent-watch"

// LoopApprove is the capability to approve or reject a coxswain Loop's plan in place of the
// human (D146). The watcher also mails such agents when a plan is waiting.
const LoopApprove = "loop.approve"

// Has reports whether the persona has a capability such as "merge" or "task.manage".
func (p *Persona) Has(capability string) bool {
	for _, c := range p.Capabilities {
		if c == capability {
			return true
		}
	}
	return false
}

// Render fills the body template. Unknown fields are an error.
func (p *Persona) Render(v Vars) (string, error) {
	t, err := template.New(p.Name).Option("missingkey=error").Parse(p.Body)
	if err != nil {
		return "", fmt.Errorf("persona %s: %w", p.Name, err)
	}
	var b bytes.Buffer
	if err := t.Execute(&b, v); err != nil {
		return "", fmt.Errorf("persona %s: %w", p.Name, err)
	}
	return b.String(), nil
}

// Builtins returns the personas embedded in the binary.
func Builtins() (map[string]*Persona, error) {
	sub, _ := fs.Sub(builtinFS, "builtin")
	return loadFS(sub, map[string]*Persona{})
}

// BuiltinFiles exposes the raw built-in files (used by `aw init` to copy them).
func BuiltinFiles() fs.FS {
	sub, _ := fs.Sub(builtinFS, "builtin")
	return sub
}

// Load returns the built-ins, overridden or extended by *.md files in dir (which may not exist).
func Load(dir string) (map[string]*Persona, error) {
	ps, err := Builtins()
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return ps, nil
	}
	return loadFS(os.DirFS(dir), ps)
}

func loadFS(fsys fs.FS, into map[string]*Persona) (map[string]*Persona, error) {
	files, err := fs.Glob(fsys, "*.md")
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		raw, err := fs.ReadFile(fsys, f)
		if err != nil {
			return nil, err
		}
		p, err := Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(f), err)
		}
		into[p.Name] = p
	}
	return into, nil
}
