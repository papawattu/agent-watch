package ui

import (
	"strings"
	"testing"
	"time"

	"agent-watch/internal/task"
)

// D234: :tasks has the last note, cut and on one line, and gives it up first when it is narrow.
func TestTasksNoteColumn(t *testing.T) {
	f := listTeam()
	k := inState("T-8", task.InProgress, 5*time.Hour, "")
	k.Notes = []task.Event{{At: ago(time.Hour), By: "b", Note: "older"}, {At: ago(time.Minute), By: "b", Note: "newest\nof " + strings.Repeat("many ", 20) + "END"}}
	f.snap.Tasks = []*task.Task{k, inState("T-9", task.InProgress, time.Hour, "")}
	h := newWith(t, f, 200, 30)
	h.cmd("tasks")
	s := h.view()
	if !strings.Contains(s, "NOTE") || !strings.Contains(s, "newest of many") || !strings.Contains(s, "…") || strings.Contains(s, "END") || strings.Contains(s, "older") {
		t.Errorf("wide:\n%s", s)
	}
	h = newWith(t, f, 80, 30)
	h.cmd("tasks")
	if s := h.view(); strings.Contains(s, "NOTE") || !strings.Contains(s, "T-8") {
		t.Errorf("narrow:\n%s", s)
	}
}
