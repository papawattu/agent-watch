package runtime

import (
	"strings"
	"testing"
	"time"
)

func TestClaudeCodeWarming(t *testing.T) {
	w, err := claudeCode{}.Warming()
	if err != nil {
		t.Fatal(err)
	}
	if len([]rune(w.Line)) > 200 || strings.Contains(w.Line, "\n") || !strings.Contains(w.Line, "aw watcher") {
		t.Errorf("line = %q", w.Line)
	}
	if n := w.CompactsAt(time.Hour); n != 200_000 {
		t.Errorf("on 1h it compacts at %d", n)
	}
	if n := w.CompactsAt(5 * time.Minute); n != 0 {
		t.Errorf("on 5m it compacts at %d", n)
	}
}

// Screens as Claude Code 2.1.358 draws them (tmux capture-pane -e): a no-break space follows the arrow.
func TestClaudeCodeDraft(t *testing.T) {
	const rule = "\x1b[38;5;244m──────────────────\n"
	const arrow = "❯\xc2\xa0"
	foot := rule + "\x1b[39m  \x1b[38;5;220m⏵⏵ auto mode on\x1b[39m"
	for name, x := range map[string]struct {
		screen      string
		typed, seen bool
	}{
		"empty":             {"❯ an earlier prompt\n● done\n" + rule + "\x1b[38;5;248m" + arrow + "\x1b[39m\n" + foot, false, true},
		"suggestion":        {rule + "\x1b[39m" + arrow + "\x1b[2mcheck if T-44 has been approved\x1b[0m\n" + foot, false, true},
		"suggestion cursor": {rule + "\x1b[39m" + arrow + "\x1b[7mc\x1b[0m\x1b[2mheck if T-44\x1b[0m\n" + foot, false, true},
		"cursor":            {rule + arrow + "\x1b[7m \x1b[0m\n" + foot, false, true},
		"text":              {rule + "\x1b[39m" + arrow + "please look\n" + foot, true, true},
		"one letter":        {rule + "\x1b[39m" + arrow + "p\x1b[7m \x1b[0m\n" + foot, true, true},
		"second line":       {rule + "\x1b[39m" + arrow + "\n  and this\n" + foot, true, true},
		"no input line":     {"Do you want to proceed?\n  1. Yes\n  2. No\n", false, false},
		"dialog with arrow": {"Do you want to proceed?\n❯ 1. Yes\n  2. No\n", true, true},
		"nothing":           {"", false, false},
	} {
		typed, seen := claudeDraft(x.screen)
		if typed != x.typed || seen != x.seen {
			t.Errorf("%s: typed %v, seen %v; want %v, %v", name, typed, seen, x.typed, x.seen)
		}
	}
}

func TestOthersSayTheyCantWarm(t *testing.T) {
	for _, name := range []string{"pi", "shell"} {
		a, err := For(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.Warming(); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}
