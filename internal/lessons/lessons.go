// Package lessons is 4d's lessons (D203, docs/specs/lessons.md §3): a lesson is a concrete
// change to a persona, the protocol, the skill, the settings or the tools (or to agent-watch
// itself), proposed with its evidence by an agent (the coach) and decided by the human. Nothing
// is applied automatically: accepting applies the lesson's patch, and only to files under the
// project's .aw/.
//
// Lessons live in .aw/lessons/L-<n>.md, YAML front matter and the evidence, with the patch beside
// it as L-<n>.diff. The digest the coach reads is in digest.go.
package lessons

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"

	"agent-watch/internal/decisions"
	"agent-watch/internal/fsutil"
)

// States of a lesson.
const (
	Proposed = "proposed"
	Accepted = "accepted" // accepted, but nothing was applied: no patch, or it didn't apply
	Rejected = "rejected"
	Applied  = "applied" // accepted and its patch applied (or, for target aw, filed in aw's backlog)
)

// Targets are what a lesson may change; persona:<name> names one persona.
var Targets = []string{"persona:<name>", "protocol", "skill", "settings", "tools", "aw"}

// AW is the target of a lesson about agent-watch itself: accepting it files an item in
// agent-watch's backlog instead of patching the project.
const AW = "aw"

// ValidTarget checks a target; persona says whether a persona exists.
func ValidTarget(t string, persona func(string) bool) error {
	if name, ok := strings.CutPrefix(t, "persona:"); ok {
		if name == "" || (persona != nil && !persona(name)) {
			return fmt.Errorf("target %q: no persona %q", t, name)
		}
		return nil
	}
	switch t {
	case "protocol", "skill", "settings", "tools", AW:
		return nil
	}
	return fmt.Errorf("unknown target %q (targets: %s)", t, strings.Join(Targets, ", "))
}

// Lesson is one L-<n>.md.
type Lesson struct {
	ID        string    `yaml:"id" json:"id"`
	State     string    `yaml:"state" json:"state"`
	Target    string    `yaml:"target" json:"target"`
	Summary   string    `yaml:"summary" json:"summary"`
	By        string    `yaml:"created_by" json:"created_by"`
	Created   time.Time `yaml:"created" json:"created"`
	Patch     string    `yaml:"patch,omitempty" json:"patch,omitempty"` // the patch beside it, L-<n>.diff
	Decided   time.Time `yaml:"decided,omitempty" json:"decided,omitzero"`
	DecidedBy string    `yaml:"decided_by,omitempty" json:"decided_by,omitempty"`
	// Reason is the human's why, for a rejection.
	Reason string `yaml:"reason,omitempty" json:"reason,omitempty"`
	// Outcome is what accepting did: the files patched, why the patch didn't apply, or where an
	// aw lesson was filed.
	Outcome string `yaml:"outcome,omitempty" json:"outcome,omitempty"`
	Body    string `yaml:"-" json:"body"`
}

// Num is the lesson's number (L-12: 12), 0 for a malformed ID.
func Num(id string) int {
	n, err := strconv.Atoi(strings.TrimPrefix(id, "L-"))
	if err != nil || !strings.HasPrefix(id, "L-") {
		return 0
	}
	return n
}

// ValidID checks "L-<n>".
func ValidID(id string) error {
	if Num(id) <= 0 || "L-"+strconv.Itoa(Num(id)) != id {
		return fmt.Errorf("%q is not a lesson ID (L-<n>)", id)
	}
	return nil
}

// Store is .aw/lessons.
type Store struct {
	Dir string
	Now func() time.Time
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Store) path(id string) string { return filepath.Join(s.Dir, id+".md") }

// PatchPath is where a lesson's patch is kept, "" with none.
func (s *Store) PatchPath(l *Lesson) string {
	if l.Patch == "" {
		return ""
	}
	return filepath.Join(s.Dir, l.Patch)
}

