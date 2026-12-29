package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// hangingKubectl is a kubectl whose API server never answers. The shell's child holds the
// output pipes open after the shell is killed, as a credential plugin of kubectl's would.
func hangingKubectl(t *testing.T) string {
	bin := filepath.Join(t.TempDir(), "kubectl")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nsleep 20\necho '{}'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

// D213: a hung API server is given up on after poll_timeout, and the Loops say so.
// Not parallel: a test that forks meanwhile could still have the script it writes open, and then it doesn't run (ETXTBSY).
func TestTUIBackendLoopsTimeout(t *testing.T) {
	e := initialised(t)
	cfg := filepath.Join(e.root, ".aw", "aw.toml")
	orig, _ := os.ReadFile(cfg)
	os.WriteFile(cfg, append(orig, []byte("\n[coxswain]\ncontext = \"kc\"\nnamespaces = [\"samples\"]\npoll_timeout = \"200ms\"\nkubectl = \""+hangingKubectl(t)+"\"\n")...), 0o644)
	d := e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "")
	d.Run = nil // the real runner
	b, err := newTUIBackend(d)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	s := load(t, b)
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("the list took %s", took)
	}
	if !strings.Contains(s.LoopsErr, "no answer in 200ms") || s.LoopsLoading {
		t.Fatalf("LoopsErr: %q, loading %v", s.LoopsErr, s.LoopsLoading)
	}
}

// D213: a list that times out keeps the last Loops, and the next one waits a whole poll from
// when it gave up, so a cluster that's down isn't asked back to back.
func TestTUIBackendLoopsTimeoutFakeRunner(t *testing.T) {
	t.Parallel()
	e := coxEnv(t)
	b, err := newTUIBackend(e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, ""))
	if err != nil {
		t.Fatal(err)
	}
	if s := load(t, b); len(s.Loops) != 5 {
		t.Fatalf("first load: %d loops", len(s.Loops))
	}
	e.clk = e.clk.Add(16 * time.Second)
	n := len(e.ran)
	e.respond = func([]string) ([]byte, error) {
		e.clkMu.Lock() // Load's other reads call Now meanwhile (T-4)
		defer e.clkMu.Unlock()
		e.clk = e.clk.Add(20 * time.Second) // longer than poll
		return nil, errors.New("kubectl: no answer in 20s")
	}
	s := load(t, b)
	if len(s.Loops) != 5 || !strings.Contains(s.LoopsErr, "no answer in 20s") {
		t.Fatalf("timed out: %d loops, %q", len(s.Loops), s.LoopsErr)
	}
	if s = load(t, b); len(e.ran) != n+1 || s.LoopsErr == "" {
		t.Fatalf("listed %d times right after a timeout, %q", len(e.ran)-n, s.LoopsErr)
	}
}

// Not parallel: a test that forks meanwhile could still have the script it writes open, and then it doesn't run (ETXTBSY).
func TestExecRunner(t *testing.T) {
	r := execRunner{timeout: 200 * time.Millisecond}
	if _, err := r.Run([]string{hangingKubectl(t)}); err == nil || err.Error() != "kubectl: no answer in 200ms" {
		t.Fatalf("hung: %v", err)
	}
	r.timeout = time.Minute
	if out, err := r.Run([]string{"sh", "-c", "echo hi"}); err != nil || string(out) != "hi\n" {
		t.Fatalf("in time: %q %v", out, err)
	}
	if _, err := r.Run([]string{"sh", "-c", "echo no such context >&2; exit 1"}); err == nil || err.Error() != "no such context" {
		t.Fatalf("stderr: %v", err)
	}
	if out, err := (execRunner{}).Run([]string{"sh", "-c", "echo hi"}); err != nil || string(out) != "hi\n" {
		t.Fatalf("no limit: %q %v", out, err)
	}
}

// D213: kubectl-cox may wait on a pod for 30s, so it doesn't get the poll's limit.
func TestCoxClientLimits(t *testing.T) {
	t.Parallel()
	e := coxEnv(t)
	d := e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "")
	d.Run = nil
	p, err := d.load()
	if err != nil {
		t.Fatal(err)
	}
	cx, err := d.cox(p)
	if err != nil {
		t.Fatal(err)
	}
	if got := cx.Poll.(execRunner).timeout; got != 10*time.Second {
		t.Fatalf("polls: %s", got)
	}
	if got := cx.Run.(execRunner).timeout; got < time.Minute {
		t.Fatalf("kubectl-cox: %s", got)
	}
}
