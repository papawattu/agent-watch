package task

import (
	"strings"
	"testing"
)

// D261: what a task comes after exists, and no task comes after itself by any way round.
func TestAfter(t *testing.T) {
	b := &Board{Dir: t.TempDir()}
	for range 3 {
		if _, err := b.New(Human, Task{Title: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	four, err := b.New(Human, Task{Title: "x", After: []string{"T-1", "T-1"}})
	if err != nil || strings.Join(four.After, " ") != "T-1" {
		t.Fatalf("%v %v", four, err)
	}
	if _, err := b.New(Human, Task{Title: "x", After: []string{"T-9"}}); err == nil {
		t.Error("came after a task that doesn't exist")
	}
	if ts, _ := b.List(); len(ts) != 4 {
		t.Errorf("a refused task was made: %d tasks", len(ts))
	}
	if _, err := b.SetAfter(Human, "T-2", []string{"T-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.SetAfter(Human, "T-3", []string{"T-2"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"T-1", "T-2", "T-3"} {
		if _, err := b.SetAfter(Human, "T-1", []string{id}); err == nil {
			t.Errorf("T-1 came after %s, which comes after it", id)
		}
	}
	got, err := b.SetAfter(Human, "T-3", nil)
	if err != nil || len(got.After) != 0 || got.State != New {
		t.Fatalf("clearing: %+v %v", got, err)
	}
}
