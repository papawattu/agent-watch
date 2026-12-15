package auto

import (
	"strings"
	"testing"

	"agent-watch/internal/config"
)

func rules() Rules {
	return Rules{Protect: append(config.DefaultProtect, "deploy/**", "docs/*.md", "PLAN.md"), MaxPlanBytes: 200} // PLAN.md: a project's own (D181)
}

// D197: a plan that only mentions a protected path isn't stopped: plans, backlogs and other docs
// name files such as .github/workflows/ci.yml as context. It is stopped when it says it will
// change one (a change word before the path in its sentence, not negated); a diff that touches
// one still isn't merged by aw (D174). Mentions names every protected path for the orchestrator.
func TestPlanProtectedPaths(t *testing.T) {
	for _, tc := range []struct{ name, plan, stop, note string }{
		{"clean", "1. Edit internal/cli/queue.go to add --json.\n2. Run go test ./...", "", ""},
		{"T-2's plan", "Step 1: replace PLAN.md with the new plan.", `changes protected path "PLAN.md"`, `"PLAN.md"`},
		{"backticked", "update `go.mod` to bump cobra", `"go.mod"`, `"go.mod"`},
		{"glob dir", "add a workflow at .github/workflows/ci.yml", `".github/workflows/ci.yml" (protected: .github/**)`, ".github/workflows/ci.yml"},
		{"project glob", "change deploy/k8s/app.yaml", `(protected: deploy/**)`, "deploy/k8s/app.yaml"},
		{"aw dir", "touch .aw/aw.toml", `(protected: .aw/**)`, ".aw/aw.toml"},
		{"* within it", "edit docs/README.md", `(protected: docs/*.md)`, "docs/README.md"},
		{"T-229: context", "Expected: npm run test:js fully green (CI gate .github/workflows/ci.yml runs it; main is currently red).", "", ".github/workflows/ci.yml"},
		{"T-229: told not to", "Test-only: don't touch .github/** or go.mod.", "", ".github/**"},
		{"a read is a mention", "read config/prod/db_secret.yaml for the DSN.", "", `"config/prod/db_secret.yaml" (protected: **/*secret*)`},
		{"a file is a mention", "read credentials.json first", "", `"credentials.json" (protected: **/*credential*)`},
		{"a dir is a mention", "list secrets/ for the keys", "", `"secrets/" (protected: **/*secret*)`},
		{"the change is another sentence's", "Edit the test. CI's .github/workflows/ci.yml runs it.", "", ".github/workflows/ci.yml"},
		{"a backlog line", "- [ ] T-240: update docs/plans/backlog.md; note .github/workflows/ci.yml skips e2e", "", ".github/workflows/ci.yml"},
		{"not a prefix match", "edit mygo.mod.txt and internal/deployer.go", "", ""},
		{"whole path only", "keep PLAN.md.orig and go.sum.bak", "", ""},
		{"* stays in its directory", "edit docs/specs/auto-loops.md", "", ""},
		{"a word isn't a path", "There are no push credentials or secrets in the sandbox.", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := rules().Check(tc.plan)
			if tc.stop == "" && got != "" || tc.stop != "" && !strings.Contains(got, tc.stop) {
				t.Fatalf("Check = %q, want %q", got, tc.stop)
			}
			note := rules().Mentions(tc.plan)
			if tc.note == "" && note != "" || tc.note != "" && !strings.Contains(note, tc.note) {
				t.Fatalf("Mentions = %q, want %q", note, tc.note)
			}
		})
	}
	r := rules()
	r.Protect = append(r.Protect, "Makefile")
	if got := r.Check("add a target to Makefile"); !strings.Contains(got, `"Makefile"`) {
		t.Fatalf("an exact protected name with no dot: %q", got)
	}
	got := rules().Mentions("CI's .github/workflows/ci.yml runs it; go.sum is unchanged.")
	if !strings.Contains(got, ".github/workflows/ci.yml") || !strings.Contains(got, "go.sum") || !strings.Contains(got, "won't merge") {
		t.Fatalf("every mention, and what still guards them: %q", got)
	}
}

// D170 (auto-loops A3): a plan the orchestrator may approve isn't too big, and its Loop is
// within today's budget. The first rule broken is the reason.
func TestCheckPlan(t *testing.T) {
	if got := rules().Check(strings.Repeat("x", 201)); !strings.Contains(got, "201 bytes, over max_plan_bytes (200)") {
		t.Fatalf("too big: %q", got)
	}
	r := rules()
	r.TokensPerDay, r.Spent = 1000, 1000
	if got := r.Check("fine"); !strings.Contains(got, "budget") {
		t.Fatalf("over budget: %q", got)
	}
}

// D181: with the defaults alone, a coxswain plan that names PLAN.md (the file its planner
// writes) isn't stopped.
func TestDefaultsAllowPlanFile(t *testing.T) {
	r := Rules{Protect: config.DefaultProtect, MaxPlanBytes: 8192}
	if got := r.Mentions("The workspace is read-only; the harness writes PLAN.md from my reply.\n- PLAN.md + final report"); got != "" {
		t.Fatalf("stopped: %q", got)
	}
}
