package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/mail"
	"agent-watch/internal/task"
)

// pushProject is a gitProject whose main is pushed to a bare repo, with merged_after_push on. auto
// follows the [settings] table; team, if set, replaces the default team.
func pushProject(t *testing.T, team, auto string) (e *env, remote string) {
	t.Helper()
	e = gitProject(t)
	remote = filepath.Join(t.TempDir(), "origin.git")
	e.git(e.root, "init", "-q", "--bare", "-b", "main", remote)
	e.git(e.root, "remote", "add", "origin", remote)
	e.git(e.root, "push", "-q", "-u", "origin", "main")
	if team == "" {
		team = "[team]\norchestrator = 1\nproduct-owner = 1\nbuilder = 2\nreviewer = 1\nqa = 1\ndevops = 1\n"
	}
	e.team("[settings]\nmerged_after_push = true\n" + team + auto)
	return e, remote
}

// approvedTask takes a new task from new to approved, with owner committing file on its branch.
func (e *env) approvedTask(id, owner, file string) {
	e.t.Helper()
	e.run("", "task", "new", "-s", "Feature "+id)
	e.run("orchestrator", "task", "assign", id, owner, "--reviewer", "reviewer")
	e.run(owner, "task", "start", id)
	e.commit(e.worktree(owner), file, "package feature\n", "feature "+id)
	e.run(owner, "mail", "send", "reviewer", "-s", "Review "+id, "--kind", "review-request", "--task", id, "-m", "please")
	e.run("reviewer", "mail", "send", "devops", "-s", "ok", "--kind", "approved", "--task", id, "-m", "LGTM")
}

// onFile is a task as its file has it: an aw command would notice a push.
func (e *env) onFile(id string) *task.Task {
	e.t.Helper()
	k, err := e.project().Tasks.Get(id)
	if err != nil {
		e.t.Fatal(err)
	}
	return k
}

// mails counts the unread messages of kind about task in box.
func (e *env) mails(box, kind, id string) (n int) {
	e.t.Helper()
	fs, _ := filepath.Glob(filepath.Join(e.root, ".aw", "mail", box, "new", "*"))
	for _, f := range fs {
		raw, err := os.ReadFile(f)
		if err != nil {
			e.t.Fatal(err)
		}
		if strings.Contains(string(raw), "X-Aw-Kind: "+kind+"\n") && strings.Contains(string(raw), "X-Aw-Task: "+id+"\n") {
			n++
		}
	}
	return n
}

func (e *env) wantState(id, state string, mails int) {
	e.t.Helper()
	if k := e.onFile(id); k.State != state {
		e.t.Fatalf("%s is %s, want %s\n%+v", id, k.State, state, k.History)
	}
	if n := e.mails("qa", "merged", id); n != mails {
		e.t.Fatalf("qa has %d merged mails about %s, want %d", n, id, mails)
	}
}

