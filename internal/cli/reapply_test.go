package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/task"
)

// fixedTask sends a merged and reverted task back to its owner, who commits file, if any, to the same branch,
// and takes it to approved again. prepare, if set, runs in the owner's worktree before the commit.
func (e *env) fixedTask(id, owner, file, text string, prepare func(dir string)) {
	e.t.Helper()
	e.run("", "task", "list") // notices the revert
	switch e.onFile(id).State {
	case task.Blocked:
		e.run("", "task", "unblock", id)
	}
	if e.onFile(id).State == task.Approved {
		e.run("devops", "mail", "send", owner, "-s", "fix it", "--kind", "changes-requested", "--task", id, "-m", "it breaks")
	}
	e.run(owner, "task", "start", id)
	dir := e.worktree(owner)
	if prepare != nil {
		prepare(dir)
	}
	if file != "" {
		e.commit(dir, file, text, "fix "+file)
	}
	e.run(owner, "mail", "send", "reviewer", "-s", "Again "+id, "--kind", "review-request", "--task", id, "-m", "please")
	e.run("reviewer", "mail", "send", "devops", "-s", "ok", "--kind", "approved", "--task", id, "-m", "LGTM")
}

func (e *env) onMain(want bool, files ...string) {
	e.t.Helper()
	for _, f := range files {
		if _, err := os.Stat(filepath.Join(e.root, f)); (err == nil) != want {
			e.t.Fatalf("%s on main: %v, want %v\n%s", f, err == nil, want, e.git(e.root, "log", "--oneline", "--graph"))
		}
	}
}

// wantOut checks how many reverts keep T-1's work off main.
func (e *env) wantOut(n int) {
	e.t.Helper()
	p := e.project()
	if rs, err := p.takenOut(e.onFile("T-1"), "main"); err != nil || len(rs) != n {
		e.t.Fatalf("taken out by %v, %v; want %d", rs, err, n)
	}
}

func (e *env) revertHead() {
	e.t.Helper()
	args := []string{"revert", "--no-edit", "HEAD"}
	if strings.Contains(e.git(e.root, "log", "-1", "--format=%P"), " ") {
		args = []string{"revert", "-m", "1", "--no-edit", "HEAD"}
	}
	e.git(e.root, args...)
}

// untouched checks that nothing is left half done: main is at head, on its branch, with no changes and
// no worktree of aw's own.
func (e *env) untouched(head string) {
	e.t.Helper()
	if got := e.git(e.root, "rev-parse", "main"); got != head {
		e.t.Fatalf("main moved from %.10s to %.10s", head, got)
	}
	if s := e.git(e.root, "status", "--porcelain", "-uno"); s != "" {
		e.t.Fatalf("main checkout is dirty:\n%s", s)
	}
	e.noTrees()
}

func (e *env) noTrees() {
	e.t.Helper()
	if s := e.git(e.root, "worktree", "list"); strings.Contains(s, ".tree") {
		e.t.Fatalf("a worktree is left:\n%s", s)
	}
}

// reapplyProject has merges wait for a push that never comes, so a reverted task is its builder's again.
func reapplyProject(t *testing.T, auto string) *env {
	e := gitProject(t)
	e.team("[settings]\nmerged_after_push = true\n[team]\norchestrator = 1\nproduct-owner = 1\nbuilder = 2\nreviewer = 1\nqa = 1\ndevops = 1\n" + auto)
	return e
}

