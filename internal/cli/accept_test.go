package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"agent-watch/internal/task"
)

// board puts one task per state on the board, T-1 first, each moved there by the human's mail.
func (e *env) board(states ...[]string) {
	e.t.Helper()
	for i, kinds := range states {
		id := "T-" + string(rune('1'+i))
		e.run("", "task", "new", "-s", "Feature "+id)
		e.run("", "task", "assign", id, "builder-1", "--reviewer", "reviewer")
		for _, k := range kinds {
			e.run("", "mail", "send", "human", "-s", k, "--kind", k, "--task", id, "-m", "x")
		}
	}
}

// delivered counts the messages in every inbox, read or not; what was sent is kept apart.
func (e *env) delivered() (n int) {
	for _, d := range []string{"new", "cur"} {
		fs, _ := filepath.Glob(filepath.Join(e.root, ".aw", "mail", "*", d, "*"))
		n += len(fs)
	}
	return n
}

// D255: aw task accept accepts a task that passed QA, for the human and for who has accept, and
// nobody is mailed.
func TestTaskAccept(t *testing.T) {
	t.Parallel()
	for _, as := range []string{"", "product-owner"} {
		e := initialised(t)
		e.board(passed)
		mails := e.delivered()
		if out := e.run(as, "task", "accept", "T-1"); out != "T-1 is accepted\n" {
			t.Errorf("%q: says %q", as, out)
		}
		if s := taskState(t, e, "T-1"); s != "accepted" {
			t.Errorf("%q: state %s", as, s)
		}
		if n := e.delivered(); n != mails || e.got("accepted") != "" {
			t.Errorf("%q: %d messages delivered, were %d", as, n, mails)
		}
	}
}

// D255: the history says what the mail form with the same words leaves, and -m is in it.
func TestTaskAcceptHistory(t *testing.T) {
	t.Parallel()
	last := func(args ...string) task.Event {
		e := initialised(t)
		e.board(passed)
		n := len(e.onFile("T-1").History)
		e.run("product-owner", args...)
		h := e.onFile("T-1").History
		if len(h) != n+1 {
			t.Fatalf("%q: %d events, were %d", args, len(h), n)
		}
		return h[n]
	}
	for _, tc := range []struct {
		subject string
		why     []string
	}{
		{"T-1 accepted", nil},
		{"T-1 accepted: does what the spec says", []string{"-m", "does what the spec says\nand more\n"}},
	} {
		mailed := last("mail", "send", "-s", tc.subject, "--kind", "accepted", "--task", "T-1", "-m", "x")
		got := last(append([]string{"task", "accept", "T-1"}, tc.why...)...)
		mailed.At = got.At
		if got != mailed || !strings.HasSuffix(got.Note, tc.subject) {
			t.Errorf("history %+v, by mail %+v", got, mailed)
		}
	}
}

// D255: each task is handled on its own: what can't be accepted is named with its state and the
// reason, and fails the command, while the others go through.
func TestTaskAcceptSeveral(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.board(passed, passed)
	if out := e.run("", "task", "accept", "T-1", "T-2", "-m", "both fine"); out != "T-1 is accepted\nT-2 is accepted\n" {
		t.Errorf("says %q", out)
	}

	e = initialised(t)
	e.board(inQA, passed, passed)
	out, err := e.runIn("", "", "task", "accept", "T-1", "T-9", "T-2", "nonsense", "T-3")
	if err == nil {
		t.Fatal("no error")
	}
	lines := strings.Split(err.Error(), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "T-1 isn't accepted: ") || !strings.Contains(lines[0], "in-qa (only from qa-passed)") ||
		!strings.HasPrefix(lines[1], "T-9 isn't accepted: ") || !strings.Contains(lines[1], "not found") ||
		!strings.HasPrefix(lines[2], "nonsense isn't accepted: ") || strings.Contains(err.Error(), "not sent") {
		t.Errorf("error:\n%v", err)
	}
	if out != "T-2 is accepted\nT-3 is accepted\n" {
		t.Errorf("says %q", out)
	}
	for id, want := range map[string]string{"T-1": "in-qa", "T-2": "accepted", "T-3": "accepted"} {
		if s := taskState(t, e, id); s != want {
			t.Errorf("%s is %s", id, s)
		}
	}
	e.fails("", "accepted (finished)", "task", "accept", "T-2")
	e.fails("", "at least 1 arg", "task", "accept")
}

// D255: who may not send accepted may not accept.
func TestTaskAcceptRefused(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.board(passed)
	for _, as := range []string{"builder-1", "orchestrator", "qa"} {
		e.fails(as, "accept capability", "task", "accept", "T-1")
	}
	if s := taskState(t, e, "T-1"); s != "qa-passed" {
		t.Errorf("state %s", s)
	}
}
