package cli

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/mail"
	"agent-watch/internal/remote"
	"agent-watch/internal/task"
)

// gitProject is an initialised project inside a git repo with one commit. The git identity
// comes from testenv (D17). .aw/ stays untracked, as in a fresh real project.
func gitProject(t *testing.T) *env {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test (-short)")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	e := initialised(t)
	e.git(e.root, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(e.root, "README.md"), []byte("hello\n"), 0o644)
	e.git(e.root, "add", "README.md")
	e.git(e.root, "commit", "-q", "-m", "init")
	return e
}

func (e *env) git(dir string, args ...string) string {
	e.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		e.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (e *env) worktree(agent string) string {
	return filepath.Join(e.root, ".aw", "worktrees", agent)
}

func (e *env) commit(dir, file, content, msg string) {
	e.t.Helper()
	os.MkdirAll(filepath.Dir(filepath.Join(dir, file)), 0o755)
	os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644)
	e.git(dir, "add", "-A")
	e.git(dir, "commit", "-q", "-m", msg)
}

func (e *env) latest(box string) string {
	e.t.Helper()
	return e.run(box, "mail", "read", "latest")
}

// toReview takes T-1 from new to in-review, with builder-1 committing feature.go on its task branch.
func (e *env) toReview() {
	e.t.Helper()
	e.run("", "task", "new", "-s", "Feature")
	e.run("orchestrator", "task", "assign", "T-1", "builder-1", "--reviewer", "reviewer")
	e.run("builder-1", "task", "start", "T-1")
	e.commit(e.worktree("builder-1"), "feature.go", "package feature\n", "feature")
	e.run("builder-1", "mail", "send", "reviewer", "-s", "Review T-1", "--kind", "review-request", "--task", "T-1", "-m", "please")
}

// R0 through the CLI: the cycle 7 bypass is closed.
func TestBuilderCannotApproveOwnWork(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.run("", "task", "new", "-s", "Feature")
	e.run("", "task", "assign", "T-1", "builder-1", "--reviewer", "reviewer")
	e.fails("builder-2", "owner", "mail", "send", "reviewer", "-s", "rr", "--kind", "review-request", "--task", "T-1", "-m", "x")
	e.run("builder-1", "mail", "send", "reviewer", "-s", "rr", "--kind", "review-request", "--task", "T-1", "-m", "x")
	e.fails("builder-1", "review", "mail", "send", "devops", "-s", "ok", "--kind", "approved", "--task", "T-1", "-m", "self")
	if n := countFiles(filepath.Join(e.root, ".aw", "mail", "devops", "new")); n != 0 {
		t.Fatalf("refused approval delivered (%d)", n)
	}
	e.run("reviewer", "mail", "reply", "latest", "--kind", "approved", "-m", "LGTM")
	if s := taskState(t, e, "T-1"); s != "approved" {
		t.Fatalf("state %s", s)
	}
}

// R0b + R0c + R1
func TestTaskBranchAndReviewCheckout(t *testing.T) {
	t.Parallel()
	e := gitProject(t)
	e.toReview()
	b := e.worktree("builder-1")
	if br := e.git(b, "branch", "--show-current"); br != "aw/builder-1/T-1" {
		t.Fatalf("builder worktree is on %q", br)
	}
	if show := e.run("", "task", "show", "T-1"); !strings.Contains(show, "Branch: aw/builder-1/T-1") {
		t.Fatalf("show:\n%s", show)
	}

	// R0c
	if mine := e.run("reviewer", "task", "mine"); !strings.Contains(mine, "T-1") {
		t.Fatalf("reviewer's mine should list the task under review:\n%s", mine)
	}
	if mine := e.run("builder-2", "task", "mine"); strings.Contains(mine, "T-1") {
		t.Fatalf("builder-2's mine:\n%s", mine)
	}

	// R1
	e.fails("builder-2", "review", "review", "checkout", "T-1")
	out := e.run("reviewer", "review", "checkout", "T-1")
	r := e.worktree("reviewer")
	tip := e.git(b, "rev-parse", "HEAD")
	if got := e.git(r, "rev-parse", "HEAD"); got != tip || !strings.Contains(out, "aw/builder-1/T-1") {
		t.Fatalf("reviewer HEAD %s, want %s (out %q)", got, tip, out)
	}
	if br := e.git(r, "branch", "--show-current"); br != "" {
		t.Fatalf("review checkout should be detached, on %q", br)
	}
	e.run("", "task", "new", "-s", "No branch yet")
	e.fails("reviewer", "T-2", "review", "checkout", "T-2")

	// The builder's second start (after changes-requested) returns to the same branch.
	e.run("reviewer", "mail", "reply", "latest", "--kind", "changes-requested", "-m", "1. add a test")
	if mine := e.run("reviewer", "task", "mine"); strings.Contains(mine, "T-1") {
		t.Fatalf("reviewer's mine should drop a task that left review:\n%s", mine)
	}
	e.git(b, "switch", "-q", "aw/builder-1/base")
	e.run("builder-1", "task", "start", "T-1")
	if br := e.git(b, "branch", "--show-current"); br != "aw/builder-1/T-1" {
		t.Fatalf("second start on %q", br)
	}
	if _, err := os.Stat(filepath.Join(b, "feature.go")); err != nil {
		t.Fatal("second start lost the task's commits")
	}
}

