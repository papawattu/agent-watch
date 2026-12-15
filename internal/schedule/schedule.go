// Package schedule runs the jobs in aw.toml's [schedule] on a timer (D192,
// docs/specs/scheduled-jobs.md). The watcher's tick calls Runner.Tick, which only starts due jobs
// in the background and collects finished ones; a run never blocks the tick (D183's lesson).
// .aw/state/schedule.json keeps each job's last run, so a restarted watcher neither runs a job
// twice at once nor once per missed period, and .aw/state/schedule.jsonl logs every run.
package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"agent-watch/internal/config"
	"agent-watch/internal/fsutil"
)

// Results of a run.
const (
	OK          = "ok"
	Failed      = "failed"
	Timeout     = "timeout"
	Running     = "running"
	Interrupted = "interrupted" // the process running it stopped first (a failure, without on_fail)
)

// TailMax bounds the output kept per run: its end, where the failure usually is.
const TailMax = 4096

// Record is one job's last run in schedule.json.
type Record struct {
	Start  time.Time `json:"start"`
	End    time.Time `json:"end,omitzero"`
	Result string    `json:"result"`
	Exit   int       `json:"exit"`
	Tail   string    `json:"tail,omitempty"`
	PID    int       `json:"pid,omitempty"` // the process running it, while it runs
	// Group is the job's own process group while it runs (D194): what a later watcher stops if
	// the process running it died first, so a job never outlives its watcher unseen.
	Group int `json:"group,omitempty"`
}

// State is schedule.json.
type State struct {
	Jobs map[string]*Record `json:"jobs"`
}

// Line is one finished run in schedule.jsonl.
type Line struct {
	Job    string    `json:"job"`
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
	Result string    `json:"result"`
	Exit   int       `json:"exit"`
	Bytes  int64     `json:"bytes"`
}

// StatePath and LogPath are the files under a project's .aw/state.
func StatePath(stateDir string) string { return filepath.Join(stateDir, "schedule.json") }
func LogPath(stateDir string) string   { return filepath.Join(stateDir, "schedule.jsonl") }

// Load reads schedule.json; a missing file is an empty state.
func Load(stateDir string) (*State, error) {
	st := &State{Jobs: map[string]*Record{}}
	b, err := os.ReadFile(StatePath(stateDir))
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, st); err != nil {
		return nil, fmt.Errorf("%s: %w", StatePath(stateDir), err)
	}
	if st.Jobs == nil {
		st.Jobs = map[string]*Record{}
	}
	return st, nil
}

func save(stateDir string, st *State) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteAtomic(StatePath(stateDir), b, 0o644)
}

