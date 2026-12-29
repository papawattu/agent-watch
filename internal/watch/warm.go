package watch

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"agent-watch/internal/capacity"
	"agent-watch/internal/mail"
	"agent-watch/internal/task"
	"agent-watch/internal/tmux"
	"agent-watch/internal/usage"
)

// The cache warmer (D249): a provider forgets a prompt some time after its last use, and then the
// agent's next turn pays for its whole context again. A short line typed shortly before that keeps an
// idle agent's cache, when the agent is expected to work again soon.

// report takes in a new hook report and says since when it holds. The two a heartbeat brings, busy
// and idle, leave the idle clock where it was; any other is work, which ends the row of heartbeats.
func (as *agentState) report(status string, now time.Time) time.Time {
	if as.Beating && as.HandoffAsked == "" {
		switch status {
		case "busy":
			return now
		case "idle":
			as.Beating = false
			return as.BeatSince
		}
	}
	as.worked()
	return now
}

// worked ends the row of heartbeats.
func (as *agentState) worked() { as.Beats, as.Beating = 0, false }

// tookUp corrects report when the agent did more on a heartbeat than answer it, by the turns since: it
// used a tool, or went on.
func (w *Watcher) tookUp(name string, as *agentState) {
	if as.Beats == 0 || w.turnsErr != nil {
		return
	}
	n, tools, last := 0, 0, time.Time{}
	for i := len(w.turns) - 1; i >= 0 && w.turns[i].Time.After(as.BeatAt); i-- {
		if t := w.turns[i]; t.Agent == name && !t.Side {
			n, tools = n+1, tools+len(t.Tools)
			if t.Time.After(last) {
				last = t.Time
			}
		}
	}
	if n > 1 || tools > 0 {
		as.worked()
		if last.After(as.Since) {
			as.Since = last
		}
	}
}

// warm types a heartbeat into an idle agent whose prompt cache is about to run out. It comes last in
// a pass, when nothing else was typed or held back.
func (w *Watcher) warm(name string, as *agentState, tasks []*task.Task, now time.Time, r *Report) error {
	if w.eps == nil {
		return nil // the endpoints can't be read, nor so their settings
	}
	cfg := w.Manager.Config
	s := cfg.CacheWarmer(name, w.eps[name].Name)
	if !s.On {
		return nil
	}
	can, err := w.Manager.Warming(name)
	if err != nil {
		w.cantWarm(name, as, err.Error(), r)
		return nil
	}
	last, ok := usage.LastTurn(w.turns, name, as.KickedAt)
	if !ok || w.turnsErr != nil || last.Compacted {
		return nil
	}
	life := s.Life
	if life == 0 {
		life = last.CacheLife
	}
	if life == 0 {
		why := "no cache lifetime is known: its transcript doesn't say one, and no cache_life is set for " + orAgent(w.eps[name].Name)
		if w.eps[name].Local { // D252
			why += ". That is a local server, and those mostly drop a prompt when they need its room, not after a time: then a heartbeat is of no use, and on = false there is right"
		}
		w.cantWarm(name, as, why, r)
		return nil
	}
	margin := s.Margin(life)
	if margin >= life {
		w.cantWarm(name, as, fmt.Sprintf("its margin (%s) isn't shorter than its cache's lifetime (%s)", margin, life), r)
		return nil
	}
	real := last.CacheLife // the harness goes by the cache it has, not by a cache_life the human set
	if real == 0 {
		real = life
	}
	most := can.CompactsAt(real)
	if s.MaxContext != nil {
		most = *s.MaxContext
	}
	if most > 0 && s.MinContext >= most {
		w.cantWarm(name, as, fmt.Sprintf("its min_context (%d) isn't below its largest context (%d), which is where its harness summarizes an idle conversation unless max_context is set", s.MinContext, most), r)
		return nil
	}
	left, size := last.CacheUsed().Add(life).Sub(now), last.Tokens()
	switch {
	case left > margin || left <= 0: // too early; or too late, when it would only pay for the context
	case size < s.MinContext || most > 0 && size >= most:
	case as.Beats >= s.Beats(life):
	case !as.BeatAt.Before(last.Time): // one was typed since; it is on its way, or was lost
	case !as.Woken.Before(last.Time): // so is mail or a reminder, and its turn will use the cache
	case w.Nudge == "off" || w.Manager.HookStatus(name) != "idle" || as.KickLine != "" || as.HandoffAsked != "" || w.attached[name]:
	case cfg.Schedule.InQuiet(now) || !w.willWork(name, tasks):
	default:
		return w.sendBeat(name, as, can.Line, can.Draft, now, r)
	}
	return nil
}

func (w *Watcher) sendBeat(name string, as *agentState, line string, draft func(string) (typed, seen bool), now time.Time, r *Report) error {
	if _, full := w.full(name, capacity.Normal); full {
		return nil
	}
	sess := tmux.SessionName(name)
	screen, err := w.Tmux.Capture(sess, 0, true)
	if err != nil {
		return err
	}
	if typed, seen := draft(screen); typed || !seen {
		return nil
	}
	if err := w.Tmux.SendText(sess, oneLine(line, maxLine)); err != nil {
		return err
	}
	w.took(name, capacity.Normal)
	as.Beats++
	as.Beating, as.BeatAt, as.BeatSince = true, now, as.Since
	w.logWake(r, name, usage.Heartbeat, fmt.Sprint(as.Beats), "")
	r.Heartbeats[name] = as.Beats
	return nil
}

// willWork says whether an agent is expected to work again: an open task is its own, waits for its
// move or its review, or it manages the tasks. One that waits for something outside the team doesn't
// count.
func (w *Watcher) willWork(name string, tasks []*task.Task) bool {
	return slices.ContainsFunc(tasks, func(t *task.Task) bool {
		return t.Open() && t.Waiting() == "" &&
			(t.Owner == name || t.Reviewer == name || has(w.ReportTo, name) || has(w.movers(t), name))
	})
}

func orAgent(endpoint string) string {
	if endpoint == "" {
		return "the agent"
	}
	return "[endpoints." + endpoint + "]"
}

// cantWarm notes why an agent for which the warmer is on gets no heartbeats, when the human hasn't been
// told that yet.
func (w *Watcher) cantWarm(name string, as *agentState, why string, r *Report) {
	if !slices.Contains(as.CantWarm, why) {
		as.CantWarm = append(as.CantWarm, why)
		r.CantWarm[name] = why
	}
}

// tellCantWarm mails the human this pass's cantWarm.
func (w *Watcher) tellCantWarm(r *Report) error {
	if len(r.CantWarm) == 0 {
		return nil
	}
	names := make([]string, 0, len(r.CantWarm))
	for name := range r.CantWarm {
		names = append(names, name)
	}
	slices.Sort(names)
	var b strings.Builder
	b.WriteString("The cache warmer is on for these agents, but they get no heartbeats:\n\n")
	for _, name := range names {
		fmt.Fprintf(&b, "- %s: %s\n", name, r.CantWarm[name])
	}
	b.WriteString("\nChange it in aw.toml: cache_life in [endpoints.<name>] is how long the provider keeps a prompt, by its own documentation, " +
		"and [cache_warmer] has the rest. on = false in an endpoint's or agent's cache_warmer turns it off there. This is said once.\n")
	_, err := w.Store.Send(&mail.Message{From: mail.Watcher, To: []string{mail.Human}, Kind: "status",
		Subject: "no cache heartbeats for " + strings.Join(names, ", "), Body: b.String()})
	return err
}
