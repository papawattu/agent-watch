package cli

import (
	"strings"
	"testing"
	"time"

	"agent-watch/internal/mail"
	"agent-watch/internal/task"
	"agent-watch/internal/ui"
)

// blockedTask is T-1 of builder-1, blocked by it with a mail while in-progress, and how many events it has.
func blockedTask(t *testing.T) (*env, *tuiBackend, int) {
	t.Helper()
	e := initialised(t)
	b := e.backend("")
	e.run("", "task", "new", "-s", "Login")
	e.run("", "task", "assign", "T-1", "builder-1", "--reviewer", "reviewer")
	if _, err := e.project().Tasks.Start("builder-1", "T-1", nil); err != nil {
		t.Fatal(err)
	}
	e.run("builder-1", "mail", "send", "-s", "No key", "--kind", "blocked", "--task", "T-1", "-m", "I need the API key.\nWho has it?")
	return e, b, len(getTask(t, e, "T-1").History)
}

func getTask(t *testing.T, e *env, id string) *task.Task {
	t.Helper()
	k, err := e.project().Tasks.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// T-38 (D244): the state after each thing the human can do with a blocked task, and who is told.
func TestTUIFromBlocked(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		x           ui.BlockedAction
		says, state string
		notes       []string // the events it adds
		mailed      string   // who gets one mail more
		check       func(*task.Task) bool
	}{
		{ui.BlockedAction{Do: ui.Unblock}, "T-1 is in-progress", task.InProgress, []string{"unblock"}, "", nil},
		{ui.BlockedAction{Do: ui.Answer, Text: "Use key 7."}, "T-1 is in-progress; T-1 amended, and builder-1 told", task.InProgress,
			[]string{"amend: Use key 7.", "unblock"}, "builder-1", func(k *task.Task) bool { return strings.Contains(k.Body, "Use key 7.") }},
		{ui.BlockedAction{Do: ui.Reassign, Owner: "builder-2"}, "assigned T-1 to builder-2 (blocked), and mailed them", task.Blocked,
			[]string{"owner builder-2"}, "builder-2", func(k *task.Task) bool {
				return k.Owner == "builder-2" && k.Reviewer == "reviewer" && k.BlockedFrom == task.InProgress
			}},
		{ui.BlockedAction{Do: ui.WaitFor, Text: "the key"}, "T-1 waits for the key", task.Blocked, []string{"waiting: the key"}, "",
			func(k *task.Task) bool { return k.Waiting() == "the key" }},
		{ui.BlockedAction{Do: ui.CloseTask, Text: "not needed"}, "T-1 is closed", task.Closed, []string{"close not needed"}, "", nil},
	} {
		t.Run(c.x.Do, func(t *testing.T) {
			t.Parallel()
			e, b, events := blockedTask(t)
			before := map[string]int{}
			for _, box := range []string{"builder-1", "builder-2", "reviewer", mail.Human} {
				before[box] = len(inbox(t, e, box))
			}
			c.x.ID, c.x.Events = "T-1", events
			said, err := b.FromBlocked(c.x)
			if err != nil || said != c.says {
				t.Fatalf("%q, %v, want %q", said, err, c.says)
			}
			k := getTask(t, e, "T-1")
			if k.State != c.state || c.check != nil && !c.check(k) {
				t.Fatalf("task: %+v", k)
			}
			var notes []string
			for _, ev := range k.History[events:] {
				if ev.By != mail.Human {
					t.Errorf("by %s, not the human: %+v", ev.By, ev)
				}
				notes = append(notes, ev.Note)
			}
			if strings.Join(notes, "|") != strings.Join(c.notes, "|") {
				t.Fatalf("events %q, want %q", notes, c.notes)
			}
			for box, n := range before {
				want := n
				if box == c.mailed {
					want++
				}
				if got := len(inbox(t, e, box)); got != want {
					t.Errorf("%s has %d mails, want %d", box, got, want)
				}
			}
		})
	}
}

