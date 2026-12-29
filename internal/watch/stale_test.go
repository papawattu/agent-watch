package watch

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/mail"
	"agent-watch/internal/task"
)

func staleFixture(t *testing.T) *fixture {
	fx := setup(t, "[team]\norchestrator = 1\nbuilder = 1\nqa = 1\n")
	fx.w.ReportTo = []string{"orchestrator"}
	fx.w.TaskStale = 0 // 60m
	return fx
}

func (fx *fixture) unread(box string) []*mail.Message {
	fx.t.Helper()
	es, err := fx.store.List(box, true)
	if err != nil {
		fx.t.Fatal(err)
	}
	var out []*mail.Message
	for _, e := range es {
		out = append(out, e.Message)
	}
	return out
}

var taskLine = regexp.MustCompile(`(?m)^  (T-\d+) `)

// lists is the tasks a reminder is about, in its order.
func lists(m *mail.Message) string {
	if m.Task != "" {
		return m.Task
	}
	var ids []string
	for _, x := range taskLine.FindAllStringSubmatch(m.Body, -1) {
		ids = append(ids, x[1])
	}
	return strings.Join(ids, " ")
}

// T-50 (D253): tasks that are due together are one mail, and it isn't sent again, also not by a
// watcher started anew.
func TestStaleTasksInOneMail(t *testing.T) {
	fx := staleFixture(t)
	var ts []*task.Task
	var ids []string
	for i := range 13 {
		ids = append(ids, fmt.Sprintf("T-%d", i+1))
		ts = append(ts, fx.task(ids[i], task.InQA, "builder", time.Duration(60+i)*time.Minute))
	}
	fx.setTasks(ts...)
	if r := fx.tick(); !slices.Equal(r.Stale, ids) {
		t.Errorf("reported %v", r.Stale)
	}
	m := one(t, "in QA", fx.inbox("orchestrator"))
	if m.Subject != "13 tasks haven't moved: in-qa" || m.Kind != "status" || m.Task != "" || lists(m) != strings.Join(ids, " ") {
		t.Fatalf("%q, task %q\n%s", m.Subject, m.Task, m.Body)
	}
	if !strings.Contains(m.Body, "\n  T-3 Title of T-3: in-qa for 1h02m, qa's move\n") {
		t.Errorf("body:\n%s", m.Body)
	}
	if n := len(fx.inbox("qa")) + len(fx.inbox(mail.Human)); n != 0 {
		t.Errorf("%d mails to others", n)
	}
	fx.clk.Add(3 * time.Hour)
	fx.tick()
	fx.w = fx.restarted()
	if r := fx.tick(); len(r.Stale) != 0 {
		t.Errorf("again after a restart: %v", r.Stale)
	}
	if again := one(t, "still", fx.inbox("orchestrator")); again.ID != m.ID {
		t.Error("sent again")
	}
}

// One due task gives the mail it always gave.
func TestOneStaleTaskAsBefore(t *testing.T) {
	fx := staleFixture(t)
	fx.setTasks(fx.task("T-1", task.InQA, "builder", time.Hour), fx.task("T-2", task.InQA, "builder", 10*time.Minute))
	fx.tick()
	m := one(t, "T-1", fx.inbox("orchestrator"))
	if m.Subject != "T-1 has been in-qa for 1h00m" || m.Task != "T-1" ||
		m.Body != "T-1 (Title of T-1) hasn't changed for 1h00m. It's qa's move.\nCheck it with `aw task show T-1`, then reassign, block or unblock it.\n" {
		t.Fatalf("%q, task %q\n%s", m.Subject, m.Task, m.Body)
	}
}

func TestStaleTasksPerRecipient(t *testing.T) {
	fx := staleFixture(t)
	fx.setTasks(fx.task("T-1", task.InQA, "builder", time.Hour), fx.task("T-2", task.New, "", time.Hour),
		fx.task("T-3", task.InProgress, "builder", time.Hour), fx.task("T-4", task.New, "", time.Hour), fx.task("T-5", task.InQA, "builder", time.Hour))
	fx.tick()
	if m := one(t, "manager", fx.inbox("orchestrator")); lists(m) != "T-1 T-3 T-5" || m.Subject != "3 tasks haven't moved: 2 in-qa, 1 in-progress" {
		t.Errorf("%q: %s", m.Subject, lists(m))
	}
	if m := one(t, "human", fx.inbox(mail.Human)); lists(m) != "T-2 T-4" { // the manager's own move
		t.Errorf("%q: %s", m.Subject, lists(m))
	}
}

