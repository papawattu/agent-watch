package ui

import (
	"strings"
	"testing"
)

// D203: :lessons lists the lessons, proposed first, with the commands that decide one.
func TestLessonsView(t *testing.T) {
	f := fixture()
	f.snap.Lessons = []LessonRow{
		{ID: "L-2", State: "applied", Target: "protocol", By: "coach", Age: "3d", Summary: "Say the task in every reply"},
		{ID: "L-3", State: "proposed", Target: "persona:builder", By: "coach", Age: "2h", Summary: "Read docs/API.md first"},
	}
	h := newWith(t, f, 160, 30)
	h.cmd("lessons")
	if !strings.HasPrefix(h.a.Current(), "Lessons") {
		t.Fatalf("view = %s", h.a.Current())
	}
	v := h.a.View()
	for _, want := range []string{"STATE", "TARGET", "L-3", "proposed", "persona:builder", "Read docs/API.md first", "aw lesson accept L-3 | aw lesson reject L-3 -m", "applied"} {
		if !strings.Contains(v, want) {
			t.Errorf("missing %q in\n%s", want, v)
		}
	}
	if strings.Index(v, "L-3") > strings.Index(v, "L-2") {
		t.Errorf("proposed not first:\n%s", v)
	}
	h = newWith(t, fixture(), 160, 30)
	h.cmd("lessons")
	if v := h.a.View(); !strings.Contains(v, "no lessons") {
		t.Errorf("empty:\n%s", v)
	}
}
