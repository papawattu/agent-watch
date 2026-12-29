package watch

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/mail"
	"agent-watch/internal/task"
)

// freeFixture is an orchestrator and two builders, all running, idle and past their first line.
func freeFixture(t *testing.T) *fixture {
	fx := setup(t, "[team]\norchestrator = 1\nbuilder = 2\n")
	fx.w.ReportTo = []string{"orchestrator"}
	fx.w.TaskStale = 0                  // 60m
	fx.w.NudgeSkip = []string{"status"} // as by default
	fx.spawn("orchestrator", "builder-1", "builder-2")
	fx.ready("orchestrator", "builder-1", "builder-2")
	return fx
}

func about(ms []*mail.Message, subject string) []*mail.Message {
	var out []*mail.Message
	for _, m := range ms {
		if strings.Contains(m.Subject, subject) {
			out = append(out, m)
		}
	}
	return out
}

func waitsFor(x *task.Task, what string) *task.Task {
	x.History = []task.Event{{From: x.State, To: x.State, Note: "waiting: " + what}}
	return x
}

// D235: nobody is reminded of a new task while every running builder has one: no ⏰, no
// escalation, no mail. Once one is free, its hour counts from then.
func TestNoNewReminderWhileBuildersBusy(t *testing.T) {
	for _, held := range []string{task.Assigned, task.InProgress, task.ChangesRequested, task.InReview} {
		fx := freeFixture(t)
		zero := 0
		fx.w.MaxReminders = &zero
		b1, b2 := fx.task("T-1", held, "builder-1", 0), fx.task("T-2", held, "builder-2", 0)
		fx.setTasks(b1, b2, fx.task("T-3", task.New, "", 3*time.Hour))
		for range 10 {
			b1.Updated, b2.Updated = fx.clk.Now(), fx.clk.Now() // they do move
			fx.tick()
			fx.clk.Add(20 * time.Minute)
		}
		// The builders are idle, so their own tasks are escalated; T-3 isn't anyone's business yet.
		if n, m, s := about(fx.inbox("orchestrator"), "T-3"), about(fx.inbox(mail.Human), "T-3"), strings.Join(fx.sent("orchestrator"), "\n"); len(n)+len(m) != 0 || strings.Contains(s, "T-3") {
			t.Fatalf("%s: %d to the orchestrator, %d to the human, typed %q", held, len(n), len(m), s)
		}
		b2.State = task.Approved
		b1.Updated, b2.Updated = fx.clk.Now(), fx.clk.Now()
		fx.tick()
		if n := about(fx.inbox(mail.Human), "T-3"); len(n) != 0 {
			t.Fatalf("%s: stale in the pass that freed a builder", held)
		}
		fx.clk.Add(time.Hour)
		b1.Updated, b2.Updated = fx.clk.Now(), fx.clk.Now()
		fx.tick()
		if len(about(fx.inbox(mail.Human), "T-3 has been new")) != 1 {
			t.Fatalf("%s: a new task left for an hour with a free builder is stuck: %+v", held, fx.inbox(mail.Human))
		}
	}
	// With no builder running nobody can say they are all busy: reported as before.
	fx := setup(t, "[team]\norchestrator = 1\nbuilder = 1\n")
	fx.w.ReportTo, fx.w.TaskStale = []string{"orchestrator"}, 0
	fx.setTasks(fx.task("T-1", task.InProgress, "builder", 0), fx.task("T-3", task.New, "", 2*time.Hour))
	fx.tick()
	if len(about(fx.inbox(mail.Human), "T-3 has been new")) != 1 {
		t.Fatal("no builder runs: a stale new task wasn't reported")
	}
}

