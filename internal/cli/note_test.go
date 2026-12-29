package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/task"
)

// mailFiles counts every message in every mailbox.
func (e *env) mailFiles() int {
	fs, _ := filepath.Glob(filepath.Join(e.root, ".aw", "mail", "*", "*", "*"))
	return len(fs)
}

// D234: aw task note puts a line on the task: no mail, no move. aw task show has it whole.
func TestTaskNote(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.moved("builder-1", inReview...)
	before, mails := e.onFile("T-1"), e.mailFiles()
	long := strings.Repeat("a long line ", 20) + "END"
	if out := e.run("builder-1", "task", "note", "T-1", "-m", "tests are green\n"+long); !strings.Contains(out, "T-1") {
		t.Errorf("says: %q", out)
	}
	e.run("reviewer", "task", "note", "T-1", "-m", "half read")
	after := e.onFile("T-1")
	if after.State != before.State || !after.Updated.Equal(before.Updated) || len(after.History) != len(before.History) {
		t.Errorf("the note moved the task: %+v", after)
	}
	if n := e.mailFiles(); n != mails {
		t.Errorf("%d mails, were %d", n, mails)
	}
	show := e.run("builder-1", "task", "show", "T-1")
	_, hist, _ := strings.Cut(show, "\nHistory:\n")
	lines := strings.Split(strings.TrimSpace(hist), "\n")
	n := len(lines)
	if n < 4 || !strings.Contains(lines[n-3], "builder-1") || !strings.HasSuffix(lines[n-3], "note: tests are green") ||
		!strings.HasPrefix(lines[n-2], "      ") || !strings.HasSuffix(lines[n-2], long) ||
		!strings.Contains(lines[n-1], "reviewer") || !strings.HasSuffix(lines[n-1], "note: half read") {
		t.Errorf("show:\n%s", show)
	}

	e.fails("builder-2", "owner", "task", "note", "T-1", "-m", "x")
	e.fails("architect", "owner", "task", "note", "T-1", "-m", "x")
	e.fails("builder-1", "empty", "task", "note", "T-1", "-m", " ")
	e.fails("builder-1", "empty", "task", "note", "T-1")
	e.fails("builder-1", "not found", "task", "note", "T-9", "-m", "x")
	for _, as := range []string{"", "orchestrator", "devops", "qa", "product-owner"} {
		e.run(as, "task", "note", "T-1", "-m", "seen")
	}
}

// D234: whoever follows the board sees others' notes there, cut to a line, once.
func TestTaskNoteChanged(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.moved("builder-1", inReview...)
	changed := func(as string, more ...string) string {
		return e.run(as, append([]string{"task", "list", "--changed"}, more...)...)
	}
	changed("orchestrator")
	e.run("builder-1", "task", "note", "T-1", "-m", "the parser is done\nand more")
	e.run("orchestrator", "task", "note", "T-1", "-m", "my own")
	e.run("reviewer", "task", "note", "T-1", "-m", strings.Repeat("x", 200)+"END")
	out := changed("orchestrator")
	if !strings.Contains(out, "note: the parser is done… (builder-1); note: xxx") || strings.Contains(out, "and more") || strings.Contains(out, "my own") || strings.Contains(out, "END") {
		t.Errorf("notes:\n%s", out)
	}
	if out := changed("orchestrator"); !strings.Contains(out, "nothing changed") {
		t.Errorf("again:\n%s", out)
	}
	e.run("builder-1", "task", "note", "T-1", "-m", "whole\ntext")
	var rows []changedRow
	if err := json.Unmarshal([]byte(changed("orchestrator", "--json")), &rows); err != nil || len(rows) != 1 || len(rows[0].Events) != 1 ||
		rows[0].Events[0].Note != "whole\ntext" || rows[0].State != task.InReview {
		t.Errorf("json: %+v %v", rows, err)
	}
	// The first time, where it stands: the last thing that happened, not every note.
	if out := changed("devops"); !strings.Contains(out, "note: whole… (builder-1)") || strings.Contains(out, "parser") {
		t.Errorf("first look:\n%s", out)
	}
	if out := changed("devops"); !strings.Contains(out, "nothing changed") {
		t.Errorf("first look, again:\n%s", out)
	}
}

