package ui

import (
	"strings"
	"testing"
)

// D167: :queue lists the remote queue in its order, with each task's reason.
func TestQueueView(t *testing.T) {
	f := fixture()
	f.snap.Queue = []QueueRow{
		{Position: 1, ID: "T-3", Mark: "!", Priority: "urgent", Title: "fix login", Owner: "cox-builder-2", State: "assigned", Why: "3/3 Loops active"},
		{Position: 2, ID: "T-6", Title: "add search", Owner: "cox-builder-2", State: "changes-requested", Why: "queued"},
		{Position: 3, ID: "T-4", Mark: "↓", Priority: "low", Title: "tidy docs", Owner: "cox-builder-1", State: "assigned", Why: "qwen-gpus is full (2 of 2 slots busy, 1 by Loops)"},
	}
	h := newWith(t, f, 160, 30)
	h.cmd("queue")
	if !strings.HasPrefix(h.a.Current(), "Queue") {
		t.Fatalf("view = %s", h.a.Current())
	}
	v := h.a.View()
	for _, want := range []string{"WHY", "T-3!", "fix login", "cox-builder-2", "3/3 Loops active", "changes-requested",
		"T-4↓", "qwen-gpus is full (2 of 2 slots busy, 1 by Loops)"} {
		if !strings.Contains(v, want) {
			t.Errorf("missing %q in\n%s", want, v)
		}
	}
	if i, j, k := strings.Index(v, "T-3!"), strings.Index(v, "T-6"), strings.Index(v, "T-4↓"); !(i < j && j < k) {
		t.Errorf("the queue's order is kept (%d %d %d):\n%s", i, j, k, v)
	}

	h = newWith(t, fixture(), 160, 30)
	h.cmd("queue")
	if v := h.a.View(); !strings.Contains(v, "nothing queued for remote agents") {
		t.Errorf("empty:\n%s", v)
	}
}
