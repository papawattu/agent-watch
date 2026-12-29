package usage

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// line is one Claude Code message at sec seconds after nine.
func line(id string, sec int, tools ...string) string {
	var bs []string
	for _, x := range tools {
		bs = append(bs, fmt.Sprintf(`{"type":"tool_use","id":%q,"name":"Bash"}`, x))
	}
	return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"id":%q,"model":"m","content":[%s],"usage":{"input_tokens":1,"output_tokens":2}}}`,
		base.Add(time.Duration(sec)*time.Second).Format(time.RFC3339Nano), id, strings.Join(bs, ",")) + "\n"
}

func failed(tool string) string {
	return fmt.Sprintf(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":%q,"is_error":true}]}}`, tool) + "\n"
}

var base = time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)

func attributed(t *testing.T, r *Reader, srcs []Source, wakes []Wake, windows []Window) []Turn {
	t.Helper()
	ts, err := r.Attributed(srcs, wakes, windows)
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

// T-44: however the transcripts, the wakes, the windows, the prices and the sources change, the turns
// are those of a reader that starts afresh, also after a restart. The turns returned last stay as they were while the next
// ones are made, and those before them for ever after Forget.
func TestAttributedAsAfresh(t *testing.T) {
	for seed := range int64(40) {
		rnd := rand.New(rand.NewSource(seed))
		dir := t.TempDir()
		var srcs []Source
		add := func() {
			p := filepath.Join(dir, fmt.Sprintf("%d.jsonl", len(srcs)))
			os.WriteFile(p, nil, 0o644)
			srcs = append(srcs, Source{Agent: fmt.Sprintf("a%d", len(srcs)%2), Runtime: "claude-code", Path: p})
		}
		add()
		add()
		var wakes []Wake
		var windows []Window
		r := &Reader{}
		sec, n := 0, 0
		var tools []string
		type kept struct{ got, copy []Turn }
		var last kept
		var forgotten []kept
		for range 60 {
			src := srcs[rnd.Intn(len(srcs))]
			switch k := rnd.Intn(14); {
			case k < 5: // a message, at times earlier than the last one of another transcript
				sec += rnd.Intn(4)
				n++
				tool := fmt.Sprintf("t%d", n)
				tools = append(tools, tool)
				appendTo(t, src.Path, line(fmt.Sprintf("m%d", n), sec-rnd.Intn(3), tool))
			case k < 7: // one more tool of a message, perhaps an old one
				appendTo(t, src.Path, line(fmt.Sprintf("m%d", rnd.Intn(n+1)), sec, fmt.Sprintf("more%d", rnd.Int())))
			case k < 9 && len(tools) > 0:
				appendTo(t, src.Path, failed(tools[rnd.Intn(len(tools))]))
			case k == 9:
				sec++
				w := Wake{At: base.Add(time.Duration(sec) * time.Second), Agent: "a0", Kind: fmt.Sprint("k", sec), Task: "T-1"}
				if rnd.Intn(2) == 0 { // D249: which turn answers it depends on the turns before
					w.Kind, w.Task = Heartbeat, ""
				}
				wakes = append(wakes[:len(wakes):len(wakes)], w)
			case k == 10:
				windows = []Window{{Task: fmt.Sprint("T-", sec), Agent: "a1", From: base.Add(time.Duration(rnd.Intn(sec+1)) * time.Second)}}
			case k == 11:
				r.Prices = map[string]Price{"m": {Input: float64(rnd.Intn(3))}}
				r.Lives = Lives{Agents: map[string]time.Duration{"a0": time.Duration(rnd.Intn(3)) * time.Second}} // D252
			case k == 12:
				if rnd.Intn(2) == 0 { // gone, and begun anew after a refresh
					os.Remove(src.Path)
					attributed(t, r, srcs, wakes, windows)
					last = kept{} // its second call after comes below
				}
				os.WriteFile(src.Path, nil, 0o644)
			case k == 13 && rnd.Intn(2) == 0: // D249: said on the turn before it
				appendTo(t, src.Path, `{"type":"system","subtype":"compact_boundary"}`+"\n")
			case k == 13 && len(srcs) < 5:
				add()
			}
			got := attributed(t, r, srcs, wakes, windows)
			want := attributed(t, &Reader{Prices: r.Prices, Lives: r.Lives}, srcs, wakes, windows)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("seed %d:\n%+v\nwant\n%+v", seed, got, want)
			}
			if !reflect.DeepEqual(last.got, last.copy) {
				t.Fatalf("seed %d: the turns the caller still has were changed", seed)
			}
			if rnd.Intn(8) == 0 && len(got) > 0 && len(last.got) > 0 && &got[0] != &last.got[0] {
				r.Forget()
				forgotten = append(forgotten, last)
			}
			last = kept{got, deepCopy(got)}
			if rnd.Intn(8) == 0 { // the TUI ends and starts again
				state := filepath.Join(dir, "state.json")
				r.unsaved = 1 // also with nothing new, so that state is as r is
				if err := r.Save(state, 1); err != nil {
					t.Fatal(err)
				}
				r = &Reader{Prices: r.Prices, Lives: r.Lives}
				r.Restore(state)
			}
		}
		for _, p := range forgotten {
			if !reflect.DeepEqual(p.got, p.copy) {
				t.Fatalf("seed %d: turns from before a Forget were changed", seed)
			}
		}
	}
}

func deepCopy(ts []Turn) []Turn {
	out := append([]Turn{}, ts...)
	for i := range out {
		if out[i].Tools != nil {
			out[i].Tools = append([]string{}, out[i].Tools...)
		}
	}
	return out
}

