package watch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/config"
	"agent-watch/internal/schedule"
)

// D192: the tick only starts due jobs and collects finished ones: a job that runs for a while
// doesn't hold the tick, isn't started twice, and is reported when it ends. The summary is
// recorded as the built-in job "summary" (D198, the digest's successor; TestSummary).
func TestScheduleInTick(t *testing.T) {
	fx := setup(t, "[team]\norchestrator = 1\n")
	gate := filepath.Join(t.TempDir(), "go")
	state := filepath.Join(fx.m.Home, "state")
	fx.w.Schedule = &schedule.Runner{Root: fx.m.Root, StateDir: state, Now: fx.clk.Now,
		Jobs: []config.ScheduleJob{{Name: "slow", Run: "while [ ! -f " + gate + " ]; do sleep 0.02; done",
			Every: config.Duration{D: time.Hour}, Timeout: config.Duration{D: time.Minute}, OnFail: "summary"}}}
	fx.w.Summary = true
	defer fx.w.Schedule.Wait()
	defer os.WriteFile(gate, nil, 0o644)
	began := time.Now()
	if r := fx.tick(); len(r.JobsStarted) != 1 || r.JobsStarted[0] != "slow" || r.ScheduleErr != "" {
		t.Fatalf("first tick: %+v %q", r.JobsStarted, r.ScheduleErr)
	}
	fx.clk.Add(2 * time.Hour)
	if r := fx.tick(); len(r.JobsStarted)+len(r.JobsFinished) != 0 {
		t.Fatalf("while it runs: %v %v", r.JobsStarted, r.JobsFinished)
	}
	if time.Since(began) > 2*time.Second {
		t.Fatalf("the ticks waited for the job: %s", time.Since(began))
	}
	os.WriteFile(gate, nil, 0o644)
	fx.w.Schedule.Wait()
	if r := fx.tick(); len(r.JobsFinished) != 1 || r.JobsFinished[0] != "slow ok" {
		t.Fatalf("finished: %v", r.JobsFinished)
	}
	fx.clk.Add(24 * time.Hour) // 08:00 has passed: the summary goes, and is recorded
	r := fx.tick()
	st, err := schedule.Load(state)
	if err != nil || st.Jobs["summary"] == nil || st.Jobs["summary"].Result != schedule.OK || len(human(fx, "summary")) != 1 {
		t.Fatalf("summary: %v %+v %q", err, st.Jobs["summary"], r.ScheduleErr)
	}
}

// D200: the summary carries the cleanup job's totals since the last summary, one line, and
// nothing when cleanup has nothing to say.
func TestSummaryCleanupLine(t *testing.T) {
	fx := setup(t, "[team]\norchestrator = 1\n")
	fx.w.Summary = true
	line := "Cleanup: 2 worktrees (180 MB), 14 branches, 1 log rotated"
	var since []time.Time
	fx.w.CleanupLine = func(s time.Time) string { since = append(since, s); return line }
	fx.tick()
	first := fx.clk.Now()
	fx.clk.Add(24 * time.Hour)
	fx.tick()
	ms := human(fx, "summary")
	if len(ms) != 1 || !strings.Contains(ms[0].Body, "\n"+line+"\n") || len(since) != 1 || !since[0].Equal(first) {
		t.Fatalf("summary: %d %v\n%v", len(ms), since, ms)
	}
	line = ""
	fx.clk.Add(24 * time.Hour)
	fx.tick()
	if ms := human(fx, "summary"); len(ms) != 2 || strings.Contains(ms[1].Body, "Cleanup") {
		t.Fatalf("no line: %v", ms)
	}
}

// D219: the self-review's line, asked for the time since the last summary; none when it has nothing.
func TestSummaryReviewLine(t *testing.T) {
	fx := setup(t, "[team]\norchestrator = 1\n")
	fx.w.Summary = true
	line := "Self-review 2026-12-21: nothing proposed"
	var since []time.Time
	fx.w.ReviewLine = func(s time.Time) string { since = append(since, s); return line }
	fx.tick()
	first := fx.clk.Now()
	fx.clk.Add(24 * time.Hour)
	fx.tick()
	if ms := human(fx, "summary"); len(ms) != 1 || !strings.Contains(ms[0].Body, "\n"+line+"\n") || len(since) != 1 || !since[0].Equal(first) {
		t.Fatalf("summary: %v\n%v", since, ms)
	}
	line = ""
	fx.clk.Add(24 * time.Hour)
	fx.tick()
	if ms := human(fx, "summary"); len(ms) != 2 || strings.Contains(ms[1].Body, "elf-review") {
		t.Fatalf("no line: %v", ms)
	}
}

// D201: the summary's last line is the health job's: "Health: ok", or the checks that aren't.
func TestSummaryHealthLine(t *testing.T) {
	fx := setup(t, "[team]\norchestrator = 1\n")
	fx.w.Summary = true
	fx.w.CleanupLine = func(time.Time) string { return "Cleanup: nothing to remove" }
	line := "Health: ok, except doctor: the aw tui (pid 1770824) runs an old binary"
	var at []time.Time
	fx.w.HealthLine = func(now time.Time) string { at = append(at, now); return line }
	fx.tick()
	fx.clk.Add(24 * time.Hour)
	fx.tick()
	ms := human(fx, "summary")
	if len(ms) != 1 || !strings.HasSuffix(ms[0].Body, "\n"+line+"\n") || len(at) != 1 || !at[0].Equal(fx.clk.Now()) {
		t.Fatalf("summary: %v\n%v", at, ms)
	}
	line = ""
	fx.clk.Add(24 * time.Hour)
	fx.tick()
	if ms := human(fx, "summary"); len(ms) != 2 || strings.Contains(ms[1].Body, "Health") {
		t.Fatalf("no line: %v", ms)
	}
}
