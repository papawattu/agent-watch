package decisions

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/coxswain"
	"agent-watch/internal/task"
)

// fakeGit answers git by its arguments; an unknown command fails, as git would.
type fakeGit map[string]string

func (g fakeGit) run(args ...string) (string, error) {
	k := strings.Join(args, " ")
	if out, ok := g[k]; ok {
		if strings.HasPrefix(out, "ERR ") {
			return "", errors.New(out[4:])
		}
		return out, nil
	}
	return "", errors.New("fatal: no answer for git " + k)
}

func keys(ds []Decision) string {
	var ks []string
	for _, d := range ds {
		ks = append(ks, d.Key)
	}
	return strings.Join(ks, " ")
}

// D198 (scheduled-jobs S6): the decisions only the human can make, each with its command: a push
// waiting, a merge aw refused by its rules, a plan a rule stopped, an open PR whose branch is
// merged. Each is shown once with its age across days, and goes once it no longer holds.
func TestCurrent(t *testing.T) {
	dir := t.TempDir()
	day0 := time.Date(2026, 12, 3, 8, 0, 0, 0, time.UTC)
	git := fakeGit{
		"rev-parse --abbrev-ref --symbolic-full-name main@{upstream}": "origin/main\n",
		"rev-list --count origin/main..main":                          "3\n",
		"log --format=%s origin/main..main":                           "Merge T-2: Thing (aw/t-2)\nfix typo\nReapply T-5: Other (revert abc)\n",
		"merge-base --is-ancestor 1111111aaaa main":                   "",
		"merge-base --is-ancestor 2222222bbbb main":                   "ERR exit status 1",
	}
	tasks := []*task.Task{{ID: "T-7", State: task.Approved}, {ID: "T-8", State: task.InQA},
		{ID: "T-6", State: task.Approved, Unpushed: &task.Merge{Head: "abc"}}} // D233: merged by hand, waits for the push
	loops := []coxswain.Loop{{Namespace: "aw", Name: "b-t-9-1", Phase: "AwaitingApproval", Iteration: 1, PlanAttempt: 2}}
	ghOut := `[{"number":605,"headRefName":"aw/t-2","headRefOid":"1111111aaaa"},{"number":607,"headRefName":"wip","headRefOid":"2222222bbbb"}]`
	var ghErr error
	var ghArgs []string
	s := Sources{StateDir: dir, Branch: "main", Git: git.run,
		GH:    func(args ...string) (string, error) { ghArgs = args; return ghOut, ghErr },
		Tasks: func() ([]*task.Task, error) { return tasks, nil },
		Loops: func() ([]coxswain.Loop, error) { return loops, nil }}

	for _, n := range []struct {
		key string
		p   Pending
	}{
		{"merge:T-7", Pending{Kind: Merge, Text: "T-7 not merged by rules: touches go.mod", Command: "aw merge T-7", At: day0.Add(-2 * time.Hour)}},
		{"merge:T-8", Pending{Kind: Merge, Text: "T-8 not merged by rules: touches go.mod", Command: "aw merge T-8", At: day0}},
		{"merge:T-6", Pending{Kind: Merge, Text: "T-6 not merged by rules: touches go.mod", Command: "aw merge T-6", At: day0}},
		{"plan:aw/b-t-9-1", Pending{Kind: Plan, Text: "b-t-9-1 stopped: too long", Command: "aw loop approve aw/b-t-9-1", Event: "approval:1:2", At: day0}},
		{"plan:aw/gone", Pending{Kind: Plan, Text: "gone stopped", Command: "x", Event: "approval:1:1", At: day0}},
	} {
		if err := Note(dir, n.key, n.p); err != nil {
			t.Fatal(err)
		}
	}
	l, err := s.Current(day0)
	if err != nil {
		t.Fatal(err)
	}
	if got := keys(l.Decisions); got != "push merge:T-7 plan:aw/b-t-9-1 pr:605" {
		t.Fatalf("decisions: %s\n%+v", got, l)
	}
	push, merge, plan, pr := l.Decisions[0], l.Decisions[1], l.Decisions[2], l.Decisions[3]
	if push.Kind != Push || push.Command != "git push origin main" || !strings.Contains(push.Text, "main is 3 commits ahead of origin/main") ||
		!strings.Contains(push.Text, "(T-5, T-2 merged)") {
		t.Fatalf("push: %+v", push)
	}
	if merge.Command != "aw merge T-7" || !merge.Since.Equal(day0.Add(-2*time.Hour)) {
		t.Fatalf("a refused merge keeps when it was refused: %+v", merge)
	}
	if plan.Kind != Plan || !strings.Contains(plan.Text, "too long") {
		t.Fatalf("plan: %+v", plan)
	}
	if pr.Kind != PR || pr.Command != "gh pr close 605" || !strings.Contains(pr.Text, "#605") || !strings.Contains(pr.Text, "aw/t-2") {
		t.Fatalf("pr: %+v", pr)
	}
	if strings.Join(ghArgs, " ") != "pr list --state open --json number,headRefName,headRefOid --limit 100" {
		t.Fatalf("gh: %v", ghArgs)
	}
	// T-8 is merged by hand and the gone Loop's plan was decided: forgotten, not only hidden.
	if p, _ := loadPending(dir); p["merge:T-8"] != nil || p["plan:aw/gone"] != nil || p["merge:T-7"] == nil {
		t.Fatalf("pending.json: %+v", p)
	}

	// The next day: the same decisions, with their first-seen times, not new ones.
	day1 := day0.Add(24 * time.Hour)
	git["rev-list --count origin/main..main"] = "5\n"
	l, err = s.Current(day1)
	if err != nil {
		t.Fatal(err)
	}
	if keys(l.Decisions) != "push merge:T-7 plan:aw/b-t-9-1 pr:605" || !l.Decisions[0].Since.Equal(day0) || !strings.Contains(l.Decisions[0].Text, "5 commits") {
		t.Fatalf("day 1: %+v", l.Decisions)
	}
	out := Format(l, day1)
	for _, want := range []string{"Needs you (4):", "push", "24h", "26h", "git push origin main", "aw merge T-7", "gh pr close 605"} {
		if !strings.Contains(out, want) {
			t.Fatalf("format lacks %q:\n%s", want, out)
		}
	}

	// The push is done, T-7 merged, the plan re-planned, gh unavailable: one note, and the PR
	// decision isn't dropped as if it were settled.
	git["rev-list --count origin/main..main"] = "0\n"
	tasks[0].State = task.InQA
	loops[0].PlanAttempt = 3
	ghErr = errors.New("exec: \"gh\": executable file not found in $PATH")
	day2 := day1.Add(24 * time.Hour)
	l, err = s.Current(day2)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Decisions) != 0 || len(l.Notes) != 1 || !strings.Contains(l.Notes[0], "PRs not checked") {
		t.Fatalf("day 2: %+v", l)
	}
	ghErr = nil
	if l, _ = s.Current(day2.Add(time.Hour)); keys(l.Decisions) != "pr:605" || !l.Decisions[0].Since.Equal(day0) {
		t.Fatalf("the PR kept its age while gh was down: %+v", l.Decisions)
	}
	if out := Format(List{}, day2); !strings.Contains(out, "Needs you: nothing") {
		t.Fatalf("empty: %s", out)
	}

	// No upstream: no push line, and no complaint.
	delete(git, "rev-parse --abbrev-ref --symbolic-full-name main@{upstream}")
	if l, _ = s.Current(day2); len(l.Notes) != 0 || strings.Contains(keys(l.Decisions), "push") {
		t.Fatalf("no upstream: %+v", l)
	}
	// What the TUI reads: the last list worked out.
	var stored []map[string]any
	raw, _ := os.ReadFile(filepath.Join(dir, "decisions.json"))
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatalf("decisions.json: %v %s", err, raw)
	}
	if ds, err := Stored(dir); err != nil || keys(ds) != "pr:605" {
		t.Fatalf("stored: %v %+v", err, ds)
	}
}

