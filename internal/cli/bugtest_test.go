package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// D236: what counts as a test, in the languages that projects under aw use.
func TestTestFile(t *testing.T) {
	t.Parallel()
	for _, f := range []string{
		"internal/cli/bugtest_test.go", "pkg/testdata/in.json", "test/run.sh", "Tests/LoginTests.swift", "Tests/Fixtures/in.json", "tests/e2e/login.py",
		"app/test_login.py", "app/tests.py", "src/login.test.ts", "src/login.spec.tsx", "src/__tests__/login.js", "cypress/login.cy.js",
		"src/test/java/a/LoginIT.java", "a/LoginTest.java", "a/TestLogin.java", "a/LoginTests.cs", "a/LoginSpec.scala", "a/LoginTest.kt",
		"spec/login_spec.rb", "lib/login_test.exs", "scripts/login.bats", "features/login.feature", "scripts/test-login.sh", "web/login-test.js",
		"a/login_test.cc", "e2e/run.sh",
	} {
		if !testFile(f) {
			t.Errorf("%s doesn't count", f)
		}
	}
	for _, f := range []string{
		"main.go", "latest.go", "internal/contest/contest.go", "a/Contest.java", "a/Latest.kt", "attestation.py", "docs/specs/login.md",
		"tests/README.md", "docs/test-plan.md", "api/openapi.spec.yaml", "a/OpenApiSpec.yaml", "greatest/hits.py", "a/Testimony.java", "protest.py", "",
	} {
		if testFile(f) {
			t.Errorf("%s counts", f)
		}
	}
}

const flagged = "[aw] "

// D236: a review-request for a bug whose branch changes no test file says so in one line.
func TestReviewRequestForBug(t *testing.T) {
	t.Parallel()
	const checks = "```checks\ngo test ./login\n```\n"
	for name, tc := range map[string]struct {
		task        bool   // a task, not a bug
		owner, body string // builder-1 when empty
		files       []string
		drop        string // a file of main that the branch deletes
		want        bool
	}{
		"no test":                     {files: []string{"login.go"}, want: true},
		"nothing changed":             {want: true},
		"a test":                      {files: []string{"login.go", "login_test.go"}},
		"a test in Python":            {files: []string{"login.py", "tests/login.py"}},
		"a name git quotes":           {files: []string{"é\"_test.go"}},
		"a test deleted":              {files: []string{"login.go"}, drop: "old_test.go", want: true},
		"not a bug":                   {task: true, files: []string{"login.go"}},
		"remote":                      {owner: "cox", files: []string{"login.go"}, want: true},
		"remote with checks":          {owner: "cox", body: checks, files: []string{"login.go"}},
		"remote with an empty block":  {owner: "cox", body: "```checks\n```\n", files: []string{"login.go"}, want: true},
		"checks that nobody will run": {body: checks, files: []string{"login.go"}, want: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := gitProject(t)
			e.team("[team]\norchestrator = 1\nbuilder = 2\nreviewer = 1\nqa = 1\n[[agent]]\nname = \"cox\"\npersona = \"builder\"\nruntime = \"coxswain\"\n" +
				"[coxswain]\ncontext = \"kc\"\nnamespaces = [\"samples\"]\nrepo = \"http://gitea/x.git\"\ngit_remote = \"cox\"\n")
			e.commit(e.root, "old_test.go", "package old\n", "old")
			e.run("", "task", "new", "-s", "Feature")
			id := "T-2"
			if tc.task {
				e.run("", "task", "new", "-s", "Login breaks", "-m", tc.body)
			} else {
				e.run("qa", "task", "report", "--for", "T-1", "-s", "Login breaks", "-m", "steps\n"+tc.body)
			}
			owner := tc.owner
			if owner == "" {
				owner = "builder-1"
			}
			e.run("orchestrator", "task", "assign", id, owner, "--reviewer", "reviewer")
			branch, dir := "aw/"+owner+"/"+id, filepath.Join(t.TempDir(), "w")
			e.git(e.root, "worktree", "add", "-q", "-b", branch, dir, "main")
			if err := e.project().Tasks.SetBranch(owner, id, branch); err != nil {
				t.Fatal(err)
			}
			for _, f := range tc.files {
				os.MkdirAll(filepath.Dir(filepath.Join(dir, f)), 0o755)
				e.commit(dir, f, "x\n", "fix")
			}
			if tc.drop != "" {
				e.git(dir, "rm", "-q", tc.drop)
				e.git(dir, "commit", "-q", "-m", "drop")
			}
			e.git(e.root, "rm", "-q", "old_test.go") // main moves on: not the branch's doing
			e.git(e.root, "commit", "-q", "-m", "main drops a test")
			boxes := e.mailFiles()
			e.run(owner, "mail", "send", "reviewer", "-s", "Review", "--kind", "review-request", "--task", id, "-m", "please")
			m := e.latest("reviewer")
			if got := strings.Count(m, flagged); got != map[bool]int{true: 1}[tc.want] || !strings.Contains(m, "please\n") {
				t.Errorf("flagged %d times, want %v:\n%s", got, tc.want, m)
			}
			if tc.want && (!strings.Contains(m, "\n\n[aw] "+id) || !strings.Contains(m, "main")) {
				t.Errorf("the line:\n%s", m)
			}
			if n := e.mailFiles() - boxes; n != 2 { // the reviewer's and the sender's copy
				t.Errorf("%d mails", n)
			}
		})
	}
}

