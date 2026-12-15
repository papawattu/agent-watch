package usage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// W1 (D76): each turn gets the agent's last wake, and a task from the wake or the one open window.
func TestAttribute(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 12, 5, h, m, 0, 0, time.UTC) }
	wakes := []Wake{
		{At: at(9, 0), Agent: "a", Kind: "kickoff"},
		{At: at(9, 5), Agent: "b", Kind: "mail", Detail: "status", Task: "T-9"},
		{At: at(9, 10), Agent: "a", Kind: "mail", Detail: "review-request", Task: "T-2"},
		{At: at(9, 20), Agent: "a", Kind: "work", Detail: "in-review", Task: "T-3"},
		{At: at(9, 30), Agent: "a", Kind: "prompt"},
	}
	windows := []Window{
		{Task: "T-1", Agent: "a", From: at(8, 0)},
		{Task: "T-4", Agent: "a", From: at(9, 25), To: at(9, 28)},
		{Task: "T-5", Agent: "b", From: at(8, 0)},
	}
	var turns []Turn
	for _, m := range [][2]int{{8, 59}, {9, 1}, {9, 11}, {9, 12}, {9, 21}, {9, 31}} {
		turns = append(turns, Turn{Agent: "a", Time: at(m[0], m[1])})
	}
	turns = append(turns, Turn{Agent: "b", Time: at(9, 6)})
	Attribute(turns, wakes, windows)
	want := [][2]string{{"-", "T-1"}, {"kickoff", "T-1"}, {"mail: review-request", "T-2"}, {"mail: review-request", "T-2"},
		{"work: in-review", "T-3"}, {"prompt", "T-1"}, {"mail: status", "T-9"}}
	for i, w := range want {
		if turns[i].Wake != w[0] || turns[i].Task != w[1] {
			t.Errorf("turn %d (%s %s): wake %q task %q, want %q %q", i, turns[i].Agent, turns[i].Time.Format("15:04"),
				turns[i].Wake, turns[i].Task, w[0], w[1])
		}
	}
	// A turn at the very moment of a wake belongs to that wake ("at or before").
	same := []Turn{{Agent: "a", Time: at(9, 20)}}
	Attribute(same, wakes, windows)
	if same[0].Wake != "work: in-review" {
		t.Errorf("turn at the wake's time: %+v", same[0])
	}
	// Two open windows: no task.
	two := []Turn{{Agent: "a", Time: at(9, 26)}}
	Attribute(two, nil, windows)
	if two[0].Task != "" || two[0].Wake != "-" {
		t.Errorf("ambiguous window: %+v", two[0])
	}
	rows := Sum(turns, time.Time{}, ByTask)
	if len(rows) != 4 || rows[0].Key != "T-1" || rows[0].Turns != 3 {
		t.Errorf("by task: %+v", rows)
	}
	if rows := Sum(turns, time.Time{}, ByWake); len(rows) != 6 || rows[0].Key != "-" {
		t.Errorf("by wake: %+v", rows)
	}
}

// W2 (D75): the wake log appends and reads back in order, skipping junk.
func TestWakeLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "typed.jsonl")
	if ws, err := ReadWakes(path); err != nil || len(ws) != 0 {
		t.Fatalf("missing log: %v %v", ws, err)
	}
	t0 := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	if err := LogWake(path, Wake{At: t0, Agent: "a", Kind: "kickoff"}); err != nil {
		t.Fatal(err)
	}
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString("junk\n")
	f.Close()
	LogWake(path, Wake{At: t0.Add(time.Minute), Agent: "a", Kind: "mail", Detail: "merged,status", Task: "T-1"})
	ws, err := ReadWakes(path)
	if err != nil || len(ws) != 2 || ws[1].Task != "T-1" || ws[1].Label() != "mail: merged,status" || ws[0].Label() != "kickoff" {
		t.Fatalf("read back: %+v %v", ws, err)
	}
	raw, _ := os.ReadFile(path)
	if strings.Count(string(raw), "\n") != 3 {
		t.Fatalf("one line per wake:\n%s", raw)
	}
}

// D204: the log also records mail not woken for (skip) and delayed batches (batch). They aren't
// wakes: turns are still attributed to the line typed before them. Saved counts them.
func TestSavedWakes(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 12, 5, h, m, 0, 0, time.UTC) }
	wakes := []Wake{
		{At: at(9, 0), Agent: "a", Kind: "mail", Detail: "question"},
		{At: at(9, 1), Agent: "a", Kind: "skip", Detail: "status"},
		{At: at(9, 2), Agent: "a", Kind: "skip", Detail: "cc"},
		{At: at(9, 3), Agent: "b", Kind: "batch", Detail: "3"},
		{At: at(9, 3), Agent: "b", Kind: "mail", Detail: "-"},
		{At: at(10, 0), Agent: "a", Kind: "skip", Detail: "status"},
	}
	turns := []Turn{{Agent: "a", Time: at(9, 2)}, {Agent: "b", Time: at(9, 4)}}
	Attribute(turns, wakes, nil)
	if turns[0].Wake != "mail: question" || turns[1].Wake != "mail: -" {
		t.Fatalf("skip and batch records aren't wakes: %+v", turns)
	}
	s := Saved(wakes, time.Time{})
	if s.Total() != 5 || s.Skipped["status"] != 2 || s.Skipped["cc"] != 1 || s.Batched != 2 {
		t.Fatalf("saved: %+v", s)
	}
	if got := s.String(); got != "Wakes saved: 5 (3 mail not woken for: cc 1, status 2; 2 by batching)" {
		t.Fatalf("line: %q", got)
	}
	if s := Saved(wakes, at(9, 30)); s.Total() != 1 || s.Batched != 0 {
		t.Fatalf("since: %+v", s)
	}
	if s := Saved(wakes[:1], time.Time{}); s.String() != "" {
		t.Fatalf("nothing saved, no line: %q", s.String())
	}
}
