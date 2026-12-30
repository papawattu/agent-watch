package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent-watch/internal/mail"
	"agent-watch/internal/task"
	"agent-watch/internal/watch"
)

// D261: with [auto] assign = "rules" the watcher gives each builder a ready task, mails it as aw task
// assign does, and holds those that come after unmerged work. Off, which is the default, it does nothing.
func TestAssignReady(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	p := e.project()
	d := e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "")
	if p.Config.Auto.Assign != "human" || p.watcher(d).Assign != nil {
		t.Fatalf("on by default: %q", p.Config.Auto.Assign)
	}
	if err := os.WriteFile(filepath.Join(e.root, "PLAN.md"), []byte("# P\n\n## Slices\n\n### S1. One\n\n### S2. Two. Needs **S1**\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, x := range []task.Task{{Title: "one", Spec: "PLAN.md#s1"}, {Title: "two", Spec: "PLAN.md#s2"}, {Title: "three", After: []string{"T-1"}}, {Title: "four"}, {Title: "five"}} {
		n, err := p.Tasks.New(task.Human, x)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, n.ID)
	}
	all, err := p.Tasks.List()
	if err != nil {
		t.Fatal(err)
	}
	p.Config.Auto.Assign = "rules"
	w := p.watcher(d)
	if w.Assign == nil || w.RefillMin != 0 {
		t.Fatalf("assign = rules: %v, and auto mode's refill is %d", w.Assign != nil, w.RefillMin)
	}
	got, err := w.Assign(all)
	if err != nil || strings.Join(got, ", ") != "T-1 builder-1, T-4 builder-2" {
		t.Fatalf("%v %v", got, err)
	}
	one, _ := p.Tasks.Get(ids[0])
	if one.State != task.Assigned || one.Owner != "builder-1" || one.Reviewer != "reviewer" || one.History[1].By != mail.Watcher {
		t.Fatalf("%+v", one)
	}
	msgs, err := p.Store.List("builder-1", true)
	if err != nil || len(msgs) != 1 || msgs[0].Message.Kind != "task" || msgs[0].Message.Task != "T-1" {
		t.Fatalf("mail: %v %v", msgs, err)
	}
	// the list is old now: nothing is taken from its owner
	if got, err := w.Assign(all); err != nil || len(got) != 0 {
		t.Fatalf("again, with the old list: %v %v", got, err)
	}
	if one, _ := p.Tasks.Get(ids[0]); len(one.History) != 2 {
		t.Fatalf("assigned twice: %+v", one.History)
	}
}

func TestAssignReport(t *testing.T) {
	var b bytes.Buffer
	printReport(&b, watch.Report{Assigned: []string{"T-1 builder-1"}, AssignErr: "no"})
	if got := b.String(); got != "assigned T-1 to builder-1\ncouldn't assign ready tasks: no\n" {
		t.Fatalf("%q", got)
	}
}

// D261: aw task next shows the same answer and changes nothing; --after is set, shown and cleared.
func TestTaskNext(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	if out := e.run("", "task", "next"); !strings.Contains(out, "no new tasks") {
		t.Fatal(out)
	}
	e.run("", "task", "new", "-s", "one")
	e.run("", "task", "new", "-s", "two", "--after", "T-1")
	e.fails("", "T-9", "task", "new", "-s", "three", "--after", "T-1,T-9")
	out := e.run("", "task", "next")
	for _, want := range []string{"T-1  one    builder-1  -", "T-2  two    -          needs T-1 (new)", "Nothing is assigned by itself"} {
		if !strings.Contains(out, want) {
			t.Fatalf("no %q in:\n%s", want, out)
		}
	}
	if out := e.run("", "task", "show", "T-1"); !strings.Contains(out, "State: new") {
		t.Fatalf("aw task next changed the board:\n%s", out)
	}
	if out := e.run("", "task", "show", "T-2"); !strings.Contains(out, "After: T-1\n") {
		t.Fatal(out)
	}
	e.fails("", "comes after", "task", "amend", "T-1", "--after", "T-2")
	e.fails("builder-1", "task.manage", "task", "amend", "T-2", "--after", "none")
	if out := e.run("", "task", "amend", "T-2", "--after", "none", "--priority", "urgent"); out != "T-2 comes after nothing; T-2 is now urgent\n" {
		t.Fatalf("%q", out)
	}
	if out := e.run("", "task", "next"); !strings.Contains(out, "T-2  two    builder-1  -\nT-1  one    builder-2  -") {
		t.Fatal(out)
	}
}
