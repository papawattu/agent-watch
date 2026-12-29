package task

import (
	"os"
	"reflect"
	"testing"
	"time"
)

// T-44: the Lister gives what List gives, after every change at once, and reads an unchanged task once.
func TestLister(t *testing.T) {
	b := &Board{Dir: t.TempDir(), Now: time.Now}
	l := &Lister{}
	check := func(what string) []*Task {
		t.Helper()
		want, err := b.List()
		if err != nil {
			t.Fatal(err)
		}
		got, err := l.List(b)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: %+v, %v; want %+v", what, got, err, want)
		}
		return got
	}
	check("no tasks")
	for range 2 {
		if _, err := b.New("human", Task{Title: "x"}); err != nil {
			t.Fatal(err)
		}
		check("a new task")
	}
	old := time.Now().Add(-time.Hour)
	for _, id := range []string{"T-1", "T-2"} {
		os.Chtimes(b.path(id), old, old)
	}
	was := check("unchanged")
	if is := check("unchanged"); is[0] != was[0] || is[1] != was[1] {
		t.Error("an unchanged task was read again")
	}
	if _, err := b.Block("human", "T-2", "wait"); err != nil {
		t.Fatal(err)
	}
	if is := check("blocked"); is[0] != was[0] || is[1] == was[1] {
		t.Error("a change of T-2 must read T-2 again, and nothing else")
	}
	os.Remove(b.path("T-1"))
	check("removed")
}
