package cli

import (
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"agent-watch/internal/tmux"
	"agent-watch/internal/usage"
)

// countTmux counts the questions that start a tmux process each.
type countTmux struct {
	Tmux
	n *atomic.Int32
}

func (c countTmux) ListSessions() ([]tmux.Session, error) { c.n.Add(1); return c.Tmux.ListSessions() }
func (c countTmux) HasSession(name string) bool           { c.n.Add(1); return c.Tmux.HasSession(name) }

// settle makes everything under dirs look long unchanged: a file changed just now is read again to be sure.
func settle(t *testing.T, dirs ...string) {
	t.Helper()
	old := time.Now().Add(-time.Hour)
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			return os.Chtimes(p, old, old)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// T-44: a refresh with nothing new asks tmux once and reads no message, task, session or turn
// again. This is what keeps an open TUI from using most of a core on a big project.
func TestTUIRefreshWork(t *testing.T) {
	t.Parallel()
	e := usageEnv(t)
	for _, a := range []string{"orchestrator", "reviewer", "builder-1"} {
		e.tmux.Sessions[tmux.SessionName(a)] = &tmux.Session{Name: tmux.SessionName(a)}
	}
	e.run("", "task", "new", "-s", "Login")
	e.run("reviewer", "mail", "send", "human", "-s", "Question", "-m", "x")
	settle(t, e.root, e.vars["HOME"])

	var asked atomic.Int32
	b := e.backend("")
	b.p.Tmux = countTmux{b.p.Tmux, &asked}
	b.p.Manager.Tmux = b.p.Tmux
	refresh := func() (s struct {
		mail  any
		tasks any
		turns []usage.Turn
		human int
		n     int
	}) {
		t.Helper()
		snap := load(t, b)
		turns, err := b.Turns()
		if err != nil || len(turns) == 0 || len(snap.Mail) == 0 || len(snap.Tasks) == 0 {
			t.Fatalf("%d turns, %d messages, %d tasks, %v", len(turns), len(snap.Mail), len(snap.Tasks), err)
		}
		s.mail, s.tasks, s.turns, s.human, s.n = &snap.Mail[0], snap.Tasks[0], turns, len(mailIn(t, snap, "human")), len(snap.Tasks)
		return s
	}
	first := refresh()
	asked.Store(0)
	redone := b.usage.Redone
	again := refresh()
	if n := asked.Load(); n > 1 {
		t.Errorf("tmux was asked %d times in one refresh", n)
	}
	if again.mail != first.mail {
		t.Error("unchanged mailboxes were listed again")
	}
	if again.tasks != first.tasks {
		t.Error("an unchanged task was read again")
	}
	if &again.turns[0] != &first.turns[0] || b.usage.Redone != redone {
		t.Errorf("%d turns were sorted and attributed again with nothing new", b.usage.Redone-redone)
	}

	// What is new shows in the very next refresh.
	e.run("reviewer", "mail", "send", "human", "-s", "Another", "-m", "x")
	e.run("", "task", "new", "-s", "Logout")
	e.tmux.Sessions[tmux.SessionName("qa")] = &tmux.Session{Name: tmux.SessionName("qa")}
	log := filepath.Join(e.vars["HOME"], ".claude", "projects", "-w", "11111111-1111-4111-8111-111111111111.jsonl")
	f, err := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"type":"assistant","timestamp":"2026-12-05T09:29:00Z","message":{"id":"new","model":"claude-opus-5-5","usage":{"input_tokens":7,"output_tokens":1}}}` + "\n")
	f.Close()
	now := refresh()
	if now.human != first.human+1 || now.n != first.n+1 || len(now.turns) != len(first.turns)+1 {
		t.Errorf("after one more of each: %d messages (was %d), %d tasks (was %d), %d turns (was %d)",
			now.human, first.human, now.n, first.n, len(now.turns), len(first.turns))
	}
	if r := agentRow(t, load(t, b), "qa"); r.State != "running" {
		t.Errorf("qa just started: %+v", r)
	}
}
