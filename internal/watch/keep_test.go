package watch

import (
	"agent-watch/internal/agent"
	"strings"
	"testing"
	"time"
	"unicode"

	"agent-watch/internal/mail"
	"agent-watch/internal/task"
)

// Cycle 13: kickoff, work nudges, stuck alerts and stale tasks.

const fullTeam = "[team]\nproduct-owner = 1\norchestrator = 1\narchitect = 1\nbuilder = 1\nreviewer = 1\nqa = 1\ndevops = 1\n"

// ready brings a freshly spawned agent to idle and through its kickoff, then forgets what was
// typed, so a test can count only what comes after.
func (fx *fixture) ready(names ...string) {
	fx.t.Helper()
	for _, n := range names {
		fx.status(n, "idle")
	}
	fx.tick()
	for _, n := range names {
		sent := fx.f.Sent["aw-"+n]
		if len(sent) != 1 || !strings.Contains(sent[0], "👋") {
			fx.t.Fatalf("ready(%s): want one kickoff, got %q", n, sent)
		}
		fx.f.Sent["aw-"+n] = nil
	}
}

func (fx *fixture) sent(name string) []string { return fx.f.Sent["aw-"+name] }

// foldMail sets the watcher's fold_mail (D156) to v.
func (fx *fixture) foldMail(v bool) { fx.w.FoldMail = &v }

func (fx *fixture) inbox(box string) []*mail.Message {
	fx.t.Helper()
	es, err := fx.store.List(box, false)
	if err != nil {
		fx.t.Fatal(err)
	}
	var out []*mail.Message
	for _, e := range es {
		out = append(out, e.Message)
	}
	return out
}

func (fx *fixture) setTasks(ts ...*task.Task) {
	fx.tasks = ts
	fx.w.Tasks = func() ([]*task.Task, error) { return fx.tasks, nil }
}

func (fx *fixture) task(id, state, owner string, age time.Duration) *task.Task {
	return &task.Task{ID: id, Title: "Title of " + id, State: state, Owner: owner, Reviewer: "reviewer",
		Updated: fx.clk.Now().Add(-age)}
}

func one[T any](t *testing.T, what string, xs []T) T {
	t.Helper()
	if len(xs) != 1 {
		t.Fatalf("%s: want exactly one, got %d: %v", what, len(xs), xs)
	}
	return xs[0]
}

// K2: the first-start line goes once, on the first idle pass, and survives a watcher restart.
func TestKickoffOnFirstIdle(t *testing.T) {
	fx := setup(t, oneAgent)
	fx.spawn("architect")
	fx.tick()
	fx.status("architect", "busy")
	fx.tick()
	if n := len(fx.sent("architect")); n != 0 {
		t.Fatalf("no kickoff before idle (status \"\" or busy), got %d lines", n)
	}
	fx.status("architect", "idle")
	r := fx.tick()
	line := one(t, "kickoff", fx.sent("architect"))
	if !strings.Contains(line, "👋") || !strings.Contains(line, "architect") || !strings.Contains(line, "aw task mine") ||
		r.Kicked["architect"] != "start" {
		t.Fatalf("kickoff line %q, report %+v", line, r.Kicked)
	}
	fx.tick()
	fx.w = fx.newWatcher()
	fx.tick()
	if n := len(fx.sent("architect")); n != 1 {
		t.Fatalf("kickoff must be sent once per session, got %d", n)
	}
}

// K3: a later session of the same agent gets the restart line, once.
func TestRestartLine(t *testing.T) {
	fx := setup(t, oneAgent)
	fx.spawn("architect")
	fx.ready("architect")
	fx.crash("architect")
	fx.tick()
	fx.clk.Add(time.Second)
	if r := fx.tick(); !has(r.Restarted, "architect") {
		t.Fatalf("setup: want restart, got %+v", r)
	}
	fx.status("architect", "idle")
	r := fx.tick()
	fx.tick()
	line := one(t, "restart line", fx.sent("architect"))
	if !strings.Contains(line, "🔁") || strings.Contains(line, "👋") || !strings.Contains(line, "notes") || r.Kicked["architect"] != "restart" {
		t.Fatalf("want the restart line, got %q (report %+v)", line, r.Kicked)
	}

	// aw down + aw up (Stop, then Spawn) is a restart too.
	fx.f.Sent["aw-architect"] = nil
	if err := fx.m.Stop("architect"); err != nil {
		t.Fatal(err)
	}
	fx.spawn("architect")
	fx.status("architect", "idle")
	fx.tick()
	if line := one(t, "after down/up", fx.sent("architect")); !strings.Contains(line, "🔁") {
		t.Fatalf("after down/up: %q", line)
	}
}

