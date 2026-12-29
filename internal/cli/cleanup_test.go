package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/cleanup"
)

// D200 (scheduled-jobs S1): aw cleanup through the CLI with real git. Its first run removes
// nothing: the dry run is a decision ("first run: …", aw cleanup --approve), and a worktree with
// changes and old scratchpads are decisions with their commands. --approve arms the kinds and
// removes what the dry run listed; mail goes by aw mail purge's own rules. The built-in job
// "cleanup" is listed and runnable once it's on, does armed kinds by itself, and the summary
// shows its totals. The human only.
func TestCleanupCommand(t *testing.T) {
	t.Parallel()
	e := gitProject(t)
	root := e.root
	e.run("devops", "mail", "send", "qa", "-s", "old chatter", "-m", "x")
	e.clk = e.clk.Add(100 * time.Hour)
	e.git(root, "worktree", "add", "-q", "-B", "aw/builder-9/base", e.worktree("builder-9"), "main")
	e.git(root, "worktree", "add", "-q", "-B", "aw/builder-8/base", e.worktree("builder-8"), "main")
	os.WriteFile(filepath.Join(e.worktree("builder-8"), "wip.txt"), []byte("mine\n"), 0o644)
	e.git(root, "branch", "aw/builder-1/T-9", "main")
	scratch := filepath.Join(e.vars["CLAUDE_CODE_TMPDIR"], fmt.Sprintf("claude-%d", os.Getuid()), "s")
	os.MkdirAll(filepath.Join(scratch, "old-session"), 0o755)
	os.WriteFile(filepath.Join(scratch, "old-session", "f"), []byte(strings.Repeat("x", 2000)), 0o644)
	old := e.clk.Add(-8 * 24 * time.Hour)
	os.Chtimes(filepath.Join(scratch, "old-session"), old, old)

	e.fails("builder-1", "for the human", "cleanup")
	e.fails("", "with --approve", "cleanup", "worktrees")
	out := e.run("", "cleanup", "--dry-run")
	for _, want := range []string{"cleanup dry run: nothing changed", "worktrees  builder-9", "branches   aw/builder-1/T-9", "mail       qa",
		"Needs you (2):", "git -C .aw/worktrees/builder-8 status", "scratch: 1 folder", "Not armed: worktrees, branches, mail"} {
		if !strings.Contains(out, want) {
			t.Fatalf("dry run lacks %q:\n%s", want, out)
		}
	}
	if out := e.run("", "cleanup"); !strings.Contains(out, "cleanup: nothing removed") || !strings.Contains(out, "not armed") {
		t.Fatalf("nothing armed:\n%s", out)
	}
	if _, err := os.Stat(e.worktree("builder-9")); err != nil || unreadIn(e, "qa") != 1 {
		t.Fatalf("a run with nothing armed removed something: %v", err)
	}
	out = e.run("", "decisions")
	for _, want := range []string{"cleanup  new  first run: remove 1 worktree (", "delete 1 branch, mark 1 mail read", "aw cleanup --approve",
		"worktree .aw/worktrees/builder-8 (not in the team) has changes: ?? wip.txt", "find " + scratch} {
		if !strings.Contains(out, want) {
			t.Fatalf("decisions lack %q:\n%s", want, out)
		}
	}

	e.fails("", "report only", "cleanup", "--approve", "scratch")
	out = e.run("", "cleanup", "--approve")
	if !strings.Contains(out, "cleanup: 1 worktree (") || !strings.Contains(out, "1 branch, 1 mail marked read") {
		t.Fatalf("approve:\n%s", out)
	}
	if _, err := os.Stat(e.worktree("builder-9")); err == nil || unreadIn(e, "qa") != 0 || e.git(root, "branch", "--list", "aw/builder-1/T-9") != "" {
		t.Fatal("approve didn't remove what the dry run listed")
	}
	if b, err := os.ReadFile(filepath.Join(e.worktree("builder-8"), "wip.txt")); err != nil || string(b) != "mine\n" {
		t.Fatalf("the worktree with changes was touched: %v", err)
	}
	if _, err := os.Stat(filepath.Join(scratch, "old-session", "f")); err != nil {
		t.Fatal("a scratchpad was removed")
	}
	var rep cleanup.Report
	if err := json.Unmarshal([]byte(e.run("", "cleanup", "--json")), &rep); err != nil || !slices.Equal(rep.Armed, []string{"worktrees", "branches", "mail"}) {
		t.Fatalf("json: %v %+v", err, rep)
	}

	// The job: off outside auto mode until [schedule.cleanup]; then listed, run by itself.
	if out := e.run("", "schedule"); strings.Contains(out, "cleanup") {
		t.Fatalf("cleanup listed while off:\n%s", out)
	}
	e.appendConfig("[schedule.cleanup]\n\n[schedule.summary]\n")
	if out := e.run("", "schedule"); !strings.Contains(out, "cleanup  built-in  daily at 03:00") {
		t.Fatalf("cleanup not listed:\n%s", out)
	}
	e.git(root, "worktree", "add", "-q", "-B", "aw/builder-7/base", e.worktree("builder-7"), "main")
	if out := e.run("", "schedule", "run", "cleanup"); !strings.Contains(out, "builder-7") || !strings.Contains(out, "cleanup: ok") {
		t.Fatalf("schedule run cleanup:\n%s", out)
	}
	if _, err := os.Stat(e.worktree("builder-7")); err == nil {
		t.Fatal("an armed kind wasn't done by the job")
	}
	e.run("", "schedule", "run", "summary")
	if out := e.latest(""); !strings.Contains(out, "Cleanup: 2 worktrees (") || !strings.Contains(out, "builder-8") || strings.Contains(out, "first run") {
		t.Fatalf("the summary:\n%s", out)
	}
}

// D200: on by default in auto mode, like the summary; off = true turns it off there too.
func TestCleanupOnInAutoMode(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	p := e.project()
	if p.cleanupOn() {
		t.Fatal("on outside auto mode")
	}
	p.Config.Auto.Approve = "orchestrator"
	if !p.cleanupOn() {
		t.Fatal("off in auto mode")
	}
	p.Config.Schedule.CleanupOff = true
	if p.cleanupOn() {
		t.Fatal("off = true ignored")
	}
}