// R0b: a git failure means the task doesn't start.
func TestStartFailsCleanly(t *testing.T) {
	t.Parallel()
	e := gitProject(t)
	e.run("", "task", "new", "-s", "Feature")
	e.run("", "task", "assign", "T-1", "builder-1")
	e.run("", "up", "--no-watch", "builder-1") // creates the worktree
	os.WriteFile(filepath.Join(e.worktree("builder-1"), "README.md"), []byte("dirty\n"), 0o644)
	e.git(e.root, "switch", "-q", "-c", "other")
	e.commit(e.root, "README.md", "other readme\n", "conflicting")
	e.git(e.root, "switch", "-q", "main")
	e.git(e.root, "merge", "-q", "other")
	e.fails("builder-1", "README.md", "task", "start", "T-1")
	if s := taskState(t, e, "T-1"); s != "assigned" {
		t.Fatalf("task started despite the git failure: %s", s)
	}
}

// R3 + D19: merge, refusals that change nothing, and a conflict sent back to the builder.
func TestMerge(t *testing.T) {
	t.Parallel()
	e := gitProject(t)
	e.toReview()
	head0 := e.git(e.root, "rev-parse", "HEAD")
	e.fails("devops", "approved", "merge", "T-1")
	if e.git(e.root, "rev-parse", "HEAD") != head0 {
		t.Fatal("merging a task that isn't approved moved main")
	}
	e.run("reviewer", "mail", "reply", "latest", "--kind", "approved", "-m", "LGTM")
	e.fails("reviewer", "merge", "merge", "T-1")

	head := e.git(e.root, "rev-parse", "HEAD")
	os.WriteFile(filepath.Join(e.root, "README.md"), []byte("local edit\n"), 0o644)
	e.fails("devops", "README.md", "merge", "T-1")
	e.git(e.root, "checkout", "README.md")
	e.git(e.root, "switch", "-q", "-c", "elsewhere")
	e.fails("devops", "main", "merge", "T-1")
	e.git(e.root, "switch", "-q", "main")
	if e.git(e.root, "rev-parse", "HEAD") != head || taskState(t, e, "T-1") != "approved" {
		t.Fatal("a refused merge changed something")
	}

	out := e.run("devops", "merge", "T-1")
	if !strings.Contains(out, "merged T-1") {
		t.Fatalf("merge output: %s", out)
	}
	if _, err := os.Stat(filepath.Join(e.root, "feature.go")); err != nil {
		t.Fatal("feature.go not on main")
	}
	if msg := e.git(e.root, "log", "-1", "--format=%s"); !strings.Contains(msg, "T-1") {
		t.Fatalf("merge commit message %q", msg)
	}
	if s := taskState(t, e, "T-1"); s != "in-qa" {
		t.Fatalf("after merge: %s", s)
	}
	if m := e.latest("qa"); !strings.Contains(m, "Kind: merged") || !strings.Contains(m, "Task: T-1") || !strings.Contains(m, "From: devops") {
		t.Errorf("qa didn't get the merged mail:\n%s", m)
	}
	if got := e.got("merged"); got != "qa" || !strings.HasSuffix(strings.SplitN(out, "\n", 2)[0], "; told qa") { // D232
		t.Errorf("merged went to %q; output %s", got, out)
	}
}