// D235: a builder that frees up while new tasks have no owner: one mail, in the same pass, that
// wakes the manager and names the builder, the tasks, and those that wait for another task.
func TestFreeBuilderSignal(t *testing.T) {
	fx := freeFixture(t)
	mine := fx.task("T-1", task.InReview, "builder-1", 0)
	urgent := fx.task("T-3", task.New, "", 0)
	urgent.Priority = task.Urgent
	fx.setTasks(mine, fx.task("T-2", task.InProgress, "builder-2", 0), urgent,
		waitsFor(fx.task("T-4", task.New, "", 0), "T-1 approved, then builder-1"),
		waitsFor(fx.task("T-5", task.New, "", 0), "the human, about T-1"),
		waitsFor(fx.task("T-6", task.New, "", 0), "the next release"))
	fx.tick()
	if n := len(fx.inbox("orchestrator")); n != 0 {
		t.Fatalf("both have work: %d mails", n)
	}
	mine.State = task.Approved
	r := fx.tick()
	m := one(t, "signal", fx.inbox("orchestrator"))
	if m.Subject != "builder-1 is free: T-4 can go on, 1 new task to assign" || m.From != mail.Watcher || len(r.Free) != 1 {
		t.Fatalf("%q, report %v", m.Subject, r.Free)
	}
	for _, want := range []string{"T-3 (urgent) Title of T-3", "T-4 Title of T-4: waits for T-1 approved, then builder-1 (T-1 is approved)", "aw task assign T-n builder-1"} {
		if !strings.Contains(m.Body, want) {
			t.Errorf("no %q in:\n%s", want, m.Body)
		}
	}
	if strings.Contains(m.Body, "T-5") || strings.Contains(m.Body, "T-6") || strings.Contains(m.Body, "builder-2") {
		t.Errorf("tasks that wait for something else, or a busy builder:\n%s", m.Body)
	}
	if s := fx.sent("orchestrator"); len(s) != 1 || !strings.Contains(s[0], "📬") {
		t.Fatalf("the manager wasn't woken in the same pass: %q", s)
	}
	for range 3 {
		fx.clk.Add(time.Minute)
		fx.w = fx.restarted()
		if r := fx.tick(); len(r.Free) != 0 || len(fx.inbox("orchestrator")) != 1 {
			t.Fatal("told twice, or again after a watcher restart")
		}
	}
	// Only a task that waits for another: told too, as that may be what just finished.
	fx = freeFixture(t)
	mine = fx.task("T-1", task.InReview, "builder-1", 0)
	fx.setTasks(mine, fx.task("T-2", task.InProgress, "builder-2", 0), waitsFor(fx.task("T-4", task.New, "", 0), "T-1 merged"))
	fx.tick()
	mine.State = task.Approved
	fx.tick()
	if m := one(t, "signal", fx.inbox("orchestrator")); m.Subject != "builder-1 is free: 1 new task waiting for another" {
		t.Fatalf("%q", m.Subject)
	}
	// A watcher's first look only learns who is free: they didn't just free up.
	fx = freeFixture(t)
	fx.setTasks(fx.task("T-3", task.New, "", 0))
	if r := fx.tick(); len(r.Free) != 0 || len(fx.inbox("orchestrator")) != 0 {
		t.Fatal("told at the first look")
	}
	// Nothing to assign: no mail.
	fx = freeFixture(t)
	mine = fx.task("T-1", task.InReview, "builder-1", 0)
	fx.setTasks(mine, fx.task("T-2", task.InProgress, "builder-2", 0))
	fx.tick()
	mine.State = task.Approved
	if r := fx.tick(); len(r.Free) != 0 || len(fx.inbox("orchestrator")) != 0 {
		t.Fatal("told with no new task")
	}
}

// restarted is a new watcher process: the same settings, and nothing but the state file.
func (fx *fixture) restarted() *Watcher {
	w := fx.newWatcher()
	w.ReportTo, w.TaskStale, w.NudgeSkip, w.Tasks, w.Summary = fx.w.ReportTo, fx.w.TaskStale, fx.w.NudgeSkip, fx.w.Tasks, fx.w.Summary
	return w
}

