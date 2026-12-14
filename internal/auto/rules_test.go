package auto

import (
	"strings"
	"testing"

	"agent-watch/internal/config"
)

func rules() Rules {
	return Rules{Protect: append(config.DefaultProtect, "deploy/**", "docs/*.md", "PLAN.md"), MaxPlanBytes: 200} // PLAN.md: a project's own (D181)
}

// D170 (auto-loops A3): a plan the orchestrator may approve mentions no protected path, isn't
// too big, and its Loop is within today's budget. The first rule broken is the reason.
func TestCheckPlan(t *testing.T) {
	for _, tc := range []struct{ name, plan, want string }{
		{"clean", "1. Edit internal/cli/queue.go to add --json.\n2. Run go test ./...", ""},
		{"T-2's plan", "Step 1: replace PLAN.md with the new plan.", `mentions protected path "PLAN.md"`},
		{"backticked", "update `go.mod` to bump cobra", `"go.mod"`},
		{"glob dir", "add a workflow at .github/workflows/ci.yml", `".github/workflows/ci.yml" (protected: .github/**)`},
		{"glob any depth", "read config/prod/db_secret.yaml for the DSN.", `"config/prod/db_secret.yaml" (protected: **/*secret*)`},
		{"project glob", "change deploy/k8s/app.yaml", `(protected: deploy/**)`},
		{"aw dir", "touch .aw/aw.toml", `(protected: .aw/**)`},
		{"not a prefix match", "edit mygo.mod.txt and internal/deployer.go", ""},
		{"whole path only", "keep PLAN.md.orig and go.sum.bak", ""},
		{"* stays in its directory", "edit docs/specs/auto-loops.md", ""},
		{"* within it", "edit docs/README.md", `(protected: docs/*.md)`},
		{"too big", strings.Repeat("x", 201), "201 bytes, over max_plan_bytes (200)"},
		{"a word isn't a path", "There are no push credentials or secrets in the sandbox.", ""},
		{"a file is", "read credentials.json first", `"credentials.json" (protected: **/*credential*)`},
		{"a dir is", "list secrets/ for the keys", `"secrets/" (protected: **/*secret*)`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := rules().Check(tc.plan)
			if tc.want == "" && got != "" || tc.want != "" && !strings.Contains(got, tc.want) {
				t.Fatalf("Check = %q, want %q", got, tc.want)
			}
		})
	}
	r := rules()
	r.Protect = append(r.Protect, "Makefile")
	if got := r.Check("add a target to Makefile"); !strings.Contains(got, `"Makefile"`) {
		t.Fatalf("an exact protected name with no dot: %q", got)
	}
	r = rules()
	r.TokensPerDay, r.Spent = 1000, 1000
	if got := r.Check("fine"); !strings.Contains(got, "budget") {
		t.Fatalf("over budget: %q", got)
	}
}

// D181: with the defaults alone, a coxswain plan that names PLAN.md (the file its planner
// writes) isn't stopped.
func TestDefaultsAllowPlanFile(t *testing.T) {
	r := Rules{Protect: config.DefaultProtect, MaxPlanBytes: 8192}
	if got := r.Check("The workspace is read-only; the harness writes PLAN.md from my reply.\n- PLAN.md + final report"); got != "" {
		t.Fatalf("stopped: %q", got)
	}
}