func TestMergeConflictGoesBackToBuilder(t *testing.T) {
	t.Parallel()
	e := gitProject(t)
	e.run("", "task", "new", "-s", "Readme")
	e.run("orchestrator", "task", "assign", "T-1", "builder-1", "--reviewer", "reviewer")
	e.run("builder-1", "task", "start", "T-1")
	e.commit(e.worktree("builder-1"), "README.md", "builder's readme\n", "readme")
	e.run("builder-1", "mail", "send", "reviewer", "-s", "rr", "--kind", "review-request", "--task", "T-1", "-m", "x")
	e.run("reviewer", "mail", "reply", "latest", "--kind", "approved", "-m", "ok")
	e.commit(e.root, "README.md", "main's readme\n", "main moved")
	head := e.git(e.root, "rev-parse", "HEAD")

	e.fails("devops", "README.md", "merge", "T-1")
	if e.git(e.root, "rev-parse", "HEAD") != head || e.git(e.root, "status", "--porcelain", "--untracked-files=no") != "" {
		t.Fatal("main changed after a conflicting merge")
	}
	if s := taskState(t, e, "T-1"); s != "changes-requested" {
		t.Fatalf("state %s", s)
	}
	m := e.latest("builder-1")
	if !strings.Contains(m, "From: devops") || !strings.Contains(m, "Kind: changes-requested") || !strings.Contains(m, "README.md") {
		t.Fatalf("builder's conflict mail:\n%s", m)
	}
}

// R2c
func TestCheckWrites(t *testing.T) {
	t.Parallel()
	e := gitProject(t)
	e.run("", "up", "--no-watch", "qa", "builder-1")
	if out := e.run("", "check"); !strings.Contains(out, "no violations") {
		t.Fatalf("clean check: %s", out)
	}
	e.commit(e.worktree("qa"), "tests/e2e/login_test.go", "package e2e\n", "e2e")
	e.commit(e.worktree("builder-1"), "src/anything.go", "package src\n", "fine for builders")
	if out := e.run("", "check"); !strings.Contains(out, "no violations") {
		t.Fatalf("allowed writes flagged: %s", out)
	}
	e.commit(e.worktree("qa"), "src/fix.go", "package src\n", "qa fixes product code")
	out, err := e.runIn("", "", "check")
	if err == nil || !strings.Contains(out, "qa") || !strings.Contains(out, "src/fix.go") || strings.Contains(out, "login_test.go") || strings.Contains(out, "anything.go") {
		t.Fatalf("check: err=%v\n%s", err, out)
	}
}

// D174 (auto-loops A5): the watcher's merge by rules refuses a diff touching a protected path,
// waits while the main checkout isn't clean on the integration branch, and otherwise merges as
// aw merge does, as the merge holder (or the watcher with none).
func TestAutoMerge(t *testing.T) {
	t.Parallel()
	e := gitProject(t)
	e.toReview()
	e.run("reviewer", "mail", "reply", "latest", "--kind", "approved", "-m", "LGTM")
	d := e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "")
	p, err := d.load()
	if err != nil {
		t.Fatal(err)
	}
	tk, _ := p.Tasks.Get("T-1")
	// A protected path in the diff: refused, main untouched.
	wt := e.worktree("builder-1")
	e.commit(wt, ".github/workflows/ci.yml", "on: push\n", "ci")
	head0 := e.git(e.root, "rev-parse", "HEAD")
	if m := p.autoMerge(tk); !strings.Contains(m.Refused, ".github/workflows/ci.yml") || !strings.Contains(m.Refused, ".github/**") {
		t.Fatalf("protected: %+v", m)
	}
	e.git(wt, "reset", "-q", "--hard", "HEAD~1")
	// A dirty checkout: wait.
	os.WriteFile(filepath.Join(e.root, "README.md"), []byte("local edit\n"), 0o644)
	if m := p.autoMerge(tk); !strings.Contains(m.Wait, "uncommitted") {
		t.Fatalf("dirty: %+v", m)
	}
	e.git(e.root, "checkout", "README.md")
	if e.git(e.root, "rev-parse", "HEAD") != head0 {
		t.Fatal("a refused or waiting merge moved main")
	}
	m := p.autoMerge(tk)
	if m.Merged == "" || m.Err != nil {
		t.Fatalf("merge: %+v", m)
	}
	if s := taskState(t, e, "T-1"); s != "in-qa" {
		t.Fatalf("after merge: %s", s)
	}
	if got := e.latest("qa"); !strings.Contains(got, "Kind: merged") || !strings.Contains(got, "From: devops") {
		t.Fatalf("merged mail from the merge holder:\n%s", got)
	}
}

