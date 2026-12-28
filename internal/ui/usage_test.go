package ui

import (
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"agent-watch/internal/usage"
)

// usageFixture: builder-1 on claude (no price) and reviewer on pi (cost known), today and earlier.
func usageFixture() *fake {
	f := fixture()
	f.snap.Turns = []usage.Turn{
		{Agent: "reviewer", Model: "qwen", Time: t0.Add(-30 * time.Hour), In: 1_000_000, CostKnown: true, Cost: 9},
		{Agent: "reviewer", Model: "qwen", Time: t0.Add(-2 * time.Hour), In: 13779, Out: 142, Tools: []string{"bash"}, ToolErrors: 1, CostKnown: true},
		{Agent: "builder-1", Model: "claude-opus-5-5", Time: t0.Add(-90 * time.Minute), In: 2, Out: 100, CacheWrite: 30000, CacheRead: 20000, Tools: []string{"Bash"}},
		{Agent: "builder-1", Model: "claude-opus-5-5", Time: t0.Add(-5 * time.Minute), In: 3, Out: 300, CacheWrite: 1000, CacheRead: 50000},
	}
	return f
}

// V1: the crumbs line and the agents view show today's tokens and cost.
func TestAgentsShowTokens(t *testing.T) {
	h := newWith(t, usageFixture(), 160, 30)
	h.has("Tokens:", "115.3k today", "· - ·", "5.13k/min", "TOKENS", "COST", "101.4k", "13.9k", "$0.00")
	v := h.a.top().(*tableView)
	for _, r := range v.rows {
		if want := map[string]string{"builder-1": "-", "reviewer": "$0.00", "builder-2": "$0.00"}[r.key]; r.cells[10] != want {
			t.Errorf("%s COST %q, want %q (no price for claude: unknown)", r.key, r.cells[10], want)
		}
	}
	h.keys("T") // sort by tokens, ascending: builder-2 (0), reviewer, builder-1
	if got := h.rowKeys(); got != "builder-2,reviewer,builder-1" {
		t.Fatalf("sorted by tokens: %s", got)
	}
}

// V1: with every cost known the header shows a sum; without turns it says so.
func TestHeaderTokens(t *testing.T) {
	f := usageFixture()
	f.snap.Turns = f.snap.Turns[:2]
	h := newWith(t, f, 160, 30)
	h.has("13.9k today · $0.00")
	f = usageFixture()
	f.snap.Turns = f.snap.Turns[:1] // only yesterday's
	newWith(t, f, 160, 30).has("Tokens: 0 today")
	newWith(t, fixture(), 160, 30).lacks("Tokens:") // no transcripts: nothing to say
}

// V2: :usage by agent for a period, by model, and an agent's turns.
func TestUsageView(t *testing.T) {
	h := newWith(t, usageFixture(), 160, 30)
	h.cmd("usage")
	h.has("Usage(today)", "AGENT", "TURNS", "TOK/TURN", "ERRS", "builder-1", "reviewer", "50.7k")
	h.lacks("1.01M")
	h.keys("4")
	h.has("Usage(all)", "1.01M", "$9.00")
	h.keys("1")
	h.has("Usage(hour)", "builder-1")
	h.lacks("reviewer")
	h.keys("3")
	h.keys("m")
	h.has("Usage(7d, by model)", "MODEL", "claude-opus-5-5", "qwen")
	h.keys("m")
	h.has("Usage(7d)")
	h.keys("/reviewer")
	h.key(tea.KeyEnter)
	h.key(tea.KeyEnter)
	h.has("Turns(reviewer, 7d)", "TIME", "IN", "OUT", "bash (1 err)", "13.8k")
	h.lacks("claude-opus-5-5") // builder-1's turns aren't reviewer's
	h.cmd("us")
	h.has("Usage(today)")
}

func TestUsageCompletes(t *testing.T) {
	h := newH(t, 100, 30)
	h.keys(":us")
	h.key(tea.KeyTab)
	if got := string(h.a.input); got != "usage" {
		t.Fatalf(":us + tab = %q", got)
	}
}

// V1 (cycle 17): rows by wake, WAKE and TASK on turns, TOKENS on tasks, burning agents.
func TestUsageWakesTasksBurning(t *testing.T) {
	f := usageFixture()
	f.snap.Turns[2].Wake, f.snap.Turns[2].Task = "mail: review-request", "T-1"
	f.snap.Turns[3].Wake, f.snap.Turns[3].Task = "work: in-progress", "T-1"
	f.snap.Turns[1].Wake = "kickoff"
	f.snap.BurnAlert = 5000 // builder-1: 51303 tokens in the last 10 minutes = 5130/min
	h := newWith(t, f, 160, 30)
	h.has("busy (burning)")
	h.lacks("idle (burning)")
	h.cmd("usage")
	h.keys("w")
	h.has("Usage(today, by wake)", "WAKE", "mail: review-request", "work: in-progress", "kickoff")
	h.keys("w")
	h.has("Usage(today)", "AGENT")
	h.keys("/builder")
	h.key(tea.KeyEnter)
	h.key(tea.KeyEnter)
	h.has("WAKE", "TASK", "mail: review-request", "T-1")
	h.cmd("tasks")
	v := h.a.top().(*tableView)
	for _, r := range v.rows {
		if want := map[string]string{"T-1": "101.4k", "T-2": "0"}[r.key]; r.cells[7] != want {
			t.Errorf("%s TOKENS %q, want %q", r.key, r.cells[7], want)
		}
	}
	h.has("TOKENS")
}
