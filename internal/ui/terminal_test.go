package ui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func bang() tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("!")} }

// D247: ! opens the terminal from every view; coming back loads again, as after an attach.
func TestTerminalKey(t *testing.T) {
	h := newH(t, 100, 30)
	opened := 0
	press := func(where string) {
		t.Helper()
		top := h.a.top()
		_, cmd := h.a.Update(bang())
		opened++
		if cmd == nil || h.f.count("terminal") != opened {
			t.Fatalf("! in %s: cmd=%v calls=%v", where, cmd != nil, h.f.calls)
		}
		loads := h.f.count("load")
		h.send(attachedMsg{what: "terminal"})
		if h.f.count("load") != loads+1 {
			t.Fatalf("%s: no reload after the terminal", where)
		}
		if h.a.top() != top {
			t.Fatalf("%s: back on another view, %s", where, h.a.top().title())
		}
	}
	for _, c := range commands {
		if !ValidView(c) {
			continue
		}
		h.keys(":" + c)
		h.key(tea.KeyEnter)
		press(c)
	}
	h.keys(":agents")
	h.key(tea.KeyEnter)
	h.key(tea.KeyEnter)
	if v, ok := h.a.top().(*textView); !ok || v.pane == "" {
		t.Fatalf("not on a pane: %T", h.a.top())
	}
	press("a pane")
	h.key(tea.KeyEsc)
	h.keys("?")
	press("the help")
}

func TestTerminalCommand(t *testing.T) {
	h := newH(t, 100, 30)
	for i, c := range []string{"terminal", "sh"} {
		h.keys(":" + c)
		_, cmd := h.a.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if cmd == nil || h.f.count("terminal") != i+1 {
			t.Fatalf(":%s: cmd=%v calls=%v", c, cmd != nil, h.f.calls)
		}
	}
	if ValidView("terminal") || ValidView("sh") {
		t.Fatal("the terminal is no view to start in ([ui] default_view)")
	}
}

func TestTerminalHelp(t *testing.T) {
	h := newH(t, 100, 60)
	h.keys("?")
	h.has("<!>", "Terminal")
	h.key(tea.KeyEsc)
	h.keys(":ter")
	h.has("terminal", "ctrl-q")
}

// The error is flashed and nothing runs, whether the shell can't start or can't be shown.
func TestTerminalError(t *testing.T) {
	h := newH(t, 100, 30)
	h.f.actErr = errors.New("no shell")
	if _, cmd := h.a.Update(bang()); cmd != nil {
		t.Fatal("a terminal that can't start should exec nothing")
	}
	h.has("no shell", "Agents(all)")
	h.f.actErr = nil
	h.send(attachedMsg{what: "terminal", err: errors.New("exit status 1")})
	h.has("terminal: exit status 1", "Agents(all)")
}

// Wherever something is being typed or answered, ! is a character like any other.
func TestTerminalKeyWhileTyping(t *testing.T) {
	for _, tc := range []struct{ name, open string }{
		{"command", ":"}, {"filter", "/"}, {"prompt", "p"}, {"form", "m"}, {"question", "r"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newH(t, 100, 30)
			h.keys(tc.open)
			md := h.a.mode
			if md == normal {
				t.Fatalf("%s opened nothing", tc.open)
			}
			h.keys("!")
			if h.f.count("terminal") != 0 || h.a.mode != md {
				t.Fatalf("! opened the terminal: %v", h.f.calls)
			}
			if tc.name != "form" && tc.name != "question" && string(h.a.input) != "!" {
				t.Fatalf("typed %q", string(h.a.input))
			}
			if tc.name == "form" && !strings.Contains(h.view(), "!") {
				t.Fatalf("the form didn't take it:\n%s", h.view())
			}
		})
	}
}
