package capacity

import (
	"path/filepath"
	"testing"
	"time"

	"agent-watch/internal/coxswain"
)

// D166 (auto-loops A2): today's Loop tokens are summed from every project's Loops created today
// (UTC), and kept in a shared file so a Loop deleted later in the day still counts.
func TestSpend(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "loop-tokens.json")
	now := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
	today, yesterday := now.Add(-2*time.Hour), now.Add(-20*time.Hour)
	ls := []coxswain.Loop{
		{Name: "a-1", Namespace: "aw", Created: today, Tokens: 1000},
		{Name: "b-1", Namespace: "aw", Created: today, Tokens: 500},
		{Name: "old", Namespace: "aw", Created: yesterday, Tokens: 9999},
	}
	if n, err := Spend(path, ls, now); err != nil || n != 1500 {
		t.Fatalf("today's Loops: %d %v", n, err)
	}
	ls[0].Tokens = 1200
	if n, _ := Spend(path, ls[:1], now); n != 1700 {
		t.Fatalf("a Loop gone from the list still counts, and a Loop's growth counts once: %d", n)
	}
	ls[0].Tokens = 10 // a recreated Loop of the same name never lowers the count
	if n, _ := Spend(path, ls[:1], now); n != 1700 {
		t.Fatalf("never lower: %d", n)
	}
	if n, _ := Spend(path, nil, now.Add(10*time.Hour)); n != 0 {
		t.Fatalf("a new UTC day starts at zero: %d", n)
	}
}