// D175 (auto-loops A5): after merging by rules, [auto] after_merge_check runs in the main
// checkout before anyone is told. A failure reverts the merge, files an urgent bug with the
// output, blocks the task and tells the human; qa never gets a merged mail. A pass goes on as
// before; with no qa agent the watcher passes QA and accepts.
func TestAutoMergeCheck(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, check, team string
	}{
		{"fails", "echo broke the build; exit 3", ""},
		{"passes", `test -f feature.go && test "$AW_TASK" = T-1 && test "$(git rev-parse HEAD)" = "$AW_MERGE_HEAD"`, ""},
		{"no qa", "true", "[team]\norchestrator = 1\nbuilder = 2\nreviewer = 1\ndevops = 1\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := gitProject(t)
			cfg := filepath.Join(e.root, ".aw", "aw.toml")
			raw, _ := os.ReadFile(cfg)
			if tc.team != "" {
				raw = []byte(tc.team)
			}
			os.WriteFile(cfg, append(raw, []byte("\n[auto]\nmerge = \"rules\"\nafter_merge_check = \""+strings.ReplaceAll(tc.check, `"`, `\"`)+"\"\n")...), 0o644)
			e.toReview()
			e.run("reviewer", "mail", "reply", "latest", "--kind", "approved", "-m", "LGTM")
			d := e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "")
			p, err := d.load()
			if err != nil {
				t.Fatal(err)
			}
			p.checkGrace = time.Minute // the check is quick, but not always on a loaded machine
			tk, _ := p.Tasks.Get("T-1")
			head0 := e.git(e.root, "rev-parse", "HEAD")
			m := p.autoMerge(tk)
			switch tc.name {
			case "fails":
				if m.Reverted == "" || m.Merged != "" || m.Err != nil {
					t.Fatalf("result: %+v", m)
				}
				if _, err := os.Stat(filepath.Join(e.root, "feature.go")); err == nil {
					t.Fatal("the merge wasn't reverted")
				}
				if e.git(e.root, "rev-parse", "HEAD~2") != head0 || !strings.Contains(e.git(e.root, "log", "-1", "--format=%s"), "Revert") {
					t.Fatalf("history: %s", e.git(e.root, "log", "--oneline", "-3"))
				}
				if s := taskState(t, e, "T-1"); s != "blocked" {
					t.Fatalf("task: %s", s)
				}
				bug, err := p.Tasks.Get(m.Reverted)
				if err != nil || bug.Type != "bug" || bug.Parent != "T-1" || bug.Priority != "urgent" || !strings.Contains(bug.Body, "broke the build") {
					t.Fatalf("bug: %+v %v", bug, err)
				}
				if got := e.run("", "mail", "read", "latest"); !strings.Contains(got, "reverted") || !strings.Contains(got, m.Reverted) || !strings.Contains(got, "broke the build") {
					t.Fatalf("human:\n%s", got)
				}
				if n := countFiles(filepath.Join(e.root, ".aw", "mail", "qa", "new")); n != 0 {
					t.Fatalf("qa was told about a reverted merge (%d)", n)
				}
			case "passes":
				if m.Merged == "" || taskState(t, e, "T-1") != "in-qa" || !strings.Contains(e.latest("qa"), "Kind: merged") {
					t.Fatalf("result: %+v %s", m, taskState(t, e, "T-1"))
				}
			case "no qa":
				if m.Merged == "" || taskState(t, e, "T-1") != "accepted" {
					t.Fatalf("result: %+v %s", m, taskState(t, e, "T-1"))
				}
				if a, b, c := e.got("merged"), e.got("qa-passed"), e.got("accepted"); a != "human" || b != "" || c != "" { // D232
					t.Fatalf("merged to %q, qa-passed to %q, accepted to %q", a, b, c)
				}
			}
		})
	}
}