// D235: two that free up in one pass are one mail; one after the other, the second mail names both
// and replaces the first while that is unread. A builder that freed up while the watcher was down
// is told of when it is back.
func TestTwoBuildersFree(t *testing.T) {
	start := func() (*fixture, *task.Task, *task.Task) {
		fx := freeFixture(t)
		fx.status("orchestrator", "busy")
		a, b := fx.task("T-1", task.InReview, "builder-1", 0), fx.task("T-2", task.InReview, "builder-2", 0)
		fx.setTasks(a, b, fx.task("T-3", task.New, "", 0), fx.task("T-4", task.New, "", 0))
		fx.tick()
		return fx, a, b
	}
	const both = "builder-1, builder-2 are free: 2 new tasks to assign"
	fx, a, b := start()
	a.State, b.State = task.Approved, task.Approved
	fx.w = fx.restarted()
	fx.tick()
	if m := one(t, "same pass", fx.inbox("orchestrator")); m.Subject != both {
		t.Fatalf("%q", m.Subject)
	}
	for _, read := range []bool{false, true} {
		fx, a, b = start()
		a.State = task.Approved
		fx.tick()
		first := one(t, "first", fx.inbox("orchestrator"))
		if read {
			if _, err := fx.store.Read("orchestrator", first.ID); err != nil {
				t.Fatal(err)
			}
		}
		fx.clk.Add(time.Second)
		b.State = task.Approved
		fx.tick()
		ms := fx.inbox("orchestrator")
		if last := ms[len(ms)-1]; last.Subject != both || (len(ms) == 2) != read {
			t.Fatalf("read %v: %d mails, last %q", read, len(ms), last.Subject)
		}
		// Working again, then free again: told again.
		a.State, a.Updated = task.ChangesRequested, fx.clk.Now()
		fx.tick()
		n := len(fx.tick().Free)
		a.State = task.Blocked
		if r := fx.tick(); n != 0 || len(r.Free) != 2 {
			t.Fatalf("free again: %v (%d before)", r.Free, n)
		}
	}
}

// D235: a remote builder takes max_loops tasks at once, and each place that frees up counts.
func TestFreeRemoteBuilder(t *testing.T) {
	fx := setup(t, "[team]\norchestrator = 1\n[[agent]]\nname = \"cox\"\npersona = \"builder\"\nruntime = \"coxswain\"\n"+
		"[coxswain]\ncontext = \"kc\"\nnamespaces = [\"s\"]\nrepo = \"http://g/x.git\"\ngit_remote = \"cox\"\nmax_loops = 2\n")
	fx.w.ReportTo, fx.w.TaskStale = []string{"orchestrator"}, 0
	a, b := fx.task("T-1", task.InProgress, "cox", 0), fx.task("T-2", task.InProgress, "cox", 0)
	fx.setTasks(a, b, fx.task("T-3", task.New, "", 2*time.Hour))
	fx.tick()
	if len(fx.inbox(mail.Human))+len(fx.inbox("orchestrator")) != 0 {
		t.Fatal("both places are taken")
	}
	for i, x := range []*task.Task{a, b} {
		x.State = task.Approved
		if r := fx.tick(); len(r.Free) != 1 || r.Free[0] != "cox" {
			t.Fatalf("place %d: %v", i+1, r.Free)
		}
	}
}

// D235: one unread reminder per recipient and task, whatever its kind and also across a watcher
// restart. One that was read just before stays as it is.
func TestRollingReminder(t *testing.T) {
	for _, read := range []bool{false, true} {
		t.Run(fmt.Sprintf("read %v", read), func(t *testing.T) {
			fx := freeFixture(t)
			fx.w.TaskStale = 10 * time.Minute
			zero := 0
			fx.w.MaxReminders = &zero
			x := fx.task("T-1", task.Assigned, "builder-1", 10*time.Minute)
			other := fx.task("T-2", task.Assigned, "builder-2", 10*time.Minute)
			fx.setTasks(x, other)
			fx.tick()
			on := func(id string) (out []*mail.Message) {
				for _, m := range fx.inbox("orchestrator") {
					if slices.Contains(strings.Fields(lists(m)), id) {
						out = append(out, m)
					}
				}
				return out
			}
			old := one(t, "both, in one mail (D253)", fx.inbox("orchestrator"))
			if lists(old) != "T-1 T-2" {
				t.Fatalf("first is about %s", lists(old))
			}
			if read {
				if _, err := fx.store.Read("orchestrator", old.ID); err != nil {
					t.Fatal(err)
				}
			}
			fx.clk.Add(3 * time.Minute)
			fx.tick() // the ⏰
			fx.clk.Add(15 * time.Minute)
			fx.w = fx.restarted()
			fx.w.TaskStale, fx.w.MaxReminders = 10*time.Minute, &zero
			fx.tick() // the escalations, one for each task
			ms := on("T-1")
			if want := "builder-1 hasn't moved T-1 after 1 nudges"; ms[len(ms)-1].Subject != want {
				t.Fatalf("last is %q", ms[len(ms)-1].Subject)
			}
			if read && (len(ms) != 2 || ms[0].ID != old.ID) || !read && len(ms) != 1 {
				t.Fatalf("%d reminders about T-1", len(ms))
			}
			if ms := on("T-2"); ms[len(ms)-1].Subject != "builder-2 hasn't moved T-2 after 1 nudges" || len(ms) != len(on("T-1")) {
				t.Fatalf("each task has its own: %d about T-2, last %q", len(ms), ms[len(ms)-1].Subject)
			}
			x.State, x.Updated = task.InProgress, fx.clk.Now()
			fx.clk.Add(10 * time.Minute)
			fx.tick()
			if ms = on("T-1"); ms[len(ms)-1].Subject != "T-1 has been in-progress for 10m" || !read && len(ms) != 1 {
				t.Fatalf("then stale again: %d, last %q", len(ms), ms[len(ms)-1].Subject)
			}
		})
	}
}

