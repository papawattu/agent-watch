package mail

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeClock returns increasing times one second apart, so ordering is deterministic.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(time.Second)
	return c.t
}

func newTestStore(t *testing.T) *Store {
	t.Helper()
	clk := &fakeClock{t: time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)}
	return &Store{Root: t.TempDir(), Now: clk.Now, MaxHops: 3, Directory: testDirectory()}
}

func send(t *testing.T, s *Store, from, to, subject string) *Message {
	t.Helper()
	m, err := s.Send(&Message{From: from, To: []string{to}, Subject: subject, Body: subject + " body\n"})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	return m
}

func files(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	return out
}

// S1
func TestSendDeliversAtomicallyAndKeepsSentCopy(t *testing.T) {
	s := newTestStore(t)
	send(t, s, "qa", "builder-1", "hi")
	if n := len(files(t, filepath.Join(s.Root, "builder-1", "new"))); n != 1 {
		t.Fatalf("new/ has %d files, want 1", n)
	}
	if n := len(files(t, filepath.Join(s.Root, "builder-1", "tmp"))); n != 0 {
		t.Fatalf("tmp/ has %d files, want 0", n)
	}
	if n := len(files(t, filepath.Join(s.Root, "qa", "sent"))); n != 1 {
		t.Fatalf("sent/ has %d files, want 1", n)
	}
}

// S2
func TestSendAssignsIDAndDate(t *testing.T) {
	s := newTestStore(t)
	m := send(t, s, "qa", "builder-1", "hi")
	if m.ID == "" || m.Date.IsZero() || m.Hops != 0 {
		t.Fatalf("store should assign ID/Date and default hops: %+v", m)
	}
	if _, err := s.Send(&Message{ID: "mine", From: "qa", To: []string{"builder-1"}}); err == nil {
		t.Fatal("caller-supplied ID should be rejected")
	}
}