// D239: a reverted merge that got a fix on the same branch comes back whole, in one commit, and as
// often as it is reverted.
func TestMergeFixAfterRevert(t *testing.T) {
	t.Parallel()
	e := reapplyProject(t, "")
	e.approvedTask("T-1", "builder-1", "one.go")
	e.run("devops", "merge", "T-1")
	e.revertHead()
	e.onMain(false, "one.go")
	all := []string{"one.go"}
	for _, f := range []string{"two.go", "three.go", "four.go"} {
		all = append(all, f)
		e.fixedTask("T-1", "builder-1", f, "package feature\n", nil)
		before := e.git(e.root, "rev-parse", "HEAD")
		e.run("devops", "merge", "T-1")
		e.onMain(true, all...)
		e.wantOut(0)
		e.noTrees()
		if s := e.git(e.root, "log", "-1", "--format=%s"); !strings.HasPrefix(s, "Merge T-1: ") {
			t.Fatalf("subject: %s", s)
		}
		if got := e.git(e.root, "rev-parse", "HEAD^1"); got != before {
			t.Fatal("the merge isn't one commit on main")
		}
		if got := e.git(e.root, "rev-parse", "HEAD^2"); got != e.git(e.root, "rev-parse", e.onFile("T-1").Branch) {
			t.Fatal("the merge doesn't have the branch as its second parent")
		}
		if m := e.onFile("T-1").NotPushed(); m == nil || m.Head != e.git(e.root, "rev-parse", "HEAD") {
			t.Fatalf("record: %+v", m)
		}
		e.revertHead() // one revert takes all of it out again
		e.onMain(false, all...)
		e.wantOut(1) // the newest revert only: what it took out had the older work in it
	}
	// Reverted with nothing new on the branch: re-applied as before, whole.
	e.fixedTask("T-1", "builder-1", "", "", nil)
	e.run("devops", "merge", "T-1")
	e.onMain(true, all...)
	if s := e.git(e.root, "log", "-1", "--format=%s"); !strings.HasPrefix(s, "Reapply T-1: ") {
		t.Fatalf("subject: %s", s)
	}
}

// D239: where the work is on main or in the branch already, nothing is put back.
func TestMergeFixNothingToPutBack(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		main   func(*env)               // after the revert
		branch func(e *env, dir string) // before the fix
		text   string                   // of one.go on main at the end
	}{
		"revert reverted by hand": {main: func(e *env) { e.revertHead() }},
		"put back by hand, without git's message": {main: func(e *env) {
			e.commit(e.root, "one.go", "package feature\n", "one.go is fine")
		}},
		"put back on the branch": {branch: func(e *env, dir string) {
			rev := e.git(e.root, "rev-parse", "main")
			e.git(dir, "merge", "-q", "--no-edit", "main")
			e.git(dir, "revert", "--no-edit", rev)
			e.commit(dir, "one.go", "package feature // better\n", "better")
		}, text: "package feature // better\n"},
		"branch made anew": {branch: func(e *env, dir string) {
			e.git(dir, "reset", "-q", "--hard", "main~2")
			e.commit(dir, "one.go", "package feature // anew\n", "one.go, anew")
		}, text: "package feature // anew\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := reapplyProject(t, "")
			e.approvedTask("T-1", "builder-1", "one.go")
			e.run("devops", "merge", "T-1")
			e.revertHead()
			if tc.main != nil {
				tc.main(e)
			}
			e.fixedTask("T-1", "builder-1", "two.go", "package feature\n", func(dir string) {
				if tc.branch != nil {
					tc.branch(e, dir)
				}
			})
			e.run("devops", "merge", "T-1")
			e.onMain(true, "one.go", "two.go")
			if tc.text == "" {
				tc.text = "package feature\n"
			}
			if b, _ := os.ReadFile(filepath.Join(e.root, "one.go")); string(b) != tc.text {
				t.Fatalf("one.go: %q, want %q", b, tc.text)
			}
			// A later fix, after main was taken in, finds nothing to put back either.
			e.fixedTask("T-1", "builder-1", "three.go", "package feature\n", func(dir string) { e.git(dir, "merge", "-q", "--no-edit", "main") })
			e.run("devops", "merge", "T-1")
			e.onMain(true, "one.go", "two.go", "three.go")
			if b, _ := os.ReadFile(filepath.Join(e.root, "one.go")); string(b) != tc.text {
				t.Fatalf("one.go after the next fix: %q, want %q", b, tc.text)
			}
		})
	}
}

// D239: a branch that took main in, and the revert with it, gets the work back too.
func TestMergeFixAfterTakingMainIn(t *testing.T) {
	t.Parallel()
	e := reapplyProject(t, "")
	e.approvedTask("T-1", "builder-1", "one.go")
	e.run("devops", "merge", "T-1")
	e.revertHead()
	e.fixedTask("T-1", "builder-1", "two.go", "package feature\n", func(dir string) { e.git(dir, "merge", "-q", "--no-edit", "main") })
	e.run("devops", "merge", "T-1")
	e.onMain(true, "one.go", "two.go")
}