// D233: aw merge records the merge; the merged mail and in-qa wait for the push. A failed push
// changes nothing, and the watcher announces it once.
func TestMergedWaitsForPush(t *testing.T) {
	t.Parallel()
	e, remote := pushProject(t, "", "")
	e.approvedTask("T-1", "builder-1", "one.go")
	out := e.run("devops", "merge", "T-1")
	if !strings.Contains(out, "merged T-1 into main") || !strings.Contains(out, "not pushed") || !strings.Contains(out, "git push origin main") || strings.Contains(out, "told") {
		t.Fatalf("merge output: %s", out)
	}
	head := e.git(e.root, "rev-parse", "HEAD")
	if m := e.onFile("T-1").NotPushed(); m == nil || m.Head != head || m.By != "devops" {
		t.Fatalf("record: %+v", m)
	}
	if out := e.run("", "watch", "--once"); strings.Contains(out, "T-1") {
		t.Errorf("each pass would say: %s", out)
	}
	e.wantState("T-1", task.Approved, 0)

	for _, args := range [][]string{{"task", "show", "T-1"}, {"task", "list"}, {"task", "mine"}, {"task", "list", "--changed"}} {
		if s := e.run("builder-1", args...); !strings.Contains(s, "merged, not pushed") {
			t.Errorf("aw %v:\n%s", args, s)
		}
	}
	var rows []struct{ State, Unpushed string }
	if err := json.Unmarshal([]byte(e.run("", "task", "list", "--json")), &rows); err != nil || len(rows) != 1 || rows[0].State != "approved" || rows[0].Unpushed != head {
		t.Errorf("json: %+v %v", rows, err)
	}

	out = e.run("devops", "merge", "T-1")
	if !strings.Contains(out, "already merged") || !strings.Contains(out, "not pushed") || e.git(e.root, "rev-parse", "HEAD") != head {
		t.Fatalf("second merge: %s", out)
	}

	hook := filepath.Join(remote, "hooks", "pre-receive")
	os.MkdirAll(filepath.Dir(hook), 0o755)
	os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755)
	if out, err := exec.Command("git", "-C", e.root, "push", "-q", "origin", "main").CombinedOutput(); err == nil {
		t.Fatalf("the push went through: %s", out)
	}
	e.run("", "watch", "--once")
	e.wantState("T-1", task.Approved, 0)
	os.Remove(hook)
	e.git(e.root, "push", "-q", "origin", "main")
	if out := e.run("", "watch", "--once"); !strings.Contains(out, "T-1") || !strings.Contains(out, "pushed") {
		t.Errorf("watch: %s", out)
	}
	e.run("", "watch", "--once")
	e.wantState("T-1", task.InQA, 1)
	if e.onFile("T-1").Unpushed != nil || strings.Contains(e.run("", "task", "show", "T-1"), "State: merged, not pushed") {
		t.Error("the record outlived the push")
	}
	if m := e.latest("qa"); !strings.Contains(m, "From: devops") || !strings.Contains(m, head[:10]) || !strings.Contains(m, "Ready for QA") {
		t.Errorf("mail:\n%s", m)
	}
}

// D233: with no watcher running, the next aw command notices the push.
func TestPushNoticedByNextCommand(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"mail", "inbox"}, {"task", "mine"}, {"queue"}, {"merge", "T-9"}} {
		e, _ := pushProject(t, "", "")
		e.approvedTask("T-1", "builder-1", "one.go")
		e.run("devops", "merge", "T-1")
		e.git(e.root, "push", "-q", "origin", "main")
		e.runIn("devops", "", args...)
		if e.wantState("T-1", task.InQA, 1); args[0] == "mail" {
			if s := e.run("qa", "mail", "inbox"); !strings.Contains(s, "T-1 merged into main") {
				t.Errorf("inbox: %s", s)
			}
		}
	}
}

// D233: one mail per task when several merges go out in one push, and only for what was pushed.
func TestPushSeveralMerges(t *testing.T) {
	t.Parallel()
	e, _ := pushProject(t, "", "")
	e.approvedTask("T-1", "builder-1", "one.go")
	e.approvedTask("T-2", "builder-2", "two.go")
	e.approvedTask("T-3", "builder-1", "three.go")
	e.run("devops", "merge", "T-1")
	first := e.git(e.root, "rev-parse", "HEAD")
	e.run("devops", "merge", "T-2")
	e.run("devops", "merge", "T-3")
	e.git(e.root, "push", "-q", "origin", first+":refs/heads/main")
	e.run("", "watch", "--once")
	e.wantState("T-1", task.InQA, 1)
	e.wantState("T-2", task.Approved, 0)
	e.git(e.root, "push", "-q", "origin", "main")
	w := e.project().watcher(e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "")) // one watcher, then another
	for range 2 {
		if _, err := w.Tick(); err != nil {
			t.Fatal(err)
		}
	}
	e.run("", "watch", "--once")
	for _, id := range []string{"T-1", "T-2", "T-3"} {
		e.wantState(id, task.InQA, 1)
	}
}

