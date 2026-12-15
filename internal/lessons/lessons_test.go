package lessons

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTargets(t *testing.T) {
	has := func(n string) bool { return n == "builder" }
	for _, ok := range []string{"persona:builder", "protocol", "skill", "settings", "tools", "aw"} {
		if err := ValidTarget(ok, has); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"persona:", "persona:ghost", "code", "", "Persona:builder"} {
		if err := ValidTarget(bad, has); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	for _, id := range []string{"L-0", "L-x", "T-1", "L-01", "L-"} {
		if ValidID(id) == nil {
			t.Errorf("%q is a lesson ID", id)
		}
	}
}

// D203: lessons are numbered, kept as L-<n>.md with front matter and the evidence, the patch beside.
func TestStore(t *testing.T) {
	now := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	s := &Store{Dir: filepath.Join(t.TempDir(), "lessons"), Now: func() time.Time { return now }}
	if _, err := s.New("coach", "protocol", " ", "x", nil); err == nil {
		t.Fatal("no summary accepted")
	}
	if _, err := s.New("coach", "protocol", "x", "", nil); err == nil {
		t.Fatal("no evidence accepted")
	}
	a, err := s.New("coach", "persona:builder", "Read the API doc first", "Evidence: m1, m2.\nChange: one line.", []byte("diff\n"))
	if err != nil || a.ID != "L-1" || a.State != Proposed || a.Patch != "L-1.diff" {
		t.Fatalf("%+v %v", a, err)
	}
	b, err := s.New("orchestrator", "settings", "Skip status mail", "Evidence: 14 wakes.", nil)
	if err != nil || b.ID != "L-2" || b.Patch != "" {
		t.Fatalf("%+v %v", b, err)
	}
	raw, _ := os.ReadFile(filepath.Join(s.Dir, "L-1.md"))
	for _, want := range []string{"---\nid: L-1\nstate: proposed\ntarget: persona:builder\nsummary: Read the API doc first\ncreated_by: coach\ncreated: 2026-12-15T09:00:00Z\npatch: L-1.diff\n---\nEvidence: m1, m2.\nChange: one line.\n"} {
		if string(raw) != want {
			t.Fatalf("L-1.md:\n%s\nwant\n%s", raw, want)
		}
	}
	t.Logf("L-1.md:\n%s", raw)
	if p, _ := os.ReadFile(s.PatchPath(a)); string(p) != "diff\n" {
		t.Fatalf("patch: %q", p)
	}
	a.State, a.Decided, a.DecidedBy, a.Reason = Rejected, now.Add(time.Hour), "human", "not now"
	if err := s.Save(a); err != nil {
		t.Fatal(err)
	}
	ls, err := s.List()
	if err != nil || len(ls) != 2 || ls[0].Reason != "not now" || !ls[0].Decided.Equal(now.Add(time.Hour)) || ls[1].ID != "L-2" {
		t.Fatalf("%v %+v", err, ls)
	}
	os.Remove(filepath.Join(s.Dir, "L-2.md"))
	os.WriteFile(filepath.Join(s.Dir, "L-10.md"), []byte("---\nid: L-10\nstate: proposed\n---\n"), 0o644)
	if c, _ := s.New("coach", "tools", "x", "y", nil); c.ID != "L-11" {
		t.Fatalf("after L-10: %s", c.ID)
	}
	if _, err := s.Get("L-7"); err == nil || !strings.Contains(err.Error(), "no lesson L-7") {
		t.Fatalf("missing: %v", err)
	}
}

func TestConfine(t *testing.T) {
	for _, ok := range [][]string{{".aw/personas/builder.md"}, {".aw/aw.toml", ".aw/personas/qa.md"}, {".aw/loops/builder.yaml"}} {
		if err := Confine(ok, ".aw"); err != nil {
			t.Errorf("%v: %v", ok, err)
		}
	}
	for _, bad := range [][]string{{"main.go"}, {".aw/personas/builder.md", "Makefile"}, {".aw/../main.go"}, {"/etc/passwd"},
		{".aw/state/lessons.json"}, {".aw/tasks/T-1.md"}, {".aw/lessons/L-1.md"}, {".aw/mail/human/new/x"}, {".awx/a"}, {".aw"}, {}} {
		if err := Confine(bad, ".aw"); err == nil {
			t.Errorf("%v accepted", bad)
		} else if len(bad) > 0 && !errors.Is(err, ErrOutside) {
			t.Errorf("%v: %v is not ErrOutside", bad, err)
		}
	}
}

func project(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, ".aw", "personas"), 0o755)
	os.WriteFile(filepath.Join(root, ".aw", "personas", "builder.md"), []byte("## Your job\n- Build it.\n"), 0o644)
	os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0o644)
	return root
}

