package cli

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agent-watch/internal/ui"
)

// slowKubectl is a cluster whose Loop lists wait for the test: each one arrives on asked and ends
// when the test sends its answer. most is the most that ever ran at once.
type slowKubectl struct {
	t       *testing.T
	asked   chan []string
	answers chan []byte
	now     atomic.Int32
	most    atomic.Int32
}

func slowCluster(e *env) *slowKubectl {
	k := &slowKubectl{t: e.t, asked: make(chan []string, 10), answers: make(chan []byte)}
	e.respond = func(argv []string) ([]byte, error) {
		n := k.now.Add(1)
		defer k.now.Add(-1)
		if n > k.most.Load() {
			k.most.Store(n)
		}
		k.asked <- argv
		return <-k.answers, nil
	}
	return k
}

// context waits for the next list and returns the context it asks.
func (k *slowKubectl) context() string {
	k.t.Helper()
	select {
	case argv := <-k.asked:
		return argv[2]
	case <-time.After(30 * time.Second):
		k.t.Fatal("no list was started")
	}
	return ""
}

// quiet fails when a list was started that the test didn't ask about.
func (k *slowKubectl) quiet() {
	k.t.Helper()
	select {
	case argv := <-k.asked:
		k.t.Fatalf("one more list: %q", argv)
	default:
	}
}

// loadNow is Load, which must not wait for kubectl.
func loadNow(t *testing.T, b *tuiBackend) ui.Snapshot {
	t.Helper()
	done := make(chan ui.Snapshot, 1)
	go func() {
		s, err := b.Load()
		if err != nil {
			t.Error(err)
		}
		done <- s
	}()
	select {
	case s := <-done:
		return s
	case <-time.After(30 * time.Second):
		t.Fatal("Load waits for kubectl")
	}
	return ui.Snapshot{}
}

func switchTo(t *testing.T, b *tuiBackend, home string) {
	t.Helper()
	if err := b.Switch(home); err != nil {
		t.Fatal(err)
	}
}

func (e *env) later(d time.Duration) {
	e.clkMu.Lock()
	defer e.clkMu.Unlock()
	e.clk = e.clk.Add(d)
}

var noLoops = []byte(`{"items":[]}`)

func states(t *testing.T) []byte { return mustRead(t, "../coxswain/testdata/states.json") }

// T-19 (D228): with a list that doesn't answer, Load has everything else, says that the Loops are
// loading, and starts no second list. The first view and a switch back after the poll both.
func TestTUIBackendLoopsDontBlock(t *testing.T) {
	t.Parallel()
	e := queueEnv(t)
	e.vars["XDG_STATE_HOME"] = t.TempDir()
	home, other := filepath.Join(e.root, ".aw"), projectIn(t, e, "other")
	k := slowCluster(e)
	b := e.backend("")

	for range 2 {
		s := loadNow(t, b)
		if !s.LoopsLoading || !s.LoopsBusy || s.LoopsErr != "" || s.Coxswain != "kc" || len(s.Loops) != 0 {
			t.Fatalf("before the first list: loading %v, busy %v, %q, context %q, %d loops", s.LoopsLoading, s.LoopsBusy, s.LoopsErr, s.Coxswain, len(s.Loops))
		}
		if len(s.Tasks) != 7 || len(s.Agents) != 5 || agentRow(t, s, "cox-builder-1").Status != "…" {
			t.Fatalf("%d tasks, %d agents, remote status %q", len(s.Tasks), len(s.Agents), agentRow(t, s, "cox-builder-1").Status)
		}
	}
	k.context()
	k.quiet()
	k.answers <- states(t)
	b.AwaitLoops()
	s := loadNow(t, b)
	if len(s.Loops) != 5 || s.LoopsLoading || s.LoopsBusy || agentRow(t, s, "cox-builder-1").Status != "idle" {
		t.Fatalf("after it: %d loops, loading %v, busy %v, remote status %q", len(s.Loops), s.LoopsLoading, s.LoopsBusy, agentRow(t, s, "cox-builder-1").Status)
	}

	switchTo(t, b, other)
	loadNow(t, b)
	e.later(time.Minute)
	switchTo(t, b, home)
	if s = loadNow(t, b); len(s.Loops) != 5 || s.LoopsLoading || !s.LoopsBusy {
		t.Fatalf("back after the poll: %d loops, loading %v, busy %v; want the last list, and a new one under way", len(s.Loops), s.LoopsLoading, s.LoopsBusy)
	}
	k.context()
	k.answers <- noLoops
	b.AwaitLoops()
	if s = loadNow(t, b); len(s.Loops) != 0 || s.LoopsLoading || s.LoopsBusy {
		t.Fatalf("the new list has none: %d loops, loading %v, busy %v", len(s.Loops), s.LoopsLoading, s.LoopsBusy)
	}
	k.quiet()
}