// T-38 (D244): a task that changed since the dialog read it is left alone, whatever was chosen.
func TestTUIFromBlockedChanged(t *testing.T) {
	t.Parallel()
	all := []ui.BlockedAction{{Do: ui.Unblock}, {Do: ui.Answer, Text: "x"}, {Do: ui.Reassign, Owner: "builder-2"}, {Do: ui.WaitFor, Text: "x"}, {Do: ui.CloseTask, Text: "x"}}
	for _, c := range []struct {
		name, want string
		change     func(e *env)
	}{
		{"unblocked", "T-1: the task is not blocked (it is in-progress)", func(e *env) { e.run("", "task", "unblock", "T-1") }},
		{"blocked again", "T-1: it changed meanwhile", func(e *env) {
			e.run("", "task", "unblock", "T-1")
			e.run("", "task", "block", "T-1", "-m", "something else")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e, b, events := blockedTask(t)
			c.change(e)
			was, mails := getTask(t, e, "T-1"), e.mailFiles()
			for _, x := range all {
				x.ID, x.Events = "T-1", events
				if said, err := b.FromBlocked(x); err == nil || !strings.Contains(err.Error(), c.want) {
					t.Errorf("%s: %q, %v, want %q", x.Do, said, err, c.want)
				}
			}
			if k := getTask(t, e, "T-1"); len(k.History) != len(was.History) || k.Body != was.Body || k.State != was.State {
				t.Fatalf("changed: %+v", k)
			}
			if n := e.mailFiles(); n != mails {
				t.Fatalf("%d mails, had %d", n, mails)
			}
		})
	}
}

// T-38 (D244): an answer that fails leaves the task blocked, also when only the mail to the owner fails.
func TestTUIAnswerFails(t *testing.T) {
	t.Parallel()
	e, b, events := blockedTask(t)
	if _, err := b.FromBlocked(ui.BlockedAction{ID: "T-1", Do: ui.Answer, Events: events, Text: " "}); err == nil || !strings.Contains(err.Error(), "nothing to amend with") {
		t.Fatalf("empty: %v", err)
	}
	if k := getTask(t, e, "T-1"); k.State != task.Blocked || len(k.History) != events {
		t.Fatalf("after an empty answer: %+v", k)
	}
	b.p.Store.Guard = func(*mail.Message, func() error) error { return errTest }
	if _, err := b.FromBlocked(ui.BlockedAction{ID: "T-1", Do: ui.Answer, Events: events, Text: "x"}); err == nil || !strings.Contains(err.Error(), "amended, but mailing builder-1 failed") {
		t.Fatalf("mail: %v", err)
	}
	if k := getTask(t, e, "T-1"); k.State != task.Blocked {
		t.Fatalf("after a failed mail: %+v", k)
	}
}

type testError string

func (e testError) Error() string { return string(e) }

const errTest = testError("disk full")

// T-38 (D188, D244): a task that waited for its bugs goes to in-qa once they are resolved, and the dialog
// gets the same answer from the snapshot.
func TestTUIFromBlockedBugs(t *testing.T) {
	t.Parallel()
	for _, resolved := range []bool{false, true} {
		e := initialised(t)
		b := e.backend("")
		board := e.project().Tasks
		e.run("", "task", "new", "-s", "Login")
		e.run("", "task", "assign", "T-1", "builder-1", "--reviewer", "reviewer")
		for _, kind := range []string{"review-request", "approved", "merged", "qa-failed"} {
			if err := board.OnMail(task.Human, "T-1", kind, "", func() error { return nil }); err != nil {
				t.Fatal(err)
			}
		}
		e.run("", "task", "report", "-s", "Broken", "--for", "T-1", "-m", "It breaks.")
		e.run("", "task", "block", "T-1", "-m", "waits for its bug")
		want := task.QAFailed
		if resolved {
			e.run("", "task", "close", "T-2")
			want = task.InQA
		}
		s := load(t, b)
		k := s.Tasks[0]
		to := k.UnblocksTo(func(id string) (string, bool) { return s.Tasks[1].State, id == "T-2" })
		if to != want {
			t.Errorf("resolved %v: the dialog says %s, want %s", resolved, to, want)
		}
		if _, err := b.FromBlocked(ui.BlockedAction{ID: "T-1", Do: ui.Unblock, Events: len(k.History)}); err != nil {
			t.Fatal(err)
		}
		if got := getTask(t, e, "T-1").State; got != want {
			t.Errorf("resolved %v: %s, want %s", resolved, got, want)
		}
	}
}

