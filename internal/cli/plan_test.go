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
