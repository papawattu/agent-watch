package mail

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func rolling(t *testing.T, s *Store, topic, body string, to ...string) *Message {
	t.Helper()
	m, err := s.Send(&Message{From: Watcher, To: to, Subject: body, Kind: "status", Topic: topic, Body: body})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func inBox(t *testing.T, s *Store, box string) string {
	t.Helper()
	es, err := s.List(box, false)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Message.Subject)
	}
	return strings.Join(out, ",")
}

// D235: a message with a topic replaces the unread one its sender sent before with the same topic,
// in each inbox on its own. One that was read, flagged or answered stays.
func TestTopicReplacesUnread(t *testing.T) {
	s := newTestStore(t)
	rolling(t, s, "task:T-1", "a1", "orchestrator", "builder-1")
	rolling(t, s, "task:T-2", "b1", "orchestrator")
	send(t, s, "builder-1", "orchestrator", "mail")
	if _, err := s.Send(&Message{From: "builder-1", To: []string{"orchestrator"}, Subject: "other sender", Topic: "task:T-1", Body: "x"}); err != nil {
		t.Fatal(err)
	}
	rolling(t, s, "task:T-1", "a2", "orchestrator")
	if got := inBox(t, s, "orchestrator"); got != "b1,mail,other sender,a2" {
		t.Fatalf("orchestrator: %s", got)
	}
	if got := inBox(t, s, "builder-1"); got != "a1" {
		t.Fatalf("a box the newer one didn't go to: %s", got)
	}
	if n := len(files(t, filepath.Join(s.Root, Watcher, "sent"))); n != 3 {
		t.Fatalf("the sender keeps every copy: %d", n)
	}
	for _, keep := range []func(id string) error{
		func(id string) error { _, err := s.Read("human", id); return err },
		func(id string) error { _, err := s.SetFlag("human", id, 'F', true); return err },
		func(id string) error { _, err := s.SetFlag("human", id, 'R', true); return err },
	} {
		if err := keep(rolling(t, s, "x", "kept", "human").ID); err != nil {
			t.Fatal(err)
		}
	}
	rolling(t, s, "x", "last", "human")
	if got := inBox(t, s, "human"); got != "kept,kept,kept,last" {
		t.Fatalf("human: %s", got)
	}
}

// D235: whoever was told of a message by its ID and finds it replaced reads the newer one.
func TestReadReplaced(t *testing.T) {
	s := newTestStore(t)
	a := rolling(t, s, "x", "a", "human")
	rolling(t, s, "x", "b", "human")
	c := rolling(t, s, "x", "c", "human")
	e, err := s.Read("human", a.ID)
	if err != nil || e.Message.ID != c.ID || !e.Seen {
		t.Fatalf("%+v %v", e.Message, err)
	}
	if es, _ := s.List("human", true); len(es) != 0 {
		t.Fatalf("%d unread after reading it", len(es))
	}
	// Nothing replaced a message its reader deleted.
	d := send(t, s, "builder-1", "human", "plain")
	send(t, s, "builder-1", "human", "a later one, with no topic either")
	for _, id := range []string{c.ID, d.ID} {
		if err := s.Delete("human", id); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Read("human", id); err != ErrNotFound {
			t.Fatalf("a deleted message: %v", err)
		}
	}
}

// D235: reading and replacing race for one rename, and whoever is second gives way.
func TestReplaceRace(t *testing.T) {
	s := newTestStore(t)
	m := rolling(t, s, "x", "a", "human")
	es, err := s.List("human", true) // the watcher has listed it
	if err != nil || len(es) != 1 {
		t.Fatal(len(es), err)
	}
	if _, err := s.Read("human", m.ID); err != nil { // and it is read before it is retired
		t.Fatal(err)
	}
	if err := s.retire("human", es[0]); err != nil {
		t.Fatal(err)
	}
	if e, err := s.Get("human", m.ID); err != nil || !e.Seen {
		t.Fatalf("a message read first was touched: %+v %v", e, err)
	}
	if fs, _ := os.ReadDir(filepath.Join(s.Root, "human", "trash")); len(fs) != 0 {
		t.Fatalf("%d in trash", len(fs))
	}

	// The other way round, with a reader that never stops: no error, and no message half there.
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := &Store{Root: s.Root, Now: s.Now}
			for {
				select {
				case <-stop:
					return
				default:
				}
				if _, err := r.Read("human", "latest"); err != nil {
					t.Errorf("reading: %v", err)
					return
				}
				if _, err := r.List("human", true); err != nil {
					t.Errorf("listing: %v", err)
					return
				}
			}
		}()
	}
	for range 200 {
		rolling(t, s, "x", "again", "human")
	}
	close(stop)
	wg.Wait()
}

// T-50 (D253): a message can have several topics. It replaces what shares one with it.
func TestSeveralTopics(t *testing.T) {
	s := newTestStore(t)
	a := rolling(t, s, "stale task:T-1 task:T-2", "a", "human")
	rolling(t, s, "task:T-3", "b", "human")
	rolling(t, s, "task:T-12", "c", "human")
	if got := inBox(t, s, "human"); got != "a,b,c" {
		t.Fatalf("no topic shared: %s", got)
	}
	d := rolling(t, s, "task:T-2", "d", "human")
	if got := inBox(t, s, "human"); got != "b,c,d" {
		t.Fatalf("one shared: %s", got)
	}
	if e, err := s.Read("human", a.ID); err != nil || e.Message.ID != d.ID {
		t.Fatalf("by the old ID: %+v, %v", e.Message, err)
	}
	rolling(t, s, "stale task:T-3 task:T-12", "e", "human")
	if got := inBox(t, s, "human"); got != "d,e" {
		t.Fatalf("two replaced: %s", got)
	}
}
