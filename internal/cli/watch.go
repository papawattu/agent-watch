package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"agent-watch/internal/agent"
	"agent-watch/internal/auto"
	"agent-watch/internal/capacity"
	"agent-watch/internal/cleanup"
	"agent-watch/internal/config"
	"agent-watch/internal/coxswain"
	"agent-watch/internal/remote"
	"agent-watch/internal/runtime"
	"agent-watch/internal/usage"
	"agent-watch/internal/watch"
)

func (p *project) watcher(d Deps) *watch.Watcher {
	s := p.Config.Settings
	w := &watch.Watcher{
		Manager:      p.Manager,
		Tmux:         p.Tmux,
		Store:        p.Store,
		StateFile:    p.watcherState(),
		Now:          d.Now,
		Nudge:        s.Nudge,
		Violations:   p.Manager.WriteViolations,
		ReportTo:     p.holders("task.manage"),
		Tasks:        p.Tasks.List,
		IdleAfter:    s.IdleAfter.D,
		RemindAfter:  s.RemindAfter.D,
		MaxReminders: s.MaxReminders,
		BusyStall:    s.BusyStall.D,
		StallCheck:   s.StallCheck.D,
		WaitingAlert: s.WaitingAlert.D,
		TaskStale:    s.TaskStale.D,
		NudgeDelay:   s.NudgeDelay.D,
		WakeLog:      p.wakeLog(),
		SyncQA:       p.Manager.SyncQA,
		Pushed:       p.settlePushed,
		Usage:        p.usageFeed(d),
		DailyBudget:  s.DailyBudget,
		BurnAlert:    s.BurnAlert,
		BurnFor:      s.BurnFor.D,
	}
	if s.NudgeSkip != nil { // D204
		w.NudgeSkip = *s.NudgeSkip
	}
	if s.ContextHandoff != nil && *s.ContextHandoff > 0 { // D131
		w.ContextHandoff, w.HandoffWait = *s.ContextHandoff, s.HandoffWait.D
		w.ContextWindow = func(name string) int64 {
			e, err := p.Manager.Effective(name)
			if err != nil {
				return 0
			}
			return contextWindow(e, p.Config.ContextWindows, p.Manager.PiHome)
		}
	}
	w.Groups, w.LoopEndpoint = p.Cluster.Groups, p.Cluster.Loops.Endpoint // D161
	w.Gates = p.gates()                                                   // D180
	if g := p.Config.Groom; p.groomOn() {                                 // D205: ask for work when the board runs dry
		w.RefillMin, w.RefillAfter, w.RefillRemind, w.RefillEscalate = p.refillMin(), g.RefillAfter.D, g.RefillRemind.D, g.Escalate.D
	}
	if len(p.Cluster.Groups) > 0 || len(p.Cluster.Endpoints) > 0 { // D162: capacity is shared
		w.OtherBusy = p.others
	}
	for name, ep := range p.Cluster.Endpoints {
		if ep.Slots != nil {
			if w.EndpointSlots == nil {
				w.EndpointSlots = map[string]int{}
			}
			w.EndpointSlots[name] = *ep.Slots
		}
	}
	if p.Config.AutoOn() { // D177: Loop event mail to the managers
		w.LoopMailTo = p.holders("task.manage")
	}
	if p.summaryOn() { // D198: the daily summary (D177's digest); D192: or with [schedule.summary]
		w.Summary, w.SummaryAt, w.Decide = true, p.Config.Schedule.SummaryTime(), p.decide(d)
		if p.Cluster.Loops.TokensPerDay > 0 && p.stateDir != "" {
			path := filepath.Join(p.stateDir, "loop-tokens.json")
			w.DayTokens = func(day time.Time) (int64, error) { return capacity.SpentToday(path, day) }
		}
	}
	if p.cleanupOn() && w.Summary { // D200: the cleanup job's totals in the summary
		state := filepath.Join(p.Home, "state")
		w.CleanupLine = func(since time.Time) string { return cleanup.Line(state, since) }
	}
	if w.Summary { // D219: the self-review's, also when the job is off and one was asked for by hand
		w.ReviewLine = p.reviewLine
	}
	if p.healthOn() && w.Summary { // D201: the health job's last run in the summary
		w.HealthLine = p.healthLine
	}
	if len(p.Config.Schedule.Jobs) > 0 || w.Summary || p.cleanupOn() || p.healthOn() || p.groomOn() || p.lessonsOn() || p.reviewOn() { // D192; D200-D203, D219: built-in jobs
		w.Schedule = p.jobs(d)
	}
	if p.Config.Auto.Push == "rules" { // D262
		w.Push = p.pusher(d.Now)
	}
	if p.Config.Auto.Assign == "rules" { // D261
		w.Assign = p.assignReady
	}
	if line := p.Config.Auto.AfterAccept; line != "" { // D176
		w.AfterAccept = func() (string, error) { return p.runHook(p.Root, line) }
	}
	if cx, err := d.cox(p); err == nil { // D101
		w.Loops, w.LoopAlerts, w.LoopPoll = cx.List, p.Config.Coxswain.Alert, p.Config.Coxswain.Poll.D
		w.Approve, w.ApproveWait = p.Config.Auto.Approve, p.Config.Auto.ApproveWait.D // D170
		w.CheckPlan = func(l coxswain.Loop) (string, string, error) { return p.checkPlan(cx, l) }
		if w.Approve == "rules" { // D262
			w.CheckPlan = func(l coxswain.Loop) (string, string, error) {
				if why := p.notOurs(l); why != "" {
					return why, "", nil
				}
				stop, note, err := p.checkPlan(cx, l)
				if err == nil && strings.HasPrefix(stop, auto.Spent) { // no matter for a person: it waits for the next day
					return "", "", errors.New(stop)
				}
				return stop, note, err
			}
			w.ApproveLoop = func(l coxswain.Loop) error {
				_, err := cx.Cox(l.Namespace, "approve", l.Name)
				return err
			}
		}
		if p.Cluster.Loops.Endpoint != "" { // D161: every project's Loops count on the model
			every := *cx
			every.Selector = ""
			w.AllLoops = every.List
		}
		if p.hasRemote() {
			disp := p.dispatcher(cx, d.Now)
			w.FoldMail = p.Config.Coxswain.FoldMail // D156: the watcher bounces remote-agent mail per fold_mail
			w.Remote = func(ls []coxswain.Loop) watch.RemoteResult {
				r := disp.Pass(ls)
				return watch.RemoteResult{Dispatched: r.Dispatched, Moved: r.Moved, Deleted: r.Deleted, Redelivered: r.Redelivered,
					Branches: r.Branches, Resumed: r.Resumed, Retried: r.Retried, Waiting: r.Waiting, Problems: r.Problems}
			}
		}
	}
	return w
}

