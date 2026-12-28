package task

import (
	"errors"
	"testing"
)

// D233: a merge that waits for the push is kept in the task's file, through a block, until merged
// is sent or the task is sent back; Unhold forgets that merge only.
func TestHold(t *testing.T) {
	b := &Board{Dir: t.TempDir()}
	k, err := b.New(Human, Task{Title: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Hold("devops", k.ID, Merge{Head: "abc"}); err == nil {
		t.Fatal("held the merge of a new task")
	}
	send := func(by, kind string) error { return b.OnMail(by, k.ID, kind, "", func() error { return nil }) }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	hold := func(want bool) {
		t.Helper()
		k, err := b.Get(k.ID)
		must(err)
		if m := k.NotPushed(); (m != nil) != want || want && (m.Head != "abc" || m.By != "devops" || m.At.IsZero()) {
			t.Fatalf("%s: %+v", k.State, m)
		}
		if got := k.StateWord() == "merged, not pushed"; got != (want && k.State == Approved) {
			t.Fatalf("%s shows as %s", k.State, k.StateWord())
		}
	}
	_, err = b.Assign(Human, k.ID, "builder", "")
	must(err)
	must(send("builder", "review-request"))
	must(send("reviewer", "approved"))
	hold(false)
	_, err = b.Hold("devops", k.ID, Merge{Head: "abc"})
	must(err)
	hold(true)
	_, err = b.Block(Human, k.ID, "")
	must(err)
	hold(true)
	_, err = b.Unblock(Human, k.ID)
	must(err)
	_, err = b.Unhold("watcher", k.ID, "other", "gone")
	must(err)
	hold(true)
	no := errors.New("not pushed")
	b.MayAnnounce = func(m *Merge) error { return no }
	if err := send("devops", "merged"); !errors.Is(err, no) {
		t.Fatalf("merged before the push: %v", err)
	}
	hold(true)
	_, err = b.Unhold("watcher", k.ID, "abc", "gone")
	must(err)
	hold(false)
	_, err = b.Hold("devops", k.ID, Merge{Head: "abc"})
	must(err)
	must(send("devops", "changes-requested"))
	hold(false)
	must(send("builder", "review-request"))
	must(send("reviewer", "approved"))
	_, err = b.Hold("devops", k.ID, Merge{Head: "abc"})
	must(err)
	b.MayAnnounce = func(m *Merge) error { return nil }
	must(send("devops", "merged"))
	hold(false)
}
