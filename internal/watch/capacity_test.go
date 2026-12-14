package watch

import (
	"strings"
	"testing"
	"time"

	"agent-watch/internal/capacity"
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

// D180: an idle agent with unread mail that moves a task along (merged, a review request or
// verdict, a QA result) reserves capacity: it's nudged, and new work waits behind it.
func TestUrgentMailFirst(t *testing.T) {
	fx := setup(t, oneSlot)
	fx.spawn("architect", "orchestrator")
	fx.ready("architect", "orchestrator")
	fx.mail("product-owner", "architect", "an idea") // new work, and first in the team
	if _, err := fx.store.Send(&mail.Message{From: "product-owner", To: []string{"orchestrator"}, Kind: "qa-passed", Subject: "T-1 passed", Body: "b\n"}); err != nil {
		t.Fatal(err)
	}
	r := fx.tick()
	if len(fx.sent("orchestrator")) != 1 || len(fx.sent("architect")) != 0 || !strings.Contains(r.Held["architect"], "anthropic") {
		t.Fatalf("urgent first: orchestrator %q, architect %q, held %+v", fx.sent("orchestrator"), fx.sent("architect"), r.Held)
	}
}

// D193: an agent's own reservation doesn't hold it back. The orchestrator was nudged about urgent
// mail it hasn't read yet, so the watcher reserves the slot for it; its work reminder, at Normal
// priority, must still go out rather than wait for itself with no one busy.
func TestOwnReservationDoesNotHold(t *testing.T) {
	fx := setup(t, oneSlot)
	fx.spawn("architect", "orchestrator")
	fx.ready("architect", "orchestrator")
	if _, err := fx.store.Send(&mail.Message{From: "product-owner", To: []string{"orchestrator"}, Kind: "qa-passed", Subject: "T-2 passed", Body: "b\n"}); err != nil {
		t.Fatal(err)
	}
	if fx.tick(); len(fx.sent("orchestrator")) != 1 {
		t.Fatalf("urgent mail not nudged: %q", fx.sent("orchestrator"))
	}
	fx.setTasks(fx.task("T-1", task.New, "", time.Hour)) // a new task is the orchestrator's move
	fx.clk.Add(4 * time.Minute)
	r := fx.tick()
	if len(fx.sent("orchestrator")) != 2 || r.Worked["orchestrator"] != "T-1" {
		t.Fatalf("held by its own reservation: sent %q, held %+v", fx.sent("orchestrator"), r.Held)
	}
	// Another agent still waits behind the reservation (D180), and behind the turn just taken.
	fx.mail("product-owner", "architect", "an idea")
	fx.clk.Add(time.Second)
	if r = fx.tick(); len(fx.sent("architect")) != 0 || !strings.Contains(r.Held["architect"], "anthropic") {
		t.Fatalf("architect went ahead: %q, held %+v", fx.sent("architect"), r.Held)
	}
}

// D180: with a live gate the group is judged on its servers' load, not on busy agents: a busy
// agent's long turn doesn't hold others back while vLLM has room; a queue in vLLM does.
func TestLoadGate(t *testing.T) {
	fx := setup(t, "[team]\narchitect = 1\norchestrator = 1\nproduct-owner = 1\n")
	g := config.Group{Endpoints: []string{"anthropic"}, Slots: 1, Metrics: []string{"m"}, MaxKV: 0.9, Burst: 9, Window: config.Duration{D: 30 * time.Second}}
	fx.w.Groups = map[string]config.Group{"gpus": g}
	page := "vllm:num_requests_running 1\nvllm:num_requests_waiting 0\nvllm:kv_cache_usage_perc 0.3\n"
	gate := capacity.NewGate("gpus", g)
	gate.Get, gate.Now = func(string) (string, error) { return page, nil }, fx.w.Now
	fx.w.Gates = map[string]*capacity.Gate{"gpus": gate}
	fx.spawn("architect", "orchestrator")
	fx.ready("architect", "orchestrator")
	fx.status("orchestrator", "busy") // would fill the one slot
	fx.mail("product-owner", "architect", "Design T-1")
	if r := fx.tick(); len(fx.sent("architect")) != 1 {
		t.Fatalf("vLLM has room: %q held %+v", fx.sent("architect"), r.Held)
	}
	page = "vllm:num_requests_running 4\nvllm:num_requests_waiting 2\nvllm:kv_cache_usage_perc 0.5\n"
	fx.clk.Add(time.Minute)
	fx.mail("product-owner", "architect", "And T-2")
	fx.status("architect", "idle")
	if r := fx.tick(); len(fx.sent("architect")) != 1 || !strings.Contains(r.Held["architect"], "2 requests waiting") {
		t.Fatalf("a queue in vLLM holds it: %q held %+v", fx.sent("architect"), r.Held)
	}
}