// D235: tasks nobody can move aren't mailed to a manager who can't either. They are one line in the
// human's summary, or with the summary off one mail for all of them.
func TestNobodysMove(t *testing.T) {
	stuck := func(fx *fixture) {
		var ts []*task.Task
		for i := range 15 {
			ts = append(ts, fx.task(fmt.Sprintf("T-%d", i+1), task.InQA, "builder-1", 2*time.Hour))
		}
		fx.setTasks(append(ts, fx.task("T-16", task.InQA, "builder-1", 59*time.Minute),
			waitsFor(fx.task("T-17", task.New, "", 2*time.Hour), "a release"), fx.task("T-18", task.Accepted, "", 2*time.Hour))...)
	}
	fx := freeFixture(t)
	stuck(fx)
	for range 3 {
		fx.tick()
	}
	if n := len(fx.inbox("orchestrator")); n != 0 {
		t.Fatalf("%d mails to the orchestrator", n)
	}
	m := one(t, "to the human", fx.inbox(mail.Human))
	if m.Subject != "15 tasks nobody on the team can move" || !strings.Contains(m.Body, "T-1 in-qa (2h00m), T-2") || strings.Contains(m.Body, "T-16") || strings.Contains(m.Body, "T-17") {
		t.Fatalf("%q\n%s", m.Subject, m.Body)
	}
	fx.clk.Add(time.Minute)
	fx.tick()
	if m := one(t, "with T-16, in place of the unread one", fx.inbox(mail.Human)); m.Subject != "16 tasks nobody on the team can move" {
		t.Fatalf("%q", m.Subject)
	}

	fx = freeFixture(t)
	fx.w.Summary = true
	stuck(fx)
	fx.tick()
	if n := len(fx.inbox("orchestrator")) + len(fx.inbox(mail.Human)); n != 0 {
		t.Fatalf("%d mails besides the summary", n)
	}
	if err := fx.w.SummaryNow(); err != nil {
		t.Fatal(err)
	}
	if m := one(t, "summary", fx.inbox(mail.Human)); !strings.Contains(m.Body, "\nNobody on the team can move (15): T-1 in-qa (2h00m), ") && !strings.HasPrefix(m.Body, "Nobody on the team can move (15): T-1 in-qa (2h00m), ") {
		t.Fatalf("summary:\n%s", m.Body)
	}
}

