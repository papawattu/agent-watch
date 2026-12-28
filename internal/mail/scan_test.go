package mail

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// T-4: a mailbox's files are read several at a time; the listing is still whole and in delivery
// order, and one damaged file is still an error that names it.
func TestListBigMailbox(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "architect", "new")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	const n = 200
	for i := range n {
		raw := fmt.Sprintf("Message-ID: <m%03d>\nFrom: qa\nTo: architect\nSubject: s%03d\nDate: %s\n\nbody\n", i, i, t0.Format(time.RFC3339))
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.m%03d.host", t0.Unix()+int64(i), i)), []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := &Store{Root: root}
	es, err := s.List("architect", false)
	if err != nil || len(es) != n {
		t.Fatalf("%d entries, %v", len(es), err)
	}
	for i, e := range es {
		if want := fmt.Sprintf("s%03d", i); e.Message.Subject != want || !strings.Contains(e.Path(), fmt.Sprintf(".m%03d.", i)) {
			t.Fatalf("entry %d is %q at %s, want %s", i, e.Message.Subject, e.Path(), want)
		}
	}
	bad := fmt.Sprintf("%d.bad.host", t0.Unix()+n)
	os.WriteFile(filepath.Join(dir, bad), []byte("not a header\n"), 0o644)
	if _, err := s.List("architect", false); err == nil || !strings.Contains(err.Error(), bad) {
		t.Fatalf("a damaged file: %v, want an error naming %s", err, bad)
	}
}
