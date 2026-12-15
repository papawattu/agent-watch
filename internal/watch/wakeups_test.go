package watch

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"agent-watch/internal/mail"
	"agent-watch/internal/task"
)

// Cycle 104 (D204): fewer wake-ups.

const wakeTeam = "[team]\nbuilder = 1\norchestrator = 1\nreviewer = 1\n"

// send delivers m and moves the clock on, as fx.mail does.
func (fx *fixture) send(m mail.Message) *mail.Message {
	fx.t.Helper()
	if m.Body == "" {
		m.Body = "b\n"
	}
	out, err := fx.store.Send(&m)
	if err != nil {
		fx.t.Fatal(err)
	}
	fx.clk.Add(time.Millisecond)
	return out
}

func (fx *fixture) wakeKinds(agent string) []string {
	var out []string
	for _, w := range fx.wakes() {
		if w.Agent == agent {
			out = append(out, w.Kind+":"+w.Detail)
		}
	}
	return out
}

func unread(fx *fixture, box string) int {
	fx.t.Helper()
	es, err := fx.store.List(box, true)
	if err != nil {
		fx.t.Fatal(err)
	}
	return len(es)
}

// AC 7 (Q4): status, done and cc-only mail send no 📬. They stay unread, and the next 📬 counts
// them with the rest. Each one not woken for is logged where aw usage counts it.
func TestNudgeSkip(t *testing.T) {
	fx := setup(t, wakeTeam)
	fx.w.WakeLog = filepath.Join(fx.m.Home, "state", "typed.jsonl")
	fx.w.NudgeSkip = []string{"status", "done"}
	fx.spawn("builder", "orchestrator", "reviewer")
	fx.ready("builder", "orchestrator", "reviewer")
	fx.send(mail.Message{From: "orchestrator", To: []string{"builder"}, Kind: "status", Subject: "fyi"})
	fx.send(mail.Message{From: "orchestrator", To: []string{"builder"}, Kind: "done", Subject: "all done"})
	fx.send(mail.Message{From: "orchestrator", To: []string{"reviewer"}, Cc: []string{"builder"}, Subject: "for reviewer"})
	r := fx.tick()
	if s := fx.sent("builder"); len(s) != 0 || r.Nudged["builder"] != 0 || r.Skipped["builder"] != 3 {
		t.Fatalf("status, done and cc-only mail must not wake the builder: %q, report nudged %d skipped %d", s, r.Nudged["builder"], r.Skipped["builder"])
	}
	if s := fx.sent("reviewer"); len(s) != 1 || !strings.Contains(s[0], "📬") {
		t.Fatalf("the reviewer, on To, is woken: %q", s)
	}
	if n := unread(fx, "builder"); n != 3 {
		t.Fatalf("skipped mail stays unread: %d", n)
	}
	fx.clk.Add(time.Hour)
	if r := fx.tick(); len(fx.sent("builder")) != 0 || r.Skipped["builder"] != 0 {
		t.Fatalf("still nothing an hour later, and nothing counted twice: %q %v", fx.sent("builder"), r.Skipped)
	}
	if got := strings.Join(fx.wakeKinds("builder"), " "); got != "kickoff: skip:status skip:done skip:cc" {
		t.Fatalf("builder's log: %s", got)
	}
	fx.mail("orchestrator", "builder", "a real question")
	fx.tick()
	s := one(t, "the next 📬", fx.sent("builder"))
	if !strings.Contains(s, "4 new messages") || !strings.Contains(s, "a real question") || !strings.Contains(s, "aw mail inbox") {
		t.Fatalf("the next 📬 counts the skipped mail with the rest: %q", s)
	}
	fx.clk.Add(time.Hour)
	fx.tick()
	if len(fx.sent("builder")) != 1 {
		t.Fatalf("once told, not told again: %q", fx.sent("builder"))
	}
}

