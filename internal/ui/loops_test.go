package ui

import (
	"errors"
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"agent-watch/internal/coxswain"
)

func loopsFixture(t *testing.T) *fake {
	t.Helper()
	raw, err := os.ReadFile("../coxswain/testdata/states.json")
	if err != nil {
		t.Fatal(err)
	}
	ls, err := coxswain.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	f := fixture()
	f.snap.Coxswain, f.snap.Loops = "kc", ls
	return f
}

func rowOf(t *testing.T, h *harness, key string) row {
	t.Helper()
	for _, r := range h.a.top().(*tableView).rows {
		if r.key == key {
			return r
		}
	}
	t.Fatalf("no row %s", key)
	return row{}
}

// L1 (D99)
func TestLoopsView(t *testing.T) {
	h := newWith(t, loopsFixture(t), 170, 30)
	h.cmd("lo")
	h.has("Loops(", "NAME", "PHASE", "WAITING", "COST", "PR")
	for key, want := range map[string]struct{ cells, style string }{
		"samples/awaiting":  {"AwaitingApproval|approval", "waiting"},
		"samples/paused":    {"Paused←Implementing|blocked: token budget", "waiting"},
		"samples/delivered": {"Succeeded|-", "stopped"},
		"other/suspicious":  {"Verifying|-", "busy"},
		"samples/fresh":     {"Pending|-", "busy"},
	} {
		r := rowOf(t, h, key)
		if got := r.cells[2] + "|" + r.cells[4]; got != want.cells || r.style != want.style {
			t.Errorf("%s: %q style %q, want %q %q", key, got, r.style, want.cells, want.style)
		}
	}
	d := rowOf(t, h, "samples/delivered")
	if d.cells[5] != "1.20k" || d.cells[6] != "$0.42" || d.cells[7] != "http://gitea/pr/7" {
		t.Fatalf("delivered cells: %q", d.cells)
	}
}

func (h *harness) selectRow(key string) {
	h.t.Helper()
	v := h.a.top().(*tableView)
	for i, r := range v.rows {
		if r.key == key {
			v.move(i)
			return
		}
	}
	h.t.Fatalf("no row %s", key)
}

// L2 (D99)
func TestLoopKeys(t *testing.T) {
	h := newWith(t, loopsFixture(t), 170, 30)
	h.cmd("loops")
	h.selectRow("samples/paused")
	h.keys("a")
	h.has("not awaiting approval")
	h.none("loop ")
	h.keys("T")
	h.has("only a Loop that failed in its sandbox")
	h.keys("z")
	h.has("Resume paused?")
	h.keys("y")
	if h.last("loop") != "loop samples paused resume" {
		t.Fatalf("resume: %q", h.f.calls)
	}
	h.selectRow("samples/awaiting")
	h.keys("a")
	h.has("Approve the plan of awaiting?")
	h.keys("n")
	if h.f.count("loop samples awaiting approve") != 0 {
		t.Fatal("n approved")
	}
	h.keys("a")
	h.keys("y")
	if h.f.count("loop samples awaiting approve") != 1 {
		t.Fatalf("approve: %q", h.f.calls)
	}
	h.keys("x")
	h.key(tea.KeyEnter) // empty reason
	if h.f.count("loop samples awaiting reject") != 0 {
		t.Fatal("an empty reason rejected")
	}
	h.keys("x")
	h.keys("no")
	h.key(tea.KeyEnter)
	if h.last("loop") != "loop samples awaiting reject --reason no" {
		t.Fatalf("reject: %q", h.f.calls)
	}
	h.f.snap.Loops = append(h.f.snap.Loops,
		coxswain.Loop{Name: "broke", Namespace: "samples", Phase: "Failed", FailedReason: "VerifyInfraFailed"},
		coxswain.Loop{Name: "sandbox", Namespace: "samples", Phase: "Failed", FailedReason: "SandboxFailed"})
	h.send(tickMsg{})
	h.selectRow("samples/broke")
	h.keys("T")
	h.has("only a Loop that failed in its sandbox")
	h.selectRow("samples/sandbox")
	h.keys("T")
	h.has("Retry sandbox?")
	h.keys("y")
	if h.last("loop") != "loop samples sandbox retry" {
		t.Fatalf("retry: %q", h.f.calls)
	}
	h.selectRow("samples/delivered")
	h.keys("o")
	h.has("http://gitea/pr/7")
	h.keys("d")
	if h.last("loop") != "loop samples delivered describe" {
		t.Fatalf("describe: %q", h.f.calls)
	}
	h.has("Loop(samples/delivered)")
}