// D238: the managers are told once when what a task waits for is there, with the builders free all
// along: every T-n in the wait approved or further, or merged or further when the text says merged.
func TestWaitOver(t *testing.T) {
	const one, two = "T-1 approved (same files), then a free builder", "T-1, T-2 and T-1 approved"
	for _, tc := range []struct {
		wait, s1, s2 string // the wait, and the states of T-1 and T-2 ("" = no such task)
		over         bool
		says         string
	}{
		{one, task.InReview, task.New, false, ""},
		{one, task.ChangesRequested, task.New, false, ""},
		{one, task.Blocked, task.New, false, ""},
		{one, task.Approved, task.New, true, "(T-1 is approved)"},
		{one, task.InQA, task.New, true, "(T-1 is in-qa)"},
		{one, task.QAPassed, task.New, true, ""},
		{one, task.QAFailed, task.New, true, "(T-1 is qa-failed)"},
		{one, task.Accepted, task.New, true, ""},
		{one, task.Closed, task.New, true, "(T-1 is closed)"},
		{one, task.Rejected, task.New, true, "(T-1 is rejected)"},
		{one, "", task.New, true, "(T-1 doesn't exist)"},
		{two, task.Approved, task.InReview, false, ""},
		{two, task.InReview, task.Approved, false, ""},
		{two, task.Approved, task.Accepted, true, "(T-1 is approved, T-2 is accepted)"},
		{two, task.InReview, "", false, ""},
		{two, "", task.Approved, true, "(T-1 doesn't exist, T-2 is approved)"},
		{"T-1 Merged", task.Approved, task.New, false, ""},
		{"T-1 Merged", task.InQA, task.New, true, "(T-1 is in-qa)"},
		{"T-1 and T-2 merged", task.InQA, task.Approved, false, ""},
		{"T-1 and T-2 merged", task.InQA, task.Accepted, true, ""},
		{"T-1 merged", task.Closed, task.New, true, ""},
		{"a free builder", task.Accepted, task.New, false, ""},
		{"the next release", task.Accepted, task.New, false, ""},
		{"T-9 is hard", task.Accepted, task.New, false, ""}, // only itself
		{"T-9 comes after T-1", task.Approved, task.New, true, "(T-1 is approved)"},
		{"the human, about T-1", task.Accepted, task.New, false, ""},
	} {
		for _, state := range []string{task.New, task.Blocked} {
			name := fmt.Sprintf("%s: %q with T-1 %s, T-2 %s", state, tc.wait, tc.s1, tc.s2)
			fx := freeFixture(t)
			ts := []*task.Task{waitsFor(fx.task("T-9", state, "", 0), tc.wait)}
			// Not new, not anybody's: nothing else to tell about these two.
			if tc.s1 != "" {
				ts = append(ts, fx.task("T-1", tc.s1, "gone", 0))
			}
			if tc.s2 != "" {
				ts = append(ts, fx.task("T-2", tc.s2, "gone", 0))
			}
			fx.setTasks(ts...)
			r := fx.tick()
			fx.clk.Add(time.Second)
			fx.w = fx.restarted()
			again := fx.tick()
			ms := about(fx.inbox("orchestrator"), "T-9 can go on")
			if !tc.over {
				if len(ms)+len(r.WaitOver) != 0 {
					t.Errorf("%s: told", name)
				}
				continue
			}
			if len(ms) != 1 || len(r.WaitOver) != 1 || len(again.WaitOver) != 0 {
				t.Errorf("%s: %d mails, %v, then %v", name, len(ms), r.WaitOver, again.WaitOver)
				continue
			}
			if !strings.Contains(ms[0].Body, tc.says) || strings.Contains(ms[0].Body, "(blocked)") != (state == task.Blocked) || ms[0].Priority != "urgent" {
				t.Errorf("%s:\n%s", name, ms[0].Body)
			}
		}
	}
}

// D238: several in one pass are one mail; a later one replaces it unread, and still has the first.
// The same wait isn't told twice, not when T-n goes back and gets there again either; a new wait is.
func TestWaitOverRolling(t *testing.T) {
	fx := freeFixture(t)
	fx.status("orchestrator", "busy")
	busy1, busy2 := fx.task("T-7", task.InProgress, "builder-1", 0), fx.task("T-8", task.InProgress, "builder-2", 0)
	a, b := fx.task("T-1", task.InReview, "gone", 0), fx.task("T-2", task.InReview, "gone", 0)
	w3, w4, w5 := waitsFor(fx.task("T-3", task.New, "", 0), "T-1"), waitsFor(fx.task("T-4", task.Blocked, "", 0), "T-1"), waitsFor(fx.task("T-5", task.New, "", 0), "T-2")
	fx.setTasks(busy1, busy2, a, b, w3, w4, w5, fx.task("T-6", task.New, "", 0))
	fx.tick()
	if n := len(fx.inbox("orchestrator")); n != 0 {
		t.Fatalf("%d mails before", n)
	}
	a.State = task.Approved
	r := fx.tick()
	m := one(t, "both", fx.inbox("orchestrator"))
	if m.Subject != "2 waiting tasks can go on" || strings.Join(r.WaitOver, " ") != "T-3 T-4" || len(r.Free) != 0 ||
		strings.Contains(m.Body, "T-5") || strings.Contains(m.Body, "T-6") {
		t.Fatalf("%q %v\n%s", m.Subject, r.WaitOver, m.Body)
	}
	fx.clk.Add(time.Second)
	b.State = task.Approved
	fx.tick()
	if m = one(t, "all three", fx.inbox("orchestrator")); m.Subject != "3 waiting tasks can go on" || !strings.Contains(m.Body, "T-3") {
		t.Fatalf("%q\n%s", m.Subject, m.Body)
	}
	// A builder that frees up later: what can go on and has no owner yet is named again.
	fx.clk.Add(time.Second)
	busy1.State = task.Approved
	fx.tick()
	if m = one(t, "and a builder", fx.inbox("orchestrator")); m.Subject != "builder-1 is free: 3 waiting tasks can go on, 1 new task to assign" {
		t.Fatalf("%q", m.Subject)
	}
	if _, err := fx.store.Read("orchestrator", m.ID); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{task.ChangesRequested, task.Approved} {
		fx.clk.Add(time.Second)
		b.State = s
		if r = fx.tick(); len(r.WaitOver) != 0 {
			t.Fatalf("told again after T-2 went back: %v", r.WaitOver)
		}
	}
	fx.clk.Add(time.Second)
	w5.History = append(w5.History, task.Event{At: fx.clk.Now(), From: task.New, To: task.New, Note: "waiting: T-1 merged"})
	if r = fx.tick(); len(r.WaitOver) != 0 {
		t.Fatalf("a new wait that isn't over: %v", r.WaitOver)
	}
	a.State = task.InQA
	if r = fx.tick(); len(r.WaitOver) == 0 || len(fx.inbox("orchestrator")) != 2 {
		t.Fatalf("a new wait that is over: %v", r.WaitOver)
	}
}

