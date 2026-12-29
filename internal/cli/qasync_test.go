package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// toApproved takes T-1 to approved, with qa's worktree created on its base.
func toApproved(t *testing.T) *env {
	e := gitProject(t)
	e.run("", "up", "--no-watch", "qa")
	e.toReview()
	e.run("reviewer", "mail", "reply", "latest", "--kind", "approved", "-m", "LGTM")
	return e
}

// Q1 + Q3 (D89, D90)
func TestMergeSyncsQA(t *testing.T) {
	t.Parallel()
	e := toApproved(t)
	e.run("", "up", "--no-watch", "builder-2") // clean, on its base, and behind main: syncable but not qa
	q, b := e.worktree("qa"), e.worktree("builder-2")
	bHead := e.git(b, "rev-parse", "HEAD")
	out := e.run("devops", "merge", "T-1")
	main := e.git(e.root, "rev-parse", "HEAD")
	if got := e.git(q, "rev-parse", "HEAD"); got != main {
		t.Fatalf("qa at %s, main at %s", got, main)
	}
	if br := e.git(q, "branch", "--show-current"); br != "aw/qa/base" {
		t.Fatalf("qa on %q", br)
	}
	if _, err := os.Stat(filepath.Join(q, "feature.go")); err != nil {
		t.Fatal("qa's worktree lacks the merged file")
	}
	if !strings.Contains(out, "qa's worktree is now at") {
		t.Fatalf("output: %s", out)
	}
	if m := e.latest("qa"); !strings.Contains(m, "qa's worktree is now at "+main[:10]) {
		t.Fatalf("qa's merged mail:\n%s", m)
	}
	if got := e.git(b, "rev-parse", "HEAD"); got != bHead {
		t.Fatal("builder-2's worktree moved (rule 37: only qa worktrees follow main)")
	}
}

// Q2: aw never moves a worktree qa is using.
func TestMergeLeavesBusyQAAlone(t *testing.T) {
	t.Parallel()
	for name, setup := range map[string]struct {
		prep    func(e *env, q string)
		mention string
	}{
		"dirty": {func(e *env, q string) {
			os.WriteFile(filepath.Join(q, "README.md"), []byte("qa edit\n"), 0o644)
		}, "uncommitted"},
		"other branch": {func(e *env, q string) { e.git(q, "switch", "-q", "-c", "qa-scratch") }, "qa-scratch"},
		"own commit": {func(e *env, q string) {
			e.commit(q, "qa/T-1.md", "plan\n", "qa plan")
		}, "commits of its own"},
	} {
		t.Run(name, func(t *testing.T) {
			e := toApproved(t)
			q := e.worktree("qa")
			setup.prep(e, q)
			before := e.git(q, "rev-parse", "HEAD")
			out := e.run("devops", "merge", "T-1")
			if !strings.Contains(out, "merged T-1") {
				t.Fatalf("the merge itself must succeed: %s", out)
			}
			if got := e.git(q, "rev-parse", "HEAD"); got != before {
				t.Fatal("qa's worktree moved")
			}
			if !strings.Contains(out, setup.mention) {
				t.Fatalf("output lacks %q: %s", setup.mention, out)
			}
			if m := e.latest("qa"); !strings.Contains(m, "wasn't updated") || !strings.Contains(m, setup.mention) {
				t.Fatalf("qa's mail:\n%s", m)
			}
		})
	}
}

// Q4: the watcher catches merges done outside aw.
func TestWatchSyncsQA(t *testing.T) {
	t.Parallel()
	e := gitProject(t)
	e.run("", "up", "--no-watch", "qa")
	e.git(e.root, "switch", "-q", "-c", "hotfix")
	e.commit(e.root, "fix.go", "package fix\n", "fix")
	e.git(e.root, "switch", "-q", "main")
	e.git(e.root, "merge", "-q", "--no-ff", "-m", "hotfix", "hotfix")
	out := e.run("", "watch", "--once")
	if !strings.Contains(out, "synced qa's worktree") {
		t.Fatalf("watch output: %s", out)
	}
	if e.git(e.worktree("qa"), "rev-parse", "HEAD") != e.git(e.root, "rev-parse", "HEAD") {
		t.Fatal("qa not synced")
	}
	if out := e.run("", "watch", "--once"); strings.Contains(out, "synced qa's") {
		t.Fatalf("an up-to-date worktree is reported again: %s", out)
	}
}