// T-19: a list that answers after a switch is its own project's, which has it when shown again.
func TestTUIBackendLoopsAfterSwitch(t *testing.T) {
	t.Parallel()
	e := coxEnv(t)
	e.vars["XDG_STATE_HOME"] = t.TempDir()
	home, other := filepath.Join(e.root, ".aw"), projectIn(t, e, "other")
	toml := filepath.Join(other, "aw.toml")
	os.WriteFile(toml, append(mustRead(t, toml), []byte("\n[coxswain]\ncontext = \"kc2\"\nnamespaces = [\"samples\"]\n")...), 0o644)
	k := slowCluster(e)
	b := e.backend("")
	loadNow(t, b)
	k.context()
	b.mu.Lock()
	first := b.projectCaches
	b.mu.Unlock()

	switchTo(t, b, other)
	k.answers <- states(t)
	first.loops.wait()
	s := loadNow(t, b)
	if s.Coxswain != "kc2" || len(s.Loops) != 0 || !s.LoopsLoading {
		t.Fatalf("the other project: context %q, %d loops, loading %v", s.Coxswain, len(s.Loops), s.LoopsLoading)
	}
	if got := k.context(); got != "kc2" {
		t.Fatalf("listed %s", got)
	}
	switchTo(t, b, home) // while the other's list is under way
	if s = loadNow(t, b); len(s.Loops) != 5 || s.LoopsLoading || s.LoopsBusy {
		t.Fatalf("back: %d loops, loading %v, busy %v", len(s.Loops), s.LoopsLoading, s.LoopsBusy)
	}
	k.quiet()
	k.answers <- noLoops
}

// T-19: an edit of [coxswain] drops the Loops, and the answer of a list from before it. The new
// context's list waits for that one to end: one at a time. Any other edit keeps them on screen.
func TestTUIBackendLoopsConfigEdit(t *testing.T) {
	t.Parallel()
	e := coxEnv(t)
	e.vars["XDG_STATE_HOME"] = t.TempDir()
	home, other := filepath.Join(e.root, ".aw"), projectIn(t, e, "other")
	toml, edits := filepath.Join(home, "aw.toml"), 0
	edit := func(old, new string) {
		t.Helper()
		s := string(mustRead(t, toml))
		if !strings.Contains(s, old) {
			t.Fatalf("aw.toml lacks %q", old)
		}
		os.WriteFile(toml, []byte(strings.Replace(s, old, new, 1)), 0o644)
		edits++
		at := time.Date(2030, 1, 1, edits, 0, 0, 0, time.UTC)
		os.Chtimes(toml, at, at)
	}
	k := slowCluster(e)
	b := e.backend("")
	loadNow(t, b)
	k.context()
	k.answers <- states(t)
	b.AwaitLoops()

	edit("[settings]", "[settings]\nplans_exclude = [\"old/**\"]")
	if s := loadNow(t, b); len(s.Loops) != 5 || s.LoopsLoading || !s.LoopsBusy {
		t.Fatalf("another setting: %d loops, loading %v, busy %v", len(s.Loops), s.LoopsLoading, s.LoopsBusy)
	}
	k.context() // the list that edit started, still under way
	edit("context = \"kc\"", "context = \"kc2\"")
	for range 2 {
		if s := loadNow(t, b); s.Coxswain != "kc2" || len(s.Loops) != 0 || !s.LoopsLoading || !s.LoopsBusy {
			t.Fatalf("a new context: %q, %d loops, loading %v, busy %v", s.Coxswain, len(s.Loops), s.LoopsLoading, s.LoopsBusy)
		}
	}
	k.quiet()
	k.answers <- states(t) // the old context's
	b.AwaitLoops()
	if s := loadNow(t, b); len(s.Loops) != 0 || !s.LoopsLoading || !s.LoopsBusy {
		t.Fatalf("the old context's answer: %d loops, loading %v, busy %v", len(s.Loops), s.LoopsLoading, s.LoopsBusy)
	}
	if got := k.context(); got != "kc2" {
		t.Fatalf("listed %s", got)
	}
	k.answers <- states(t)
	b.AwaitLoops()
	if s := loadNow(t, b); len(s.Loops) != 5 || s.LoopsLoading {
		t.Fatalf("the new context's: %d loops, loading %v", len(s.Loops), s.LoopsLoading)
	}

	switchTo(t, b, other)
	loadNow(t, b)
	edit("context = \"kc2\"", "context = \"kc3\"") // while another project is shown
	switchTo(t, b, home)
	if s := loadNow(t, b); s.Coxswain != "kc3" || len(s.Loops) != 0 || !s.LoopsLoading {
		t.Fatalf("edited meanwhile: %q, %d loops, loading %v", s.Coxswain, len(s.Loops), s.LoopsLoading)
	}
	k.context()
	k.answers <- noLoops
	b.AwaitLoops()
	if k.most.Load() != 1 {
		t.Fatalf("%d lists at once", k.most.Load())
	}
}
