package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// D247: ! opens the human's shell in place of the TUI. ctrl-q leaves it running, exit and ctrl-d end
// it. The project's tmux server is started here with an agent's environment and with a ~/.tmux.conf
// that keeps ended panes and hides the status line: neither may show in the terminal.
func TestE2ETUITerminal(t *testing.T) {
	e2e(t)
	p := newProject(t, "architect")
	home, sock := t.TempDir(), projectSocket(p.dir)
	if err := os.WriteFile(filepath.Join(home, ".tmux.conf"), []byte("set -g remain-on-exit on\nset -g status off\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	server := exec.Command("tmux", "-L", sock, "new-session", "-d", "-s", "aw-architect", "-c", p.dir, "bash --norc --noprofile")
	server.Env = append(os.Environ(), "HOME="+home, "SHELL=/bin/bash", "AW_AGENT=architect", "AW_PERSONA=architect", "AW_HOME=/wrong/.aw",
		"AW_PERSONA_PROMPT=/wrong", "AW_SKILL_DIR=/wrong")
	if out, err := server.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Cleanup(func() { exec.Command("tmux", "-L", sock, "kill-server").Run() })
	running := func() bool { return exec.Command("tmux", "-L", sock, "has-session", "-t", "=terminal").Run() == nil }
	whoBefore := p.must("who")

	s := p.startTUI("HOME="+home, "SHELL=/bin/sh") // not the server's, which tmux would take
	open := func() {
		t.Helper()
		s.shows("Agents(all)[1]")
		s.send("!")
		s.waitFor("the terminal", func(scr string) bool {
			return strings.Contains(scr, "C-q: back to aw") && !strings.Contains(scr, "Agents(")
		})
	}
	line := func(l string) { t.Helper(); s.typeText(l); s.send("Enter") }
	// clear empties the screen and waits until it has: it would wipe what is typed meanwhile, and sh
	// doesn't show that again (T-49). Each marker is new, as the last one may still be on the screen.
	clears := 0
	clear := func() {
		t.Helper()
		clears++
		line(fmt.Sprintf("clear; echo cleared-$((%d+100))", clears))
		s.shows(fmt.Sprintf("cleared-%d", clears+100))
	}

	open()
	line("env | grep ^AW_ | cut -d= -f1 | tr '\\n' ' '; echo vars-end; echo dir=$(pwd) sh=$SHELL")
	s.shows("AW_TERMINAL vars-end")
	s.shows("dir=" + p.dir)
	s.shows("sh=/bin/sh")
	line("clear; " + awBin + " mail send architect -s 'from the shell' -m hello")
	s.shows("sent ")
	if out := p.mustAs("architect", "mail", "read", "latest"); !strings.Contains(out, "From: human") || !strings.Contains(out, "from the shell") {
		t.Fatalf("aw in the terminal didn't act as the human:\n%s", out)
	}

	// Not an agent, for anyone who looks.
	if out := p.must("who"); strings.Contains(out, "terminal") || strings.Count(out, "\n") != strings.Count(whoBefore, "\n") {
		t.Errorf("who:\n%s\nbefore:\n%s", out, whoBefore)
	}
	if out := p.must("watch", "--once"); strings.Contains(out, "terminal") {
		t.Errorf("the watcher:\n%s", out)
	}
	if out, _ := p.aw("", "doctor"); strings.Contains(out, "terminal") || strings.Contains(out, "orphan") {
		t.Errorf("doctor:\n%s", out)
	}

	// A second window, opened with tmux's own keys: still the human's shell, and what runs in the window
	// that isn't shown counts for aw down as well. On the first server, the one with an agent's environment.
	clear()
	line("sleep 4321")
	s.shows("sleep 4321")
	s.send("C-b", "c")
	s.shows("1:")
	line("env | grep ^AW_ | cut -d= -f1 | tr '\\n' ' '; echo window-vars-end")
	s.shows("AW_TERMINAL window-vars-end")
	if scr := s.screen(); strings.Contains(scr, "AW_AGENT") || strings.Contains(scr, "AW_HOME") {
		t.Fatalf("a second window has an agent's variables:\n%s", scr)
	}
	if out := p.must("down"); !strings.Contains(out, "still running in it: sleep;") || !running() {
		t.Fatalf("down with a command in a window that isn't shown:\n%s", out)
	}
	line("tmux set remain-on-exit off; exit") // ~/.tmux.conf holds for windows the human opens
	s.shows("sleep 4321")
	s.send("C-c")

	// ctrl-q: the shell and its command go on, and the next ! shows them.
	clear()
	line("X=kept; sleep 3210")
	s.shows("sleep 3210")
	s.send("C-q")
	s.shows("Agents(all)[1]")
	if out := p.must("down"); !strings.Contains(out, "still running in it: sleep;") || !running() {
		t.Fatalf("down with a command in the terminal:\n%s", out)
	}
	s.send("!")
	s.shows("sleep 3210")
	s.send("C-c")
	line("echo X=[$X]")
	s.shows("X=[kept]")

	// exit and ctrl-d end it, and the next ! starts another.
	line("exit")
	s.shows("Agents(all)[1]")
	eventually(t, "the shell to end", func() bool { return !running() })
	open()
	line("echo X=[$X]")
	s.shows("X=[]")
	s.send("C-d")
	s.shows("Agents(all)[1]")
	eventually(t, "the shell to end on ctrl-d", func() bool { return !running() })

	open()
	line("echo ready-$((40+2))")
	s.shows("ready-42")
	s.send("C-q")
	s.shows("Agents(all)[1]")
	if out := p.must("down"); !strings.Contains(out, "terminal closed") || running() {
		t.Fatalf("down with an idle terminal:\n%s", out)
	}

	// A shell that ends at once: the TUI stays and says so.
	bad := p.startTUI("HOME="+home, "SHELL=/bin/false")
	bad.shows("Agents(all)[1]")
	bad.send("!")
	bad.shows("terminal: ")
	bad.shows("Agents(all)[1]")
}
