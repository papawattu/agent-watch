// Package remote dispatches tasks to remote team members, which run on coxswain: each task an
// agent is given becomes a Loop (docs/specs/coxswain-remote-agents.md, D109-D111).
package remote

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"agent-watch/internal/capacity"
	"agent-watch/internal/config"
	"agent-watch/internal/coxswain"
	"agent-watch/internal/mail"
	"agent-watch/internal/task"
)

// Labels on every Loop aw creates.
const (
	TaskLabel    = coxswain.TaskLabel
	ProjectLabel = "agent-watch/project"
)

// Dispatcher turns remote agents' assigned tasks into Loops.
type Dispatcher struct {
	Config              *config.Config
	Root, Home, Project string
	Tasks               *task.Board
	Mail                *mail.Store
	ReportTo            []string // who hears that a task is blocked (the task.manage holders)
	Client              *coxswain.Client
	Keep                time.Duration // how long a finished Loop aw no longer needs is kept (D126); 0 = no cleanup
	Stall               time.Duration // how long a Loop may make no progress before its task is blocked (D127); 0 = never
	MaxRestarts         int           // agent restarts before aw pauses the Loop and blocks its task (D130); 0 = never
	FoldMail            bool          // fold a remote agent's unread mail into its next Loop's goal (D156); default on
	MaxActive           int           // Loops running at once across every project in the namespaces (D159); 0 = no limit
	// AllLoops lists every Loop in the namespaces, whatever its project, to count against MaxActive
	// (D159); nil = only the project's own Loops. It's never used to act on a Loop (D158).
	AllLoops func() ([]coxswain.Loop, error)
	// Model is a ledger of the local agents busy on each endpoint, every project's (D164); nil =
	// no model gate. The dispatcher adds every project's Loops on ModelEndpoint, the endpoint the
	// Loops' model counts against, and starts a Loop only while that endpoint and its group have room.
	Model         func() *capacity.Ledger
	ModelEndpoint string
	// TokensPerDay is every project's Loop tokens per UTC day (D166); 0 = no limit. Spent records
	// and sums today's from every project's Loops.
	TokensPerDay int64
	Spent        func(all []coxswain.Loop) (int64, error)
	// Merge merges an approved task's branch by aw's rules (D174); used only with [auto] merge =
	// "rules", and only once the task's current Loop delivered the approved branch.
	Merge func(t *task.Task) MergeResult
	// Turns is the record every project shares to take turns at the shared limits (D168); nil =
	// first come, first served.
	Turns       *capacity.Turns
	Now         func() time.Time     // nil = time.Now
	deleted     map[string]bool      // Loops already deleted, which coxswain may still list
	progress    map[string]progress  // by Loop: when it last moved (D127)
	missing     map[string]int       // by agent/task: passes in a row its Loop wasn't listed (D127)
	redelivered map[string]time.Time // by Loop: when aw re-ran its delivery (D128)
	swept       time.Time            // when finished tasks' branches were last looked for (D129)
}

// Purged is what Purge deleted, or with dryRun would delete.
type Purged struct{ Loops, Branches []string }

// progress is a Loop's phase and tokens, and when either last changed.
type progress struct {
	phase  string
	tokens int
	since  time.Time
}

// stallPhases are the phases a Loop moves through on its own; the others wait on the human,
// have their own deadline (Verifying) or are over.
var stallPhases = map[string]bool{"Pending": true, "Planning": true, "Implementing": true}

// Result is what one Pass did: "T-n loop-name" per dispatch, and problems by task.
type Result struct {
	Dispatched  []string
	Moved       []string          // "T-n <kind>" per task move sent as its agent (D117-D119)
	Deleted     []string          // old Loops deleted (D126)
	Redelivered []string          // "T-n loop-name" per Loop whose failed delivery aw re-ran (D128)
	Branches    []string          // finished tasks' branches deleted from git_remote (D129)
	Resumed     []string          // "T-n loop-name" per paused Loop resumed when its task was unblocked (D130)
	Retried     []string          // "T-n loop-name reason" per Loop aw re-ran by itself after an infrastructure failure (D150)
	Waiting     map[string]string // by task ID: why a Loop it would start waits (D159)
	Problems    map[string]string
}

// MergeResult is what Merge did (D174): merged (the new head), why it waits (a busy or dirty
// checkout), why aw's rules refuse it (a person merges it), or an error. A conflict is merged ""
// with the task sent back as changes-requested, which Merge reports as Conflict.
type MergeResult struct {
	Merged, Wait, Refused, Conflict string
	Reverted                        string // D175: the check after merging failed; the bug filed
	Checked                         string // D199: the check before merging failed; the task sent back
	Err                             error
}

// autoSteps starts the history note of a round aw re-ran with maxSteps doubled (D172).
const autoSteps = "auto-steps"

// runnerSteps is the runner's maxSteps when the Loop template sets none.
const runnerSteps = 25

// outOfSteps reports whether a Loop failed because its agent used up maxSteps without a final
// answer: PhaseBlocked, with the runner's "maxSteps reached" (D172).
func outOfSteps(l coxswain.Loop) bool {
	return l.FailedReason == "PhaseBlocked" && strings.Contains(l.FailedMessage+" "+l.Blocked, "maxSteps reached")
}

// stepsBumped reports whether aw already re-ran one of the task's rounds with more steps (D172).
func stepsBumped(t *task.Task) bool {
	for _, e := range t.History {
		if strings.HasPrefix(e.Note, autoSteps) {
			return true
		}
	}
	return false
}

// templateSteps is the agent's Loop template's spec.loop.maxSteps, or the runner's default.
func (d *Dispatcher) templateSteps(a config.Agent) int {
	raw, err := os.ReadFile(filepath.Join(d.Home, "loops", a.Template+".yaml"))
	if err != nil {
		return runnerSteps
	}
	var m struct {
		Spec struct {
			Loop struct {
				MaxSteps int `yaml:"maxSteps"`
			} `yaml:"loop"`
		} `yaml:"spec"`
	}
	if yaml.Unmarshal(raw, &m) != nil || m.Spec.Loop.MaxSteps <= 0 {
		return runnerSteps
	}
	return m.Spec.Loop.MaxSteps
}

// autoRetry starts the history note of aw's own retry of a round (D150).
const autoRetry = "auto-retry"

// autoRetried reports whether the task's current round is aw's own retry, and when aw made it
// (D150). A move (a person's unblock, which comes before any retry they ask for) starts a round
// of its own; notes that don't move the task, such as an amendment, don't.
func autoRetried(t *task.Task) (time.Time, bool) {
	for i := len(t.History) - 1; i >= 0; i-- {
		switch e := t.History[i]; {
		case strings.HasPrefix(e.Note, autoRetry):
			return e.At, true
		case e.From != e.To:
			return time.Time{}, false
		}
	}
	return time.Time{}, false
}

