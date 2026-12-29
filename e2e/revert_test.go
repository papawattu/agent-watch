package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// T-25 and T-32 (D233, D239), through the real binary and each agent's own pane: a merge reverted
// before the push tells qa nothing, the fix on the same branch brings the first work back with it, and
// qa hears of the task once, after the push.
func TestE2ERevertedThenFixed(t *testing.T) {
	e2e(t)
	p := newProject(t, "orchestrator", "builder", "reviewer", "devops", "qa")
	p.gitRepo()
	cfg := filepath.Join(p.dir, ".aw", "aw.toml")
	raw, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte(strings.Replace(string(raw), "[settings]\n", "[settings]\nmerged_after_push = true\n", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=e2e", "-c", "user.email=e2e@invalid"}, args...)...)
		cmd.Dir = p.dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	origin := filepath.Join(t.TempDir(), "origin.git")
	git("init", "-q", "--bare", "-b", "main", origin)
	git("remote", "add", "origin", origin)
	git("push", "-q", "-u", "origin", "main")
	p.must("up", "--no-watch")
	p.must("watch", "--once")

	n := 0
	step := func(agent, line string) {
		t.Helper()
		n++
		p.inPane(agent, fmt.Sprintf("%s && echo STEP-$((%d+100))", line, n), fmt.Sprintf("STEP-%d", n+100))
		p.must("watch", "--once")
	}
	state := func(want string) {
		t.Helper()
		if show := p.must("task", "show", "T-1"); !strings.Contains(show, "\nState: "+want+"\n") {
			t.Fatalf("want %s:\n%s", want, show)
		}
	}
	merged := func() (n int) {
		for _, c := range p.copies() {
			if c.box == "qa" && c.kind == "merged" {
				n++
			}
		}
		return n
	}
	build := func(file string) {
		t.Helper()
		step("builder", "aw task start T-1")
		step("builder", "echo 'package f' > "+file+" && git add -A && git commit -qm "+file)
		step("builder", "aw mail send reviewer -s 'Review T-1' --kind review-request --task T-1 -m please")
		step("reviewer", "aw mail send -s 'T-1 approved' --kind approved --task T-1 -m LGTM")
		state("approved")
		step("devops", "aw merge T-1")
		state("merged, not pushed")
	}
	onMain := func(want string) {
		t.Helper()
		if got := strings.Join(strings.Fields(git("ls-tree", "--name-only", "main", "one.go", "two.go")), " "); got != want {
			t.Fatalf("main has %q, want %q\n%s", got, want, git("log", "--oneline", "--graph", "main"))
		}
	}

	step("orchestrator", "aw task new -s Feature -m 'It works.' && aw task assign T-1 builder --reviewer reviewer")
	build("one.go")
	onMain("one.go")
	git("revert", "-m", "1", "--no-edit", "HEAD")
	p.must("watch", "--once")
	git("push", "-q", "origin", "main")
	p.must("watch", "--once")
	state("approved")
	if n := merged(); n != 0 {
		t.Fatalf("qa has %d merged mails about work that isn't there", n)
	}

	step("devops", "aw mail send -s 'T-1 breaks' --kind changes-requested --task T-1 -m 'fix it'")
	build("two.go")
	onMain("one.go two.go")
	git("push", "-q", "origin", "main")
	p.must("watch", "--once")
	if n := merged(); n != 1 { // before aw task show, which would announce the merge itself
		t.Fatalf("qa has %d merged mails after the watcher's look, want 1", n)
	}
	state("in-qa")
	p.must("watch", "--once")
	if n := merged(); n != 1 {
		t.Fatalf("qa has %d merged mails, want 1", n)
	}
	if got := git("ls-tree", "--name-only", "origin/main", "one.go"); got != "one.go" {
		t.Fatal("the first work isn't at origin")
	}
}
