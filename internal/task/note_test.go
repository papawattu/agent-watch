package task

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
)

// D234: a note goes in the task's file and changes nothing else: not the state, not when the task
// last changed, not what it waits for, and none of its history.
func TestNote(t *testing.T) {
	b := newBoard(t)
	k := mustNew(t, b, "x")
	k, _ = b.Wait("orchestrator", k.ID, "T-9 merged")
	got, err := b.Note("orchestrator", k.ID, "  half of it is there\n")
	if err != nil {
		t.Fatal(err)
	}
	again, err := b.Get(k.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range []*Task{got, again} {
		if len(g.Notes) != 1 || g.Notes[0].Note != "half of it is there" || g.Notes[0].By != "orchestrator" || g.Notes[0].At.IsZero() {
			t.Fatalf("notes: %+v", g.Notes)
		}
		if g.State != k.State || !g.Updated.Equal(k.Updated) || len(g.History) != len(k.History) || g.Waiting() != "T-9 merged" {
			t.Fatalf("the note moved something: %+v, was %+v", g, k)
		}
	}
	if moved, err := b.Assign("orchestrator", k.ID, "builder-1", ""); err != nil || len(moved.Notes) != 1 {
		t.Fatalf("a move lost the note: %+v %v", moved, err)
	}
}

// D234: the text is kept as written, but for control characters, which a terminal would obey.
func TestNoteText(t *testing.T) {
	b := newBoard(t)
	id := mustNew(t, b, "x").ID
	for _, empty := range []string{"", "  ", "\n\t\n", "\x1b\x07"} {
		_, err := b.Note(Human, id, empty)
		wantErr(t, err, "empty")
	}
	for in, want := range map[string]string{
		"one\ntwo":                     "one\ntwo",
		"one\r\n\r\ntwo\r\n":           "one\n\ntwo",
		"a\n---\nid: T-9\n---\nb":      "a\n---\nid: T-9\n---\nb",
		"key: [value  \n\tindented\n ": "key: [value  \n\tindented",
		"\x1b[31mred\x1b[0m\x07 text":  "red text",
		"bad \xff byte":                "bad \xef\xbf\xbd byte",
		"é 日本 🙂":                       "é 日本 🙂",
	} {
		if _, err := b.Note(Human, id, in); err != nil {
			t.Fatalf("%q: %v", in, err)
		}
		k, err := b.Get(id)
		if err != nil {
			t.Fatalf("%q broke the file: %v", in, err)
		}
		if got := k.Notes[len(k.Notes)-1].Note; got != want || k.Body != "do it\n" {
			t.Errorf("%q: got %q, want %q (body %q)", in, got, want, k.Body)
		}
	}
}

// D234: who may write a note: whoever has, reviews or handles the task, and the human.
func TestNotePermissions(t *testing.T) {
	b := newBoard(t)
	caps := map[string]string{"orch": "task.manage", "ops": "merge", "tester": "qa", "po": "accept", "rev-2": "review", "coach": "task.report"}
	b.Can = func(agent, capability string) bool { return caps[agent] == capability }
	id := mustNew(t, b, "x").ID
	b.Assign("orch", id, "builder-1", "rev-1")
	for _, by := range []string{Human, "builder-1", "rev-1", "orch", "ops", "tester", "po"} {
		if _, err := b.Note(by, id, "hello"); err != nil {
			t.Errorf("%s: %v", by, err)
		}
	}
	for _, by := range []string{"builder-2", "rev-2", "coach", ""} {
		_, err := b.Note(by, id, "hello")
		wantErr(t, err, "owner", "reviewer")
	}
	if k, _ := b.Get(id); len(k.Notes) != 7 {
		t.Errorf("%d notes, want 7", len(k.Notes))
	}
	free := mustNew(t, b, "no owner").ID
	_, err := b.Note("", free, "hello") // nobody is the owner of a task without one
	wantErr(t, err, "owner")

	b.Close(Human, id, "")
	_, err = b.Note(Human, id, "too late")
	wantErr(t, err, "finished")
	_, err = b.Note(Human, "T-99", "x")
	wantErr(t, err, "not found")
}

// D234: notes written at once, with moves in between, are all kept.
func TestConcurrentNotes(t *testing.T) {
	b := newBoard(t)
	id := mustNew(t, b, "x").ID
	var wg sync.WaitGroup
	for i := range 30 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var err error
			if i%3 == 0 {
				_, err = b.Assign("o", id, fmt.Sprintf("builder-%d", i), "")
			} else {
				_, err = b.Note(Human, id, fmt.Sprintf("note %d", i))
			}
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	k, err := b.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, n := range k.Notes {
		seen[n.Note] = true
	}
	if len(k.Notes) != 20 || len(seen) != 20 || len(k.History) != 11 {
		t.Fatalf("%d notes, %d different, %d events", len(k.Notes), len(seen), len(k.History))
	}
}

// D234: Since has the notes among the events, in the order they were written, after what was seen
// of each.
func TestSince(t *testing.T) {
	b := newBoard(t)
	id := mustNew(t, b, "x").ID
	b.Note(Human, id, "first")
	b.Assign("o", id, "builder-1", "")
	b.Note(Human, id, "second")
	b.Note(Human, id, "third")
	k, _ := b.Start("builder-1", id, nil)
	words := func(es []Event) string {
		var out []string
		for _, e := range es {
			if e.IsNote() {
				out = append(out, e.Note)
			} else {
				out = append(out, e.To)
			}
		}
		return strings.Join(out, " ")
	}
	if got := words(k.Since(0, 0)); got != "new first assigned second third in-progress" {
		t.Errorf("all: %s", got)
	}
	if got := words(k.Since(2, 1)); got != "second third in-progress" {
		t.Errorf("part: %s", got)
	}
	if got := words(k.Since(99, 99)); got != "" {
		t.Errorf("past the end: %s", got)
	}
}

// D234: readers share a parsed task, so one that changes its notes must not change another's.
func TestNotesNotShared(t *testing.T) {
	b := newBoard(t)
	id := mustNew(t, b, "x").ID
	if raw, _ := os.ReadFile(b.path(id)); strings.Contains(string(raw), "notes:") {
		t.Error("a task without notes has the field")
	}
	b.Note(Human, id, "mine")
	b.Get(id)
	k, _ := b.Get(id)
	k.Notes[0].Note = "changed"
	if again, _ := b.Get(id); again.Notes[0].Note != "mine" {
		t.Error("the cache was changed")
	}
}
