package usage

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func copyFixture(t *testing.T, name, dst string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return dst
}

func read(t *testing.T, r *Reader, srcs ...Source) []Turn {
	t.Helper()
	turns, err := r.Read(srcs)
	if err != nil {
		t.Fatal(err)
	}
	return turns
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

// U1: one Claude message split over three lines is one turn; tool errors count against it.
func TestClaudeTurns(t *testing.T) {
	path := copyFixture(t, "claude.jsonl", filepath.Join(t.TempDir(), "c.jsonl"))
	turns := read(t, &Reader{}, Source{Agent: "orchestrator", Runtime: "claude-code", Path: path})
	if len(turns) != 2 {
		t.Fatalf("turns: %+v", turns)
	}
	a := turns[0]
	if a.Agent != "orchestrator" || a.Model != "claude-opus-5-5" || a.In != 2 || a.Out != 100 || a.CacheWrite != 30000 || a.CacheRead != 20000 {
		t.Fatalf("first turn: %+v", a)
	}
	if strings.Join(a.Tools, ",") != "Bash" || a.ToolErrors != 1 || !a.Time.Equal(time.Date(2026, 12, 5, 9, 0, 2, 0, time.UTC)) {
		t.Fatalf("first turn tools/time: %+v", a)
	}
	if a.Tokens() != 50102 {
		t.Fatalf("tokens %d", a.Tokens())
	}
	b := turns[1]
	if strings.Join(b.Tools, ",") != "Read,Bash" || b.ToolErrors != 0 || b.Out != 300 {
		t.Fatalf("second turn: %+v", b)
	}
	if a.CostKnown || b.CostKnown {
		t.Fatal("claude cost without a price must be unknown")
	}
}

// U2: pi turns, tools, errors and its reported cost.
func TestPiTurns(t *testing.T) {
	dir := t.TempDir()
	copyFixture(t, "pi.jsonl", filepath.Join(dir, "2026_x.jsonl"))
	turns := read(t, &Reader{}, Source{Agent: "qa", Runtime: "pi", Path: dir})
	if len(turns) != 2 {
		t.Fatalf("turns: %+v", turns)
	}
	a, b := turns[0], turns[1]
	if a.In != 13779 || a.Out != 142 || a.Model != "qwen3.8-27b" || strings.Join(a.Tools, ",") != "bash" || a.ToolErrors != 1 {
		t.Fatalf("first: %+v", a)
	}
	if b.CacheRead != 13000 || b.Tokens() != 27040 || len(b.Tools) != 0 {
		t.Fatalf("second: %+v", b)
	}
	if !a.CostKnown || a.Cost != 0 {
		t.Fatalf("pi reports its cost (0 for vLLM): %+v", a)
	}
}

// U3 (D71): prices win; a missing claude price makes sums unknown.
func TestCost(t *testing.T) {
	dir := t.TempDir()
	cp := copyFixture(t, "claude.jsonl", filepath.Join(dir, "c.jsonl"))
	copyFixture(t, "pi.jsonl", filepath.Join(dir, "pi", "s.jsonl"))
	r := &Reader{Prices: map[string]Price{"claude-opus-5-5": {Input: 5, Output: 25, CacheWrite: 10, CacheRead: 0.5}}}
	turns := read(t, r, Source{Agent: "o", Runtime: "claude-code", Path: cp})
	want := (2*5 + 100*25 + 30000*10 + 20000*0.5) / 1e6
	if len(turns) == 0 {
		t.Fatal("no turns")
	}
	if !turns[0].CostKnown || !near(turns[0].Cost, want) {
		t.Fatalf("cost %v, want %v", turns[0].Cost, want)
	}
	r2 := &Reader{Prices: map[string]Price{"qwen3.8-27b": {Input: 1}}}
	pt := read(t, r2, Source{Agent: "q", Runtime: "pi", Path: filepath.Join(dir, "pi")})
	if len(pt) == 0 || !near(pt[0].Cost, 13779.0/1e6) {
		t.Fatalf("a price overrides pi's cost: %v", pt[0].Cost)
	}
	mixed := append(read(t, &Reader{}, Source{Agent: "o", Runtime: "claude-code", Path: cp}), pt...)
	rows := Sum(mixed, time.Time{}, func(Turn) string { return "all" })
	if len(rows) != 1 || rows[0].CostKnown || rows[0].Turns != 4 {
		t.Fatalf("a sum with an unknown cost is unknown: %+v", rows)
	}
}

// U4 (D72): incremental reading, partial lines, truncation and junk.
func TestIncremental(t *testing.T) {
	path := copyFixture(t, "claude.jsonl", filepath.Join(t.TempDir(), "c.jsonl"))
	src := Source{Agent: "o", Runtime: "claude-code", Path: path}
	r := &Reader{}
	read(t, r, src)
	before := r.BytesRead
	if n := len(read(t, r, src)); n != 2 || r.BytesRead != before {
		t.Fatalf("nothing new: %d turns, %d bytes read again", n, r.BytesRead-before)
	}
	line := `{"type":"assistant","timestamp":"2026-12-05T09:01:00.000Z","message":{"id":"msg_3","model":"claude-opus-5-5","content":[],"usage":{"input_tokens":1,"output_tokens":1}}}`
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("this is not json\n" + line[:40])
	f.Close()
	if n := len(read(t, r, src)); n != 2 || r.Skipped != 1 {
		t.Fatalf("half a line isn't a turn yet: %d turns, %d skipped", n, r.Skipped)
	}
	f, _ = os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(line[40:] + "\n")
	f.Close()
	if n := len(read(t, r, src)); n != 3 {
		t.Fatalf("the completed line is a turn: %d", n)
	}
	os.WriteFile(path, []byte(line+"\n"), 0o644)
	turns := read(t, r, src)
	if len(turns) != 1 || turns[0].Out != 1 {
		t.Fatalf("a shrunk file is read again from the start: %+v", turns)
	}
}

// U5 (rule 37): only the named transcripts count, so two agents in one project dir stay apart.
func TestSources(t *testing.T) {
	home := t.TempDir()
	proj := filepath.Join(home, "projects", "-w")
	copyFixture(t, "claude.jsonl", filepath.Join(proj, "11111111-1111-4111-8111-111111111111.jsonl"))
	copyFixture(t, "claude.jsonl", filepath.Join(proj, "22222222-2222-4222-8222-222222222222.jsonl"))
	copyFixture(t, "claude.jsonl", filepath.Join(proj, "33333333-3333-4333-8333-333333333333.jsonl"))
	srcs := Sources(home, "orchestrator", []Session{{ID: "11111111-1111-4111-8111-111111111111", Runtime: "claude-code"}}, "/nowhere")
	srcs = append(srcs, Sources(home, "architect", []Session{{ID: "22222222-2222-4222-8222-222222222222", Runtime: "claude-code"},
		{ID: "44444444-4444-4444-8444-444444444444", Runtime: "claude-code"}}, "/nowhere")...)
	piDir := filepath.Join(t.TempDir(), "qa.sessions")
	copyFixture(t, "pi.jsonl", filepath.Join(piDir, "a.jsonl"))
	srcs = append(srcs, Sources(home, "qa", []Session{{ID: "x", Runtime: "pi"}, {ID: "y", Runtime: "pi"}, {ID: "z", Runtime: "shell"}}, piDir)...)
	if len(srcs) != 3 {
		t.Fatalf("sources: %+v", srcs)
	}
	rows := Sum(read(t, &Reader{}, srcs...), time.Time{}, ByAgent)
	if len(rows) != 3 || rows[0].Key != "architect" || rows[0].Turns != 2 || rows[1].Key != "orchestrator" || rows[1].Turns != 2 || rows[2].Key != "qa" {
		t.Fatalf("rows: %+v", rows)
	}
}

// T-44: the directories are listed only when they change, and a transcript that appears is found at once.
func TestSourcesAppear(t *testing.T) {
	home := t.TempDir()
	proj, id := filepath.Join(home, "projects", "-w"), "55555555-5555-4555-8555-555555555555"
	find := func() int { return len(Sources(home, "qa", []Session{{ID: id, Runtime: "claude-code"}}, "/nowhere")) }
	settled := func() {
		old := time.Now().Add(-time.Hour)
		for _, d := range []string{filepath.Dir(proj), proj} {
			os.Chtimes(d, old, old)
		}
	}
	if n := find(); n != 0 {
		t.Fatalf("%d with no projects directory", n)
	}
	copyFixture(t, "claude.jsonl", filepath.Join(proj, "other.jsonl"))
	settled()
	if find()+find() != 0 {
		t.Fatal("found one that isn't there")
	}
	copyFixture(t, "claude.jsonl", filepath.Join(proj, id+".jsonl"))
	if n := find(); n != 1 {
		t.Fatalf("%d in a known directory", n)
	}
	id = "66666666-6666-4666-8666-666666666666"
	settled()
	find()
	copyFixture(t, "claude.jsonl", filepath.Join(home, "projects", "-new", id+".jsonl"))
	if n := find(); n != 1 {
		t.Fatalf("%d in a new directory", n)
	}
}

// U6 (D73): sums, periods and the rate.
func TestSumAndPeriods(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2026, 12, 5, 12, m, 0, 0, time.Local) }
	turns := []Turn{
		{Agent: "a", Model: "m1", Time: at(0), In: 100, Out: 10, Tools: []string{"bash"}, CostKnown: true, Cost: 1},
		{Agent: "a", Model: "m2", Time: at(30), In: 200, CacheRead: 1000, ToolErrors: 1, CostKnown: true, Cost: 2},
		{Agent: "b", Model: "m1", Time: at(55), Out: 50, CostKnown: true},
	}
	rows := Sum(turns, at(30), ByAgent)
	if len(rows) != 2 {
		t.Fatalf("rows: %+v", rows)
	}
	if rows[0].Turns != 1 || rows[0].Tokens() != 1200 || rows[0].ToolErrors != 1 || !near(rows[0].Cost, 2) || !rows[0].Last.Equal(at(30)) {
		t.Fatalf("since is inclusive: %+v", rows)
	}
	if rows := Sum(turns, at(30).Add(time.Second), ByAgent); len(rows) != 1 || rows[0].Key != "b" {
		t.Fatalf("a second later: %+v", rows)
	}
	if rows := Sum(turns, time.Time{}, ByModel); len(rows) != 2 || rows[0].Key != "m1" || rows[0].Turns != 2 || rows[0].Tools != 1 {
		t.Fatalf("by model: %+v", rows)
	}
	if r := Rate(turns, at(60)); !near(r, 5) {
		t.Fatalf("rate over the last 10 minutes: %v", r)
	}
	now := time.Date(2026, 12, 5, 15, 4, 5, 0, time.Local)
	for period, want := range map[string]time.Time{
		"hour": now.Add(-time.Hour), "today": time.Date(2026, 12, 5, 0, 0, 0, 0, time.Local),
		"7d": now.Add(-7 * 24 * time.Hour), "all": {}, "90m": now.Add(-90 * time.Minute),
	} {
		got, err := Since(period, now)
		if err != nil || !got.Equal(want) {
			t.Errorf("%s: %v %v, want %v", period, got, err, want)
		}
	}
	if _, err := Since("yesterday", now); err == nil {
		t.Error("an unknown period is an error")
	}
	if got := Human(1240000); got != "1.24M" {
		t.Errorf("Human: %s", got)
	}
	if got := Human(12345); got != "12.3k" {
		t.Errorf("Human: %s", got)
	}
	if got := Human(999); got != "999" {
		t.Errorf("Human: %s", got)
	}
}

// D131, D224: the last turn of this session, with every token it moved, in whole percent.
func TestContextPct(t *testing.T) {
	at := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	turns := []Turn{
		{Agent: "a", Time: at, In: 90_000},
		{Agent: "a", Time: at.Add(time.Minute), In: 1000, Out: 500, CacheWrite: 2000, CacheRead: 46_499},
		{Agent: "b", Time: at.Add(2 * time.Minute), In: 120_000},
	}
	for _, c := range []struct {
		agent  string
		since  time.Time
		window int64
		want   int
	}{
		{"a", at, 100_000, 49}, {"a", at.Add(time.Minute), 100_000, 49}, {"b", at, 100_000, 120},
		{"a", at.Add(90 * time.Second), 100_000, -1}, // nothing yet in this session
		{"c", at, 100_000, -1}, {"a", at, 0, -1},
	} {
		if got := ContextPct(turns, c.agent, c.since, c.window); got != c.want {
			t.Errorf("%s since %s of %d: %d%%, want %d%%", c.agent, c.since.Format("15:04:05"), c.window, got, c.want)
		}
	}
}