// D234 (T-24's review): a filter on the first look hides tasks. The next look without it treats those
// as a first look does: where each open one stands, and nothing of the finished ones.
func TestTaskListChangedFirstFiltered(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.moved("builder-1", inReview...) // T-1
	for _, s := range []string{"Done with", "New", "Assigned"} {
		e.run("orchestrator", "task", "new", "-s", s) // T-2, T-3, T-4
	}
	e.run("", "task", "close", "T-2", "-m", "not needed")
	e.run("orchestrator", "task", "assign", "T-4", "builder-2")
	changed := func(more ...string) string {
		return e.run("orchestrator", append([]string{"task", "list", "--changed"}, more...)...)
	}
	if out := changed("--state", "new"); !strings.Contains(out, "T-3") || strings.Contains(out, "T-1") || strings.Contains(out, "T-4") {
		t.Fatalf("filtered:\n%s", out)
	}
	if out := changed("--owner", "builder-2"); !strings.Contains(out, "T-4") || strings.Contains(out, "T-1") || strings.Contains(out, "new by") {
		t.Fatalf("another filter:\n%s", out)
	}
	e.run("orchestrator", "task", "new", "-s", "Made since") // T-5, its own: not news
	e.run("", "task", "new", "-s", "The human's")            // T-6
	e.run("", "task", "assign", "T-6", "builder-2")
	out := changed()
	for _, not := range []string{"T-2", "T-3", "T-4", "T-5"} {
		if strings.Contains(out, not) {
			t.Errorf("has %q:\n%s", not, out)
		}
	}
	for _, want := range []string{"in-review by human", "new by human; assigned by human"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q:\n%s", want, out)
		}
	}
	if n := strings.Count(out, "\n"); n != 3 {
		t.Errorf("%d lines, want the header, T-1 and T-6:\n%s", n, out)
	}
	if out := changed(); !strings.Contains(out, "nothing changed") {
		t.Errorf("again:\n%s", out)
	}
}

// D234: status mail about a task between agents is delivered, and its sender told that a note would
// do. Not where a note wouldn't: to the human, from the human, about no task or a finished one, or
// where the sender may not write one.
func TestStatusHint(t *testing.T) {
	t.Parallel()
	const hint = "aw task note T-1"
	e := initialised(t)
	e.moved("builder-1", inReview...)
	send := func(as, to, kind string, more ...string) string {
		return e.run(as, append([]string{"mail", "send", to, "-s", "s", "--kind", kind, "-m", "x"}, more...)...)
	}
	n := e.mails("orchestrator", "status", "T-1")
	if out := send("builder-1", "orchestrator", "status", "--task", "T-1"); !strings.Contains(out, "sent ") || !strings.Contains(out, hint) {
		t.Errorf("no hint: %s", out)
	}
	if got := e.mails("orchestrator", "status", "T-1"); got != n+1 {
		t.Errorf("%d status mails, want %d", got, n+1)
	}
	if out := e.run("orchestrator", "mail", "reply", "latest", "--kind", "status", "-m", "ok"); !strings.Contains(out, hint) {
		t.Errorf("a reply: %s", out)
	}
	if out := send("builder-1", "human", "status", "--task", "T-1", "--cc", "orchestrator"); !strings.Contains(out, hint) {
		t.Errorf("an agent has a copy: %s", out)
	}
	for name, out := range map[string]string{
		"to the human":   send("builder-1", "human", "status", "--task", "T-1"),
		"from the human": send("", "builder-1", "status", "--task", "T-1"),
		"no task":        send("builder-1", "orchestrator", "status"),
		"a question":     send("builder-1", "orchestrator", "question", "--task", "T-1"),
		"may not note":   send("architect", "orchestrator", "status", "--task", "T-1"),
	} {
		if strings.Contains(out, "aw task note") {
			t.Errorf("%s: %s", name, out)
		}
	}
	e.run("", "task", "close", "T-1", "-m", "x")
	if out := send("builder-1", "orchestrator", "status", "--task", "T-1"); strings.Contains(out, "aw task note") {
		t.Errorf("a finished task takes no notes: %s", out)
	}
}

// D234: a builder that writes notes and doesn't move is still found: the watcher's clocks don't see
// notes.
func TestNotesDontHideStale(t *testing.T) {
	t.Parallel()
	for _, notes := range []bool{false, true} {
		e := gitProject(t)
		e.team("[team]\norchestrator = 1\nbuilder = 2\nreviewer = 1\n")
		e.run("orchestrator", "task", "new", "-s", "Feature")
		e.run("orchestrator", "task", "assign", "T-1", "builder-1")
		e.run("builder-1", "task", "start", "T-1")
		var out string
		for range 7 {
			e.clk = e.clk.Add(10 * time.Minute)
			if notes {
				e.run("builder-1", "task", "note", "T-1", "-m", "still at it")
			}
			out += e.run("", "watch", "--once")
		}
		if n := strings.Count(out, "stale task T-1 reported"); n != 1 {
			raw, _ := os.ReadFile(filepath.Join(e.root, ".aw", "tasks", "T-1.md"))
			t.Errorf("notes %v: reported %d times\n%s\n%s", notes, n, out, raw)
		}
	}
}
