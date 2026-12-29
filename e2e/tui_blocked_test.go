package e2e

import (
	"strings"
	"testing"
	"time"
)

// blockedProject has T-1 of architect, blocked by it with a mail, and a TUI on :tasks.
func blockedProject(t *testing.T, reason string) (*project, *tuiServer) {
	t.Helper()
	p := newProject(t, "orchestrator", "architect")
	p.must("task", "new", "-s", "Login 1")
	p.must("task", "assign", "T-1", "architect")
	p.mustAs("architect", "mail", "send", "-s", "No key", "--kind", "blocked", "--task", "T-1", "-m", reason)
	s := p.startTUI()
	s.shows("Agents(all)[2]")
	s.send(":")
	s.typeText("tasks")
	s.send("Enter")
	s.shows("Tasks(all)[1]")
	return p, s
}

func (s *tuiServer) gone(text string) {
	s.t.Helper()
	s.waitFor("a screen without "+text, func(scr string) bool { return !strings.Contains(scr, text) })
}

// openBlocked opens the dialog on the row under the cursor once the list has caught up: b goes by the task
// as the list last read it. Until then the dialog lacks want, or b asks for a reason to block the task. It
// presses a key only after the last one has shown, or the next one goes to another view or into the prompt.
func (s *tuiServer) openBlocked(want string) {
	s.t.Helper()
	const dialog, prompt = "> 1 Unblock", "because>"
	open := func(scr string) bool { return strings.Contains(scr, dialog) || strings.Contains(scr, prompt) }
	var scr string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		s.send("b")
		s.waitFor("what b opens", func(now string) bool { scr = now; return open(now) })
		if strings.Contains(scr, dialog) && strings.Contains(scr, want) {
			return
		}
		s.send("Escape")
		s.waitFor("the list again", func(now string) bool { return !open(now) })
	}
	s.t.Fatalf("no dialog with %q; the last thing b opened:\n%s", want, scr)
}

func (p *project) taskHas(id string, want ...string) {
	p.t.Helper()
	out := p.must("task", "show", id)
	for _, w := range want {
		if !strings.Contains(out, w) {
			p.t.Fatalf("%s lacks %q:\n%s", id, w, out)
		}
	}
}

// T-38 (D244): b on a blocked task shows the whole reason, esc changes nothing, and b then enter unblocks.
func TestE2EBlockedUnblock(t *testing.T) {
	e2e(t)
	p, s := blockedProject(t, "I need the \x1b[31mAPI\x1b[2J key.\n\nWho has it?")
	before := p.must("task", "show", "T-1")
	s.send("b")
	s.shows("Blocked by architect")
	s.shows("I need the API key.") // the escape codes in the mail do nothing
	s.shows("Who has it?")
	s.shows("> 1 Unblock")
	s.shows("goes back to assigned")
	s.send("Escape")
	s.gone("Blocked by architect")
	if after := p.must("task", "show", "T-1"); after != before {
		t.Fatalf("esc changed the task:\n%s\nit was:\n%s", after, before)
	}
	s.send("b")
	s.shows("> 1 Unblock")
	s.send("Enter")
	s.shows("T-1 is assigned")
	p.taskHas("T-1", "State: assigned", "blocked → assigned (unblock)")

	// Not blocked: b asks for a reason and blocks, as before. With no mail, that reason is shown.
	s.waitFor("the row as assigned", func(scr string) bool {
		return strings.Contains(scr, "T-1  Login 1  assigned")
	})
	s.send("b")
	s.shows("block T-1 because>")
	s.typeText("waiting for Bob")
	s.send("Enter")
	s.shows("blocked T-1")
	s.waitFor("the row as blocked", func(scr string) bool {
		return strings.Contains(scr, "T-1  Login 1  blocked")
	})
	s.openBlocked("Blocked by human")
	s.shows("waiting for Bob")
}

