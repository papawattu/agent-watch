package cli

import (
	"strings"
	"testing"

	"agent-watch/internal/mail"
	"agent-watch/internal/ui"
)

// C7 (D35, D36): send and reply as the human, with the real store.
func TestTUIBackendMail(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	b := e.backend("")
	if err := b.Send(ui.Outgoing{To: []string{"builder-1"}, Subject: "Hello", Kind: "question", Task: "", Body: "hi\nthere"}); err != nil {
		t.Fatal(err)
	}
	got := onlyMsg(t, inbox(t, e, "builder-1"))
	if got.From != mail.Human || got.Subject != "Hello" || got.Kind != "question" || got.Body != "hi\nthere\n" && got.Body != "hi\nthere" {
		t.Fatalf("delivered: %+v", got)
	}
	if err := b.Send(ui.Outgoing{To: []string{"reviewr"}, Subject: "x"}); err == nil || !strings.Contains(err.Error(), "reviewr") {
		t.Fatalf("unknown recipient: %v", err)
	}

	e.run("reviewer", "mail", "send", "human", "-s", "Question", "-m", "?")
	q := onlyMsg(t, inbox(t, e, mail.Human))
	if err := b.Reply(mail.Human, q.ID, "", "answer"); err != nil {
		t.Fatal(err)
	}
	r := onlyMsg(t, inbox(t, e, "reviewer"))
	if r.From != mail.Human || r.InReplyTo != q.ID || r.Subject != "Re: Question" {
		t.Fatalf("reply: %+v", r)
	}
	// D36: replying in an agent's mailbox would send as that agent.
	if err := b.Reply("reviewer", r.ID, "", "spoof"); err == nil || !strings.Contains(err.Error(), "human") {
		t.Fatalf("want refusal naming human, got %v", err)
	}
	if n := len(inbox(t, e, mail.Human)); n != 1 {
		t.Fatalf("nothing may be sent (rule 25): human has %d", n)
	}
}

func inbox(t *testing.T, e *env, box string) []*mail.Message {
	t.Helper()
	es, err := e.project().Store.List(box, false)
	if err != nil {
		t.Fatal(err)
	}
	var out []*mail.Message
	for _, en := range es {
		out = append(out, en.Message)
	}
	return out
}

// C8 (D37): assign, block and unblock through the same code as the CLI.
func TestTUIBackendTasks(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	b := e.backend("")
	e.run("", "task", "new", "-s", "Login")
	if err := b.Assign("T-1", "builder-1", "reviewer"); err != nil {
		t.Fatal(err)
	}
	tk, _ := e.project().Tasks.Get("T-1")
	if tk.Owner != "builder-1" || tk.Reviewer != "reviewer" || tk.State != "assigned" {
		t.Fatalf("task: %+v", tk)
	}
	if m := onlyMsg(t, inbox(t, e, "builder-1")); m.Kind != "task" || m.Task != "T-1" {
		t.Fatalf("owner must be mailed like aw task assign: %+v", m)
	}
	if err := b.Assign("T-1", "bob", ""); err == nil || !strings.Contains(err.Error(), `"bob"`) {
		t.Fatalf("unknown owner: %v", err)
	}
	if err := b.Block("T-1", "waiting on API"); err != nil {
		t.Fatal(err)
	}
	if tk, _ = e.project().Tasks.Get("T-1"); tk.State != "blocked" || tk.BlockedFrom != "assigned" {
		t.Fatalf("blocked: %+v", tk)
	}
	if _, err := b.FromBlocked(ui.BlockedAction{ID: "T-1", Do: ui.Unblock, Events: len(tk.History)}); err != nil {
		t.Fatal(err)
	}
	if tk, _ = e.project().Tasks.Get("T-1"); tk.State != "assigned" {
		t.Fatalf("unblocked: %s", tk.State)
	}
	if _, err := b.Diff("T-1"); err == nil || !strings.Contains(err.Error(), "T-1 has no branch") {
		t.Fatalf("diff without a branch: %v", err)
	}
}

// C8 (D37): the branch diff, with git.
func TestTUIBackendDiff(t *testing.T) {
	t.Parallel()
	e := gitProject(t)
	e.toReview()
	d, err := e.backend("").Diff("T-1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(d, "feature.go") || !strings.Contains(d, "+package feature") {
		t.Fatalf("diff:\n%s", d)
	}
}

// onlyMsg asserts there is exactly one message (rule 30).
func onlyMsg(t *testing.T, ms []*mail.Message) *mail.Message {
	t.Helper()
	if len(ms) != 1 {
		t.Fatalf("want 1 message, got %d", len(ms))
	}
	return ms[0]
}