// Queue orders tasks the way the dispatcher takes them (D165): by priority, then the oldest
// assignment (the last move to assigned; a task never assigned goes last), then ID.
func Queue(tasks []*task.Task) {
	assigned := func(t *task.Task) time.Time {
		for i := len(t.History) - 1; i >= 0; i-- {
			if t.History[i].To == task.Assigned {
				return t.History[i].At
			}
		}
		return time.Time{}
	}
	sort.SliceStable(tasks, func(i, j int) bool {
		a, b := tasks[i], tasks[j]
		if a.Rank() != b.Rank() {
			return a.Rank() < b.Rank()
		}
		ta, tb := assigned(a), assigned(b)
		if ta.IsZero() != tb.IsZero() {
			return tb.IsZero()
		}
		return ta.Before(tb)
	})
}

func finished(phase string) bool { return phase == "Succeeded" || phase == "Failed" }

// running reports whether a Loop in this phase holds a sandbox slot (D159): a paused Loop doesn't.
func running(phase string) bool { return !finished(phase) && phase != "Paused" }

// Pass moves remote agents' tasks along with their Loops (D116-D119), then dispatches their
// assigned tasks, in ID order, while each has fewer than max_loops active Loops (D109).
func (d *Dispatcher) Pass(loops []coxswain.Loop) Result {
	res := Result{Problems: map[string]string{}, Waiting: map[string]string{}}
	x := d.Config.Coxswain
	if x == nil {
		return res
	}
	active, rounds := map[string]int{}, map[string]int{}
	current := map[string]coxswain.Loop{} // agent/task -> the Loop of its highest round (D116)
	now := d.now()
	d.track(loops, now)
	restarts, rerr := d.restarts(loops)
	if rerr != nil {
		res.Problems["restarts"] = rerr.Error()
	}
	for _, l := range loops {
		a := l.Labels[coxswain.AgentLabel]
		if a == "" {
			continue
		}
		key := a + "/" + l.Labels[TaskLabel]
		rounds[key]++
		if c, ok := current[key]; !ok || round(l.Name) > round(c.Name) {
			current[key] = l
		}
		if !finished(l.Phase) {
			active[a]++
		}
	}
	// D159: every project's running Loops count against max_active, so a task that would start
	// one more waits. D164: every project's Loops on the model, and every project's busy local
	// agents, fill the Loops' endpoint and its group. An unknown count starts nothing.
	var ledger *capacity.Ledger
	if d.Model != nil && d.ModelEndpoint != "" {
		ledger = d.Model()
	}
	budget := d.TokensPerDay > 0 && d.Spent != nil
	gated := d.MaxActive > 0 || ledger != nil || budget
	busy, clusterErr := 0, error(nil)
	spent, spentErr := int64(0), error(nil)
	if gated {
		all := loops
		if d.AllLoops != nil {
			all, clusterErr = d.AllLoops()
		}
		if clusterErr != nil {
			res.Problems["cluster"] = clusterErr.Error()
		}
		if budget && clusterErr == nil { // D166
			if spent, spentErr = d.Spent(all); spentErr != nil {
				res.Problems["budget"] = spentErr.Error()
			} else if spent >= d.TokensPerDay {
				res.Problems["budget"] = fmt.Sprintf("today's Loop tokens reached tokens_per_day (%s) in cluster.toml, so no Loop starts until 00:00 UTC. Running Loops go on.",
					capacity.Tokens(d.TokensPerDay))
			}
		}
		for _, l := range all {
			if running(l.Phase) {
				busy++
			}
			if ledger != nil && stallPhases[l.Phase] { // Pending too: a Loop just started plans next
				ledger.AddLoop(d.ModelEndpoint)
			}
		}
	}
	// D168: projects take turns. One that waits too, and whose last Loop started earlier, goes first.
	project := d.Config.Settings.Project
	var ahead []string
	if gated && d.Turns != nil {
		var newest time.Time
		for _, l := range loops {
			if l.Created.After(newest) {
				newest = l.Created
			}
		}
		var err error
		if ahead, err = d.Turns.Ahead(project, newest); err != nil {
			res.Problems["turns"] = err.Error()
		}
		defer func() {
			if len(res.Dispatched) > 0 || len(res.Retried) > 0 || len(res.Resumed) > 0 {
				newest = now
			}
			if err := d.Turns.Record(project, len(res.Waiting) > 0, newest); err != nil {
				res.Problems["turns"] = err.Error()
			}
		}()
	}
	// room says whether a Loop may start for task id, freed: Loops this start deletes first.
	room := func(id string, freed int) bool {
		switch {
		case !gated:
			return true
		case clusterErr != nil:
			res.Waiting[id] = "cluster Loops unknown: " + clusterErr.Error()
			return false
		case budget && spentErr != nil:
			res.Waiting[id] = "budget unknown: " + spentErr.Error()
			return false
		case budget && spent >= d.TokensPerDay:
			res.Waiting[id] = fmt.Sprintf("budget %s/%s tokens today", capacity.Tokens(spent), capacity.Tokens(d.TokensPerDay))
			return false
		case d.MaxActive > 0 && busy-freed >= d.MaxActive:
			res.Waiting[id] = fmt.Sprintf("%d/%d Loops active", busy-freed, d.MaxActive)
			return false
		}
		if ledger != nil {
			ledger.DropLoops(d.ModelEndpoint, freed)
			why, full := ledger.FullFor(d.ModelEndpoint, capacity.Loop) // D180: urgent waiters first
			ledger.DropLoops(d.ModelEndpoint, -freed)
			if full {
				res.Waiting[id] = why
				return false
			}
		}
		if len(ahead) > 0 {
			res.Waiting[id] = "after " + strings.Join(ahead, ", ") + ", whose last Loop started earlier"
			return false
		}
		return true
	}
	// started counts a Loop just started, after deleting freed Loops, on both limits.
	started := func(freed int) {
		busy += 1 - freed
		if ledger != nil {
			ledger.DropLoops(d.ModelEndpoint, freed)
			ledger.StartLoop(d.ModelEndpoint) // D180: against the group's burst
		}
	}
	tasks, err := d.Tasks.List()
	if err != nil {
		res.Problems["tasks"] = err.Error()
		return res
	}
	Queue(tasks)
	d.reviews(loops, tasks, active, room, started, &res) // D179
	for _, t := range tasks {
		a, ok := d.Config.Agent(t.Owner)
		if !ok || !a.Remote() {
			continue
		}
		key := a.Name + "/" + t.ID
		l, has := current[key]
		n := max(rounds[key], d.recorded(a.Name, t.ID)) // D126: deleted rounds still count
		// D126: a task whose rounds were all deleted has a finished previous round.
		prevDone := has && finished(l.Phase) || !has && n > 0
		gone := d.gone(key, t.State == task.InProgress && !has && n > 0) // D127
		stalled := t.State == task.InProgress && has && d.stalled(l, now)
		var kind string
		var err error
		switch {
		case t.State == task.Approved && d.Config.Auto.Merge == "rules" && d.Merge != nil:
			// D174: merged by aw's rules once this round's Loop delivered the approved branch.
			if !has || !l.Delivered || l.Branch == "" || l.Branch != t.Branch {
				continue
			}
			switch m := d.Merge(t); {
			case m.Err != nil:
				res.Problems["merge "+t.ID] = m.Err.Error()
			case m.Wait != "":
				res.Waiting[t.ID] = m.Wait
			case m.Refused != "":
				res.Problems["merge "+t.ID] = m.Refused
			case m.Reverted != "":
				res.Moved = append(res.Moved, t.ID+" reverted, "+m.Reverted+" filed")
			case m.Conflict != "":
				res.Moved = append(res.Moved, t.ID+" changes-requested")
			case m.Checked != "":
				res.Moved = append(res.Moved, t.ID+" changes-requested: "+m.Checked)
			case m.Merged != "":
				res.Moved = append(res.Moved, t.ID+" merged "+m.Merged)
			}
			continue
		case t.State == task.InProgress && has && l.Delivered:
			kind, err = "review-request", d.delivered(*a, t, l)
		case t.State == task.InProgress && unblocked(t) && (has && l.Phase == "Failed" || gone || stalled):
			// D122, D127: unblocking runs the next round; a stuck Loop is deleted to make way.
			busy := active[a.Name]
			if stalled {
				busy--
			}
			if busy >= x.MaxLoops {
				continue
			}
			freed := 0
			if stalled && running(l.Phase) {
				freed = 1
			}
			if !room(t.ID, freed) {
				continue
			}
			if stalled {
				if err := d.delete(l); err != nil {
					res.Problems[t.ID] = fmt.Sprintf("deleting stuck Loop %s: %v", l.Name, err)
					continue
				}
				active[a.Name]--
			}
			name := strings.ToLower(fmt.Sprintf("%s-%s-%d", a.Name, t.ID, n+1))
			if _, err := d.Tasks.Retry(a.Name, t.ID, func(t *task.Task) error { return d.dispatch(*a, t, name, false) }); err != nil {
				res.Problems[t.ID] = err.Error()
				continue
			}
			delete(d.missing, key)
			active[a.Name]++
			started(freed)
			res.Dispatched = append(res.Dispatched, t.ID+" "+name)
			continue
		case t.State == task.InProgress && has && l.Phase == "Failed":
			c := coxswain.Classify(l.FailedReason)
			at, retried := autoRetried(t)
			switch {
			case outOfSteps(l) && stepsBumped(t):
				// D172: it ran out of steps with twice the steps too: a person splits it.
				kind, err = "blocked", d.block(*a, t, fmt.Sprintf("%s is too big for one Loop: Loop %s ran out of steps (%s) even with maxSteps doubled. "+
					"Split it into smaller tasks (aw task new …, each one Loop's work) and close %s, or amend it smaller and unblock it.", t.ID, l.Name, strings.TrimSpace(l.FailedMessage+" "+l.Blocked), t.ID))
			case outOfSteps(l):
				// D172: the next round runs with maxSteps doubled, once per task.
				if active[a.Name] >= x.MaxLoops || !room(t.ID, 0) {
					continue
				}
				steps := 2 * d.templateSteps(*a)
				run := strings.ToLower(fmt.Sprintf("%s-%s-%d", a.Name, t.ID, n+1))
				note := fmt.Sprintf("%s: maxSteps %d after Loop %s ran out of steps", autoSteps, steps, l.Name)
				if _, err := d.Tasks.RetryAs(a.Name, t.ID, note, func(t *task.Task) error { return d.dispatchSteps(*a, t, run, false, steps) }); err != nil {
					res.Problems[t.ID] = fmt.Sprintf("re-running Loop %s with more steps: %v", l.Name, err)
					continue
				}
				active[a.Name]++
				started(0)
				res.Retried = append(res.Retried, fmt.Sprintf("%s %s maxSteps %d", t.ID, run, steps))
				continue
			case c.Retry && !retried:
				// D150: an infrastructure failure is re-run once, by aw: in place when coxswain
				// can retry it (SandboxFailed), otherwise as the next round.
				run := l.Name
				hook := func(*task.Task) error { _, err := d.Client.Cox(l.Namespace, "retry", l.Name); return err }
				if l.FailedReason != "SandboxFailed" {
					if active[a.Name] >= x.MaxLoops {
						continue
					}
					run = strings.ToLower(fmt.Sprintf("%s-%s-%d", a.Name, t.ID, n+1))
					hook = func(t *task.Task) error { return d.dispatch(*a, t, run, false) }
				}
				if !room(t.ID, 0) {
					continue
				}
				note := fmt.Sprintf("%s: %s (%s)", autoRetry, c.Name, l.FailedReason)
				if _, err := d.Tasks.RetryAs(a.Name, t.ID, note, hook); err != nil {
					res.Problems[t.ID] = fmt.Sprintf("retrying Loop %s: %v", l.Name, err)
					continue
				}
				if run != l.Name {
					active[a.Name]++
				}
				started(0)
				res.Retried = append(res.Retried, t.ID+" "+run+" "+l.FailedReason)
				continue
			case retried && !l.FailedAt.After(at):
				// The failure aw retried: wait for the retry, but not for ever.
				if d.Stall <= 0 || now.Sub(at) <= d.Stall {
					continue
				}
				kind, err = "blocked", d.block(*a, t, fmt.Sprintf("aw retried %s %s ago, after its coxswain Loop %s failed (%s), but the retry hasn't started. "+
					"Look at the cluster and `aw loop logs %s`. Unblocking %s runs a new round.", t.ID, minutes(now.Sub(at)), l.Name, l.FailedReason, l.Name, t.ID))
			default:
				kind, err = "blocked", d.failed(*a, t, l, retried)
			}
		case t.State == task.InProgress && has && l.Phase == "Paused" && unblocked(t):
			// D130: unblocking a task whose Loop is paused resumes it (a new sandbox pod).
			if !room(t.ID, 0) {
				continue
			}
			if _, err := d.Tasks.Retry(a.Name, t.ID, func(*task.Task) error {
				_, err := d.Client.Cox(l.Namespace, "resume", l.Name)
				return err
			}); err != nil {
				res.Problems[t.ID] = fmt.Sprintf("resuming Loop %s: %v", l.Name, err)
				continue
			}
			started(0)
			res.Resumed = append(res.Resumed, t.ID+" "+l.Name)
			continue
		case t.State == task.InProgress && has && stallPhases[l.Phase] && d.MaxRestarts > 0 && restarts[l.Name].Count >= d.MaxRestarts:
			// D130: a crash-looping agent burns tokens on every restart: pause it, then block.
			r := restarts[l.Name]
			if _, err := d.Client.Cox(l.Namespace, "pause", l.Name); err != nil {
				res.Problems[t.ID] = fmt.Sprintf("pausing crash-looping Loop %s: %v", l.Name, err)
				continue
			}
			how := r.Reason
			if how == "" {
				how = "exited"
			}
			kind, err = "blocked", d.block(*a, t, fmt.Sprintf("its coxswain Loop %s's agent has restarted %d times (last: %s (exit %d)), so aw paused the Loop. "+
				"Look at it with `aw loop logs %s`. Unblocking %s resumes it, in a new sandbox.", l.Name, r.Count, how, r.ExitCode, l.Name, t.ID))
		case gone:
			last := strings.ToLower(fmt.Sprintf("%s-%s-%d", a.Name, t.ID, n))
			kind, err = "blocked", d.block(*a, t, fmt.Sprintf("its coxswain Loop %s is gone from the cluster: something deleted it before it finished. "+
				"Unblocking %s runs a new round.", last, t.ID))
		case stalled:
			p := d.progress[l.Namespace+"/"+l.Name]
			kind, err = "blocked", d.block(*a, t, fmt.Sprintf("its coxswain Loop %s has made no progress for %s in phase %s (%d tokens): it may be stuck. "+
				"Look at it with `aw loop logs %s`. Unblocking %s deletes that Loop and runs a new round; if the Loop moves again first, unblocking leaves it running.",
				l.Name, minutes(now.Sub(p.since)), l.Phase, l.Tokens, l.Name, t.ID))
		case t.State == task.InProgress && has && l.Phase == "Succeeded" && l.DeliveryFailed:
			// D128: re-run a failed delivery once by itself, and again when the task is unblocked.
			k := l.Namespace + "/" + l.Name
			at, done := d.redelivered[k]
			switch {
			case !done, unblocked(t):
				redeliver := func(*task.Task) error { _, err := d.Client.Cox(l.Namespace, "redeliver", l.Name); return err }
				if done {
					_, err = d.Tasks.Retry(a.Name, t.ID, redeliver)
				} else {
					err = redeliver(t)
				}
				if err != nil {
					res.Problems[t.ID] = fmt.Sprintf("redelivering Loop %s: %v", l.Name, err)
					continue
				}
				if d.redelivered == nil {
					d.redelivered = map[string]time.Time{}
				}
				d.redelivered[k] = now
				res.Redelivered = append(res.Redelivered, t.ID+" "+l.Name)
				continue
			case l.DeliveryAt.After(at):
				kind, err = "blocked", d.block(*a, t, fmt.Sprintf("its coxswain Loop %s verified, but its delivery failed again after aw re-ran it. "+
					"Look at `aw loop logs %s --component deliver`. Unblocking %s re-runs its delivery.", l.Name, l.Name, t.ID))
			default:
				continue // the re-run delivery hasn't finished
			}
		case t.State == task.ChangesRequested && prevDone && n-1 >= x.MaxRounds+conflictRounds(t, x.MaxRounds):
			kind, err = "blocked", d.block(*a, t, fmt.Sprintf("changes requested after %d review round(s); max_rounds is %d, so a person should look at it", n-1, x.MaxRounds))
		case (t.State == task.InProgress || t.State == task.ChangesRequested) && !has && n == 0 && t.Branch != "" && active[a.Name] < x.MaxLoops:
			// D137: a task carried over from a local harness. Its first Loop starts from the
			// branch the local agent worked on, pushed as its base.
			if !room(t.ID, 0) {
				continue
			}
			name := strings.ToLower(fmt.Sprintf("%s-%s-1", a.Name, t.ID))
			hook := func(t *task.Task) error { return d.dispatch(*a, t, name, true) }
			if t.State == task.InProgress {
				_, err = d.Tasks.Retry(a.Name, t.ID, hook)
			} else {
				_, err = d.Tasks.Start(a.Name, t.ID, hook)
			}
			if err != nil {
				res.Problems[t.ID] = err.Error()
				continue
			}
			active[a.Name]++
			started(0)
			res.Dispatched = append(res.Dispatched, t.ID+" "+name)
			continue
		case (t.State == task.Assigned || t.State == task.ChangesRequested && prevDone) && active[a.Name] < x.MaxLoops:
			if !room(t.ID, 0) {
				continue
			}
			name := strings.ToLower(fmt.Sprintf("%s-%s-%d", a.Name, t.ID, n+1))
			if _, err := d.Tasks.Start(a.Name, t.ID, func(t *task.Task) error { return d.dispatch(*a, t, name, false) }); err != nil {
				res.Problems[t.ID] = err.Error()
				continue
			}
			active[a.Name]++
			started(0)
			res.Dispatched = append(res.Dispatched, t.ID+" "+name)
			continue
		default:
			continue
		}
		if err != nil {
			res.Problems[t.ID] = err.Error()
			continue
		}
		res.Moved = append(res.Moved, t.ID+" "+kind)
	}
	if d.FoldMail { // D156: a finished remote task's unread mail is read and each sender told once
		if err := d.closedMail(tasks); err != nil {
			res.Problems["mail"] = err.Error()
		}
	}
	if d.Keep > 0 && now.Sub(d.swept) >= time.Hour { // D129: a call to git_remote, so hourly
		d.swept = now
		bs, err := d.branches(tasks, d.Keep)
		if err == nil && len(bs) > 0 {
			err = d.deleteBranches(bs)
		}
		if err != nil {
			res.Problems["branches"] = err.Error()
		} else {
			res.Branches = bs
		}
	}
	if d.Keep > 0 {
		for _, l := range d.old(loops, tasks, d.Keep, false) {
			if err := d.delete(l); err != nil {
				res.Problems["loop "+l.Name] = err.Error()
				continue
			}
			res.Deleted = append(res.Deleted, l.Name)
		}
	}
	return res
}