// T-44: after a restart, a change that goes back in time (a tool call that fails late) keeps the later
// turns of a transcript that has had nothing new since.
func TestAttributedAfterRestore(t *testing.T) {
	dir := t.TempDir()
	busy, idle := filepath.Join(dir, "busy.jsonl"), filepath.Join(dir, "idle.jsonl")
	os.WriteFile(busy, []byte(line("m1", 0, "tb")), 0o644)
	os.WriteFile(idle, []byte(line("m2", 300)), 0o644)
	srcs := []Source{{Agent: "busy", Runtime: "claude-code", Path: busy}, {Agent: "idle", Runtime: "claude-code", Path: idle}}
	r, state := &Reader{}, filepath.Join(dir, "state.json")
	attributed(t, r, srcs, nil, nil)
	if err := r.Save(state, 1); err != nil {
		t.Fatal(err)
	}
	r = &Reader{}
	r.Restore(state)
	attributed(t, r, srcs, nil, nil)
	appendTo(t, busy, failed("tb"))
	if ts := attributed(t, r, srcs, nil, nil); len(ts) != 2 || ts[0].ToolErrors != 1 || ts[1].Agent != "idle" {
		t.Errorf("the idle agent's turn is gone: %+v", ts)
	}
}

// T-44: the work follows what is new, not how much there is. With nothing new it is none.
func TestAttributedWork(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.jsonl")
	var b strings.Builder
	for i := range 5000 {
		b.WriteString(line(fmt.Sprintf("m%d", i), i, fmt.Sprintf("t%d", i)))
	}
	os.WriteFile(path, []byte(b.String()), 0o644)
	srcs := []Source{{Agent: "a", Runtime: "claude-code", Path: path}}
	wakes := []Wake{{At: base, Agent: "a", Kind: "kickoff"}}
	windows := []Window{{Task: "T-1", Agent: "a", From: base}}
	r := &Reader{}
	first := attributed(t, r, srcs, wakes, windows)
	did := func(what string, wakes []Wake, most int) []Turn {
		t.Helper()
		before := r.Redone
		ts := attributed(t, r, srcs, wakes, append([]Window{}, windows...))
		if n := r.Redone - before; n > most {
			t.Errorf("%s: %d turns done again, want at most %d", what, n, most)
		}
		return ts
	}
	if ts := did("nothing new", append([]Wake{}, wakes...), 0); &ts[0] != &first[0] {
		t.Error("nothing new, but another slice")
	}
	appendTo(t, path, line("new", 5000))
	did("one message", wakes, 1)
	appendTo(t, path, failed("t4990"))
	did("a tool of ten messages ago failed", wakes, 11)
	did("a wake", append(wakes, Wake{At: base.Add(4995 * time.Second), Agent: "a", Kind: "mail"}), 6)
}

// D249, T-44: when a heartbeat has its answer, a turn that comes later isn't another one, also when only
// that turn is new. And a compaction changes a turn that was read before.
func TestAttributedHeartbeat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.jsonl")
	os.WriteFile(path, []byte(line("m1", 0)+line("beat", 101)), 0o644)
	srcs := []Source{{Agent: "a", Runtime: "claude-code", Path: path}}
	wakes := []Wake{{At: base, Agent: "a", Kind: "work"}, {At: base.Add(100 * time.Second), Agent: "a", Kind: Heartbeat}}
	r := &Reader{}
	attributed(t, r, srcs, wakes, nil)
	appendTo(t, path, line("m3", 200))
	ts := attributed(t, r, srcs, wakes, nil)
	if ts[1].Wake != Heartbeat || ts[2].Wake != "work" {
		t.Errorf("wakes %q, %q", ts[1].Wake, ts[2].Wake)
	}
	appendTo(t, path, `{"type":"system","subtype":"compact_boundary"}`+"\n")
	if ts = attributed(t, r, srcs, wakes, nil); !ts[2].Compacted {
		t.Error("the compaction isn't said")
	}
}

// T-44: From and Rates on turns in time order give what Rate gives on all of them.
func TestRates(t *testing.T) {
	now := base.Add(time.Hour)
	var turns []Turn
	for m := range 70 { // the last ones are after now
		turns = append(turns, Turn{Agent: fmt.Sprint("a", m%2), Time: base.Add(time.Duration(m) * time.Minute), In: int64(m)})
	}
	turns[55].Wake = Heartbeat // D249: in neither
	byAgent := map[string][]Turn{}
	for _, x := range turns {
		byAgent[x.Agent] = append(byAgent[x.Agent], x)
	}
	got := Rates(turns, now)
	for name, ts := range byAgent {
		if !near(got[name], Rate(ts, now)) {
			t.Errorf("%s: %v, want %v", name, got[name], Rate(ts, now))
		}
	}
	if ts := From(turns, base.Add(3*time.Minute)); len(ts) != 67 || ts[0].In != 3 {
		t.Errorf("From is inclusive: %d turns", len(ts))
	}
}

// As many turns as coxswain had on 2026-12-29: nothing new, and one message more.
func BenchmarkAttributed(b *testing.B) {
	const n = 70_000
	path := filepath.Join(b.TempDir(), "c.jsonl")
	var s strings.Builder
	for i := range n {
		s.WriteString(line(fmt.Sprintf("m%d", i), i))
	}
	os.WriteFile(path, []byte(s.String()), 0o644)
	srcs := []Source{{Agent: "a", Runtime: "claude-code", Path: path}}
	r := &Reader{}
	r.Attributed(srcs, nil, nil)
	b.Run("same", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			r.Attributed(srcs, nil, nil)
		}
	})
	b.Run("one more", func(b *testing.B) {
		b.ReportAllocs()
		f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		defer f.Close()
		for i := n; b.Loop(); i++ {
			f.WriteString(line(fmt.Sprintf("m%d", i), i))
			r.Attributed(srcs, nil, nil)
		}
	})
}