// T-38 (D244): the whole reason is in the mail that blocked the task; the history has its subject.
func TestTUIBlockReason(t *testing.T) {
	t.Parallel()
	e, b, _ := blockedTask(t)
	reason := func(id, want string) {
		t.Helper()
		if got, err := b.BlockReason(id); err != nil || strings.TrimSpace(got) != want {
			t.Fatalf("%s: %q, %v, want %q", id, got, err, want)
		}
	}
	reason("T-1", "No key\nI need the API key.\nWho has it?")
	for _, en := range e.boxEntries(t, "orchestrator") {
		if en.Seen {
			t.Fatal("looking marked the orchestrator's mail as read")
		}
	}
	// Blocked again within the minute, by hand: that mail isn't the reason.
	e.run("", "task", "unblock", "T-1")
	e.run("", "task", "block", "T-1", "-m", "Something else")
	reason("T-1", "")
	// aw's own subject for a remote agent's task says only the title.
	e.run("", "task", "unblock", "T-1")
	e.later(time.Hour)
	e.run("builder-1", "mail", "send", "-s", "T-1 blocked: Login", "--kind", "blocked", "--task", "T-1", "-m", "Loop 3 failed.")
	reason("T-1", "Loop 3 failed.")
	// Blocked again with no mail, in the words of an older one, which isn't its reason.
	e.run("", "task", "unblock", "T-1")
	e.later(time.Hour)
	if _, err := e.project().Tasks.Block("builder-1", "T-1", "No key"); err != nil {
		t.Fatal(err)
	}
	reason("T-1", "")
	e.run("", "task", "new", "-s", "Never blocked")
	reason("T-2", "")
	if _, err := b.BlockReason("T-9"); err == nil {
		t.Fatal("no such task")
	}
}

func (e *env) boxEntries(t *testing.T, box string) []mail.Entry {
	t.Helper()
	es, err := e.project().Store.List(box, false)
	if err != nil || len(es) == 0 {
		t.Fatalf("%s: %d mails, %v", box, len(es), err)
	}
	return es
}

// T-38 (D244): what aw does next is known only from a list of Loops that worked, and only for blocked tasks.
func TestTUIAfterUnblock(t *testing.T) {
	t.Parallel()
	e := remoteEnv(t)
	key := "kubectl --context kc get loops.coxswain.wattu.com -n samples -o json"
	e.cluster[key] = []byte(`{"items":[{"metadata":{"name":"cox-builder-1-t-1-1","namespace":"samples",
		"labels":{"agent-watch/task":"T-1","agent-watch/agent":"cox-builder-1"}},"status":{"phase":"Paused","pausedFrom":"Implementing"}}]}`)
	for range 2 {
		e.run("", "task", "new", "-s", "Remote")
	}
	for _, id := range []string{"T-1", "T-2"} {
		if _, err := e.project().Tasks.Assign(mail.Human, id, "cox-builder-1", ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.project().Tasks.Start("cox-builder-1", "T-1", nil); err != nil {
		t.Fatal(err)
	}
	e.run("", "task", "block", "T-1", "-m", "crash-looping")
	b := e.backend("")
	if s := loadNow(t, b); s.LoopsLoading && len(s.AfterUnblock) != 0 {
		t.Fatalf("before the first list: %q", s.AfterUnblock)
	}
	if s := load(t, b); len(s.AfterUnblock) != 1 || s.AfterUnblock["T-1"] != "aw resumes its Loop" {
		t.Fatalf("%q", s.AfterUnblock)
	}
	delete(e.cluster, key)
	e.later(time.Hour)
	if s := load(t, b); s.LoopsErr == "" || len(s.AfterUnblock) != 0 {
		t.Fatalf("a list that failed: %q, %q", s.LoopsErr, s.AfterUnblock)
	}
}
