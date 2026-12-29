package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/decisions"
	"agent-watch/internal/lessons"
	"agent-watch/internal/mail"
	"agent-watch/internal/task"
	"agent-watch/internal/usage"
)

// withCoach adds coach = 1 to the project's [team].
func (e *env) withCoach() {
	e.t.Helper()
	cfg := filepath.Join(e.root, ".aw", "aw.toml")
	raw, _ := os.ReadFile(cfg)
	if !strings.Contains(string(raw), "[team]\n") {
		e.t.Fatal("no [team]")
	}
	os.WriteFile(cfg, []byte(strings.Replace(string(raw), "[team]\n", "[team]\ncoach = 1\n", 1)), 0o644)
}

// D203 (lessons §3, AC 4): the built-in job lessons mails one --kind lessons digest a period, at
// Normal priority and outside quiet hours, to the task.manage holders when there's no coach; the
// next digest reports what the last review cost; aw lessons review sends one now (the human only);
// aw lessons digest prints it without mailing.
func TestLessonsJob(t *testing.T) {
	t.Parallel()
	e := usageEnv(t) // qa's turns at 08:00, the orchestrator's at 09:00 on 2026-12-05
	e.clk = time.Date(2026, 12, 5, 8, 50, 0, 0, time.UTC)
	e.run("qa", "mail", "send", "orchestrator", "-s", "T-1?", "-m", "Is T-1 ready for qa yet, or is the builder still working on the upload form?")
	e.run("orchestrator", "mail", "reply", "latest", "-m", "ok, thanks")
	reply := e.latest("qa")
	id := strings.TrimPrefix(strings.SplitN(reply, "\n", 2)[0], "ID: ")

	out := e.run("", "lessons", "digest")
	for _, want := range []string{"Lessons digest, " + stampOf(e.clk.Add(-24*time.Hour)), "Tokens by agent:\n  qa ", "Failed tool calls: qa 1 of 1",
		id + " orchestrator to qa: \"ok, thanks\""} {
		if !strings.Contains(out, want) {
			t.Fatalf("aw lessons digest lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "orchestrator ") && strings.Contains(out, "Tokens by agent:\n  orchestrator") {
		t.Fatalf("turns after now counted:\n%s", out)
	}
	var dg lessons.Digest
	if err := json.Unmarshal([]byte(e.run("orchestrator", "lessons", "digest", "--json")), &dg); err != nil || len(dg.Agents) != 1 || len(dg.ShortReplies) != 1 {
		t.Fatalf("json: %v %+v", err, dg)
	}
	if unreadIn(e, "orchestrator") != 0 {
		t.Fatal("aw lessons digest mailed")
	}
	// The coach reads what the digest names, in any mailbox.
	if out := e.run("orchestrator", "lessons", "read", id); !strings.Contains(out, "From: orchestrator\nTo: qa\n") || !strings.Contains(out, "ok, thanks") {
		t.Fatalf("aw lessons read:\n%s", out)
	}
	if out := e.run("qa", "lessons", "read", "--thread", id); !strings.Contains(out, "Is T-1 ready") || !strings.Contains(out, "ok, thanks") {
		t.Fatalf("aw lessons read --thread:\n%s", out)
	}

	// The job: off outside auto mode until [schedule.lessons]; held in quiet hours.
	if out := e.run("", "schedule"); strings.Contains(out, "lessons") {
		t.Fatalf("listed while off:\n%s", out)
	}
	h := e.clk.Local().Hour()
	quiet := fmt.Sprintf("quiet = \"%02d:00-%02d:00\"\n", h, (h+2)%24)
	e.appendConfig("[schedule]\n" + quiet + "\n[schedule.lessons]\n")
	if out := e.run("", "schedule"); !strings.Contains(out, "lessons  built-in  every 24h") {
		t.Fatalf("not listed:\n%s", out)
	}
	if out := e.run("", "schedule", "run", "lessons"); !strings.Contains(out, "quiet hours") || unreadIn(e, "orchestrator") != 0 {
		t.Fatalf("mailed in quiet hours:\n%s", out)
	}
	cfg := filepath.Join(e.root, ".aw", "aw.toml")
	raw, _ := os.ReadFile(cfg)
	os.WriteFile(cfg, []byte(strings.Replace(string(raw), quiet, "", 1)), 0o644)

	first := e.clk
	if out := e.run("", "schedule", "run", "lessons"); !strings.Contains(out, "mailed orchestrator the lessons digest") || unreadIn(e, "orchestrator") != 1 {
		t.Fatalf("the run:\n%s", out)
	}
	m := e.latest("orchestrator")
	for _, want := range []string{"From: watcher\n", "Kind: lessons\n", "Priority: normal\n", "Subject: lessons digest", "Tokens by agent:\n  qa "} {
		if !strings.Contains(m, want) {
			t.Fatalf("the mail lacks %q:\n%s", want, m)
		}
	}
	if strings.Contains(m, "The last review") {
		t.Fatalf("a first review with a previous cost:\n%s", m)
	}
	e.clk = e.clk.Add(time.Hour)
	if out := e.run("", "schedule", "run", "lessons"); !strings.Contains(out, "next digest is due") || unreadIn(e, "orchestrator") != 0 {
		t.Fatalf("a second digest within the period:\n%s", out)
	}

	// The watcher woke the orchestrator for the digest at 08:55; its turns at 09:00 are the review's cost.
	if err := usage.LogWake(filepath.Join(e.root, ".aw", "state", "typed.jsonl"),
		usage.Wake{At: time.Date(2026, 12, 5, 8, 55, 0, 0, time.UTC), Agent: "orchestrator", Kind: "mail", Detail: "lessons"}); err != nil {
		t.Fatal(err)
	}
	e.clk = first.Add(24*time.Hour - time.Minute) // within the slack
	if out := e.run("", "schedule", "run", "lessons"); !strings.Contains(out, "mailed orchestrator") {
		t.Fatalf("the next day:\n%s", out)
	}
	m = e.latest("orchestrator")
	for _, want := range []string{"Lessons digest, " + stampOf(first), "Tokens by agent:\n  orchestrator ", "mail: lessons",
		"The last review (mailed " + stampOf(first) + ") cost: orchestrator 2 turns, 101.4k tokens\n"} {
		if !strings.Contains(m, want) {
			t.Fatalf("the second digest lacks %q:\n%s", want, m)
		}
	}
	if strings.Contains(m, "qa ") && strings.Contains(m, "Tokens by agent:\n  qa") {
		t.Fatalf("the second digest repeats the first period:\n%s", m)
	}
	t.Logf("the second digest:\n%s", m)

	e.fails("orchestrator", "for the human", "lessons", "review")
	if out := e.run("", "lessons", "review"); !strings.Contains(out, "mailed orchestrator the lessons digest") || unreadIn(e, "orchestrator") != 1 {
		t.Fatalf("aw lessons review:\n%s", out)
	}
}

// D203 (Q1): the coach reviews the digest when the team has one; with neither a coach nor a
// task.manage holder nobody is mailed.
func TestLessonsToCoach(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.withCoach()
	e.run("qa", "mail", "send", "orchestrator", "-s", "x", "-m", "x")
	e.run("orchestrator", "mail", "reply", "latest", "-m", "ok")
	if out := e.run("", "lessons", "review"); !strings.Contains(out, "mailed coach the lessons digest") || unreadIn(e, "coach") != 1 || unreadIn(e, "orchestrator") != 0 {
		t.Fatalf("to the coach:\n%s", out)
	}
	if m := e.latest("coach"); !strings.Contains(m, "Kind: lessons\n") {
		t.Fatal(m)
	}

	e = harnessProject(t, map[string]string{"builder": ""})
	if out := e.run("", "lessons", "review"); !strings.Contains(out, "nobody to mail") {
		t.Fatalf("nobody:\n%s", out)
	}
}

// D203: on by default in auto mode, like the other built-in jobs; off = true turns it off there too.
func TestLessonsOnInAutoMode(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	p := e.project()
	if p.lessonsOn() {
		t.Fatal("on outside auto mode")
	}
	p.Config.Auto.Approve = "orchestrator"
	if !p.lessonsOn() {
		t.Fatal("off in auto mode")
	}
	p.Config.Schedule.LessonsOff = true
	if p.lessonsOn() {
		t.Fatal("off = true ignored")
	}
}

const builderPatch = `--- a/.aw/personas/builder.md
+++ b/.aw/personas/builder.md
@@ -1,3 +1,4 @@
 ---
+# lesson L-1: read docs/API.md before asking the architect
 name: builder
 description: Implements one task at a time, test-first, in its own git worktree
`

// D203 (lessons §3, AC 5 and 6): any agent files a lesson, mailed to the human; only the human
// accepts or rejects; accepting applies a patch confined to .aw/, or leaves the files as they
// were and says why; a lesson about aw goes to aw's backlog; proposed lessons are decisions.
func TestLessonCommands(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.withCoach()
	persona := filepath.Join(e.root, ".aw", "personas", "builder.md")
	before := string(mustRead(t, persona))
	if !strings.HasPrefix(before, "---\nname: builder\ndescription: Implements one task at a time, test-first, in its own git worktree\n") {
		t.Fatalf("builder.md starts:\n%.200s", before)
	}
	os.WriteFile(filepath.Join(e.root, "builder.diff"), []byte(builderPatch), 0o644)
	os.WriteFile(filepath.Join(e.root, "main.go"), []byte("package main\n"), 0o644)
	os.WriteFile(filepath.Join(e.root, "code.diff"), []byte("--- a/main.go\n+++ b/main.go\n@@ -1 +1,2 @@\n package main\n+// x\n"), 0o644)

	e.fails("coach", "unknown target", "lesson", "new", "--target", "code", "-s", "x", "-m", "y")
	e.fails("coach", "no persona", "lesson", "new", "--target", "persona:ghost", "-s", "x", "-m", "y")
	e.fails("coach", "only files under .aw/", "lesson", "new", "--target", "tools", "-s", "x", "-m", "y", "--patch", "code.diff")
	e.fails("coach", "takes no patch", "lesson", "new", "--target", "aw", "-s", "x", "-m", "y", "--patch", "builder.diff")
	out := e.run("coach", "lesson", "new", "--target", "persona:builder", "-s", "Builders re-ask the architect for the API shape",
		"-m", "Evidence: threads m12, m40 (9 and 7 messages).\nChange: tell the builder to read docs/API.md first.", "--patch", "builder.diff")
	if out != "filed L-1 (persona:builder) and mailed the human\n" {
		t.Fatalf("new: %q", out)
	}
	m := e.latest("")
	for _, want := range []string{"From: coach\n", "Kind: lesson\n", "Subject: L-1: Builders re-ask the architect for the API shape (persona:builder)\n",
		"Evidence: threads m12", "aw lesson accept L-1"} {
		if !strings.Contains(m, want) {
			t.Fatalf("the human's mail lacks %q:\n%s", want, m)
		}
	}
	lf := string(mustRead(t, filepath.Join(e.root, ".aw", "lessons", "L-1.md")))
	if !strings.Contains(lf, "id: L-1\nstate: proposed\ntarget: persona:builder\n") || !strings.Contains(lf, "created_by: coach\n") || !strings.Contains(lf, "patch: L-1.diff\n") {
		t.Fatalf("L-1.md:\n%s", lf)
	}
	t.Logf("L-1.md:\n%s", lf)
	if string(mustRead(t, filepath.Join(e.root, ".aw", "lessons", "L-1.diff"))) != builderPatch {
		t.Fatal("the patch isn't kept beside it")
	}
	e.run("orchestrator", "lesson", "new", "--target", "persona:builder", "-s", "Stale", "-m", "Evidence: x. Change: y.", "--patch", "builder.diff") // L-2, made stale below
	e.run("coach", "lesson", "new", "--target", "settings", "-s", "Don't wake qa for status", "-m", "Evidence: 14 wakes. Change: nudge_skip.")       // L-3
	e.run("coach", "lesson", "new", "--target", "aw", "-s", "aw merge should say which check failed", "-m", "Evidence: T-217. Change: name it.")     // L-4
	e.run("coach", "lesson", "new", "--target", "protocol", "-s", "Tampered", "-m", "x", "--patch", "builder.diff")                                  // L-5

	if out := e.run("coach", "lesson", "list"); !strings.Contains(out, "L-1  proposed  persona:builder  coach") || !strings.Contains(out, "L-4  proposed  aw") {
		t.Fatalf("list:\n%s", out)
	}
	var ls []lessons.Lesson
	if err := json.Unmarshal([]byte(e.run("", "lesson", "list", "--json")), &ls); err != nil || len(ls) != 5 || ls[0].Summary != "Builders re-ask the architect for the API shape" {
		t.Fatalf("json: %v %+v", err, ls)
	}
	if out := e.run("coach", "lesson", "show", "L-1"); !strings.Contains(out, "L-1 proposed persona:builder") || !strings.Contains(out, "Evidence: threads m12") ||
		!strings.Contains(out, "+# lesson L-1") {
		t.Fatalf("show:\n%s", out)
	}
	if out := e.run("", "decisions"); !strings.Contains(out, "lesson  new  L-1 persona:builder: Builders re-ask the architect for the API shape (from coach)  aw lesson accept L-1 | aw lesson reject L-1 -m \"why\"") {
		t.Fatalf("aw decisions:\n%s", out)
	}

	e.appendConfig("[schedule.summary]\n")
	e.run("", "schedule", "run", "summary")
	if m := e.latest(""); !strings.Contains(m, "L-1 persona:builder: Builders re-ask") || !strings.Contains(m, "aw lesson accept L-1 | aw lesson reject L-1") {
		t.Fatalf("the summary:\n%s", m)
	}

	// Only the human decides.
	e.fails("coach", "only the human", "lesson", "accept", "L-1")
	e.fails("orchestrator", "only the human", "lesson", "reject", "L-1", "-m", "no")
	if string(mustRead(t, persona)) != before {
		t.Fatal("an agent's accept changed the persona")
	}

	// A patch that doesn't apply: accepted, nothing changed, and why.
	os.WriteFile(persona, []byte(strings.Replace(before, "description: Implements one", "description: Builds one", 1)), 0o644)
	stale := string(mustRead(t, persona))
	out = e.run("", "lesson", "accept", "L-2")
	if !strings.Contains(out, "L-2 accepted, but the patch doesn't apply, so nothing was changed") || string(mustRead(t, persona)) != stale {
		t.Fatalf("stale: %s", out)
	}
	os.WriteFile(persona, []byte(before), 0o644)

	// A patch changed since filing to touch code: refused, the lesson still proposed.
	os.WriteFile(filepath.Join(e.root, ".aw", "lessons", "L-5.diff"), mustRead(t, filepath.Join(e.root, "code.diff")), 0o644)
	e.fails("", "only files under .aw/", "lesson", "accept", "L-5")
	if string(mustRead(t, filepath.Join(e.root, "main.go"))) != "package main\n" || !strings.Contains(e.run("", "lesson", "show", "L-5"), "L-5 proposed") {
		t.Fatal("a patch outside .aw/ applied or decided")
	}

	// Accepted and applied.
	out = e.run("", "lesson", "accept", "L-1")
	if out != "L-1 applied: patched .aw/personas/builder.md (builder takes it at its next restart)\n" ||
		!strings.Contains(string(mustRead(t, persona)), "# lesson L-1: read docs/API.md") {
		t.Fatalf("accept: %q", out)
	}
	if out := e.run("", "lesson", "show", "L-1"); !strings.Contains(out, "L-1 applied") || !strings.Contains(out, "decided by human") {
		t.Fatalf("show after:\n%s", out)
	}
	e.fails("", "L-1 is applied", "lesson", "accept", "L-1")

	// No patch: accepted only. A rejection needs a reason.
	if out := e.run("", "lesson", "accept", "L-3"); !strings.Contains(out, "L-3 accepted: it has no patch") {
		t.Fatalf("no patch: %q", out)
	}
	e.fails("", "-m", "lesson", "reject", "L-4")

	// aw's own lesson: kept here without [lessons] aw_backlog; filed in aw's plan with it.
	plan := filepath.Join(t.TempDir(), "PLAN.md")
	os.WriteFile(plan, []byte("# agent-watch\n\n## Explicitly deferred\n\n- old\n"), 0o644)
	e.run("coach", "lesson", "new", "--target", "aw", "-s", "Another aw fault", "-m", "Evidence: e. Change: c.") // L-6
	if out := e.run("", "lesson", "accept", "L-6"); !strings.Contains(out, "L-6 accepted: kept in .aw/lessons only") {
		t.Fatalf("aw without a backlog: %q", out)
	}
	e.appendConfig(fmt.Sprintf("[lessons]\naw_backlog = %q\n", plan))
	if out := e.run("", "lesson", "accept", "L-4"); !strings.Contains(out, "L-4 applied: filed in "+plan) {
		t.Fatalf("aw: %q", out)
	}
	if got := string(mustRead(t, plan)); !strings.Contains(got, "- old\n- aw merge should say which check failed (lesson L-4 from "+filepath.Base(e.root)+", 2026-12-03): Evidence: T-217. Change: name it.\n") {
		t.Fatalf("aw's plan:\n%s", got)
	}

	if s := load(t, e.backend("")); len(s.Lessons) != 6 || s.Lessons[0].ID != "L-1" || s.Lessons[0].State != "applied" || s.Lessons[4].State != "proposed" || s.Lessons[4].By != "coach" {
		t.Fatalf("TUI lessons: %+v", s.Lessons)
	}
	e.run("", "lesson", "reject", "L-5", "-m", "the protocol says so already")
	if out := e.run("", "lesson", "show", "L-5"); !strings.Contains(out, "L-5 rejected") || !strings.Contains(out, "the protocol says so already") {
		t.Fatalf("rejected:\n%s", out)
	}
	if out := e.run("", "decisions"); strings.Contains(out, "lesson ") {
		t.Fatalf("decided lessons still in the decisions:\n%s", out)
	}
}

// D203: a line the human types into an agent is kept with its text, so the digest can find the
// same fix typed twice.
func TestPromptLogsText(t *testing.T) {
	t.Parallel()
	e := mainTeam(t)
	e.run("", "up")
	e.run("", "prompt", "architect", "run", "the", "tests")
	ws, err := usage.ReadWakes(filepath.Join(e.root, ".aw", "state", "typed.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var got []usage.Wake
	for _, w := range ws {
		if w.Kind == "prompt" {
			got = append(got, w)
		}
	}
	if len(got) != 1 || got[0].Detail != "run the tests" || got[0].Agent != "architect" || got[0].Label() != "prompt" {
		t.Fatalf("%+v", got)
	}
}

// D203: the revert evidence comes from the bug aw files when the check after merging reverts a
// merge (D175) and from git's "Reapply T-n:" commits (D190).
func TestLessonsRevertEvidence(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	p := e.project()
	e.run("orchestrator", "task", "new", "-s", "Duplicates")
	if _, err := p.Tasks.Report(mail.Watcher, "T-1", task.Task{Title: "T-1 broke the check after merging", Priority: task.Urgent}); err != nil {
		t.Fatal(err)
	}
	e.run("", "task", "close", "T-2", "-m", "not a bug: the check lacked DEDUP_ENABLED")
	out := e.run("", "lessons", "digest")
	if !strings.Contains(out, "Reverted by the check after merging:\n  T-1 at ") || !strings.Contains(out, "bug T-2: judged false: T-2 closed: not a bug: the check lacked DEDUP_ENABLED") {
		t.Fatalf("digest:\n%s", out)
	}
}

// D210: the digest has the tasks and aw's own decisions that wait for the human.
func TestLessonsDigestGated(t *testing.T) {
	t.Parallel()
	e := usageEnv(t)
	e.run("orchestrator", "task", "new", "-s", "Needs a merge", "-m", "x")
	e.run("orchestrator", "task", "wait", "T-1", "--until", "human merge of #706")
	e.run("orchestrator", "task", "new", "-s", "Refused", "-m", "x")
	f := filepath.Join(e.root, ".aw", "tasks", "T-2.md") // approved: a refused merge is open only then
	raw, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(f, []byte(strings.Replace(string(raw), "\nstate: new\n", "\nstate: approved\n", 1)), 0o644)
	if err := decisions.Note(filepath.Join(e.root, ".aw", "state"), "merge:T-2", decisions.Pending{Kind: decisions.Merge, At: e.clk,
		Text: "T-2 not merged by rules", Command: "aw merge T-2"}); err != nil {
		t.Fatal(err)
	}
	out := e.run("", "lessons", "digest")
	for _, want := range []string{"Waiting for the human: ", "\n  T-1 new: human merge of #706\n", "\n  merge new: T-2 not merged by rules\n"} {
		if !strings.Contains(out, want) {
			t.Fatalf("lacks %q:\n%s", want, out)
		}
	}
}
