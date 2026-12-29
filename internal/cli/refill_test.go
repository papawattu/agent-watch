package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/config"
)

// D205: the board needs as many tasks of builder work as the team has builders: each local one,
// plus each remote one's max_loops; [groom] refill overrides it, 0 is off. The watcher asks for
// work only in auto mode (or with [schedule.groom]), with [groom]'s timings.
func TestRefillWiring(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	p := e.project()
	d := e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "")
	want, b := 0, -1
	for i, a := range p.Config.Agents {
		if a.Persona != nil && a.Persona.Name == "builder" {
			want, b = want+1, i
		}
	}
	if b < 0 {
		t.Fatal("the default team has no builder")
	}
	if got := p.refillMin(); got != want {
		t.Fatalf("local builders: %d, want %d", got, want)
	}
	p.Config.Agents[b].Runtime = "coxswain"
	p.Config.Coxswain = &config.Coxswain{MaxLoops: 3}
	if got := p.refillMin(); got != want+2 {
		t.Fatalf("a remote builder with max_loops 3: %d, want %d", got, want+2)
	}
	if w := p.watcher(d); w.RefillMin != 0 {
		t.Fatalf("on outside auto mode: %d", w.RefillMin)
	}
	p.Config.Auto.Approve = "orchestrator"
	w := p.watcher(d)
	if w.RefillMin != want+2 || w.RefillAfter != 30*time.Minute || w.RefillRemind != 2*time.Hour || w.RefillEscalate != 24*time.Hour {
		t.Fatalf("auto mode: %d %v %v %v", w.RefillMin, w.RefillAfter, w.RefillRemind, w.RefillEscalate)
	}
	five := 5
	p.Config.Groom.Refill = &five
	if w := p.watcher(d); w.RefillMin != 5 {
		t.Fatalf("[groom] refill = 5: %d", w.RefillMin)
	}
	zero := 0
	p.Config.Groom.Refill = &zero
	if w := p.watcher(d); w.RefillMin != 0 {
		t.Fatalf("[groom] refill = 0 is off: %d", w.RefillMin)
	}
}

// D206: aw status compact-failed records the failed compaction beside the status, which stays.
func TestStatusCompactFailed(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.run("qa", "status", "busy")
	e.run("qa", "status", "compact-failed")
	state := filepath.Join(e.root, ".aw", "state")
	if b, _ := os.ReadFile(filepath.Join(state, "qa.status")); strings.TrimSpace(string(b)) != "busy" {
		t.Fatalf("status changed: %q", b)
	}
	if p := e.project(); p.Manager.CompactFailedAt("qa").IsZero() {
		t.Fatal("not recorded")
	}
	if p := e.project(); !p.Manager.CompactFailedAt("orchestrator").IsZero() {
		t.Fatal("recorded for another agent")
	}
}
