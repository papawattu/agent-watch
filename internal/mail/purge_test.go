package mail

import (
	"testing"
	"time"
)

// D169: which unread messages aw mail purge marks read, and why.
func TestStaleWhy(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	finished := func(id string) bool { return id == "T-1" }
	both := PurgeRule{OlderThan: 72 * time.Hour, Finished: finished}
	msg := func(from, task string, age time.Duration) *Message {
		return &Message{ID: "x", From: from, Task: task, Date: now.Add(-age)}
	}
	cases := []struct {
		name string
		rule PurgeRule
		m    *Message
		box  string
		want Stale
	}{
		{"fresh, open task", both, msg("devops", "T-2", 2*time.Hour), "qa", Keep},
		{"no task, young", both, msg("devops", "", 2*time.Hour), "qa", Keep},
		{"finished task", both, msg("devops", "T-1", 2*time.Hour), "qa", FinishedTask},
		{"old", both, msg("devops", "T-2", 73*time.Hour), "qa", OlderThan},
		{"exactly the age is not older", both, msg("devops", "", 72*time.Hour), "qa", Keep},
		{"old and finished counts as finished", both, msg("devops", "T-1", 100*time.Hour), "qa", FinishedTask},
		{"the 1h floor beats a finished task", both, msg("devops", "T-1", 59*time.Minute), "qa", Keep},
		{"the 1h floor beats a tiny age", PurgeRule{OlderThan: time.Minute}, msg("devops", "", 30*time.Minute), "qa", Keep},
		{"just past the floor", PurgeRule{OlderThan: time.Minute}, msg("devops", "", time.Hour), "qa", OlderThan},
		{"human to agent: finished task alone keeps it", both, msg(Human, "T-1", 2*time.Hour), "qa", Keep},
		{"human to agent: purged by age", both, msg(Human, "T-1", 100*time.Hour), "qa", OlderThan},
		{"human to human: finished task applies", both, msg(Human, "T-1", 2*time.Hour), Human, FinishedTask},
		{"keep-finished", PurgeRule{OlderThan: 72 * time.Hour}, msg("devops", "T-1", 2*time.Hour), "qa", Keep},
		{"older-than 0", PurgeRule{Finished: finished}, msg("devops", "", 1000*time.Hour), "qa", Keep},
		{"older-than 0 still finishes", PurgeRule{Finished: finished}, msg("devops", "T-1", 1000*time.Hour), "qa", FinishedTask},
	}
	for _, c := range cases {
		if got := c.rule.Why(c.m, c.box, now); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}
