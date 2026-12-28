package mail

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// box10 is a mailbox of ten messages, m0 the oldest. m1, m4 and m8 are unread; m8 and m9 are in new/.
func box10(t *testing.T) (*Store, func(i int) string) {
	t.Helper()
	root := t.TempDir()
	t0 := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	path := func(i int) string {
		dir, flags := "cur", ":2,S"
		if i == 1 || i == 4 {
			flags = ":2,F"
		}
		if i == 8 {
			dir, flags = "new", ""
		}
		if i == 9 {
			dir = "new"
		}
		return filepath.Join(root, "qa", dir, fmt.Sprintf("%d.m%d%s", t0.Add(time.Duration(i)*time.Hour).UnixNano(), i, flags))
	}
	for i := range 10 {
		raw := fmt.Sprintf("Message-ID: <m%d>\nFrom: architect\nTo: qa\nSubject: s%d\nDate: %s\n\nbody\n", i, i, t0.Add(time.Duration(i)*time.Hour).Format(time.RFC3339))
		os.MkdirAll(filepath.Dir(path(i)), 0o755)
		if err := os.WriteFile(path(i), []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return &Store{Root: root}, path
}

func subjects(es []Entry) string {
	var out []string
	for _, e := range es {
		out = append(out, e.Message.Subject)
	}
	return strings.Join(out, ",")
}

// D218: Recent parses the newest n only, and counts the rest from their file names.
func TestRecent(t *testing.T) {
	s, path := box10(t)
	if err := os.WriteFile(path(0), []byte("not a header\n"), 0o644); err != nil { // parsing it would fail
		t.Fatal(err)
	}
	es, older, err := s.Recent("qa", 4)
	if err != nil || subjects(es) != "s6,s7,s8,s9" || older != (Older{N: 6, Unread: 2}) {
		t.Fatalf("%s, older %+v, %v", subjects(es), older, err)
	}
	if !es[0].Seen || es[2].Seen || !es[3].Seen {
		t.Fatalf("flags: %+v", es)
	}
	if es, older, err = s.Recent("qa", 9); err != nil || len(es) != 9 || older != (Older{N: 1}) {
		t.Fatalf("%s, older %+v, %v", subjects(es), older, err)
	}
	for _, n := range []int{0, 10, 11} { // 0: no limit
		if _, _, err := s.Recent("qa", n); err == nil || !strings.Contains(err.Error(), path(0)) {
			t.Fatalf("limit %d has to read the damaged one: %v", n, err)
		}
	}
	if es, older, err := s.Recent("architect", 4); err != nil || len(es) != 0 || older != (Older{}) {
		t.Fatalf("no mailbox: %v %+v %v", es, older, err)
	}
}

// D218: the unread list goes by the file names, so it reads the unread messages only. The watcher
// and the TUI ask for it all the time.
func TestListUnreadReadsUnreadOnly(t *testing.T) {
	s, path := box10(t)
	if err := os.WriteFile(path(0), []byte("not a header\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if es, err := s.List("qa", true); err != nil || subjects(es) != "s1,s4,s8" {
		t.Fatalf("%s, %v", subjects(es), err)
	}
	s, path = box10(t) // another one: what was read stays in memory
	if err := os.WriteFile(path(4), []byte("not a header\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.List("qa", true); err == nil {
		t.Fatal("a damaged unread message is still an error")
	}
}

// BenchmarkRefresh is what the TUI does with the mail on every refresh, once it has been read:
// every mailbox's newest and its unread. AW_BENCH_MAIL is a .aw/mail directory, which is only read.
func BenchmarkRefresh(b *testing.B) {
	root := os.Getenv("AW_BENCH_MAIL")
	if root == "" {
		b.Skip("set AW_BENCH_MAIL to a project's .aw/mail")
	}
	s := &Store{Root: root}
	ds, err := os.ReadDir(root)
	if err != nil {
		b.Fatal(err)
	}
	for _, n := range []int{2000, 0} {
		b.Run(fmt.Sprintf("cap=%d", n), func(b *testing.B) {
			for b.Loop() {
				for _, d := range ds {
					if _, _, err := s.Recent(d.Name(), n); err != nil {
						b.Fatal(err)
					}
					if _, err := s.List(d.Name(), true); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
}
