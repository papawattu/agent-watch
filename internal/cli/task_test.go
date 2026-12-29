package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func taskState(t *testing.T, e *env, id string) string {
	t.Helper()
	var rows []map[string]any
	if err := json.Unmarshal([]byte(e.run("", "task", "list", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r["id"] == id {
			return r["state"].(string)
		}
	}
	t.Fatalf("no task %s in list", id)
	return ""
}

func countFiles(dir string) int {
	ents, _ := os.ReadDir(dir)
	return len(ents)
}

// K2: task commands are limited by capability; the human may do everything.
func TestTaskCapabilities(t *testing.T) {
	t.Parallel()
	e := gitProject(t) // task start creates the branch (D14)
	e.fails("builder-1", "task.manage", "task", "new", "-s", "sneaky")
	e.fails("qa", "task.manage", "task", "new", "-s", "sneaky")
	if out := e.run("orchestrator", "task", "new", "-s", "Login form", "-m", "Accept: logs in"); !strings.Contains(out, "T-1") {
		t.Fatalf("new: %s", out)
	}
	e.run("", "task", "new", "-s", "Human made") // T-2

	e.fails("builder-1", "task.manage", "task", "assign", "T-1", "builder-1")
	e.fails("builder-1", "task.manage", "task", "close", "T-1")
	e.fails("builder-1", "task.manage", "task", "block", "T-1")
	e.fails("builder-1", "task.manage", "task", "unblock", "T-1")
	e.fails("builder-1", "task.report", "task", "report", "-s", "bug", "--for", "T-1")
	e.fails("reviewer", "task.report", "task", "report", "-s", "bug", "--for", "T-1")
	if out := e.run("qa", "task", "report", "-s", "Crash", "--for", "T-1"); !strings.Contains(out, "T-3") {
		t.Fatalf("report: %s", out)
	}
	e.run("product-owner", "task", "report", "-s", "Wrong copy", "--for", "T-1")

	e.run("orchestrator", "task", "assign", "T-1", "builder-1")
	e.fails("builder-2", "owner", "task", "start", "T-1")
	e.run("builder-1", "task", "start", "T-1")
	if s := taskState(t, e, "T-1"); s != "in-progress" {
		t.Fatalf("state %s", s)
	}
	e.run("", "task", "close", "T-2", "-m", "not needed")
	if s := taskState(t, e, "T-2"); s != "closed" {
		t.Fatalf("state %s", s)
	}
}

// K6 + D5 + D6: mail moves tasks; refused sends deliver nothing.
func TestMailMovesTasks(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.run("", "task", "new", "-s", "Login")
	e.run("orchestrator", "task", "assign", "T-1", "builder-1", "--reviewer", "reviewer")
	reviewerNew := filepath.Join(e.root, ".aw", "mail", "reviewer", "new")
	builderSent := filepath.Join(e.root, ".aw", "mail", "builder-1", "sent")

	// approved before review: refused with the reason, nothing delivered or kept in sent/.
	e.fails("builder-1", "assigned", "mail", "send", "reviewer", "-s", "x", "--kind", "approved", "--task", "T-1", "-m", "x")
	e.fails("builder-1", `"T-7"`, "mail", "send", "reviewer", "-s", "x", "--kind", "question", "--task", "T-7", "-m", "x")
	e.fails("builder-1", `"t-1"`, "mail", "send", "reviewer", "-s", "x", "--kind", "question", "--task", "t-1", "-m", "x")
	e.fails("builder-1", `"reviw-request"`, "mail", "send", "reviewer", "-s", "x", "--kind", "reviw-request", "--task", "T-1", "-m", "x")
	if n := countFiles(reviewerNew) + countFiles(builderSent); n != 0 {
		t.Fatalf("refused sends left %d files", n)
	}

	e.run("builder-1", "mail", "send", "reviewer", "-s", "Please review", "--kind", "review-request", "--task", "T-1", "-m", "branch aw/builder-1/T-1")
	if s := taskState(t, e, "T-1"); s != "in-review" {
		t.Fatalf("after review-request: %s", s)
	}
	// The reply's task comes from the original message.
	e.run("reviewer", "mail", "reply", "latest", "--kind", "approved", "-m", "LGTM")
	if s := taskState(t, e, "T-1"); s != "approved" {
		t.Fatalf("after approved reply: %s", s)
	}
	show := e.run("", "task", "show", "T-1")
	for _, want := range []string{"T-1", "Login", "approved", "builder-1", "reviewer", "review-request", "in-review"} {
		if !strings.Contains(show, want) {
			t.Errorf("show missing %q:\n%s", want, show)
		}
	}
}

// K7: an owner removed from the config shows as (gone) and can be reassigned.
func TestGoneOwner(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.run("", "task", "new", "-s", "Login")
	e.run("", "task", "assign", "T-1", "builder-2")
	os.WriteFile(filepath.Join(e.root, ".aw", "aw.toml"), []byte("[team]\norchestrator = 1\nbuilder = 1\nreviewer = 1\n"), 0o644)

	if out := e.run("", "task", "list"); !strings.Contains(out, "builder-2 (gone)") {
		t.Fatalf("list should mark the gone owner:\n%s", out)
	}
	e.fails("orchestrator", "ghost", "task", "assign", "T-1", "ghost")
	e.fails("orchestrator", "human", "task", "assign", "T-1", "human")
	e.run("orchestrator", "task", "assign", "T-1", "builder") // builder = 1 names it "builder"
	if out := e.run("", "task", "list"); strings.Contains(out, "(gone)") || !strings.Contains(out, "builder") {
		t.Fatalf("after reassign:\n%s", out)
	}
}

// K8: assign mails the new owner.
func TestAssignMailsOwner(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.run("", "task", "new", "-s", "Login form", "-m", "Acceptance: logs in")
	out := e.run("orchestrator", "task", "assign", "T-1", "builder-1")
	if !strings.Contains(out, "assigned T-1 to builder-1") {
		t.Fatalf("assign output: %s", out)
	}
	msg := e.run("builder-1", "mail", "read", "latest")
	for _, want := range []string{"From: orchestrator", "Kind: task", "Task: T-1", "Subject: T-1: Login form", "Acceptance: logs in"} {
		if !strings.Contains(msg, want) {
			t.Errorf("assignment mail missing %q:\n%s", want, msg)
		}
	}
}

// K10: list filters, mine, show.
func TestTaskViews(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	if out := e.run("", "task", "list"); !strings.Contains(out, "no tasks") {
		t.Fatalf("empty list: %s", out)
	}
	e.run("", "task", "new", "-s", "One")
	e.run("", "task", "new", "-s", "Two")
	e.run("", "task", "new", "-s", "Three")
	e.run("", "task", "assign", "T-1", "builder-1")
	e.run("", "task", "assign", "T-2", "builder-1")
	e.run("", "task", "assign", "T-3", "builder-2")
	e.run("", "task", "close", "T-2")

	out := e.run("", "task", "list")
	for _, want := range []string{"ID", "TITLE", "STATE", "OWNER", "T-1", "One", "assigned", "T-2", "closed", "builder-2"} {
		if !strings.Contains(out, want) {
			t.Errorf("list missing %q:\n%s", want, out)
		}
	}
	if out := e.run("", "task", "list", "--owner", "builder-2"); strings.Contains(out, "T-1") || !strings.Contains(out, "T-3") {
		t.Fatalf("--owner:\n%s", out)
	}
	if out := e.run("", "task", "list", "--state", "closed"); strings.Contains(out, "T-1") || !strings.Contains(out, "T-2") {
		t.Fatalf("--state:\n%s", out)
	}
	e.fails("", `"done-ish"`, "task", "list", "--state", "done-ish")

	mine := e.run("builder-1", "task", "mine")
	if !strings.Contains(mine, "T-1") || strings.Contains(mine, "T-2") || strings.Contains(mine, "T-3") {
		t.Fatalf("mine shows only my open tasks:\n%s", mine)
	}
	if out := e.run("qa", "task", "mine"); !strings.Contains(out, "no tasks") {
		t.Fatalf("mine for qa: %s", out)
	}
	e.fails("", "T-9", "task", "show", "T-9")
	e.fails("", "title", "task", "new", "-s", "")
}

// K3 through the CLI: a bug sends the parent back to in-qa once merged.
func TestBugFlowCLI(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.run("", "task", "new", "-s", "Feature")
	e.run("orchestrator", "task", "assign", "T-1", "builder-1", "--reviewer", "reviewer")
	e.run("builder-1", "mail", "send", "reviewer", "-s", "rr", "--kind", "review-request", "--task", "T-1", "-m", "x")
	e.run("reviewer", "mail", "send", "devops", "-s", "ok", "--kind", "approved", "--task", "T-1", "-m", "x")
	e.run("devops", "mail", "send", "qa", "-s", "in main", "--kind", "merged", "--task", "T-1", "-m", "x")
	e.run("qa", "task", "report", "-s", "Crash", "--for", "T-1", "-m", "steps")
	e.run("qa", "mail", "send", "orchestrator", "-s", "fails", "--kind", "qa-failed", "--task", "T-1", "-m", "T-2")
	if s := taskState(t, e, "T-1"); s != "qa-failed" {
		t.Fatalf("T-1: %s", s)
	}
	if show := e.run("", "task", "show", "T-2"); !strings.Contains(show, "bug") || !strings.Contains(show, "T-1") {
		t.Fatalf("bug show:\n%s", show)
	}
	e.run("orchestrator", "task", "assign", "T-2", "builder-2", "--reviewer", "reviewer")
	e.run("builder-2", "mail", "send", "reviewer", "-s", "rr", "--kind", "review-request", "--task", "T-2", "-m", "x")
	e.run("reviewer", "mail", "send", "devops", "-s", "ok", "--kind", "approved", "--task", "T-2", "-m", "x")
	e.run("devops", "mail", "send", "qa", "-s", "fix in main", "--kind", "merged", "--task", "T-2", "-m", "x")
	if s := taskState(t, e, "T-1"); s != "in-qa" {
		t.Fatalf("T-1 should be back in QA: %s", s)
	}
}

// D4 through the CLI: an agent blocks by mail, the orchestrator unblocks.
func TestBlockCLI(t *testing.T) {
	t.Parallel()
	e := gitProject(t) // task start creates the branch (D14)
	e.run("", "task", "new", "-s", "Login")
	e.run("", "task", "assign", "T-1", "builder-1")
	e.run("builder-1", "task", "start", "T-1")
	e.run("builder-1", "mail", "send", "orchestrator", "-s", "need key", "--kind", "blocked", "--task", "T-1", "-m", "no API key")
	if show := e.run("", "task", "show", "T-1"); !strings.Contains(show, "State: blocked") || !strings.Contains(show, "Blocked from: in-progress") {
		t.Fatalf("show:\n%s", show)
	}
	if out := e.run("orchestrator", "task", "unblock", "T-1"); !strings.Contains(out, "in-progress") {
		t.Fatalf("unblock: %s", out)
	}
	if out := e.run("orchestrator", "task", "block", "T-1", "-m", "waiting on design"); !strings.Contains(out, "was in-progress") {
		t.Fatalf("block: %s", out)
	}
	e.fails("orchestrator", "blocked", "task", "block", "T-1")
}

// D145: aw task amend adds to an open task's description. A local owner is mailed the
// amendment; a remote owner isn't (it reads no mail, D144), and the output says its next Loop
// is told. Only task.manage may amend.
func TestTaskAmendCLI(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.run("", "task", "new", "-s", "Login", "-m", "Build the login page.")
	e.run("", "task", "assign", "T-1", "builder-1")
	out := e.run("orchestrator", "task", "amend", "T-1", "-m", "Also handle the expired-session redirect.")
	if !strings.Contains(out, "T-1 amended, and builder-1 told") {
		t.Fatalf("amend: %s", out)
	}
	if show := e.run("", "task", "show", "T-1"); !strings.Contains(show, "Build the login page.") ||
		!strings.Contains(show, "## Amendment (orchestrator, ") || !strings.Contains(show, "expired-session redirect") ||
		!strings.Contains(show, "amend: Also handle the expired-session redirect.") {
		t.Fatalf("show:\n%s", show)
	}
	if inbox := e.run("builder-1", "mail", "inbox"); !strings.Contains(inbox, "T-1 amended: Login") {
		t.Fatalf("owner not told:\n%s", inbox)
	}
	e.fails("builder-1", "task.manage", "task", "amend", "T-1", "-m", "x")
	e.fails("orchestrator", "nothing to amend", "task", "amend", "T-1")

	r := remoteEnv(t)
	r.run("", "task", "new", "-s", "Docs", "-m", "Fix the docs.")
	r.run("", "task", "assign", "T-1", "cox-builder-1")
	before := r.run("cox-builder-1", "mail", "inbox")
	out = r.run("orchestrator", "task", "amend", "T-1", "-m", "And the README.")
	if !strings.Contains(out, "cox-builder-1 is remote: its next Loop for T-1 is told this") || strings.Contains(out, "told,") {
		t.Fatalf("remote amend: %s", out)
	}
	if after := r.run("cox-builder-1", "mail", "inbox"); strings.Count(after, "\n") != strings.Count(before, "\n") ||
		strings.Contains(after, "amended") {
		t.Fatalf("a remote owner is not mailed:\nbefore %s\nafter %s", before, after)
	}
}

// D163: --priority on aw task new and amend; show and list mark a priority that isn't normal.
func TestTaskPriorityCLI(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.run("", "task", "new", "-s", "Hotfix", "--priority", "urgent") // T-1
	e.run("", "task", "new", "-s", "Feature")                        // T-2
	e.run("", "task", "new", "-s", "Tidy", "--priority", "low")      // T-3
	e.fails("", `unknown priority "high"`, "task", "new", "-s", "x", "--priority", "high")

	if show := e.run("", "task", "show", "T-1"); !strings.Contains(show, "Priority: urgent\n") {
		t.Fatalf("show urgent:\n%s", show)
	}
	if show := e.run("", "task", "show", "T-2"); strings.Contains(show, "Priority") {
		t.Fatalf("normal isn't shown:\n%s", show)
	}
	list := e.run("", "task", "list")
	for _, want := range []string{"T-1!", "T-3↓"} {
		if !strings.Contains(list, want) {
			t.Fatalf("list lacks %q:\n%s", want, list)
		}
	}
	if strings.Contains(list, "T-2!") || strings.Contains(list, "T-2↓") {
		t.Fatalf("normal is unmarked:\n%s", list)
	}
	if js := e.run("", "task", "list", "--json"); !strings.Contains(js, `"priority":"urgent"`) || strings.Count(js, `"priority"`) != 2 {
		t.Fatalf("json: %s", js)
	}

	e.run("", "task", "assign", "T-2", "builder-1")
	before := e.run("builder-1", "mail", "inbox")
	if out := e.run("orchestrator", "task", "amend", "T-2", "--priority", "urgent"); out != "T-2 is now urgent\n" {
		t.Fatalf("amend priority: %q", out)
	}
	if after := e.run("builder-1", "mail", "inbox"); strings.Count(after, "\n") != strings.Count(before, "\n") || strings.Contains(after, "amended") {
		t.Fatalf("a priority change alone mails no one:\n%s", after)
	}
	if show := e.run("", "task", "show", "T-2"); !strings.Contains(show, "Priority: urgent\n") || !strings.Contains(show, "(priority urgent)") {
		t.Fatalf("show after amend:\n%s", show)
	}
	out := e.run("orchestrator", "task", "amend", "T-2", "--priority", "normal", "-m", "Not so urgent after all.")
	if !strings.Contains(out, "T-2 is now normal") || !strings.Contains(out, "T-2 amended, and builder-1 told") {
		t.Fatalf("amend both: %q", out)
	}
	if show := e.run("", "task", "show", "T-2"); strings.Contains(show, "Priority:") || !strings.Contains(show, "Not so urgent") {
		t.Fatalf("show after normal:\n%s", show)
	}
	e.fails("orchestrator", `unknown priority "soon"`, "task", "amend", "T-2", "--priority", "soon")
	e.fails("orchestrator", "nothing to amend", "task", "amend", "T-2")
	e.fails("builder-1", "task.manage", "task", "amend", "T-2", "--priority", "low")
}

// D163: aw task assign T-n @remote picks the remote agent with the fewest open tasks (ties to
// config order), then assigns as usual: the chosen agent is the owner, is mailed, and is named.
func TestAssignRemote(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.run("", "task", "new", "-s", "x")
	e.fails("", `no remote agents: add one with runtime = "coxswain"`, "task", "assign", "T-1", "@remote")

	e = coxEnv(t)
	os.WriteFile(filepath.Join(e.root, ".aw", "aw.toml"), []byte("[team]\norchestrator = 1\nbuilder = 1\nreviewer = 1\n"+
		"[[agent]]\nname = \"cox-builder-1\"\npersona = \"builder\"\nruntime = \"coxswain\"\n"+
		"[[agent]]\nname = \"cox-builder-2\"\npersona = \"builder\"\nruntime = \"coxswain\"\n"+
		"[coxswain]\ncontext = \"kc\"\nnamespaces = [\"samples\"]\nrepo = \"http://gitea/x.git\"\ngit_remote = \"cox\"\n"), 0o644)
	for i := 0; i < 6; i++ {
		e.run("", "task", "new", "-s", "job")
	}
	e.run("", "task", "assign", "T-6", "builder") // a local agent's tasks don't count
	assign := func(id, want string) {
		t.Helper()
		out := e.run("orchestrator", "task", "assign", id, "@remote", "--reviewer", "reviewer")
		if !strings.Contains(out, "assigned "+id+" to "+want+" (@remote") {
			t.Fatalf("assign %s: %q, want %s", id, out, want)
		}
		if show := e.run("", "task", "show", id); !strings.Contains(show, "Owner: "+want+"\n") ||
			!strings.Contains(show, "Reviewer: reviewer\n") || !strings.Contains(show, "(owner "+want+")") {
			t.Fatalf("show %s:\n%s", id, show)
		}
	}
	assign("T-1", "cox-builder-1") // 0, 0: config order
	assign("T-2", "cox-builder-2") // 1, 0
	assign("T-3", "cox-builder-1") // 1, 1
	if inbox := e.run("cox-builder-2", "mail", "inbox"); !strings.Contains(inbox, "T-2: job") {
		t.Fatalf("the chosen agent is mailed:\n%s", inbox)
	}
	e.run("", "task", "close", "T-1")
	e.run("", "task", "close", "T-3")
	assign("T-4", "cox-builder-1") // 0 open (two closed), 1
	assign("T-5", "cox-builder-1") // 1, 1
	assign("T-5", "cox-builder-1") // reassigning: T-5 itself isn't counted, so 1, 1 (not 2, 1)
}

// D171: aw task wait marks a new or blocked task as waiting for something outside the team
// (task.manage); show says so, until anything else happens to the task.
func TestTaskWaitCLI(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.run("orchestrator", "task", "new", "-s", "Cut notice")
	if out := e.run("orchestrator", "task", "wait", "T-1", "--until", "the next release cut"); !strings.Contains(out, "T-1 waits for the next release cut") {
		t.Fatalf("wait: %q", out)
	}
	if out := e.run("", "task", "show", "T-1"); !strings.Contains(out, "Waiting for: the next release cut") {
		t.Fatalf("show: %q", out)
	}
	e.fails("builder-1", "task.manage", "task", "wait", "T-1", "--until", "x")
	e.fails("orchestrator", "what the task waits for", "task", "wait", "T-1")
	e.run("orchestrator", "task", "amend", "T-1", "-m", "release is v0.4.0")
	if out := e.run("", "task", "show", "T-1"); strings.Contains(out, "Waiting for") {
		t.Fatalf("an amendment ends the wait: %q", out)
	}
}
