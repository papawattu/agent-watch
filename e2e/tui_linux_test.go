package e2e

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/testenv"
)

// D220: on a terminal that answers no queries, aw tui draws its first frame without waiting for
// an answer (it took 5s).
func TestTUIFirstFrame(t *testing.T) {
	e2e(t)
	p := newProject(t, "orchestrator")
	cmd := exec.Command(awBin, "tui")
	cmd.Dir = p.dir
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if !strings.HasPrefix(k, "AW_") && k != "TMUX" && k != "TMUX_PANE" && k != "CI" && k != "NO_COLOR" && k != "COLORTERM" {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "TERM=xterm-256color")
	start := time.Now()
	tty, err := testenv.StartPTY(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer tty.Close()
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	watchdog := time.AfterFunc(30*time.Second, func() { cmd.Process.Kill() })
	defer watchdog.Stop()
	var out strings.Builder
	buf := make([]byte, 64<<10)
	for !strings.Contains(out.String(), "<agents>") {
		n, err := tty.Read(buf)
		out.Write(buf[:n])
		if err != nil {
			t.Fatalf("no frame: %v: %q", err, out.String())
		}
	}
	took := time.Since(start)
	load, _ := os.ReadFile("/proc/loadavg")
	t.Logf("first frame after %v (load %s)", took.Round(time.Millisecond), strings.TrimSpace(string(load)))
	for _, q := range []string{"\x1b]10;?", "\x1b]11;?", "\x1b[6n"} {
		if strings.Contains(out.String(), q) {
			t.Errorf("the terminal was asked %q", q)
		}
	}
	// The target is under 1s; the limit only has to tell a wait for an answer (5s) from a busy machine.
	if took > 4*time.Second {
		t.Errorf("first frame after %v", took)
	}
}