// S3
func TestConcurrentSends(t *testing.T) {
	s := newTestStore(t)
	var wg sync.WaitGroup
	errs := make(chan error, 100)
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, err := s.Send(&Message{From: "qa", To: []string{"builder-1"}, Subject: fmt.Sprint(i)})
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.List("builder-1", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 100 {
		t.Fatalf("got %d messages, want 100", len(got))
	}
	ids := map[string]bool{}
	for _, e := range got {
		ids[e.Message.ID] = true
	}
	if len(ids) != 100 {
		t.Fatalf("got %d distinct IDs, want 100", len(ids))
	}
}

// S4 + S5
func TestListOrderingAndRead(t *testing.T) {
	s := newTestStore(t)
	first := send(t, s, "qa", "builder-1", "first")
	send(t, s, "reviewer", "builder-1", "second")

	all, err := s.List("builder-1", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].Message.Subject != "first" || all[1].Message.Subject != "second" || all[0].Seen {
		t.Fatalf("unexpected list: %+v", all)
	}

	e, err := s.Read("builder-1", first.ID)
	if err != nil || !e.Seen || e.Message.Subject != "first" {
		t.Fatalf("Read: %+v %v", e, err)
	}
	if n := len(files(t, filepath.Join(s.Root, "builder-1", "cur"))); n != 1 {
		t.Fatalf("cur/ has %d files, want 1", n)
	}
	if _, err := s.Read("builder-1", first.ID); err != nil {
		t.Fatalf("second Read: %v", err)
	}

	unread, _ := s.List("builder-1", true)
	if len(unread) != 1 || unread[0].Message.Subject != "second" {
		t.Fatalf("unread filter: %+v", unread)
	}
}

// S6 + S10
func TestGetByPrefixAndLatest(t *testing.T) {
	s := newTestStore(t)
	a := send(t, s, "qa", "builder-1", "a")
	b := send(t, s, "qa", "builder-1", "b")

	if e, err := s.Get("builder-1", a.ID[:len(a.ID)-1]); err != nil || e.Message.ID != a.ID {
		t.Fatalf("prefix get: %+v %v", e, err)
	}
	if _, err := s.Get("builder-1", ""); err == nil {
		t.Fatal("empty prefix should be ambiguous")
	}
	if _, err := s.Get("builder-1", "zzzz"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if e, err := s.Get("builder-1", "latest"); err != nil || e.Message.ID != b.ID {
		t.Fatalf("latest: %+v %v", e, err)
	}
}

// S7
func TestReply(t *testing.T) {
	s := newTestStore(t)
	orig := send(t, s, "orchestrator", "builder-1", "Do T-7")
	r, err := s.Reply("builder-1", orig.ID, Message{Body: "on it\n"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Subject != "Re: Do T-7" || r.InReplyTo != orig.ID || r.Hops != 1 ||
		strings.Join(r.To, ",") != "orchestrator" || r.From != "builder-1" {
		t.Fatalf("reply fields: %+v", r)
	}
	r2, err := s.Reply("orchestrator", r.ID, Message{Body: "thanks\n"})
	if err != nil {
		t.Fatal(err)
	}
	if r2.Subject != "Re: Do T-7" || strings.Join(r2.References, ",") != orig.ID+","+r.ID {
		t.Fatalf("second reply: %+v", r2)
	}
	e, _ := s.Get("builder-1", orig.ID)
	if !e.Replied {
		t.Fatal("original should be flagged replied")
	}
}

// S8
func TestReplyOverMaxHopsGoesToHuman(t *testing.T) {
	s := newTestStore(t) // MaxHops 3
	m := send(t, s, "orchestrator", "builder-1", "ping")
	box := []string{"builder-1", "orchestrator"}
	var last *Message
	var err error
	id := m.ID
	for i := 0; i < 4; i++ {
		last, err = s.Reply(box[i%2], id, Message{Body: "pong\n"})
		if err != nil {
			t.Fatal(err)
		}
		id = last.ID
	}
	if last.Hops != 4 || strings.Join(last.To, ",") != "human" || !strings.Contains(last.Body, "max hops") {
		t.Fatalf("4th reply should be rerouted to human: %+v", last)
	}
	if n := len(files(t, filepath.Join(s.Root, "human", "new"))); n != 1 {
		t.Fatalf("human/new has %d, want 1", n)
	}
}

// S9
func TestThread(t *testing.T) {
	s := newTestStore(t)
	root := send(t, s, "orchestrator", "builder-1", "topic")
	send(t, s, "qa", "builder-1", "unrelated")
	r1, err := s.Reply("builder-1", root.ID, Message{Body: "a\n"})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := s.Reply("orchestrator", r1.ID, Message{Body: "b\n"})
	if err != nil {
		t.Fatal(err)
	}

	th, err := s.Thread("builder-1", r2.ID)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, e := range th {
		ids = append(ids, e.Message.ID)
	}
	if strings.Join(ids, ",") != strings.Join([]string{root.ID, r1.ID, r2.ID}, ",") {
		t.Fatalf("thread ids: %v", ids)
	}
}

// S11 (found in cycle 1 refactor): a message sent to yourself lives in inbox and sent/.
func TestThreadWithSelfAddressedMessage(t *testing.T) {
	s := newTestStore(t)
	m := send(t, s, "qa", "qa", "note to self")
	th, err := s.Thread("qa", m.ID)
	if err != nil || len(th) != 1 {
		t.Fatalf("thread of self-mail: %d entries, err %v", len(th), err)
	}
}

// S12 (test-after, cycle 1 coverage review): mailbox names cannot escape Root.
func TestMailboxNamesCannotEscapeRoot(t *testing.T) {
	s := newTestStore(t)
	for _, bad := range []string{"../etc", "a/b", ".hidden", ""} {
		if _, err := s.List(bad, false); err == nil {
			t.Errorf("List(%q) should fail", bad)
		}
		if _, err := s.Send(&Message{From: bad, To: []string{"qa"}}); err == nil {
			t.Errorf("Send from %q should fail", bad)
		}
	}
}

// refuse returns a policy that refuses mail from `from` to `to`.
func refuse(from, to string) func(string, string) error {
	return func(f, t string) error {
		if f == from && t == to {
			return fmt.Errorf("%s does not accept mail from %s", t, f)
		}
		return nil
	}
}

// W7: a refused recipient fails the whole send; nothing is delivered (also via a group).
func TestPolicyRefusesWholeSend(t *testing.T) {
	s := newTestStore(t)
	s.Policy = refuse("qa", "builder-2")
	for _, to := range [][]string{{"orchestrator", "builder-2"}, {"@builder"}} {
		_, err := s.Send(&Message{From: "qa", To: to, Subject: "x"})
		if err == nil || !strings.Contains(err.Error(), "builder-2") {
			t.Fatalf("send to %v: want refusal naming builder-2, got %v", to, err)
		}
	}
	for _, box := range []string{"orchestrator", "builder-1", "builder-2"} {
		if n := len(files(t, filepath.Join(s.Root, box, "new"))); n != 0 {
			t.Errorf("%s got %d messages, want 0", box, n)
		}
	}
	if n := len(files(t, filepath.Join(s.Root, "qa", "sent"))); n != 0 {
		t.Errorf("refused mail must not be in sent/")
	}
}

// W7b: you can always answer someone who wrote to you.
func TestReplyBypassesPolicy(t *testing.T) {
	s := newTestStore(t)
	s.Policy = refuse("orchestrator", "qa")
	q := send(t, s, "qa", "orchestrator", "question")
	if _, err := s.Reply("orchestrator", q.ID, Message{Body: "answer\n"}); err != nil {
		t.Fatalf("reply should bypass policy: %v", err)
	}
	if _, err := s.Send(&Message{From: "orchestrator", To: []string{"qa"}, Subject: "unprompted"}); err == nil {
		t.Fatal("a fresh message is still subject to policy")
	}
}

// W8: rate limit per sender per minute; one alert to human; human exempt.
func TestRateLimit(t *testing.T) {
	now := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	s := &Store{Root: t.TempDir(), Now: func() time.Time { return now }, Directory: testDirectory(), RateLimit: 3}
	for i := 0; i < 3; i++ {
		if _, err := s.Send(&Message{From: "qa", To: []string{"orchestrator"}, Subject: fmt.Sprint(i)}); err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Second)
	}
	for i := 0; i < 2; i++ {
		if _, err := s.Send(&Message{From: "qa", To: []string{"orchestrator"}, Subject: "over"}); !errors.Is(err, ErrRateLimited) {
			t.Fatalf("over limit: want ErrRateLimited, got %v", err)
		}
	}
	if n := len(files(t, filepath.Join(s.Root, "orchestrator", "new"))); n != 3 {
		t.Fatalf("delivered %d, want 3", n)
	}
	alerts, err := s.List(Human, false)
	if err != nil || len(alerts) != 1 || alerts[0].Message.From != Watcher || !strings.Contains(alerts[0].Message.Body, "qa") {
		t.Fatalf("want exactly one alert to human about qa, got %d %v", len(alerts), err)
	}
	now = now.Add(61 * time.Second)
	if _, err := s.Send(&Message{From: "qa", To: []string{"orchestrator"}, Subject: "later"}); err != nil {
		t.Fatalf("after the window: %v", err)
	}
	for i := 0; i < 10; i++ {
		if _, err := s.Send(&Message{From: Human, To: []string{"orchestrator"}, Subject: "op"}); err != nil {
			t.Fatalf("human is exempt: %v", err)
		}
	}
}

// S13 (found in cycle 6): messages sent within the same second keep their send order.
// The Date header has second precision; ordering must not fall back to random IDs.
func TestOrderWithinOneSecond(t *testing.T) {
	now := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	s := &Store{Root: t.TempDir(), Now: func() time.Time { now = now.Add(time.Millisecond); return now }, Directory: testDirectory()}
	for i := 0; i < 20; i++ {
		send(t, s, "qa", "orchestrator", fmt.Sprint(i))
	}
	es, err := s.List("orchestrator", false)
	if err != nil {
		t.Fatal(err)
	}
	for i, e := range es {
		if e.Message.Subject != fmt.Sprint(i) {
			t.Fatalf("position %d has message %q: order lost within one second", i, e.Message.Subject)
		}
	}
	if e, _ := s.Get("orchestrator", "latest"); e.Message.Subject != "19" {
		t.Fatalf("latest = %q, want 19", e.Message.Subject)
	}
}

// D6: an unknown kind is refused, naming the kind and listing the valid ones.
func TestUnknownKindRefused(t *testing.T) {
	s := newTestStore(t)
	_, err := s.Send(&Message{From: "qa", To: []string{"builder-1"}, Subject: "x", Kind: "reviw-request"})
	if err == nil || !strings.Contains(err.Error(), `"reviw-request"`) || !strings.Contains(err.Error(), "review-request") {
		t.Fatalf("want error naming the bad kind and the valid ones, got %v", err)
	}
	if n := len(files(t, filepath.Join(s.Root, "builder-1", "new"))); n != 0 {
		t.Fatalf("refused message delivered (%d files)", n)
	}
	for _, k := range Kinds {
		if err := ValidKind(k); err != nil {
			t.Errorf("ValidKind(%q): %v", k, err)
		}
	}
	if err := ValidKind(""); err != nil {
		t.Errorf("empty kind should be allowed: %v", err)
	}
	if len(Kinds) != 21 {
		t.Errorf("want the 18 kinds from PLAN §5.7, groom (D202), lessons and lesson (D203), got %d", len(Kinds))
	}
}

// D7: the guard sees the final message; refusing delivers nothing anywhere, including sent/.
func TestGuard(t *testing.T) {
	s := newTestStore(t)
	var seen []*Message
	s.Guard = func(m *Message, deliver func() error) error {
		seen = append(seen, m)
		if m.Kind == "approved" {
			return errors.New("approved is not allowed while T-1 is assigned")
		}
		return deliver()
	}
	_, err := s.Send(&Message{From: "reviewer", To: []string{"builder-1"}, Subject: "lgtm", Kind: "approved", Task: "T-1"})
	if err == nil || !strings.Contains(err.Error(), "T-1 is assigned") {
		t.Fatalf("guard refusal not returned: %v", err)
	}
	if len(files(t, filepath.Join(s.Root, "builder-1", "new")))+len(files(t, filepath.Join(s.Root, "reviewer", "sent"))) != 0 {
		t.Fatal("a refused message left files behind")
	}

	m := send(t, s, "builder-1", "reviewer", "please review")
	if len(seen) != 2 || seen[1].ID != m.ID || seen[1].Date.IsZero() {
		t.Fatalf("guard should see the final message with ID and date: %+v", seen[1])
	}
	if n := len(files(t, filepath.Join(s.Root, "reviewer", "new"))); n != 1 {
		t.Fatalf("allowed message not delivered (%d)", n)
	}

	// Replies go through the guard too, carrying the original's task.
	s.Send(&Message{From: "builder-1", To: []string{"reviewer"}, Subject: "rr", Kind: "review-request", Task: "T-1"})
	_, err = s.Reply("reviewer", "latest", Message{Kind: "approved", Body: "ok\n"})
	if err == nil || !strings.Contains(err.Error(), "T-1 is assigned") || seen[len(seen)-1].Task != "T-1" {
		t.Fatalf("reply bypassed the guard: %v", err)
	}
	if e, _ := s.Get("reviewer", "latest"); e.Replied {
		t.Fatal("a refused reply must not mark the original replied")
	}
}

// The parse cache: a change to a listed message doesn't reach the next List, and flags still
// follow the file name after a read moves it.
func TestListCacheIsolated(t *testing.T) {
	s := newTestStore(t)
	m := send(t, s, "qa", "builder-1", "first")
	if _, err := s.List("builder-1", false); err != nil { // parsed and cached
		t.Fatal(err)
	}
	es, err := s.List("builder-1", false) // from the cache
	if err != nil || len(es) != 1 {
		t.Fatalf("list: %+v %v", es, err)
	}
	es[0].Message.Subject = "changed"
	if _, err := s.Read("builder-1", m.ID); err != nil {
		t.Fatal(err)
	}
	es, err = s.List("builder-1", false)
	if err != nil || len(es) != 1 || es[0].Message.Subject != "first" || !es[0].Seen {
		t.Fatalf("again: %+v %v", es, err)
	}
}

// D232: Route's answer is who gets the mail, whatever Policy says of them; nobody is an answer
// too, and the sender's copy is kept. Mail it doesn't route needs an address.
func TestRoute(t *testing.T) {
	s := newTestStore(t)
	s.Policy = func(from, to string) error { return errors.New("refused") }
	var to []string
	s.Route = func(m *Message) (bool, error) {
		m.Dropped = append(m.Dropped, m.To...)
		m.To, m.Cc = to, nil
		return m.Kind == "approved", nil
	}
	to = []string{"orchestrator"}
	m, err := s.Send(&Message{From: "builder-1", Kind: "approved", Body: "x"})
	if err != nil || !slices.Equal(m.To, to) {
		t.Fatalf("%+v %v", m, err)
	}
	to = nil
	if m, err = s.Send(&Message{From: "builder-1", To: []string{"orchestrator"}, Kind: "approved", Body: "x"}); err != nil || len(m.To) != 0 || !slices.Equal(m.Dropped, []string{"orchestrator"}) {
		t.Fatalf("%+v %v", m, err)
	}
	if n, k := len(files(t, filepath.Join(s.Root, "orchestrator", "new"))), len(files(t, filepath.Join(s.Root, "builder-1", "sent"))); n != 1 || k != 2 {
		t.Fatalf("%d delivered, %d sent", n, k)
	}
	if _, err := s.Send(&Message{From: "builder-1", Kind: "status", Body: "x"}); !errors.Is(err, errNoRecipients) {
		t.Fatalf("no address: %v", err)
	}
	s.Route = func(*Message) (bool, error) { return false, errors.New("no such task") }
	if _, err := s.Send(&Message{From: "builder-1", Kind: "approved", Body: "x"}); err == nil || !strings.Contains(err.Error(), "no such task") {
		t.Fatalf("Route's error: %v", err)
	}
}