// Purge deletes, now, the finished Loops cleanup would delete once they're old; with all, also
// open tasks' finished latest rounds, which aw then can't retry or redeliver (D126). A running
// Loop is never deleted. With dryRun it only lists them.
func (d *Dispatcher) Purge(loops []coxswain.Loop, all, dryRun bool) (Purged, error) {
	var out Purged
	tasks, err := d.Tasks.List()
	if err != nil {
		return out, err
	}
	for _, l := range d.old(loops, tasks, 0, all) {
		if !dryRun {
			if err := d.delete(l); err != nil {
				return out, fmt.Errorf("deleting Loop %s: %w", l.Name, err)
			}
		}
		out.Loops = append(out.Loops, l.Name)
	}
	bs, err := d.branches(tasks, 0)
	if err != nil {
		return out, err
	}
	if !dryRun && len(bs) > 0 {
		if err := d.deleteBranches(bs); err != nil {
			return out, err
		}
	}
	out.Branches = bs
	return out, nil
}

var (
	baseBranch     = regexp.MustCompile(`^(T-[1-9][0-9]*)-base$`)
	deliveryBranch = regexp.MustCompile(`^t-([1-9][0-9]*)-[0-9]+-[0-9a-f]+$`)
)

// branches lists the remote agents' branches on git_remote whose task has been finished for
// keep (D129): aw/<agent>/T-n-base and each round's aw/<agent>/<agent>-t-n-<round>-<uid>.
func (d *Dispatcher) branches(tasks []*task.Task, keep time.Duration) ([]string, error) {
	x := d.Config.Coxswain
	out, err := runGit(d.Root, "ls-remote", "--heads", x.GitRemote, "refs/heads/aw/*")
	if err != nil {
		return nil, err
	}
	byID := map[string]*task.Task{}
	for _, t := range tasks {
		byID[t.ID] = t
	}
	now := d.now()
	var bs []string
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		b := strings.TrimPrefix(f[1], "refs/heads/")
		t, ok := byID[d.branchTask(b)]
		if !ok || t.Open() || len(t.History) == 0 || now.Sub(t.History[len(t.History)-1].At) < keep {
			continue
		}
		bs = append(bs, b)
	}
	return bs, nil
}

