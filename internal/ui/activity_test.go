package ui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"agent-watch/internal/usage"
)

func turn(agent string, ago time.Duration, tokens int64) usage.Turn {
	return usage.Turn{Agent: agent, Time: t0.Add(-ago), In: tokens / 2, CacheRead: tokens - tokens/2}
}

// A1 (Q2, D222): one-minute buckets up to 4h, six-minute ones for 24h, and never more than 240.
func TestBucketWidth(t *testing.T) {
	for _, c := range []struct {
		window, width time.Duration
		n             int
	}{
		{15 * time.Minute, time.Minute, 15}, {time.Hour, time.Minute, 60}, {4 * time.Hour, time.Minute, 240},
		{6 * time.Hour, 2 * time.Minute, 180}, {24 * time.Hour, 6 * time.Minute, 240}, {4*time.Hour + time.Minute, 2 * time.Minute, 121},
	} {
		got := buckets([]usage.Turn{turn("a", 0, 1)}, t0, c.window)["a"]
		if w := bucketWidth(c.window); w != c.width || len(got) != c.n {
			t.Errorf("%s: %d buckets of %s, want %d of %s", c.window, len(got), w, c.n, c.width)
		}
	}
	for w := time.Minute; w < 100*time.Hour; w += 7 * time.Minute {
		if n := len(buckets([]usage.Turn{turn("a", 0, 1)}, t0, w)["a"]); n > 240 || n < 1 {
			t.Fatalf("%s: %d buckets", w, n)
		}
	}
}

// D249: a heartbeat reads a large cache, but isn't activity: no bar, and no scale for the others.
func TestBucketsLeaveHeartbeatsOut(t *testing.T) {
	beat := turn("a", 0, 80_000)
	beat.Wake = usage.Heartbeat
	if got := buckets([]usage.Turn{beat, turn("a", time.Minute, 600)}, t0, time.Hour)["a"]; got[59] != 0 || got[58] != 600 {
		t.Errorf("last two minutes: %v", got[58:])
	}
}

// A2 (D222): tokens per minute, per agent, in buckets that end on the clock, so they hold still.
func TestBuckets(t *testing.T) {
	turns := []usage.Turn{
		turn("a", 0, 600), turn("a", time.Second, 100), turn("a", time.Minute, 11), // 10:00, 9:59:59, 9:59
		turn("b", 59*time.Minute, 7),               // 9:01: the first bucket
		turn("b", 59*time.Minute+time.Second, 999), // 9:00:59: too old
		turn("a", -time.Second, 5000),              // not yet
	}
	slices.Reverse(turns) // any order
	got := buckets(turns, t0, time.Hour)
	a, b := got["a"], got["b"]
	if len(a) != 60 || a[59] != 600 || a[58] != 111 || a[57] != 0 {
		t.Errorf("a: %v", a)
	}
	if len(b) != 60 || b[0] != 7 || slices.Max(b[1:]) != 0 {
		t.Errorf("b: %v", b)
	}
	// 24h: six minutes to a bucket, still per minute.
	day := buckets([]usage.Turn{turn("a", time.Minute, 600), turn("a", 5*time.Minute, 600), turn("a", 7*time.Minute, 60)}, t0, 24*time.Hour)["a"]
	if len(day) != 240 || day[239] != 0 || day[238] != 200 || day[237] != 10 {
		t.Errorf("24h: %d %v", len(day), day[max(len(day)-4, 0):])
	}
	later := buckets(turns[1:], t0.Add(59*time.Second), time.Hour)
	if !slices.Equal(later["a"], a) || !slices.Equal(later["b"], b) {
		t.Error("the buckets moved within a minute")
	}
}