// D239: a merge from before the fix, which left the first work out, is made good by the next one.
func TestMergeFixAfterPlainMerge(t *testing.T) {
	t.Parallel()
	e := reapplyProject(t, "")
	e.approvedTask("T-1", "builder-1", "one.go")
	e.run("devops", "merge", "T-1")
	e.revertHead()
	e.fixedTask("T-1", "builder-1", "two.go", "package feature\n", nil)
	branch := e.onFile("T-1").Branch
	e.git(e.root, "merge", "-q", "--no-ff", "-m", "Merge T-1: Feature T-1 ("+branch+")", branch)
	e.onMain(false, "one.go")
	e.fixedTask("T-1", "builder-1", "three.go", "package feature\n", nil)
	e.run("devops", "merge", "T-1")
	e.onMain(true, "one.go", "two.go", "three.go")
}

// D239: a conflict, in putting back or in the merge after it, leaves main alone and sends the task
// back. What the mail says to do works.
func TestMergeFixConflict(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		main   func(*env)
		file   string
		fixing bool // the branch has new commits
	}{
		"putting back": {func(e *env) { e.commit(e.root, "one.go", "package other\n", "another one.go") }, "one.go", true},
		"merging":      {func(e *env) { e.commit(e.root, "two.go", "package other\n", "another two.go") }, "two.go", true},
		"re-applying":  {func(e *env) { e.commit(e.root, "one.go", "package other\n", "another one.go") }, "one.go", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := reapplyProject(t, "")
			e.approvedTask("T-1", "builder-1", "one.go")
			e.run("devops", "merge", "T-1")
			e.revertHead()
			rev := e.git(e.root, "rev-parse", "HEAD")
			tc.main(e)
			if tc.fixing {
				e.fixedTask("T-1", "builder-1", "two.go", "package feature\n", nil)
			} else {
				e.fixedTask("T-1", "builder-1", "", "", nil)
			}
			head := e.git(e.root, "rev-parse", "HEAD")
			if out, err := e.runIn("devops", "", "merge", "T-1"); err == nil || !strings.Contains(err.Error(), "conflict in "+tc.file) {
				t.Fatalf("error %v, output: %s", err, out)
			}
			e.untouched(head)
			if s := e.onFile("T-1").State; s != task.ChangesRequested {
				t.Fatalf("state: %s", s)
			}
			if m := e.latest("builder-1"); !strings.Contains(m, tc.file) || !strings.Contains(m, "git revert "+rev[:10]) {
				t.Fatalf("mail:\n%s", m)
			}

			e.fixedTask("T-1", "builder-1", "three.go", "package feature\n", func(dir string) {
				for _, args := range [][]string{{"merge", "--no-edit", "main"}, {"revert", "--no-edit", rev}} {
					if exec.Command("git", append([]string{"-C", dir}, args...)...).Run() != nil { // a conflict
						os.WriteFile(filepath.Join(dir, tc.file), []byte("package solved\n"), 0o644)
						e.git(dir, "add", tc.file)
						e.git(dir, "commit", "-q", "--no-edit")
					}
				}
			})
			e.run("devops", "merge", "T-1")
			e.onMain(true, "one.go", "three.go")
			if b, _ := os.ReadFile(filepath.Join(e.root, tc.file)); string(b) != "package solved\n" {
				t.Fatalf("%s: %q", tc.file, b)
			}
		})
	}
}

