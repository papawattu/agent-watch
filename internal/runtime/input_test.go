package runtime

import (
	"strings"
	"testing"
)

type inputCase struct {
	screen, text string
	seen         bool
}

func testInput(t *testing.T, a Adapter, cases map[string]inputCase) {
	t.Helper()
	for name, x := range cases {
		text, seen := a.Input(x.screen)
		if text = strings.Join(strings.Fields(text), " "); text != x.text || seen != x.seen {
			t.Errorf("%s: %q, seen %v; want %q, %v", name, text, seen, x.text, x.seen)
		}
	}
}

// Screens as Claude Code 2.1.358 draws them (tmux capture-pane -e): a no-break space follows the arrow.
func TestClaudeCodeInput(t *testing.T) {
	const rule = "\x1b[38;5;244m──────────────────\n"
	const arrow = "❯\xc2\xa0"
	foot := rule + "\x1b[39m  \x1b[38;5;220m⏵⏵ auto mode on\x1b[39m"
	testInput(t, claudeCode{}, map[string]inputCase{
		"empty":             {"❯ an earlier prompt\n● done\n" + rule + "\x1b[38;5;248m" + arrow + "\x1b[39m\n" + foot, "", true},
		"suggestion":        {rule + "\x1b[39m" + arrow + "\x1b[2mcheck if T-44 has been approved\x1b[0m\n" + foot, "", true},
		"suggestion cursor": {rule + "\x1b[39m" + arrow + "\x1b[7mc\x1b[0m\x1b[2mheck if T-44\x1b[0m\n" + foot, "", true},
		"queued hint":       {rule + "\x1b[38;5;248m" + arrow + "\x1b[2m\x1b[39mPress up to edit queued messages\x1b[0m\n" + foot, "", true},
		"cursor":            {rule + arrow + "\x1b[7m \x1b[0m\n" + foot, "", true},
		"text":              {rule + "\x1b[39m" + arrow + "please look\n" + foot, "please look", true},
		"one letter":        {rule + "\x1b[39m" + arrow + "p\x1b[7m \x1b[0m\n" + foot, "p", true},
		"second line":       {rule + "\x1b[39m" + arrow + "\n  and this\n" + foot, "and this", true},
		"wrapped":           {"● ok\n" + rule + "\x1b[39m" + arrow + "⏰ T-2 is waiting\n  on you\n" + foot, "⏰ T-2 is waiting on you", true},
		"no input line":     {"Do you want to proceed?\n  1. Yes\n  2. No\n", "", false},
		"dialog with arrow": {"Do you want to proceed?\n❯ 1. Yes\n  2. No\n", "", false},
		"dialog in rules":   {rule + "Do you want to proceed?\n❯ 1. Yes\n" + foot, "", false},
		"earlier prompt":    {"\x1b[48;5;236m❯ 📬 New mail\x1b[39m\n● Reading\n" + rule + "Pick one\n", "", false},
		"nothing":           {"", "", false},
	})
}

// Screens as pi 1.12.0 draws them.
func TestPiInput(t *testing.T) {
	const rule = "\x1b[38;5;6m──────────────────\n"
	const foot = rule + "\x1b[2m\x1b[39m~/p (main)\x1b[0m\n\x1b[2m0.0%/429k (auto)\x1b[0m\n"
	testInput(t, pi{}, map[string]inputCase{
		"empty":   {" 📬 New mail\n\n" + rule + "\x1b[7m\x1b[39m \x1b[0m\n" + foot, "", true},
		"wrapped": {rule + "\x1b[39m📬 New mail: 7 new\nmessages \x1b[7m \x1b[0m\n" + foot, "📬 New mail: 7 new messages", true},
		"no box":  {"starting\n", "", false},
		// T-46
		"a rule in the chat": {rule + " some answer\n" + rule + "\x1b[7m\x1b[39m \x1b[0m\n" + foot, "", true},
		"cursor on text":     {rule + "\x1b[1;7mh\x1b[0mello\n" + foot, "hello", true},
		"scrolled down":      {"─────── ↑ 3 more ───────\n\x1b[7m \x1b[0m\n" + foot, "↑ 3 more", true},
		"scrolled up":        {rule + "\x1b[7m \x1b[0m\n─────── ↓ 12 more ───────\n~/p\n", "↓ 12 more", true},
		"narrow, scrolled":   {"─── ↑ 3 more\nand\x1b[7m \x1b[0m\n" + foot, "↑ 3 more and", true},
		"model selector":     {rule + "> \x1b[7m \x1b[0m\n→ qwen\n" + foot, "> → qwen", true},
		"no cursor":          {rule + "\n" + foot, "", false},
		"question":           {rule + "\x1b[38;5;7mProceed?\n→ Yes\n" + foot, "", false},
		"one rule":           {"\x1b[7m \x1b[0m\n" + foot, "", false},
	})
}

func TestShellHasNoInputLine(t *testing.T) {
	testInput(t, shell{}, map[string]inputCase{"prompt": {"$ 📬 New mail\n", "", false}})
}
