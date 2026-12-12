package ui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func projectsFixture() *fake {
	f := fixture()
	f.snap.Projects = []ProjectRow{
		{Name: "acme", Root: "/p/acme", Home: "/p/acme/.aw", Agents: 3, Running: 2, WatcherUp: true, Current: true},
		{Name: "pixme", Root: "/p/pixme", Home: "/p/pixme/.aw", Agents: 8, Running: 8, WatcherUp: true},
		{Name: "broken", Root: "/p/broken", Home: "/p/broken/.aw", Err: "aw.toml: bad"},
	}
	f.switchTo = &Snapshot{Project: "pixme", Agents: []AgentRow{{Name: "qa", Persona: "qa", State: "running"}},
		Projects: []ProjectRow{{Name: "pixme", Home: "/p/pixme/.aw", Current: true}}}
	return f
}

// D134: :projects lists every project, marks the current one and shows why one can't be read.
func TestProjectsView(t *testing.T) {
	h := newWith(t, projectsFixture(), 120, 30)
	h.cmd("projects")
	if !strings.HasPrefix(h.a.Current(), "Projects") {
		t.Fatalf("view = %s", h.a.Current())
	}
	v := h.a.View()
	for _, want := range []string{"acme *", "2/3", "pixme", "8/8", "/p/pixme", "aw.toml: bad"} {
		if !strings.Contains(v, want) {
			t.Errorf("missing %q in\n%s", want, v)
		}
	}
}

// D134: enter on another project switches the backend, goes back to the agents view and loads it.
func TestProjectsSwitch(t *testing.T) {
	h := newWith(t, projectsFixture(), 120, 30)
	h.cmd("pj")
	h.keys("j") // pixme (rows are in the backend's order)
	h.key(tea.KeyEnter)
	if h.f.count("switch /p/pixme/.aw") != 1 {
		t.Fatalf("calls = %v", h.f.calls)
	}
	if !strings.HasPrefix(h.a.Current(), "Agents") || h.a.snap.Project != "pixme" {
		t.Fatalf("view = %s, project = %s", h.a.Current(), h.a.snap.Project)
	}
	if v := h.a.View(); !strings.Contains(v, "switched to pixme") || !strings.Contains(v, "qa") {
		t.Fatalf("view:\n%s", v)
	}
}

// D134: a load that started before the switch doesn't put the old project back.
func TestProjectsStaleLoadDropped(t *testing.T) {
	h := newWith(t, projectsFixture(), 120, 30)
	old := h.f.snap
	h.cmd("pj")
	h.keys("j")
	h.key(tea.KeyEnter)
	h.send(loadedMsg{snap: old, gen: 0})
	if h.a.snap.Project != "pixme" {
		t.Fatalf("project = %s after a stale load", h.a.snap.Project)
	}
}

// D134: the current project and an unreadable one aren't switched to; a failed switch stays put.
func TestProjectsNoSwitch(t *testing.T) {
	h := newWith(t, projectsFixture(), 120, 30)
	h.cmd("pj")
	h.key(tea.KeyEnter) // acme, the current one
	h.keys("jj")        // broken
	h.key(tea.KeyEnter)
	if h.f.count("switch") != 0 {
		t.Fatalf("calls = %v", h.f.calls)
	}
	h.f.actErr = errors.New("no such project")
	h.keys("k")
	h.key(tea.KeyEnter)
	if !strings.HasPrefix(h.a.Current(), "Projects") || !strings.Contains(h.a.View(), "switch: no such project") {
		t.Fatalf("view = %s\n%s", h.a.Current(), h.a.View())
	}
}

// D134: a switch whose first load fails still shows the new project, and says why it's empty.
func TestProjectsSwitchLoadFails(t *testing.T) {
	f := projectsFixture()
	h := newWith(t, f, 120, 30)
	h.cmd("pj")
	h.keys("j")
	f.loadErr = errors.New("tasks: bad")
	h.key(tea.KeyEnter)
	if !strings.HasPrefix(h.a.Current(), "Agents") || !strings.Contains(h.a.View(), "loading it failed: tasks: bad") {
		t.Fatalf("view = %s\n%s", h.a.Current(), h.a.View())
	}
}

// D135: h on an agent prefills its runtime and model; enter switches it and flashes the result.
func TestHarnessKey(t *testing.T) {
	h := newH(t, 120, 30)
	h.keys("jj") // reviewer: pi opus-5-5
	h.keys("h")
	if got := string(h.a.input); got != "pi opus-5-5" {
		t.Fatalf("prefill = %q", got)
	}
	h.a.input = []rune("claude-code claude-opus-5-5")
	h.key(tea.KeyEnter)
	h.keys("n") // D136: switch now
	if h.f.count("harness reviewer claude-code claude-opus-5-5") != 1 {
		t.Fatalf("calls = %v", h.f.calls)
	}
	if !strings.Contains(h.a.View(), "reviewer restarted on claude-code") {
		t.Fatalf("view:\n%s", h.a.View())
	}
	h.keys("h") // a fallback's suffix isn't part of the prefill
	if got := string(h.a.input); got != "pi opus-5-5" {
		t.Fatalf("prefill = %q", got)
	}
}