// D204: urgent mail (D180) is never skipped, whatever its kind and however it's addressed; nor
// is the human's.
func TestNudgeSkipNeverUrgentOrHuman(t *testing.T) {
	fx := setup(t, wakeTeam)
	fx.w.NudgeSkip = []string{"status", "merged", "task"} // config refuses these; the watcher holds the line too
	fx.spawn("builder", "orchestrator", "reviewer")
	fx.ready("builder", "orchestrator", "reviewer")
	fx.send(mail.Message{From: "reviewer", To: []string{"orchestrator"}, Cc: []string{"builder"}, Kind: "merged", Task: "T-1", Subject: "merged T-1"})
	if r := fx.tick(); len(fx.sent("builder")) != 1 || r.Skipped["builder"] != 0 {
		t.Fatalf("a cc'd merged is urgent and wakes: %q", fx.sent("builder"))
	}
	fx.status("builder", "idle")
	fx.send(mail.Message{From: "orchestrator", To: []string{"builder"}, Kind: "status", Priority: "urgent", Subject: "now"})
	fx.tick()
	if len(fx.sent("builder")) != 2 {
		t.Fatalf("an urgent status wakes: %q", fx.sent("builder"))
	}
	fx.status("builder", "idle")
	fx.send(mail.Message{From: mail.Human, To: []string{"builder"}, Kind: "status", Subject: "from the human"})
	fx.tick()
	if len(fx.sent("builder")) != 3 {
		t.Fatalf("the human's mail wakes: %q", fx.sent("builder"))
	}
	fx.status("builder", "idle")
	fx.send(mail.Message{From: "orchestrator", To: []string{"builder"}, Kind: "task", Task: "T-4", Subject: "T-4: build it"})
	fx.tick()
	if len(fx.sent("builder")) != 4 {
		t.Fatalf("an assignment always wakes: %q", fx.sent("builder"))
	}
}

// D204: a work nudge also counts the mail that didn't wake the agent, and that mail isn't
// mentioned again.
func TestWorkNudgeCountsSkippedMail(t *testing.T) {
	fx := setup(t, wakeTeam)
	fx.w.NudgeSkip = []string{"status"}
	fx.spawn("builder", "orchestrator")
	fx.ready("builder", "orchestrator")
	fx.setTasks(fx.task("T-1", task.Assigned, "builder", time.Hour))
	fx.send(mail.Message{From: "orchestrator", To: []string{"builder"}, Kind: "status", Subject: "fyi"})
	fx.clk.Add(4 * time.Minute)
	fx.tick()
	s := one(t, "work nudge", fx.sent("builder"))
	if !strings.Contains(s, "⏰") || !strings.Contains(s, "1 unread mail") || !strings.Contains(s, "aw mail inbox") {
		t.Fatalf("the work nudge counts the skipped mail: %q", s)
	}
	fx.mail("orchestrator", "builder", "new")
	fx.tick()
	if s := fx.sent("builder"); len(s) != 2 || !strings.Contains(s[1], "1 new message") {
		t.Fatalf("the next 📬 counts only what's new: %q", s)
	}
}

// D204: the 📬 line names the exact command: aw mail read <id> for one message, and aw task show
// for one that moved a task; the inbox and the IDs for several.
func TestNudgeExactCommand(t *testing.T) {
	fx := setup(t, wakeTeam)
	fx.spawn("builder", "orchestrator", "reviewer")
	fx.ready("builder", "orchestrator", "reviewer")
	m := fx.send(mail.Message{From: "orchestrator", To: []string{"builder"}, Subject: "a question"})
	fx.tick()
	s := one(t, "one message", fx.sent("builder"))
	if !strings.Contains(s, "aw mail read "+m.ID) || strings.Contains(s, "aw mail inbox") || strings.Contains(s, "aw task show") {
		t.Fatalf("one message: %q", s)
	}
	fx.f.Sent["aw-builder"] = nil
	fx.status("builder", "idle")
	m = fx.send(mail.Message{From: "orchestrator", To: []string{"reviewer"}, Kind: "review-request", Task: "T-3", Subject: "review T-3"})
	fx.tick()
	s = one(t, "review-request", fx.sent("reviewer"))
	if !strings.Contains(s, "aw mail read "+m.ID) || !strings.Contains(s, "aw task show T-3") {
		t.Fatalf("a task-moving message names the task: %q", s)
	}
	fx.status("builder", "idle")
	var ids []string
	for i := range 3 {
		ids = append(ids, fx.send(mail.Message{From: "orchestrator", To: []string{"builder"}, Kind: "task", Task: "T-9",
			Subject: strings.Repeat("x", 80) + string(rune('a'+i))}).ID)
	}
	fx.tick()
	s = one(t, "three", fx.sent("builder"))
	if !strings.Contains(s, "aw mail inbox") || strings.Contains(s, "aw mail read") {
		t.Fatalf("several: the inbox: %q", s)
	}
	for _, id := range ids {
		if !strings.Contains(s, id) {
			t.Fatalf("several: each ID listed (%s): %q", id, s)
		}
	}
	if n := utf8.RuneCountInString(s); n > 250 {
		t.Fatalf("the line stays short (%d runes): %q", n, s)
	}
}