func TestAge(t *testing.T) {
	for d, want := range map[time.Duration]string{0: "new", 30 * time.Second: "new", 45 * time.Minute: "45m", 5 * time.Hour: "5h",
		47 * time.Hour: "47h", 49 * time.Hour: "2d"} {
		if got := Age(d); got != want {
			t.Errorf("Age(%s) = %q, want %q", d, got, want)
		}
	}
}

// D200: the cleanup job's decisions (a dry run to approve, what only the human may remove) join
// the list after the plans and before the PRs, keep their first-seen time, and go when cleanup
// no longer lists them. A cleanup state that can't be read is a note.
// D202: groom's decisions (findings the orchestrator didn't settle) join after cleanup's.
func TestGroomDecisions(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)
	since := now.Add(-30 * time.Hour)
	s := Sources{StateDir: dir, Branch: "main", Git: fakeGit{}.run,
		Cleanup: func() ([]Decision, error) {
			return []Decision{{Kind: Cleanup, Key: "cleanup:arm", Text: "first run", Command: "aw cleanup --approve"}}, nil
		},
		Groom: func() ([]Decision, error) {
			return []Decision{{Kind: Groom, Key: "groom:blocked:T-4", Text: "T-4 blocked for 30h", Command: "aw task unblock T-4", Since: since}}, nil
		}}
	l, err := s.Current(now)
	if err != nil || keys(l.Decisions) != "cleanup:arm groom:blocked:T-4" || !l.Decisions[1].Since.Equal(since) {
		t.Fatalf("groom: %v %+v", err, l.Decisions)
	}
	if out := Format(l, now); !strings.Contains(out, "groom    30h  T-4 blocked for 30h") {
		t.Fatalf("format:\n%s", out)
	}
	s.Groom = func() ([]Decision, error) { return nil, errors.New("groom.json: bad") }
	if l, _ := s.Current(now); len(l.Notes) != 1 || !strings.Contains(l.Notes[0], "groom not checked") {
		t.Fatalf("notes: %v", l.Notes)
	}
}

