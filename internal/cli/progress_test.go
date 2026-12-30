package cli

import (
	"errors"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/coxswain"
	"agent-watch/internal/task"
)

// D268
func TestProgress(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 30, 20, 0, 0, 0, time.UTC)
	mk := func(id, state string) *task.Task {
		return &task.Task{ID: id, State: state, Owner: "b", Reviewer: "r", Created: now.Add(-time.Hour)}
	}
	loops := []coxswain.Loop{{Name: "b-t-2-3", Phase: "Implementing", Requests: 38, Created: now.Add(-5 * time.Minute),
		Labels: map[string]string{coxswain.AgentLabel: "b", coxswain.TaskLabel: "T-2", coxswain.ProjectLabel: "p"}}}
	var b strings.Builder
	if err := writeProgress(&b, []*task.Task{mk("T-1", task.Accepted), mk("T-2", task.InProgress), mk("T-3", task.Blocked), mk("T-4", task.New)}, loops, "p", now); err != nil {
		t.Fatal(err)
	}
	want := "T-2  ✓ plan  ▶ build  · checks  · deliver  · review  · merge  round 3, 38 calls  5m\n" +
		"T-3  blocked                                                  -                  1h\n\n" +
		"██████░░░░░░░░░░░░░░░░░░ 1/4 merged   2 under way   1 not started\n"
	if b.String() != want {
		t.Fatalf("got:\n%s\nwant:\n%s", b.String(), want)
	}
	e := coxEnv(t)
	if out := e.run("", "progress"); out != "no tasks\n" {
		t.Fatal(out)
	}
	e.run("", "task", "new", "-s", "x", "-m", "y")
	if out := e.run("", "progress"); !strings.Contains(out, "0/1 merged   0 under way   1 not started") {
		t.Fatal(out)
	}
	e.clusterErr = errors.New("no answer in 10s")
	if out := e.run("", "progress"); !strings.Contains(out, "0/1 merged") || !strings.Contains(out, "coxswain unreachable, so no stages") {
		t.Fatal(out)
	}
}
