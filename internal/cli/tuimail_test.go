package cli

import (
	"strings"
	"testing"

	"agent-watch/internal/mail"
	"agent-watch/internal/ui"
)

func row(t *testing.T, s ui.Snapshot, box, id string) ui.MailRow {
	t.Helper()
	for _, m := range s.Mail {
		if m.Box == box && m.ID == id {
			return m
		}
	}
	t.Fatalf("no %s/%s in snapshot", box, id)
	return ui.MailRow{}
}

// C9 (D41, D42): flags, delete and threads through the real store.
func TestTUIBackendMailActions(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	b := e.backend("")
	e.run("", "mail", "send", "orchestrator", "-s", "Plan", "-m", "start")
	plan := onlyMsg(t, inbox(t, e, "orchestrator"))
	e.run("orchestrator", "mail", "reply", plan.ID, "-m", "on it")
	re := onlyMsg(t, inbox(t, e, mail.Human))
	e.run("reviewer", "mail", "send", "architect", "-s", "Other", "-m", "x")

	s := load(t, b)
	if r := row(t, s, "human", re.ID); r.Root != plan.ID {
		t.Fatalf("reply root: %q want %q", r.Root, plan.ID)
	}
	if r := row(t, s, "orchestrator", plan.ID); r.Root != plan.ID {
		t.Fatalf("root of a first message is itself: %q", r.Root)
	}

	if err := b.SetSeen("orchestrator", plan.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := b.SetFlagged("orchestrator", plan.ID, true); err != nil {
		t.Fatal(err)
	}
	if r := row(t, load(t, b), "orchestrator", plan.ID); !r.Seen || !r.Flagged {
		t.Fatalf("flags: %+v", r)
	}
	if err := b.SetSeen("orchestrator", plan.ID, false); err != nil {
		t.Fatal(err)
	}
	if r := row(t, load(t, b), "orchestrator", plan.ID); r.Seen || !r.Flagged {
		t.Fatalf("unread again, still flagged: %+v", r)
	}

	// The human's view of the thread holds what they sent and received; the whole thread too.
	mine, err := b.Thread("human", re.ID)
	if err != nil {
		t.Fatal(err)
	}
	all, err := b.Thread("", plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"human's view": mine, "all": all} {
		if !strings.Contains(text, "start") || !strings.Contains(text, "on it") || strings.Contains(text, "Other") {
			t.Errorf("%s:\n%s", name, text)
		}
		if strings.Index(text, "start") > strings.Index(text, "on it") {
			t.Errorf("%s: not in time order:\n%s", name, text)
		}
		if strings.Count(text, "on it") != 1 {
			t.Errorf("%s: duplicated:\n%s", name, text)
		}
	}
	if _, err := b.Thread("reviewer", plan.ID); err == nil {
		t.Fatal("reviewer's mailbox has no part of that thread")
	}
	// Mutant M12: "all" must reach mailboxes the human isn't part of.
	other := onlyMsg(t, inbox(t, e, "architect"))
	if text, err := b.Thread("", other.ID); err != nil || !strings.Contains(text, "Other") {
		t.Fatalf("a thread between two agents: %q %v", text, err)
	}

	if err := b.Delete("orchestrator", plan.ID); err != nil {
		t.Fatal(err)
	}
	for _, m := range load(t, b).Mail {
		if m.Box == "orchestrator" && m.ID == plan.ID {
			t.Fatal("deleted message still listed")
		}
	}
}