// T-38 (D244): the options that keep the task blocked, and closing it.
func TestE2EBlockedOtherOptions(t *testing.T) {
	e2e(t)
	p, s := blockedProject(t, "I need the API key.")
	s.send("b")
	s.shows("> 1 Unblock")
	s.send("3")
	s.shows("give T-1 to")
	s.typeText("nobody")
	s.send("Enter")
	s.shows("is not an agent in this project")
	p.taskHas("T-1", "State: blocked", "Owner: architect")

	s.send("b")
	s.shows("> 1 Unblock")
	s.send("3")
	s.shows("give T-1 to")
	s.typeText("orchestrator")
	s.send("Enter")
	s.shows("assigned T-1 to orchestrator")
	p.taskHas("T-1", "State: blocked", "Owner: orchestrator")

	s.openBlocked("tells orchestrator")
	s.send("Down", "Down", "Down")
	s.shows("> 4 Say what it waits for")
	s.send("Enter")
	s.shows("T-1 waits for>")
	s.typeText("the vendor")
	s.send("Enter")
	s.shows("T-1 waits for the vendor")
	p.taskHas("T-1", "State: blocked", "waiting: the vendor")
	s.openBlocked("Waits for the vendor")

	s.send("5")
	s.shows("close T-1 because>")
	s.typeText("not needed")
	s.send("Enter")
	s.shows("Close T-1 for good?")
	s.send("n")
	s.gone("for good?")
	p.taskHas("T-1", "State: blocked")
	s.send("b")
	s.shows("> 1 Unblock")
	s.send("5")
	s.shows("close T-1 because>")
	s.typeText("not needed")
	s.send("Enter")
	s.shows("Close T-1 for good?")
	s.send("y")
	s.shows("closed T-1")
	p.taskHas("T-1", "State: closed", "close not needed")
}

// T-38 (D244): an answer given on the task's own page is added and mailed, and the unblock comes last.
func TestE2EBlockedAnswerOnPage(t *testing.T) {
	e2e(t)
	p, s := blockedProject(t, "I need the API key.")
	s.send("Enter")
	s.shows("<b>")
	s.shows("State: blocked")
	s.send("b")
	s.shows("> 1 Unblock")
	s.send("2")
	s.shows("Answer T-1")
	s.send("C-s")
	s.shows("the answer is empty")
	p.taskHas("T-1", "State: blocked")
	s.typeText("Use key 7.")
	s.send("Enter")
	s.typeText("Bob has it.")
	s.send("C-s")
	s.shows("architect told")
	s.shows("State: assigned") // the page is read again
	out := p.must("task", "show", "T-1")
	amend, unblock := strings.LastIndex(out, "amend: Use key 7."), strings.LastIndex(out, "(unblock)")
	if !strings.Contains(out, "Use key 7.\nBob has it.") || amend < 0 || unblock < amend {
		t.Fatalf("answer, then unblock:\n%s", out)
	}
	if m := p.mustAs("architect", "mail", "read", "latest"); !strings.Contains(m, "Use key 7.\nBob has it.") {
		t.Fatalf("architect's mail:\n%s", m)
	}
}

// T-38 (D244): what is chosen in a dialog older than the task's last change does nothing.
func TestE2EBlockedChangedMeanwhile(t *testing.T) {
	e2e(t)
	p, s := blockedProject(t, "I need the API key.")
	s.send("b")
	s.shows("> 1 Unblock")
	p.must("task", "unblock", "T-1")
	p.must("task", "block", "T-1", "-m", "something else")
	before := p.must("task", "show", "T-1")
	s.send("Enter")
	s.shows("it changed meanwhile")
	if after := p.must("task", "show", "T-1"); after != before {
		t.Fatalf("the old dialog changed the task:\n%s", after)
	}
	s.openBlocked("something else")
	p.must("task", "unblock", "T-1")
	s.send("Enter")
	s.shows("the task is not blocked")
	p.taskHas("T-1", "State: assigned")
}