// usageFeed reads the team's turns for the watcher's budget and burn checks, incrementally
// across ticks. It's nil when neither check is on, so the watcher reads no transcripts.
func (p *project) usageFeed(d Deps) func() ([]usage.Turn, error) {
	s := p.Config.Settings
	if s.DailyBudget <= 0 && s.BurnAlert <= 0 && (s.ContextHandoff == nil || *s.ContextHandoff <= 0) && !p.Config.WarmerOn() {
		return nil
	}
	r := &usage.Reader{Prices: p.Config.Prices}
	return func() ([]usage.Turn, error) { return p.turns(d.claudeHome(), r) }
}

func (p *project) watcherState() string { return filepath.Join(p.Home, "state", "watcher.json") }

// alertText is an agent's current watcher alert, such as "stalled 25m", or "" (D53).
func (p *project) alertText(alerts map[string]watch.Alert, name string, now time.Time) string {
	a, ok := alerts[name]
	if !ok {
		return ""
	}
	return a.Kind + " " + watch.Ago(now.Sub(a.Since))
}

// watcherCommand is what `aw up` runs in the aw-watcher session.
func watcherCommand(d Deps) string {
	return runtime.ShellQuote(d.AwBin) + " watch"
}

func printReport(w io.Writer, r watch.Report) {
	for _, e := range r.LoopEvents {
		fmt.Fprintf(w, "mailed human: %s\n", e)
	}
	for _, x := range r.Assigned { // D261
		id, name, _ := strings.Cut(x, " ")
		fmt.Fprintf(w, "assigned %s to %s\n", id, name)
	}
	if r.AssignErr != "" {
		fmt.Fprintf(w, "couldn't assign ready tasks: %s\n", r.AssignErr)
	}
	for _, x := range r.PlansApproved { // D262
		fmt.Fprintf(w, "approved the plan of %s by rules\n", x)
	}
	if r.ApproveErr != "" {
		fmt.Fprintf(w, "couldn't decide on a plan: %s\n", r.ApproveErr)
	}
	if r.PushedBranch != "" {
		fmt.Fprintf(w, "%s\n", r.PushedBranch)
	}
	if r.PushFailed != "" {
		fmt.Fprintf(w, "couldn't push: %s\n", r.PushFailed)
	}
	for _, x := range r.Dispatched {
		id, loop, _ := strings.Cut(x, " ")
		fmt.Fprintf(w, "dispatched %s to %s\n", id, loop)
	}
	for _, x := range r.RemoteMoved {
		id, kind, _ := strings.Cut(x, " ")
		fmt.Fprintf(w, "%s: %s (from its coxswain Loop)\n", id, kind)
	}
	for _, id := range sortedKeys(r.NotDispatched) {
		if name, ok := strings.CutPrefix(id, "loop "); ok {
			fmt.Fprintf(w, "couldn't delete old Loop %s: %s\n", name, r.NotDispatched[id])
			continue
		}
		if id == "branches" {
			fmt.Fprintf(w, "couldn't clean up finished tasks' branches: %s\n", r.NotDispatched[id])
			continue
		}
		if id == "restarts" {
			fmt.Fprintf(w, "couldn't read remote agents' restarts: %s\n", r.NotDispatched[id])
			continue
		}
		if id == "cluster" { // D159
			fmt.Fprintf(w, "couldn't count the cluster's Loops: %s\n", r.NotDispatched[id])
			continue
		}
		if id == "turns" { // D168
			fmt.Fprintf(w, "couldn't take turns with the other projects: %s\n", r.NotDispatched[id])
			continue
		}
		if tid, ok := strings.CutPrefix(id, "merge "); ok { // D174
			fmt.Fprintf(w, "%s not merged automatically: %s\n", tid, r.NotDispatched[id])
			continue
		}
		if id == "budget" { // D166
			fmt.Fprintf(w, "no Loop starts: %s\n", r.NotDispatched[id])
			continue
		}
		fmt.Fprintf(w, "not dispatched %s: %s\n", id, r.NotDispatched[id])
	}
	for _, x := range r.Redelivered {
		id, loop, _ := strings.Cut(x, " ")
		fmt.Fprintf(w, "%s: re-ran the failed delivery of Loop %s\n", id, loop)
	}
	for _, name := range r.LoopsDeleted {
		fmt.Fprintf(w, "deleted old Loop %s\n", name)
	}
	for _, x := range r.Resumed {
		id, loop, _ := strings.Cut(x, " ")
		fmt.Fprintf(w, "%s: resumed its paused Loop %s\n", id, loop)
	}
	for _, id := range sortedKeys(r.Waiting) { // D159
		fmt.Fprintf(w, "%s waits for a Loop slot: %s\n", id, r.Waiting[id])
	}
	for _, a := range slices.Sorted(maps.Keys(r.Heartbeats)) { // D249
		fmt.Fprintf(w, "sent %s a cache heartbeat (%d in a row)\n", a, r.Heartbeats[a])
	}
	for _, a := range sortedKeys(r.Unsent) { // D251
		fmt.Fprintf(w, "a line stays in %s's input (manager notified): %s\n", a, r.Unsent[a])
	}
	for _, a := range sortedKeys(r.CantWarm) {
		fmt.Fprintf(w, "no cache heartbeats for %s (human notified): %s\n", a, r.CantWarm[a])
	}
	for _, a := range sortedKeys(r.Held) {
		fmt.Fprintf(w, "holding %s's nudge: %s\n", a, r.Held[a])
	}
	for _, x := range r.Retried {
		f := strings.Fields(x)
		if len(f) == 3 {
			fmt.Fprintf(w, "%s: retried after an infrastructure failure (%s), as Loop %s\n", f[0], f[2], f[1])
		}
	}
	for _, b := range r.BranchesDeleted {
		fmt.Fprintf(w, "deleted finished task's branch %s\n", b)
	}
	if r.LoopsDown != "" {
		fmt.Fprintf(w, "coxswain unreachable: %s\n", r.LoopsDown)
	}
	if r.AfterAccept != "" {
		fmt.Fprintln(w, r.AfterAccept)
	}
	for _, x := range r.Pushed {
		fmt.Fprintln(w, x)
	}
	if r.PushErr != "" {
		fmt.Fprintf(w, "looking for pushed merges: %s\n", r.PushErr)
	}
	for _, a := range sortedKeys(r.Synced) {
		if v := r.Synced[a]; strings.HasPrefix(v, "skipped: ") {
			fmt.Fprintf(w, "not syncing %s's worktree: %s\n", a, strings.TrimPrefix(v, "skipped: "))
		} else {
			fmt.Fprintf(w, "synced %s's worktree to %.10s\n", a, v)
		}
	}
	for _, a := range r.Scheduled {
		fmt.Fprintf(w, "crashed: will restart %s after backoff\n", a)
	}
	for _, a := range r.Restarted {
		fmt.Fprintf(w, "restarted %s\n", a)
	}
	for _, a := range r.Failed {
		fmt.Fprintf(w, "FAILED %s: crashed too often, stopped restarting it (human notified)\n", a)
	}
	names := make([]string, 0, len(r.Nudged))
	for a := range r.Nudged {
		names = append(names, a)
	}
	sort.Strings(names)
	for _, a := range names {
		fmt.Fprintf(w, "nudged %s (%d new)\n", a, r.Nudged[a])
	}
	for _, a := range sortedKeys(r.Kicked) {
		fmt.Fprintf(w, "kicked off %s (%s)\n", a, r.Kicked[a])
	}
	for _, a := range sortedKeys(r.Worked) {
		fmt.Fprintf(w, "work nudge %s: %s\n", a, r.Worked[a])
	}
	for _, e := range r.Escalated {
		fmt.Fprintf(w, "escalated %s (no move after its reminders)\n", e)
	}
	for _, a := range sortedKeys(r.Alerted) {
		fmt.Fprintf(w, "ALERT %s: %s (human notified)\n", a, r.Alerted[a])
	}
	if len(r.Free) > 0 { // D235
		fmt.Fprintf(w, "free: %s (told whoever assigns tasks)\n", strings.Join(r.Free, ", "))
	}
	if len(r.WaitOver) > 0 { // D238
		fmt.Fprintf(w, "no longer waiting: %s (told whoever assigns tasks)\n", strings.Join(r.WaitOver, ", "))
	}
	for _, t := range r.Stale {
		fmt.Fprintf(w, "stale task %s reported\n", t)
	}
	if r.Budget != "" {
		fmt.Fprintf(w, "BUDGET %s (human notified)\n", r.Budget)
	}
	for _, a := range sortedKeys(r.Handoff) { // D131
		switch v := r.Handoff[a]; {
		case v == "asked for switch": // D136
			fmt.Fprintf(w, "switch: asked %s for a hand-off before its harness switch\n", a)
		case v == "switched":
			fmt.Fprintf(w, "switch: moved %s to its new harness after its hand-off\n", a)
		case strings.HasPrefix(v, "asked "):
			fmt.Fprintf(w, "context: asked %s for a hand-off (%s full)\n", a, strings.TrimPrefix(v, "asked "))
		case v == "restarted":
			fmt.Fprintf(w, "context: restarted %s with a fresh context\n", a)
		case v == "late":
			fmt.Fprintf(w, "context: %s hasn't written its hand-off (human notified)\n", a)
		}
	}
	for _, a := range r.Burning {
		fmt.Fprintf(w, "BURNING %s (human notified)\n", a)
	}
	if r.State != "" { // D132
		fmt.Fprintf(w, "state: %s\n", r.State)
	}
	if r.WakeLogErr != "" {
		fmt.Fprintf(w, "wake log: %s\n", r.WakeLogErr)
	}
	for _, j := range r.JobsStarted { // D192
		fmt.Fprintf(w, "schedule: started %s\n", j)
	}
	for _, j := range r.JobsFinished {
		fmt.Fprintf(w, "schedule: %s\n", j)
	}
	if r.ScheduleErr != "" {
		fmt.Fprintf(w, "schedule: %s\n", r.ScheduleErr)
	}
}