// K4: the kickoff goes before any mail nudge, and never two lines in one pass.
func TestKickoffBeforeMail(t *testing.T) {
	fx := setup(t, twoAgents)
	fx.spawn("architect")
	fx.mail("orchestrator", "architect", "Design T-1")
	fx.status("architect", "idle")
	r := fx.tick()
	if line := one(t, "first pass", fx.sent("architect")); !strings.Contains(line, "👋") || r.Nudged["architect"] != 0 {
		t.Fatalf("first pass: want only the kickoff, got %q (nudged %v)", line, r.Nudged)
	}
	fx.tick()
	if sent := fx.sent("architect"); len(sent) != 2 || !strings.Contains(sent[1], "Design T-1") {
		t.Fatalf("second pass: want the mail nudge, got %q", sent)
	}
}

// K5: the kickoff uses the nudge mode's gate.
func TestKickoffModes(t *testing.T) {
	fx := setup(t, oneAgent)
	fx.spawn("architect")
	fx.status("architect", "idle")
	fx.w.Nudge = "off"
	fx.tick()
	if n := len(fx.sent("architect")); n != 0 {
		t.Fatalf("nudge=off: %d lines", n)
	}
	fx.w.Nudge = "always"
	fx.status("architect", "waiting")
	fx.tick()
	if n := len(fx.sent("architect")); n != 0 {
		t.Fatalf("always + waiting: %d lines", n)
	}
	fx.status("architect", "busy")
	fx.tick()
	if line := one(t, "always + busy", fx.sent("architect")); !strings.Contains(line, "👋") {
		t.Fatalf("always + busy: want the kickoff, got %q", line)
	}
}

// K6 + D56: kickoff "" sends nothing and doesn't hold back mail; a custom line is one line.
func TestKickoffFromPersona(t *testing.T) {
	fx := setup(t, twoAgents)
	a, _ := fx.m.Config.Agent("architect")
	off := ""
	a.Persona.Kickoff = &off
	o, _ := fx.m.Config.Agent("orchestrator")
	custom := "Hello {{.Agent}}\nrm -rf /\x1b[31m now"
	o.Persona.Kickoff = &custom
	fx.spawn("architect", "orchestrator")
	fx.mail("orchestrator", "architect", "hi")
	fx.status("architect", "idle")
	fx.status("orchestrator", "idle")
	fx.tick()
	if line := one(t, "kickoff off", fx.sent("architect")); !strings.Contains(line, "📬") {
		t.Fatalf("kickoff off: want the mail nudge at once, got %q", line)
	}
	line := one(t, "custom kickoff", fx.sent("orchestrator"))
	for _, r := range line {
		if unicode.IsControl(r) {
			t.Fatalf("control character %q in %q", r, line)
		}
	}
	if !strings.Contains(line, "Hello orchestrator rm -rf /") {
		t.Fatalf("custom kickoff should be one plain line: %q", line)
	}
}

// N1: each state's work nudge goes to whoever's move it is, and to nobody else.
func TestWorkNudgeWhoseMove(t *testing.T) {
	cases := map[string]string{
		task.New: "orchestrator", task.Assigned: "builder", task.InProgress: "builder",
		task.InReview: "reviewer", task.ChangesRequested: "builder", task.Approved: "devops",
		task.InQA: "qa", task.QAPassed: "product-owner", task.QAFailed: "orchestrator", task.Blocked: "orchestrator",
	}
	everyone := []string{"product-owner", "orchestrator", "architect", "builder", "reviewer", "qa", "devops"}
	for state, mover := range cases {
		t.Run(state, func(t *testing.T) {
			fx := setup(t, fullTeam)
			fx.spawn(everyone...)
			fx.ready(everyone...)
			fx.setTasks(fx.task("T-1", state, "builder", time.Hour))
			fx.clk.Add(3 * time.Minute)
			r := fx.tick()
			for _, a := range everyone {
				sent := fx.sent(a)
				if a == mover {
					if len(sent) != 1 || !strings.Contains(sent[0], "T-1") || !strings.Contains(sent[0], state) || r.Worked[a] != "T-1" {
						t.Fatalf("%s should get one line about T-1 (%s), got %q", a, state, sent)
					}
				} else if len(sent) != 0 {
					t.Fatalf("%s isn't the mover of a %s task, got %q", a, state, sent)
				}
			}
		})
	}
	// Terminal tasks are nobody's move.
	fx := setup(t, fullTeam)
	fx.spawn(everyone...)
	fx.ready(everyone...)
	fx.setTasks(fx.task("T-1", task.Accepted, "builder", time.Hour), fx.task("T-2", task.Closed, "builder", time.Hour))
	fx.clk.Add(time.Hour)
	fx.tick()
	for _, a := range everyone {
		if n := len(fx.sent(a)); n != 0 {
			t.Fatalf("closed tasks: %s got %d lines", a, n)
		}
	}
}