// D233: a merge that is gone before the push never announces, and can be merged again.
func TestPushAfterRevertOrDrop(t *testing.T) {
	t.Parallel()
	for name, undo := range map[string]func(*env){
		"reverted": func(e *env) { e.git(e.root, "revert", "-m", "1", "--no-edit", "HEAD") },
		"dropped":  func(e *env) { e.git(e.root, "reset", "-q", "--hard", "HEAD~1") },
		"revert's twice": func(e *env) {
			e.git(e.root, "revert", "-m", "1", "--no-edit", "HEAD")
			e.git(e.root, "revert", "--no-edit", "HEAD")
			e.git(e.root, "revert", "--no-edit", "HEAD")
		},
	} {
		for _, seen := range []bool{true, false} { // whether the watcher runs before the push
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				e, _ := pushProject(t, "", "")
				e.approvedTask("T-1", "builder-1", "one.go")
				e.run("devops", "merge", "T-1")
				undo(e)
				if seen {
					e.run("", "watch", "--once")
				}
				e.git(e.root, "push", "-q", "origin", "main")
				e.run("", "watch", "--once")
				e.wantState("T-1", task.Approved, 0)
				if s := e.run("", "task", "show", "T-1"); !strings.Contains(s, "State: approved") {
					t.Fatalf("show:\n%s", s)
				}
				if name == "revert's twice" {
					return
				}
				if out := e.run("devops", "merge", "T-1"); !strings.Contains(out, "merged T-1 into main") {
					t.Fatalf("merging again: %s", out)
				}
				e.wantState("T-1", task.Approved, 0)
				e.git(e.root, "push", "-q", "origin", "main")
				e.run("", "watch", "--once")
				e.wantState("T-1", task.InQA, 1)
			})
		}
	}
}

// D233: the steps devops is told to take when the build breaks before the push, with a later merge on
// top: send the task back, drop the merge, merge the later task again. The fix then brings all the
// work in, and each task is announced once.
func TestDropBrokenMerge(t *testing.T) {
	t.Parallel()
	e, _ := pushProject(t, "", "")
	e.approvedTask("T-1", "builder-1", "one.go")
	e.approvedTask("T-2", "builder-2", "two.go")
	e.run("devops", "merge", "T-1")
	broken := e.git(e.root, "rev-parse", "--short=10", "HEAD")
	e.run("devops", "merge", "T-2")

	e.run("devops", "mail", "send", "builder-1", "-s", "broken", "--kind", "changes-requested", "--task", "T-1", "-m", "the build")
	e.git(e.root, "reset", "-q", "--keep", broken+"^1")
	if out := e.run("devops", "merge", "T-2"); !strings.Contains(out, "merged T-2 into main") {
		t.Fatalf("the later task again: %s", out)
	}
	e.run("builder-1", "task", "start", "T-1")
	e.commit(e.worktree("builder-1"), "fix.go", "package feature\n", "fix")
	e.run("builder-1", "mail", "send", "reviewer", "-s", "again", "--kind", "review-request", "--task", "T-1", "-m", "please")
	e.run("reviewer", "mail", "send", "devops", "-s", "ok", "--kind", "approved", "--task", "T-1", "-m", "LGTM")
	e.run("devops", "merge", "T-1")
	for _, f := range []string{"one.go", "two.go", "fix.go"} {
		if _, err := os.Stat(filepath.Join(e.root, f)); err != nil {
			t.Errorf("%s isn't on main", f)
		}
	}
	e.wantState("T-1", task.Approved, 0)
	e.wantState("T-2", task.Approved, 0)
	e.git(e.root, "push", "-q", "origin", "main")
	e.run("", "watch", "--once")
	e.wantState("T-1", task.InQA, 1)
	e.wantState("T-2", task.InQA, 1)
}

// D233: a revert that was itself reverted leaves the merge in place.
func TestPushAfterRevertedRevert(t *testing.T) {
	t.Parallel()
	e, _ := pushProject(t, "", "")
	e.approvedTask("T-1", "builder-1", "one.go")
	e.run("devops", "merge", "T-1")
	e.git(e.root, "revert", "-m", "1", "--no-edit", "HEAD")
	e.git(e.root, "revert", "--no-edit", "HEAD")
	e.git(e.root, "push", "-q", "origin", "main")
	e.run("", "watch", "--once")
	e.wantState("T-1", task.InQA, 1)
}

// D233: pushed, then reverted on the remote by somebody else, all before aw looked.
func TestPushRevertedOnRemote(t *testing.T) {
	t.Parallel()
	e, remote := pushProject(t, "", "")
	e.approvedTask("T-1", "builder-1", "one.go")
	e.run("devops", "merge", "T-1")
	e.git(e.root, "push", "-q", "origin", "main")
	other := filepath.Join(t.TempDir(), "other")
	e.git(e.root, "clone", "-q", remote, other)
	e.git(other, "revert", "-m", "1", "--no-edit", "HEAD")
	e.git(other, "push", "-q", "origin", "main")
	e.git(e.root, "fetch", "-q", "origin")
	e.run("", "watch", "--once")
	e.wantState("T-1", task.Approved, 0)
}

