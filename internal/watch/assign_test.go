package watch

import (
	"errors"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/coxswain"
	"agent-watch/internal/task"
)

// D261: ready tasks are assigned before the managers hear of a free builder, so they aren't asked to
// do it too. A failure is reported and the rest of the pass goes ahead.
func TestAssignBeforeFree(t *testing.T) {
	for _, on := range []bool{true, false} {
		fx := freeFixture(t)
		mine, open := fx.task("T-1", task.InReview, "builder-1", 0), fx.task("T-3", task.New, "", 0)
		fx.setTasks(mine, fx.task("T-2", task.InProgress, "builder-2", 0), open)
		fx.tick()
		if on {
			fx.w.Assign = func([]*task.Task) ([]string, error) {
				open.State, open.Owner = task.Assigned, "builder-1"
				return []string{"T-3 builder-1"}, errors.New("T-4: no")
			}
		}
		mine.State = task.Approved
		r := fx.tick()
		if on != (len(r.Free) == 0) {
			t.Errorf("assigning %v: told that %v are free", on, r.Free)
		}
		if on && (len(r.Assigned) != 1 || r.AssignErr != "T-4: no") {
			t.Errorf("report: %v %q", r.Assigned, r.AssignErr)
		}
	}
}

// D262: with approve = rules the watcher approves a plan that passes them, on its first look too and
// with no mail; a stopped one goes to the human once; a failed read or approval is tried again.
func TestApproveByRules(t *testing.T) {
	fx := setup(t, "[team]\norchestrator = 1\n")
	c := &cluster{}
	for _, n := range []string{"good", "bad"} {
		c.set(n, func(l *coxswain.Loop) { l.Phase = "AwaitingApproval"; l.PlanAttempt = 1 })
	}
	fx.w.Loops, fx.w.Approve = c.list, "rules" // no approval alerts
	fail := errors.New("the plan pod is Pending")
	fx.w.CheckPlan = func(l coxswain.Loop) (string, string, error) {
		if l.Name == "bad" {
			return "the plan changes protected path \"go.sum\"", "", nil
		}
		return "", "", nil
	}
	var asked, approved []string
	fx.w.ApproveLoop = func(l coxswain.Loop) error {
		asked = append(asked, l.Name)
		if fail == nil {
			approved = append(approved, l.Name)
		}
		return fail
	}
	if r := fx.tick(); r.ApproveErr != "good: the plan pod is Pending" || len(r.PlansApproved) != 0 {
		t.Fatalf("%q %v", r.ApproveErr, r.PlansApproved)
	}
	fail = nil
	for range 3 {
		fx.clk.Add(time.Minute)
		fx.tick()
	}
	if len(asked) != 2 || len(approved) != 1 || approved[0] != "good" {
		t.Fatalf("asked %v, approved %v", asked, approved)
	}
	if ms := human(fx, "loop bad: plan stopped by a rule"); len(ms) != 1 || !strings.Contains(ms[0].Body, "go.sum") {
		t.Fatalf("the stopped plan: %+v", ms)
	}
	if ms := human(fx, "loop good"); len(ms) != 0 {
		t.Fatalf("mail about an approved plan: %+v", ms)
	}
	c.set("good", func(l *coxswain.Loop) { l.PlanAttempt = 2 })
	fx.clk.Add(time.Minute)
	if r := fx.tick(); len(r.PlansApproved) != 1 || len(approved) != 2 {
		t.Fatalf("a new attempt: %v %v", r.PlansApproved, approved)
	}
	c.set("good", func(l *coxswain.Loop) { l.PlanAttempt = 3 })
	fx.w.Approve = "human"
	fx.clk.Add(time.Minute)
	if fx.tick(); len(approved) != 2 {
		t.Fatal("approved with approve = human")
	}
}

// D262: the human hears once that pushing fails, and the pass goes on.
func TestPushFailureMail(t *testing.T) {
	fx := setup(t, "[team]\norchestrator = 1\n")
	told := false
	fx.w.Push = func() (string, bool, error) { was := told; told = true; return "", was, errors.New("rejected") }
	for range 3 {
		if r := fx.tick(); r.PushFailed != "rejected" {
			t.Fatalf("%q", r.PushFailed)
		}
	}
	if ms := human(fx, "couldn't push"); len(ms) != 1 {
		t.Fatalf("%d mails", len(ms))
	}
}

// D266: with aw assigning, nobody is asked to assign a task that is held behind one still moving, such as
// one approved and not merged yet. Once nothing moves, the managers hear of the free builder, once.
func TestFreeWhileAwAssigns(t *testing.T) {
	for _, on := range []bool{true, false} {
		fx := freeFixture(t)
		mine, other := fx.task("T-1", task.InReview, "builder-1", 0), fx.task("T-2", task.InProgress, "builder-2", 0)
		fx.setTasks(mine, other, fx.task("T-3", task.New, "", 0))
		if on {
			fx.w.Assign = func([]*task.Task) ([]string, error) { return nil, nil } // T-3 is held
		}
		told := func() int { return len(fx.tick().Free) }
		told()
		mine.State = task.Approved
		if n := told(); (n == 0) != on {
			t.Errorf("assigning %v, approved: told of %d", on, n)
		}
		mine.State = task.Accepted
		if n := told(); n != 0 {
			t.Errorf("assigning %v, T-2 still moves: told of %d", on, n)
		}
		other.State = task.Blocked
		if n := told(); n == 0 {
			t.Errorf("assigning %v: nothing moves, and nobody is told", on)
		}
		if n := told(); n != 0 {
			t.Errorf("assigning %v: told again", on)
		}
	}
}