// A3 (D222): eight heights, full only at the scale; cells share buckets by the highest.
func TestActivityDraw(t *testing.T) {
	m := &activity{scale: 60, rates: []float64{0, 1, 10, 20, 30, 40, 50, 59, 60, 600}}
	if got := m.draw(10); got != "▁▂▃▄▅▆▇▇██" {
		t.Errorf("heights: %q", got)
	}
	if got := m.draw(5); got != "▂▄▆▇█" {
		t.Errorf("two buckets to a cell: %q", got)
	}
	if got := m.draw(3); got != "▃▆█" {
		t.Errorf("3 cells of 10 buckets: %q", got)
	}
	if got := m.draw(40); ansi.StringWidth(got) != 10 {
		t.Errorf("more cells than buckets: %q", got)
	}
	if m.draw(0) != "" || (&activity{rates: []float64{0, 0}}).draw(2) != "▁▁" {
		t.Error("no room, or no tokens at all")
	}
	for w := 1; w <= 40; w++ { // the newest bucket and the peak are never lost
		m := &activity{scale: 1, rates: make([]float64, 240)}
		m.rates[239], m.rates[100] = 1, 1
		if got := m.draw(w); ansi.StringWidth(got) != w || !strings.HasSuffix(got, "█") || w > 1 && strings.Count(got, "█") != 2 {
			t.Errorf("%d cells: %q", w, got)
		}
	}
}

// red is how many cells of a drawn meter have the burn colour.
func red(s string) (n int) {
	r, g, b := 0, 0, 0
	fmt.Sscanf(string(fg("meter.burn").(lipgloss.Color)), "#%02x%02x%02x", &r, &g, &b)
	for _, run := range strings.Split(s, "\x1b[")[1:] {
		if code, text, ok := strings.Cut(run, "m"); ok && strings.HasSuffix(code, fmt.Sprintf("38;2;%d;%d;%d", r, g, b)) {
			n += ansi.StringWidth(text)
		}
	}
	return n
}

// A4 (Q1, D222): red means at burn_alert or over, whatever the scale, and nothing else does.
func TestActivityRed(t *testing.T) {
	defer SetColorProfile(termenv.TrueColor)()
	rates := []float64{0, 10, 50, 99, 100, 5000, 0}
	for _, c := range []struct {
		name string
		m    activity
		red  int
	}{
		{"burn scale", activity{scale: 100, alert: 100}, 2},
		{"peak scale", activity{scale: 5000, alert: 100}, 2},
		{"no alert", activity{scale: 5000}, 0},
		{"alert above it all", activity{scale: 5000, alert: 5001}, 0},
		{"burning over ten minutes", activity{scale: 5000, alert: 5001, burning: true}, 1},
	} {
		c.m.rates = rates
		s := c.m.draw(len(rates))
		if got := red(s); got != c.red {
			t.Errorf("%s: %d red cells, want %d: %q", c.name, got, c.red, s)
		}
		if c.m.burning && !strings.HasSuffix(ansi.Strip(s), "█") {
			t.Errorf("%s: the newest cell isn't full: %q", c.name, s)
		}
		if strings.Contains(s, "[5") || strings.Contains(s, ";5m") {
			t.Errorf("%s: blinks: %q", c.name, s)
		}
	}
}

func activityFixture() *fake {
	f := fixture()
	f.snap.BurnAlert = 1000
	for i := time.Duration(0); i < 10; i++ {
		f.snap.Turns = append(f.snap.Turns, turn("builder-1", i*time.Minute, 2000), turn("reviewer", 20*time.Minute+i*time.Minute, 500))
	}
	return f
}

func agentLine(t *testing.T, h *harness, name string) string {
	t.Helper()
	for _, l := range strings.Split(h.view(), "\n") {
		if p := ansi.Strip(l); strings.HasPrefix(p, "│") && (strings.HasPrefix(p, name) || strings.Contains(p, name+" ")) {
			return l
		}
	}
	t.Fatalf("no %s in\n%s", name, h.view())
	return ""
}

const bars = "▁▂▃▄▅▆▇█"

func cells(s string) (n int) {
	for _, r := range ansi.Strip(s) {
		if strings.ContainsRune(bars, r) {
			n++
		}
	}
	return n
}

