package e2e

import (
	"fmt"
	"net/mail"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// maxCopies is what a task may cost in mail when everything passes the first time (the human's request
// 0896767e24). A miss is a finding about aw or the personas: don't raise it.
const maxCopies = 8

// mailCopy is one delivered copy.
type mailCopy struct{ box, kind, from, subject string }

// copies reads every delivered copy from the mailboxes, read or not. What a sender keeps of its own
// mail isn't one.
func (p *project) copies() []mailCopy {
	p.t.Helper()
	var out []mailCopy
	for _, sub := range []string{"cur", "new"} {
		files, err := filepath.Glob(filepath.Join(p.dir, ".aw", "mail", "*", sub, "*"))
		if err != nil {
			p.t.Fatal(err)
		}
		for _, f := range files {
			r, err := os.Open(f)
			if err != nil {
				p.t.Fatal(err)
			}
			m, err := mail.ReadMessage(r)
			r.Close()
			if err != nil {
				p.t.Fatalf("%s: %v", f, err)
			}
			box := filepath.Base(filepath.Dir(filepath.Dir(f)))
			out = append(out, mailCopy{box, m.Header.Get("X-Aw-Kind"), m.Header.Get("From"), m.Header.Get("Subject")})
		}
	}
	slices.SortFunc(out, func(a, b mailCopy) int { return strings.Compare(fmt.Sprint(a), fmt.Sprint(b)) })
	return out
}

// report is the copies per recipient and kind, with who sent each and its subject.
func report(cs []mailCopy) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d copies:\n", len(cs))
	for _, c := range cs {
		fmt.Fprintf(&b, "  %-14s %-18s from %-13s %s\n", c.box, c.kind, c.from, c.subject)
	}
	return b.String()
}

// runTask takes T-1 from new to accepted in a full team. Each agent reads its mail and does its part
// in its own pane, as its persona says, and the watcher makes a pass after each step.
func runTask(t *testing.T, afterPush, changes bool) []mailCopy {
	p := newProject(t, "orchestrator", "builder", "reviewer", "devops", "qa", "product-owner")
	p.gitRepo()
	if afterPush {
		cfg := filepath.Join(p.dir, ".aw", "aw.toml")
		raw, err := os.ReadFile(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cfg, []byte(strings.Replace(string(raw), "[settings]\n", "[settings]\nmerged_after_push = true\n", 1)), 0o644); err != nil {
			t.Fatal(err)
		}
		origin := filepath.Join(t.TempDir(), "origin.git")
		for _, args := range [][]string{{"init", "-q", "--bare", "-b", "main", origin}, {"remote", "add", "origin", origin}, {"push", "-q", "-u", "origin", "main"}} {
			cmd := exec.Command("git", args...)
			cmd.Dir = p.dir
			cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
	}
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
	build := func(file string) {
		t.Helper()
		step("builder", "aw mail read latest && aw task start T-1")
		step("builder", "echo 'package f' > "+file+" && git add -A && git commit -qm "+file+" && aw task note T-1 -m 'built, tests green'")
		step("builder", "aw mail send reviewer -s 'Review T-1' --kind review-request --task T-1 -m 'branch aw/builder/T-1'")
		state("in-review")
	}

	step("orchestrator", "aw task new -s Feature -m 'It works.' && aw task assign T-1 builder --reviewer reviewer")
	build("one.go")
	if changes {
		step("reviewer", "aw mail read latest && aw review checkout T-1 && aw mail send -s 'T-1: changes' --kind changes-requested --task T-1 -m '1. add two.go'")
		state("changes-requested")
		build("two.go")
	}
	step("reviewer", "aw mail read latest && aw review checkout T-1 && aw mail send -s 'T-1 approved' --kind approved --task T-1 -m LGTM")
	state("approved")
	step("devops", "aw mail read latest && aw merge T-1")
	if afterPush {
		state("merged, not pushed")
		step("devops", "git push -q origin main")
	}
	state("in-qa")
	step("qa", "aw mail read latest && aw mail send -s 'T-1 passed' --kind qa-passed --task T-1 -m 'all criteria'")
	state("qa-passed")
	// The feature is complete, so the product-owner names the human, as its persona says.
	step("product-owner", "aw mail read latest && aw mail send human -s 'T-1 accepted' --kind accepted --task T-1 -m 'You have the feature.'")
	state("accepted")
	p.must("watch", "--once")
	return p.copies()
}

// X12 (T-28): the acceptance for the set that cuts mail per task (D232 to D235). A task that passes
// everything the first time costs at most maxCopies copies, none of them to the orchestrator.
func TestE2EMailPerTask(t *testing.T) {
	e2e(t)
	for _, afterPush := range []bool{false, true} {
		t.Run(fmt.Sprintf("merged_after_push=%v", afterPush), func(t *testing.T) {
			t.Parallel()
			cs := runTask(t, afterPush, false)
			t.Log(report(cs))
			got := map[string]int{}
			for _, c := range cs {
				got[c.box]++
			}
			if len(cs) > maxCopies {
				t.Errorf("%d copies, the target is at most %d", len(cs), maxCopies)
			}
			if got["orchestrator"] > 0 {
				t.Errorf("%d copies to the orchestrator, the target is none", got["orchestrator"])
			}
			for _, box := range []string{"builder", "reviewer", "devops", "qa", "product-owner", "human"} { // else the count proves nothing
				if got[box] == 0 {
					t.Errorf("no mail for %s, who has to hear of the task", box)
				}
			}
		})
	}
}

// X13 (T-28): what one round of changes adds, reported without a limit (go test -v).
func TestE2EMailPerTaskWithChanges(t *testing.T) {
	e2e(t)
	for _, afterPush := range []bool{false, true} {
		t.Run(fmt.Sprintf("merged_after_push=%v", afterPush), func(t *testing.T) {
			t.Parallel()
			t.Log(report(runTask(t, afterPush, true)))
		})
	}
}
