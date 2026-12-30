package remote

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agent-watch/internal/coxswain"
	"agent-watch/internal/mail"
	"agent-watch/internal/task"
)

// D267: a round after a merge conflict starts from the task's branch with main merged in, markers and
// all, so what it delivers merges; a check looks for markers. Such rounds come on top of max_rounds.
func TestRoundAfterConflict(t *testing.T) {
	f := setup(t, true)
	f.task("Greet", "Say hello.", "cox-builder-1")
	f.d.Pass(nil)
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(f.root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commit := func(name, text string) {
		t.Helper()
		write(name, text)
		git(t, f.root, "add", name)
		git(t, f.root, "commit", "-q", "-m", name)
	}
	var ls []coxswain.Loop
	base := "main"
	for round, name := range []string{"cox-builder-1-t-1-1", "cox-builder-1-t-1-2", "cox-builder-1-t-1-3", "cox-builder-1-t-1-4"} {
		branch := "aw/cox-builder-1/" + name + "-0123abcd"
		git(t, f.root, "switch", "-q", "--detach", base)
		commit("README.md", "hello "+name+"\n")
		git(t, f.root, "push", "-q", "cox", "HEAD:refs/heads/"+branch)
		git(t, f.root, "switch", "-q", "main")
		ls = append(ls, coxswain.Loop{Namespace: "aw-cox", Name: name, Phase: "Succeeded", Delivered: true, Branch: branch,
			Labels: map[string]string{coxswain.AgentLabel: "cox-builder-1", TaskLabel: "T-1", ProjectLabel: "acme"}})
		f.d.Pass(ls)
		if s := f.state("T-1"); s.State != task.InReview {
			t.Fatalf("round %d: %s", round+1, s.State)
		}
		if round > 0 { // what the last round delivered merges, though main had conflicted
			if out, err := exec.Command("git", "-C", f.root, "merge-tree", "--write-tree", "main", branch).CombinedOutput(); err != nil {
				t.Fatalf("round %d still conflicts: %s", round+1, out)
			}
		}
		commit("README.md", "main moves "+name+"\n")
		for _, m := range []*mail.Message{{From: "reviewer", Kind: "approved", Subject: "ok"}, {From: mail.Watcher, Kind: "changes-requested", Subject: "T-1: merge conflict with main"}} {
			m.To, m.Task, m.Body = []string{"cox-builder-1"}, "T-1", "Rebase or merge main."
			if _, err := f.d.Mail.Send(m); err != nil {
				t.Fatal(err)
			}
		}
		res := f.d.Pass(ls)
		if round == 3 { // max_rounds is 2 here, and as many again for conflicts: 5 builds
			if len(res.Dispatched) != 1 {
				t.Fatalf("round 5: %+v", res)
			}
			break
		}
		next := []string{"cox-builder-1-t-1-2", "cox-builder-1-t-1-3", "cox-builder-1-t-1-4"}[round]
		if strings.Join(res.Dispatched, ",") != "T-1 "+next {
			t.Fatalf("round %d: %+v", round+2, res)
		}
		m := f.manifest(next)
		if ref := dig(m, "spec", "workspace", "ref"); ref != "aw/cox-builder-1/T-1-base" {
			t.Fatalf("starts from %v", ref)
		}
		if g := f.goalOf(next); !strings.Contains(g, "conflict markers are in the files below") || !strings.Contains(g, "\n  README.md") {
			t.Fatalf("goal: %s", g)
		}
		checks, _ := dig(m, "spec", "verify", "acceptanceChecks").([]any)
		if len(checks) != 2 || checks[0] != "go test ./..." {
			t.Fatalf("checks: %v", checks)
		}
		base = git(t, f.bare, "rev-parse", "aw/cox-builder-1/T-1-base")
		git(t, f.root, "switch", "-q", "--detach", base)
		check := func() error { c := exec.Command("sh", "-c", checks[1].(string)); c.Dir = f.root; return c.Run() }
		if check() == nil {
			t.Fatal("the check passes with the markers there")
		}
		write("README.md", "both\n")
		if err := check(); err != nil {
			t.Fatalf("the check fails with none: %v", err)
		}
		git(t, f.root, "checkout", "-q", "README.md")
		git(t, f.root, "switch", "-q", "main")
	}
}
