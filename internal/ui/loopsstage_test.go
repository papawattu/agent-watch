package ui

import (
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// stagedLoops is an App whose first view has no Loops yet: their list waits for f.loopsGate.
func stagedLoops(t *testing.T) (*staged, chan struct{}) {
	f := remoteFixture()
	f.snap.LoopsBusy, f.snap.LoopsLoading = true, true
	f.snap.Agents[3].Status = "…"
	s := newStaged(t, f)
	close(f.turnsGate)
	f.loopsGate = make(chan struct{})
	return s, f.loopsGate
}

// waitLoops waits until AwaitLoops was called n times.
func (s *staged) waitLoops(n int32) {
	s.t.Helper()
	for end := time.Now().Add(10 * time.Second); s.f.loopsCalls.Load() < n; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			s.t.Fatalf("AwaitLoops called %d times, want %d", s.f.loopsCalls.Load(), n)
		}
	}
}

// T-19 (D228): the team shows while the Loops are listed. The list shows when it arrives, with no
// refresh in between, and only one wait for it runs at a time.
func TestLoopsStage(t *testing.T) {
	s, gate := stagedLoops(t)
	s.start(s.a.Init())
	deliver[loadedMsg](s)
	deliver[turnsMsg](s)
	s.has("builder-1", "cox-b", "Loops: loading…")
	for range 2 { // refreshes meanwhile
		_, cmd := s.a.Update(tickMsg{})
		s.start(cmd)
		deliver[loadedMsg](s)
		deliver[turnsMsg](s)
	}
	l := coxLoop("cox-b-t-5-1", "Implementing", t0)
	s.f.snap.Loops = append(s.f.snap.Loops, l)
	s.f.snap.LoopsBusy, s.f.snap.LoopsLoading = false, false
	close(gate)
	deliver[loopsMsg](s)
	deliver[loadedMsg](s) // not a loopsMsg: a second wait would have ended too
	deliver[turnsMsg](s)
	s.has("Loops: 1")
	s.lacks("Loops: loading…")
	select {
	case m := <-s.msgs:
		t.Fatalf("a %T after the list landed", m)
	case <-time.After(50 * time.Millisecond):
	}

	s.f.snap.LoopsBusy = true // the next poll's list: waited for again, and nothing on screen says so
	s.f.loopsGate = make(chan struct{})
	before := s.view()
	_, cmd := s.a.Update(tickMsg{})
	s.start(cmd)
	deliver[loadedMsg](s)
	deliver[turnsMsg](s)
	if after := s.view(); after != before {
		t.Fatalf("a refresh of the Loops shows:\n%s\nbefore it:\n%s", after, before)
	}
	s.waitLoops(2)
	s.f.snap.LoopsBusy, s.f.snap.Loops = false, nil
	close(s.f.loopsGate)
	deliver[loopsMsg](s)
	deliver[loadedMsg](s)
	s.has("Loops: 0")
}

// T-19: until the first list, nothing claims that there are no Loops.
func TestLoopsLoadingViews(t *testing.T) {
	f := remoteFixture()
	f.snap.LoopsLoading = true
	f.snap.Agents[3].Status = "…"
	h := newWith(t, f, 170, 30)
	h.lacks("no Loop", "Loops: 0", "unreachable")
	if g := h.a.gauges(nil, nil)["cox-b"]; g.remote != "…" {
		t.Fatalf("the panel: %q", g.remote)
	}
	h.cmd("loops")
	h.has("loading Loops…", "Loops: loading…")
	h.lacks("unavailable")
	h.cmd("agents")
	h.selectRow("cox-b")
	h.key(tea.KeyEnter)
	h.has("Remote(cox-b)", "loading Loops…", "T-5", "Remote work")
	h.lacks("No Loop", "unreachable")
	h.keys("a")
	h.has("the Loops are still loading")
	h.lacks("has no Loop")

	f.snap.LoopsLoading, f.snap.LoopsErr = false, "kubectl: no answer in 10s" // the first list failed
	h.send(tickMsg{})
	h.has("coxswain unreachable: kubectl: no answer in 10s")
	h.lacks("loading Loops…")
}

// T-19: a wait from before a project switch loads nothing, and the new project has its own.
func TestLoopsStageSwitch(t *testing.T) {
	s, old := stagedLoops(t)
	s.start(s.a.Init())
	deliver[loadedMsg](s)
	deliver[turnsMsg](s)
	s.waitLoops(1)
	next := s.f.snap
	s.f.loopsGate = make(chan struct{})
	next.Project = "pixme"
	_, cmd := s.a.Update(switchedMsg{name: "pixme", snap: next})
	s.start(cmd)
	deliver[turnsMsg](s)
	s.waitLoops(2)
	loads := s.f.count("load")
	close(old)
	deliver[loopsMsg](s)
	if n := s.f.count("load"); n != loads || !s.a.loopsWait {
		t.Fatalf("the old project's list: %d loads, waiting for the new one's %v", n-loads, s.a.loopsWait)
	}
	s.f.snap.LoopsBusy, s.f.snap.LoopsLoading = false, false
	close(s.f.loopsGate)
	deliver[loopsMsg](s)
	deliver[loadedMsg](s)
	s.lacks("Loops: loading…")
}