func (s *Store) lock() (func(), error) {
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(s.Dir, ".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

// New files a proposed lesson with the next number, and its patch beside it if there is one.
func (s *Store) New(by, target, summary, body string, patch []byte) (*Lesson, error) {
	if strings.TrimSpace(summary) == "" {
		return nil, errors.New("a lesson needs a summary (-s)")
	}
	if strings.TrimSpace(body) == "" {
		return nil, errors.New("a lesson needs its evidence and the change (-m)")
	}
	unlock, err := s.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	ls, err := s.List()
	if err != nil {
		return nil, err
	}
	n := 1
	if len(ls) > 0 {
		n = Num(ls[len(ls)-1].ID) + 1
	}
	l := &Lesson{ID: "L-" + strconv.Itoa(n), State: Proposed, Target: target, Summary: strings.TrimSpace(summary), By: by,
		Created: s.now(), Body: body}
	if !strings.HasSuffix(l.Body, "\n") {
		l.Body += "\n"
	}
	if len(patch) > 0 {
		l.Patch = l.ID + ".diff"
		if err := fsutil.WriteAtomic(filepath.Join(s.Dir, l.Patch), patch, 0o644); err != nil {
			return nil, err
		}
	}
	return l, s.Save(l)
}

// Save writes the lesson's file.
func (s *Store) Save(l *Lesson) error {
	front, err := yaml.Marshal(l)
	if err != nil {
		return err
	}
	var b bytes.Buffer
	b.WriteString("---\n")
	b.Write(front)
	b.WriteString("---\n")
	b.WriteString(l.Body)
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return err
	}
	return fsutil.WriteAtomic(s.path(l.ID), b.Bytes(), 0o644)
}

// Get reads one lesson.
func (s *Store) Get(id string) (*Lesson, error) {
	if err := ValidID(id); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(s.path(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("no lesson %s", id)
	}
	if err != nil {
		return nil, err
	}
	l, err := parse(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", s.path(id), err)
	}
	return l, nil
}

func parse(raw []byte) (*Lesson, error) {
	rest, ok := bytes.CutPrefix(raw, []byte("---\n"))
	if !ok {
		return nil, errors.New("missing front matter")
	}
	front, body, ok := bytes.Cut(rest, []byte("\n---\n"))
	if !ok {
		return nil, errors.New("unterminated front matter")
	}
	var l Lesson
	if err := yaml.Unmarshal(front, &l); err != nil {
		return nil, err
	}
	if l.ID == "" || l.State == "" {
		return nil, errors.New("front matter needs id and state")
	}
	l.Body = string(body)
	return &l, nil
}

// List is every lesson, by number.
func (s *Store) List() ([]*Lesson, error) {
	ms, err := filepath.Glob(filepath.Join(s.Dir, "L-*.md"))
	if err != nil {
		return nil, err
	}
	var out []*Lesson
	for _, m := range ms {
		id := strings.TrimSuffix(filepath.Base(m), ".md")
		if ValidID(id) != nil {
			continue
		}
		l, err := s.Get(id)
		if err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	sort.Slice(out, func(i, j int) bool { return Num(out[i].ID) < Num(out[j].ID) })
	return out, nil
}

// runtimeDirs are the parts of .aw/ that aren't the team's configuration: a lesson never patches
// them (nor other lessons).
var runtimeDirs = []string{"mail", "state", "prompts", "worktrees", "scratch", "notes", "tasks", "logs", "lessons", "watcher.sock"}

// ErrOutside is a patch that touches a file outside the project's .aw/ configuration.
var ErrOutside = errors.New("a lesson's patch may change only files under .aw/ (personas, aw.toml, the team's other settings)")

// Confine checks that every path (relative to the project root, as in the patch) is under home
// (the .aw dir, relative to the root) and not in its runtime parts.
func Confine(paths []string, home string) error {
	if len(paths) == 0 {
		return errors.New("the patch changes no files")
	}
	home = path.Clean(filepath.ToSlash(home))
	for _, p := range paths {
		c := path.Clean(p)
		rest, ok := strings.CutPrefix(c, home+"/")
		if c != p || !ok || strings.HasPrefix(p, "/") || strings.Contains("/"+p+"/", "/../") {
			return fmt.Errorf("%w: it touches %s", ErrOutside, p)
		}
		first, _, _ := strings.Cut(rest, "/")
		for _, r := range runtimeDirs {
			if first == r {
				return fmt.Errorf("%w: it touches %s, which is aw's own state", ErrOutside, p)
			}
		}
	}
	return nil
}

func git(dir string, stdin []byte, args ...string) (string, error) {
	c := exec.Command("git", args...)
	c.Dir = dir
	c.Stdin = bytes.NewReader(stdin)
	out, err := c.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// Paths are the files a patch touches, as git apply reads them (relative to root), with both
// sides of a rename.
func Paths(root string, patch []byte) ([]string, error) {
	out, err := git(root, patch, "apply", "--numstat", "-z", "-")
	if err != nil {
		return nil, fmt.Errorf("not a patch git apply can read: %w", err)
	}
	var paths []string
	fields := strings.Split(out, "\x00")
	for i := 0; i < len(fields); i++ {
		f := fields[i]
		if f == "" {
			continue
		}
		parts := strings.SplitN(f, "\t", 3)
		if len(parts) < 3 {
			continue
		}
		if parts[2] != "" {
			paths = append(paths, parts[2])
			continue
		}
		if i+2 < len(fields) { // a rename: the old and the new path follow
			paths = append(paths, fields[i+1], fields[i+2])
			i += 2
		}
	}
	return paths, nil
}

// CheckPatch reads a patch's paths and confines them to home (see Confine).
func CheckPatch(root, home string, patch []byte) ([]string, error) {
	paths, err := Paths(root, patch)
	if err != nil {
		return nil, err
	}
	return paths, Confine(paths, home)
}

// NotApplied is a patch that doesn't apply; nothing was changed.
type NotApplied struct{ Why string }

func (e NotApplied) Error() string {
	return "the patch doesn't apply, so nothing was changed: " + e.Why
}

// Apply applies the patch in root: confined to home first (ErrOutside, nothing changed), then
// checked with git apply --check (NotApplied, nothing changed), then applied. It returns the
// files it changed.
func Apply(root, home string, patch []byte) ([]string, error) {
	paths, err := CheckPatch(root, home, patch)
	if err != nil {
		return nil, err
	}
	if out, err := git(root, patch, "apply", "--check", "-"); err != nil {
		return nil, NotApplied{Why: strings.TrimSpace(out)}
	}
	if out, err := git(root, patch, "apply", "-"); err != nil {
		return nil, NotApplied{Why: strings.TrimSpace(out)}
	}
	return paths, nil
}

// AppendBacklog adds line as a "- " item at the end of the first section of the markdown file
// whose heading mentions "deferred" or "backlog" (agent-watch's PLAN.md: "Explicitly deferred").
func AppendBacklog(file, line string) error {
	raw, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	start, level := -1, 0
	for i, l := range lines {
		h := strings.TrimLeft(l, "#")
		n := len(l) - len(h)
		if n == 0 || !strings.HasPrefix(h, " ") {
			continue
		}
		if start >= 0 && n <= level {
			lines = insertItem(lines, start, i, line)
			return fsutil.WriteAtomic(file, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
		}
		if lower := strings.ToLower(h); start < 0 && (strings.Contains(lower, "deferred") || strings.Contains(lower, "backlog")) {
			start, level = i, n
		}
	}
	if start < 0 {
		return fmt.Errorf("%s has no section whose heading mentions \"deferred\" or \"backlog\"", file)
	}
	lines = insertItem(lines, start, len(lines), line)
	return fsutil.WriteAtomic(file, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

// insertItem puts "- line" after the last non-blank line of the section lines[start:end].
func insertItem(lines []string, start, end int, line string) []string {
	at := end
	for at > start+1 && strings.TrimSpace(lines[at-1]) == "" {
		at--
	}
	item := "- " + line
	if at == start+1 { // an empty section: keep a blank line after the heading
		return append(lines[:at], append([]string{"", item}, lines[at:]...)...)
	}
	return append(lines[:at], append([]string{item}, lines[at:]...)...)
}

// Decisions are the proposed lessons, for the human's decisions (D198): each with the commands
// that settle it, its age from when it was filed.
func Decisions(ls []*Lesson) []decisions.Decision {
	var out []decisions.Decision
	for _, l := range ls {
		if l.State != Proposed {
			continue
		}
		out = append(out, decisions.Decision{Kind: decisions.Lesson, Key: "lesson:" + l.ID, Since: l.Created,
			Text:    fmt.Sprintf("%s %s: %s (from %s)", l.ID, l.Target, l.Summary, l.By),
			Command: fmt.Sprintf("aw lesson accept %s | aw lesson reject %s -m \"why\"", l.ID, l.ID)})
	}
	return out
}
