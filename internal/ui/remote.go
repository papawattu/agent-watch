package ui

import (
	"fmt"
	"strconv"
	"strings"

	"agent-watch/internal/coxswain"
	"agent-watch/internal/task"
	"agent-watch/internal/usage"

	tea "github.com/charmbracelet/bubbletea"
)

// A remote agent (D105) has no tmux session: its work happens in its Loops. Its pane (D138)
// shows its current Loop, its tasks, and the live tail of the Loop's logs, and takes the
// :loops keys for that Loop, so Enter on any agent lets you watch and steer it.

// remoteKeys are the :loops keys the remote pane passes to its Loop.
var remoteKeys = []string{"a", "x", "v", "D", "z", "d", "h", "l", "T", "Y", "o"}

func newRemotePane(agent string) *textView {
	keys := []hint{{"f", "Follow"}, {"a", "Approve"}, {"x", "Reject"}, {"v", "Plan"}, {"D", "Plan diff"},
		{"z", "Pause/Resume"}, {"d", "Describe"}, {"h", "History"}, {"l", "Logs"}, {"o", "PR"}}
	return &textView{remote: agent, crumbS: agent, follow: true, keys: append(keys, textKeys...)}
}

// openPane is Enter on an agent: its tmux pane, or for a remote agent its Loop.
func (a *App) openPane(agent string) tea.Cmd {
	for _, ag := range a.snap.Agents {
		if ag.Name == agent && ag.State == "remote" {
			return a.push(newRemotePane(agent))
		}
	}
	return a.push(newPane(agent))
}

func finishedPhase(p string) bool { return p == "Succeeded" || p == "Failed" }

// agentLoop is the Loop a remote agent works in now: its newest unfinished one, else its newest.
func agentLoop(loops []coxswain.Loop, agent string) (coxswain.Loop, bool) {
	var best coxswain.Loop
	found := false
	for _, l := range loops {
		if l.Labels[coxswain.AgentLabel] != agent {
			continue
		}
		better := !found ||
			(!finishedPhase(l.Phase) && finishedPhase(best.Phase)) ||
			(finishedPhase(l.Phase) == finishedPhase(best.Phase) && l.Created.After(best.Created))
		if better {
			best, found = l, true
		}
	}
	return best, found
}

// remoteHeader is everything the pane shows from the snapshot: the Loop's state and the
// agent's tasks. It runs on the UI goroutine; only the logs are fetched off it.
func remoteHeader(a *App, agent string) (lines []string, l coxswain.Loop, ok bool) {
	runtime := "coxswain"
	for _, ag := range a.snap.Agents {
		if ag.Name == agent && ag.Runtime != "" {
			runtime = ag.Runtime
		}
	}
	lines = append(lines, agent+": remote, on "+runtime+"; its tasks run as Loops")
	switch {
	case a.snap.Coxswain == "":
		lines = append(lines, "", "coxswain isn't configured for this project ([coxswain] in aw.toml)")
	case a.snap.LoopsErr != "":
		lines = append(lines, "", "coxswain unreachable: "+a.snap.LoopsErr)
	case a.snap.LoopsLoading:
		lines = append(lines, "", loadingLoops)
	}
	l, ok = agentLoop(a.snap.Loops, agent)
	if ok {
		lines = append(lines, "")
		field := func(k, v string) { lines = append(lines, fit(k, 10)+v) }
		loop := l.Name + " (" + l.Namespace + ")"
		if t := l.Labels["agent-watch/task"]; t != "" {
			loop += "   task " + strings.ToUpper(t)
		}
		field("Loop", loop)
		phase := l.PhaseLabel() + "   iteration " + strconv.Itoa(l.Iteration)
		if l.PlanAttempt > 1 {
			phase += "   plan attempt " + strconv.Itoa(l.PlanAttempt)
		}
		if l.Phase == "Failed" && l.FailedReason != "" {
			phase += "   (" + l.FailedReason + ")"
		}
		field("Phase", phase)
		if w := l.Waiting(); w != "" {
			if l.Phase == "AwaitingApproval" { // D140
				w = attnStyle.Render(" your approval ") + "  v reads the plan, a approves, x rejects"
			}
			field("Waiting", w)
		}
		use := usage.Human(int64(l.Tokens)) + " tokens"
		if l.Cost != "" {
			use += "   $" + l.Cost
		}
		if !l.Active.IsZero() {
			use += "   active " + age(a.now(), l.Active) + " ago"
		}
		field("Usage", use)
		if l.Judge != "" {
			field("Judge", l.Judge)
		}
		if l.Rejection != "" {
			field("Rejected", l.Rejection)
		}
		if l.Suspicious {
			field("Verify", "suspicious: checks passed without real work")
		}
		switch {
		case l.PR != "":
			field("PR", l.PR)
		case l.DeliveryFailed:
			field("Delivery", "failed (Y redelivers)")
		case l.Branch != "":
			field("Branch", l.Branch)
		}
	}
	var mine []*task.Task
	for _, t := range a.snap.Tasks {
		if t.Owner == agent && t.State != task.Closed && t.State != task.Accepted {
			mine = append(mine, t)
		}
	}
	if !ok && !a.snap.LoopsLoading {
		lines = append(lines, "", noLoop(agent, mine))
	}
	if len(mine) > 0 {
		lines = append(lines, "", "Tasks")
		for _, t := range mine {
			s := "  " + fit(t.ID, 6) + fit(t.State, 18) + t.Title
			lines = append(lines, s)
		}
	}
	return lines, l, ok
}

