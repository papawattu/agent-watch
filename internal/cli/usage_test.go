package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"agent-watch/internal/usage"
)

// usageEnv is a project where the orchestrator ran on claude-code and qa on pi, with their
// transcripts where the harnesses put them (HOME is a temp dir).
func usageEnv(t *testing.T) *env {
	e := initialised(t)
	home := t.TempDir()
	e.vars["HOME"] = home
	e.clk = time.Date(2026, 12, 5, 9, 30, 0, 0, time.UTC)
	fixture := func(name string) []byte {
		raw, err := os.ReadFile(filepath.Join("..", "usage", "testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	put := func(path string, raw []byte) {
		os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	state := filepath.Join(e.root, ".aw", "state")
	id := "11111111-1111-4111-8111-111111111111"
	put(filepath.Join(home, ".claude", "projects", "-w", id+".jsonl"), fixture("claude.jsonl"))
	put(filepath.Join(home, ".claude", "projects", "-w", "22222222-2222-4222-8222-222222222222.jsonl"), fixture("claude.jsonl"))
	put(filepath.Join(state, "orchestrator.sessions.jsonl"), []byte(`{"id":"`+id+`","runtime":"claude-code","model":"claude-opus-5-5","started":"2026-12-05T08:59:00Z"}`+"\n"))
	put(filepath.Join(state, "qa.sessions.jsonl"), []byte(`{"id":"p1","runtime":"pi","started":"2026-12-05T07:59:00Z"}`+"\n"))
	put(filepath.Join(state, "qa.sessions", "s.jsonl"), fixture("pi.jsonl"))
	return e
}

// C1: aw usage by agent and by model, as a table and as JSON.
func TestUsageCLI(t *testing.T) {
	t.Parallel()
	e := usageEnv(t)
	out := e.run("", "usage")
	for _, want := range []string{"AGENT", "TURNS", "TOKENS", "COST", "orchestrator", "qa", "$0.00", "-"} {
		if !strings.Contains(out, want) {
			t.Fatalf("usage lacks %q:\n%s", want, out)
		}
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(e.run("", "usage", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0]["key"] != "orchestrator" || rows[0]["turns"] != float64(2) || rows[0]["out"] != float64(400) ||
		rows[0]["cost_known"] != false || rows[1]["key"] != "qa" || rows[1]["tokens"] != float64(13921+27040) || rows[1]["tool_errors"] != float64(1) {
		t.Fatalf("json: %v", rows)
	}
	recent := e.run("", "usage", "--since", "1h", "--json")
	if strings.Contains(recent, `"qa"`) || !strings.Contains(recent, `"orchestrator"`) {
		t.Fatalf("--since 1h keeps only the claude turns (09:00), not pi's (08:00):\n%s", recent)
	}
	if out := e.run("", "usage", "--by", "model"); !strings.Contains(out, "claude-opus-5-5") || !strings.Contains(out, "qwen3.8-27b") || !strings.Contains(out, "MODEL") {
		t.Fatalf("--by model:\n%s", out)
	}
	e.fails("", "period", "usage", "--since", "yesterday")
	e.fails("", "--by", "usage", "--by", "colour")
	os.WriteFile(filepath.Join(e.root, ".aw", "aw.toml"), append(mustRead(t, filepath.Join(e.root, ".aw", "aw.toml")),
		[]byte("\n[prices.\"claude-opus-5-5\"]\ninput = 5\noutput = 25\ncache_write = 10\ncache_read = 0.5\n")...), 0o644)
	if out := e.run("", "usage"); !strings.Contains(out, "$0.36") {
		t.Fatalf("priced: %s", out)
	}
}

// T-39 (D245): cold starts per agent, in the table at 80 columns and in --json, for the period.
func TestUsageColdStarts(t *testing.T) {
	t.Parallel()
	e := usageEnv(t)
	turn := func(id, at string, read, write int) string {
		return fmt.Sprintf(`{"type":"assistant","timestamp":"2026-12-05T%s:00.000Z","message":{"id":%q,"model":"claude-opus-5-5","content":[],"usage":{"input_tokens":2,"output_tokens":9,"cache_read_input_tokens":%d,"cache_creation_input_tokens":%d,"cache_creation":{"ephemeral_1h_input_tokens":%d,"ephemeral_5m_input_tokens":0}}}}`, at, id, read, write, write) + "\n"
	}
	boundary := `{"type":"system","subtype":"compact_boundary"}` + "\n"
	path := filepath.Join(e.vars["HOME"], ".claude", "projects", "-w", "11111111-1111-4111-8111-111111111111.jsonl")
	os.WriteFile(path, []byte(turn("a", "04:00", 0, 90_000)+turn("b", "06:00", 11_000, 80_000)+turn("c", "07:30", 11_000, 81_000)+
		boundary+turn("d", "07:31", 11_000, 20_000)+turn("e", "09:20", 11_000, 21_000)), 0o644)

	table := func(args ...string) map[string]string {
		t.Helper()
		_, cache, ok := strings.Cut(e.run("", append([]string{"usage"}, args...)...), "\n\n")
		if !ok {
			t.Fatal("no second table")
		}
		out := map[string]string{}
		for _, l := range strings.Split(cache, "\n") {
			if len(l) > 80 {
				t.Errorf("wider than 80 columns: %q", l)
			}
			if f := strings.Fields(l); len(f) > 0 {
				out[f[0]] = strings.Join(f[1:], " ")
			}
		}
		return out
	}
	got := table()
	if got["AGENT"] != "CACHE COLD REWRITTEN OTHER REBUILDS" || got["orchestrator"] != "1h 3 179.0k 1 compaction" || got["qa"] != "unknown - - -" {
		t.Fatalf("all: %q", got)
	}
	// The turn before the period still tells that its first turn was cold.
	if got := table("--since", "1h"); got["orchestrator"] != "1h 1 20.0k -" {
		t.Fatalf("--since 1h: %q", got)
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(e.run("", "usage", "--json")), &rows); err != nil {
		t.Fatal(err)
	}
	if o := rows[0]; o["cold_starts"] != float64(3) || o["cold_tokens"] != float64(179_000) || fmt.Sprint(o["rebuilds"]) != "map[compaction:1]" || fmt.Sprint(o["cache_lifetimes"]) != "[1h]" {
		t.Fatalf("json: %v", o)
	}
	if q := rows[1]; q["cold_starts"] != nil || fmt.Sprint(q["cache_lifetimes"]) != "[unknown]" {
		t.Fatalf("json without a lifetime: %v", q)
	}
	if out := e.run("", "usage", "--by", "model"); strings.Contains(out, "REWRITTEN") {
		t.Fatalf("the cache table is per agent:\n%s", out)
	}
}

// T-46 (D252): cold starts by a lifetime from aw.toml, and a pi agent's heartbeat in --by wake.
func TestUsagePiCache(t *testing.T) {
	t.Parallel()
	e := usageEnv(t)
	turn := func(at string, in, read int) string {
		return `{"type":"message","timestamp":"2026-12-05T` + at + `:02.000Z","message":{"role":"assistant","provider":"llama","model":"m","content":[],` +
			fmt.Sprintf(`"usage":{"input":%d,"output":3,"cacheRead":%d,"cacheWrite":0}}}`, in, read) + "\n"
	}
	state := filepath.Join(e.root, ".aw", "state")
	os.WriteFile(filepath.Join(state, "qa.sessions", "s.jsonl"), []byte(turn("08:00", 40_000, 0)+turn("08:25", 100, 40_000)+turn("09:10", 40_200, 0)), 0o644)
	for _, w := range []usage.Wake{
		{At: time.Date(2026, 12, 5, 7, 59, 0, 0, time.UTC), Agent: "qa", Kind: "kickoff"},
		{At: time.Date(2026, 12, 5, 8, 25, 0, 0, time.UTC), Agent: "qa", Kind: usage.Heartbeat, Detail: "1"},
		{At: time.Date(2026, 12, 5, 9, 10, 0, 0, time.UTC), Agent: "qa", Kind: "prompt"},
	} {
		if err := usage.LogWake(filepath.Join(state, "typed.jsonl"), w); err != nil {
			t.Fatal(err)
		}
	}
	line := func(first string, args ...string) string {
		t.Helper()
		out := ""
		for _, l := range strings.Split(e.run("", append([]string{"usage"}, args...)...), "\n") {
			if f := strings.Fields(l); len(f) > 0 && f[0] == first {
				out = strings.Join(f[1:], " ") // the last table's
			}
		}
		return out
	}
	if got := line("heartbeat", "--by", "wake"); !strings.HasPrefix(got, "1 100 3 40.0k") {
		t.Errorf("heartbeat: %q", got)
	}
	if got := line("qa"); got != "unknown - - 1 unknown" {
		t.Errorf("without a lifetime: %q", got)
	}
	toml := filepath.Join(e.root, ".aw", "aw.toml")
	os.WriteFile(toml, append(mustRead(t, toml), []byte("\n[endpoints.llama]\ncache_life = \"30m\"\n")...), 0o644)
	if got := line("qa"); got != "30m 1 40.1k -" {
		t.Errorf("with one: %q", got)
	}
	b, err := newTUIBackend(e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, ""))
	if err != nil {
		t.Fatal(err)
	}
	turns, err := b.Turns()
	if err != nil || turns[len(turns)-1].Rebuild != usage.Expired {
		t.Errorf("the TUI's: %+v, %v", turns, err)
	}
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// V3: the TUI backend loads the same turns, incrementally.
func TestTUIBackendTurns(t *testing.T) {
	t.Parallel()
	e := usageEnv(t)
	b, err := newTUIBackend(e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, ""))
	if err != nil {
		t.Fatal(err)
	}
	if s, err := b.Load(); err != nil || len(s.Turns) != 0 || b.usage.BytesRead != 0 {
		t.Fatalf("Load read %d bytes of transcripts, %d turns, %v: they are Turns' to read (T-4)", b.usage.BytesRead, len(s.Turns), err)
	}
	ts, err := b.Turns()
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) != 4 {
		t.Fatalf("turns: %d", len(ts))
	}
	read := b.usage.BytesRead
	if ts, _ = b.Turns(); len(ts) != 4 || b.usage.BytesRead != read {
		t.Fatalf("second read: %d turns, %d more bytes", len(ts), b.usage.BytesRead-read)
	}
}

// T-5 (D217): switching away and back keeps the project's parsed transcripts and plans.
func TestTUIBackendSwitchKeepsCaches(t *testing.T) {
	t.Parallel()
	e := usageEnv(t)
	e.vars["XDG_STATE_HOME"] = t.TempDir()
	home, other := filepath.Join(e.root, ".aw"), projectIn(t, e, "other")
	b := e.backend("")
	if ts, err := b.Turns(); err != nil || len(ts) != 4 {
		t.Fatalf("%d turns, %v", len(ts), err)
	}
	usage, plans, read := b.usage, b.plans, b.usage.BytesRead
	if err := b.Switch(other); err != nil {
		t.Fatal(err)
	}
	if ts, err := b.Turns(); err != nil || len(ts) != 0 || b.usage == usage || b.plans == plans {
		t.Fatalf("the other project shows this one's: %d turns, %v", len(ts), err)
	}
	toml := filepath.Join(home, "aw.toml") // edited while another project was shown
	os.WriteFile(toml, []byte(strings.Replace(string(mustRead(t, toml)), "[settings]", "[settings]\nplans_exclude = [\"old/**\"]", 1)), 0o644)
	if err := b.Switch(home); err != nil {
		t.Fatal(err)
	}
	if ts, err := b.Turns(); err != nil || len(ts) != 4 || b.usage.BytesRead != read {
		t.Fatalf("back again: %d turns, %d bytes read again, %v", len(ts), b.usage.BytesRead-read, err)
	}
	if b.plans != plans || strings.Join(b.plans.Exclude, ",") != "old/**" {
		t.Fatalf("plans: kept %v, exclude %v", b.plans == plans, b.plans.Exclude)
	}
}

// T-5 (D217): the Loops are kept across a switch too, for as long as they would be without one
// (kubectl is the slowest part of showing a project again), unless aw.toml has changed.
func TestTUIBackendSwitchKeepsLoops(t *testing.T) {
	t.Parallel()
	e := coxEnv(t)
	e.vars["XDG_STATE_HOME"] = t.TempDir()
	home, other := filepath.Join(e.root, ".aw"), projectIn(t, e, "other")
	b := e.backend("")
	if s := load(t, b); len(s.Loops) != 5 {
		t.Fatalf("%d loops", len(s.Loops))
	}
	back := func() (loops, listed int) {
		t.Helper()
		if err := b.Switch(other); err != nil {
			t.Fatal(err)
		}
		if s := load(t, b); len(s.Loops) != 0 {
			t.Fatalf("the other project shows this one's loops: %d", len(s.Loops))
		}
		n := len(e.ran)
		if err := b.Switch(home); err != nil {
			t.Fatal(err)
		}
		return len(load(t, b).Loops), len(e.ran) - n
	}
	if loops, listed := back(); loops != 5 || listed != 0 {
		t.Fatalf("within the poll: %d loops, listed %d times", loops, listed)
	}
	e.clk = e.clk.Add(time.Minute)
	if loops, listed := back(); loops != 5 || listed == 0 {
		t.Fatalf("after the poll: %d loops, listed %d times", loops, listed)
	}
	toml := filepath.Join(home, "aw.toml")
	os.Chtimes(toml, e.clk, e.clk.Add(time.Hour))
	if loops, listed := back(); loops != 5 || listed == 0 {
		t.Fatalf("aw.toml changed: %d loops, listed %d times", loops, listed)
	}
}

// T-5 (D217): a TUI saves what it read when it ends, and the next one reads only what's new.
func TestTUIBackendColdResume(t *testing.T) {
	t.Parallel()
	e := usageEnv(t)
	d := e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "")
	b, err := newTUIBackend(d)
	if err != nil {
		t.Fatal(err)
	}
	want, err := b.Turns()
	if err != nil || len(want) != 4 {
		t.Fatalf("%d turns, %v", len(want), err)
	}
	b.mu.Lock() // a Load that hangs mustn't keep the TUI from ending
	b.saveUsage()
	b.mu.Unlock()
	if _, err := os.Stat(filepath.Join(e.root, ".aw", "state", "usage-offsets.json")); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"assistant","timestamp":"2026-12-05T09:20:00.000Z","message":{"id":"msg_9","model":"claude-opus-5-5","content":[],"usage":{"input_tokens":1,"output_tokens":1}}}` + "\n"
	f, err := os.OpenFile(filepath.Join(e.vars["HOME"], ".claude", "projects", "-w", "11111111-1111-4111-8111-111111111111.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(line)
	f.Close()
	cold := e.backend("")
	if ts, err := cold.Turns(); err != nil || len(ts) != 5 || cold.usage.BytesRead != int64(len(line)) {
		t.Fatalf("cold: %d turns, %d bytes read (want %d), %v", len(ts), cold.usage.BytesRead, len(line), err)
	}
	if ts, _ := cold.Turns(); len(ts) != 5 || cold.usage.BytesRead != int64(len(line)) {
		t.Fatalf("a refresh went back to the saved state: %d turns, %d bytes read", len(ts), cold.usage.BytesRead)
	}
}

// pump runs cmd and gives m its message, then does the same with what Update returns, depth times.
func pump(m tea.Model, cmd tea.Cmd, depth int) {
	if cmd == nil || depth == 0 {
		return
	}
	msg := cmd()
	if cs, ok := msg.(tea.BatchMsg); ok {
		for _, c := range cs {
			pump(m, c, depth)
		}
		return
	}
	_, next := m.Update(msg)
	pump(m, next, depth-1)
}

// T-5: a big read is saved at once, so a killed TUI doesn't lose it; aw tui saves the rest when it ends.
// Not parallel: aw tui sets the skin and the colours, which the whole package shares.
func TestTUIUsageSaved(t *testing.T) {
	e := usageEnv(t)
	state := filepath.Join(e.root, ".aw", "state", "usage-offsets.json")
	b := e.backend("")
	b.Turns()
	if _, err := os.Stat(state); err == nil {
		t.Fatal("a small read is written on every refresh")
	}
	d := e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "")
	d.RunTUI = func(m tea.Model) error {
		pump(m, m.Init(), 2) // the load, then the turns
		return nil
	}
	c := tuiCmd(d)
	c.SetArgs([]string{})
	if err := c.Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(state); err != nil {
		t.Fatalf("not saved when the TUI ends: %v", err)
	}
	os.Remove(state)
	pi := filepath.Join(e.root, ".aw", "state", "qa.sessions", "big.jsonl")
	os.WriteFile(pi, bytes.Repeat([]byte(`{"type":"other"}`+"\n"), saveEvery/10), 0o644)
	b.Turns()
	if _, err := os.Stat(state); err != nil {
		t.Fatalf("a big read isn't saved: %v", err)
	}
}

// T-5: aw usage --since doesn't open a transcript that ended before the period.
func TestUsageSinceSkipsOld(t *testing.T) {
	t.Parallel()
	e := usageEnv(t)
	pi := filepath.Join(e.root, ".aw", "state", "qa.sessions", "s.jsonl")
	os.WriteFile(pi, append([]byte("junk\n"), mustRead(t, pi)...), 0o644)
	os.Chtimes(pi, e.clk, e.clk.Add(-2*time.Hour))
	if out := e.run("", "usage"); !strings.Contains(out, "1 transcript lines didn't parse") {
		t.Fatalf("all:\n%s", out)
	}
	if out := e.run("", "usage", "--since", "1h"); strings.Contains(out, "didn't parse") || !strings.Contains(out, "orchestrator") {
		t.Fatalf("the old transcript was read:\n%s", out)
	}
}

// T-4: while a transcript parse is under way, Load and Switch don't wait for it, and the switched
// project's own turns don't either.
func TestTUIBackendLoadDuringTurns(t *testing.T) {
	t.Parallel()
	e := usageEnv(t)
	e.vars["XDG_STATE_HOME"] = t.TempDir()
	other := projectIn(t, e, "other")
	b := e.backend("")
	parsing := b.usage
	parsing.mu.Lock() // a parse that doesn't end
	stuck, began, getenv := make(chan int), make(chan bool, 100), b.d.Getenv
	b.d.Getenv = func(k string) string { // Turns asks for the transcripts' home, holding b.mu
		select {
		case began <- true:
		default:
		}
		return getenv(k)
	}
	go func() { ts, _ := b.Turns(); stuck <- len(ts) }()
	<-began
	done := make(chan error)
	go func() {
		_, err := b.Load()
		if err == nil {
			err = b.Switch(other)
		}
		if err == nil {
			_, err = b.Turns()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Load waits for the transcript parse")
	}
	parsing.mu.Unlock()
	<-stuck
}

// T-4: prices edited in aw.toml reach the turns read after the reload, as before the split.
func TestTUIBackendTurnsPrices(t *testing.T) {
	t.Parallel()
	e := usageEnv(t)
	b := e.backend("")
	toml := filepath.Join(e.root, ".aw", "aw.toml")
	os.WriteFile(toml, append(mustRead(t, toml), []byte("\n[prices.\"claude-opus-5-5\"]\ninput = 5\noutput = 25\n")...), 0o644)
	os.Chtimes(toml, e.clk, e.clk.Add(time.Hour))
	if _, err := b.Load(); err != nil {
		t.Fatal(err)
	}
	ts, err := b.Turns()
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range ts {
		if x.Agent == "orchestrator" && !x.CostKnown {
			t.Fatalf("no cost with a price set: %+v", x)
		}
	}
}

// The TUI runs loads on overlapping goroutines (a tick during a slow load); they share the
// backend's caches, so they must not race (crashed with "concurrent map writes" in usage).
func TestTUIBackendConcurrentLoads(t *testing.T) {
	t.Parallel()
	e := usageEnv(t)
	b, err := newTUIBackend(e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, ""))
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(3)
		go func() { defer wg.Done(); b.Load() }()
		go func() { defer wg.Done(); b.Turns() }()
		go func() { defer wg.Done(); b.PlanFile("none.md") }()
	}
	wg.Wait()
	if _, err := b.Load(); err != nil {
		t.Fatalf("after concurrent loads: %v", err)
	}
	if ts, err := b.Turns(); err != nil || len(ts) != 4 {
		t.Fatalf("after concurrent reads: %d turns, %v", len(ts), err)
	}
}

// C1 (cycle 17): wake reasons and tasks from the typed log and the task board.
func TestUsageByWakeAndTask(t *testing.T) {
	t.Parallel()
	e := usageEnv(t)
	typed := filepath.Join(e.root, ".aw", "state", "typed.jsonl")
	os.WriteFile(typed, []byte(`{"at":"2026-12-05T08:59:30Z","agent":"orchestrator","kind":"mail","detail":"question","task":"T-1"}`+"\n"+
		`{"at":"2026-12-05T07:00:00Z","agent":"qa","kind":"kickoff"}`+"\n"), 0o644)
	out := e.run("", "usage", "--by", "wake")
	for _, want := range []string{"WAKE", "mail: question", "kickoff"} {
		if !strings.Contains(out, want) {
			t.Fatalf("--by wake lacks %q:\n%s", want, out)
		}
	}
	var rows []map[string]any
	json.Unmarshal([]byte(e.run("", "usage", "--by", "task", "--json")), &rows)
	if len(rows) != 2 || rows[0]["key"] != "" || rows[0]["turns"] != float64(2) || rows[1]["key"] != "T-1" || rows[1]["turns"] != float64(2) {
		t.Fatalf("--by task: %v", rows)
	}
}

// W4 (D75): aw prompt logs a prompt wake.
func TestPromptLogsWake(t *testing.T) {
	t.Parallel()
	e := mainTeam(t)
	e.run("", "up")
	e.run("", "prompt", "architect", "hi")
	ws, err := usage.ReadWakes(filepath.Join(e.root, ".aw", "state", "typed.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if len(ws) != 1 || ws[0].Agent != "architect" || ws[0].Kind != "prompt" {
		t.Fatalf("wakes: %+v", ws)
	}
}

// B3: daily_budget and [prices] in aw.toml reach the watcher; budget alerts are on.
func TestWatchBudgetFromConfig(t *testing.T) {
	t.Parallel()
	e := usageEnv(t)
	cfg := filepath.Join(e.root, ".aw", "aw.toml")
	raw := strings.Replace(string(mustRead(t, cfg)), "[settings]", "[settings]\ndaily_budget = 0.1", 1)
	raw += "\n[prices.\"claude-opus-5-5\"]\ninput = 5\noutput = 25\ncache_write = 10\ncache_read = 0.5\n"
	os.WriteFile(cfg, []byte(raw), 0o644)
	out := e.run("", "watch", "--once")
	if !strings.Contains(out, "BUDGET Daily budget passed: $0.36 of $0.10") {
		t.Fatalf("watch output:\n%s", out)
	}
	if out := e.run("", "mail", "inbox"); !strings.Contains(out, "Daily budget passed") {
		t.Fatalf("human inbox:\n%s", out)
	}
	if out := e.run("", "watch", "--once"); strings.Contains(out, "BUDGET") {
		t.Fatalf("once a day:\n%s", out)
	}
}

// D204: aw usage says how many wakes the watcher saved, from the wake log.
func TestUsageWakesSaved(t *testing.T) {
	t.Parallel()
	e := usageEnv(t)
	typed := filepath.Join(e.root, ".aw", "state", "typed.jsonl")
	os.WriteFile(typed, []byte(`{"at":"2026-12-05T08:59:30Z","agent":"orchestrator","kind":"skip","detail":"status"}`+"\n"+
		`{"at":"2026-12-05T08:59:40Z","agent":"orchestrator","kind":"batch","detail":"2"}`+"\n"+
		`{"at":"2026-12-05T08:59:40Z","agent":"orchestrator","kind":"mail","detail":"question"}`+"\n"), 0o644)
	if out := e.run("", "usage"); !strings.Contains(out, "Wakes saved: 2 (1 mail not woken for: status 1; 1 by batching)") {
		t.Fatalf("usage:\n%s", out)
	}
	if out := e.run("", "usage", "--by", "wake"); strings.Contains(out, "\nskip") || strings.Contains(out, "\nbatch") {
		t.Fatalf("skip and batch aren't wakes:\n%s", out)
	}
}

// D204: nudge_skip and nudge_delay reach the watcher.
func TestNudgeSettingsWiring(t *testing.T) {
	t.Parallel()
	e := gitProject(t)
	os.WriteFile(filepath.Join(e.root, ".aw", "aw.toml"), []byte("[team]\norchestrator = 1\n"), 0o644)
	w := e.project().watcher(e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, ""))
	if strings.Join(w.NudgeSkip, ",") != "status,done" || w.NudgeDelay != 20*time.Second {
		t.Fatalf("defaults: %v %v", w.NudgeSkip, w.NudgeDelay)
	}
	os.WriteFile(filepath.Join(e.root, ".aw", "aw.toml"), []byte("[team]\norchestrator = 1\n[settings]\nnudge_skip = []\nnudge_delay = \"3s\"\n"), 0o644)
	w = e.project().watcher(e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, ""))
	if len(w.NudgeSkip) != 0 || w.NudgeDelay != 3*time.Second {
		t.Fatalf("set: %v %v", w.NudgeSkip, w.NudgeDelay)
	}
}
