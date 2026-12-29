package watch

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/agent"
)

// switchFixture is one running, kicked-off agent with every program "on PATH" and context
// hand-offs off, so only a harness switch can ask for a hand-off.
func switchFixture(t *testing.T) *fixture {
	fx := setup(t, oneAgent)
	fx.m.LookPath = func(string) error { return nil }
	fx.spawn("architect")
	fx.ready("architect")
	fx.clk.Add(time.Minute)
	return fx
}

func (fx *fixture) request(o *agent.Override) {
	fx.t.Helper()
	pending, err := fx.m.RequestHarness("architect", o, fx.clk.Now())
	if err != nil || !pending {
		fx.t.Fatalf("RequestHarness: pending=%v err=%v", pending, err)
	}
}

// S1 (D136): a switch with a hand-off asks the idle agent once, waits for its notes and an idle
// report after them, then restarts it on the new harness; the new session's first line says so.
func TestSwitchHandoff(t *testing.T) {
	fx := switchFixture(t)
	fx.writeNotes("architect", "old notes\n")
	fx.clk.Add(handoffFresh + time.Second) // too old to be the hand-off (T-45)
	before := fx.session("architect")
	fx.request(&agent.Override{Runtime: "pi", Model: "vllm/q"})
	if fx.session("architect") != before {
		t.Fatal("restarted before its hand-off")
	}
	fx.status("architect", "busy")
	if fx.tick(); len(fx.sent("architect")) != 0 {
		t.Fatalf("asked while busy: %q", fx.sent("architect"))
	}
	fx.status("architect", "idle")
	r := fx.tick()
	line := one(t, "switch request", fx.sent("architect"))
	if !strings.Contains(line, "🔀") || !strings.Contains(line, "pi vllm/q") || !strings.Contains(line, fx.notesPath("architect")) ||
		len(line) > maxLine || r.Handoff["architect"] != "asked for switch" {
		t.Fatalf("request %q, report %+v", line, r.Handoff)
	}
	fx.clk.Add(time.Minute)
	fx.status("architect", "idle")
	fx.tick()
	if len(fx.sent("architect")) != 1 || fx.session("architect") != before {
		t.Fatalf("asked again or restarted before its notes changed: %q", fx.sent("architect"))
	}
	fx.clk.Add(time.Minute)
	fx.writeNotes("architect", "hand-off\n")
	fx.clk.Add(time.Minute)
	fx.status("architect", "idle")
	r = fx.tick()
	if fx.session("architect") == before || r.Handoff["architect"] != "switched" {
		t.Fatalf("not switched: report %+v", r.Handoff)
	}
	if e, err := fx.m.Effective("architect"); err != nil || e.Runtime != "pi" || e.Model != "vllm/q" || !e.Override {
		t.Fatalf("effective = %+v, %v", e, err)
	}
	if p, err := fx.m.PendingHarness("architect"); err != nil || p != nil {
		t.Fatalf("pending = %+v, %v", p, err)
	}
	fx.f.Sent["aw-architect"] = nil
	fx.status("architect", "idle")
	r = fx.tick()
	line = one(t, "switch restart line", fx.sent("architect"))
	if !strings.Contains(line, "🔀 aw moved you to pi vllm/q") || !strings.Contains(line, fx.notesPath("architect")) ||
		strings.Contains(line, "fresh context") || r.Kicked["architect"] != "restart" {
		t.Fatalf("restart line %q, kicked %+v", line, r.Kicked)
	}
}

// S2 (D136): a hand-off for a switch that doesn't come is reported once, with how to switch now.
func TestSwitchHandoffLate(t *testing.T) {
	fx := switchFixture(t)
	fx.w.HandoffWait = 10 * time.Minute
	fx.request(nil) // back to the persona's harnesses
	fx.status("architect", "idle")
	fx.tick()
	fx.clk.Add(11 * time.Minute)
	r := fx.tick()
	m := one(t, "late mail", human(fx, "hand-off"))
	if !strings.Contains(m.Subject, "switch to its persona's harnesses") || !strings.Contains(m.Body, "aw harness architect") ||
		r.Handoff["architect"] != "late" {
		t.Fatalf("late mail %q\n%s\nreport %+v", m.Subject, m.Body, r.Handoff)
	}
}

// S3 (D136): a switch requested while a context hand-off is under way is applied by its restart.
func TestSwitchDuringContextHandoff(t *testing.T) {
	fx, turns := handoffFixture(t)
	fx.m.LookPath = func(string) error { return nil }
	fx.turn(turns, "architect", 0, 85_000)
	fx.status("architect", "idle")
	fx.tick() // asked for a context hand-off
	fx.request(&agent.Override{Runtime: "pi"})
	fx.clk.Add(time.Minute)
	fx.tick()
	if n := len(fx.sent("architect")); n != 1 {
		t.Fatalf("asked twice: %q", fx.sent("architect"))
	}
	fx.writeNotes("architect", "hand-off\n")
	fx.clk.Add(time.Minute)
	fx.status("architect", "idle")
	if r := fx.tick(); r.Handoff["architect"] != "switched" {
		t.Fatalf("report %+v", r.Handoff)
	}
	if e, _ := fx.m.Effective("architect"); e.Runtime != "pi" {
		t.Fatalf("effective = %+v", e)
	}
}

