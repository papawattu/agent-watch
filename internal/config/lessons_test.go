package config

import (
	"strings"
	"testing"
	"time"
)

// D203: [schedule.lessons] changes how often the lessons digest goes out (every, default 24h) or
// turns it off; [lessons] aw_backlog is where lessons about aw itself are filed.
func TestLessonsConfig(t *testing.T) {
	c := parse(t, "")
	if s := c.Schedule; s.Lessons || s.LessonsOff || s.LessonsEvery() != 24*time.Hour || c.Lessons.AWBacklog != "" {
		t.Fatalf("defaults: %+v %+v", s, c.Lessons)
	}
	c = parse(t, "[lessons]\naw_backlog = \"/src/agent-watch/PLAN.md\"\n\n[schedule.lessons]\nevery = \"12h\"\n")
	if s := c.Schedule; !s.Lessons || s.LessonsOff || s.LessonsEvery() != 12*time.Hour || c.Lessons.AWBacklog != "/src/agent-watch/PLAN.md" {
		t.Fatalf("set: %+v %+v", s, c.Lessons)
	}
	if s := parse(t, "[schedule.lessons]\noff = true\n").Schedule; !s.LessonsOff || !s.Lessons {
		t.Fatalf("off: %+v", s)
	}
	for _, tc := range []struct{ doc, want string }{
		{"[schedule.lessons]\nrun = \"true\"\n", "schedule.lessons: the built-in lessons job takes only every"},
		{"[schedule.lessons]\nat = \"09:00\"\n", "schedule.lessons: the built-in lessons job takes only every"},
		{"[schedule.lessons]\nevery = \"-1h\"\n", "must be positive"},
		{"[lessons]\nbacklog = \"x\"\n", "unknown keys: lessons.backlog"},
	} {
		_, err := Parse([]byte(tc.doc), personas(t))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: want an error with %q, got %v", tc.doc, tc.want, err)
		}
	}
}