// D233: re-applied after a revert, reverted again: the next aw merge re-applies it once more.
func TestMergeAfterRevertedReapply(t *testing.T) {
	t.Parallel()
	e, _ := pushProject(t, "", "")
	e.approvedTask("T-1", "builder-1", "one.go")
	for range 3 {
		e.run("devops", "merge", "T-1")
		if _, err := os.Stat(filepath.Join(e.root, "one.go")); err != nil {
			t.Fatal("merged, but one.go isn't there")
		}
		args := []string{"revert", "--no-edit", "HEAD"}
		if e.git(e.root, "rev-list", "--count", "--merges", "-1", "HEAD") == "1" && strings.Contains(e.git(e.root, "log", "-1", "--format=%P"), " ") {
			args = []string{"revert", "-m", "1", "--no-edit", "HEAD"}
		}
		e.git(e.root, args...)
		e.run("", "watch", "--once")
		e.wantState("T-1", task.Approved, 0)
	}
}

// D233: nobody sends merged by hand before the push; the human may.
func TestMergedByHandBeforePush(t *testing.T) {
	t.Parallel()
	e, _ := pushProject(t, "", "")
	e.approvedTask("T-1", "builder-1", "one.go")
	e.run("devops", "merge", "T-1")
	e.fails("devops", "origin/main", "mail", "send", "qa", "-s", "merged", "--kind", "merged", "--task", "T-1", "-m", "x")
	e.wantState("T-1", task.Approved, 0)
	e.run("", "mail", "send", "qa", "-s", "merged", "--kind", "merged", "--task", "T-1", "-m", "x")
	e.wantState("T-1", task.InQA, 1)
	e.git(e.root, "push", "-q", "origin", "main")
	e.run("", "watch", "--once")
	e.wantState("T-1", task.InQA, 1)
}

// D233: a blocked task's push waits for it; a task sent back forgets its merge.
func TestPushWhileElsewhere(t *testing.T) {
	t.Parallel()
	e, _ := pushProject(t, "", "")
	e.approvedTask("T-1", "builder-1", "one.go")
	e.run("devops", "merge", "T-1")
	e.run("orchestrator", "task", "block", "T-1", "-m", "wait")
	e.git(e.root, "push", "-q", "origin", "main")
	if out := e.run("", "watch", "--once"); strings.Contains(out, "T-1") {
		t.Errorf("each pass would say: %s", out)
	}
	e.wantState("T-1", task.Blocked, 0)
	e.run("orchestrator", "task", "unblock", "T-1")
	e.run("", "watch", "--once")
	e.wantState("T-1", task.InQA, 1)

	e.approvedTask("T-2", "builder-2", "two.go")
	e.run("devops", "merge", "T-2")
	e.run("devops", "mail", "send", "builder-2", "-s", "broken", "--kind", "changes-requested", "--task", "T-2", "-m", "the build")
	e.git(e.root, "push", "-q", "origin", "main")
	e.run("", "watch", "--once")
	e.wantState("T-2", task.ChangesRequested, 0)
	if e.onFile("T-2").Unpushed != nil {
		t.Error("a task sent back still has its merge")
	}
}

// D233: main without an upstream is looked for on the only remote, and its first push counts.
func TestPushNoUpstream(t *testing.T) {
	t.Parallel()
	e := gitProject(t)
	e.team("[settings]\nmerged_after_push = true\n[team]\norchestrator = 1\nbuilder = 2\nreviewer = 1\nqa = 1\ndevops = 1\n")
	e.approvedTask("T-1", "builder-1", "one.go")
	if out := e.run("devops", "merge", "T-1"); !strings.Contains(out, "no remote") {
		t.Errorf("merge without a remote: %s", out)
	}
	remote := filepath.Join(t.TempDir(), "hub.git")
	e.git(e.root, "init", "-q", "--bare", "-b", "main", remote)
	e.git(e.root, "remote", "add", "hub", remote)
	e.run("", "watch", "--once")
	e.wantState("T-1", task.Approved, 0)
	e.git(e.root, "push", "-q", "hub", "main")
	e.run("", "watch", "--once")
	e.wantState("T-1", task.InQA, 1)
}