// refillMin is how many open tasks with builder work keep the board from being dry (D205):
// [groom] refill, else the team's builder capacity: each local builder, plus each remote
// builder's [coxswain] max_loops.
func (p *project) refillMin() int {
	if r := p.Config.Groom.Refill; r != nil {
		return *r
	}
	n := 0
	for _, b := range p.builders() {
		n += b.Room
	}
	return n
}

// claude1M are the models Claude Code runs with a 1M window without the [1m] suffix (D225), read
// 2026-12-28. The IDs and windows are from https://platform.claude.com/docs/en/models/overview (and
// each model's own page), and which have it by default is from "Extended context" in
// https://code.claude.com/docs/en/model-config: Opus 4.6 and Sonnet 4.6 have 1M on the API, but in
// Claude Code only with [1m], so they aren't here. Any other model is taken to have 200k.
var claude1M = map[string]bool{
	"claude-fable-5-2":  true,
	"claude-fable-5-1":  true,
	"claude-fable-5":    true,
	"claude-opus-5-6":   true,
	"claude-opus-5-5":   true,
	"claude-opus-5":     true,
	"claude-opus-4-8":   true,
	"claude-opus-4-7":   true,
	"claude-sonnet-5-6": true,
	"claude-sonnet-5-5": true,
	"claude-sonnet-5":   true,
	"claude-haiku-5-5":  true,
}

