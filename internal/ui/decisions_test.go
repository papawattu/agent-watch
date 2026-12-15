package ui

import (
	"strings"
	"testing"
)

// D198: :decisions lists what only the human can decide, with each one's age and command, as the
// summary and aw decisions do (the last list the watcher or aw decisions worked out).
func TestDecisionsView(t *testing.T) {
	f := fixture()
	f.snap.Decisions = []DecisionRow{
		{Kind: "push", Age: "26h", Text: "main is 2 commits ahead of origin/main", Command: "git push origin main", Key: "push"},
		{Kind: "merge", Age: "new", Text: "T-1 not merged by rules: touches go.mod", Command: "aw merge T-1", Key: "merge:T-1"},
	}
	h := newWith(t, f, 160, 30)
	h.cmd("decisions")
	if !strings.HasPrefix(h.a.Current(), "Decisions") {
		t.Fatalf("view = %s", h.a.Current())
	}
	v := h.a.View()
	for _, want := range []string{"COMMAND", "push", "26h", "main is 2 commits ahead", "git push origin main", "aw merge T-1"} {
		if !strings.Contains(v, want) {
			t.Errorf("missing %q in\n%s", want, v)
		}
	}
	h = newWith(t, fixture(), 160, 30)
	h.cmd("decisions")
	if v := h.a.View(); !strings.Contains(v, "nothing needs you") {
		t.Errorf("empty:\n%s", v)
	}
}