// D238: a task that could go on before any builder was free is told of again when one is.
func TestWaitOverThenFree(t *testing.T) {
	fx := freeFixture(t)
	busy := fx.task("T-7", task.InProgress, "builder-1", 0)
	fx.setTasks(busy, fx.task("T-8", task.InProgress, "builder-2", 0), fx.task("T-1", task.Approved, "gone", 0), waitsFor(fx.task("T-3", task.New, "", 0), "T-1"))
	fx.tick()
	if m := one(t, "no builder free", fx.inbox("orchestrator")); m.Subject != "T-3 can go on" {
		t.Fatalf("%q", m.Subject)
	}
	fx.clk.Add(time.Second)
	busy.State = task.Approved
	fx.tick()
	if m := one(t, "a builder free", fx.inbox("orchestrator")); m.Subject != "builder-1 is free: T-3 can go on" {
		t.Fatalf("%q", m.Subject)
	}
}

// D238: a task in review with no reviewer is nobody's move, but a manager can give it one, so they
// are told after task_stale, once; the human only when there is no manager.
func TestReviewWithoutReviewer(t *testing.T) {
	for _, summary := range []bool{false, true} {
		fx := freeFixture(t)
		fx.w.Summary = summary
		x := fx.task("T-1", task.InReview, "builder-1", 59*time.Minute)
		x.Reviewer = ""
		fx.setTasks(x, fx.task("T-2", task.InProgress, "builder-2", 0))
		if fx.tick(); len(fx.inbox("orchestrator")) != 0 {
			t.Fatal("told before task_stale")
		}
		fx.clk.Add(time.Minute)
		for range 2 {
			fx.tick()
			fx.w = fx.restarted()
		}
		m := one(t, "to the manager", fx.inbox("orchestrator"))
		if m.Subject != "T-1 has been in-review for 1h00m with no reviewer" || m.Task != "T-1" || !strings.Contains(m.Body, "aw task assign T-1 builder-1 --reviewer") {
			t.Fatalf("%q\n%s", m.Subject, m.Body)
		}
		if n := len(fx.inbox(mail.Human)); n != 0 {
			t.Fatalf("summary %v: %d to the human", summary, n)
		}
		if l := fx.w.nobodys(fx.tasks, fx.clk.Now()); len(l) != 0 {
			t.Fatalf("in the summary's line too: %v", l)
		}
	}
	fx := setup(t, "[team]\nbuilder = 1\n")
	fx.w.TaskStale = 0
	x := fx.task("T-1", task.InReview, "builder", time.Hour)
	x.Reviewer = ""
	fx.setTasks(x)
	fx.tick()
	if m := one(t, "with no manager", fx.inbox(mail.Human)); !strings.Contains(m.Subject, "nobody on the team can move") {
		t.Fatalf("%q", m.Subject)
	}
}