// A5 (D222): the column on :agents. The burning note stays, so ascii shows the burn too.
func TestActivityColumn(t *testing.T) {
	h := newOpts(t, activityFixture(), 200, 20, Options{Activity: "column", ActivityBurn: true})
	h.has("ACTIVITY 1h", "busy (burning)")
	b, r := agentLine(t, h, "builder-1"), agentLine(t, h, "reviewer")
	if cells(b) != 40 || !strings.Contains(b, "▁█") || strings.Contains(r, "█") || !strings.Contains(r, "▅▅▅▁") {
		t.Errorf("burn scale:\n%s\n%s", b, r)
	}
	if x := agentLine(t, h, "builder-2"); !strings.Contains(x, strings.Repeat("▁", 40)) {
		t.Errorf("no turns: %s", x)
	}
	restore := SetColorProfile(termenv.TrueColor)
	b, r = agentLine(t, h, "builder-1"), agentLine(t, h, "reviewer")
	other := agentLine(t, h, "builder-2")
	restore()
	if red(b) < 6 || red(r) != 0 {
		t.Errorf("red cells: builder-1 %d, reviewer %d", red(b), red(r))
	}
	// The row keeps its own style on both sides of the meter.
	if n := strings.Count(b, "\x1b[7;"); n != 2 {
		t.Errorf("the selected row is reversed in %d parts, want 2: %q", n, b)
	}
	if !strings.Contains(b, "\x1b[0m \x1b[38;2;0;175;255m│") {
		t.Errorf("the selected row stops before the edge: %q", b)
	}
	if n := strings.Count(other, "38;2;255;0;0m"); n != 2 {
		t.Errorf("an exited row is red in %d parts, want 2: %q", n, other)
	}

	// peak: the team's highest rate is the full bar, so agents compare.
	h = newOpts(t, activityFixture(), 200, 20, Options{Activity: "column", ActivityWindow: 15 * time.Minute})
	h.has("ACTIVITY 15m")
	if b := agentLine(t, h, "builder-1"); cells(b) != 15 || !strings.Contains(b, "▁▁▁▁▁██████████") {
		t.Errorf("peak scale: %s", b)
	}
	h = newOpts(t, activityFixture(), 200, 20, Options{Activity: "column"})
	if r := agentLine(t, h, "reviewer"); !strings.Contains(r, "▃▃▃▁") {
		t.Errorf("a quarter of the team's peak: %s", r)
	}
	// burn without a burn_alert has nothing to scale to: the peak it is.
	f := activityFixture()
	f.snap.BurnAlert = 0
	h = newOpts(t, f, 200, 20, Options{Activity: "column", ActivityBurn: true})
	h.lacks("burning")
	if r := agentLine(t, h, "reviewer"); !strings.Contains(r, "▃▃▃▁") {
		t.Errorf("burn scale with no burn_alert: %s", r)
	}
}

// A6 (Q3, D222): 20 to 40 cells as the width allows, else gone, and no line ever breaks the frame.
func TestActivityWidths(t *testing.T) {
	seen := map[int]bool{}
	for w := 60; w <= 220; w++ {
		h := newOpts(t, activityFixture(), w, 20, Options{Activity: "column"})
		n := cells(agentLine(t, h, "│>"))
		seen[n] = true
		if n != 0 && (n < 20 || n > 40) {
			t.Fatalf("width %d: %d cells", w, n)
		}
		if n == 0 && strings.Contains(h.view(), "ACTIVITY") {
			t.Errorf("width %d: a header without meters", w)
		}
		for _, l := range strings.Split(h.view(), "\n")[4:] {
			if strings.HasPrefix(l, "│") && ansi.StringWidth(l) != w {
				t.Fatalf("width %d: a line of %d: %s", w, ansi.StringWidth(l), l)
			}
		}
	}
	if !seen[0] || !seen[20] || !seen[40] || !seen[30] {
		t.Errorf("cells seen: %v", seen)
	}
	// What was dropped for the meter comes back when the meter goes as well.
	newOpts(t, activityFixture(), 134, 20, Options{Activity: "column"}).has("TOKENS", "COST")
}

