package task

import (
	"errors"
	"strings"
	"testing"
)

// T-38 (D244): where an unblock goes, as the dialog says it, is where Unblock goes.
func TestUnblocksTo(t *testing.T) {
	b := newBoard(t)
	parent := mustNew(t, b, "Parent")
	bug := mustNew(t, b, "Bug")
	set := func(id string, f func(*Task)) {
		t.Helper()
		if _, err := b.update(id, func(k *Task) error { f(k); b.record(k, Human, k.State, "test"); return nil }, nil); err != nil {
			t.Fatal(err)
		}
	}
	state := func(id string) (string, bool) {
		k, err := b.Get(id)
		if err != nil {
			return "", false
		}
		return k.State, true
	}
	for _, c := range []struct {
		name, from, bugState string
		bugs                 []string
		want                 string
	}{
		{"where it was", InReview, New, nil, InReview},
		{"nowhere known", "", New, nil, New},
		{"bug open", QAFailed, InProgress, []string{bug.ID}, QAFailed},
		{"bug merged", QAFailed, InQA, []string{bug.ID}, InQA},
		{"bug gone", QAFailed, InQA, []string{bug.ID, "T-99"}, QAFailed},
		{"no bugs", QAFailed, InQA, nil, QAFailed},
		{"not from qa-failed", InReview, InQA, []string{bug.ID}, InReview},
	} {
		set(bug.ID, func(k *Task) { k.State = c.bugState })
		set(parent.ID, func(k *Task) { k.State, k.BlockedFrom, k.Bugs = Blocked, c.from, c.bugs })
		k, _ := b.Get(parent.ID)
		if got := k.UnblocksTo(state); got != c.want {
			t.Errorf("%s: UnblocksTo %q, want %q", c.name, got, c.want)
		}
		if k, err := b.Unblock(Human, parent.ID); err != nil || k.State != c.want {
			t.Errorf("%s: Unblock: %v, %v, want %q", c.name, k, err, c.want)
		}
	}
}

// T-38 (D244): who blocked it, and why, survive a wait and an amendment after it.
func TestBlockedBy(t *testing.T) {
	b := newBoard(t)
	k := mustNew(t, b, "A")
	if _, _, ok := k.BlockedBy(); ok {
		t.Fatal("never blocked")
	}
	b.Block("builder-1", k.ID, "old")
	b.Unblock(Human, k.ID)
	b.Block("builder-2", k.ID, "needs: a key")
	b.Wait(Human, k.ID, "the key")
	k, _ = b.Amend(Human, k.ID, "more")
	if e, why, ok := k.BlockedBy(); !ok || e.By != "builder-2" || why != "needs: a key" || !e.At.Equal(k.History[3].At) {
		t.Fatalf("%+v %q %v", e, why, ok)
	}
	b.Unblock(Human, k.ID)
	k, _ = b.Block(Human, k.ID, "")
	if e, why, ok := k.BlockedBy(); !ok || e.By != Human || why != "" {
		t.Fatalf("no reason: %+v %q %v", e, why, ok)
	}
}

// T-38 (D244): a check of If refuses every change, and is asked under the lock.
func TestIf(t *testing.T) {
	b := newBoard(t)
	k := mustNew(t, b, "A")
	k, _ = b.Block(Human, k.ID, "x")
	seen := len(k.History)
	if err := k.StillBlocked(seen); err != nil {
		t.Fatal(err)
	}
	if err := k.StillBlocked(seen - 1); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("changed since: %v", err)
	}
	no := errors.New("no")
	refuse := b.If(func(*Task) error { return no })
	for name, f := range map[string]func() error{
		"unblock": func() error { _, err := refuse.Unblock(Human, k.ID); return err },
		"amend":   func() error { _, err := refuse.Amend(Human, k.ID, "x"); return err },
		"assign":  func() error { _, err := refuse.Assign(Human, k.ID, "builder-1", ""); return err },
		"wait":    func() error { _, err := refuse.Wait(Human, k.ID, "x"); return err },
		"close":   func() error { _, err := refuse.Close(Human, k.ID, "x"); return err },
	} {
		if err := f(); !errors.Is(err, no) || !strings.HasPrefix(err.Error(), k.ID+": ") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if k, _ = b.Get(k.ID); len(k.History) != seen {
		t.Fatalf("refused, but changed: %+v", k.History)
	}
	k, err := b.If(func(k *Task) error { return k.StillBlocked(seen) }).Unblock(Human, k.ID)
	if err != nil || k.State != New {
		t.Fatalf("%v %v", k, err)
	}
	if err := k.StillBlocked(len(k.History)); err == nil || !strings.Contains(err.Error(), "not blocked (it is new)") {
		t.Fatalf("not blocked: %v", err)
	}
}
