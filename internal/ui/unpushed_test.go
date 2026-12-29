package ui

import (
	"strings"
	"testing"
	"time"

	"agent-watch/internal/task"
)

// D233: a merge that waits for the push shows as such, in :tasks and on the list, since the merge.
func TestUnpushedShown(t *testing.T) {
	f := listTeam()
	k := inState("T-8", task.Approved, 5*time.Hour, "")
	k.Unpushed = &task.Merge{Head: "abc", By: "devops", At: ago(7 * time.Minute)}
	f.snap.Tasks = []*task.Task{k}
	h := newWith(t, f, 140, 30)
	got := strings.Join(listLines(t, h), "\n")
	if !strings.Contains(got, "merged, not pushed") || strings.Contains(got, "to merge") || !strings.Contains(got, "7m") || !strings.Contains(got, "● 1 active") {
		t.Errorf("the list:\n%s", got)
	}
	h.cmd("tasks")
	if s := h.view(); !strings.Contains(s, "merged, not pushed") {
		t.Errorf(":tasks:\n%s", s)
	}
}