// AC 8 (D204): with nudge_delay, mail to an idle agent waits until the newest is nudge_delay old,
// so a burst gives one wake-up; the batch is logged.
func TestNudgeDelay(t *testing.T) {
	fx := setup(t, wakeTeam)
	fx.w.WakeLog = filepath.Join(fx.m.Home, "state", "typed.jsonl")
	fx.w.NudgeDelay = 20 * time.Second
	fx.spawn("builder", "orchestrator")
	fx.ready("builder", "orchestrator")
	for i := range 3 {
		fx.mail("orchestrator", "builder", "burst "+string(rune('1'+i)))
		fx.tick()
		fx.clk.Add(5 * time.Second)
	}
	// The newest is a millisecond short of 20s old.
	fx.clk.Add(15*time.Second - 2*time.Millisecond)
	fx.tick()
	if s := fx.sent("builder"); len(s) != 0 {
		t.Fatalf("held until the newest is nudge_delay old: %q", s)
	}
	fx.clk.Add(time.Millisecond)
	r := fx.tick()
	s := one(t, "the burst", fx.sent("builder"))
	if !strings.Contains(s, "3 new messages") || r.Nudged["builder"] != 3 {
		t.Fatalf("one wake-up for the burst: %q", s)
	}
	if got := strings.Join(fx.wakeKinds("builder"), " "); got != "kickoff: batch:3 mail:-" {
		t.Fatalf("the batch is logged: %s", got)
	}
	// One message alone is delayed too, but it's no batch.
	fx.status("builder", "idle")
	fx.mail("orchestrator", "builder", "alone")
	fx.tick()
	fx.clk.Add(20 * time.Second)
	fx.tick()
	if len(fx.sent("builder")) != 2 {
		t.Fatalf("one message, after the delay: %q", fx.sent("builder"))
	}
	if got := strings.Join(fx.wakeKinds("builder"), " "); got != "kickoff: batch:3 mail:- mail:-" {
		t.Fatalf("no batch for one: %s", got)
	}
}

// D204: a steady trickle can't hold the 📬 for ever: it goes once the oldest is more than
// nudgeBound times nudge_delay old.
func TestNudgeDelayBound(t *testing.T) {
	fx := setup(t, wakeTeam)
	fx.w.NudgeDelay = 20 * time.Second
	fx.spawn("builder", "orchestrator")
	fx.ready("builder", "orchestrator")
	start := fx.clk.Now()
	for i := 0; ; i++ {
		fx.mail("orchestrator", "builder", "trickle")
		fx.tick()
		if len(fx.sent("builder")) > 0 {
			if age := fx.clk.Now().Sub(start); age <= nudgeBound*20*time.Second || age > (nudgeBound*20+15)*time.Second {
				t.Fatalf("sent with the oldest %v old", age)
			}
			if !strings.Contains(fx.sent("builder")[0], "new messages") {
				t.Fatalf("%q", fx.sent("builder"))
			}
			return
		}
		if i > 20 {
			t.Fatal("a trickle every 15s starved the 📬")
		}
		fx.clk.Add(15 * time.Second)
	}
}

// D204: urgent mail skips the delay, and takes what's waiting with it.
func TestNudgeDelayUrgent(t *testing.T) {
	fx := setup(t, wakeTeam)
	fx.w.NudgeDelay = 20 * time.Second
	fx.spawn("builder", "orchestrator", "reviewer")
	fx.ready("builder", "orchestrator", "reviewer")
	fx.mail("orchestrator", "builder", "plain")
	fx.tick()
	if len(fx.sent("builder")) != 0 {
		t.Fatal("plain mail waits")
	}
	fx.send(mail.Message{From: "reviewer", To: []string{"builder"}, Kind: "changes-requested", Task: "T-2", Subject: "fix it"})
	fx.tick()
	if s := one(t, "urgent", fx.sent("builder")); !strings.Contains(s, "2 new messages") {
		t.Fatalf("urgent mail goes at once, with the rest: %q", s)
	}
}