const personaPatch = `--- a/.aw/personas/builder.md
+++ b/.aw/personas/builder.md
@@ -1,2 +1,3 @@
 ## Your job
 - Build it.
+- Read docs/API.md before asking the architect.
`

const mixedPatch = personaPatch + `--- a/main.go
+++ b/main.go
@@ -1 +1,2 @@
 package main
+// hi
`

const stalePatch = `--- a/.aw/personas/builder.md
+++ b/.aw/personas/builder.md
@@ -1,2 +1,3 @@
 ## Your job
 - Build something else.
+- Read docs/API.md before asking the architect.
`

// D203: a patch applies only under .aw/; one touching anything else changes nothing; one that
// doesn't apply changes nothing and says why.
func TestApply(t *testing.T) {
	root := project(t)
	read := func(p string) string { b, _ := os.ReadFile(filepath.Join(root, p)); return string(b) }
	before := read(".aw/personas/builder.md")
	if _, err := Apply(root, ".aw", []byte(mixedPatch)); !errors.Is(err, ErrOutside) || !strings.Contains(err.Error(), "main.go") {
		t.Fatalf("mixed: %v", err)
	}
	if read(".aw/personas/builder.md") != before || read("main.go") != "package main\n" {
		t.Fatal("a refused patch changed files")
	}
	_, err := Apply(root, ".aw", []byte(stalePatch))
	var na NotApplied
	if !errors.As(err, &na) || !strings.Contains(err.Error(), "builder.md") || read(".aw/personas/builder.md") != before {
		t.Fatalf("stale: %v", err)
	}
	if _, err := Apply(root, ".aw", []byte("not a patch")); err == nil {
		t.Fatal("junk applied")
	}
	files, err := Apply(root, ".aw", []byte(personaPatch))
	if err != nil || len(files) != 1 || files[0] != ".aw/personas/builder.md" || !strings.Contains(read(".aw/personas/builder.md"), "Read docs/API.md") {
		t.Fatalf("%v %v\n%s", files, err, read(".aw/personas/builder.md"))
	}
	// A rename names both paths: out of .aw/ is refused.
	rename := "diff --git a/.aw/personas/builder.md b/builder.md\nsimilarity index 100%\nrename from .aw/personas/builder.md\nrename to builder.md\n"
	if _, err := Apply(root, ".aw", []byte(rename)); !errors.Is(err, ErrOutside) {
		t.Fatalf("rename out: %v", err)
	}
	// Inside a git repository too, with .aw/ ignored as aw init's .gitignore has its runtime parts.
	repo := project(t)
	for _, args := range [][]string{{"init", "-q"}, {"add", "main.go"}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	if _, err := Apply(repo, ".aw", []byte(personaPatch)); err != nil {
		t.Fatal(err)
	}
}

// D203: a lesson about aw itself is filed at the end of the backlog section of agent-watch's plan.
func TestAppendBacklog(t *testing.T) {
	f := filepath.Join(t.TempDir(), "PLAN.md")
	os.WriteFile(f, []byte("# Plan\n\n## Risks\n- one\n\n## Explicitly deferred\n\n- old item\n\n## Later\n- x\n"), 0o644)
	if err := AppendBacklog(f, "new item"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(f); string(b) != "# Plan\n\n## Risks\n- one\n\n## Explicitly deferred\n\n- old item\n- new item\n\n## Later\n- x\n" {
		t.Fatalf("%q", b)
	}
	os.WriteFile(f, []byte("# Plan\n## Backlog\n"), 0o644)
	if err := AppendBacklog(f, "first"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(f); string(b) != "# Plan\n## Backlog\n\n- first\n" {
		t.Fatalf("%q", b)
	}
	os.WriteFile(f, []byte("# Plan\n## Risks\n"), 0o644)
	if err := AppendBacklog(f, "x"); err == nil {
		t.Fatal("no backlog section accepted")
	}
}

func TestDecisions(t *testing.T) {
	at := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	ds := Decisions([]*Lesson{
		{ID: "L-1", State: Proposed, Target: "persona:builder", Summary: "Read the API doc", By: "coach", Created: at},
		{ID: "L-2", State: Rejected}, {ID: "L-3", State: Applied}, {ID: "L-4", State: Accepted},
	})
	if len(ds) != 1 || ds[0].Kind != "lesson" || ds[0].Key != "lesson:L-1" || !ds[0].Since.Equal(at) ||
		ds[0].Text != "L-1 persona:builder: Read the API doc (from coach)" || ds[0].Command != `aw lesson accept L-1 | aw lesson reject L-1 -m "why"` {
		t.Fatalf("%+v", ds)
	}
}
