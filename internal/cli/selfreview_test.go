package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/lessons"
	"agent-watch/internal/review"
)

const (
	configPatch = "--- a/.aw/aw.toml\n+++ b/.aw/aw.toml\n@@ -1 +1,2 @@\n+# from the self-review\n %s\n"
	proposal1   = "FINDING 9 threads about the API shape | PROPOSAL Builders read docs/API.md first | WHERE persona | RISK low"
)

// answers runs aw lessons propose as the orchestrator, with the lines on stdin.
func (e *env) answers(lines string, args ...string) string {
	e.t.Helper()
	out, err := e.runIn("orchestrator", lines, append([]string{"lessons", "propose"}, args...)...)
	if err != nil {
		e.t.Fatalf("propose: %v\n%s", err, out)
	}
	return out
}

func (e *env) writeFile(name, text string) {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(e.root, name), []byte(text), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

// D219 (orchestrator-learning R2): once a week, outside quiet hours, the job review asks the
// task.manage holders to review their process, with the week's process sections; with nothing in
// those it asks nobody. aw lessons self-review asks now (the human only).
func TestSelfReviewJob(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	if out := e.run("", "schedule"); strings.Contains(out, "review") {
		t.Fatalf("listed while off:\n%s", out)
	}
	h := e.clk.Local().Hour()
	quiet := fmt.Sprintf("quiet = \"%02d:00-%02d:00\"\n", (h+3)%24, (h+5)%24)
	e.appendConfig("[review]\nenabled = true\n\n[schedule]\n" + quiet)
	if out := e.run("", "schedule"); !strings.Contains(out, "review  built-in  every 168h") {
		t.Fatalf("not listed:\n%s", out)
	}
	if out := e.run("", "schedule", "run", "review"); !strings.Contains(out, "found nothing since") || unreadIn(e, "orchestrator") != 0 {
		t.Fatalf("a quiet week:\n%s", out)
	}
	os.Remove(filepath.Join(e.root, ".aw", "state", "review.json"))

	e.run("qa", "mail", "send", "human", "--kind", "question", "-s", "which db?", "-m", "postgres or sqlite?")
	e.clk = e.clk.Add(4 * time.Hour) // unanswered for over task_stale, and in the quiet hours
	if out := e.run("", "schedule", "run", "review"); !strings.Contains(out, "quiet hours") || unreadIn(e, "orchestrator") != 0 {
		t.Fatalf("in quiet hours:\n%s", out)
	}
	e.clk = e.clk.Add(3 * time.Hour)
	first := e.clk
	if out := e.run("", "schedule", "run", "review"); !strings.Contains(out, "asked orchestrator for a self-review") || unreadIn(e, "orchestrator") != 1 {
		t.Fatalf("the run:\n%s", out)
	}
	m := e.latest("orchestrator")
	for _, want := range []string{"From: watcher\n", "Kind: lessons\n", "Priority: normal\n", "Subject: self-review 2026-12-03\n",
		"threads the human never answered:", "which db?", review.Format, "aw lessons propose"} {
		if !strings.Contains(m, want) {
			t.Fatalf("the mail lacks %q:\n%s", want, m)
		}
	}
	e.clk = first.Add(6 * 24 * time.Hour)
	if out := e.run("", "schedule", "run", "review"); !strings.Contains(out, "next self-review is due") || unreadIn(e, "orchestrator") != 0 {
		t.Fatalf("within the week:\n%s", out)
	}
	e.fails("orchestrator", "for the human", "lessons", "self-review")
	if out := e.run("", "lessons", "self-review"); !strings.Contains(out, "asked orchestrator") || unreadIn(e, "orchestrator") != 1 {
		t.Fatalf("by hand:\n%s", out)
	}
	if m := e.latest("orchestrator"); !strings.Contains(m, "which db?") {
		t.Fatalf("by hand, less than a week's evidence:\n%s", m)
	}

	p := e.project()
	off := false
	for _, c := range []struct {
		enabled *bool
		auto    string
		want    bool
	}{{nil, "", false}, {nil, "orchestrator", true}, {&off, "orchestrator", false}} {
		p.Config.Review.Enabled, p.Config.Auto.Approve = c.enabled, c.auto
		if p.reviewOn() != c.want {
			t.Errorf("%+v: on is %v", c, !c.want)
		}
		if _, ok := p.jobs(e.deps("", nil, nil, "")).Job("review"); ok != c.want {
			t.Errorf("%+v: in the watcher's jobs: %v", c, ok)
		}
	}
	e = harnessProject(t, map[string]string{"builder": ""})
	if out := e.run("", "lessons", "self-review"); !strings.Contains(out, "nobody to ask") {
		t.Fatalf("no orchestrator:\n%s", out)
	}
}

// D219: the orchestrator's proposals are checked, filed and mailed to the human and to it; one that
// repeats a rejected one or groom's finding is dropped; they are one decision, and one line in the
// summary; the human rules each, and adopting one patches the persona.
func TestSelfReviewProposals(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	persona := filepath.Join(e.root, ".aw", "personas", "builder.md")
	before := string(mustRead(t, persona))
	toml := string(mustRead(t, filepath.Join(e.root, ".aw", "aw.toml")))
	head, _, _ := strings.Cut(toml, "\n")
	e.writeFile("builder.diff", builderPatch)
	e.writeFile("config.diff", fmt.Sprintf(configPatch, head))
	e.writeFile("both.diff", builderPatch+fmt.Sprintf(configPatch, head))
	e.writeFile("main.go", "package main\n")
	e.writeFile("code.diff", "--- a/main.go\n+++ b/main.go\n@@ -1 +1,2 @@\n package main\n+// x\n")

	// What isn't accepted, and files nothing.
	config := strings.Replace(proposal1, "persona", "config", 1)
	habit := strings.Replace(proposal1, "persona", "habit", 1)
	e.fails("builder-1", "task.manage", "lessons", "propose", "-m", proposal1)
	for _, c := range []struct {
		want string
		args []string
	}{
		{"no evidence", []string{"-m", "FINDING many | PROPOSAL a | WHERE habit | RISK low"}},
		{"no proposals", []string{"-m", " "}},
		{"not both", []string{"-m", proposal1, "--none"}},
		{"only files under .aw/", []string{"-m", proposal1, "--patch", "1=code.diff"}},
		{"changes 2 files", []string{"-m", proposal1, "--patch", "1=both.diff"}},
		{"changes aw.toml, not", []string{"-m", config, "--patch", "1=builder.diff"}},
		{"changes a persona's file, not", []string{"-m", proposal1, "--patch", "1=config.diff"}},
		{"takes no patch", []string{"-m", habit, "--patch", "1=builder.diff"}},
		{"from 1 to 1", []string{"-m", proposal1, "--patch", "2=builder.diff"}},
	} {
		e.fails("orchestrator", c.want, append([]string{"lessons", "propose"}, c.args...)...)
	}
	if out := e.run("", "lessons", "proposals", "--all"); out != "no proposals\n" || unreadIn(e, "human") != 0 {
		t.Fatalf("filed:\n%s", out)
	}

	lines := proposal1 + "\n" +
		"FINDING 14 wakes with no turn | PROPOSAL Skip status mail | WHERE config | RISK low\n" +
		"FINDING T-3 and T-5 given to a busy builder | PROPOSAL Check who is idle before assigning | WHERE habit | RISK low\n" +
		"FINDING 2 verdicts over 1d | PROPOSAL Chase reviews daily | WHERE persona | RISK med\n"
	if out := e.answers(lines, "--patch", "1=builder.diff"); out != "filed R-1, R-2, R-3, R-4 and mailed human, orchestrator\n" {
		t.Fatalf("propose: %q", out)
	}
	for _, box := range []string{"", "orchestrator"} {
		m := e.latest(box)
		for _, want := range []string{"From: watcher\n", "Kind: lessons\n", "Subject: self-review 2026-12-03: 4 proposed\n", "R-1 " + proposal1 + "\n",
			"patch: .aw/state/reviews/R-1.diff", "R-3 FINDING T-3", "aw lessons rule R-n adopt"} {
			if !strings.Contains(m, want) {
				t.Fatalf("%q's mail lacks %q:\n%s", box, want, m)
			}
		}
	}
	// The human sees what each patch changes before ruling, not only where it is.
	diff := "    " + strings.ReplaceAll(strings.TrimSuffix(builderPatch, "\n"), "\n", "\n    ") + "\n"
	for name, text := range map[string]string{"the mail": e.latest(""), "proposals": e.run("", "lessons", "proposals")} {
		if !strings.Contains(text, "patch: .aw/state/reviews/R-1.diff\n"+diff) {
			t.Fatalf("%s doesn't show the patch:\n%s", name, text)
		}
	}
	var shown []struct{ ID, Proposal, Diff string }
	if err := json.Unmarshal([]byte(e.run("", "lessons", "proposals", "--json")), &shown); err != nil || len(shown) != 4 ||
		shown[0].ID != "R-1" || shown[0].Proposal == "" || shown[0].Diff != builderPatch || shown[1].Diff != "" {
		t.Fatalf("--json: %v %+v", err, shown)
	}
	if _, err := os.Stat(filepath.Join(e.root, ".aw", "state", "reviews", "2026-12-03.md")); err != nil {
		t.Fatal(err)
	}
	if out := e.run("", "decisions"); !strings.Contains(out, "self-review: 4 proposals to rule (R-1, R-2, R-3, R-4)") {
		t.Fatalf("decisions:\n%s", out)
	}
	if string(mustRead(t, persona)) != before {
		t.Fatal("applied before the human ruled")
	}

	// The human rules; only the human.
	e.fails("orchestrator", "only the human", "lessons", "rule", "R-1", "adopt")
	e.fails("", "not a verdict", "lessons", "rule", "R-1", "accept")
	e.fails("", "say why", "lessons", "rule", "R-2", "reject")
	e.fails("", "no proposal R-9", "lessons", "rule", "R-9", "adopt")
	if out := e.run("", "lessons", "rule", "R-1", "adopt"); !strings.Contains(out, "R-1 adopted: L-1 applied: patched .aw/personas/builder.md (builder takes it at its next restart)") {
		t.Fatalf("adopt: %q", out)
	}
	if got := string(mustRead(t, persona)); !strings.Contains(got, "# lesson L-1: read docs/API.md") {
		t.Fatalf("not patched:\n%.200s", got)
	}
	var ls []*lessons.Lesson
	if err := json.Unmarshal([]byte(e.run("", "lesson", "list", "--json")), &ls); err != nil || len(ls) != 1 || ls[0].Target != "persona:builder" ||
		ls[0].State != lessons.Applied || ls[0].By != "orchestrator" || !strings.Contains(ls[0].Body, "9 threads") {
		t.Fatalf("the lesson: %v %+v", err, ls)
	}
	e.fails("", "already ruled", "lessons", "rule", "R-1", "reject", "-m", "x")
	e.run("", "lessons", "rule", "R-2", "reject", "-m", "status mail matters")
	if out := e.run("", "lessons", "rule", "R-3", "adopt"); !strings.Contains(out, "for its notes, told orchestrator") {
		t.Fatalf("a habit: %q", out)
	}
	if m := e.latest("orchestrator"); !strings.Contains(m, "Subject: R-3 adopted") || !strings.Contains(m, ".aw/notes/") {
		t.Fatalf("not told:\n%s", m)
	}
	e.run("", "lessons", "rule", "R-4", "defer")
	if out := e.run("", "decisions"); strings.Contains(out, "self-review") {
		t.Fatalf("a deferred one is still a decision:\n%s", out)
	}
	if out := e.run("", "lessons", "proposals"); !strings.Contains(out, "R-4 ") || strings.Contains(out, "R-2 ") {
		t.Fatalf("unsettled:\n%s", out)
	}
	e.appendConfig("[schedule.summary]\n")
	e.run("", "schedule", "run", "summary")
	if m := e.latest(""); strings.Count(m, "elf-review") != 1 || !strings.Contains(m, "Self-review 2026-12-03: 4 proposals, all ruled") {
		t.Fatalf("the summary:\n%s", m)
	}

	// The next one: a persona change with no patch is the orchestrator's to file; repeats are dropped.
	if out := e.run("", "lessons", "rule", "R-4", "adopt"); !strings.Contains(out, "a lesson with the patch to follow, told orchestrator") {
		t.Fatalf("no patch: %q", out)
	}
	e.run("orchestrator", "task", "new", "-s", "Payments")
	e.run("orchestrator", "task", "assign", "T-1", "builder-1")
	e.run("orchestrator", "task", "block", "T-1", "-m", "waiting for the API key")
	e.clk = e.clk.Add(7 * 24 * time.Hour)
	out := e.answers("FINDING 9 wakes | PROPOSAL skip STATUS mail | WHERE config | RISK low\nFINDING T-1 blocked 7d | PROPOSAL Unblock T-1 | WHERE habit | RISK low\n")
	if !strings.Contains(out, "R-2 says the same, and was rejected: status mail matters") || !strings.Contains(out, "groom already found it (blocked:T-1)") ||
		!strings.HasSuffix(out, "nothing proposed\n") {
		t.Fatalf("repeats:\n%s", out)
	}
	if out := e.answers("", "--none"); out != "nothing proposed\n" {
		t.Fatalf("none: %q", out)
	}

	// A patch that no longer applies changes nothing: it's the human's to do by hand.
	if out := e.answers("FINDING 3 threads | PROPOSAL Say which API | WHERE persona | RISK low", "--patch", "1=builder.diff"); !strings.Contains(out, "filed R-5") {
		t.Fatal(out)
	}
	e.run("", "schedule", "run", "summary")
	if m := e.latest(""); strings.Count(m, "elf-review") != 1 || !strings.Contains(m, "self-review: 1 proposal to rule (R-5)") {
		t.Fatalf("the summary with one waiting:\n%s", m)
	}
	patched := string(mustRead(t, persona))
	if out := e.run("", "lessons", "rule", "R-5", "adopt"); !strings.Contains(out, "R-5 adopted: L-2 accepted, but the patch doesn't apply") || string(mustRead(t, persona)) != patched {
		t.Fatalf("a stale patch: %q", out)
	}

	// A patch changed since it was proposed is refused, also for the same file, and the proposal
	// stays to be ruled.
	e.answers("FINDING 4 threads | PROPOSAL Name the endpoint | WHERE config | RISK low", "--patch", "1=config.diff")
	toml = string(mustRead(t, filepath.Join(e.root, ".aw", "aw.toml")))
	for _, patch := range []string{strings.Replace(fmt.Sprintf(configPatch, head), "from the self-review", "something else", 1), string(mustRead(t, filepath.Join(e.root, "code.diff")))} {
		e.writeFile(".aw/state/reviews/R-6.diff", patch)
		e.fails("", "R-6.diff has changed since it was proposed", "lessons", "rule", "R-6", "adopt")
		if out := e.run("", "lessons", "proposals"); !strings.Contains(out, "R-6 ") || !strings.Contains(out, "R-6.diff has changed since it was proposed") ||
			strings.Contains(out, "+") {
			t.Fatalf("a changed patch:\n%s", out)
		}
		if out := e.run("", "lessons", "proposals", "--json"); !strings.Contains(out, "\"diff_error\": \"R-6.diff has changed") {
			t.Fatalf("a changed patch, --json:\n%s", out)
		}
	}
	if string(mustRead(t, filepath.Join(e.root, ".aw", "aw.toml"))) != toml || string(mustRead(t, filepath.Join(e.root, "main.go"))) != "package main\n" {
		t.Fatal("applied a changed patch")
	}
	e.writeFile(".aw/state/reviews/R-6.diff", fmt.Sprintf(configPatch, head))
	if out := e.run("", "lessons", "rule", "R-6", "adopt"); !strings.Contains(out, "applied: patched .aw/aw.toml") {
		t.Fatalf("the patch as proposed: %q", out)
	}

	// Adopting failed once its lesson was filed: again, it applies what the human was shown, not
	// what the lesson's copy says by then.
	shownPatch := fmt.Sprintf(strings.Replace(configPatch, "from the self-review", "as shown", 1), "# from the self-review")
	e.writeFile("shown.diff", shownPatch)
	e.writeFile("other.diff", strings.Replace(shownPatch, "as shown", "not shown", 1))
	e.answers("FINDING 5 threads | PROPOSAL Name the owner | WHERE config | RISK low", "--patch", "1=shown.diff")
	e.run("orchestrator", "lesson", "new", "--target", "settings", "-s", "Name the owner", "-m", "5 threads", "--patch", "other.diff")
	if err := json.Unmarshal([]byte(e.run("", "lesson", "list", "--json")), &ls); err != nil {
		t.Fatal(err)
	}
	id := ls[slices.IndexFunc(ls, func(l *lessons.Lesson) bool { return l.Summary == "Name the owner" })].ID
	if _, err := e.project().reviews().Rule("R-7", func(pr *review.Proposal) error { pr.Lesson = id; return errors.New("failed") }); err == nil {
		t.Fatal("no error")
	}
	if out := e.run("", "lessons", "rule", "R-7", "adopt"); !strings.Contains(out, id+" applied: patched .aw/aw.toml") {
		t.Fatalf("again: %q", out)
	}
	if got := string(mustRead(t, filepath.Join(e.root, ".aw", "aw.toml"))); !strings.HasPrefix(got, "# as shown\n") || strings.Contains(got, "not shown") {
		t.Fatalf("applied something else:\n%.200s", got)
	}
}
