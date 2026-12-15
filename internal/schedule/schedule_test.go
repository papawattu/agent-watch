package schedule

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"agent-watch/internal/config"
)

func job(name, run string, every time.Duration, at string) config.ScheduleJob {
	return config.ScheduleJob{Name: name, Run: run, Every: config.Duration{D: every}, At: at,
		Timeout: config.Duration{D: time.Minute}, OnFail: "summary"}
}

func local(d, hm string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", d+" "+hm, time.Local)
	if err != nil {
		panic(err)
	}
	return t
}

// D192: a job is due when every has passed since its last start, or its at time has come since
// its last start; however many periods were missed, that's one run.
func TestDue(t *testing.T) {
	hourly := job("h", "true", time.Hour, "")
	daily := job("d", "true", 0, "08:00")
	at := func(d, hm string) *Record { return &Record{Start: local(d, hm), Result: OK} }
	for _, tc := range []struct {
		name string
		j    config.ScheduleJob
		rec  *Record
		now  time.Time
		due  bool
		next time.Time
	}{
		{"every, never ran", hourly, nil, local("2026-12-14", "10:00"), true, local("2026-12-14", "10:00")},
		{"every, too soon", hourly, at("2026-12-14", "10:00"), local("2026-12-14", "10:59"), false, local("2026-12-14", "11:00")},
		{"every, on time", hourly, at("2026-12-14", "10:00"), local("2026-12-14", "11:00"), true, local("2026-12-14", "11:00")},
		{"every, 5 periods missed", hourly, at("2026-12-14", "10:00"), local("2026-12-14", "15:30"), true, local("2026-12-14", "15:30")},
		{"at, never ran", daily, nil, local("2026-12-14", "07:00"), true, local("2026-12-14", "07:00")},
		{"at, ran today", daily, at("2026-12-14", "08:00"), local("2026-12-14", "20:00"), false, local("2026-12-15", "08:00")},
		{"at, ran before today's", daily, at("2026-12-13", "08:00"), local("2026-12-14", "07:59"), false, local("2026-12-14", "08:00")},
		{"at, time came", daily, at("2026-12-13", "08:00"), local("2026-12-14", "08:00"), true, local("2026-12-14", "08:00")},
		{"at, ran just before it", daily, at("2026-12-14", "07:59"), local("2026-12-14", "08:01"), true, local("2026-12-14", "08:01")},
		{"at, yesterday's missed", daily, at("2026-12-12", "08:00"), local("2026-12-14", "07:00"), true, local("2026-12-14", "07:00")},
	} {
		if got := Due(tc.j, tc.rec, tc.now); got != tc.due {
			t.Errorf("%s: due = %v", tc.name, got)
		}
		if got := Next(tc.j, tc.rec, tc.now); !got.Equal(tc.next) {
			t.Errorf("%s: next = %v, want %v", tc.name, got, tc.next)
		}
	}
}

type fixture struct {
	t     *testing.T
	root  string
	state string
	now   time.Time
	mails []string
	tasks []string
}

func newFixture(t *testing.T) *fixture {
	root := t.TempDir()
	return &fixture{t: t, root: root, state: filepath.Join(root, ".aw", "state"), now: local("2026-12-14", "10:00")}
}

func (fx *fixture) runner(jobs ...config.ScheduleJob) *Runner {
	return &Runner{Root: fx.root, StateDir: fx.state, Jobs: jobs, Now: func() time.Time { return fx.now },
		Mail: func(subject, body string) error { fx.mails = append(fx.mails, subject+"\n"+body); return nil },
		File: func(title, body string) (string, error) {
			fx.tasks = append(fx.tasks, title+"\n"+body)
			return "T-1", nil
		}}
}

func (fx *fixture) tick(r *Runner) (started, finished string) {
	fx.t.Helper()
	s, f, err := r.Tick()
	if err != nil {
		fx.t.Fatal(err)
	}
	return strings.Join(s, ","), strings.Join(f, ",")
}

