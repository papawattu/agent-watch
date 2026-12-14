package capacity

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// D168 (auto-loops A2): a project waiting on the shared limits goes ahead of one whose last Loop
// started more recently. Only fresh records count, and a tie goes by name.
func TestTurns(t *testing.T) {
	now := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	tr := Turns{Path: filepath.Join(t.TempDir(), "s", "turns.json"), Now: func() time.Time { return now }}
	if ahead, err := tr.Ahead("acme", now); err != nil || len(ahead) != 0 {
		t.Fatalf("no record: %v %v", ahead, err)
	}
	tr.Record("pixme", true, now.Add(-2*time.Hour))
	tr.Record("coxswain", false, now.Add(-3*time.Hour)) // not waiting
	tr.Record("acme", true, now.Add(-time.Hour))
	if ahead, _ := tr.Ahead("acme", time.Time{}); strings.Join(ahead, ",") != "pixme" {
		t.Fatalf("pixme started longer ago and waits: %v", ahead)
	}
	if ahead, _ := tr.Ahead("pixme", time.Time{}); len(ahead) != 0 {
		t.Fatalf("acme started more recently: %v", ahead)
	}
	tr.Record("zeta", true, now.Add(-2*time.Hour))
	if ahead, _ := tr.Ahead("zeta", time.Time{}); strings.Join(ahead, ",") != "pixme" {
		t.Fatalf("a tie goes by name: %v", ahead)
	}
	if ahead, _ := tr.Ahead("pixme", now.Add(-5*time.Hour)); len(ahead) != 0 {
		t.Fatalf("an older start seen in the cluster doesn't lower the record: %v", ahead)
	}
	if ahead, _ := tr.Ahead("pixme", now); strings.Join(ahead, ",") != "acme,zeta" {
		t.Fatalf("a newer start seen in the cluster counts: %v", ahead)
	}
	now = now.Add(10 * time.Minute)
	if ahead, _ := tr.Ahead("acme", time.Time{}); len(ahead) != 0 {
		t.Fatalf("a stale record (its watcher stopped) counts for nothing: %v", ahead)
	}
}
