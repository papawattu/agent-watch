package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"agent-watch/internal/procs"
	"agent-watch/internal/tmux"
	"agent-watch/internal/watch"
)

// duplicateTeam gives e a live server (300) and an orphaned one (100) each running qa and a watcher.
func duplicateTeam(e *env) {
	home := filepath.Join(e.root, ".aw")
	sock := socketFor(e.root)
	in := func(pid, srv int, agent string, args ...string) procs.Proc {
		env := map[string]string{"AW_HOME": home, "TMUX": "/tmp/tmux-1000/" + sock + "," + strconv.Itoa(srv) + ",0"}
		if agent != "" {
			env["AW_AGENT"] = agent
		}
		return procs.Proc{PID: pid, PPID: srv, Args: args, Env: env}
	}
	e.tmux.Server = 300
	e.procs = []procs.Proc{
		{PID: 100, PPID: 1, Args: []string{"tmux", "-L", sock, "new-session"}},
		in(101, 100, "qa", "pi"), in(110, 100, "", "/bin/aw", "watch"),
		{PID: 300, PPID: 1, Args: []string{"tmux", "-L", sock, "new-session"}},
		in(301, 300, "qa", "pi"), in(310, 300, "", "/bin/aw", "watch"),
	}
}

func damageState(t *testing.T, e *env) string {
	t.Helper()
	p := filepath.Join(e.root, ".aw", "state", "watcher.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("{\"agents\":{}}\n}"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// C1: aw doctor reports and exits 1; clean, it says so; --fix stops the orphan and repairs.
func TestDoctorCmd(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	if out := e.run("", "doctor"); !strings.Contains(out, "no problems found") {
		t.Fatalf("clean doctor: %q", out)
	}
	duplicateTeam(e)
	damageState(t, e)
	out, err := e.runIn("", "", "doctor")
	if err == nil {
		t.Fatalf("doctor with problems exited 0:\n%s", out)
	}
	for _, s := range []string{"orphaned tmux server", "100", "qa", "2 aw watch", "watcher.json", "trailing", "aw doctor --fix"} {
		if !strings.Contains(out+err.Error(), s) {
			t.Errorf("doctor output lacks %q:\n%s%v", s, out, err)
		}
	}
	if len(e.signalled) != 0 {
		t.Fatalf("doctor without --fix signalled %v", e.signalled)
	}
	out = e.run("", "doctor", "--fix")
	if len(e.signalled) != 1 || e.signalled[0] != 100 {
		t.Errorf("--fix signalled %v, want [100]", e.signalled)
	}
	if !strings.Contains(out, "stopped orphaned tmux server 100") || !strings.Contains(out, "repaired") {
		t.Errorf("--fix output: %q", out)
	}
}

// C2: aw who lists agents through a damaged state and warns with the doctor's findings.
func TestWhoWarns(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.tmux.Sessions[tmux.SessionName("qa")] = &tmux.Session{Name: tmux.SessionName("qa")}
	p := damageState(t, e)
	if err := os.WriteFile(p, []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}
	duplicateTeam(e)
	var out, errb bytes.Buffer
	root := NewRoot(e.deps("", &out, &errb, ""))
	root.SetArgs([]string{"who"})
	root.SetOut(&out)
	root.SetErr(&errb)
	if err := root.Execute(); err != nil {
		t.Fatalf("who: %v", err)
	}
	if !strings.Contains(out.String(), "qa") {
		t.Errorf("who lists no agents:\n%s", out.String())
	}
	for _, s := range []string{"warning: ", "orphaned tmux server 100", "watcher.json", "aw doctor"} {
		if !strings.Contains(errb.String(), s) {
			t.Errorf("stderr lacks %q:\n%s", s, errb.String())
		}
	}
}

// C3: aw watch refuses to run while another holds the project's lock.
func TestWatchCmdLock(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	l, err := watch.TakeLock(watchLockPath(filepath.Join(e.root, ".aw")))
	if err != nil {
		t.Fatal(err)
	}
	e.fails("", strconv.Itoa(os.Getpid()), "watch", "--once")
	l.Unlock()
	e.run("", "watch", "--once")
}

// U2: the TUI backend lists agents through an unreadable state, and Problems names it.
func TestTUIStateDamaged(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.tmux.Sessions[tmux.SessionName("qa")] = &tmux.Session{Name: tmux.SessionName("qa")}
	p := damageState(t, e)
	if err := os.WriteFile(p, []byte("garbage"), 0o644); err != nil {
		t.Fatal(err)
	}
	duplicateTeam(e)
	s, err := e.backend("").Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if r := agentRow(t, s, "qa"); r.State != "running" {
		t.Errorf("qa row %+v", r)
	}
	j := strings.Join(s.Problems, "\n")
	for _, w := range []string{"orphaned tmux server 100", "watcher.json"} {
		if !strings.Contains(j, w) {
			t.Errorf("Problems lack %q: %q", w, j)
		}
	}
}

// D173 (auto-loops A4): with [auto] merge = "rules" and no real reviewer, aw up refuses to start
// the team and aw doctor reports it.
func TestAutoMergeNeedsReviewerCLI(t *testing.T) {
	t.Parallel()
	e := gitProject(t)
	os.WriteFile(filepath.Join(e.root, ".aw", "aw.toml"), []byte("[team]\norchestrator = 1\nbuilder = 1\n[auto]\nmerge = \"rules\"\n"), 0o644)
	e.fails("", "no reviewer", "up", "--no-watch")
	e.fails("", "1 problem(s) found", "doctor")
	d := e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "")
	p, err := d.load()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(p.problems(d), "\n"); !strings.Contains(got, "no reviewer") {
		t.Fatalf("aw who and the TUI show it too: %q", got)
	}
	os.WriteFile(filepath.Join(e.root, ".aw", "aw.toml"), []byte("[team]\norchestrator = 1\nbuilder = 1\nreviewer = 1\n[auto]\nmerge = \"rules\"\n"), 0o644)
	e.run("", "up", "--no-watch")
}