// teamOfFour is a team like the one that builds aw: long names, one runtime, every column in use.
func teamOfFour(burnAlert int) *fake {
	f := fixture()
	agent := func(name, persona, status, task string) AgentRow {
		return AgentRow{Name: name, Persona: persona, State: "running", Status: status, Task: task,
			Runtime: "claude-code", Model: "claude-opus-5-6", Activity: t0, Started: t0.Add(-3 * time.Hour)}
	}
	f.snap.Agents = []AgentRow{agent("cox-builder-1", "builder", "busy", "T-10"), agent("cox-builder-2", "builder", "busy", "T-11"),
		agent("orchestrator", "orchestrator", "idle", ""), agent("reviewer", "reviewer", "busy", "")}
	f.snap.BurnAlert, f.snap.Turns = burnAlert, nil
	for i := time.Duration(0); i < 10; i++ {
		f.snap.Turns = append(f.snap.Turns, turn("cox-builder-1", i*time.Minute, 2_000_000), turn("reviewer", (20+i)*time.Minute, 50_000))
	}
	return f
}

// agentsHeader is the names of the columns shown on :agents.
func agentsHeader(t *testing.T, h *harness) string {
	t.Helper()
	for _, l := range strings.Split(ansi.Strip(h.view()), "\n") {
		if strings.HasPrefix(l, "│ NAME") {
			return strings.Join(strings.Fields(strings.Trim(l, "│")), " ")
		}
	}
	t.Fatalf("no header in\n%s", h.view())
	return ""
}

// D223: the meter is what a terminal below 120 columns has instead of the panel (Q3), so columns that
// change less go before it.
func TestActivityNarrow(t *testing.T) {
	const alert = 1000
	for _, c := range []struct {
		w, alert int
		cols     string
	}{
		{160, 0, "NAME PERSONA STATE STATUS TASK RUNTIME MODEL UNREAD ACTIVITY 1h TOKENS COST ACTIVE RESTARTS AGE"},
		{110, 0, "NAME PERSONA STATE STATUS TASK MODEL UNREAD ACTIVITY 1h TOKENS"},
		{110, alert, "NAME STATE STATUS TASK MODEL UNREAD ACTIVITY 1h TOKENS COST"},
		{80, 0, "NAME STATE STATUS TASK MODEL UNREAD TOKENS COST"},
		{80, alert, "NAME STATE STATUS TASK MODEL UNREAD COST"},
	} {
		h := newOpts(t, teamOfFour(c.alert), c.w, 20, Options{Activity: "column"})
		if got := agentsHeader(t, h); got != c.cols {
			t.Errorf("width %d, burn_alert %d:\n got %s\nwant %s", c.w, c.alert, got, c.cols)
		}
		// Nothing that stays is cut.
		h.has("cox-builder-1", "orchestrator", "claude-opus-5-6", "T-10")
		if c.alert > 0 {
			h.has("busy (burning)")
		}
		for _, l := range strings.Split(h.view(), "\n") {
			if strings.HasPrefix(l, "│") && ansi.StringWidth(l) != c.w {
				t.Errorf("width %d: a line of %d: %s", c.w, ansi.StringWidth(l), l)
			}
		}
	}
	// The order, one column at a time as the terminal narrows. One that fits again may come back.
	var order []string
	for w := 220; w >= 60; w-- {
		got := " " + agentsHeader(t, newOpts(t, teamOfFour(0), w, 20, Options{Activity: "column"})) + " "
		for _, c := range []string{"AGE", "RESTARTS", "COST", "RUNTIME", "ACTIVE", "PERSONA", "ACTIVITY", "TOKENS"} {
			if !strings.Contains(got, " "+c+" ") && !slices.Contains(order, c) {
				order = append(order, c)
			}
		}
	}
	if got := strings.Join(order, " "); got != "AGE RESTARTS COST RUNTIME ACTIVE PERSONA ACTIVITY TOKENS" {
		t.Errorf("dropped in the order %s", got)
	}
}

