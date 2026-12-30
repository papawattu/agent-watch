package assign

import (
	"strings"
	"testing"
	"time"

	"agent-watch/internal/plan"
	"agent-watch/internal/task"
)

const planText = `# Beta

## Slices

### S1. First

### S2. Second. Needs **S1**

### S3. Third. Needs **S1, S2**

### S4. Needs a decision. Needs **D59**

### S5. Gone. DROPPED

### S6. After a dropped one. Needs **S5**
`

func mk(id, state, owner, spec string, after ...string) *task.Task {
	return &task.Task{ID: id, Title: id, State: state, Owner: owner, Spec: spec, After: after}
}

func next(tasks []*task.Task, bs ...Builder) map[string]string {
	pl := plan.Parse("PLAN-BETA.md", []byte(planText))
	pl.Name = "PLAN-BETA"
	out := map[string]string{}
	for _, r := range Next(tasks, []*plan.Plan{pl}, bs, 0) {
		out[r.Task.ID] = r.Owner + "|" + r.Why
	}
	return out
}

// D261: a task is ready when everything it comes after is merged, by --after or by its plan's Needs.
func TestHeld(t *testing.T) {
	b := Builder{"b", 9}
	closed := func(from string) *task.Task {
		x := mk("T-1", task.Closed, "b", "PLAN-BETA.md#s1")
		x.History = []task.Event{{From: from, To: task.Closed}}
		return x
	}
	unpushed := mk("T-1", task.Approved, "x", "PLAN-BETA.md#s1")
	unpushed.Unpushed = &task.Merge{Head: "abc"}
	for name, c := range map[string]struct {
		tasks []*task.Task
		want  string // the end of T-2's row
	}{
		"nothing to wait for":     {[]*task.Task{mk("T-2", task.New, "", "")}, "b|"},
		"after, not merged":       {[]*task.Task{mk("T-1", task.Approved, "x", ""), mk("T-2", task.New, "", "", "T-1")}, "|needs T-1 (approved)"},
		"after, merged":           {[]*task.Task{mk("T-1", task.InQA, "x", ""), mk("T-2", task.New, "", "", "T-1")}, "b|"},
		"after, failed QA":        {[]*task.Task{mk("T-1", task.QAFailed, "x", ""), mk("T-2", task.New, "", "", "T-1")}, "|needs T-1 (qa-failed)"},
		"after, gone":             {[]*task.Task{mk("T-2", task.New, "", "", "T-1")}, "|needs T-1, which is gone"},
		"slice, accepted":         {[]*task.Task{mk("T-1", task.Accepted, "x", "PLAN-BETA.md#s1"), mk("T-2", task.New, "", "PLAN-BETA.md#s2")}, "b|"},
		"slice, in progress":      {[]*task.Task{mk("T-1", task.InProgress, "x", "PLAN-BETA.md#s1"), mk("T-2", task.New, "", "PLAN-BETA.md#S2")}, "|needs T-1 (in-progress)"},
		"slice, no task":          {[]*task.Task{mk("T-2", task.New, "", "PLAN-BETA.md#s2")}, "|needs S1, which has no task"},
		"slice, merged, unpushed": {[]*task.Task{unpushed, mk("T-2", task.New, "", "PLAN-BETA.md#s2")}, "|needs T-1 (merged, not pushed)"},
		"closed after its merge":  {[]*task.Task{closed(task.InQA), mk("T-2", task.New, "", "PLAN-BETA.md#s2")}, "b|"},
		"closed unfinished":       {[]*task.Task{closed(task.InProgress), mk("T-2", task.New, "", "PLAN-BETA.md#s2")}, "|needs T-1 (closed)"},
		"two needs":               {[]*task.Task{mk("T-1", task.New, "x", "PLAN-BETA.md#s1"), mk("T-2", task.New, "", "PLAN-BETA.md#s3")}, "|needs T-1 (new); S2, which has no task"},
		"after and slice agree":   {[]*task.Task{mk("T-1", task.New, "x", "PLAN-BETA.md#s1"), mk("T-2", task.New, "", "PLAN-BETA.md#s2", "T-1")}, "|needs T-1 (new)"},
		"a decision":              {[]*task.Task{mk("T-2", task.New, "", "PLAN-BETA.md#s4")}, "|needs D59, which isn't a slice of PLAN-BETA"},
		"a dropped slice":         {[]*task.Task{mk("T-2", task.New, "", "PLAN-BETA.md#s6")}, "b|"},
		"another spec":            {[]*task.Task{mk("T-2", task.New, "", "docs/other.md#s2")}, "b|"},
	} {
		if got := next(c.tasks, b)["T-2"]; got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestWaitingIsHeld(t *testing.T) {
	dir := t.TempDir()
	b := &task.Board{Dir: dir}
	x, err := b.New(task.Human, task.Task{Title: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if x, err = b.Wait(task.Human, x.ID, "the vendor"); err != nil {
		t.Fatal(err)
	}
	if got := next([]*task.Task{x}, Builder{"b", 1})[x.ID]; got != "|waits for the vendor" {
		t.Fatal(got)
	}
}

// D261: urgent first, then the oldest; a builder's room is its limit less what it has under way.
func TestRoomAndOrder(t *testing.T) {
	at := func(id, pri string, min int) *task.Task {
		x := mk(id, task.New, "", "")
		x.Priority, x.Created = pri, time.Unix(0, 0).Add(time.Duration(min)*time.Minute)
		return x
	}
	tasks := []*task.Task{at("T-1", "", 5), at("T-2", "", 1), at("T-3", task.Urgent, 9), at("T-4", task.Low, 0)}
	rows := Next(tasks, nil, []Builder{{"a", 1}, {"b", 2}}, 0)
	var got []string
	for _, r := range rows {
		got = append(got, r.Task.ID+" "+r.Owner+r.Why)
	}
	if want := "T-3 b, T-2 a, T-1 b, T-4 every builder is busy"; strings.Join(got, ", ") != want {
		t.Fatalf("%v, want %s", got, want)
	}
	for state, busy := range map[string]bool{task.Assigned: true, task.InProgress: true, task.InReview: true, task.ChangesRequested: true,
		task.QAFailed: true, task.Blocked: false, task.Approved: false, task.InQA: false, task.Accepted: false} {
		m := next([]*task.Task{mk("T-1", state, "a", ""), mk("T-2", task.New, "", "")}, Builder{"a", 1})
		if (m["T-2"] == "|every builder is busy") != busy {
			t.Errorf("owner's task %s: %q", state, m["T-2"])
		}
		if _, ok := m["T-1"]; ok {
			t.Errorf("%s: an owned task is listed", state)
		}
	}
	if m := next([]*task.Task{mk("T-1", task.New, "", "")}); m["T-1"] != "|the team has no builder" {
		t.Errorf("no builder: %q", m["T-1"])
	}
}

// D262: with max_blocked tasks blocked, the line stops; what held a task anyway is still said.
func TestMaxBlocked(t *testing.T) {
	tasks := []*task.Task{mk("T-1", task.Blocked, "x", ""), mk("T-2", task.Blocked, "x", ""), mk("T-3", task.New, "", ""), mk("T-4", task.New, "", "", "T-1")}
	for limit, stopped := range map[int]bool{0: false, 1: true, 2: true, 3: false} {
		rows := Next(tasks, nil, []Builder{{"a", 1}}, limit)
		if (rows[0].Owner == "") != stopped || strings.Contains(rows[0].Why, "2 tasks are blocked") != stopped {
			t.Errorf("limit %d: %+v", limit, rows[0])
		}
		if rows[1].Why != "needs T-1 (blocked)" {
			t.Errorf("limit %d: %+v", limit, rows[1])
		}
	}
}