// N2: idle_after is measured from the last status report the watcher saw.
func TestWorkNudgeTiming(t *testing.T) {
	fx := setup(t, "[team]\nbuilder = 1\n")
	fx.spawn("builder")
	fx.ready("builder")
	fx.setTasks(fx.task("T-2", task.InProgress, "builder", time.Minute), fx.task("T-1", task.Assigned, "builder", time.Hour))
	fx.clk.Add(2 * time.Minute)
	fx.status("builder", "idle") // another turn ended: idle starts again
	fx.tick()
	fx.clk.Add(3*time.Minute - time.Second)
	fx.tick()
	if n := len(fx.sent("builder")); n != 0 {
		t.Fatalf("idle 2m59s: %d lines", n)
	}
	fx.clk.Add(time.Second)
	fx.tick()
	line := one(t, "work nudge", fx.sent("builder"))
	if !strings.Contains(line, "⏰") || !strings.Contains(line, `T-1 "Title of T-1"`) || !strings.Contains(line, "also T-2") ||
		!strings.Contains(line, "aw task show T-1") {
		t.Fatalf("want a line naming the oldest task T-1, also T-2: %q", line)
	}
}

// N3: reminders every remind_after, max_reminders of them, then one escalation, then silence.
func TestWorkNudgeRemindersAndEscalation(t *testing.T) {
	fx := setup(t, "[team]\nbuilder = 1\norchestrator = 1\n")
	fx.w.ReportTo = []string{"orchestrator"}
	fx.spawn("builder")
	fx.ready("builder")
	fx.setTasks(fx.task("T-4", task.InProgress, "builder", time.Hour))
	fx.clk.Add(3 * time.Minute)
	fx.tick() // nudge 1
	fx.clk.Add(15*time.Minute - time.Second)
	fx.tick()
	if n := len(fx.sent("builder")); n != 1 {
		t.Fatalf("no reminder within remind_after: %d lines", n)
	}
	fx.clk.Add(time.Second)
	fx.tick() // reminder 1
	fx.clk.Add(15 * time.Minute)
	fx.tick() // reminder 2
	if n := len(fx.sent("builder")); n != 3 {
		t.Fatalf("want the nudge and 2 reminders, got %d", n)
	}
	if n := len(fx.inbox("orchestrator")); n != 0 {
		t.Fatalf("escalated too early: %d mails", n)
	}
	fx.clk.Add(15 * time.Minute)
	r := fx.tick()
	m := one(t, "escalation", fx.inbox("orchestrator"))
	if m.From != mail.Watcher || m.Kind != "status" || m.Task != "T-4" || !strings.Contains(m.Subject, "builder") ||
		len(fx.sent("builder")) != 3 || !has(r.Escalated, "builder/T-4") {
		t.Fatalf("escalation mail %+v, lines %d, report %v", m, len(fx.sent("builder")), r.Escalated)
	}
	fx.clk.Add(time.Hour)
	fx.tick()
	if len(fx.inbox("orchestrator")) != 1 || len(fx.sent("builder")) != 3 {
		t.Fatal("after escalating, the watcher goes quiet about that task")
	}
	// A state change is a new start for that task.
	fx.setTasks(fx.task("T-4", task.ChangesRequested, "builder", time.Minute))
	fx.tick()
	if n := len(fx.sent("builder")); n != 4 {
		t.Fatalf("a new state should be nudged again, got %d lines", n)
	}
}