// D236: only a review-request is flagged, a reply too, and not being able to look never stops it.
func TestReviewRequestForBugSends(t *testing.T) {
	t.Parallel()
	e := gitProject(t)
	e.team("[team]\norchestrator = 1\nbuilder = 1\nreviewer = 1\nqa = 1\n")
	e.run("", "task", "new", "-s", "Feature")
	e.run("qa", "task", "report", "--for", "T-1", "-s", "Login breaks")
	e.run("orchestrator", "task", "assign", "T-2", "builder", "--reviewer", "reviewer")
	ask := func() string {
		e.clk = e.clk.Add(time.Minute)
		e.run("builder", "mail", "send", "reviewer", "-s", "Review", "--kind", "review-request", "--task", "T-2", "-m", "please")
		return e.latest("reviewer")
	}
	if m := ask(); strings.Contains(m, flagged) { // no branch to look at
		t.Errorf("no branch:\n%s", m)
	}
	e.run("reviewer", "mail", "send", "-s", "no", "--kind", "changes-requested", "--task", "T-2", "-m", "1. x")
	if m := e.latest("builder"); strings.Contains(m, flagged) {
		t.Errorf("changes-requested:\n%s", m)
	}
	if err := e.project().Tasks.SetBranch("builder", "T-2", "aw/builder/gone"); err != nil {
		t.Fatal(err)
	}
	if m := ask(); strings.Contains(m, flagged) {
		t.Errorf("a branch that is gone:\n%s", m)
	}
	e.run("reviewer", "mail", "send", "-s", "no", "--kind", "changes-requested", "--task", "T-2", "-m", "1. x")
	e.git(e.root, "branch", "aw/builder/gone", "main")
	e.clk = e.clk.Add(time.Minute)
	e.run("builder", "mail", "reply", "latest", "--kind", "review-request", "-m", "done")
	if m := e.latest("reviewer"); strings.Count(m, flagged) != 1 {
		t.Errorf("a reply:\n%s", m)
	}
	e.clk = e.clk.Add(time.Minute)
	e.run("builder", "mail", "send", "reviewer", "-s", "Which one?", "--kind", "question", "--task", "T-2", "-m", "x")
	if m := e.latest("reviewer"); strings.Contains(m, flagged) || !strings.Contains(m, "Which one?") {
		t.Errorf("a question:\n%s", m)
	}
}

