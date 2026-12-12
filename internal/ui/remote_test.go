package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"agent-watch/internal/coxswain"
	"agent-watch/internal/task"
)

func remoteFixture(loops ...coxswain.Loop) *fake {
	f := fixture()
	f.snap.Coxswain = "kc"
	f.snap.Agents = append(f.snap.Agents, AgentRow{Name: "cox-b", Persona: "builder", State: "remote", Status: "busy", Runtime: "coxswain (switched)"})
	f.snap.Tasks = append(f.snap.Tasks,
		&task.Task{ID: "T-5", Title: "Remote work", State: task.InProgress, Owner: "cox-b", Created: t0},
		&task.Task{ID: "T-6", Title: "Old work", State: task.Closed, Owner: "cox-b", Created: t0})
	f.snap.Loops = loops
	return f
}

func coxLoop(name, phase string, created time.Time) coxswain.Loop {
	return coxswain.Loop{Name: name, Namespace: "aw-cox", Phase: phase, Created: created, Iteration: 3, Tokens: 12300, Cost: "0.42",
		Labels: map[string]string{coxswain.AgentLabel: "cox-b", "agent-watch/task": "T-5"}}
}

// logsFor answers the logs call whatever tail the pane asks for.
func logsFor(f *fake, l coxswain.Loop, comp, out string) {
	for n := 1; n < 200; n++ {
		f.texts[fmt.Sprintf("loop %s %s logs --component %s --tail %d", l.Namespace, l.Name, comp, n)] = out
	}
}

// R1 (D138): Enter on a remote agent opens its Loop: header, tasks and the live logs, following.
func TestRemotePane(t *testing.T) {
	old := coxLoop("cox-b-t-5-1", "Failed", t0.Add(-2*time.Hour))
	cur := coxLoop("cox-b-t-5-2", "Implementing", t0.Add(-time.Hour))
	f := remoteFixture(old, cur)
	logsFor(f, cur, "agent", "step 3: editing gallery.js")
	h := newWith(t, f, 140, 40)
	h.cmd("agents")
	h.selectRow("cox-b")
	h.key(tea.KeyEnter)
	h.has("Remote(cox-b)[following]", "cox-b-t-5-2 (aw-cox)", "task T-5", "Implementing", "iteration 3",
		"12.3k tokens", "$0.42", "T-5", "Remote work", "logs (agent)", "step 3: editing gallery.js")
	h.lacks("cox-b-t-5-1", "Old work", "error:")
	if h.f.count("capture cox-b") != 0 {
		t.Fatal("a remote agent's pane captured tmux")
	}

	logsFor(f, cur, "agent", "step 4: running checks")
	h.send(tickMsg{})
	h.has("step 4: running checks")
	h.keys("f")
	h.has("Remote(cox-b)[paused]")
	n := len(h.f.calls)
	h.send(tickMsg{})
	if strings.Contains(strings.Join(h.f.calls[n:], "\n"), "logs") {
		t.Fatal("paused remote pane fetched logs")
	}
}

// R2: the :loops keys act on the pane's Loop.
func TestRemotePaneKeys(t *testing.T) {
	cur := coxLoop("cox-b-t-5-1", "AwaitingApproval", t0)
	h := newWith(t, remoteFixture(cur), 140, 40)
	h.cmd("agents")
	h.selectRow("cox-b")
	h.key(tea.KeyEnter)
	h.has("Waiting", "approval")
	h.keys("a")
	h.has("Approve the plan of cox-b-t-5-1?")
	h.keys("y")
	if h.f.count("loop aw-cox cox-b-t-5-1 approve") != 1 {
		t.Fatalf("approve: %q", h.f.calls)
	}
	h.keys("v")
	if h.last("loop") != "loop aw-cox cox-b-t-5-1 plan" {
		t.Fatalf("plan: %q", h.last("loop"))
	}
}