// noLoop says why a remote agent has no Loop.
func noLoop(agent string, mine []*task.Task) string {
	for _, t := range mine {
		if t.State == task.Assigned || t.State == task.InProgress || t.State == task.ChangesRequested {
			return "No Loop yet: " + t.ID + " waits for the watcher to dispatch it (next pass, or a free Loop slot)."
		}
	}
	if len(mine) == 0 {
		return "No Loop: " + agent + " has no open tasks. Assign it one and the watcher starts a Loop."
	}
	var where []string
	for _, t := range mine {
		where = append(where, t.ID+" is "+t.State)
	}
	return "No Loop: nothing needs work from " + agent + " now (" + strings.Join(where, ", ") +
		"). A Loop starts if a task comes back to it."
}

// remoteFetch builds the header now and fetches the live component's logs (or, once the Loop
// has finished or its pod is gone, its history) off the UI goroutine.
func remoteFetch(a *App, v *textView) tea.Cmd {
	head, l, ok := remoteHeader(a, v.remote)
	text := strings.Join(head, "\n")
	if !ok || a.snap.LoopsErr != "" {
		return func() tea.Msg { return textMsg{v: v, text: text} }
	}
	tail := a.bodyHeight() - len(head) - 2
	if tail < 20 {
		tail = 20
	}
	b := a.b
	return func() tea.Msg {
		comp := logComponent(l)
		out, err := "", error(nil)
		what := "logs (" + comp + ")"
		if !finishedPhase(l.Phase) {
			out, err = b.Loop(l.Namespace, l.Name, "logs", "--component", comp, "--tail", strconv.Itoa(tail))
		}
		if finishedPhase(l.Phase) || (err != nil && strings.Contains(err.Error(), "NotFound")) {
			what = "history (no " + comp + " pod: coxswain removes it between steps)"
			if finishedPhase(l.Phase) {
				what = "history"
			}
			out, err = b.Loop(l.Namespace, l.Name, "history")
		}
		if err != nil {
			out = "error: " + strings.Join(strings.Fields(err.Error()), " ")
		}
		return textMsg{v: v, text: text + "\n\n── " + what + " " + strings.Repeat("─", 20) + "\n" + strings.TrimRight(out, "\n")}
	}
}

// remoteKey runs a :loops key on the pane's Loop.
func (v *textView) remoteKey(a *App, key string) (tea.Cmd, bool) {
	known := false
	for _, k := range remoteKeys {
		known = known || k == key
	}
	if !known {
		return nil, false
	}
	l, ok := agentLoop(a.snap.Loops, v.remote)
	if a.snap.LoopsLoading {
		a.flashError("the Loops are still loading")
		return nil, true
	}
	if !ok {
		a.flashError(fmt.Sprintf("%s has no Loop", v.remote))
		return nil, true
	}
	for _, b := range loopsRes.bindings {
		if b.hint.key == key {
			return b.run(a, nil, row{key: l.Namespace + "/" + l.Name, data: l}), true
		}
	}
	return nil, false
}
