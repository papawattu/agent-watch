package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (e *env) appendConfig(s string) {
	e.t.Helper()
	cfg := filepath.Join(e.root, ".aw", "aw.toml")
	raw, err := os.ReadFile(cfg)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(cfg, append(raw, []byte("\n"+s)...), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

// D192: aw schedule lists the jobs; aw schedule run runs one in the foreground (the human
// only), records it, and fails when the job fails; the watcher runs due jobs and, with --once,
// waits for them; the digest is listed and runnable once it's on.
func TestScheduleCommands(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	if out := e.run("", "schedule"); !strings.Contains(out, "no scheduled jobs") {
		t.Fatalf("none:\n%s", out)
	}
	e.appendConfig("[schedule.hello]\nevery = \"1h\"\nrun = \"echo hi from $AW_JOB\"\n\n[schedule.broken]\nat = \"03:00\"\nrun = \"echo nope; exit 4\"\n")
	out := e.run("", "schedule")
	for _, want := range []string{"JOB", "hello", "command", "every 1h0m0s", "never ran", "broken", "at 03:00", "now"} {
		if !strings.Contains(out, want) {
			t.Fatalf("list lacks %q:\n%s", want, out)
		}
	}
	if out := e.run("", "schedule", "run", "hello"); !strings.Contains(out, "hi from hello\n") || !strings.Contains(out, "hello: ok") {
		t.Fatalf("run:\n%s", out)
	}
	e.fails("", "broken: failed (exit 4)", "schedule", "run", "broken")
	e.fails("builder-1", "for the human", "schedule", "run", "hello")
	e.fails("", "no scheduled job \"nope\" (jobs: broken, hello)", "schedule", "run", "nope")
	e.fails("", "the summary is off", "schedule", "run", "summary")
	var rows []ScheduleRow
	if err := json.Unmarshal([]byte(e.run("", "schedule", "--json")), &rows); err != nil || len(rows) != 2 ||
		rows[0].Job != "broken" || rows[0].Result != "failed" || rows[1].Result != "ok" || rows[1].Next.IsZero() {
		t.Fatalf("json: %v %+v", err, rows)
	}
	// The watcher: both were just run by hand, so neither is due. With no record, both are.
	if out := e.run("", "watch", "--once"); strings.Contains(out, "schedule:") {
		t.Fatalf("a watcher pass ran a job that isn't due:\n%s", out)
	}
	os.Remove(filepath.Join(e.root, ".aw", "state", "schedule.json"))
	out = e.run("", "watch", "--once")
	for _, want := range []string{"schedule: started broken", "schedule: started hello", "schedule: broken failed", "schedule: hello ok"} {
		if !strings.Contains(out, want) {
			t.Fatalf("watch --once lacks %q:\n%s", want, out)
		}
	}
	log, _ := os.ReadFile(filepath.Join(e.root, ".aw", "state", "schedule.jsonl"))
	if n := strings.Count(string(log), "\n"); n != 4 {
		t.Fatalf("schedule.jsonl has %d lines:\n%s", n, log)
	}

	// D198: the summary, the digest's successor, is the built-in job; a stored "digest" run is
	// its last run until it runs as "summary".
	e.appendConfig("[schedule.summary]\nat = \"07:30\"\n")
	if out := e.run("", "schedule"); !strings.Contains(out, "summary") || !strings.Contains(out, "built-in") || !strings.Contains(out, "daily at 07:30") ||
		!strings.Contains(out, "never ran") {
		t.Fatalf("summary not listed:\n%s", out)
	}
	if err := e.project().scheduler(time.Now).Record("digest", e.clk, e.clk, nil); err != nil {
		t.Fatal(err)
	}
	if out := e.run("", "schedule"); strings.Contains(out, "never ran") {
		t.Fatalf("the digest's stored run isn't read:\n%s", out)
	}
	if out := e.run("", "schedule", "run", "summary"); !strings.Contains(out, "summary: mailed") {
		t.Fatalf("summary run:\n%s", out)
	}
	if out := e.run("", "mail", "inbox"); !strings.Contains(out, "summary ") {
		t.Fatalf("no summary mail:\n%s", out)
	}
	if out := e.latest(""); !strings.Contains(out, "Needs you") || !strings.Contains(out, "Done since") {
		t.Fatalf("the summary mail:\n%s", out)
	}
	if out := e.run("", "schedule", "run", "digest"); !strings.Contains(out, "summary: mailed") {
		t.Fatalf("digest is still a name for it:\n%s", out)
	}
	if out := e.run("", "schedule", "--json"); !strings.Contains(out, `"job":"summary"`) || strings.Contains(out, `"job":"digest"`) {
		t.Fatalf("summary's run not recorded:\n%s", out)
	}
}