// N3b: the orchestrator's own unattended task escalates to the human.
func TestWorkNudgeEscalatesOrchestratorToHuman(t *testing.T) {
	fx := setup(t, twoAgents)
	fx.w.ReportTo = []string{"orchestrator"}
	zero := 0
	fx.w.MaxReminders = &zero
	fx.spawn("orchestrator")
	fx.ready("orchestrator")
	fx.setTasks(fx.task("T-9", task.New, "", time.Minute))
	fx.clk.Add(3 * time.Minute)
	fx.tick()
	fx.clk.Add(15 * time.Minute)
	fx.tick()
	m := one(t, "human escalation", fx.inbox(mail.Human))
	if m.Task != "T-9" || len(fx.inbox("orchestrator")) != 0 {
		t.Fatalf("want the escalation with the human, got %+v", m)
	}
}

// N4: pending mail wins over a work nudge in the same pass.
func TestWorkNudgeAfterMail(t *testing.T) {
	fx := setup(t, "[team]\nbuilder = 1\norchestrator = 1\n")
	fx.spawn("builder")
	fx.ready("builder")
	fx.setTasks(fx.task("T-1", task.InProgress, "builder", time.Hour))
	fx.mail("orchestrator", "builder", "Spec changed")
	fx.clk.Add(3 * time.Minute)
	fx.tick()
	if line := one(t, "mail first", fx.sent("builder")); !strings.Contains(line, "📬") {
		t.Fatalf("want the mail nudge first, got %q", line)
	}
	fx.tick()
	if sent := fx.sent("builder"); len(sent) != 2 || !strings.Contains(sent[1], "⏰") {
		t.Fatalf("then the work nudge: %q", sent)
	}
}

// N5: only idle agents get work nudges, and nudge=off silences them.
func TestNoWorkNudgeUnlessIdle(t *testing.T) {
	for _, st := range []string{"busy", "waiting", "off"} {
		t.Run(st, func(t *testing.T) {
			fx := setup(t, "[team]\nbuilder = 1\n")
			fx.spawn("builder")
			fx.ready("builder")
			fx.setTasks(fx.task("T-1", task.InProgress, "builder", time.Hour))
			if st == "off" {
				fx.w.Nudge = "off"
			} else {
				fx.status("builder", st)
				fx.tick()
			}
			fx.clk.Add(time.Hour)
			fx.tick()
			if n := len(fx.sent("builder")); n != 0 {
				t.Fatalf("%s: %d lines", st, n)
			}
		})
	}
	fx := setup(t, "[team]\nbuilder = 1\n") // no status hook at all
	fx.spawn("builder")
	fx.setTasks(fx.task("T-1", task.InProgress, "builder", time.Hour))
	fx.tick()
	fx.clk.Add(time.Hour)
	fx.tick()
	if n := len(fx.sent("builder")); n != 0 {
		t.Fatalf("no hook status: %d lines", n)
	}
}

// A1: busy with an unchanged screen for busy_stall mails the human once per episode.
func TestStalledAlert(t *testing.T) {
	fx := setup(t, oneAgent)
	fx.spawn("architect")
	fx.ready("architect")
	fx.setTasks(fx.task("T-3", task.InProgress, "architect", time.Hour))
	fx.f.Screens["aw-architect"] = "line 1\nRunning tests…\n"
	fx.status("architect", "busy")
	fx.tick()
	for i := 0; i < 19; i++ {
		fx.clk.Add(time.Minute)
		fx.tick()
	}
	if n := len(fx.inbox(mail.Human)); n != 0 {
		t.Fatalf("19m: %d alerts", n)
	}
	fx.clk.Add(time.Minute)
	r := fx.tick()
	m := one(t, "stalled alert", fx.inbox(mail.Human))
	if m.From != mail.Watcher || !strings.Contains(m.Subject, "architect") || !strings.Contains(m.Subject, "stalled") ||
		!strings.Contains(m.Body, "Running tests…") || !strings.Contains(m.Body, "T-3") || r.Alerted["architect"] != "stalled" {
		t.Fatalf("alert %+v, report %v", m, r.Alerted)
	}
	if n := len(fx.sent("architect")); n != 0 {
		t.Fatalf("never type into a stuck agent: %d lines", n)
	}
	al, err := Alerts(fx.w.StateFile)
	if err != nil || al["architect"].Kind != "stalled" || al["architect"].Since.IsZero() {
		t.Fatalf("marker: %+v, %v", al, err)
	}
	fx.clk.Add(time.Minute)
	fx.tick()
	if n := len(fx.inbox(mail.Human)); n != 1 {
		t.Fatalf("one alert per episode, got %d", n)
	}
	// Recovery ends the episode; a new one alerts again.
	fx.status("architect", "busy")
	fx.tick()
	if al, _ := Alerts(fx.w.StateFile); al["architect"].Kind != "" {
		t.Fatalf("recovered: marker should clear, got %+v", al["architect"])
	}
	fx.clk.Add(20 * time.Minute)
	fx.tick()
	if n := len(fx.inbox(mail.Human)); n != 2 {
		t.Fatalf("a new episode alerts again: %d", n)
	}
}