// S4 (D136): a switch that fails after the hand-off is dropped and the human told; the next pass
// restarts the agent on its current harness.
func TestSwitchHandoffFails(t *testing.T) {
	fx := switchFixture(t)
	before := fx.session("architect")
	fx.request(&agent.Override{Runtime: "pi"})
	fx.status("architect", "idle")
	fx.tick()
	fx.m.LookPath = func(p string) error {
		if p == "pi" {
			return errors.New("not found")
		}
		return nil
	}
	fx.clk.Add(time.Minute)
	fx.writeNotes("architect", "hand-off\n")
	fx.clk.Add(time.Minute)
	fx.status("architect", "idle")
	if _, err := fx.w.Tick(); err == nil || !strings.Contains(err.Error(), "switching architect") {
		t.Fatalf("Tick: %v", err)
	}
	one(t, "failure mail", human(fx, "couldn't be switched"))
	if p, _ := fx.m.PendingHarness("architect"); p != nil {
		t.Fatalf("pending kept: %+v", p)
	}
	if r := fx.tick(); r.Handoff["architect"] != "restarted" || fx.session("architect") == before {
		t.Fatalf("not restarted: %+v", r.Handoff)
	}
	if e, _ := fx.m.Effective("architect"); e.Runtime != "claude-code" || e.Override {
		t.Fatalf("effective = %+v", e)
	}
}

// S5 (D137): a hand-off before a move to coxswain asks the agent to commit its work, and once
// it's written the agent is stopped and remote; no session line follows.
func TestSwitchHandoffToCoxswain(t *testing.T) {
	fx := setup(t, oneAgent+"[coxswain]\ncontext = \"kc\"\nnamespaces = [\"aw-cox\"]\nrepo = \"https://example.invalid/r.git\"\ngit_remote = \"cox\"\n")
	fx.m.LookPath = func(string) error { return nil }
	os.MkdirAll(filepath.Join(fx.m.Home, "loops"), 0o755)
	os.WriteFile(filepath.Join(fx.m.Home, "loops", "architect.yaml"), []byte("spec: {}\n"), 0o644)
	fx.spawn("architect")
	fx.ready("architect")
	fx.clk.Add(time.Minute)
	fx.request(&agent.Override{Runtime: agent.Coxswain})
	fx.status("architect", "idle")
	fx.tick()
	line := one(t, "coxswain request", fx.sent("architect"))
	if !strings.Contains(line, "coxswain") || !strings.Contains(line, "Commit your work") || !strings.Contains(line, fx.notesPath("architect")) ||
		len(line) > maxLine {
		t.Fatalf("request %q (%d chars)", line, len(line))
	}
	fx.clk.Add(time.Minute)
	fx.writeNotes("architect", "hand-off\n")
	fx.clk.Add(time.Minute)
	fx.status("architect", "idle")
	if r := fx.tick(); r.Handoff["architect"] != "switched" {
		t.Fatalf("report %+v", r.Handoff)
	}
	if fx.f.HasSession("aw-architect") {
		t.Fatal("session still running")
	}
	if a, _ := fx.m.Config.Agent("architect"); !a.Remote() {
		t.Fatal("not remote")
	}
	r := fx.tick()
	if len(r.Restarted) != 0 || len(r.Kicked) != 0 {
		t.Fatalf("a remote agent was started or typed into: %+v", r)
	}
}

// S6 (D137): a switch made by another process (aw harness) is seen on the next pass: an agent
// moved from coxswain to a local harness is kicked off.
func TestSwitchFromAnotherProcess(t *testing.T) {
	team := "[[agent]]\nname = \"architect\"\npersona = \"architect\"\nruntime = \"coxswain\"\n" +
		"[coxswain]\ncontext = \"kc\"\nnamespaces = [\"aw-cox\"]\nrepo = \"https://example.invalid/r.git\"\ngit_remote = \"cox\"\n"
	fx := setup(t, team)
	other := setup(t, team) // the aw harness process: its own config, the same project
	other.m.Home, other.m.Root, other.m.Tmux = fx.m.Home, fx.m.Root, fx.f
	other.m.LookPath = func(string) error { return nil }
	fx.tick()
	if sw, err := other.m.SetHarness("architect", &agent.Override{Runtime: "claude-code"}); err != nil || !sw.Started {
		t.Fatalf("switched=%+v err=%v", sw, err)
	}
	fx.status("architect", "idle")
	if r := fx.tick(); r.Kicked["architect"] != "start" {
		t.Fatalf("not kicked off: %+v", r.Kicked)
	}
}