// tickDone starts what's due, waits for it, and collects it.
func (fx *fixture) tickDone(r *Runner) (started, finished string) {
	fx.t.Helper()
	started, _ = fx.tick(r)
	r.Wait()
	_, finished = fx.tick(r)
	return started, finished
}

func (fx *fixture) record(name string) *Record {
	fx.t.Helper()
	st, err := Load(fx.state)
	if err != nil {
		fx.t.Fatal(err)
	}
	return st.Jobs[name]
}

func (fx *fixture) lines() []Line {
	fx.t.Helper()
	f, err := os.Open(LogPath(fx.state))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		fx.t.Fatal(err)
	}
	defer f.Close()
	var out []Line
	for s := bufio.NewScanner(f); s.Scan(); {
		var l Line
		if err := json.Unmarshal(s.Bytes(), &l); err != nil {
			fx.t.Fatal(err)
		}
		out = append(out, l)
	}
	return out
}

// D192 (AC 1): an hourly job runs once an hour, in the background, across restarts; a watcher
// down for 5 hours runs it once when it starts again. Each run is one schedule.jsonl line.
func TestEveryAcrossRestarts(t *testing.T) {
	fx := newFixture(t)
	j := job("hello", "echo hello from $AW_JOB", time.Hour, "")
	r := fx.runner(j)
	if s, f := fx.tickDone(r); s != "hello" || f != "hello ok" {
		t.Fatalf("first: started %q finished %q", s, f)
	}
	rec := fx.record("hello")
	if rec.Result != OK || rec.Exit != 0 || !strings.Contains(rec.Tail, "hello from hello") || !rec.Start.Equal(fx.now) || rec.PID != 0 {
		t.Fatalf("record: %+v", rec)
	}
	fx.now = fx.now.Add(59 * time.Minute)
	if s, _ := fx.tick(r); s != "" {
		t.Fatalf("ran again too soon: %q", s)
	}
	fx.now = fx.now.Add(time.Minute)
	if s, f := fx.tickDone(r); s != "hello" || f != "hello ok" {
		t.Fatalf("an hour on: %q %q", s, f)
	}
	// The watcher is down for 5 hours, then a new one starts on the same state.
	fx.now = fx.now.Add(5 * time.Hour)
	r = fx.runner(j)
	if s, f := fx.tickDone(r); s != "hello" || f != "hello ok" {
		t.Fatalf("after 5h down: %q %q", s, f)
	}
	for i := 0; i < 3; i++ {
		fx.now = fx.now.Add(time.Minute)
		if s, _ := fx.tick(r); s != "" {
			t.Fatalf("a missed run ran more than once: %q", s)
		}
	}
	ls := fx.lines()
	if len(ls) != 3 || ls[2].Job != "hello" || ls[2].Result != OK || ls[2].Bytes != int64(len("hello from hello\n")) {
		t.Fatalf("jsonl: %+v", ls)
	}
}