// D223: a sorted column stays when space runs out, but a meter below its 20 cells says little: it goes,
// and the rows stay sorted by the rate.
func TestActivityNarrowSorted(t *testing.T) {
	seen := map[bool]bool{}
	for w := 60; w <= 160; w++ {
		h := newOpts(t, teamOfFour(1000), w, 20, Options{Activity: "column"})
		h.keys("B")
		h.keys("B")
		n, shown := cells(agentLine(t, h, "│>")), strings.Contains(h.view(), "ACTIVITY")
		seen[shown] = true
		if shown != (n > 0) || shown && n < 20 {
			t.Errorf("width %d: header %v, %d cells", w, shown, n)
		}
		if got := h.rowKeys(); !strings.HasPrefix(got, "cox-builder-1,") {
			t.Errorf("width %d: sorted as %s", w, got)
		}
	}
	if !seen[true] || !seen[false] {
		t.Errorf("shown: %v", seen)
	}
	// Sorted, the meter outlasts TOKENS, as any sorted column does.
	s := newOpts(t, teamOfFour(0), 90, 20, Options{Activity: "column"})
	s.lacks("ACTIVITY")
	s.keys("B")
	if got := agentsHeader(t, s); !strings.Contains(got, "ACTIVITY") || strings.Contains(got, "TOKENS") {
		t.Errorf("90 columns, sorted by B: %s", got)
	}
	// What was dropped to keep the meter is back once the meter is gone.
	h := newOpts(t, teamOfFour(0), 80, 20, Options{Activity: "column"})
	h.keys("B")
	if got := agentsHeader(t, h); !strings.Contains(got, "TOKENS") || strings.Contains(got, "ACTIVITY") {
		t.Errorf("80 columns, sorted by B: %s", got)
	}
}

// A7 (D222): B sorts by the rate now, not by the window's tokens; as with T, B again reverses.
func TestSortByRate(t *testing.T) {
	f := activityFixture()
	f.snap.Turns = append(f.snap.Turns, turn("reviewer", 2*time.Hour, 9_000_000), turn("builder-2", 9*time.Minute, 30_000))
	h := newOpts(t, f, 200, 20, Options{Activity: "column"})
	h.keys("B")
	if got := h.rowKeys(); got != "reviewer,builder-1,builder-2" {
		t.Errorf("B: %s", got)
	}
	h.has("ACTIVITY 1h↑")
	h.keys("B")
	if got := h.rowKeys(); got != "builder-2,builder-1,reviewer" {
		t.Errorf("B again: %s", got)
	}
}

// A8 (T-4, D222): … before the turns, - for a remote agent, whose turns aren't here.
func TestActivityUnknown(t *testing.T) {
	f := activityFixture()
	f.snap.Agents = append(f.snap.Agents, AgentRow{Name: "far", State: "remote"})
	h := newOpts(t, f, 200, 20, Options{Activity: "column"})
	if l := agentLine(t, h, "far"); cells(l) != 0 {
		t.Errorf("remote: %s", l)
	}
	h.a.turnsIn = false
	h.a.recomputeTop()
	if l := agentLine(t, h, "builder-1"); cells(l) != 0 || strings.Count(l, "…") != 3 {
		t.Errorf("before the turns: %s", l)
	}
}

// A9 (Q1): no pulse. Refreshes within a minute draw the same meters.
func TestActivityHoldsStill(t *testing.T) {
	h := newOpts(t, activityFixture(), 200, 20, Options{Activity: "column", ActivityBurn: true})
	defer SetColorProfile(termenv.TrueColor)()
	meter := func() string {
		l := agentLine(t, h, "builder-1")
		return l[strings.Index(l, "▁"):strings.LastIndex(l, "█")]
	}
	was := meter()
	for range 5 {
		h.now = h.now.Add(time.Second)
		h.send(tickMsg{})
		h.send(spinMsg{})
		if meter() != was {
			t.Fatal("the meter moved")
		}
	}
}
