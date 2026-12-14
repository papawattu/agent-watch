package watch

import (
	"strings"
	"testing"
	"time"

	"agent-watch/internal/config"
	"agent-watch/internal/coxswain"
	"agent-watch/internal/mail"
	"agent-watch/internal/task"
)

// The built-in personas run on claude-code, so their endpoint is anthropic; one slot makes it full.
const oneSlot = "[team]\narchitect = 1\norchestrator = 1\nproduct-owner = 1\n[endpoints.anthropic]\nslots = 1\n"

// C1 (D151, AC 2): a mail nudge waits while the agent's endpoint is full, and goes out on the
// first tick after a slot frees. Mail from the human always goes out.
func TestNudgeHeldWhileEndpointFull(t *testing.T) {
	fx := setup(t, oneSlot)
	fx.spawn("architect", "orchestrator")
	fx.ready("architect", "orchestrator")
	fx.status("orchestrator", "busy")
	fx.mail("product-owner", "architect", "Design T-1")
	r := fx.tick()
	if n := len(fx.sent("architect")); n != 0 {
		t.Fatalf("nudged while anthropic is full: %q", fx.sent("architect"))
	}
	if !strings.Contains(r.Held["architect"], "anthropic") {
		t.Fatalf("held: %+v", r.Held)
	}
	if r = fx.tick(); len(r.Held) != 0 || len(fx.sent("architect")) != 0 {
		t.Fatalf("still held, reported again: %+v", r.Held)
	}
	fx.status("orchestrator", "idle")
	if r = fx.tick(); len(fx.sent("architect")) != 1 || r.Nudged["architect"] != 1 {
		t.Fatalf("a slot freed: %q", fx.sent("architect"))
	}
	// The human's mail goes out even while the endpoint is full.
	fx.f.Sent["aw-architect"] = nil
	fx.status("orchestrator", "busy")
	fx.mail(mail.Human, "architect", "Quick question")
	if fx.tick(); len(fx.sent("architect")) != 1 {
		t.Fatalf("human mail held: %q", fx.sent("architect"))
	}
}

// C2 (D151): a line typed in a tick takes a slot at once, so two idle agents with mail on a
// one-slot endpoint don't both get nudged in the same tick.
func TestNudgeTakesASlotInTheSameTick(t *testing.T) {
	fx := setup(t, oneSlot)
	fx.spawn("architect", "orchestrator")
	fx.ready("architect", "orchestrator")
	fx.mail("product-owner", "architect", "one")
	fx.mail("product-owner", "orchestrator", "two")
	r := fx.tick()
	if n := len(fx.sent("architect")) + len(fx.sent("orchestrator")); n != 1 || len(r.Held) != 1 {
		t.Fatalf("one slot: %d nudged, held %+v", n, r.Held)
	}
}

// C3 (D151): a work nudge waits too, and its reminder count doesn't move while held.
func TestWorkNudgeHeldWhileEndpointFull(t *testing.T) {
	fx := setup(t, oneSlot)
	fx.spawn("architect", "orchestrator")
	fx.ready("architect", "orchestrator")
	fx.status("architect", "busy")
	fx.setTasks(fx.task("T-1", task.New, "", time.Hour)) // a new task is the orchestrator's move
	fx.clk.Add(4 * time.Minute)
	if r := fx.tick(); len(fx.sent("orchestrator")) != 0 || !strings.Contains(r.Held["orchestrator"], "anthropic") {
		t.Fatalf("worked while full: %q, held %+v", fx.sent("orchestrator"), r.Held)
	}
	fx.status("architect", "idle")
	fx.clk.Add(time.Second)
	if r := fx.tick(); len(fx.sent("orchestrator")) != 1 || r.Worked["orchestrator"] != "T-1" {
		t.Fatalf("a slot freed: %q", fx.sent("orchestrator"))
	}
}

// C4 (D151): with no [endpoints] entry a hosted endpoint has no limit.
func TestHostedEndpointUnlimited(t *testing.T) {
	fx := setup(t, "[team]\narchitect = 1\norchestrator = 1\nproduct-owner = 1\n")
	fx.spawn("architect", "orchestrator")
	fx.ready("architect", "orchestrator")
	fx.status("orchestrator", "busy")
	fx.mail("product-owner", "architect", "Design T-1")
	if r := fx.tick(); len(fx.sent("architect")) != 1 || len(r.Held) != 0 {
		t.Fatalf("hosted held: %+v", r.Held)
	}
}