// contextWindow is a model's context window in tokens, 0 = unknown (D131).
func contextWindow(e agent.Effective, overrides map[string]int64, piHome string) int64 {
	if n, ok := overrides[e.Model]; ok {
		return n
	}
	switch e.Runtime {
	case "claude-code":
		if strings.HasSuffix(e.Model, "[1m]") || claude1M[e.Model] {
			return 1_000_000
		}
		return 200_000
	case "pi": // provider/id, from the models.json pi itself reads
		provider, id, ok := strings.Cut(e.Model, "/")
		if !ok {
			return 0
		}
		raw, err := os.ReadFile(filepath.Join(piHome, "models.json"))
		if err != nil {
			return 0
		}
		var mj struct {
			Providers map[string]struct {
				Models []struct {
					ID            string `json:"id"`
					ContextWindow int64  `json:"contextWindow"`
				} `json:"models"`
			} `json:"providers"`
		}
		if json.Unmarshal(raw, &mj) != nil {
			return 0
		}
		for _, m := range mj.Providers[provider].Models {
			if m.ID == id {
				return m.ContextWindow
			}
		}
	}
	return 0
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func watchCmd(d Deps) *cobra.Command {
	var once bool
	var interval time.Duration
	c := &cobra.Command{
		Use:   "watch",
		Short: "Supervise the team: restart crashed agents, nudge idle agents about new mail",
		Long:  "Runs in the aw-watcher tmux session (started by `aw up`). Use --once for a single pass.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			lock, err := watch.TakeLock(watchLockPath(p.Home)) // D132: one watcher per project
			if err != nil {
				return err
			}
			defer lock.Unlock()
			w := p.watcher(d)
			out := cmd.OutOrStdout()
			for {
				r, err := w.Tick()
				printReport(out, r)
				if err != nil {
					if once {
						return err
					}
					fmt.Fprintf(cmd.ErrOrStderr(), "watch: %v\n", err)
				}
				if once {
					if w.Schedule != nil { // D192: let what this pass started finish, and record it
						w.Schedule.Wait()
						_, done, err := w.Schedule.Tick()
						printReport(out, watch.Report{JobsFinished: done})
						return err
					}
					return nil
				}
				time.Sleep(interval)
			}
		},
	}
	c.Flags().BoolVar(&once, "once", false, "run one pass and exit")
	c.Flags().DurationVar(&interval, "interval", 2*time.Second, "time between passes")
	return c
}

