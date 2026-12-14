package watch

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"agent-watch/internal/config"
	"agent-watch/internal/schedule"
)

// D192: the tick only starts due jobs and collects finished ones: a job that runs for a while
// doesn't hold the tick, isn't started twice, and is reported when it ends. The digest is
// recorded as the built-in job "digest", and what it sends is unchanged (TestDigest).
func TestScheduleInTick(t *testing.T) {
	fx := setup(t, "[team]\norchestrator = 1\n")
	gate := filepath.Join(t.TempDir(), "go")
	state := filepath.Join(fx.m.Home, "state")
	fx.w.Schedule = &schedule.Runner{Root: fx.m.Root, StateDir: state, Now: fx.clk.Now,
		Jobs: []config.ScheduleJob{{Name: "slow", Run: "while [ ! -f " + gate + " ]; do sleep 0.02; done",
			Every: config.Duration{D: time.Hour}, Timeout: config.Duration{D: time.Minute}, OnFail: "summary"}}}
	fx.w.Digest = true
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
	fx.clk.Add(24 * time.Hour) // the day turns: the digest goes, and is recorded
	r := fx.tick()
	st, err := schedule.Load(state)
	if err != nil || st.Jobs["digest"] == nil || st.Jobs["digest"].Result != schedule.OK || len(human(fx, "digest")) != 1 {
		t.Fatalf("digest: %v %+v %q", err, st.Jobs["digest"], r.ScheduleErr)
	}
}