// D236: an owner who left the team doesn't stop the human's review-request, and the line is there.
func TestReviewRequestForBugOwnerLeft(t *testing.T) {
	t.Parallel()
	e := gitProject(t)
	team := "[team]\norchestrator = 1\nreviewer = 1\nqa = 1\n"
	e.team(team + "builder = 1\n")
	e.run("", "task", "new", "-s", "Feature")
	e.run("qa", "task", "report", "--for", "T-1", "-s", "Login breaks", "-m", "```checks\nmake test\n```\n")
	e.run("orchestrator", "task", "assign", "T-2", "builder", "--reviewer", "reviewer")
	e.git(e.root, "branch", "aw/builder/T-2", "main")
	if err := e.project().Tasks.SetBranch("builder", "T-2", "aw/builder/T-2"); err != nil {
		t.Fatal(err)
	}
	e.team(team)
	e.run("", "mail", "send", "reviewer", "-s", "Review", "--kind", "review-request", "--task", "T-2", "-m", "please")
	if m := e.latest("reviewer"); strings.Count(m, flagged) != 1 {
		t.Errorf("mail:\n%s", m)
	}
}

// D236: the test of a bug fix that was merged and reverted is still the branch's: it comes back with
// the next merge (D239).
func TestReviewRequestForBugReverted(t *testing.T) {
	t.Parallel()
	e := reapplyProject(t, "")
	e.run("", "task", "new", "-s", "Feature")
	e.run("qa", "task", "report", "--for", "T-1", "-s", "Login breaks")
	e.run("orchestrator", "task", "assign", "T-2", "builder-1", "--reviewer", "reviewer")
	e.run("builder-1", "task", "start", "T-2")
	e.commit(e.worktree("builder-1"), "login_test.go", "package feature\n", "test")
	e.run("builder-1", "mail", "send", "reviewer", "-s", "Review", "--kind", "review-request", "--task", "T-2", "-m", "please")
	e.run("reviewer", "mail", "send", "-s", "ok", "--kind", "approved", "--task", "T-2", "-m", "LGTM")
	e.run("devops", "merge", "T-2")
	e.revertHead()
	e.fixedTask("T-2", "builder-1", "login.go", "package feature\n", nil)
	if m := e.latest("reviewer"); strings.Contains(m, flagged) || !strings.Contains(m, "Again T-2") {
		t.Errorf("flagged:\n%s", m)
	}
}

// D236: what aw task report is given as the check is in the bug's text, whole, and isn't run.
func TestTaskReportCheck(t *testing.T) {
	t.Parallel()
	e := gitProject(t)
	e.team("[team]\norchestrator = 1\nbuilder = 1\nreviewer = 1\nqa = 1\n")
	e.run("", "task", "new", "-s", "Feature")
	ran := filepath.Join(t.TempDir(), "ran")
	e.run("qa", "task", "report", "--for", "T-1", "-s", "Login breaks", "-m", "steps", "--check", "touch "+ran+", then && go test ./login -run 'TestA|TestB'", "--check", "make e2e\nmake lint")
	show := e.run("builder", "task", "show", "T-2")
	for _, want := range []string{"steps\n\n", "\n    touch " + ran + ", then && go test ./login -run 'TestA|TestB'\n", "\n    make e2e\n    make lint\n"} {
		if !strings.Contains(show, want) {
			t.Errorf("no %q in:\n%s", want, show)
		}
	}
	if strings.Contains(show, "```checks") { // that would take the place of the project's own checks
		t.Errorf("a checks block:\n%s", show)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("the check was run")
	}
	e.run("qa", "task", "report", "--for", "T-1", "-s", "No text", "--check", "make e2e")
	if show := e.run("", "task", "show", "T-3"); !strings.Contains(show, "\n    make e2e\n") {
		t.Errorf("without -m:\n%s", show)
	}
	e.run("qa", "task", "report", "--for", "T-1", "-s", "No check", "-m", "steps")
	if b := e.onFile("T-4").Body; b != "steps\n" {
		t.Errorf("without --check: %q", b)
	}
	e.fails("qa", "empty", "task", "report", "--for", "T-1", "-s", "x", "--check", " ")
}

// D236 (T-26's review): a tab in a note doesn't shift the row.
func TestChangedNoteTab(t *testing.T) {
	t.Parallel()
	if s := (changeEvent{By: "b", Note: "a\tb\tc"}).String(); s != "note: a b c (b)" {
		t.Errorf("%q", s)
	}
}