// D136: for a running agent, h asks whether to hand off first: y asks for a hand-off, esc and
// enter do nothing. A stopped agent is switched without asking.
func TestHarnessKeyHandoff(t *testing.T) {
	h := newH(t, 120, 30)
	h.keys("jj") // reviewer, running
	h.keys("h")
	h.a.input = []rune("claude-code")
	h.key(tea.KeyEnter)
	if v := h.a.View(); !strings.Contains(v, "hand-off before switching") || !strings.Contains(v, "<y> Hand off first") ||
		!strings.Contains(v, "<n> Switch now") {
		t.Fatalf("no choice:\n%s", v)
	}
	h.key(tea.KeyEnter) // cancels
	h.keys("h")
	h.a.input = []rune("claude-code")
	h.key(tea.KeyEsc) // leaves the prompt
	if h.f.count("harness") != 0 {
		t.Fatalf("cancelled, but calls = %v", h.f.calls)
	}
	h.keys("h")
	h.a.input = []rune("claude-code")
	h.key(tea.KeyEnter)
	h.keys("y")
	if h.f.count("harness-handoff reviewer claude-code") != 1 || h.f.count("harness reviewer") != 0 {
		t.Fatalf("calls = %v", h.f.calls)
	}
	if !strings.Contains(h.a.View(), "asked for a hand-off, then moved to claude-code") {
		t.Fatalf("view:\n%s", h.a.View())
	}
	h.keys("k") // builder-2, exited
	h.keys("h")
	h.a.input = []rune("pi")
	h.key(tea.KeyEnter)
	if h.f.count("harness builder-2 pi") != 1 {
		t.Fatalf("stopped agent: calls = %v", h.f.calls)
	}
}

// D139: H saves a switched agent's harness after a question; an agent that isn't switched is
// refused without a call.
func TestSaveHarnessKey(t *testing.T) {
	h := newH(t, 120, 30)
	h.f.snap.Agents[2].Runtime = "pi (switched)"
	h.send(tickMsg{})
	h.cmd("agents")
	h.selectRow(h.f.snap.Agents[0].Name)
	h.keys("H")
	h.has("isn't switched")
	h.none("save-harness")
	name := h.f.snap.Agents[2].Name
	h.selectRow(name)
	h.keys("H")
	h.has("Save " + name + "'s harness (pi) to aw.toml as its own?")
	h.keys("n")
	h.none("save-harness")
	h.keys("H")
	h.keys("y")
	if h.f.count("save-harness "+name) != 1 {
		t.Fatalf("calls = %v", h.f.calls)
	}
	h.has("saved " + name + "'s harness to aw.toml")
}

// D147: h lists the harnesses the team's other agents run on now, most used first, with who uses
// each, leaving out the one the agent is on. Enter takes the highlighted one: on the prefilled
// line that is the top one (the 2026-12-12 bug: enter took the prefilled harness instead).
// Typing narrows the list and offers the line itself "as typed" last; an empty line is the
// persona's harnesses unless the arrows chose one.
func TestHarnessChoices(t *testing.T) {
	f := fixture()
	f.snap.Agents = append(f.snap.Agents,
		AgentRow{Name: "qa", Persona: "qa", State: "running", Model: "claude-opus-5-5", Runtime: "claude-code (switched)"},
		AgentRow{Name: "ux", Persona: "ux", State: "running", Model: "opus-5-5", Runtime: "pi"},
		AgentRow{Name: "cox-1", Persona: "builder", State: "remote", Runtime: "coxswain"})
	h := newWith(t, f, 120, 30)
	switchTo := func(want string, keys func()) {
		t.Helper()
		h.keys("gjj") // reviewer: pi opus-5-5, as ux is
		h.keys("h")
		keys()
		h.key(tea.KeyEnter)
		h.keys("n") // switch now
		var got []string
		for _, c := range h.f.calls {
			if strings.HasPrefix(c, "harness ") {
				got = append(got, c)
			}
		}
		if len(got) != 1 || got[0] != "harness reviewer "+want {
			t.Fatalf("want a switch to %q: calls = %v", want, h.f.calls)
		}
		h.f.calls = nil
	}
	h.keys("gjj")
	h.keys("h")
	v := h.view()
	for _, want := range []string{"Harnesses in use", "▸ claude-code sonnet-5-5", "builder-1, builder-2", "claude-code claude-opus-5-5", "coxswain"} {
		if !strings.Contains(v, want) {
			t.Fatalf("list lacks %q:\n%s", want, v)
		}
	}
	if strings.Index(v, "claude-code sonnet-5-5") > strings.Index(v, "claude-code claude-opus-5-5") {
		t.Fatalf("the most used comes first:\n%s", v)
	}
	if strings.Count(v, "pi opus-5-5") != 1 { // the input line only
		t.Fatalf("the harness it's on isn't offered, though ux runs on it too:\n%s", v)
	}
	h.key(tea.KeyEsc)
	switchTo("claude-code sonnet-5-5", func() {})                                                        // enter on the prefilled line: the highlighted one
	switchTo("claude-code claude-opus-5-5", func() { h.key(tea.KeyDown) })                               // arrows
	switchTo("claude-code claude-opus-5-5", func() { h.key(tea.KeyDown); h.key(tea.KeyTab) })            // tab fills it in
	switchTo("claude-code claude-opus-5-5", func() { h.a.input = nil; h.keys("opus") })                  // typing narrows
	switchTo("vllm qwen", func() { h.a.input = nil; h.keys("vllm qwen") })                               // matches nothing: as typed
	switchTo("code", func() { h.a.input = nil; h.keys("code"); h.key(tea.KeyDown); h.key(tea.KeyDown) }) // as typed, offered last
	h.keys("gjj")
	h.keys("h")
	h.a.input = nil
	h.keys("opus")
	if v := h.view(); strings.Contains(v, "builder-1, builder-2") || !strings.Contains(v, "claude-code claude-opus-5-5") || !strings.Contains(v, "as typed") {
		t.Fatalf("typing narrows the list and offers the line as typed:\n%s", v)
	}
	h.key(tea.KeyEsc)
	switchTo("", func() { h.a.input = nil })                                           // empty: the persona's harnesses
	switchTo("claude-code sonnet-5-5", func() { h.a.input = nil; h.key(tea.KeyDown) }) // the first ↓ on an empty line takes the top one
}
