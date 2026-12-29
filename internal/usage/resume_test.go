package usage

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func appendTo(t *testing.T, path, s string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(s); err != nil {
		t.Fatal(err)
	}
}

const (
	turnA    = `{"type":"assistant","timestamp":"2026-12-05T09:01:00.000Z","message":{"id":"msg_a","model":"claude-opus-5-5","content":[{"type":"tool_use","id":"tool_a","name":"Read"}],"usage":{"input_tokens":1,"output_tokens":7}}}` + "\n"
	turnB    = `{"type":"assistant","timestamp":"2026-12-05T09:02:00.000Z","message":{"id":"msg_b","model":"claude-opus-5-5","content":[],"usage":{"input_tokens":1,"output_tokens":8}}}` + "\n"
	moreB    = `{"type":"assistant","timestamp":"2026-12-05T09:02:01.000Z","message":{"id":"msg_b","model":"claude-opus-5-5","content":[{"type":"tool_use","id":"tool_b","name":"Bash"}],"usage":{"input_tokens":1,"output_tokens":8}}}` + "\n"
	failA    = `{"type":"user","timestamp":"2026-12-05T09:02:02.000Z","message":{"content":[{"type":"tool_result","tool_use_id":"tool_a","is_error":true}]}}` + "\n"
	halfLine = `{"type":"assistant","time`
)

// T-5 (D217): a new Reader resumes from the saved state: it has the same turns and reads only the
// new bytes, also when a message or a tool call spans the restart.
func TestSaveRestore(t *testing.T) {
	dir := t.TempDir()
	path := copyFixture(t, "claude.jsonl", filepath.Join(dir, "c.jsonl"))
	copyFixture(t, "pi.jsonl", filepath.Join(dir, "pi", "s.jsonl"))
	srcs := []Source{{Agent: "o", Runtime: "claude-code", Path: path}, {Agent: "q", Runtime: "pi", Path: filepath.Join(dir, "pi")}}
	appendTo(t, path, turnA+turnB+halfLine)
	state := filepath.Join(dir, "state", "usage-offsets.json")
	first := &Reader{}
	want := read(t, first, srcs...)
	if err := first.Save(state, 1); err != nil {
		t.Fatal(err)
	}

	cold := &Reader{}
	cold.Restore(state)
	if got := read(t, cold, srcs...); !reflect.DeepEqual(got, want) {
		t.Fatalf("restored turns:\n%+v\nwant\n%+v", got, want)
	}
	if cold.BytesRead != int64(len(halfLine)) {
		t.Fatalf("a restored reader read %d bytes, want only the unfinished line's %d", cold.BytesRead, len(halfLine))
	}

	raw, _ := os.ReadFile(path)
	os.WriteFile(path, raw[:len(raw)-len(halfLine)], 0o644)
	appendTo(t, path, moreB+failA)
	cold = &Reader{}
	cold.Restore(state)
	got, full := read(t, cold, srcs...), read(t, &Reader{}, srcs...)
	if !reflect.DeepEqual(got, full) {
		t.Fatalf("resumed:\n%+v\nread in full:\n%+v", got, full)
	}
	if cold.BytesRead != int64(len(moreB+failA)) {
		t.Fatalf("read %d bytes, want the %d new ones", cold.BytesRead, len(moreB+failA))
	}
}