// A1b: a screen that changes isn't stalled, and screens are captured at most once per stall_check.
func TestStalledNeedsAStillScreen(t *testing.T) {
	fx := setup(t, oneAgent)
	fx.spawn("architect")
	fx.ready("architect")
	fx.f.Screens["aw-architect"] = "a"
	fx.status("architect", "busy")
	before := fx.f.Captures["aw-architect"]
	for i := 0; i < 6; i++ { // a minute in 10s passes
		fx.tick()
		fx.clk.Add(10 * time.Second)
	}
	if n := fx.f.Captures["aw-architect"] - before; n != 1 {
		t.Fatalf("want 1 capture in the first minute, got %d", n)
	}
	fx.clk.Add(14 * time.Minute)
	fx.tick()
	fx.f.Screens["aw-architect"] = "b"
	fx.clk.Add(time.Minute)
	fx.tick()
	fx.clk.Add(5 * time.Minute)
	fx.tick()
	if n := len(fx.inbox(mail.Human)); n != 0 {
		t.Fatalf("the screen moved 5m ago: %d alerts", n)
	}
	fx.clk.Add(15 * time.Minute)
	fx.tick()
	one(t, "alert after 20m of a still screen", fx.inbox(mail.Human))

	// Still busy, but the screen moves again: the episode ends, and a new still spell alerts again.
	fx.f.Screens["aw-architect"] = "c"
	fx.clk.Add(time.Minute)
	fx.tick()
	if al, _ := Alerts(fx.w.StateFile); al["architect"].Kind != "" {
		t.Fatalf("the screen moved: marker should clear, got %+v", al["architect"])
	}
	fx.clk.Add(20 * time.Minute)
	fx.tick()
	if n := len(fx.inbox(mail.Human)); n != 2 {
		t.Fatalf("a new still spell alerts again: %d", n)
	}
}

// A2: waiting at a prompt for waiting_alert mails the human once.
func TestWaitingAlert(t *testing.T) {
	fx := setup(t, oneAgent)
	fx.spawn("architect")
	fx.ready("architect")
	fx.f.Screens["aw-architect"] = "Allow Bash(rm x)? 1. Yes 2. No"
	fx.status("architect", "waiting")
	fx.tick()
	fx.clk.Add(5*time.Minute - time.Second)
	fx.tick()
	if n := len(fx.inbox(mail.Human)); n != 0 {
		t.Fatalf("4m59s: %d alerts", n)
	}
	fx.clk.Add(time.Second)
	fx.tick()
	fx.clk.Add(time.Minute)
	fx.tick()
	m := one(t, "waiting alert", fx.inbox(mail.Human))
	if !strings.Contains(m.Subject, "waiting") || !strings.Contains(m.Body, "Allow Bash(rm x)?") {
		t.Fatalf("waiting alert: %+v", m)
	}
	if al, _ := Alerts(fx.w.StateFile); al["architect"].Kind != "waiting" {
		t.Fatalf("marker: %+v", al)
	}
}