// D192: a job runs once at a time: while it runs it isn't started again, even when it's due
// again. A watcher that starts to find it "running" from a process that died marks it
// interrupted and runs it by its normal rule; one held by a live process (aw schedule run) is
// left alone.
func TestRunningAndInterrupted(t *testing.T) {
	fx := newFixture(t)
	gate := filepath.Join(fx.root, "go")
	j := job("slow", "while [ ! -f "+gate+" ]; do sleep 0.02; done; echo done", time.Hour, "")
	r := fx.runner(j)
	if s, _ := fx.tick(r); s != "slow" {
		t.Fatalf("not started: %q", s)
	}
	if rec := fx.record("slow"); rec.Result != Running || rec.PID != os.Getpid() {
		t.Fatalf("running record: %+v", rec)
	}
	fx.now = fx.now.Add(2 * time.Hour)
	if s, f := fx.tick(r); s != "" || f != "" {
		t.Fatalf("started twice: %q %q", s, f)
	}
	// The watcher restarts while it runs (in a real restart the old process is gone).
	fx.now = fx.now.Add(time.Minute)
	r2 := fx.runner(j)
	if s, f := fx.tick(r2); f != "slow interrupted" || s != "slow" {
		t.Fatalf("after a restart: started %q finished %q", s, f)
	}
	os.Remove(StatePath(fx.state)) // its record lost: the runner still knows it runs
	if s, f := fx.tick(r2); s != "" || f != "" {
		t.Fatalf("started twice without its record: %q %q", s, f)
	}
	os.WriteFile(gate, nil, 0o644)
	r.Wait()
	r2.Wait()
	if _, f := fx.tick(r2); f != "slow ok" {
		t.Fatalf("the new run: %q", f)
	}
	ls := fx.lines()
	if len(ls) != 2 || ls[0].Result != Interrupted || ls[1].Result != OK {
		t.Fatalf("jsonl: %+v", ls)
	}

	// Another live process holds it: not interrupted, not started.
	sleeper := exec.Command("sleep", "30")
	if err := sleeper.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { sleeper.Process.Kill(); sleeper.Wait() }()
	st, _ := Load(fx.state)
	st.Jobs["slow"] = &Record{Start: fx.now.Add(-3 * time.Hour), Result: Running, PID: sleeper.Process.Pid}
	save(fx.state, st)
	if s, f := fx.tick(fx.runner(j)); s != "" || f != "" {
		t.Fatalf("held by another process: %q %q", s, f)
	}
	if _, err := fx.runner(j).RunNow("slow", &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("aw schedule run while it runs: %v", err)
	}
	// That process dies mid-run: the next tick marks it interrupted, and runs it (it's due).
	sleeper.Process.Kill()
	sleeper.Wait()
	r3 := fx.runner(j)
	if s, f := fx.tick(r3); f != "slow interrupted" || s != "slow" {
		t.Fatalf("after aw schedule run died: started %q finished %q", s, f)
	}
	r3.Wait()
}

// D194: a running job's record names its process group, and a run whose watcher died is stopped
// with its group when the next watcher marks it interrupted, rather than left running unseen.
func TestInterruptedStopsGroup(t *testing.T) {
	fx := newFixture(t)
	gate := filepath.Join(fx.root, "go")
	j := job("slow", "while [ ! -f "+gate+" ]; do sleep 0.02; done", time.Hour, "")
	r := fx.runner(j)
	fx.tick(r)
	var rec *Record
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if rec = fx.record("slow"); rec.Group > 0 || time.Now().After(deadline) {
			break
		}
	}
	if rec.Group <= 0 || !Alive(rec.Group) {
		t.Fatalf("no live group recorded: %+v", rec)
	}
	os.WriteFile(gate, nil, 0o644)
	r.Wait()

	// A watcher died mid-run: its PID is gone, its job's group lives on.
	dead := exec.Command("true")
	dead.Run()
	orphan := exec.Command("sleep", "30")
	orphan.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := orphan.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- orphan.Wait() }()
	defer orphan.Process.Kill()
	st, _ := Load(fx.state)
	st.Jobs["slow"] = &Record{Start: fx.now, Result: Running, PID: dead.Process.Pid, Group: orphan.Process.Pid}
	save(fx.state, st)
	fx.now = fx.now.Add(time.Minute) // not due again yet
	if s, f := fx.tick(fx.runner(j)); f != "slow interrupted" || s != "" {
		t.Fatalf("started %q finished %q", s, f)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the orphaned job's group survived")
	}
	if rec := fx.record("slow"); rec.Group != 0 || !strings.Contains(rec.Tail, "leftover processes were stopped") {
		t.Fatalf("record: %+v", rec)
	}
}