// dispatcher drives remote agents' Loops: the watcher's and aw loop purge's (D109, D126).
func (p *project) dispatcher(cx *coxswain.Client, now func() time.Time) *remote.Dispatcher {
	return &remote.Dispatcher{Config: p.Config, Root: p.Root, Home: p.Home, Project: p.Config.Settings.Project,
		Tasks: p.Tasks, Mail: p.Store, ReportTo: p.holders("task.manage"), Client: cx,
		Keep: p.Config.Coxswain.LoopRetention.D, Stall: p.Config.Coxswain.LoopStall.D,
		MaxRestarts: p.Config.Coxswain.MaxRestarts, FoldMail: p.foldMail(), Now: now,
		MaxActive: p.Cluster.Loops.MaxActive, AllLoops: allLoops(p.Cluster, cx),
		Model: p.modelLedger(), ModelEndpoint: p.Cluster.Loops.Endpoint,
		TokensPerDay: p.Cluster.Loops.TokensPerDay, Spent: p.spent(now), Turns: p.loopTurns(now),
		Merge: p.autoMerge}
}

// loopTurns is the record every project shares to take turns at the shared limits (D168); nil
// without any shared limit, or with nowhere to keep it.
func (p *project) loopTurns(now func() time.Time) *capacity.Turns {
	l := p.Cluster.Loops
	if l.MaxActive <= 0 && l.Endpoint == "" && l.TokensPerDay <= 0 || p.stateDir == "" {
		return nil
	}
	if now == nil {
		now = time.Now
	}
	return &capacity.Turns{Path: filepath.Join(p.stateDir, "loop-turns.json"), Now: now}
}