// The set changes between passes. What is unread and still holds goes over into the newer mail, so
// no task is dropped and none is in two unread ones. What was read stays, and isn't said again.
func TestStaleTasksRoll(t *testing.T) {
	for _, tc := range []struct {
		name string
		do   func(fx *fixture, ts []*task.Task)
		want []string // the unread ones after T-4 became due
	}{
		{"one joins", nil, []string{"T-1 T-2 T-3 T-4"}},
		{"one moved on and one joins", func(fx *fixture, ts []*task.Task) { ts[0].State, ts[0].Updated = task.InProgress, fx.clk.Now() }, []string{"T-2 T-3 T-4"}},
		{"one closed", func(fx *fixture, ts []*task.Task) { ts[1].State = task.Closed }, []string{"T-1 T-3 T-4"}},
		{"one blocked", func(fx *fixture, ts []*task.Task) { ts[1].State = task.Blocked }, []string{"T-1 T-3 T-4"}},
		{"one is the manager's now", func(fx *fixture, ts []*task.Task) { ts[1].State = task.New }, []string{"T-1 T-3 T-4"}},
		{"all others gone", func(fx *fixture, ts []*task.Task) {
			for _, x := range ts[:3] {
				x.State = task.Closed
			}
		}, []string{"T-4"}},
		{"read", func(fx *fixture, ts []*task.Task) {
			if _, err := fx.store.Read("orchestrator", fx.inbox("orchestrator")[0].ID); err != nil {
				fx.t.Fatal(err)
			}
		}, []string{"T-4"}},
		{"flagged", func(fx *fixture, ts []*task.Task) { // it stays unread, so its tasks aren't listed again
			if _, err := fx.store.SetFlag("orchestrator", fx.inbox("orchestrator")[0].ID, 'F', true); err != nil {
				fx.t.Fatal(err)
			}
		}, nil},
		{"answered", func(fx *fixture, ts []*task.Task) { // the same
			if _, err := fx.store.SetFlag("orchestrator", fx.inbox("orchestrator")[0].ID, 'R', true); err != nil {
				fx.t.Fatal(err)
			}
		}, nil},
	} {
		for _, restart := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, restart %v", tc.name, restart), func(t *testing.T) {
				fx := staleFixture(t)
				ts := []*task.Task{fx.task("T-1", task.InQA, "builder", time.Hour), fx.task("T-2", task.InQA, "builder", time.Hour),
					fx.task("T-3", task.InQA, "builder", time.Hour), fx.task("T-4", task.InQA, "builder", 50*time.Minute)}
				fx.setTasks(ts...)
				fx.tick()
				first := one(t, "first", fx.inbox("orchestrator"))
				if lists(first) != "T-1 T-2 T-3" {
					t.Fatalf("first: %s", lists(first))
				}
				fx.clk.Add(5 * time.Minute)
				if tc.do != nil {
					tc.do(fx, ts)
				}
				fx.tick()
				if n := len(fx.inbox("orchestrator")); n != 1 {
					t.Fatalf("a mail with nothing newly due: %d", n)
				}
				fx.clk.Add(5 * time.Minute)
				if restart {
					fx.w = fx.restarted()
				}
				if r := fx.tick(); !slices.Equal(r.Stale, []string{"T-4"}) {
					t.Errorf("due: %v", r.Stale)
				}
				last := fx.inbox("orchestrator")
				if lists(last[len(last)-1]) == "" {
					t.Fatal("no reminder")
				}
				if tc.want == nil {
					if len(last) != 2 || last[0].ID != first.ID || lists(last[1]) != "T-4" {
						t.Fatalf("%d mails, last %s", len(last), lists(last[len(last)-1]))
					}
					return
				}
				var got []string
				for _, m := range fx.unread("orchestrator") {
					got = append(got, lists(m))
				}
				if !slices.Equal(got, tc.want) {
					t.Errorf("unread: %q, want %q", got, tc.want)
				}
				if tc.name == "read" && (len(last) != 2 || last[0].ID != first.ID) {
					t.Error("the one that was read was touched")
				}
			})
		}
	}
}

// A blocked task is the manager's move, as a new one is, but it isn't stale.
func TestBlockedTaskLeavesTheHumansMail(t *testing.T) {
	fx := staleFixture(t)
	ts := []*task.Task{fx.task("T-1", task.New, "", time.Hour), fx.task("T-2", task.New, "", time.Hour), fx.task("T-3", task.New, "", 50*time.Minute)}
	fx.setTasks(ts...)
	fx.tick()
	if m := one(t, "first", fx.inbox(mail.Human)); lists(m) != "T-1 T-2" {
		t.Fatalf("first: %s", lists(m))
	}
	ts[1].State = task.Blocked
	fx.clk.Add(10 * time.Minute)
	fx.tick()
	if m := one(t, "then", fx.inbox(mail.Human)); lists(m) != "T-1 T-3" {
		t.Errorf("then: %s", lists(m))
	}
}