// D239: merges by rules put the work back too, and their checks judge all of it; a failed one leaves
// main as it was.
func TestAutoMergeFixAfterRevert(t *testing.T) {
	t.Parallel()
	for _, when := range []string{"before", "after"} {
		t.Run(when, func(t *testing.T) {
			dir := t.TempDir()
			ok, seen := filepath.Join(dir, "ok"), filepath.Join(dir, "seen")
			e := reapplyProject(t, "[auto]\nmerge = \"rules\"\n"+when+"_merge_check = \"git diff --name-only $AW_MERGE_HEAD^1 $AW_MERGE_HEAD > "+seen+"; test -f "+ok+"\"\n")
			e.approvedTask("T-1", "builder-1", "one.go")
			e.run("devops", "merge", "T-1")
			e.revertHead()
			tree := e.git(e.root, "rev-parse", "HEAD^{tree}")
			e.fixedTask("T-1", "builder-1", "two.go", "package feature\n", nil)
			p, err := e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "").load()
			if err != nil {
				t.Fatal(err)
			}
			p.checkGrace = time.Minute // the check is quick, but not always on a loaded machine
			tk, _ := p.Tasks.Get("T-1")
			m := p.autoMerge(tk)
			if when == "after" && m.Reverted == "" || when == "before" && m.Checked == "" {
				t.Fatalf("the check should fail: %+v", m)
			}
			if b, _ := os.ReadFile(seen); string(b) != "one.go\ntwo.go\n" {
				t.Fatalf("the check saw %q", b)
			}
			if got := e.git(e.root, "rev-parse", "HEAD^{tree}"); got != tree {
				t.Fatal("main isn't as it was")
			}
			e.untouched(e.git(e.root, "rev-parse", "HEAD"))

			os.WriteFile(ok, nil, 0o644)
			e.fixedTask("T-1", "builder-1", "three.go", "package feature\n", nil)
			tk, _ = p.Tasks.Get("T-1")
			if m := p.autoMerge(tk); m.Merged == "" || m.Err != nil {
				t.Fatalf("merge: %+v", m)
			}
			e.onMain(true, "one.go", "two.go", "three.go")
		})
	}
}

// D239: what is put back counts for the protected paths too.
func TestAutoMergeFixProtected(t *testing.T) {
	t.Parallel()
	e := reapplyProject(t, "[auto]\nmerge = \"rules\"\nprotect = [\"one.go\"]\n")
	e.approvedTask("T-1", "builder-1", "one.go")
	e.run("devops", "merge", "T-1")
	e.revertHead()
	head := e.git(e.root, "rev-parse", "HEAD")
	e.fixedTask("T-1", "builder-1", "two.go", "package feature\n", nil)
	p := e.project()
	tk, _ := p.Tasks.Get("T-1")
	if m := p.autoMerge(tk); !strings.Contains(m.Refused, "one.go") {
		t.Fatalf("merge: %+v", m)
	}
	e.untouched(head)
}

// D239: reverts whose message was rewritten, and re-applies from before D239, which name the revert
// only in their subject, are read too.
func TestMergeFixOldMessages(t *testing.T) {
	t.Parallel()
	e := reapplyProject(t, "")
	e.approvedTask("T-1", "builder-1", "one.go")
	e.run("devops", "merge", "T-1")
	reword := func() { e.git(e.root, "commit", "-q", "--amend", "-m", e.git(e.root, "log", "-1", "--format=%s")) }
	e.revertHead()
	e.git(e.root, "revert", "--no-edit", "HEAD")
	e.git(e.root, "commit", "-q", "--amend", "-m", "Reapply T-1: Feature T-1 (revert "+e.git(e.root, "rev-parse", "HEAD~1")[:10]+")")
	e.fixedTask("T-1", "builder-1", "two.go", "package feature\n", nil)
	e.wantOut(0)
	e.git(e.root, "revert", "--no-edit", "HEAD")
	reword()
	e.run("devops", "merge", "T-1")
	e.onMain(true, "one.go", "two.go")
	e.revertHead()
	reword()
	e.onMain(false, "one.go", "two.go")
	e.fixedTask("T-1", "builder-1", "three.go", "package feature\n", nil)
	e.run("devops", "merge", "T-1")
	e.onMain(true, "one.go", "two.go", "three.go")
}

// D239: with the work back by hand and nothing new on the branch, there's nothing to merge.
func TestMergeNothingNewPutBackByHand(t *testing.T) {
	t.Parallel()
	e := reapplyProject(t, "")
	e.approvedTask("T-1", "builder-1", "one.go")
	e.run("devops", "merge", "T-1")
	e.revertHead()
	e.commit(e.root, "one.go", "package feature\n", "one.go is fine")
	head := e.git(e.root, "rev-parse", "HEAD")
	e.fixedTask("T-1", "builder-1", "", "", nil)
	e.fails("devops", "nothing to merge", "merge", "T-1")
	e.untouched(head)
}

