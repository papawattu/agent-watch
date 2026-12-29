package mail

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// T-44: the Lister gives what Recent gives, after every change at once, and lists an unchanged
// mailbox only once.
func TestLister(t *testing.T) {
	s := &Store{Root: t.TempDir(), Directory: Directory{Agents: []AgentInfo{{Name: "qa", Persona: "qa"}}}}
	l := &Lister{}
	age := func() { // as if the last change was long ago
		old := time.Now().Add(-time.Hour)
		for _, d := range []string{"new", "cur"} {
			os.Chtimes(filepath.Join(s.Root, "qa", d), old, old)
		}
	}
	check := func(what string, limit int) []Entry {
		t.Helper()
		want, wantOlder, err := s.Recent("qa", limit)
		if err != nil {
			t.Fatal(err)
		}
		got, older, err := l.Recent(s, "qa", limit)
		if err != nil || older != wantOlder || len(got) != len(want) {
			t.Fatalf("%s: %d entries, %+v, %v; want %d, %+v", what, len(got), older, err, len(want), wantOlder)
		}
		for i := range got {
			if got[i].Path() != want[i].Path() || got[i].Seen != want[i].Seen || got[i].Flagged != want[i].Flagged {
				t.Fatalf("%s: entry %d is %+v, want %+v", what, i, got[i], want[i])
			}
		}
		return got
	}
	check("no mailbox yet", 10)
	for range 3 {
		if _, err := s.Send(&Message{From: "human", To: []string{"qa"}, Subject: "x", Kind: "status"}); err != nil {
			t.Fatal(err)
		}
		check("sent", 10)
	}
	age()
	a, b := check("unchanged", 10), check("unchanged", 10)
	if &a[0] != &b[0] {
		t.Error("an unchanged mailbox was listed again")
	}
	if _, err := s.Send(&Message{From: "human", To: []string{"qa"}, Subject: "x", Kind: "status"}); err != nil {
		t.Fatal(err)
	}
	if es := check("one more", 10); len(es) != 4 {
		t.Errorf("%d entries after a 4th message", len(es))
	}
	check("another limit", 2)
	check("all", 0)
	for _, change := range []struct {
		what string
		do   func(id string) error
	}{
		{"read", func(id string) error { _, err := s.Read("qa", id); return err }},
		{"flagged", func(id string) error { _, err := s.SetFlag("qa", id, 'F', true); return err }},
		{"deleted", func(id string) error { return s.Delete("qa", id) }},
	} {
		age()
		es := check("before "+change.what, 10)
		if err := change.do(es[0].Message.ID); err != nil {
			t.Fatal(change.what, err)
		}
		check(change.what, 10)
	}
}