// D192: a job past its timeout is killed with its whole process group.
func TestTimeoutKillsGroup(t *testing.T) {
	fx := newFixture(t)
	pidfile := filepath.Join(fx.root, "pid")
	j := job("hang", "sleep 30 & echo $! > "+pidfile+"; wait", time.Hour, "")
	j.Timeout.D = 300 * time.Millisecond
	j.OnFail = "mail"
	r := fx.runner(j)
	began := time.Now()
	if _, f := fx.tickDone(r); f != "hang timeout" {
		t.Fatalf("finished %q", f)
	}
	if time.Since(began) > 4*time.Second {
		t.Fatalf("took %s", time.Since(began))
	}
	b, _ := os.ReadFile(pidfile)
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	for deadline := time.Now().Add(3 * time.Second); Alive(pid); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the background sleep %d survived the timeout", pid)
		}
	}
	if rec := fx.record("hang"); rec.Result != Timeout || !strings.Contains(rec.Tail, "killed after the timeout") {
		t.Fatalf("record: %+v", rec)
	}
	if len(fx.mails) != 1 || !strings.Contains(fx.mails[0], "schedule: hang timeout") {
		t.Fatalf("mails: %q", fx.mails)
	}
}

// D192: on_fail. summary only records; mail sends the human one mail per failed run, the output's
// tail first and the job, result and exit code on the last line; task files one. A run that
// passes sends nothing.
func TestOnFail(t *testing.T) {
	fx := newFixture(t)
	fail := "echo the detail; exit 3"
	m := job("m", fail, time.Hour, "")
	m.OnFail = "mail"
	s := job("s", fail, time.Hour, "")
	k := job("k", fail, time.Hour, "")
	k.OnFail = "task"
	okm := job("okm", "true", time.Hour, "")
	okm.OnFail = "mail"
	r := fx.runner(m, s, k, okm)
	fx.tickDone(r)
	if len(fx.mails) != 1 || len(fx.tasks) != 1 {
		t.Fatalf("mails %q tasks %q", fx.mails, fx.tasks)
	}
	lines := strings.Split(strings.TrimRight(fx.mails[0], "\n"), "\n")
	if lines[0] != "schedule: m failed" || lines[1] != "the detail" || !strings.Contains(lines[len(lines)-1], "Scheduled job m: failed (exit 3)") {
		t.Fatalf("mail:\n%s", fx.mails[0])
	}
	if !strings.HasPrefix(fx.tasks[0], "Scheduled job k failed\nthe detail") {
		t.Fatalf("task:\n%s", fx.tasks[0])
	}
	if rec := fx.record("s"); rec.Result != Failed || rec.Exit != 3 {
		t.Fatalf("summary job's record: %+v", rec)
	}
	fx.now = fx.now.Add(time.Hour)
	fx.tickDone(r)
	if len(fx.mails) != 2 {
		t.Fatalf("one mail per failed run: %d", len(fx.mails))
	}
}

// D192: the output kept is bounded and is its end, where the failure is; the log counts it all.
func TestTailBounded(t *testing.T) {
	fx := newFixture(t)
	r := fx.runner(job("big", "head -c 10000 /dev/zero | tr '\\0' x; echo; echo LAST LINE", time.Hour, ""))
	fx.tickDone(r)
	rec := fx.record("big")
	if len(rec.Tail) > TailMax+len("…") || !strings.HasSuffix(rec.Tail, "LAST LINE\n") || !strings.HasPrefix(rec.Tail, "…") {
		t.Fatalf("tail (%d bytes): %.40q … %q", len(rec.Tail), rec.Tail, rec.Tail[max(0, len(rec.Tail)-20):])
	}
	if ls := fx.lines(); len(ls) != 1 || ls[0].Bytes != 10000+1+10 {
		t.Fatalf("jsonl: %+v", ls)
	}
}