// D183: a slow after_merge_check runs in the background. The tick that merges waits checkGrace,
// then goes on; until the check ends the task waits, and so does any other merge. A watcher that
// stopped mid-check runs it again from its file. A pass tells qa; a fail reverts.
// D195: a task blocked while its check after merging runs (pixme's T-226, blocked by the
// orchestrator after the merge) no longer comes to autoMerge, so its check was never settled and
// every other merge waited behind it. The next merge's tick settles it: a failed check is
// reverted and a bug filed, the task staying blocked; a passing one keeps the merge and says so.
func TestAutoMergeCheckSettledWhenBlocked(t *testing.T) {
	t.Parallel()
	for _, pass := range []bool{true, false} {
		t.Run(fmt.Sprint("pass=", pass), func(t *testing.T) {
			e := gitProject(t)
			gate := filepath.Join(t.TempDir(), "go")
			result := "true"
			if !pass {
				result = "echo e2e failed; false"
			}
			check := fmt.Sprintf("while [ ! -f %s ]; do sleep 0.02; done; %s", gate, result)
			cfg := filepath.Join(e.root, ".aw", "aw.toml")
			raw, _ := os.ReadFile(cfg)
			os.WriteFile(cfg, append(raw, []byte("\n[auto]\nmerge = \"rules\"\nafter_merge_check = \""+strings.ReplaceAll(check, `"`, `\"`)+"\"\n")...), 0o644)
			e.toReview()
			e.run("reviewer", "mail", "reply", "latest", "--kind", "approved", "-m", "LGTM")
			p, err := e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "").load()
			if err != nil {
				t.Fatal(err)
			}
			p.checkGrace = 20 * time.Millisecond
			tk, _ := p.Tasks.Get("T-1")
			if m := p.autoMerge(tk); !strings.Contains(m.Wait, "after_merge_check running") {
				t.Fatalf("first tick: %+v", m)
			}
			if _, err := p.Tasks.Block(mail.Human, "T-1", "hold it"); err != nil {
				t.Fatal(err)
			}
			other := &task.Task{ID: "T-9", Branch: "aw/builder-1/T-9"}
			if m := p.autoMerge(other); !strings.Contains(m.Wait, "T-1's check after merging is running") {
				t.Fatalf("while it runs: %+v", m)
			}
			os.WriteFile(gate, nil, 0o644)
			deadline := time.Now().Add(10 * time.Second)
			m := p.autoMerge(other)
			for ; strings.Contains(m.Wait, "T-1's check"); m = p.autoMerge(other) {
				if time.Now().After(deadline) {
					t.Fatalf("never settled: %+v", m)
				}
				time.Sleep(20 * time.Millisecond)
			}
			if fs, _ := filepath.Glob(p.checkFile("*")); len(fs) != 0 {
				t.Fatalf("check file left: %v", fs)
			}
			if st := taskState(t, e, "T-1"); st != "blocked" {
				t.Fatalf("T-1 is %s", st)
			}
			_, merged := os.Stat(filepath.Join(e.root, "feature.go"))
			human := e.latest("") // the human's inbox
			if pass {
				if merged != nil || !strings.Contains(human, "T-1") || !strings.Contains(human, "passed") {
					t.Fatalf("pass: merged=%v human mail:\n%s", merged == nil, human)
				}
			} else {
				if merged == nil {
					t.Fatal("not reverted")
				}
				ts, _ := p.Tasks.List()
				var bug *task.Task
				for _, x := range ts {
					if x.ID != "T-1" && strings.Contains(x.Body, "e2e failed") {
						bug = x
					}
				}
				if bug == nil || !strings.Contains(human, "reverted") {
					t.Fatalf("no bug, or the human wasn't told: %+v\n%s", bug, human)
				}
			}
		})
	}
}

