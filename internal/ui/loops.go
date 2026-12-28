package ui

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"agent-watch/internal/coxswain"
	"agent-watch/internal/usage"
)

// :loops (cycle 22, D99): coxswain Loops, read and driven through kubectl-cox.
var loopsRes *resource

func loopStyle(phase string) string {
	switch phase {
	case "AwaitingApproval", "Paused":
		return "waiting"
	case "Failed":
		return "error"
	case "Succeeded":
		return "stopped"
	}
	return "busy"
}

// newLoopText shows kubectl-cox <verb> <loop> [extra...] in a text view.
func newLoopText(l coxswain.Loop, verb string, extra ...string) *textView {
	title := "Loop(" + l.Namespace + "/" + l.Name + ")"
	if verb != "describe" {
		title = "Loop(" + l.Namespace + "/" + l.Name + " " + verb + ")"
	}
	return &textView{name: title, crumbS: "loop", keys: textKeys,
		load: func(a *App, _ int) (string, error) {
			return a.b.Loop(l.Namespace, l.Name, append([]string{verb}, extra...)...)
		}}
}

// logComponent is the part of a Loop with live logs in its phase (D120).
func logComponent(l coxswain.Loop) string {
	switch l.Phase {
	case "Verifying":
		return "verify"
	case "Succeeded":
		return "deliver"
	}
	return "agent"
}

// loopLogs shows the logs of the component running now; a pod that's gone (coxswain removes
// the sandbox between phases) is explained rather than shown as a kubectl error.
func loopLogs(a *App, _ *tableView, r row) tea.Cmd {
	l := r.data.(coxswain.Loop)
	comp := logComponent(l)
	v := newLoopText(l, "logs", "--component", comp, "--tail", "500")
	load := v.load
	v.load = func(a *App, n int) (string, error) {
		out, err := load(a, n)
		if err != nil && strings.Contains(err.Error(), "NotFound") {
			return "", fmt.Errorf("the %s pod is gone: the Loop is %s, and coxswain removes a component's pod when its step ends (%s)", comp, l.PhaseLabel(), strings.Join(strings.Fields(err.Error()), " "))
		}
		return out, err
	}
	return a.push(v)
}

func loopRead(verb string, extra ...string) func(a *App, _ *tableView, r row) tea.Cmd {
	return func(a *App, _ *tableView, r row) tea.Cmd {
		return a.push(newLoopText(r.data.(coxswain.Loop), verb, extra...))
	}
}

// loopAct asks, then runs kubectl-cox <verb> <loop>, when ok says the verb applies.
func loopAct(verb, question string, ok func(coxswain.Loop) string) func(a *App, _ *tableView, r row) tea.Cmd {
	return func(a *App, _ *tableView, r row) tea.Cmd {
		l := r.data.(coxswain.Loop)
		if why := ok(l); why != "" {
			a.flashError(why)
			return nil
		}
		a.ask(fmt.Sprintf(question, l.Name), func() error {
			_, err := a.b.Loop(l.Namespace, l.Name, verb)
			return err
		}, verb+" "+l.Name)
		return nil
	}
}