// D233: off, a merge is announced at once, pushed or not; and turning it off lets go of what waits.
func TestMergedAfterPushOff(t *testing.T) {
	t.Parallel()
	e, _ := pushProject(t, "", "")
	e.approvedTask("T-1", "builder-1", "one.go")
	e.approvedTask("T-2", "builder-2", "two.go")
	e.run("devops", "merge", "T-1")
	e.team("[team]\norchestrator = 1\nbuilder = 2\nreviewer = 1\nqa = 1\ndevops = 1\n")
	if out := e.run("devops", "merge", "T-2"); !strings.Contains(out, "; told qa") {
		t.Errorf("merge: %s", out)
	}
	e.wantState("T-2", task.InQA, 1)
	e.run("", "watch", "--once")
	e.wantState("T-1", task.InQA, 1)
}

// D233 with D174 and D175: a merge by rules waits for the push too, after its check, and only then
// passes QA with no qa agent. A failed check is reverted as before. One reverted by hand is blocked,
// or the rules would merge it straight back.
func TestAutoMergeWaitsForPush(t *testing.T) {
	t.Parallel()
	const noQA = "[team]\norchestrator = 1\nbuilder = 2\nreviewer = 1\ndevops = 1\n"
	rules := func(check string) string { return "[auto]\nmerge = \"rules\"\nafter_merge_check = \"" + check + "\"\n" }
	for _, tc := range []struct{ name, team, check string }{
		{"passes", "", "true"}, {"no check", "", ""}, {"no qa", noQA, "true"}, {"fails", "", "false"}, {"reverted", "", "true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := pushProject(t, tc.team, rules(tc.check))
			e.approvedTask("T-1", "builder-1", "one.go")
			p := e.project()
			p.checkGrace = time.Minute // the check is quick, but not always on a loaded machine
			m := p.autoMerge(e.onFile("T-1"))
			if tc.name == "fails" {
				if k := e.onFile("T-1"); m.Reverted == "" || k.State != task.Blocked || k.Unpushed != nil {
					t.Fatalf("%+v %+v", m, k)
				}
				return
			}
			if m.Merged == "" || m.Err != nil {
				t.Fatalf("result: %+v", m)
			}
			e.wantState("T-1", task.Approved, 0)
			head := e.git(e.root, "rev-parse", "HEAD")
			if m := e.project().autoMerge(e.onFile("T-1")); !strings.Contains(m.Wait, "not pushed") || m.Merged != "" || m.Err != nil {
				t.Fatalf("the next pass: %+v", m)
			}
			if tc.name == "reverted" {
				e.git(e.root, "revert", "-m", "1", "--no-edit", "HEAD")
				e.run("", "watch", "--once")
				if k := e.onFile("T-1"); k.State != task.Blocked || k.Unpushed != nil || e.mails("human", "status", "T-1") != 1 {
					t.Fatalf("%+v", k)
				}
				return
			}
			if e.git(e.root, "rev-parse", "HEAD") != head {
				t.Fatal("merged twice")
			}
			if e.mails("human", "merged", "T-1") != 0 {
				t.Fatal("the human was told before the push")
			}
			e.git(e.root, "push", "-q", "origin", "main")
			e.run("", "watch", "--once")
			e.run("", "watch", "--once")
			if tc.name == "no qa" {
				if k := e.onFile("T-1"); k.State != task.Accepted || e.mails("human", "merged", "T-1") != 1 {
					t.Fatalf("%+v", k)
				}
				return
			}
			e.wantState("T-1", task.InQA, 1)
		})
	}
}

// D233: devops left the team between the merge and the push: the watcher sends the mail.
func TestPushMergerGone(t *testing.T) {
	t.Parallel()
	e, _ := pushProject(t, "", "")
	e.approvedTask("T-1", "builder-1", "one.go")
	e.run("devops", "merge", "T-1")
	e.team("[settings]\nmerged_after_push = true\n[team]\norchestrator = 1\nbuilder = 2\nreviewer = 1\nqa = 1\n")
	e.git(e.root, "push", "-q", "origin", "main")
	e.run("", "watch", "--once")
	e.wantState("T-1", task.InQA, 1)
	if m := e.latest("qa"); !strings.Contains(m, "From: "+mail.Watcher) {
		t.Errorf("mail:\n%s", m)
	}
}