// T1: a stale open task mails the orchestrator once per state and update; blocked ones don't.
func TestStaleTasks(t *testing.T) {
	fx := setup(t, "[team]\nbuilder = 1\norchestrator = 1\n")
	fx.w.ReportTo = []string{"orchestrator"}
	fx.w.TaskStale = 0 // the default, 60m
	t1 := fx.task("T-1", task.InProgress, "builder", 59*time.Minute)
	fx.setTasks(t1, fx.task("T-2", task.Blocked, "builder", 5*time.Hour), fx.task("T-3", task.New, "", 2*time.Hour),
		fx.task("T-4", task.Closed, "builder", 5*time.Hour))
	r := fx.tick()
	if m := one(t, "new task to human", fx.inbox(mail.Human)); m.Task != "T-3" || m.Kind != "status" {
		t.Fatalf("T-3 is the orchestrator's move, so the human hears: %+v", m)
	}
	if n := len(fx.inbox("orchestrator")); n != 0 || !has(r.Stale, "T-3") {
		t.Fatalf("not yet stale or blocked: %d mails, report %v", n, r.Stale)
	}
	fx.clk.Add(time.Minute)
	fx.tick()
	m := one(t, "stale T-1", fx.inbox("orchestrator"))
	if m.Task != "T-1" || m.From != mail.Watcher || !strings.Contains(m.Subject, "T-1") || !strings.Contains(m.Body, "builder") {
		t.Fatalf("stale mail: %+v", m)
	}
	fx.clk.Add(time.Hour)
	fx.tick()
	if len(fx.inbox("orchestrator")) != 1 || len(fx.inbox(mail.Human)) != 1 {
		t.Fatal("each stale task is reported once")
	}
	t1.Updated = fx.clk.Now()
	fx.clk.Add(time.Hour)
	fx.tick()
	if m2 := one(t, "the newer one replaces the unread one", fx.inbox("orchestrator")); m2.ID == m.ID { // D235
		t.Fatal("not stale again after a new update")
	}
}

// W1 (D90): sync moves are reported; a skip reason once until it changes.
func TestWatchSyncReport(t *testing.T) {
	fx := setup(t, "[team]\norchestrator = 1\n")
	w := fx.w
	reason := "uncommitted changes"
	moved := ""
	w.SyncQA = func() ([]agent.Sync, error) {
		return []agent.Sync{{Agent: "qa", Moved: moved != "", To: moved, Skip: reason}}, nil
	}
	r := fx.tick()
	if r.Synced["qa"] != "skipped: uncommitted changes" {
		t.Fatalf("first: %+v", r.Synced)
	}
	if r := fx.tick(); len(r.Synced) != 0 {
		t.Fatalf("the same reason again: %+v", r.Synced)
	}
	reason, moved = "", "abc1234567"
	if r := fx.tick(); r.Synced["qa"] != "abc1234567" {
		t.Fatalf("moved: %+v", r.Synced)
	}
	reason, moved = "uncommitted changes", ""
	if r := fx.tick(); r.Synced["qa"] != "skipped: uncommitted changes" {
		t.Fatalf("a reason after a move is new again: %+v", r.Synced)
	}
}

// D171: a task waiting for something outside the team (aw task wait) is nobody's move: no nudge,
// no escalation. The nudge about a new or blocked task says how to mark such a wait.
func TestWorkNudgeSkipsWaiting(t *testing.T) {
	fx := setup(t, twoAgents)
	fx.w.ReportTo = []string{"orchestrator"}
	zero := 0
	fx.w.MaxReminders = &zero
	fx.spawn("orchestrator")
	fx.ready("orchestrator")
	waiting := fx.task("T-9", task.Blocked, "", time.Hour)
	waiting.History = []task.Event{{At: fx.clk.Now(), By: "orchestrator", From: task.Blocked, To: task.Blocked, Note: "waiting: the next release cut"}}
	blocked := fx.task("T-8", task.Blocked, "", time.Hour)
	fx.setTasks(waiting, blocked)
	fx.clk.Add(3 * time.Minute)
	fx.tick()
	sent := fx.sent("orchestrator")
	if len(sent) != 1 || !strings.Contains(sent[0], "T-8") || strings.Contains(sent[0], "T-9") || !strings.Contains(sent[0], "aw task wait T-8") {
		t.Fatalf("one nudge about T-8 only, with the wait hint: %q", sent)
	}
	fx.clk.Add(15 * time.Minute)
	fx.tick()
	for _, m := range fx.inbox(mail.Human) {
		if m.Task == "T-9" {
			t.Fatalf("a waiting task was escalated: %+v", m)
		}
	}
}