// A state file that is missing, damaged or from another version costs a full read, no more.
func TestRestoreDamaged(t *testing.T) {
	dir := t.TempDir()
	path := copyFixture(t, "claude.jsonl", filepath.Join(dir, "c.jsonl"))
	src := Source{Agent: "o", Runtime: "claude-code", Path: path}
	want := read(t, &Reader{}, src)
	st, _ := os.Stat(path)
	size := fmt.Sprint(st.Size()) // believed, it would hide every turn
	state := filepath.Join(dir, "usage-offsets.json")
	for name, raw := range map[string]string{
		"missing":     "",
		"junk":        "{not json",
		"version":     `{"version":99,"files":{"` + path + `":{"offset":` + size + `}}}`,
		"null file":   `{"version":2,"files":{"` + path + `":null}}`,
		"bad message": `{"version":2,"files":{"` + path + `":{"offset":10,"msgs":{"msg_1":5}}}}`,
		"bad tool":    `{"version":2,"files":{"` + path + `":{"offset":10,"tools":{"t":-1}}}}`,
		"bad offset":  `{"version":2,"files":{"` + path + `":{"offset":-4}}}`,
		"bad cache":   `{"version":2,"files":{"` + path + `":{"offset":10,"cache":{"last":3}}}}`,
		"old version": `{"version":1,"files":{"` + path + `":{"offset":` + size + `}}}`,
		"past end":    `{"version":2,"files":{"` + path + `":{"offset":99999999}}}`,
	} {
		os.Remove(state)
		if raw != "" {
			os.WriteFile(state, []byte(raw), 0o644)
		}
		r := &Reader{}
		r.Restore(state)
		if got := read(t, r, src); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// Save writes only when at least min bytes have been taken in since the last write, so a TUI
// doesn't rewrite the file on every refresh, and leaves out transcripts no longer read.
func TestSaveWhen(t *testing.T) {
	dir := t.TempDir()
	path := copyFixture(t, "claude.jsonl", filepath.Join(dir, "c.jsonl"))
	other := copyFixture(t, "claude.jsonl", filepath.Join(dir, "d.jsonl"))
	src := Source{Agent: "o", Runtime: "claude-code", Path: path}
	state := filepath.Join(dir, "usage-offsets.json")
	saved := func() bool {
		_, err := os.Stat(state)
		os.Remove(state)
		return err == nil
	}
	save := func(r *Reader, min int64) bool {
		t.Helper()
		if err := r.Save(state, min); err != nil {
			t.Fatal(err)
		}
		return saved()
	}
	r := &Reader{}
	read(t, r, src, Source{Agent: "p", Runtime: "claude-code", Path: other})
	if save(r, r.BytesRead+1) {
		t.Fatal("saved below min")
	}
	if !save(r, r.BytesRead) {
		t.Fatal("not saved at min")
	}
	read(t, r, src)
	if save(r, 1) {
		t.Fatal("saved with nothing new")
	}
	appendTo(t, path, halfLine)
	read(t, r, src)
	if save(r, 1) {
		t.Fatal("half a line isn't taken in yet")
	}
	appendTo(t, path, "\n"+turnA)
	read(t, r, src)
	if err := r.Save(state, 1); err != nil {
		t.Fatal(err)
	}
	cold := &Reader{}
	cold.Restore(state)
	if len(cold.files) != 1 || cold.files[path] == nil {
		t.Fatalf("saved files: %v", cold.files)
	}
}

// Since skips a transcript last written before it, unread; one the reader knows stays.
func TestReaderSince(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	old := copyFixture(t, "claude.jsonl", filepath.Join(dir, "old.jsonl"))
	recent := copyFixture(t, "claude.jsonl", filepath.Join(dir, "new.jsonl"))
	os.Chtimes(old, at, at.Add(-time.Second))
	os.Chtimes(recent, at, at)
	srcs := []Source{{Agent: "a", Runtime: "claude-code", Path: old}, {Agent: "b", Runtime: "claude-code", Path: recent}}
	r := &Reader{Since: at}
	turns := read(t, r, srcs...)
	st, _ := os.Stat(recent)
	if len(turns) != 2 || turns[0].Agent != "b" || r.BytesRead != st.Size() {
		t.Fatalf("%d turns, %d bytes read (want %d): %+v", len(turns), r.BytesRead, st.Size(), turns)
	}
	r = &Reader{}
	read(t, r, srcs...)
	r.Since = at
	if n := len(read(t, r, srcs...)); n != 4 {
		t.Fatalf("turns already read were dropped: %d", n)
	}
}

// Prices apply to every turn on each Read, so a restored turn never carries an old price.
func TestPricesOnEveryRead(t *testing.T) {
	path := copyFixture(t, "claude.jsonl", filepath.Join(t.TempDir(), "c.jsonl"))
	src := Source{Agent: "o", Runtime: "claude-code", Path: path}
	r := &Reader{Prices: map[string]Price{"claude-opus-5-5": {Output: 25}}}
	if ts := read(t, r, src); !near(ts[0].Cost, 100*25/1e6) {
		t.Fatalf("cost %v", ts[0].Cost)
	}
	r.Prices = map[string]Price{"claude-opus-5-5": {Output: 50}}
	if ts := read(t, r, src); !near(ts[0].Cost, 100*50/1e6) {
		t.Fatalf("the new price isn't used: %v", ts[0].Cost)
	}
	r.Prices = nil
	if ts := read(t, r, src); ts[0].CostKnown || ts[0].Cost != 0 {
		t.Fatalf("a removed price still counts: %+v", ts[0])
	}
}