// branchTask is the task a remote agent's branch belongs to, or "".
func (d *Dispatcher) branchTask(b string) string {
	for _, a := range d.Config.Agents {
		rest, ok := strings.CutPrefix(b, "aw/"+a.Name+"/")
		if !a.Remote() || !ok {
			continue
		}
		if m := baseBranch.FindStringSubmatch(rest); m != nil {
			return m[1]
		}
		if r, ok := strings.CutPrefix(rest, strings.ToLower(a.Name)+"-"); ok {
			if m := deliveryBranch.FindStringSubmatch(r); m != nil {
				return "T-" + m[1]
			}
		}
	}
	return ""
}

func (d *Dispatcher) deleteBranches(bs []string) error {
	_, err := runGit(d.Root, append([]string{"push", "-q", d.Config.Coxswain.GitRemote, "--delete"}, bs...)...)
	return err
}

// closedMail marks a finished remote task's unread mail read and tells each sender once that the
// task finished before the agent's next Loop, so it never saw the message (D156). A finished task
// is done, accepted or rejected; mail about no task is left for the agent's next task. The sender
// is told first and the message is read only once the reply is sent, so a failed send is retried
// next pass; errors are collected and returned so Pass can report them.
func (d *Dispatcher) closedMail(tasks []*task.Task) error {
	closed := map[string]bool{task.Closed: true, task.Accepted: true, task.Rejected: true}
	var errs []error
	for _, t := range tasks {
		a, ok := d.Config.Agent(t.Owner)
		if !ok || !a.Remote() || !closed[t.State] {
			continue
		}
		es, err := d.Mail.List(a.Name, true)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		told := map[string]bool{}
		for _, e := range es {
			m := e.Message
			if m.Task != t.ID {
				continue
			}
			_, inTeam := d.Config.Agent(m.From)
			gone := m.From != mail.Human && !inTeam // D196: left the team; no one to tell
			if m.From != mail.Watcher && !gone && !told[m.From] {
				// Tell the sender first (D156); the message is read only once the reply is sent,
				// so a failed send is retried next pass.
				body := fmt.Sprintf("%s finished before %s's next Loop, so it never saw this message or answered it.\n", t.ID, a.Name)
				if _, err := d.Mail.Send(&mail.Message{From: mail.Watcher, To: []string{m.From}, Kind: "status", Task: t.ID,
					Subject: subjectLine("Re: "+strings.TrimPrefix(m.Subject, "Re: "), 60), InReplyTo: m.ID,
					References: append(append([]string{}, m.References...), m.ID), Body: body}); err != nil {
					errs = append(errs, err)
					continue
				}
				told[m.From] = true
			}
			if _, err := d.Mail.Read(a.Name, m.ID); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

func (d *Dispatcher) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

// restarts lists the agent restarts of the namespaces where a remote agent's Loop is running
// (D130). A failed list is reported; the next poll tries again.
func (d *Dispatcher) restarts(loops []coxswain.Loop) (map[string]coxswain.Restart, error) {
	out := map[string]coxswain.Restart{}
	if d.MaxRestarts <= 0 {
		return out, nil
	}
	var errs []error
	seen := map[string]bool{}
	for _, l := range loops {
		if l.Labels[coxswain.AgentLabel] == "" || !stallPhases[l.Phase] || seen[l.Namespace] {
			continue
		}
		seen[l.Namespace] = true
		rs, err := d.Client.AgentRestarts(l.Namespace)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for k, v := range rs {
			out[k] = v
		}
	}
	return out, errors.Join(errs...)
}

// track notes when each Loop last moved: a change of phase or tokens (D127).
func (d *Dispatcher) track(loops []coxswain.Loop, now time.Time) {
	seen := map[string]progress{}
	for _, l := range loops {
		k := l.Namespace + "/" + l.Name
		p, ok := d.progress[k]
		if !ok || p.phase != l.Phase || p.tokens != l.Tokens {
			p = progress{phase: l.Phase, tokens: l.Tokens, since: now}
		}
		seen[k] = p
	}
	d.progress = seen
}

// stalled reports whether a Loop that should be moving on its own hasn't for d.Stall (D127).
func (d *Dispatcher) stalled(l coxswain.Loop, now time.Time) bool {
	p, ok := d.progress[l.Namespace+"/"+l.Name]
	return d.Stall > 0 && ok && stallPhases[l.Phase] && now.Sub(p.since) >= d.Stall
}

// gone counts the passes in a row a task's Loop was missing; two make it gone (D127). One isn't
// enough: a Loop created this pass isn't in this pass's list.
func (d *Dispatcher) gone(key string, missing bool) bool {
	if !missing {
		delete(d.missing, key)
		return false
	}
	if d.missing == nil {
		d.missing = map[string]int{}
	}
	d.missing[key]++
	return d.missing[key] >= 2
}

func minutes(d time.Duration) string {
	if d >= 2*time.Hour {
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%dm", int(d.Minutes()))
}

// old is this project's finished Loops that aw no longer needs and that have been finished for
// keep (D126): ones a later round of their task replaced, and ones whose task is over or gone.
// An open task's latest round is kept unless all: aw retries, redelivers and forks from it.
func (d *Dispatcher) old(loops []coxswain.Loop, tasks []*task.Task, keep time.Duration, all bool) []coxswain.Loop {
	now := d.now
	byID := map[string]*task.Task{}
	for _, t := range tasks {
		byID[t.ID] = t
	}
	latest := map[string]int{}
	for _, l := range loops {
		key := l.Labels[coxswain.AgentLabel] + "/" + l.Labels[TaskLabel]
		latest[key] = max(latest[key], round(l.Name))
	}
	var out []coxswain.Loop
	for _, l := range loops {
		paused := l.Phase == "Paused" // D178: a paused Loop aw no longer needs goes too
		if l.Labels[ProjectLabel] != d.Project || l.Labels[coxswain.AgentLabel] == "" || !finished(l.Phase) && !paused ||
			d.deleted[l.Namespace+"/"+l.Name] {
			continue
		}
		end := l.Created
		if l.Active.After(end) {
			end = l.Active
		}
		if now().Sub(end) < keep {
			continue
		}
		t, ok := byID[l.Labels[TaskLabel]]
		replaced := round(l.Name) < latest[l.Labels[coxswain.AgentLabel]+"/"+l.Labels[TaskLabel]]
		if ok && t.Open() && !replaced && (!all || paused) {
			continue // an open task's latest round; a paused one may still be resumed
		}
		out = append(out, l)
	}
	return out
}

func (d *Dispatcher) delete(l coxswain.Loop) error {
	if err := d.Client.Delete(l.Namespace, l.Name); err != nil {
		return err
	}
	if d.deleted == nil {
		d.deleted = map[string]bool{}
	}
	d.deleted[l.Namespace+"/"+l.Name] = true
	return nil
}

// recorded is the highest round aw has dispatched for the agent's task, from the manifests it
// keeps in .aw/state/loops (D126): unlike the cluster's Loops, these aren't cleaned up.
func (d *Dispatcher) recorded(agent, id string) int {
	prefix := strings.ToLower(agent + "-" + id + "-")
	es, _ := os.ReadDir(filepath.Join(d.Home, "state", "loops"))
	n := 0
	for _, e := range es {
		rest, ok := strings.CutPrefix(e.Name(), prefix)
		if !ok {
			continue
		}
		if k, err := strconv.Atoi(strings.TrimSuffix(rest, ".json")); err == nil {
			n = max(n, k)
		}
	}
	return n
}

// unblocked reports whether the human's unblock is the task's latest event: for a task whose
// Loop failed, that asks for another round (D122).
func unblocked(t *task.Task) bool {
	return len(t.History) > 0 && t.History[len(t.History)-1].Note == "unblock"
}

// round is the n of a Loop named <agent>-<task>-<n> (0 if it has none).
func round(name string) int {
	n := 0
	if i := strings.LastIndex(name, "-"); i >= 0 {
		fmt.Sscanf(name[i+1:], "%d", &n)
	}
	return n
}

// delivered fetches the Loop's branch, records it on the task and asks for review as the
// agent (D117).
func (d *Dispatcher) delivered(a config.Agent, t *task.Task, l coxswain.Loop) error {
	reviewer := t.Reviewer
	if reviewer == "" && (d.Config.Auto.Merge == "rules" || d.Config.Coxswain.ReviewLoops) { // D173, D179: the project's reviewer
		reviewer, _ = d.Config.Reviewer()
	}
	if reviewer == "" {
		return fmt.Errorf("Loop %s delivered %s, but %s has no reviewer: assign one (aw task assign %s %s --reviewer <agent>)", l.Name, l.Branch, t.ID, t.ID, a.Name)
	}
	if l.Branch == "" {
		return fmt.Errorf("Loop %s is Delivered but names no branch", l.Name)
	}
	if _, err := runGit(d.Root, "fetch", "-q", d.Config.Coxswain.GitRemote, "+refs/heads/"+l.Branch+":refs/heads/"+l.Branch); err != nil {
		return err
	}
	if err := d.Tasks.SetBranch(a.Name, t.ID, l.Branch); err != nil {
		return err
	}
	body := fmt.Sprintf("%s is ready for review on branch %s (delivered by coxswain Loop %s).\n", t.ID, l.Branch, l.Name)
	if l.PR != "" {
		body += "\nPull request: " + l.PR + "\n"
	}
	if l.Judge != "" {
		body += "\nThe Loop's judge said:\n\n" + l.Judge + "\n"
	}
	body += "\nCheck it out with: aw review checkout " + t.ID + "\n"
	_, err := d.Mail.Send(&mail.Message{From: a.Name, To: []string{reviewer}, Kind: "review-request", Task: t.ID,
		Subject: "Review " + t.ID + ": " + t.Title, Body: body})
	return err
}

// failed blocks the task with the Loop's reason (D118), its class and what to do about it
// (D150). again: the Loop failed after aw retried it once.
func (d *Dispatcher) failed(a config.Agent, t *task.Task, l coxswain.Loop, again bool) error {
	why := l.FailedReason
	if why == "" {
		why = "Failed"
	}
	msg := fmt.Sprintf("coxswain Loop %s failed: %s", l.Name, why)
	for _, s := range []string{l.FailedMessage, l.Blocked} {
		if s != "" {
			msg += " (" + s + ")"
		}
	}
	msg += "."
	if c := coxswain.Classify(l.FailedReason); c.Hint != "" {
		msg += fmt.Sprintf("\n\nThat's a %s failure: %s.", c.Name, c.Hint)
	}
	if again {
		msg += " It failed again after aw retried it once."
	}
	msg += fmt.Sprintf("\n\nUnblocking %s runs a new round.", t.ID)
	if l.FailedReason == "SandboxFailed" {
		msg += fmt.Sprintf(" Or, to restart this Loop from its checkpoint, the human runs `aw loop retry %s` (or r in :loops), then unblocks %s.", l.Name, t.ID)
	}
	return d.block(a, t, msg)
}

// block sends blocked about the task, as its agent, to the task managers and to also.
func (d *Dispatcher) block(a config.Agent, t *task.Task, why string, also ...string) error {
	to := slices.Clone(d.ReportTo)
	for _, n := range also {
		if !slices.Contains(to, n) {
			to = append(to, n)
		}
	}
	if len(to) == 0 {
		to = []string{mail.Human}
	}
	_, err := d.Mail.Send(&mail.Message{From: a.Name, To: to, Kind: "blocked", Task: t.ID,
		Subject: t.ID + " blocked: " + t.Title, Body: why + "\n"})
	return err
}

// feedback is the body of the latest changes-requested mail about the task in the agent's box.
func (d *Dispatcher) feedback(agent, id string) string {
	es, err := d.Mail.List(agent, false)
	if err != nil {
		return ""
	}
	var best *mail.Message
	for _, e := range es {
		if m := e.Message; m.Kind == "changes-requested" && m.Task == id && (best == nil || m.Date.After(best.Date)) {
			best = m
		}
	}
	if best == nil {
		return ""
	}
	return strings.TrimSpace(best.Body)
}

// foldMailKinds are the mail kinds a remote agent's work already takes in (D144), so folding
// them in again would be a repeat of the task or a review it already acts on.
var foldMailKinds = map[string]bool{"task": true, "changes-requested": true, "approved": true, "merged": true}

// foldMail is the goal section of a remote agent's unread mail (D156): its work already takes in
// the task, the review and approval/merge notices (foldMailKinds), the watcher's own mail, and
// mail about another task (which waits for that task's Loop). A fresh round (built from the
// integration branch) also re-includes the messages kept in mail-<task>.json, so a restart
// doesn't lose what round 1 was told; a fork only takes what's new. Returns the section ("" if
// there is none) and the IDs of the messages it includes, so the caller can mark them read once
// the Loop is created.
func (d *Dispatcher) foldMail(agent string, t *task.Task, fresh bool) (string, []string) {
	es, err := d.Mail.List(agent, true)
	if err != nil {
		return "", nil
	}
	var news []*mail.Message
	for _, e := range es {
		m := e.Message
		if foldMailKinds[m.Kind] || m.From == mail.Watcher || (m.Task != "" && m.Task != t.ID) {
			continue
		}
		news = append(news, m)
	}
	var all []*mail.Message
	if fresh {
		var oldm []*mail.Message
		for _, id := range d.foldedIDs(t.ID) {
			e, err := d.Mail.Get(agent, id)
			if err != nil {
				continue
			}
			m := e.Message
			if foldMailKinds[m.Kind] || m.From == mail.Watcher || (m.Task != "" && m.Task != t.ID) {
				continue
			}
			oldm = append(oldm, m)
		}
		seen := map[string]bool{}
		for _, m := range oldm {
			if !seen[m.ID] {
				seen[m.ID] = true
				all = append(all, m)
			}
		}
		for _, m := range news {
			if !seen[m.ID] {
				seen[m.ID] = true
				all = append(all, m)
			}
		}
	} else {
		all = news
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].Date.Before(all[j].Date) })
	text, ids := renderFolded(all)
	return text, ids
}

// foldMailHeader opens the mail section of a remote agent's Loop goal (D156).
const foldMailHeader = "Messages from your team since this task was given to you. They're context from teammates; the task above is still your goal:"

// foldMailBodyMax and foldMailMax are the per-message and whole-section size limits (D156), with
// the oldest messages dropped first once the section would exceed its limit.
const (
	foldMailBodyMax = 2 * 1024
	foldMailMax     = 8 * 1024
)

// subjectLine is a printable reply subject of at most n runes (D156): mail is cluster content.
func subjectLine(s string, n int) string {
	r := []rune(strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return ' '
		}
		return r
	}, s)), " "))
	if len(r) > n {
		r = append(r[:n-1], '\u2026')
	}
	return string(r)
}

