package cli

import (
	"os"
	"strings"
	"testing"

	"agent-watch/internal/agent"
	"agent-watch/internal/procs"
	"agent-watch/internal/tmux"
)

// D247: the shell starts once, in the project's root, as the human; after that the same one is shown.
func TestTUITerminal(t *testing.T) {
	t.Parallel()
	e := mainTeam(t)
	e.vars["SHELL"] = "/bin/sh"
	n := len(e.tmux.Created)
	b := e.backend("")
	for range 2 {
		cmd, err := b.Terminal()
		if err != nil {
			t.Fatal(err)
		}
		if got, want := strings.Join(cmd.Args, " "), "tmux "+strings.Join(tmux.TerminalArgs(b.p.Socket, agent.EnvKeys), " "); got != want {
			t.Fatalf("argv\n got %s\nwant %s", got, want)
		}
	}
	if len(e.tmux.Created) != n+1 {
		t.Fatalf("created %d shells, want 1", len(e.tmux.Created)-n)
	}
	c := e.tmux.Created[n]
	if c.Name != tmux.TerminalSession || c.Dir != e.root || len(c.Env) != 1 || c.Env[tmux.TerminalEnv] != b.p.Socket {
		t.Fatalf("%+v", c)
	}
	for _, want := range []string{"exec env ", " -u AW_AGENT ", " -u AW_PERSONA ", " -u AW_HOME ", "/bin/sh"} {
		if !strings.Contains(c.Cmd, want) {
			t.Errorf("command %q lacks %q", c.Cmd, want)
		}
	}

	e.vars["TMUX"] = "/tmp/tmux-1000/default,1,0" // inside a tmux, as with attach
	if cmd, err := e.backend("").Terminal(); err != nil || strings.Join(cmd.Args[:4], " ") != "env -u TMUX tmux" {
		t.Fatalf("nested: %v %v", cmd, err)
	}
}

func TestTUITerminalErrors(t *testing.T) {
	t.Parallel()
	e := mainTeam(t)
	n := len(e.tmux.Created)
	e.vars["SHELL"] = "/no/such/shell"
	if _, err := e.backend("").Terminal(); err == nil || !strings.Contains(err.Error(), "SHELL=/no/such/shell") {
		t.Fatalf("a shell that isn't there: %v", err)
	}
	e.vars["SHELL"] = "/bin/sh"
	e.vars[tmux.TerminalEnv] = e.backend("").p.Socket
	if _, err := e.backend("").Terminal(); err == nil || !strings.Contains(err.Error(), "already") {
		t.Fatalf("a terminal in itself: %v", err)
	}
	if len(e.tmux.Created) != n {
		t.Fatalf("something was started: %+v", e.tmux.Created[n:])
	}
	e.vars[tmux.TerminalEnv] = "aw-another-project"
	delete(e.vars, "SHELL") // not set: bash or sh
	if _, err := e.backend("").Terminal(); err != nil {
		t.Fatalf("without SHELL: %v", err)
	}
}

// D247: the terminal is no agent, and an agent called terminal is another session.
func TestTerminalIsNoAgent(t *testing.T) {
	t.Parallel()
	e := mainTeam(t)
	e.run("", "up")
	who := e.run("", "who")
	e.vars["SHELL"] = "/bin/sh"
	if _, err := e.backend("").Terminal(); err != nil {
		t.Fatal(err)
	}
	if got := e.run("", "who"); got != who {
		t.Fatalf("who changed:\n%s\nwas\n%s", got, who)
	}
	for _, r := range load(t, e.backend("")).Agents {
		if r.Name == "terminal" || r.State == "orphan" {
			t.Fatalf("on :agents: %+v", r)
		}
	}
	if s := tmux.SessionName("terminal"); s == tmux.TerminalSession || tmux.AgentName(tmux.TerminalSession) != "" {
		t.Fatalf("an agent called terminal would be %s", s)
	}
}

// D247: aw down closes the terminal, unless something runs in it.
func TestDownTerminal(t *testing.T) {
	t.Parallel()
	const pane, other = 100, 200 // the active pane and one in another window
	shell := procs.Proc{PID: pane, Args: []string{"/bin/zsh"}}
	child := func(pid int, args ...string) procs.Proc { return procs.Proc{PID: pid, PPID: pane, Args: args} }
	for _, tc := range []struct {
		name  string
		procs []procs.Proc
		runs  string // "" = closed
	}{
		{"idle", []procs.Proc{shell, {PID: 7, PPID: 1, Args: []string{"vim"}}}, ""},
		{"login shell", []procs.Proc{{PID: pane, Args: []string{"-bash"}}}, ""},
		{"ended child", []procs.Proc{shell, child(7, "")}, ""},
		{"running", []procs.Proc{shell, child(7, "/usr/bin/make", "test"), child(8, "sleep", "9"), child(9, "sleep", "8")}, "make, sleep"},
		{"other window", []procs.Proc{shell, {PID: other, Args: []string{"-bash"}}, {PID: 9, PPID: other, Args: []string{"make"}}}, "make"},
		{"exec", []procs.Proc{{PID: pane, Args: []string{"vim"}}}, "vim"},
		{"down itself", []procs.Proc{shell, child(os.Getpid(), "aw", "down")}, "this aw down"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := mainTeam(t)
			e.run("", "up")
			e.vars["SHELL"] = "/bin/sh"
			if _, err := e.backend("").Terminal(); err != nil {
				t.Fatal(err)
			}
			e.tmux.Panes = map[string][]int{tmux.TerminalSession: {pane, other}}
			e.procs = tc.procs
			out := e.run("", "down")
			open := e.tmux.HasSession(tmux.TerminalSession)
			if tc.runs == "" && (open || !strings.Contains(out, "terminal closed")) {
				t.Fatalf("open=%v\n%s", open, out)
			}
			if tc.runs != "" && (!open || !strings.Contains(out, "still running in it: "+tc.runs+";")) {
				t.Fatalf("open=%v\n%s", open, out)
			}
			if e.tmux.HasSession("aw-watcher") || e.tmux.HasSession("aw-qa") {
				t.Fatalf("the team still runs: %v", e.tmux.Sessions)
			}
		})
	}
	e := mainTeam(t)
	if out := e.run("", "down"); strings.Contains(out, "terminal") {
		t.Fatalf("no terminal, yet down says:\n%s", out)
	}
}