// R3: a finished Loop shows its history; an agent without a Loop says why, and keys say so.
func TestRemotePaneNoLoop(t *testing.T) {
	done := coxLoop("cox-b-t-5-1", "Succeeded", t0)
	done.PR = "https://example.test/pr/7"
	f := remoteFixture(done)
	f.texts["loop aw-cox cox-b-t-5-1 history"] = "Planning → Implementing → Succeeded"
	h := newWith(t, f, 140, 40)
	h.cmd("agents")
	h.selectRow("cox-b")
	h.key(tea.KeyEnter)
	h.has("── history", "Planning → Implementing → Succeeded", "https://example.test/pr/7")
	for _, c := range h.f.calls {
		if strings.Contains(c, " logs ") {
			t.Fatalf("fetched logs of a finished Loop: %q", c)
		}
	}

	f2 := remoteFixture()
	f2.snap.Tasks[len(f2.snap.Tasks)-2].State = task.InReview
	h2 := newWith(t, f2, 140, 40)
	h2.cmd("agents")
	h2.selectRow("cox-b")
	h2.key(tea.KeyEnter)
	h2.has("No Loop: nothing needs work from cox-b now (T-5 is in-review)")
	h2.keys("a")
	h2.has("cox-b has no Loop")
	h2.none("loop ")

	if got := noLoop("cox-b", []*task.Task{{ID: "T-7", State: task.ChangesRequested}}); !strings.Contains(got, "T-7 waits for the watcher") {
		t.Fatal(got)
	}
	if got := noLoop("cox-b", nil); !strings.Contains(got, "no open tasks") {
		t.Fatal(got)
	}
}

func TestAgentLoop(t *testing.T) {
	a := coxLoop("a", "Failed", t0.Add(time.Hour))
	b := coxLoop("b", "Implementing", t0)
	c := coxLoop("c", "Succeeded", t0.Add(2*time.Hour))
	other := coxLoop("d", "Implementing", t0.Add(3*time.Hour))
	other.Labels = map[string]string{coxswain.AgentLabel: "someone"}
	if l, _ := agentLoop([]coxswain.Loop{a, b, c, other}, "cox-b"); l.Name != "b" {
		t.Fatalf("unfinished first: %s", l.Name)
	}
	if l, _ := agentLoop([]coxswain.Loop{a, c}, "cox-b"); l.Name != "c" {
		t.Fatalf("newest finished: %s", l.Name)
	}
	if _, ok := agentLoop([]coxswain.Loop{other}, "cox-b"); ok {
		t.Fatal("found another agent's Loop")
	}
}

// D140: a Loop awaiting approval is hard to miss: a footer badge naming it (the oldest when
// there are several), "approve plan" on its agent's row, and the keys in the remote pane.
func TestApprovalIsObvious(t *testing.T) {
	older := coxLoop("cox-b-t-5-1", "AwaitingApproval", t0.Add(-time.Hour))
	h := newWith(t, remoteFixture(older), 160, 40)
	h.cmd("agents")
	h.a.flash = ""
	h.has("APPROVE: cox-b-t-5-1 (:loops, a)", "(approve plan)")
	newer := coxLoop("cox-b-t-6-1", "AwaitingApproval", t0)
	h.f.snap.Loops = append(h.f.snap.Loops, newer)
	h.send(tickMsg{})
	h.a.flash = ""
	h.has("APPROVE: 2 Loops, oldest cox-b-t-5-1")
	h.selectRow("cox-b")
	h.key(tea.KeyEnter)
	h.has("your approval", "v reads the plan, a approves, x rejects")

	h.f.snap.Problems = []string{"aw process(es) running a binary that has since been replaced"}
	h.key(tea.KeyEsc)
	h.send(tickMsg{})
	h.a.flash = ""
	h.has("APPROVE: 2 Loops", "binary that has since been replaced") // a doctor finding doesn't hide it

	quiet := newWith(t, remoteFixture(coxLoop("cox-b-t-5-1", "Implementing", t0)), 160, 40)
	quiet.cmd("agents")
	quiet.a.flash = ""
	quiet.lacks("APPROVE", "approve plan")
}