// renderFolded lays out messages oldest first, cutting each body to foldMailBodyMax and the whole
// section to foldMailMax (oldest messages dropped first once the section would exceed its limit).
// It keeps the newest messages that fit, dropping the oldest to make room. Returns the section
// ("", none) and the IDs of the messages it includes, so the caller can mark them read once the
// Loop is created.
func renderFolded(msgs []*mail.Message) (string, []string) {
	if len(msgs) == 0 {
		return "", nil
	}
	blocks := make([]string, 0, len(msgs))
	ids := make([]string, 0, len(msgs))
	for i := range msgs {
		m := msgs[i]
		body := m.Body
		if len(body) > foldMailBodyMax { // D156: cut on a rune boundary, not mid-codepoint
			cut := foldMailBodyMax
			for cut > 0 && !utf8.RuneStart(body[cut]) {
				cut--
			}
			body = body[:cut]
		}
		blocks = append(blocks, fmt.Sprintf("--- %s, %s: \"%s\" ---\n%s\n", m.From, m.Date.UTC().Format("2006-01-02 15:04 UTC"), subjectLine(m.Subject, 60), body))
		ids = append(ids, m.ID)
	}
	n := len(blocks)
	// Find the smallest index keptFrom such that blocks[keptFrom:] fits in foldMailMax.
	keptFrom := n
	for i := 0; i < n; i++ {
		total := 0
		for j := i; j < n; j++ {
			total += len(blocks[j])
			if j > i {
				total++ // blank line between messages
			}
		}
		if total <= foldMailMax {
			keptFrom = i
			break
		}
	}
	if keptFrom == n {
		return "", nil
	}
	dropped := keptFrom
	var b strings.Builder
	for i := keptFrom; i < n; i++ {
		if i > keptFrom {
			b.WriteByte('\n')
		}
		b.WriteString(blocks[i])
	}
	if dropped > 0 {
		b.WriteByte('\n')
		fmt.Fprintf(&b, "%d older messages left out; aw mail has them.\n", dropped)
	}
	return foldMailHeader + "\n\n" + b.String(), ids[keptFrom:]
}