func appendLines(stateDir string, lines []Line) error {
	if len(lines) == 0 {
		return nil
	}
	f, err := os.OpenFile(LogPath(stateDir), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	var b []byte
	for _, l := range lines {
		x, _ := json.Marshal(l)
		b = append(append(b, x...), '\n')
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// lock holds schedule.lock, so the watcher and aw schedule run don't lose each other's updates.
func lock(stateDir string) (func(), error) {
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(stateDir, "schedule.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

// lastAt is the latest local time HH:MM at or before now.
func LastAt(at string, now time.Time) time.Time {
	h, m, _ := config.ParseClock(at)
	n := now.In(time.Local)
	t := time.Date(n.Year(), n.Month(), n.Day(), h, m, 0, 0, time.Local)
	if t.After(n) {
		t = time.Date(n.Year(), n.Month(), n.Day()-1, h, m, 0, 0, time.Local)
	}
	return t
}

// Due reports whether j should start now: every has passed since its last start, or its at time
// has come since its last start. A job missed for many periods is due once, as its last start is
// what counts, not how many periods went by. One that never ran is due.
func Due(j config.ScheduleJob, rec *Record, now time.Time) bool {
	var last time.Time
	if rec != nil {
		last = rec.Start
	}
	if j.Every.D > 0 {
		return last.IsZero() || !now.Before(last.Add(j.Every.D))
	}
	return last.Before(LastAt(j.At, now))
}

// Next is when j is next due: now if it's due.
func Next(j config.ScheduleJob, rec *Record, now time.Time) time.Time {
	if Due(j, rec, now) {
		return now
	}
	if j.Every.D > 0 {
		return rec.Start.Add(j.Every.D)
	}
	t := LastAt(j.At, now)
	return time.Date(t.Year(), t.Month(), t.Day()+1, t.Hour(), t.Minute(), 0, 0, time.Local)
}

// Alive reports whether process pid exists.
func Alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// Runner runs one project's command jobs.
type Runner struct {
	Root     string // the project root: where jobs run
	StateDir string // .aw/state
	Jobs     []config.ScheduleJob
	Now      func() time.Time
	// Mail tells the human about a failed run of an on_fail = "mail" job; File files a task with
	// the output for on_fail = "task" and returns its ID.
	Mail func(subject, body string) error
	File func(title, body string) (string, error)
	// Builtins are built-in jobs run in this process (cleanup, D200), by the name of their entry in
	// Jobs (which has no run): due, recorded, run one at a time and run now like command jobs.
	// What they write is their output; an error or a panic is a failed run.
	Builtins map[string]func(out io.Writer) error

	mu      sync.Mutex
	running map[string]*run
	wg      sync.WaitGroup
}

type run struct {
	job   config.ScheduleJob
	start time.Time
	done  chan struct{}
	out   outcome
}

type outcome struct {
	result string
	exit   int
	tail   string
	bytes  int64
	took   time.Duration
}

// Job finds a configured job.
func (r *Runner) Job(name string) (config.ScheduleJob, bool) {
	for _, j := range r.Jobs {
		if j.Name == name {
			return j, true
		}
	}
	return config.ScheduleJob{}, false
}

// Wait waits for the runs started in the background.
func (r *Runner) Wait() { r.wg.Wait() }

// Tick collects finished runs, marks runs whose process died as interrupted, and starts due jobs
// in the background. It returns what it started ("name") and what finished ("name result").
func (r *Runner) Tick() (started, finished []string, err error) {
	r.mu.Lock()
	idle := len(r.Jobs) == 0 && len(r.running) == 0
	r.mu.Unlock()
	if idle {
		return nil, nil, nil
	}
	now := r.Now()
	unlock, err := lock(r.StateDir)
	if err != nil {
		return nil, nil, err
	}
	st, err := Load(r.StateDir)
	if err != nil {
		unlock()
		return nil, nil, err
	}
	changed := false
	var lines []Line
	var failed []*run
	r.mu.Lock()
	if r.running == nil {
		r.running = map[string]*run{}
	}
	for name, ru := range r.running {
		select {
		case <-ru.done:
		default:
			continue
		}
		delete(r.running, name)
		end := ru.start.Add(ru.out.took)
		st.Jobs[name] = &Record{Start: ru.start, End: end, Result: ru.out.result, Exit: ru.out.exit, Tail: ru.out.tail}
		lines = append(lines, Line{Job: name, Start: ru.start, End: end, Result: ru.out.result, Exit: ru.out.exit, Bytes: ru.out.bytes})
		finished = append(finished, name+" "+ru.out.result)
		if ru.out.result != OK {
			failed = append(failed, ru)
		}
		changed = true
	}
	for name, rec := range st.Jobs {
		if rec.Result != Running || r.running[name] != nil {
			continue
		}
		if rec.PID != os.Getpid() && Alive(rec.PID) {
			continue // aw schedule run has it
		}
		rec.Tail = "interrupted: the process running it stopped before it finished"
		if rec.Group > 0 && syscall.Kill(-rec.Group, syscall.SIGKILL) == nil { // D194
			rec.Tail += "; its leftover processes were stopped"
		}
		rec.Result, rec.End, rec.Exit, rec.PID, rec.Group = Interrupted, now, -1, 0, 0
		lines = append(lines, Line{Job: name, Start: rec.Start, End: now, Result: Interrupted, Exit: -1})
		finished = append(finished, name+" "+Interrupted)
		changed = true
	}
	for _, j := range r.Jobs {
		rec := st.Jobs[j.Name]
		if r.running[j.Name] != nil || rec != nil && rec.Result == Running || !Due(j, rec, now) {
			continue
		}
		ru := &run{job: j, start: now, done: make(chan struct{})}
		r.running[j.Name] = ru
		st.Jobs[j.Name] = &Record{Start: now, Result: Running, Exit: -1, PID: os.Getpid()}
		started = append(started, j.Name)
		changed = true
		r.wg.Add(1)
		go func() {
			defer r.wg.Done()
			ru.out = r.exec(ru.job, nil, r.grouped(ru.job.Name, ru.start))
			close(ru.done)
		}()
	}
	r.mu.Unlock()
	if changed {
		err = save(r.StateDir, st)
	}
	err = errors.Join(err, appendLines(r.StateDir, lines))
	unlock()
	for _, ru := range failed {
		err = errors.Join(err, r.onFail(ru))
	}
	return started, finished, err
}

// failure is a failed run's report: the output's tail first, and what matters on the last line.
func failure(j config.ScheduleJob, o outcome) string {
	ran := "It ran: " + j.Run
	if j.Run == "" {
		ran = "It's built into aw."
	}
	return fmt.Sprintf("%s\n\nScheduled job %s: %s (exit %d) after %s. %s\n",
		strings.TrimRight(o.tail, "\n"), j.Name, o.result, o.exit, o.took.Round(time.Second), ran)
}

func (r *Runner) onFail(ru *run) error {
	body := failure(ru.job, ru.out)
	switch ru.job.OnFail {
	case "mail":
		if r.Mail == nil {
			return nil
		}
		return r.Mail(fmt.Sprintf("schedule: %s %s", ru.job.Name, ru.out.result), body)
	case "task":
		if r.File == nil {
			return nil
		}
		_, err := r.File(fmt.Sprintf("Scheduled job %s %s", ru.job.Name, ru.out.result), body)
		return err
	}
	return nil
}

// RunNow runs one job in the foreground, its output going to out as well as its record (aw
// schedule run). It refuses a job that a live process is running. on_fail doesn't apply: whoever
// runs it sees the output.
func (r *Runner) RunNow(name string, out io.Writer) (*Record, error) {
	j, ok := r.Job(name)
	if !ok {
		return nil, fmt.Errorf("no scheduled job %q", name)
	}
	unlock, err := lock(r.StateDir)
	if err != nil {
		return nil, err
	}
	st, err := Load(r.StateDir)
	if err != nil {
		unlock()
		return nil, err
	}
	if rec := st.Jobs[name]; rec != nil && rec.Result == Running && Alive(rec.PID) {
		unlock()
		return nil, fmt.Errorf("%s is already running (pid %d, since %s); wait for it to finish", name, rec.PID, rec.Start.Local().Format("15:04:05"))
	}
	start := r.Now()
	st.Jobs[name] = &Record{Start: start, Result: Running, Exit: -1, PID: os.Getpid()}
	err = save(r.StateDir, st)
	unlock()
	if err != nil {
		return nil, err
	}
	o := r.exec(j, out, r.grouped(name, start))
	rec := &Record{Start: start, End: start.Add(o.took), Result: o.result, Exit: o.exit, Tail: o.tail}
	return rec, r.put(name, rec, o.bytes)
}

// grouped records a started run's process group in its record (D194), if the record is still
// that run's.
func (r *Runner) grouped(name string, start time.Time) func(int) {
	return func(pgid int) {
		unlock, err := lock(r.StateDir)
		if err != nil {
			return
		}
		defer unlock()
		st, err := Load(r.StateDir)
		if err != nil {
			return
		}
		if rec := st.Jobs[name]; rec != nil && rec.Result == Running && rec.Start.Equal(start) && rec.PID == os.Getpid() {
			rec.Group = pgid
			save(r.StateDir, st)
		}
	}
}

// Record records a built-in job's run, such as the summary's.
func (r *Runner) Record(name string, start, end time.Time, runErr error) error {
	rec := &Record{Start: start, End: end, Result: OK}
	if runErr != nil {
		rec.Result, rec.Exit, rec.Tail = Failed, 1, runErr.Error()
	}
	return r.put(name, rec, 0)
}

func (r *Runner) put(name string, rec *Record, bytes int64) error {
	unlock, err := lock(r.StateDir)
	if err != nil {
		return err
	}
	defer unlock()
	st, err := Load(r.StateDir)
	if err != nil {
		return err
	}
	st.Jobs[name] = rec
	if err := save(r.StateDir, st); err != nil {
		return err
	}
	return appendLines(r.StateDir, []Line{{Job: name, Start: rec.Start, End: rec.End, Result: rec.Result, Exit: rec.Exit, Bytes: bytes}})
}

// tail keeps the last TailMax bytes written, and counts them all.
type tail struct {
	buf []byte
	n   int64
}

func (t *tail) Write(p []byte) (int, error) {
	t.n += int64(len(p))
	t.buf = append(t.buf, p...)
	if len(t.buf) > TailMax {
		t.buf = append(t.buf[:0:0], t.buf[len(t.buf)-TailMax:]...)
	}
	return len(p), nil
}

func (t *tail) String() string {
	if t.n > int64(len(t.buf)) {
		return "…" + string(t.buf)
	}
	return string(t.buf)
}

// exec runs a job: a built-in's function, or the command.
func (r *Runner) exec(j config.ScheduleJob, out io.Writer, started func(pgid int)) outcome {
	if f := r.Builtins[j.Name]; f != nil {
		return builtin(f, out)
	}
	return execute(r.Root, j, out, started)
}

// builtin runs a built-in job's function, its output kept like a command's. A panic fails the run
// rather than the watcher.
func builtin(f func(io.Writer) error, out io.Writer) (o outcome) {
	began := time.Now()
	t := &tail{}
	var w io.Writer = t
	if out != nil {
		w = io.MultiWriter(t, out)
	}
	err := func() (err error) {
		defer func() {
			if p := recover(); p != nil {
				err = fmt.Errorf("panic: %v", p)
			}
		}()
		return f(w)
	}()
	o = outcome{result: OK, tail: t.String(), bytes: t.n, took: time.Since(began)}
	if err != nil {
		o.result, o.exit = Failed, 1
		o.tail = strings.TrimRight(o.tail, "\n") + "\n" + err.Error()
	}
	return o
}

// waitDelay is how long a finished job's leftover children may hold its output open.
var waitDelay = 5 * time.Second

// execute runs j with sh -c in root, in its own process group, which is killed at the timeout.
// started, if set, is told the group once it exists.
func execute(root string, j config.ScheduleJob, out io.Writer, started func(pgid int)) outcome {
	began := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), j.Timeout.D)
	defer cancel()
	c := exec.CommandContext(ctx, "sh", "-c", j.Run)
	c.Dir = root
	c.Env = append(os.Environ(), "AW_JOB="+j.Name)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	c.WaitDelay = waitDelay
	t := &tail{}
	var w io.Writer = t
	if out != nil {
		w = io.MultiWriter(t, out)
	}
	c.Stdout, c.Stderr = w, w
	err := c.Start()
	if err == nil {
		if started != nil {
			started(c.Process.Pid)
		}
		err = c.Wait()
	}
	o := outcome{result: OK, tail: t.String(), bytes: t.n, took: time.Since(began)}
	var ee *exec.ExitError
	switch {
	case ctx.Err() == context.DeadlineExceeded:
		o.result, o.exit = Timeout, -1
		o.tail += fmt.Sprintf("\n[killed after the timeout of %s]", j.Timeout.D)
	case errors.As(err, &ee):
		o.result, o.exit = Failed, ee.ExitCode()
	case err != nil:
		o.result, o.exit = Failed, -1
		o.tail += "\n" + err.Error()
	}
	return o
}