// C5 (D152): Held reads who is being held back, and why, from the state file; a nudge that went
// out clears it.
func TestHeldFromStateFile(t *testing.T) {
	fx := setup(t, oneSlot)
	fx.spawn("architect", "orchestrator")
	fx.ready("architect", "orchestrator")
	fx.status("orchestrator", "busy")
	fx.mail("product-owner", "architect", "Design T-1")
	fx.tick()
	held, err := Held(fx.w.StateFile)
	if err != nil || len(held) != 1 || !strings.Contains(held["architect"], "anthropic is full") {
		t.Fatalf("held: %+v %v", held, err)
	}
	fx.status("orchestrator", "idle")
	fx.tick()
	if held, err = Held(fx.w.StateFile); err != nil || len(held) != 0 {
		t.Fatalf("after the nudge: %+v %v", held, err)
	}
}

// D161 (auto-loops A1): endpoints in a cluster.toml group share the group's slots, and a running
// Loop (counted at each Loop poll, from every project) takes a slot on the Loops' endpoint, so
// local agents' nudges wait while Loops fill the GPUs.
func TestNudgeHeldWhileGroupFull(t *testing.T) {
	fx := setup(t, "[team]\narchitect = 1\norchestrator = 1\nproduct-owner = 1\n")
	fx.w.Groups = map[string]config.Group{"gpus": {Endpoints: []string{"anthropic"}, Slots: 1}}
	fx.w.LoopEndpoint = "anthropic"
	loops := []coxswain.Loop{{Name: "builder-2-t-7-1", Namespace: "aw-cox", Phase: "Implementing"}}
	fx.w.Loops = func() ([]coxswain.Loop, error) { return nil, nil }
	fx.w.AllLoops = func() ([]coxswain.Loop, error) { return loops, nil }
	fx.spawn("architect")
	fx.ready("architect")
	fx.mail("product-owner", "architect", "Design T-1")
	r := fx.tick()
	if len(fx.sent("architect")) != 0 || r.Held["architect"] != "gpus is full (1 of 1 slots busy, 1 by Loops)" {
		t.Fatalf("a Loop fills the group: sent %q, held %+v", fx.sent("architect"), r.Held)
	}
	loops[0].Phase = "Verifying" // verify runs checks, not the model
	if fx.tick(); len(fx.sent("architect")) != 1 {
		t.Fatalf("the Loop left the model: %q", fx.sent("architect"))
	}
}

// D161: cluster.toml's slot count for an endpoint overrides the project's (here: hosted, no limit).
func TestNudgeClusterEndpointSlots(t *testing.T) {
	fx := setup(t, "[team]\narchitect = 1\norchestrator = 1\nproduct-owner = 1\n")
	fx.w.EndpointSlots = map[string]int{"anthropic": 1}
	fx.spawn("architect", "orchestrator")
	fx.ready("architect", "orchestrator")
	fx.status("orchestrator", "busy")
	fx.mail("product-owner", "architect", "Design T-1")
	if r := fx.tick(); len(fx.sent("architect")) != 0 || r.Held["architect"] != "anthropic is full (1 of 1 slots busy)" {
		t.Fatalf("held: %+v", r.Held)
	}
}

// D162 (auto-loops A1): other projects' busy local agents count on the same endpoints, so a
// nudge waits while another team fills the shared hardware.
func TestNudgeHeldByOtherProjects(t *testing.T) {
	fx := setup(t, oneSlot)
	other := map[string]int{"anthropic": 1}
	fx.w.OtherBusy = func() map[string]int { return other }
	fx.spawn("architect")
	fx.ready("architect")
	fx.mail("product-owner", "architect", "Design T-1")
	if r := fx.tick(); len(fx.sent("architect")) != 0 || r.Held["architect"] != "anthropic is full (1 of 1 slots busy)" {
		t.Fatalf("another project fills the slot: sent %q, held %+v", fx.sent("architect"), r.Held)
	}
	other = map[string]int{}
	if fx.tick(); len(fx.sent("architect")) != 1 {
		t.Fatalf("the other project went idle: %q", fx.sent("architect"))
	}
}