// D192: aw schedule run runs a job in the foreground: its output to the caller, its run recorded
// like the watcher's, and the watcher doesn't run it again until it's due.
func TestRunNow(t *testing.T) {
	fx := newFixture(t)
	j := job("hello", "echo hi; exit 2", time.Hour, "")
	j.OnFail = "mail"
	r := fx.runner(j)
	var out bytes.Buffer
	rec, err := r.RunNow("hello", &out)
	if err != nil || out.String() != "hi\n" || rec.Result != Failed || rec.Exit != 2 {
		t.Fatalf("run: %v %q %+v", err, out.String(), rec)
	}
	if got := fx.record("hello"); got.Result != Failed || got.PID != 0 || !got.Start.Equal(fx.now) {
		t.Fatalf("record: %+v", got)
	}
	if ls := fx.lines(); len(ls) != 1 || ls[0].Exit != 2 || ls[0].Bytes != 3 {
		t.Fatalf("jsonl: %+v", ls)
	}
	if len(fx.mails) != 0 {
		t.Fatalf("on_fail for a run the human watched: %q", fx.mails)
	}
	if s, _ := fx.tick(r); s != "" {
		t.Fatalf("the watcher ran it again at once: %q", s)
	}
	if _, err := r.RunNow("nope", &out); err == nil {
		t.Fatal("an unknown job ran")
	}
	if err := r.Record("digest", fx.now, fx.now, nil); err != nil || fx.record("digest").Result != OK || len(fx.lines()) != 2 {
		t.Fatalf("a built-in's record: %v %+v", err, fx.record("digest"))
	}
}

// D200: a built-in job (cleanup) is a Go function the runner calls in the background like a
// command job: due by its at, recorded with its output's tail, run once at a time, runnable now;
// an error or a panic is a failed run with on_fail, not a crashed watcher.
func TestBuiltinJob(t *testing.T) {
	fx := newFixture(t)
	gate := make(chan struct{})
	calls := 0
	var fail error
	j := job("cleanup", "", 0, "03:00")
	j.OnFail = "mail"
	r := fx.runner(j)
	r.Builtins = map[string]func(io.Writer) error{"cleanup": func(w io.Writer) error {
		calls++
		<-gate
		fmt.Fprintln(w, "cleanup: 2 worktrees (180 MB)")
		return fail
	}}
	if s, _ := fx.tick(r); s != "cleanup" {
		t.Fatalf("not started: %q", s)
	}
	if s, f := fx.tick(r); s != "" || f != "" {
		t.Fatalf("while it runs: %q %q", s, f)
	}
	close(gate)
	r.Wait()
	if _, f := fx.tick(r); f != "cleanup ok" {
		t.Fatalf("finished: %q", f)
	}
	if rec := fx.record("cleanup"); rec.Result != OK || !strings.Contains(rec.Tail, "2 worktrees") || calls != 1 {
		t.Fatalf("record: %+v, %d calls", rec, calls)
	}
	fx.now = fx.now.Add(24 * time.Hour)
	fail = errors.New("boom")
	if _, f := fx.tickDone(r); f != "cleanup failed" || len(fx.mails) != 1 || !strings.Contains(fx.mails[0], "boom") ||
		!strings.Contains(fx.mails[0], "Scheduled job cleanup: failed") {
		t.Fatalf("failed: %q %q", f, fx.mails)
	}
	r.Builtins["cleanup"] = func(io.Writer) error { panic("bad") }
	fx.now = fx.now.Add(24 * time.Hour)
	if _, f := fx.tickDone(r); f != "cleanup failed" || !strings.Contains(fx.record("cleanup").Tail, "panic: bad") {
		t.Fatalf("panic: %q %+v", f, fx.record("cleanup"))
	}
	var out bytes.Buffer
	r.Builtins["cleanup"] = func(w io.Writer) error { fmt.Fprintln(w, "now"); return nil }
	if rec, err := r.RunNow("cleanup", &out); err != nil || rec.Result != OK || out.String() != "now\n" {
		t.Fatalf("run now: %v %+v %q", err, rec, out.String())
	}
}
