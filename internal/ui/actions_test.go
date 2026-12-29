package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"agent-watch/internal/task"
)

func (h *harness) last(prefix string) string {
	h.t.Helper()
	for i := len(h.f.calls) - 1; i >= 0; i-- {
		if strings.HasPrefix(h.f.calls[i], prefix) {
			return h.f.calls[i]
		}
	}
	h.t.Fatalf("no %q call in %q", prefix, h.f.calls)
	return ""
}

func (h *harness) none(prefix string) {
	h.t.Helper()
	if n := h.f.count(prefix); n != 0 {
		h.t.Fatalf("want no %q calls, got %d: %q", prefix, n, h.f.calls)
	}
}

func (h *harness) text() *textView {
	h.t.Helper()
	v, ok := h.a.top().(*textView)
	if !ok {
		h.t.Fatalf("top view is %T, not a text view", h.a.top())
	}
	return v
}

// F1 (D35): compose from the agents and tasks views.
func TestCompose(t *testing.T) {
	h := newH(t, 100, 30)
	h.keys("m")
	h.has("To:", "builder-1", "Subject:", "Body:")
	h.keys("Hello there")
	h.key(tea.KeyTab) // Kind
	h.keys("question")
	h.key(tea.KeyTab) // Task
	h.key(tea.KeyTab) // Body
	h.keys("line one")
	h.key(tea.KeyEnter) // a new line in Body, not the next field
	h.keys("line two")
	h.key(tea.KeyCtrlS)
	if got := h.last("send"); got != `send to=builder-1 subject=Hello there kind=question task= body="line one\nline two"` {
		t.Fatalf("send: %s", got)
	}
	h.has("sent to builder-1")
	h.lacks("Subject:")

	h.cmd("t")
	h.keys("m")
	h.keys("Status?")
	h.key(tea.KeyCtrlS)
	if got := h.last("send"); got != `send to=builder-1 subject=Status? kind= task=T-1 body=""` {
		t.Fatalf("task compose: %s", got)
	}
}

// F2 (D35, rule 25): cancel, empty To, errors keep the form, tab wraps.
func TestComposeCancelAndErrors(t *testing.T) {
	h := newH(t, 100, 30)
	h.cmd("m")
	h.keys("m")
	h.keys("someone")
	h.key(tea.KeyEsc)
	h.none("send")
	h.lacks("Subject:")

	h.keys("m") // blank form on the mail view: focus starts on To
	h.key(tea.KeyTab)
	h.keys("No recipient")
	h.key(tea.KeyCtrlS)
	h.none("send")
	h.has("to: needs a recipient", "No recipient")

	h.key(tea.KeyShiftTab) // back to To
	h.keys("reviewer")
	h.f.actErr = errUnknown
	h.key(tea.KeyCtrlS)
	h.has("no such mailbox", "No recipient", "reviewer") // still open, contents kept
	h.f.actErr = nil
	h.key(tea.KeyCtrlS)
	if got := h.last("send"); !strings.HasPrefix(got, "send to=reviewer subject=No recipient") || h.f.count("send") != 2 {
		t.Fatalf("resend: %q", h.f.calls)
	}
	h.lacks("Subject:")

	h.keys("m")
	for i := 0; i < 5; i++ { // To, Subject, Kind, Task, Body, then back to To
		h.key(tea.KeyTab)
	}
	h.keys("x")
	h.key(tea.KeyShiftTab) // to Body
	h.keys("y")
	h.key(tea.KeyCtrlS)
	if got := h.last("send"); got != `send to=x subject= kind= task= body="y"` {
		t.Fatalf("tab wrap: %s", got)
	}
}

var errUnknown = errorString("no such mailbox \"reviewr\"")

type errorString string

func (e errorString) Error() string { return string(e) }