// L3 (D99, D100)
func TestLoopsOffAndFooter(t *testing.T) {
	h := newH(t, 160, 30)
	h.cmd("loops")
	h.has("coxswain is not configured")
	h.lacks("Loops(")
	h.lacks("Loops:")
	h2 := newWith(t, loopsFixture(t), 160, 30)
	h2.send(tickMsg{})
	h2.a.flash = ""
	h2.has("APPROVE: awaiting (:loops, a)") // D140: the plan waiting on you outranks the count
	h2.f.snap.LoopsErr = "context kc does not exist"
	h2.send(tickMsg{})
	h2.a.flash = ""
	if v := h2.view(); !strings.Contains(v, "coxswain: unreachable") {
		t.Fatalf("unreachable footer:\n%s", v)
	}
}

// D213: :loops says why its Loops are missing or stale, above whatever it last listed.
func TestLoopsUnavailable(t *testing.T) {
	f := loopsFixture(t)
	f.snap.LoopsErr = "coxswain (kc): kubectl: no answer in 10s\nmore"
	h := newWith(t, f, 170, 30)
	h.cmd("loops")
	h.has("loops unavailable: coxswain (kc): kubectl: no answer in 10s", "NAME", "awaiting")
	f.snap.Loops = nil
	h.send(tickMsg{})
	h.has("loops unavailable: ", "Loops(all)[0]")
	f.snap.LoopsErr = ""
	h.send(tickMsg{})
	h.lacks("loops unavailable")
}

// l follows the Loop's phase: the agent's logs while it plans or implements, verify's while
// it verifies, deliver's once it has succeeded; a pod that's gone says why (D120).
func TestLoopLogsFollowPhase(t *testing.T) {
	h := newWith(t, loopsFixture(t), 170, 30)
	h.cmd("lo")
	for key, comp := range map[string]string{"samples/awaiting": "agent", "other/suspicious": "verify", "samples/delivered": "deliver"} {
		h.selectRow(key)
		h.keys("l")
		ns, name, _ := strings.Cut(key, "/")
		if got, want := h.last("loop"), "loop "+ns+" "+name+" logs --component "+comp+" --tail 500"; got != want {
			t.Errorf("%s: %q, want %q", key, got, want)
		}
		h.key(tea.KeyEsc)
	}
	h.f.actErr = errors.New(`error from server (NotFound): pods "x-sandbox" not found in namespace "samples"`)
	h.selectRow("samples/awaiting")
	h.keys("l")
	h.has("agent pod is gone", "AwaitingApproval")
}

// D125: tab toggles between the agents and Loops views; elsewhere it does nothing.
func TestTabTogglesAgentsLoops(t *testing.T) {
	h := newWith(t, loopsFixture(t), 170, 30)
	res := func() *resource {
		v, ok := h.a.top().(*tableView)
		if !ok {
			t.Fatalf("top is %T", h.a.top())
		}
		return v.res
	}
	h.key(tea.KeyTab)
	if res() != loopsRes || len(h.a.stack) != 1 {
		t.Fatalf("tab from agents: %s, stack %d", res().name, len(h.a.stack))
	}
	h.has("Loops(")
	h.key(tea.KeyTab)
	if res() != agentsRes {
		t.Fatalf("tab from loops: %s", res().name)
	}
	h.has("Agents(")

	h.cmd("tasks")
	h.key(tea.KeyTab)
	if res() != tasksRes {
		t.Fatalf("tab in tasks moved to %s", res().name)
	}

	// Without coxswain, tab from agents says why instead of switching.
	h2 := newH(t, 160, 30)
	h2.key(tea.KeyTab)
	if v := h2.a.top().(*tableView); v.res != agentsRes {
		t.Fatalf("tab with no coxswain: %s", v.res.name)
	}
	h2.has("coxswain is not configured")
}
