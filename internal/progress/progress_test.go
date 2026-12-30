package progress

import (
	"testing"
	"time"

	"agent-watch/internal/coxswain"
	"agent-watch/internal/task"
)

var t0 = time.Date(2026, 12, 30, 20, 0, 0, 0, time.UTC)

func loop(name, agent, phase string, min, calls int) coxswain.Loop {
	return coxswain.Loop{Name: name, Phase: phase, Created: t0.Add(time.Duration(min) * time.Minute), Requests: calls,
		Labels: map[string]string{coxswain.AgentLabel: agent, coxswain.TaskLabel: "T-1", coxswain.ProjectLabel: "p"}}
}

// D268: a task's stage comes from its state and its newest Loop.
func TestOf(t *testing.T) {
	b := func(phase string) coxswain.Loop { return loop("b-t-1-2", "b", phase, 10, 38) }
	old, oldReview := loop("b-t-1-1", "b", "Succeeded", 0, 90), loop("r-t-1-1", "r", "Failed", 5, 9)
	paused := b("Paused")
	paused.PausedFrom = "Verifying"
	other := b("Implementing")
	other.Labels = map[string]string{coxswain.AgentLabel: "b", coxswain.TaskLabel: "T-1", coxswain.ProjectLabel: "q"}
	for name, c := range map[string]struct {
		state string
		loops []coxswain.Loop
		want  string
	}{
		"planning":            {task.InProgress, []coxswain.Loop{b("Planning"), old}, "▶····· plan|round 2, 38 calls"},
		"no phase yet":        {task.InProgress, []coxswain.Loop{b("Pending")}, "▶····· plan|round 2, 38 calls"},
		"a plan to approve":   {task.InProgress, []coxswain.Loop{b("AwaitingApproval")}, "▶····· plan to approve|round 2, 38 calls"},
		"building":            {task.InProgress, []coxswain.Loop{old, b("Implementing")}, "✓▶···· build|round 2, 38 calls"},
		"checks":              {task.InProgress, []coxswain.Loop{b("Verifying")}, "✓✓▶··· checks|round 2, 38 calls"},
		"paused":              {task.InProgress, []coxswain.Loop{paused}, "✓✓▶··· checks paused|round 2, 38 calls"},
		"delivering":          {task.InProgress, []coxswain.Loop{b("Succeeded")}, "✓✓✓▶·· deliver|round 2"},
		"failed":              {task.InProgress, []coxswain.Loop{b("Failed")}, "······ failed|round 2"},
		"an unknown phase":    {task.InProgress, []coxswain.Loop{b("Dreaming")}, ""},
		"another project's":   {task.InProgress, []coxswain.Loop{other}, ""},
		"a local agent's":     {task.InProgress, nil, ""},
		"review":              {task.InReview, []coxswain.Loop{b("Succeeded"), loop("r-t-1-2", "r", "Planning", 12, 7)}, "✓✓✓✓▶· review|round 2, 7 calls"},
		"review not begun":    {task.InReview, []coxswain.Loop{b("Succeeded"), oldReview}, "✓✓✓✓▶· review|round 2"},
		"review failed":       {task.InReview, []coxswain.Loop{b("Succeeded"), loop("r-t-1-2", "r", "Failed", 12, 7)}, "✓✓✓✓✗· review failed|round 2"},
		"to merge":            {task.Approved, []coxswain.Loop{b("Succeeded")}, "✓✓✓✓✓▶ merge|round 2"},
		"waits for its round": {task.ChangesRequested, []coxswain.Loop{b("Succeeded")}, ""},
	} {
		p, ok := Of(&task.Task{ID: "T-1", State: c.state, Owner: "b", Reviewer: "r"}, c.loops, "p")
		got := ""
		if ok {
			got = p.Short() + "|" + p.Detail()
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	p, _ := Of(&task.Task{ID: "T-1", State: task.InProgress, Owner: "b"}, []coxswain.Loop{b("Implementing")}, "p")
	if got := p.Long(); got != "✓ plan  ▶ build  · checks  · deliver  · review  · merge" || !p.Since.Equal(t0.Add(10*time.Minute)) {
		t.Errorf("%s since %s", got, p.Since)
	}
}

func TestBar(t *testing.T) {
	var ts []*task.Task
	for _, s := range []string{task.Accepted, task.InQA, task.New, task.Blocked, task.Rejected, task.InProgress} {
		ts = append(ts, &task.Task{State: s})
	}
	m, n := Count(ts)
	if got := Bar(m, n, 10); got != "████░░░░░░ 2/5 merged" {
		t.Error(got)
	}
	if got := Bar(99, 100, 10); got != "█████████░ 99/100 merged" {
		t.Error(got)
	}
	if got := Bar(0, 0, 10); got != "" {
		t.Error(got)
	}
}