// F3 (D36): reply only from the human's mailbox.
func TestReply(t *testing.T) {
	h := newH(t, 100, 30)
	h.cmd("m") // newest first: m2 (human), then m1 (reviewer)
	h.keys("R")
	h.has("To: reviewer", "Re: Question about T-1")
	h.keys("thanks")
	h.key(tea.KeyCtrlS)
	if got := h.last("reply"); got != `reply human m2 kind= body="thanks"` {
		t.Fatalf("reply: %s", got)
	}
	h.keys("j")
	h.keys("R")
	h.has("reply only from your own mailbox (human)")
	h.lacks("Re: Review T-2")
	if h.f.count("reply") != 1 {
		t.Fatalf("calls: %q", h.f.calls)
	}

	h.cmd("i")
	h.key(tea.KeyEnter) // open m2
	h.keys("R")
	h.keys("ok")
	h.key(tea.KeyCtrlS)
	if got := h.last("reply"); got != `reply human m2 kind= body="ok"` || h.f.count("reply") != 2 {
		t.Fatalf("reply from message view: %q", h.f.calls)
	}
	// rule 24, kept: the message was deleted since it was opened.
	h.f.snap.Mail = h.f.snap.Mail[:1]
	h.send(tickMsg{})
	h.keys("R")
	h.has("message human/m2 is gone")
	if h.f.count("reply") != 2 {
		t.Fatalf("calls: %q", h.f.calls)
	}
}

// F4 (D37): assign.
func TestAssign(t *testing.T) {
	h := newH(t, 100, 30)
	h.cmd("t")
	h.keys("a")
	h.has("assign T-1 to>")
	h.keys("builder-2 reviewer")
	h.key(tea.KeyEnter)
	if got := h.last("assign"); got != "assign T-1 builder-2 reviewer" {
		t.Fatalf("assign: %s", got)
	}
	h.has("assigned T-1 to builder-2")
	h.keys("a")
	h.keys("x")
	h.key(tea.KeyEsc)
	h.keys("a")
	h.key(tea.KeyEnter)
	h.keys("a")
	h.keys("a b c")
	h.key(tea.KeyEnter)
	h.has("usage: <owner> [reviewer]")
	if n := h.f.count("assign"); n != 1 {
		t.Fatalf("esc, empty and bad input must not assign: %q", h.f.calls)
	}
	h.f.actErr = errorString(`"bob" is not an agent in this project`)
	h.keys("a")
	h.keys("bob")
	h.key(tea.KeyEnter)
	h.has(`"bob" is not an agent`)
}

// F5 (D37): block with a reason (even empty). b on a blocked task opens the dialog (D244).
func TestBlock(t *testing.T) {
	h := newH(t, 100, 30)
	h.cmd("t")
	h.keys("b")
	h.has("block T-1 because>")
	h.keys("waiting on API")
	h.key(tea.KeyEnter)
	if got := h.last("block"); got != `block T-1 "waiting on API"` {
		t.Fatalf("block: %s", got)
	}
	h.keys("b")
	h.key(tea.KeyEnter)
	if got := h.last("block"); got != `block T-1 ""` {
		t.Fatalf("empty reason: %s", got)
	}
	h.keys("b")
	h.key(tea.KeyEsc)
	if h.f.count("block") != 2 {
		t.Fatalf("esc must not block: %q", h.f.calls)
	}
	h.f.snap.Tasks[1].State = task.Blocked
	h.send(tickMsg{}) // the real system reloads after a change (rule 28)
	h.keys("j")
	h.keys("b")
	h.none("from-blocked")
	h.key(tea.KeyEnter)
	if h.last("from-blocked") != "from-blocked unblock T-2 events=0" || h.a.mode != normal {
		t.Fatalf("unblock: %q mode %v", h.f.calls, h.a.mode)
	}
}

// F6 (D37): the branch diff.
func TestDiff(t *testing.T) {
	h := newH(t, 100, 30)
	h.f.texts["diff T-1"] = "diff --git a/feature.go b/feature.go\n+package feature\n"
	h.cmd("t")
	h.keys("D")
	h.has("Diff(T-1)", "<diff>", "+package feature")
	h.last("diff T-1")
}