func TestCleanupDecisions(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)
	var cl []Decision
	var clErr error
	s := Sources{StateDir: dir, Branch: "main", Git: fakeGit{}.run,
		GH: func(...string) (string, error) {
			return "[{\"number\":7,\"headRefName\":\"x\",\"headRefOid\":\"abc\"}]", nil
		},
		Cleanup: func() ([]Decision, error) { return cl, clErr }}
	s.Git = fakeGit{"merge-base --is-ancestor abc main": ""}.run
	Note(dir, "plan:ns/l", Pending{Kind: Plan, Text: "stopped", Command: "aw loop approve ns/l", At: now})
	cl = []Decision{{Kind: Cleanup, Key: "cleanup:arm", Text: "first run: remove 1 worktree (2 KB)", Command: "aw cleanup --approve"},
		{Kind: Cleanup, Key: "cleanup:worktree:b", Text: "worktree .aw/worktrees/b has changes", Command: "git -C .aw/worktrees/b status"}}
	l, err := s.Current(now)
	if err != nil || keys(l.Decisions) != "plan:ns/l cleanup:arm cleanup:worktree:b pr:7" {
		t.Fatalf("order: %v %s", err, keys(l.Decisions))
	}
	if out := Format(l, now); !strings.Contains(out, "cleanup  new  first run: remove 1 worktree (2 KB)") || !strings.Contains(out, "aw cleanup --approve") {
		t.Fatalf("format:\n%s", out)
	}
	cl = cl[1:]
	l, _ = s.Current(now.Add(26 * time.Hour))
	if keys(l.Decisions) != "plan:ns/l cleanup:worktree:b pr:7" || !l.Decisions[1].Since.Equal(now) {
		t.Fatalf("a day later: %+v", l.Decisions)
	}
	clErr = errors.New("cleanup.json: bad")
	l, _ = s.Current(now.Add(27 * time.Hour))
	if len(l.Notes) != 1 || !strings.Contains(l.Notes[0], "cleanup not checked") {
		t.Fatalf("notes: %v", l.Notes)
	}
}