// spent records and sums today's Loop tokens in a file every project shares, under the state
// dir (D166); nil without tokens_per_day, or with nowhere to keep the record.
func (p *project) spent(now func() time.Time) func([]coxswain.Loop) (int64, error) {
	if p.Cluster.Loops.TokensPerDay <= 0 || p.stateDir == "" {
		return nil
	}
	if now == nil {
		now = time.Now
	}
	path := filepath.Join(p.stateDir, "loop-tokens.json")
	return func(all []coxswain.Loop) (int64, error) { return capacity.Spend(path, all, now()) }
}

// modelLedger counts every project's busy local agents on their endpoints, with the slots and
// groups this project knows, for the dispatcher's model gate (D164); nil without a Loop endpoint.
func (p *project) modelLedger() func() *capacity.Ledger {
	if p.Cluster.Loops.Endpoint == "" {
		return nil
	}
	return func() *capacity.Ledger {
		slots := map[string]int{}
		if eps, err := p.Manager.Endpoints(); err == nil {
			for _, ep := range eps {
				slots[ep.Name] = ep.Slots
			}
		}
		for name, ep := range p.Config.Endpoints {
			if ep.Slots != nil {
				slots[name] = *ep.Slots
			}
		}
		for name, ep := range p.Cluster.Endpoints {
			if ep.Slots != nil {
				slots[name] = *ep.Slots
			}
		}
		l := capacity.New(slots, p.Cluster.Groups)
		l.Gates = p.gates() // D180
		for ep, n := range p.busy() {
			l.Add(ep, n)
		}
		for ep, n := range p.urgent() {
			l.Reserve(ep, n)
		}
		if p.others != nil {
			for ep, n := range p.others() {
				l.Add(ep, n)
			}
		}
		return l
	}
}

// allLoops lists every Loop in the project's namespaces, whatever its project, for counting
// against the cluster's max_active (D159) and on the model (D164); nil when there's neither
// limit or no cluster to ask.
func allLoops(c *config.Cluster, cx *coxswain.Client) func() ([]coxswain.Loop, error) {
	if c.Loops.MaxActive <= 0 && c.Loops.Endpoint == "" && c.Loops.TokensPerDay <= 0 || cx == nil {
		return nil
	}
	every := *cx
	every.Selector = ""
	return every.List
}

// foldMail reports whether a remote agent's unread mail goes into its next Loop's goal (D156).
func (p *project) foldMail() bool {
	return p.Config.Coxswain == nil || p.Config.Coxswain.FoldMail == nil || *p.Config.Coxswain.FoldMail
}

// hasRemote reports whether any agent runs on coxswain.
func (p *project) hasRemote() bool {
	for _, a := range p.Config.Agents {
		if a.Remote() {
			return true
		}
	}
	return false
}