// D239: a file in the way in the main checkout stops the merge, and nothing is lost or half done.
func TestMergeFixFileInTheWay(t *testing.T) {
	t.Parallel()
	e := reapplyProject(t, "")
	e.approvedTask("T-1", "builder-1", "one.go")
	e.run("devops", "merge", "T-1")
	e.revertHead()
	head := e.git(e.root, "rev-parse", "HEAD")
	e.fixedTask("T-1", "builder-1", "two.go", "package feature\n", nil)
	one := filepath.Join(e.root, "one.go")
	os.WriteFile(one, []byte("mine\n"), 0o644)
	e.fails("devops", "one.go", "merge", "T-1")
	e.untouched(head)
	if b, _ := os.ReadFile(one); string(b) != "mine\n" {
		t.Fatalf("one.go: %q", b)
	}
}

// D239 with D233: the merge that puts work back is announced once it is pushed, like any other.
func TestMergeFixPushed(t *testing.T) {
	t.Parallel()
	e, _ := pushProject(t, "", "")
	e.approvedTask("T-1", "builder-1", "one.go")
	e.run("devops", "merge", "T-1")
	e.revertHead()
	e.fixedTask("T-1", "builder-1", "two.go", "package feature\n", nil)
	e.run("devops", "merge", "T-1")
	e.wantState("T-1", task.Approved, 0)
	e.git(e.root, "push", "-q", "origin", "main")
	e.run("", "watch", "--once")
	e.wantState("T-1", task.InQA, 1)
}

// D239: a file that the work moved into a protected path, or out of one, is seen under both names.
func TestAutoMergeFixProtectedRename(t *testing.T) {
	t.Parallel()
	for name, back := range map[string]bool{"put back": true, "new on the branch": false} {
		t.Run(name, func(t *testing.T) {
			from, to := "deploy.yml", "guarded.yml"
			if !back {
				from, to = to, from
			}
			e := reapplyProject(t, "[auto]\nmerge = \"rules\"\nprotect = [\"guarded.yml\"]\n")
			e.commit(e.root, from, "a: 1\nb: 2\nc: 3\n", "a file")
			e.run("", "task", "new", "-s", "Move")
			e.run("orchestrator", "task", "assign", "T-1", "builder-1", "--reviewer", "reviewer")
			e.run("builder-1", "task", "start", "T-1")
			dir := e.worktree("builder-1")
			e.git(dir, "mv", from, to)
			e.git(dir, "commit", "-q", "-m", "move it")
			e.run("builder-1", "mail", "send", "reviewer", "-s", "Review", "--kind", "review-request", "--task", "T-1", "-m", "please")
			e.run("reviewer", "mail", "send", "devops", "-s", "ok", "--kind", "approved", "--task", "T-1", "-m", "LGTM")
			if back {
				e.run("devops", "merge", "T-1")
				e.revertHead()
				e.fixedTask("T-1", "builder-1", "two.go", "package feature\n", nil)
			}
			p := e.project()
			tk, _ := p.Tasks.Get("T-1")
			if m := p.autoMerge(tk); !strings.Contains(m.Refused, "guarded.yml") {
				t.Fatalf("merge: %+v", m)
			}
		})
	}
}

// D239: work that the builder took out on the branch is not work that main lost: it stays out, also
// at the merge after that, and the commit doesn't say it came back.
func TestMergeBackedOutOnBranch(t *testing.T) {
	t.Parallel()
	e := reapplyProject(t, "")
	e.approvedTask("T-1", "builder-1", "one.go")
	e.run("devops", "merge", "T-1")
	rev := e.git(e.root, "rev-parse", "HEAD")
	e.fixedTask("T-1", "builder-1", "two.go", "package feature\n", func(dir string) {
		e.git(dir, "merge", "-q", "--no-edit", "main")
		e.git(dir, "revert", "-m", "1", "--no-edit", rev)
	})
	for _, f := range []string{"two.go", "three.go"} {
		if f != "two.go" {
			e.fixedTask("T-1", "builder-1", f, "package feature\n", nil)
		}
		e.wantOut(0)
		e.run("devops", "merge", "T-1")
		e.onMain(false, "one.go")
		e.onMain(true, f)
		if s := e.git(e.root, "log", "-1", "--format=%b"); strings.Contains(s, "reverts commit") {
			t.Fatalf("message: %s", s)
		}
	}
}