// awaiting is the Loops waiting for the human to approve their plan, oldest first (D140).
func (a *App) awaiting() []coxswain.Loop {
	var out []coxswain.Loop
	for _, l := range a.snap.Loops {
		if l.Phase == "AwaitingApproval" {
			out = append(out, l)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out
}

// approvalLine is the footer's badge for Loops awaiting approval (D140): "" when there are none.
func (a *App) approvalLine() string {
	if a.snap.LoopsErr != "" { // stale: the unreachable line says so instead
		return ""
	}
	ls := a.awaiting()
	switch len(ls) {
	case 0:
		return ""
	case 1:
		return attnStyle.Render(" APPROVE: "+ls[0].Name+" (:loops, a) ") + " "
	}
	return attnStyle.Render(fmt.Sprintf(" APPROVE: %d Loops, oldest %s (:loops, a) ", len(ls), ls[0].Name)) + " "
}

// loadingLoops is shown instead of saying that there are none, until the first list answers (D228).
const loadingLoops = "loading Loops…"

// loopLine is the footer's coxswain part (D100): "" when coxswain is off.
func (a *App) loopLine() string {
	switch {
	case a.snap.Coxswain == "":
		return ""
	case a.snap.LoopsErr != "":
		return "coxswain: unreachable"
	case a.snap.LoopsLoading:
		return "Loops: loading…"
	}
	awaiting := 0
	for _, l := range a.snap.Loops {
		if l.Phase == "AwaitingApproval" {
			awaiting++
		}
	}
	s := fmt.Sprintf("Loops: %d", len(a.snap.Loops))
	if awaiting > 0 {
		s += fmt.Sprintf(" (%d awaiting)", awaiting)
	}
	return s
}

func init() {
	loopsRes = &resource{
		name: "Loops", crumb: "loops",
		cols:     []string{"NAME", "NS", "PHASE", "ITER", "WAITING", "TOKENS", "COST", "PR", "ACTIVE", "AGE"},
		wide:     4,
		optional: []int{8, 7, 6},
		note: func(a *App, _ string) string { // D213: the rows, if any, are the last list that worked
			if a.snap.LoopsErr == "" {
				return ""
			}
			first, _, _ := strings.Cut(a.snap.LoopsErr, "\n")
			return "loops unavailable: " + first
		},
		rows: func(a *App, _ string) []row {
			var out []row
			for _, l := range a.snap.Loops {
				cost := "-"
				if l.Cost != "" {
					cost = "$" + l.Cost
				}
				active := "-"
				if !l.Active.IsZero() {
					active = age(a.now(), l.Active)
				}
				created := "-"
				if !l.Created.IsZero() {
					created = age(a.now(), l.Created)
				}
				out = append(out, row{key: l.Namespace + "/" + l.Name, style: loopStyle(l.Phase), bold: l.Phase == "AwaitingApproval", data: l, cells: []string{
					l.Name, l.Namespace, l.PhaseLabel(), strconv.Itoa(l.Iteration), dash(l.Waiting()),
					usage.Human(int64(l.Tokens)), cost, dash(l.PR), active, created}})
			}
			return out
		},
		bindings: []binding{
			{hint{"enter", "Describe"}, loopRead("describe")},
			{hint{"d", "Describe"}, loopRead("describe")},
			{hint{"h", "History"}, loopRead("history")},
			{hint{"l", "Logs"}, loopLogs},
			{hint{"v", "Plan"}, loopRead("plan")},
			{hint{"D", "Plan diff"}, loopRead("diff")},
			{hint{"a", "Approve"}, loopAct("approve", "Approve the plan of %s?", func(l coxswain.Loop) string {
				if l.Phase != "AwaitingApproval" {
					return l.Name + " is " + l.Phase + ", not awaiting approval"
				}
				return ""
			})},
			{hint{"x", "Reject"}, func(a *App, _ *tableView, r row) tea.Cmd {
				l := r.data.(coxswain.Loop)
				if l.Phase != "AwaitingApproval" {
					a.flashError(l.Name + " is " + l.Phase + ", not awaiting approval")
					return nil
				}
				a.startPrompt(prompt{label: "reject " + l.Name + ", reason>", run: func(text string) tea.Cmd {
					return act("rejected "+l.Name, func() error {
						_, err := a.b.Loop(l.Namespace, l.Name, "reject", "--reason", text)
						return err
					})
				}})
				return nil
			}},
			{hint{"z", "Pause/Resume"}, func(a *App, v *tableView, r row) tea.Cmd {
				if r.data.(coxswain.Loop).Phase == "Paused" {
					return loopAct("resume", "Resume %s?", func(coxswain.Loop) string { return "" })(a, v, r)
				}
				return loopAct("pause", "Pause %s?", func(l coxswain.Loop) string {
					if l.Phase == "Succeeded" || l.Phase == "Failed" {
						return l.Name + " has finished (" + l.Phase + ")"
					}
					return ""
				})(a, v, r)
			}},
			{hint{"T", "Retry"}, loopAct("retry", "Retry %s?", func(l coxswain.Loop) string {
				if l.Phase != "Failed" || l.FailedReason != "SandboxFailed" {
					return "retry: only a Loop that failed in its sandbox (Failed: SandboxFailed)"
				}
				return ""
			})},
			{hint{"Y", "Redeliver"}, loopAct("redeliver", "Redeliver %s?", func(l coxswain.Loop) string {
				if l.Phase != "Succeeded" || l.Delivered {
					return "redeliver is for a Loop that succeeded but wasn't delivered"
				}
				return ""
			})},
			{hint{"o", "PR"}, func(a *App, _ *tableView, r row) tea.Cmd {
				if pr := r.data.(coxswain.Loop).PR; pr != "" {
					a.setFlash(pr, false)
				} else {
					a.flashError("no PR yet")
				}
				return nil
			}},
		},
	}
}
