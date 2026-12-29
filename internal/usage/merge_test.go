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
// are those of a reader that starts afresh, and turns returned earlier stay as they were.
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
		var past []kept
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
				wakes = append(wakes[:len(wakes):len(wakes)], Wake{At: base.Add(time.Duration(sec) * time.Second), Agent: "a0", Kind: fmt.Sprint("k", sec), Task: "T-1"})
			case k == 10:
				windows = []Window{{Task: fmt.Sprint("T-", sec), Agent: "a1", From: base.Add(time.Duration(rnd.Intn(sec+1)) * time.Second)}}
			case k == 11:
				r.Prices = map[string]Price{"m": {Input: float64(rnd.Intn(3))}}
			case k == 12:
				os.WriteFile(src.Path, nil, 0o644) // begun anew, or gone
				if rnd.Intn(2) == 0 {
					os.Remove(src.Path)
					os.WriteFile(src.Path, []byte(line("again", sec)), 0o644)
				}
			case k == 13 && len(srcs) < 5:
				add()
			}
			got := attributed(t, r, srcs, wakes, windows)
			want := attributed(t, &Reader{Prices: r.Prices}, srcs, wakes, windows)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("seed %d:\n%+v\nwant\n%+v", seed, got, want)
			}
			past = append(past, kept{got, deepCopy(got)})
		}
		for _, p := range past {
			if !reflect.DeepEqual(p.got, p.copy) {
				t.Fatalf("seed %d: turns returned earlier were changed", seed)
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

// T-44: From and Rates on turns in time order give what Rate gives on all of them.
func TestRates(t *testing.T) {
	now := base.Add(time.Hour)
	var turns []Turn
	for m := range 70 { // the last ones are after now
		turns = append(turns, Turn{Agent: fmt.Sprint("a", m%2), Time: base.Add(time.Duration(m) * time.Minute), In: int64(m)})
	}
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

// T-44: the log is read again when it has changed, and only then.
func TestWakeLogReread(t *testing.T) {
	path := filepath.Join(t.TempDir(), "typed.jsonl")
	l := &WakeLog{}
	read := func(want int) []Wake {
		t.Helper()
		ws, err := l.Read(path)
		if err != nil || len(ws) != want {
			t.Fatalf("%d wakes, %v; want %d", len(ws), err, want)
		}
		return ws
	}
	read(0)
	for i := range 3 { // each right after the other, so the times alone don't tell them apart
		if err := LogWake(path, Wake{At: base, Agent: "a", Kind: "mail"}); err != nil {
			t.Fatal(err)
		}
		read(i + 1)
	}
	old := time.Now().Add(-time.Hour)
	os.Chtimes(path, old, old)
	if a, b := read(3), read(3); &a[0] != &b[0] {
		t.Fatal("an unchanged log was read again")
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