// Each manager's inbox goes by what that one has read.
func TestStaleTasksRollPerManager(t *testing.T) {
	fx := setup(t, "[team]\norchestrator = 2\nbuilder = 1\nqa = 1\n")
	fx.w.ReportTo, fx.w.TaskStale = []string{"orchestrator-1", "orchestrator-2"}, 0
	fx.setTasks(fx.task("T-1", task.InQA, "builder", time.Hour), fx.task("T-2", task.InQA, "builder", time.Hour), fx.task("T-3", task.InQA, "builder", 50*time.Minute))
	fx.tick()
	if _, err := fx.store.Read("orchestrator-1", one(t, "first", fx.inbox("orchestrator-1")).ID); err != nil {
		t.Fatal(err)
	}
	fx.clk.Add(10 * time.Minute)
	fx.tick()
	if m := one(t, "who read", fx.unread("orchestrator-1")); lists(m) != "T-3" {
		t.Errorf("who read the first: %s", lists(m))
	}
	if m := one(t, "who didn't", fx.unread("orchestrator-2")); lists(m) != "T-1 T-2 T-3" {
		t.Errorf("who didn't: %s", lists(m))
	}
}

// Another kind of reminder about one of the tasks takes only that one out of the unread mail.
func TestOtherReminderLeavesTheRest(t *testing.T) {
	for _, n := range []int{3, 2} {
		fx := staleFixture(t)
		zero := 0
		fx.w.MaxReminders = &zero
		fx.spawn("builder")
		fx.ready("builder")
		ts := []*task.Task{fx.task("T-1", task.InProgress, "builder", time.Hour), fx.task("T-2", task.InQA, "builder", time.Hour), fx.task("T-3", task.InQA, "builder", time.Hour)}[:n]
		fx.setTasks(ts...)
		fx.tick()
		if m := one(t, "all", fx.inbox("orchestrator")); len(strings.Fields(lists(m))) != n {
			t.Fatalf("first: %s", lists(m))
		}
		fx.clk.Add(3 * time.Minute)
		fx.tick() // the ⏰
		fx.clk.Add(15 * time.Minute)
		if r := fx.tick(); len(r.Escalated) != 1 {
			t.Fatalf("escalated %v", r.Escalated)
		}
		want := map[int]string{3: "T-2 T-3", 2: "T-2"}[n]
		// The two have the same send time here, so either can be first.
		check := func(what, subject string) {
			t.Helper()
			ms := fx.unread("orchestrator")
			if len(ms) == 2 && lists(ms[0]) == "T-1" {
				slices.Reverse(ms)
			}
			if len(ms) != 2 || lists(ms[0]) != want || ms[1].Subject != subject {
				t.Fatalf("%s, %d of them: %d unread", what, n, len(ms))
			}
		}
		check("escalated", "builder hasn't moved T-1 after 1 nudges")

		fx = staleFixture(t) // the same for a review with no reviewer
		ts = []*task.Task{fx.task("T-1", task.InProgress, "builder", time.Hour), fx.task("T-2", task.InQA, "builder", time.Hour), fx.task("T-3", task.InQA, "builder", time.Hour)}[:n]
		fx.setTasks(ts...)
		fx.tick()
		ts[0].State, ts[0].Reviewer, ts[0].Updated = task.InReview, "", fx.clk.Now()
		fx.clk.Add(time.Hour)
		fx.tick()
		check("no reviewer", "T-1 has been in-review for 1h00m with no reviewer")
	}
}

// One about a task that the unread mail doesn't list leaves that mail alone.
func TestOtherReminderLeavesTheMail(t *testing.T) {
	fx := staleFixture(t)
	zero := 0
	fx.w.MaxReminders = &zero
	fx.spawn("builder")
	fx.ready("builder")
	fx.setTasks(fx.task("T-1", task.InProgress, "builder", 0), fx.task("T-2", task.InQA, "builder", time.Hour), fx.task("T-3", task.InQA, "builder", time.Hour))
	fx.tick()
	first := one(t, "first", fx.inbox("orchestrator"))
	fx.clk.Add(3 * time.Minute)
	fx.tick() // the ⏰
	fx.clk.Add(15 * time.Minute)
	if r := fx.tick(); len(r.Escalated) != 1 {
		t.Fatalf("escalated %v", r.Escalated)
	}
	if ms := fx.unread("orchestrator"); lists(first) != "T-2 T-3" || len(ms) != 2 || ms[0].ID != first.ID || lists(ms[1]) != "T-1" {
		t.Fatalf("first about %s, then %d unread", lists(first), len(ms))
	}
}
