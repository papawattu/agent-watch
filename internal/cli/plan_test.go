package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const betaPlan = `# Next phase: beta

**Status:** accepted (PR #1).

## Slices

### B1. Checkpoints. Needs **D59**
Take snapshots of the workspace.

### B2. Helm chart
Generate it.

## Explicitly deferred
- **Phase 5:** shared memory (D58).

## Owner decisions needed
- D61: prove the gate on a VM?
- D62 (decided): Helm in v0.1.0.
`

func planEnv(t *testing.T) *env {
	e := initialised(t)
	p := filepath.Join(e.root, "docs", "PLAN-BETA.md")
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(betaPlan), 0o644); err != nil {
		t.Fatal(err)
	}
	return e
}

// C1
func TestPlanListAndShow(t *testing.T) {
	t.Parallel()
	e := planEnv(t)
	out := e.run("", "plan", "list")
	for _, want := range []string{"NAME", "PLAN-BETA", "plan", "accepted", "0/2", "docs/PLAN-BETA.md"} {
		if !strings.Contains(out, want) {
			t.Fatalf("plan list lacks %q:\n%s", want, out)
		}
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(e.run("", "plan", "list", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	var beta map[string]any
	for _, r := range rows {
		if r["name"] == "PLAN-BETA" {
			beta = r
		}
	}
	if beta == nil || beta["done"] != float64(0) || beta["total"] != float64(2) || beta["open_decisions"] != float64(1) {
		t.Fatalf("json row: %v", rows)
	}
	show := e.run("", "plan", "show", "PLAN-BETA")
	if !strings.Contains(show, "B1") || !strings.Contains(show, "needs D59") || !strings.Contains(show, "Helm chart") {
		t.Fatalf("plan show:\n%s", show)
	}
	e.fails("", "NOPE", "plan", "show", "NOPE")
}

// C2
func TestBacklogCLI(t *testing.T) {
	t.Parallel()
	e := planEnv(t)
	out := e.run("", "backlog")
	if !strings.Contains(out, "deferred") || !strings.Contains(out, "Phase 5: shared memory") || !strings.Contains(out, "D61") {
		t.Fatalf("backlog:\n%s", out)
	}
	only := e.run("", "backlog", "--kind", "decision")
	if strings.Contains(only, "deferred") || !strings.Contains(only, "D61") {
		t.Fatalf("--kind decision:\n%s", only)
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(e.run("", "backlog", "--plan", "PLAN-BETA", "--json")), &rows); err != nil || len(rows) != 3 {
		t.Fatalf("json: %v %v", err, rows)
	}
	e.fails("", "kind", "backlog", "--kind", "wish")
}

// C3: the human and task.manage holders turn a slice into a task, once.
func TestPlanTask(t *testing.T) {
	t.Parallel()
	e := planEnv(t)
	tasks := filepath.Join(e.root, ".aw", "tasks")
	before := countFiles(tasks)
	e.fails("builder-1", "task.manage", "plan", "task", "PLAN-BETA", "B1")
	if countFiles(tasks) != before {
		t.Fatal("a refused plan task wrote a task")
	}
	out := e.run("orchestrator", "plan", "task", "PLAN-BETA", "b1")
	if !strings.Contains(out, "T-1") {
		t.Fatalf("plan task: %s", out)
	}
	show := e.run("", "task", "show", "T-1")
	for _, want := range []string{"B1. Checkpoints", "docs/PLAN-BETA.md#b1", "Take snapshots"} {
		if !strings.Contains(show, want) {
			t.Fatalf("task lacks %q:\n%s", want, show)
		}
	}
	e.fails("", "T-1", "plan", "task", "PLAN-BETA", "B1")
	e.fails("", "B9", "plan", "task", "PLAN-BETA", "B9")
	e.run("", "plan", "task", "PLAN-BETA", "B2")
	if out := e.run("", "plan", "list"); !strings.Contains(out, "0/2") {
		t.Fatalf("progress:\n%s", out)
	}
}

// A new plan is listed with slices that become tasks, and an existing file is never written over.
func TestPlanNew(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	if out := e.run("", "plan", "new", "docs/beta"); !strings.Contains(out, "docs/PLAN-BETA.md") {
		t.Fatalf("plan new: %s", out)
	}
	if out := e.run("", "plan", "list"); !strings.Contains(out, "PLAN-BETA") || !strings.Contains(out, "0/2") || strings.Contains(out, "No slices") {
		t.Fatalf("plan list:\n%s", out)
	}
	e.run("orchestrator", "plan", "task", "PLAN-BETA", "A1")
	f := filepath.Join(e.root, "docs", "PLAN-BETA.md")
	if err := os.WriteFile(f, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.fails("", "exists", "plan", "new", "docs/beta")
	if b, _ := os.ReadFile(f); string(b) != "mine" {
		t.Fatalf("plan new wrote over a plan: %s", b)
	}
	e.fails("", "name", "plan", "new", "../beta")
}

// A plan without a slice aw can read is named, with the layout; a backlog and a plan with slices aren't.
func TestPlanWithoutSlices(t *testing.T) {
	t.Parallel()
	e := planEnv(t)
	for n, s := range map[string]string{"PLAN-LOOSE.md": "# Loose\n\n## Steps\n1. Do this\n", "BACKLOG.md": "# Later\n"} {
		if err := os.WriteFile(filepath.Join(e.root, n), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out := e.run("", "plan", "list")
	_, note, ok := strings.Cut(out, "No slices found in ")
	if !ok || !strings.HasPrefix(note, "PLAN-LOOSE.") || !strings.Contains(note, "### A1. Title") {
		t.Fatalf("plan list:\n%s", out)
	}
	if out := e.run("", "plan", "show", "PLAN-LOOSE"); !strings.Contains(out, "### A1. Title") {
		t.Fatalf("plan show:\n%s", out)
	}
	if out := e.run("", "plan", "show", "PLAN-BETA"); strings.Contains(out, "### A1. Title") {
		t.Fatalf("plan show:\n%s", out)
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(e.run("", "plan", "list", "--json")), &rows); err != nil {
		t.Fatalf("the note is in the JSON: %v", err)
	}
}

// The plan names the task made from its slice, and is committed alone, so that aw merge still runs.
func TestPlanNamesItsTask(t *testing.T) {
	t.Parallel()
	e := gitProject(t)
	e.commit(e.root, "docs/PLAN-BETA.md", betaPlan, "plan")
	file := filepath.Join(e.root, "docs", "PLAN-BETA.md")
	read := func() string { b, _ := os.ReadFile(file); return string(b) }
	os.WriteFile(filepath.Join(e.root, "other.txt"), []byte("x"), 0o644)
	e.git(e.root, "add", "other.txt")

	e.run("orchestrator", "plan", "task", "PLAN-BETA", "B1")
	if !strings.Contains(read(), "**Task:** T-1\n") {
		t.Fatalf("the plan doesn't name the task:\n%s", read())
	}
	if got := e.git(e.root, "show", "--format=%s", "--name-only", "HEAD"); got != "PLAN-BETA B1 is T-1\n\ndocs/PLAN-BETA.md" {
		t.Fatalf("committed: %s", got)
	}
	if got := e.git(e.root, "status", "--porcelain", "--untracked-files=no"); got != "A  other.txt" {
		t.Fatalf("status: %s", got)
	}

	// Someone's own edits are never committed for them.
	os.WriteFile(file, []byte(read()+"\nmy edit\n"), 0o644)
	head := e.git(e.root, "rev-parse", "HEAD")
	out := e.run("orchestrator", "plan", "task", "PLAN-BETA", "B2")
	if !strings.Contains(out, "commit") || !strings.Contains(read(), "**Task:** T-2") || !strings.Contains(read(), "my edit") {
		t.Fatalf("%s\n%s", out, read())
	}
	if e.git(e.root, "rev-parse", "HEAD") != head {
		t.Fatal("aw committed someone's edits")
	}
}

// When git won't commit, the plan is put back and the task is still made.
func TestPlanPutBackWhenNotCommitted(t *testing.T) {
	t.Parallel()
	e := gitProject(t)
	e.commit(e.root, "PLAN-BETA.md", betaPlan, "plan")
	os.WriteFile(filepath.Join(e.root, ".git", "index.lock"), nil, 0o644)
	out := e.run("orchestrator", "plan", "task", "PLAN-BETA", "B1")
	if b, _ := os.ReadFile(filepath.Join(e.root, "PLAN-BETA.md")); string(b) != betaPlan {
		t.Fatalf("not put back:\n%s", b)
	}
	if !strings.Contains(out, "created T-1") || !strings.Contains(out, "doesn't name") {
		t.Fatalf("plan task: %s", out)
	}
}
