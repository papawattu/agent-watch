package ui

import (
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"

	"agent-watch/internal/testenv"
)

// P1 (D220): a program that links the TUI asks the terminal nothing while its packages start up.
// bubbletea's init does, and waits 5s for the answer, unless internal/noquery ran before it. The
// test binary links the same packages, so running it with no tests in a terminal shows that.
func TestStartupAsksTerminalNothing(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "CI=") { // termenv takes CI for "not a terminal"
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "TERM=xterm-256color") // it doesn't ask in tmux or screen
	tty, err := testenv.StartPTY(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer tty.Close()
	out, _ := io.ReadAll(tty) // ends with EIO when the process does
	if err := cmd.Wait(); err != nil {
		t.Fatalf("%v: %q", err, out)
	}
	if !strings.Contains(string(out), "PASS") {
		t.Fatalf("the test binary didn't run: %q", out)
	}
	if strings.Contains(string(out), "\x1b") {
		t.Fatalf("the terminal was asked something: %q", out)
	}
}