// F7 (D38): tab completion of commands and mailboxes.
func TestCompletion(t *testing.T) {
	h := newH(t, 100, 30)
	try := func(typed, want string) {
		t.Helper()
		h.keys(":" + typed)
		h.key(tea.KeyTab)
		if got := string(h.a.input); got != want {
			t.Fatalf("%q + tab = %q, want %q", typed, got, want)
		}
		h.key(tea.KeyEsc)
	}
	try("ma", "mail")
	try("mail rev", "mail reviewer")
	try("m rev", "m reviewer") // rule 24, kept: the alias completes too
	try("zz", "zz")
	h.keys(":mail b")
	h.key(tea.KeyTab)
	if got := string(h.a.input); got != "mail builder-" {
		t.Fatalf("common prefix: %q", got)
	}
	h.has("builder-1", "builder-2")
	h.key(tea.KeyEsc)
	h.keys("/")
	h.key(tea.KeyTab)
	if len(h.a.input) != 0 {
		t.Fatalf("tab in filter mode: %q", string(h.a.input))
	}
}

func lines(n int, at map[int]string) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		if s, ok := at[i]; ok {
			b.WriteString(s + "\n")
		} else {
			b.WriteString("line " + strings.Repeat("·", i%7) + "\n")
		}
	}
	return b.String()
}

// F8 (D39): search in text views.
func TestSearch(t *testing.T) {
	h := newH(t, 100, 20)
	h.f.texts["describe agent builder-1"] = lines(40, map[int]string{9: "the Needle here", 25: "\x1b[31mNEEDLE\x1b[0m again"})
	h.keys("d")
	h.keys("/needle")
	h.key(tea.KeyEnter)
	if v := h.text(); v.offset != 9 {
		t.Fatalf("first match at the top: offset %d", v.offset)
	}
	h.keys("n")
	if h.text().offset != 25 {
		t.Fatalf("next (ANSI and case ignored): %d", h.text().offset)
	}
	h.keys("n")
	if h.text().offset != 9 {
		t.Fatalf("n wraps: %d", h.text().offset)
	}
	h.keys("N")
	if h.text().offset != 25 {
		t.Fatalf("N wraps back: %d", h.text().offset)
	}
	h.keys("/zzz")
	h.key(tea.KeyEnter)
	h.has(`no match for "zzz"`)
	if h.text().offset != 25 {
		t.Fatalf("no match must not move: %d", h.text().offset)
	}

	h.key(tea.KeyEsc)
	h.f.screens["builder-1"] = lines(40, map[int]string{3: "needle in pane"})
	h.key(tea.KeyEnter) // pane, following
	h.keys("/needle")
	h.key(tea.KeyEnter)
	h.has("[paused]")
	n := h.f.count("capture")
	h.send(tickMsg{})
	if h.f.count("capture") != n {
		t.Fatal("a search pauses the pane")
	}
	if h.text().offset != 3 {
		t.Fatalf("pane offset %d", h.text().offset)
	}
}

// F9 (D39): wrap long lines.
func TestWrap(t *testing.T) {
	h := newH(t, 80, 20)
	h.f.texts["open human m2"] = strings.Repeat("#", 150) + "\nend"
	h.cmd("i")
	h.key(tea.KeyEnter)
	count := func() int { return strings.Count(h.view(), "#") } // a rune no hint or title uses (rule 32)
	if count() >= 150 {
		t.Fatal("clipped by default")
	}
	h.keys("w")
	if count() != 150 {
		t.Fatalf("wrapped view shows %d of 150 #", count())
	}
	for _, l := range strings.Split(h.view(), "\n") {
		if ansi.StringWidth(l) > 80 {
			t.Fatalf("over-wide line: %q", l)
		}
	}
	h.keys("G")
	h.has("end")
	h.keys("w")
	if count() >= 150 {
		t.Fatal("w toggles back to clipping")
	}
}

// F11: help lists the new keys.
func TestHelpNewKeys(t *testing.T) {
	h := newH(t, 100, 40)
	h.cmd("t")
	h.keys("?")
	h.has("<a>", "Assign", "<b>", "Block/Unblock", "<D>", "Diff", "<m>", "Mail")
	h.key(tea.KeyEsc)
	h.keys("d?")
	h.has("</>", "Search", "<n>", "Next match", "<w>", "Wrap")
	h.cmd("m")
	h.keys("?")
	h.has("<R>", "Reply")
}