// D199: [auto] before_merge_check runs on a trial merge of the approved branch into the
// integration branch, in a worktree of its own, before anything merges. It gets AW_TASK,
// AW_MERGE_HEAD (the trial merge) and AW_HOME, so a check written for after_merge_check runs
// unchanged, aw run included. A failure merges nothing: the task goes back to its owner as
// changes-requested with the output. A pass merges; when the real merge's tree is the one
// checked, after_merge_check is skipped, and when the integration branch moved meanwhile it
// runs. A slow check runs in the background like D183's, and holds other merges.
// Not parallel: it sets environment variables, for the check to read.
func TestAutoMergeBeforeCheck(t *testing.T) {
	setup := func(t *testing.T, before string) (*env, *project, string, string) {
		e := gitProject(t)
		after := filepath.Join(t.TempDir(), "after-ran")
		cfg := filepath.Join(e.root, ".aw", "aw.toml")
		raw, _ := os.ReadFile(cfg)
		esc := func(s string) string { return strings.ReplaceAll(s, `"`, `\"`) }
		os.WriteFile(cfg, append(raw, []byte("\n[auto]\nmerge = \"rules\"\nbefore_merge_check = \""+esc(before)+"\"\nafter_merge_check = \""+esc("touch "+after)+"\"\n")...), 0o644)
		e.toReview()
		e.run("reviewer", "mail", "reply", "latest", "--kind", "approved", "-m", "LGTM")
		p, err := e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "").load()
		if err != nil {
			t.Fatal(err)
		}
		p.checkGrace = 200 * time.Millisecond
		return e, p, e.git(e.root, "rev-parse", "HEAD"), after
	}
	worktrees := func(e *env) int { return strings.Count(e.git(e.root, "worktree", "list"), "\n") + 1 }
	settle := func(t *testing.T, p *project, tk *task.Task) remote.MergeResult { // ticks until the check is done
		deadline := time.Now().Add(20 * time.Second)
		m := p.autoMerge(tk)
		for strings.Contains(m.Wait, "before_merge_check running") && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
			m = p.autoMerge(tk)
		}
		return m
	}
	t.Run("fails", func(t *testing.T) {
		e, p, head0, after := setup(t, "echo e2e red; false")
		n := worktrees(e)
		tk, _ := p.Tasks.Get("T-1")
		m := settle(t, p, tk)
		if m.Checked == "" || m.Merged != "" || m.Err != nil {
			t.Fatalf("result: %+v", m)
		}
		if e.git(e.root, "rev-parse", "HEAD") != head0 {
			t.Fatal("a failed check before merging moved main")
		}
		if s := taskState(t, e, "T-1"); s != "changes-requested" {
			t.Fatalf("task: %s", s)
		}
		if got := e.latest("builder-1"); !strings.Contains(got, "Kind: changes-requested") || !strings.Contains(got, "e2e red") {
			t.Fatalf("owner:\n%s", got)
		}
		if _, err := os.Stat(after); err == nil {
			t.Fatal("after_merge_check ran with nothing merged")
		}
		if worktrees(e) != n {
			t.Fatalf("trial worktree left:\n%s", e.git(e.root, "worktree", "list"))
		}
		if fs, _ := filepath.Glob(p.preFile("*")); len(fs) != 0 {
			t.Fatalf("state left: %v", fs)
		}
	})
	t.Run("passes", func(t *testing.T) {
		check := `test -f feature.go && test "$AW_TASK" = T-1 && test "$(git rev-parse HEAD)" = "$AW_MERGE_HEAD" && test "$AW_HOME" = "$EXPECT_HOME" && test "$(git rev-parse HEAD^1)" = "$EXPECT_BASE" && test "$(pwd -P)" != "$EXPECT_ROOT"`
		e, p, head0, after := setup(t, check)
		t.Setenv("EXPECT_HOME", filepath.Join(e.root, ".aw"))
		t.Setenv("EXPECT_BASE", head0)
		root, _ := filepath.EvalSymlinks(e.root)
		t.Setenv("EXPECT_ROOT", root)
		n := worktrees(e)
		tk, _ := p.Tasks.Get("T-1")
		m := settle(t, p, tk)
		if m.Merged == "" || m.Err != nil || taskState(t, e, "T-1") != "in-qa" {
			t.Fatalf("result: %+v %s", m, taskState(t, e, "T-1"))
		}
		if e.git(e.root, "rev-parse", "HEAD^1") != head0 {
			t.Fatalf("history: %s", e.git(e.root, "log", "--oneline", "-3"))
		}
		if _, err := os.Stat(after); err == nil {
			t.Fatal("after_merge_check ran on the tree already checked")
		}
		if worktrees(e) != n {
			t.Fatalf("trial worktree left:\n%s", e.git(e.root, "worktree", "list"))
		}
	})
	t.Run("background", func(t *testing.T) {
		gate := filepath.Join(t.TempDir(), "go")
		e, p, head0, after := setup(t, fmt.Sprintf("while [ ! -f %s ]; do sleep 0.02; done", gate))
		tk, _ := p.Tasks.Get("T-1")
		if m := p.autoMerge(tk); !strings.Contains(m.Wait, "before_merge_check running") {
			t.Fatalf("first tick: %+v", m)
		}
		other := &task.Task{ID: "T-9", Branch: "aw/builder-1/T-9"}
		if m := p.autoMerge(other); !strings.Contains(m.Wait, "T-1's check before merging is running") {
			t.Fatalf("while it runs: %+v", m)
		}
		if e.git(e.root, "rev-parse", "HEAD") != head0 {
			t.Fatal("merged while the check ran")
		}
		e.commit(e.root, "other.txt", "x\n", "main moves on") // the checked tree is no longer the merge's
		os.WriteFile(gate, nil, 0o644)
		deadline := time.Now().Add(10 * time.Second)
		m := p.autoMerge(tk)
		for ; m.Wait != ""; m = p.autoMerge(tk) {
			if time.Now().After(deadline) {
				t.Fatalf("never settled: %+v", m)
			}
			time.Sleep(20 * time.Millisecond)
		}
		for m.Merged == "" && m.Err == nil && time.Now().Before(deadline) { // the after check's turn
			time.Sleep(20 * time.Millisecond)
			m = p.autoMerge(tk)
		}
		if _, err := os.Stat(filepath.Join(e.root, "feature.go")); err != nil {
			t.Fatalf("not merged: %+v", m)
		}
		if _, err := os.Stat(after); err != nil {
			t.Fatal("main moved since the check, but after_merge_check didn't run")
		}
	})
}

