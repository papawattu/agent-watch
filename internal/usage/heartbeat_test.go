package usage

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339, "2026-12-29T"+s+"Z")
	if err != nil {
		panic(err)
	}
	return t
}

// The heartbeat's own turn is the heartbeat's; what the agent does after it by itself, such as when a
// command it left running ends, still belongs to its last real wake.
func TestHeartbeatOwnsOneTurn(t *testing.T) {
	turns := []Turn{{Agent: "a", Time: at("10:00:05")}, {Agent: "a", Time: at("10:55:02")}, {Agent: "a", Time: at("10:58:00")},
		{Agent: "b", Time: at("10:56:00")}, {Agent: "a", Time: at("11:10:00")}}
	wakes := []Wake{{At: at("10:00:00"), Agent: "a", Kind: "mail", Detail: "request", Task: "T-1"},
		{At: at("10:55:00"), Agent: "a", Kind: Heartbeat}, {At: at("11:09:00"), Agent: "a", Kind: "work", Detail: "assigned", Task: "T-2"}}
	Attribute(turns, wakes, []Window{{Task: "T-9", Agent: "a", From: at("09:00:00")}})
	for i, want := range [][2]string{{"mail: request", "T-1"}, {"heartbeat", ""}, {"mail: request", "T-1"}, {"-", ""}, {"work: assigned", "T-2"}} {
		if got := [2]string{turns[i].Wake, turns[i].Task}; got != want {
			t.Errorf("turn %d: %q, want %q", i, got, want)
		}
	}
}

// LastTurn is what the prompt cache holds: a sub-agent's turn and a message Claude Code made up itself
// don't count, and a summary after the turn is said.
func TestLastTurn(t *testing.T) {
	const (
		user  = `{"type":"user","timestamp":"2026-12-29T10:00:00Z","message":{"content":"go"}}` + "\n"
		main  = `{"type":"assistant","timestamp":"2026-12-29T10:03:00Z","message":{"id":"m1","model":"claude-opus-5-6","usage":{"input_tokens":2,"output_tokens":10,"cache_read_input_tokens":60000,"cache_creation_input_tokens":100,"cache_creation":{"ephemeral_1h_input_tokens":100}}}}` + "\n"
		side  = `{"type":"assistant","isSidechain":true,"timestamp":"2026-12-29T10:04:00Z","message":{"id":"m2","model":"claude-opus-5-6","usage":{"input_tokens":2,"output_tokens":10,"cache_creation_input_tokens":70,"cache_creation":{"ephemeral_5m_input_tokens":70}}}}` + "\n"
		synth = `{"type":"assistant","timestamp":"2026-12-29T10:05:00Z","message":{"id":"m3","model":"<synthetic>","usage":{"input_tokens":0,"output_tokens":0}}}` + "\n"
		compt = `{"type":"system","subtype":"compact_boundary","timestamp":"2026-12-29T10:06:00Z"}` + "\n"
	)
	path := filepath.Join(t.TempDir(), "s.jsonl")
	write := func(s string) {
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString(s); err != nil {
			t.Fatal(err)
		}
	}
	r := &Reader{}
	last := func(since string) (Turn, bool) {
		ts, err := r.Read([]Source{{Agent: "a", Runtime: "claude-code", Path: path}})
		if err != nil {
			t.Fatal(err)
		}
		return LastTurn(ts, "a", at(since))
	}
	write(user + main + side + synth)
	got, ok := last("09:00:00")
	if !ok || got.Out != 10 || got.CacheRead != 60000 || got.CacheLife != time.Hour || got.Compacted {
		t.Fatalf("last turn = %+v, %v", got, ok)
	}
	// The lifetime counts from the request, which went out when the line before the answer was written.
	if !got.Began.Equal(at("10:00:00")) {
		t.Errorf("began %s", got.Began)
	}
	if _, ok := last("10:30:00"); ok {
		t.Error("a turn of the session before counted")
	}
	write(compt)
	if got, _ = last("09:00:00"); !got.Compacted {
		t.Error("the summary after the turn isn't said")
	}
}
