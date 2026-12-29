package ui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// staged is an App on a backend whose transcript parse waits for f.turnsGate. Commands run on
// goroutines, as Bubble Tea runs them, and their messages arrive on msgs.
type staged struct {
	*harness
	msgs chan tea.Msg
}

func newStaged(t *testing.T, f *fake) *staged {
	f.turnsGate = make(chan struct{})
	s := &staged{harness: &harness{t: t, f: f, now: t0, w: 160, h: 30}, msgs: make(chan tea.Msg, 100)}
	s.a = New(f, Options{Now: func() time.Time { return s.now }, Version: "v0.2.0"})
	s.a.Update(tea.WindowSizeMsg{Width: 160, Height: 30})
	return s
}

func (s *staged) start(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	go func() {
		switch m := cmd().(type) {
		case nil:
		case tea.BatchMsg:
			for _, c := range m {
				s.start(c)
			}
		default:
			s.msgs <- m
		}
	}()
}

// deliver waits for the next message, checks its type and gives it to the App.
func deliver[M tea.Msg](s *staged) {
	s.t.Helper()
	select {
	case m := <-s.msgs:
		if _, ok := m.(M); !ok {
			s.t.Fatalf("got a %T, want a %T", m, *new(M))
		}
		_, cmd := s.a.Update(m)
		s.start(cmd)
	case <-time.After(10 * time.Second):
		s.t.Fatalf("no %T arrived", *new(M))
	}
}

func (s *staged) cells(key string) []string {
	s.t.Helper()
	for _, r := range s.a.top().(*tableView).rows {
		if r.key == key {
			return r.cells
		}
	}
	s.t.Fatalf("no row %s:\n%s", key, s.view())
	return nil
}

// waitTurns waits until the backend's Turns was called n times.
func (s *staged) waitTurns(n int32) {
	s.t.Helper()
	for end := time.Now().Add(10 * time.Second); s.f.turnsCalls.Load() < n; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			s.t.Fatalf("Turns called %d times, want %d", s.f.turnsCalls.Load(), n)
		}
	}
}

// T-4: the agents show before the transcripts are parsed; tokens and cost fill in when they are.
func TestStagedSnapshot(t *testing.T) {
	s := newStaged(t, usageFixture())
	s.has("loading…") // the first frame: not an empty team
	s.start(s.a.Init())
	deliver[loadedMsg](s)
	s.waitTurns(1) // the parse is under way and stuck
	s.has("builder-1", "builder-2", "reviewer", "Tokens: reading transcripts…")
	s.lacks("loading…", "101.4k", "115.3k")
	for _, a := range []string{"builder-1", "builder-2", "reviewer"} {
		if c := s.cells(a); c[9] != "…" || c[10] != "…" {
			t.Fatalf("%s before the turns: TOKENS %q COST %q, want … (0 would be a claim)", a, c[9], c[10])
		}
	}
	close(s.f.turnsGate)
	deliver[turnsMsg](s)
	s.has("115.3k today", "101.4k", "13.9k")
	s.lacks("reading transcripts…")
	if c := s.cells("builder-2"); c[9] != "0" {
		t.Fatalf("builder-2 has no turns today: TOKENS %q, want 0", c[9])
	}
}

// T-4: a refresh during a slow parse shows new rows, doesn't start a second parse, and once
// turns have landed keeps them until newer ones do.
func TestStagedRefresh(t *testing.T) {
	s := newStaged(t, usageFixture())
	s.start(s.a.Init())
	deliver[loadedMsg](s)
	s.waitTurns(1)
	for range 3 {
		_, cmd := s.a.Update(tickMsg{})
		s.start(cmd)
		m := <-s.msgs
		if _, cmd := s.a.Update(m); cmd != nil {
			t.Fatalf("after a %T: a second read of the turns while the first is still running", m)
		}
	}
	close(s.f.turnsGate)
	deliver[turnsMsg](s)
	s.f.turnsGate = make(chan struct{})
	_, cmd := s.a.Update(tickMsg{})
	s.start(cmd)
	deliver[loadedMsg](s)
	s.waitTurns(2) // the next refresh reads again, and is stuck
	s.has("101.4k", "115.3k today")
	s.lacks("…")
	close(s.f.turnsGate)
	deliver[turnsMsg](s)
}

// T-4: the views made of turns say they're waiting, rather than showing an empty table.
func TestStagedUsageViews(t *testing.T) {
	s := newStaged(t, usageFixture())
	s.start(s.a.Init())
	deliver[loadedMsg](s)
	s.cmd("tasks")
	if c := s.cells("T-1"); c[7] != "…" {
		t.Fatalf("task TOKENS before the turns: %q", c[7])
	}
	s.cmd("usage")
	if b := strings.Join(s.a.top().body(s.a, 160, 10), "\n"); !strings.Contains(b, "reading transcripts…") {
		t.Fatalf(":usage while waiting:\n%s", b)
	}
	close(s.f.turnsGate)
	deliver[turnsMsg](s)
	s.has("builder-1", "50.7k")
	s.lacks("reading transcripts…")
}

// T-4: turns parsed for the project before a switch are dropped, and the new project's are read
// at once, not after the old parse.
func TestStagedSwitch(t *testing.T) {
	f := projectsFixture()
	f.snap.Turns = usageFixture().snap.Turns
	s := newStaged(t, f)
	s.start(s.a.Init())
	deliver[loadedMsg](s)
	s.waitTurns(1)
	old := f.turnsGate
	f.turnsGate = make(chan struct{})
	_, cmd := s.a.Update(switchedMsg{name: "pixme", snap: *f.switchTo})
	s.start(cmd)
	s.waitTurns(2)
	close(old)
	deliver[turnsMsg](s) // the old project's
	if len(s.a.snap.Turns) != 0 {
		t.Fatalf("the old project's %d turns are shown for the new one", len(s.a.snap.Turns))
	}
	s.now = s.now.Add(2 * flashFor) // "switched to pixme" covers the token line
	s.has("reading transcripts…")
	close(f.turnsGate)
	deliver[turnsMsg](s)
	s.lacks("reading transcripts…")
}

// T-4: a parse that fails says so and leaves the team on screen; the next refresh tries again.
func TestStagedTurnsFail(t *testing.T) {
	f := usageFixture()
	f.turnsErr = errors.New("transcript: denied")
	h := newWith(t, f, 160, 30)
	h.has("builder-1", "usage: transcript: denied")
	f.turnsErr = nil
	h.send(tickMsg{})
	h.has("101.4k")
}

// T-4: a refresh is skipped while a load is still under way, so slow loads don't queue up ahead
// of the turns; a load that ends, or fails, lets the next refresh through. An action's load isn't
// skipped: it has to show what the action did.
func TestTickDuringLoad(t *testing.T) {
	h := newH(t, 120, 30)
	_, slow := h.a.Update(tickMsg{})
	if slow == nil {
		t.Fatal("a refresh with nothing under way loads")
	}
	if _, cmd := h.a.Update(tickMsg{}); cmd != nil {
		t.Fatal("a second load queued behind the first")
	}
	if _, cmd := h.a.Update(actionMsg{done: "killed qa"}); cmd == nil {
		t.Fatal("an action's load was skipped")
	} else {
		h.run(cmd)
	}
	h.f.loadErr = errors.New("tasks: bad")
	h.run(slow)
	h.f.loadErr = nil
	n := h.f.count("load")
	h.send(tickMsg{})
	if h.f.count("load") != n+1 {
		t.Fatal("no refresh after the loads ended")
	}
}