// foldedIDs is the list of message IDs folded into a task's Loops, from .aw/state/loops.
func (d *Dispatcher) foldedIDs(id string) []string {
	raw, err := os.ReadFile(filepath.Join(d.Home, "state", "loops", "mail-"+id+".json"))
	if err != nil {
		return nil
	}
	var out []string
	_ = json.Unmarshal(raw, &out)
	return out
}

// rememberFolded writes the cumulative list of message IDs folded into a task's Loops to
// .aw/state/loops/mail-<task>.json (D156), keeping the union of what's already there and the new.
func (d *Dispatcher) rememberFolded(id string, newIDs []string) error {
	kept := map[string]bool{}
	for _, x := range d.foldedIDs(id) {
		kept[x] = true
	}
	var out []string
	for x := range kept {
		out = append(out, x)
	}
	for _, x := range newIDs {
		if !kept[x] {
			kept[x] = true
			out = append(out, x)
		}
	}
	sort.Strings(out)
	raw, err := json.Marshal(out)
	if err != nil {
		return err
	}
	path := filepath.Join(d.Home, "state", "loops", "mail-"+id+".json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o644)
}

// dispatch creates a task's Loop. carry: the task comes from a local harness, and its Loop
// starts from the local branch its work is on (D137).
func (d *Dispatcher) dispatch(a config.Agent, t *task.Task, name string, carry bool) error {
	return d.dispatchSteps(a, t, name, carry, 0)
}

// dispatchSteps is dispatch with spec.loop.maxSteps set to steps (D172); 0 keeps the template's.
func (d *Dispatcher) dispatchSteps(a config.Agent, t *task.Task, name string, carry bool, steps int) error {
	x := d.Config.Coxswain
	if err := coxswain.ValidName(name); err != nil {
		return err
	}
	if _, err := d.template(a); err != nil {
		return err
	}
	integ := d.Config.Settings.IntegrationBranch
	goal, checks := splitChecks(t.Body)
	base := t.Branch // D119: a fork builds on the delivered branch
	if carry {
		goal = strings.TrimSpace(goal) + "\n\n" + a.Name + " started this task on a local harness, and its work so far is on the " +
			"branch you start from (its commits say what's done). Continue from there; don't start over."
	}
	if t.State == task.ChangesRequested && base != "" {
		if fb := d.feedback(a.Name, t.ID); fb != "" {
			goal = strings.TrimSpace(goal) + "\n\nReview feedback to address:\n\n" + fb
		}
	}
	var conflicts []string
	if !carry && t.State == task.ChangesRequested && base != "" {
		ref, files, err := d.withMain(a, t)
		if err != nil {
			return err
		}
		if len(files) > 0 {
			base, conflicts = ref, files
			goal = strings.TrimSpace(goal) + fmt.Sprintf("\n\n%s has moved on and conflicts with this task's work. The branch you start from has it merged in already, "+
				"so don't merge or rebase: git's conflict markers are in the files below. Resolve every one so that both sides' work is kept, "+
				"look at the rest of those files, and leave no marker. Then see to the feedback above.\n  %s", integ, strings.Join(files, "\n  "))
		}
	}
	fresh := carry || t.State != task.ChangesRequested || base == "" // D156: built from the integration branch
	var folded []string
	if d.FoldMail {
		if fm, ids := d.foldMail(a.Name, t, fresh); fm != "" {
			goal = strings.TrimSpace(goal) + "\n\n" + fm
			folded = ids
		}
	}
	if carry || t.State != task.ChangesRequested || base == "" {
		ref := integ
		if carry {
			ref = "refs/heads/" + t.Branch
		}
		head, err := runGit(d.Root, "rev-parse", "--verify", ref+"^{commit}")
		if err != nil {
			if carry {
				return fmt.Errorf("carrying %s over to coxswain: its branch %s: %w", t.ID, t.Branch, err)
			}
			return err
		}
		base = "aw/" + a.Name + "/" + t.ID + "-base"
		if _, err := runGit(d.Root, "push", "-q", "--force", x.GitRemote, head+":refs/heads/"+base); err != nil {
			return err
		}
	}
	err := d.createLoop(a, t, name, func(m map[string]any) {
		set(m, strings.TrimSpace(t.ID+": "+t.Title+"\n\n"+goal), "spec", "goal")
		set(m, base, "spec", "workspace", "ref")
		set(m, "PullRequest", "spec", "delivery", "mode")
		set(m, integ, "spec", "delivery", "baseBranch")
		set(m, "aw/"+a.Name+"/", "spec", "delivery", "branchPrefix")
		set(m, "Manual", "spec", "approval", "mode")
		if len(checks) > 0 {
			set(m, checks, "spec", "verify", "acceptanceChecks")
		}
		if len(conflicts) > 0 {
			set(m, append(acceptanceChecks(m), noMarkers(conflicts)), "spec", "verify", "acceptanceChecks")
		}
		if steps > 0 {
			set(m, steps, "spec", "loop", "maxSteps")
		}
	})
	if err != nil {
		return err // D156: a failed create leaves the mail unread
	}
	if len(folded) > 0 { // D156: the Loop is created, so the folded mail is read and remembered
		var errs []error
		for _, id := range folded {
			if _, err := d.Mail.Read(a.Name, id); err != nil {
				errs = append(errs, err)
			}
		}
		if err := d.rememberFolded(t.ID, folded); err != nil {
			errs = append(errs, err)
		}
		if err := errors.Join(errs...); err != nil {
			return fmt.Errorf("Loop %s created, but recording its folded mail: %w", name, err)
		}
	}
	return nil
}

// withMain is the base for t's next round when its branch conflicts with the integration branch (D267),
// with the files that do; none when it doesn't. A Loop delivers plain commits on its base, so it can't
// merge: aw makes the merge commit, with the conflict markers in it, for the Loop to resolve on top.
func (d *Dispatcher) withMain(a config.Agent, t *task.Task) (ref string, files []string, err error) {
	integ := d.Config.Settings.IntegrationBranch
	head, err := runGit(d.Root, "rev-parse", "--verify", "refs/heads/"+integ+"^{commit}")
	if err != nil {
		return "", nil, err
	}
	tip, err := runGit(d.Root, "rev-parse", "--verify", "refs/heads/"+t.Branch+"^{commit}")
	if err != nil {
		return "", nil, nil // not here: aw merge says so
	}
	var stderr strings.Builder
	cmd := exec.Command("git", "-C", d.Root, "merge-tree", "--write-tree", "--name-only", "--no-messages", tip, head)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err == nil {
		return "", nil, nil
	}
	if e := (*exec.ExitError)(nil); !errors.As(err, &e) || e.ExitCode() != 1 { // 1: conflicts
		return "", nil, fmt.Errorf("trying %s with %s: %w: %s", t.Branch, integ, err, strings.TrimSpace(stderr.String()))
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if files = lines[1:]; len(files) == 0 {
		return "", nil, fmt.Errorf("trying %s with %s: git names no file", t.Branch, integ)
	}
	commit, err := runGit(d.Root, "commit-tree", lines[0], "-p", tip, "-p", head, "-m",
		fmt.Sprintf("Merge %s into %s, conflicts to resolve", integ, t.ID))
	if err != nil {
		return "", nil, err
	}
	ref = "aw/" + a.Name + "/" + t.ID + "-base"
	if _, err := runGit(d.Root, "push", "-q", "--force", d.Config.Coxswain.GitRemote, commit+":refs/heads/"+ref); err != nil {
		return "", nil, err
	}
	return ref, files, nil
}

// noMarkers is a check that fails while a file has a conflict marker.
func noMarkers(files []string) string {
	q := make([]string, len(files))
	for i, f := range files {
		q[i] = "'" + strings.ReplaceAll(f, "'", `'\''`) + "'"
	}
	return "! grep -nE '^(<<<<<<<|>>>>>>>) ' -- " + strings.Join(q, " ")
}

// acceptanceChecks are the checks in a Loop's manifest.
func acceptanceChecks(m map[string]any) []string {
	spec, _ := m["spec"].(map[string]any)
	verify, _ := spec["verify"].(map[string]any)
	switch cs := verify["acceptanceChecks"].(type) {
	case []string:
		return slices.Clone(cs)
	case []any:
		var out []string
		for _, c := range cs {
			out = append(out, fmt.Sprint(c))
		}
		return out
	}
	return nil
}

// conflictRounds is how many rounds t needed because the integration branch had moved on, which says
// nothing about the work: they come on top of max_rounds, at most as many again (D267).
func conflictRounds(t *task.Task, limit int) (n int) {
	for _, e := range t.History {
		if e.From == task.Approved && e.To == task.ChangesRequested && strings.Contains(e.Note, "merge conflict with") {
			n++
		}
	}
	return min(n, limit)
}

// template reads the agent's Loop template, .aw/loops/<template>.yaml.
func (d *Dispatcher) template(a config.Agent) (map[string]any, error) {
	rel := filepath.Join(".aw", "loops", a.Template+".yaml")
	raw, err := os.ReadFile(filepath.Join(d.Home, "loops", a.Template+".yaml"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("no Loop template %s: write one (`aw loop template > %s` prints a starter to edit)", rel, rel)
	} else if err != nil {
		return nil, err
	}
	m := map[string]any{}
	if err := yaml.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", rel, err)
	}
	return m, nil
}

// createLoop creates Loop name for the agent's task from its template, with the project's
// metadata, repo and git secret, and what spec sets; it records the manifest in
// .aw/state/loops, which counts the round (D126).
func (d *Dispatcher) createLoop(a config.Agent, t *task.Task, name string, spec func(map[string]any)) error {
	x := d.Config.Coxswain
	if err := coxswain.ValidName(name); err != nil {
		return err
	}
	m, err := d.template(a)
	if err != nil {
		return err
	}
	set(m, "coxswain.wattu.com/v1alpha1", "apiVersion")
	set(m, "Loop", "kind")
	set(m, name, "metadata", "name")
	set(m, x.Namespaces[0], "metadata", "namespace")
	set(m, d.Project, "metadata", "labels", ProjectLabel)
	set(m, t.ID, "metadata", "labels", TaskLabel)
	set(m, a.Name, "metadata", "labels", coxswain.AgentLabel)
	set(m, x.Repo, "spec", "workspace", "repo")
	if x.GitSecret != "" {
		set(m, x.GitSecret, "spec", "workspace", "gitCredentialSecret")
	}
	spec(m)
	js, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(d.Home, "state", "loops", name+".json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, js, 0o644); err != nil {
		return err
	}
	if _, err := d.Client.Create(x.Namespaces[0], path); err != nil {
		os.Remove(path) // D126: the record says a round ran; this one didn't
		return fmt.Errorf("creating Loop %s: %w", name, err)
	}
	return nil
}

// set puts v at path in m, making maps on the way and replacing anything that isn't one.
func set(m map[string]any, v any, path ...string) {
	for _, p := range path[:len(path)-1] {
		next, ok := m[p].(map[string]any)
		if !ok {
			next = map[string]any{}
			m[p] = next
		}
		m = next
	}
	m[path[len(path)-1]] = v
}

var checksBlock = regexp.MustCompile("(?s)```checks[ \t]*\n(.*?)```[ \t]*\n?")

// HasChecks reports whether a task's body has a checks block with a command in it.
func HasChecks(body string) bool {
	_, checks := splitChecks(body)
	return len(checks) > 0
}

// splitChecks takes the ```checks block (one command a line) out of a task body.
func splitChecks(body string) (string, []string) {
	m := checksBlock.FindStringSubmatch(body)
	if m == nil {
		return body, nil
	}
	var checks []string
	for _, l := range strings.Split(m[1], "\n") {
		if l = strings.TrimSpace(l); l != "" {
			checks = append(checks, l)
		}
	}
	return checksBlock.ReplaceAllString(body, ""), checks
}

func runGit(dir string, args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %s", args[0], strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}
