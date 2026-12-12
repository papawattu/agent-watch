package watch

import (
	"strings"
	"testing"
	"time"
)

// D141: a harness can report idle before its input box takes a submit, so a session's first
// line can sit typed but unsent. The watcher presses Enter again while no hook report has come
// and the line still shows in the pane; never once the harness has reported, never when the line
// isn't there, and at most kickEnters times.
func TestFirstLineEnterAgain(t *testing.T) {
	enters := func(sent []string) int {
		n := 0
		for _, s := range sent {
			if s == "" {
				n++
			}
		}
		return n
	}
	start := func(t *testing.T) *fixture {
		fx := setup(t, oneAgent)
		fx.spawn("architect")
		fx.status("architect", "idle")
		fx.tick()
		line := one(t, "kickoff", fx.sent("architect"))
		// the line, wrapped by the pane, sits in the harness's input
		fx.f.Screens["aw-architect"] = "Claude Code\n> " + line[:40] + "\n  " + line[40:] + "\n"
		return fx
	}

	t.Run("stuck", func(t *testing.T) {
		fx := start(t)
		fx.tick()
		if n := enters(fx.sent("architect")); n != 0 {
			t.Fatalf("no Enter before kickWait, got %d", n)
		}
		for i := 1; i <= kickEnters+2; i++ {
			fx.clk.Add(kickWait)
			fx.tick()
		}
		if n := enters(fx.sent("architect")); n != kickEnters {
			t.Fatalf("want %d Enters for a stuck line, got %d: %q", kickEnters, n, fx.sent("architect"))
		}
	})

	t.Run("taken", func(t *testing.T) {
		fx := start(t)
		fx.clk.Add(time.Second)
		fx.status("architect", "busy") // UserPromptSubmit: the line went in
		fx.tick()
		fx.status("architect", "idle")
		fx.clk.Add(kickWait)
		fx.tick()
		fx.clk.Add(kickWait)
		fx.tick()
		if n := enters(fx.sent("architect")); n != 0 {
			t.Fatalf("a taken line gets no Enter, got %d", n)
		}
	})

	t.Run("a whole turn between passes", func(t *testing.T) {
		fx := start(t)
		fx.clk.Add(time.Second)
		fx.status("architect", "busy") // never seen by a pass: only the new report shows it
		// A real turn takes seconds; file times tick in milliseconds, so two reports written
		// back to back could share a stamp.
		time.Sleep(20 * time.Millisecond)
		fx.status("architect", "idle")
		for i := 0; i < 3; i++ {
			fx.clk.Add(kickWait)
			fx.tick()
		}
		if n := enters(fx.sent("architect")); n != 0 {
			t.Fatalf("a newer hook report means the line was taken, got %d Enters", n)
		}
	})

	t.Run("not in the pane", func(t *testing.T) {
		fx := start(t)
		fx.f.Screens["aw-architect"] = "Claude Code\n> \n"
		for i := 0; i < 3; i++ {
			fx.clk.Add(kickWait)
			fx.tick()
		}
		if n := enters(fx.sent("architect")); n != 0 {
			t.Fatalf("no Enter when the line isn't in the pane, got %d", n)
		}
	})

	t.Run("survives a watcher restart", func(t *testing.T) {
		fx := start(t)
		fx.w = fx.newWatcher()
		fx.clk.Add(kickWait)
		fx.tick()
		if sent := fx.sent("architect"); enters(sent) != 1 || !strings.Contains(sent[0], "👋") {
			t.Fatalf("want the kickoff then one Enter, got %q", sent)
		}
	})
}