// D243: how long a check may take, and how long a tick waits for it, are the project's own, so two
// projects in one process don't share them. Every project starts with the defaults.
func TestCheckLimitsPerProject(t *testing.T) {
	t.Parallel()
	p, other := initialised(t).project(), initialised(t).project()
	for _, p := range []*project{p, other} {
		if p.checkTimeout != 30*time.Minute || p.checkGrace != 2*time.Second {
			t.Fatalf("defaults: timeout %s, grace %s", p.checkTimeout, p.checkGrace)
		}
	}
	p.checkTimeout = 50 * time.Millisecond
	if out, err := p.runHook(p.Root, "exec sleep 60"); err == nil {
		t.Fatalf("a check outlived its project's limit: %q", out)
	}
	if out, err := other.runHook(other.Root, "sleep 0.2; echo done"); err != nil || out != "done\n" {
		t.Fatalf("another project's limit stopped it: %q %v", out, err)
	}
}

func TestAutoMergeCheckBackground(t *testing.T) {
	t.Parallel()
	for _, pass := range []bool{true, false} {
		t.Run(fmt.Sprint("pass=", pass), func(t *testing.T) {
			e := gitProject(t)
			gate := filepath.Join(t.TempDir(), "go")
			result := "true"
			if !pass {
				result = "echo e2e failed; false"
			}
			check := fmt.Sprintf("while [ ! -f %s ]; do sleep 0.02; done; %s", gate, result)
			cfg := filepath.Join(e.root, ".aw", "aw.toml")
			raw, _ := os.ReadFile(cfg)
			os.WriteFile(cfg, append(raw, []byte("\n[auto]\nmerge = \"rules\"\nafter_merge_check = \""+strings.ReplaceAll(check, `"`, `\"`)+"\"\n")...), 0o644)
			e.toReview()
			e.run("reviewer", "mail", "reply", "latest", "--kind", "approved", "-m", "LGTM")
			load := func() *project {
				p, err := e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "").load()
				if err != nil {
					t.Fatal(err)
				}
				p.checkGrace = 20 * time.Millisecond
				return p
			}
			p := load()
			tk, _ := p.Tasks.Get("T-1")
			m := p.autoMerge(tk)
			if !strings.Contains(m.Wait, "after_merge_check running") || m.Merged != "" {
				t.Fatalf("first tick: %+v", m)
			}
			if _, err := os.Stat(filepath.Join(e.root, "feature.go")); err != nil {
				t.Fatal("not merged while the check runs")
			}
			if n := countFiles(filepath.Join(e.root, ".aw", "mail", "qa", "new")); n != 0 {
				t.Fatalf("qa told before the check passed (%d)", n)
			}
			other := &task.Task{ID: "T-9", Branch: "aw/builder-1/T-9"}
			if m := p.autoMerge(other); !strings.Contains(m.Wait, "T-1's check after merging is running") {
				t.Fatalf("another merge: %+v", m)
			}
			// The watcher restarts: a new project finds the file and runs the check again, without
			// the checks before a merge (a dirty checkout would hold a new merge, not this one).
			p = load()
			feature := filepath.Join(e.root, "feature.go")
			orig, _ := os.ReadFile(feature)
			os.WriteFile(feature, append(orig, "// dirty\n"...), 0o644)
			if m := p.autoMerge(tk); !strings.Contains(m.Wait, "after_merge_check running") {
				t.Fatalf("after a restart: %+v", m)
			}
			os.WriteFile(feature, orig, 0o644)
			os.WriteFile(gate, nil, 0o644)
			deadline := time.Now().Add(10 * time.Second)
			for m.Wait = "x"; m.Wait != ""; time.Sleep(20 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("still waiting: %+v", m)
				}
				m = p.autoMerge(tk)
			}
			if pass {
				if m.Merged == "" || taskState(t, e, "T-1") != "in-qa" || !strings.Contains(e.latest("qa"), "Kind: merged") {
					t.Fatalf("pass: %+v %s", m, taskState(t, e, "T-1"))
				}
			} else {
				if m.Reverted == "" || taskState(t, e, "T-1") != "blocked" {
					t.Fatalf("fail: %+v %s", m, taskState(t, e, "T-1"))
				}
				if _, err := os.Stat(filepath.Join(e.root, "feature.go")); err == nil {
					t.Fatal("not reverted")
				}
				if bug, _ := p.Tasks.Get(m.Reverted); bug == nil || !strings.Contains(bug.Body, "e2e failed") {
					t.Fatalf("bug: %+v", bug)
				}
			}
			if fs, _ := filepath.Glob(p.checkFile("*")); len(fs) != 0 {
				t.Fatalf("check file left: %v", fs)
			}
			if m := p.autoMerge(other); strings.Contains(m.Wait, "check after merging") {
				t.Fatalf("others still held: %+v", m)
			}
		})
	}
}

