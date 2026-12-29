package cli

import (
	"os"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/usage"
)

// T-57 (D259). An earlier line's report comes late, just as this line's Enter is lost and before the
// line is drawn: the report isn't this line's.
func TestPromptLateReportBeforeTheLineIsDrawn(t *testing.T) {
	eachPrompt(t, 0, func(t *testing.T, e *env, b *promptPane, send func(string) error) {
		time.Sleep(20 * time.Millisecond) // file times tick in milliseconds
		if err := send("first"); err != nil {
			t.Fatal(err)
		}
		b.drop, b.late = 1, 1
		b.onEnter = func() { e.run("devops", "status", "busy") }
		if err := send("second"); err != nil {
			t.Fatal(err)
		}
		if b.enters != 1 || strings.Join(b.submitted, "|") != "first|second" {
			t.Errorf("%d Enters, submitted %q, input %q", b.enters, b.submitted, b.text)
		}
		// Its report has come: the next line's counts again, at once.
		time.Sleep(20 * time.Millisecond)
		e.run("devops", "status", "idle")
		e.slept = nil
		if err := send("third"); err != nil || len(e.slept) != 0 {
			t.Errorf("err = %v, slept %v", err, e.slept)
		}
	})
}

// A prompt that wasn't sent is no wake; the others are, in their order.
func TestUnsentPromptIsNoWake(t *testing.T) {
	eachPrompt(t, 0, func(t *testing.T, e *env, b *promptPane, send func(string) error) {
		if err := send("run the tests"); err != nil {
			t.Fatal(err)
		}
		b.drop = 1000
		if err := send("run the tests"); err == nil {
			t.Fatal("no error for a line that stays")
		}
		b.drop, b.text = 0, ""
		if err := send("and the linter"); err != nil {
			t.Fatal(err)
		}
		wakes, err := usage.ReadWakes(e.root + "/.aw/state/typed.jsonl")
		if err != nil || len(wakes) != 2 || wakes[0].Detail != "run the tests" || wakes[1].Detail != "and the linter" {
			t.Errorf("wakes %+v, %v", wakes, err)
		}
	})
}

// A note that can't be written doesn't stop the line: its Enter is looked after without reports.
func TestPromptWithoutTheNote(t *testing.T) {
	eachPrompt(t, 1, func(t *testing.T, e *env, b *promptPane, send func(string) error) {
		note := e.root + "/.aw/state/devops.typed"
		if err := os.RemoveAll(note); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(note, 0o755); err != nil { // no file can be put there
			t.Fatal(err)
		}
		b.late = 1
		b.onEnter = func() { e.run("devops", "status", "busy") }
		if err := send("run the tests"); err != nil {
			t.Fatal(err)
		}
		if b.enters != 1 || len(b.submitted) != 1 {
			t.Errorf("%d Enters, submitted %q", b.enters, b.submitted)
		}
	})
}