// D190: after aw reverted a merge, merging the task again re-applies it (a revert of the revert)
// rather than "merging" nothing; a branch already in main with no revert isn't merged again.
func TestAutoMergeAfterRevert(t *testing.T) {
	t.Parallel()
	e := gitProject(t)
	flag := filepath.Join(t.TempDir(), "pass")
	check := fmt.Sprintf("test -f %s && test -f feature.go", flag)
	cfg := filepath.Join(e.root, ".aw", "aw.toml")
	raw, _ := os.ReadFile(cfg)
	os.WriteFile(cfg, append(raw, []byte("\n[auto]\nmerge = \"rules\"\nafter_merge_check = \""+strings.ReplaceAll(check, `"`, `\"`)+"\"\n")...), 0o644)
	e.toReview()
	e.run("reviewer", "mail", "reply", "latest", "--kind", "approved", "-m", "LGTM")
	p, err := e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "").load()
	if err != nil {
		t.Fatal(err)
	}
	p.checkGrace = time.Minute // the check is quick, but not always on a loaded machine
	tk, _ := p.Tasks.Get("T-1")
	if m := p.autoMerge(tk); m.Reverted == "" {
		t.Fatalf("first merge should fail its check: %+v", m)
	}
	if _, err := os.Stat(filepath.Join(e.root, "feature.go")); err == nil {
		t.Fatal("not reverted")
	}
	p.Tasks.Unblock(mail.Human, "T-1")
	os.WriteFile(flag, nil, 0o644)
	tk, _ = p.Tasks.Get("T-1")
	m := p.autoMerge(tk)
	if m.Merged == "" || m.Err != nil {
		t.Fatalf("re-merge: %+v", m)
	}
	if _, err := os.Stat(filepath.Join(e.root, "feature.go")); err != nil {
		t.Fatal("the change isn't back on main")
	}
	if s := e.git(e.root, "log", "-1", "--format=%s"); !strings.HasPrefix(s, "Reapply T-1:") {
		t.Fatalf("head: %s", s)
	}
	if s := taskState(t, e, "T-1"); s != "in-qa" {
		t.Fatalf("task: %s", s)
	}
	// Already in main, and re-applied since the revert: nothing to merge, and aw says so.
	if _, err := mergeBranch(p, mail.Watcher, tk); err == nil || !strings.Contains(err.Error(), "nothing to merge") {
		t.Fatalf("a second time: %v", err)
	}
}
