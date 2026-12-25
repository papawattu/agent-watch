package remote

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"agent-watch/internal/config"
	"agent-watch/internal/coxswain"
	"agent-watch/internal/mail"
	"agent-watch/internal/task"
)

// verdictFile is where a review Loop writes its verdict; its one check prints it, and coxswain
// keeps the output of a passing verify's checks in status (T-73). The check sees only what the
// runner committed, so the project must not gitignore this name; pixme ignores .aw-review.json, a
// name its builders use for notes of their own (D208).
const verdictFile = ".aw-verdict.json"

// verdictCheck prints the verdict file and then its verdict again on a last line: coxswain keeps
// only the tail of a long check output (the kubelet's 4 KiB termination log), so the JSON's
// leading "verdict" can be cut off (D185). A missing file still fails the check.
const verdictCheck = "cat " + verdictFile + ` && echo && grep -o '"verdict"[[:space:]]*:[[:space:]]*"[A-Za-z-]*"' ` + verdictFile +
	` | head -1 | sed 's/.*"\([A-Za-z-]*\)"$/` + verdictLine + `\1/'`

// lastUnblock is when t was last unblocked; zero if never.
func lastUnblock(t *task.Task) time.Time {
	for i := len(t.History) - 1; i >= 0; i-- {
		if t.History[i].Note == "unblock" {
			return t.History[i].At
		}
	}
	return time.Time{}
}

// verdictLine starts verdictCheck's last line.
const verdictLine = "AW-VERDICT "

// Verdict is what a review Loop decides (D179).
type Verdict struct {
	Verdict  string    `json:"verdict"` // approved | changes-requested
	Summary  string    `json:"summary"`
	Findings []Finding `json:"findings"`
}

// Finding is one problem a review Loop found.
type Finding struct {
	Severity string `json:"severity"`
	File     string `json:"file"`
	Line     int    `json:"line"`
	Text     string `json:"text"`
}

// parseVerdict finds the verdict in what the Loop's checks printed: the last JSON object, from
// the end, that has a known verdict (D179).
func parseVerdict(outs []string) (Verdict, bool) {
	if v, ok := wholeVerdict(outs); ok {
		return v, true
	}
	// D185: the JSON was cut short; verdictCheck's last line has the verdict, and what's left of
	// the output (its end, with the findings) is the review.
	for i := len(outs) - 1; i >= 0; i-- {
		at := strings.LastIndex(outs[i], verdictLine)
		if at < 0 {
			continue
		}
		v := strings.ToLower(strings.TrimSpace(strings.SplitN(outs[i][at+len(verdictLine):], "\n", 2)[0]))
		if v != "approved" && v != "changes-requested" {
			continue
		}
		rest := outs[i][:at]
		if j := strings.Index(rest, "\n"); strings.HasPrefix(rest, "# TRUNCATED") && j >= 0 {
			rest = rest[j+1:]
		}
		return Verdict{Verdict: v, Summary: "(The review's output was cut short; its end:)\n…" + strings.TrimSpace(rest)}, true
	}
	return Verdict{}, false
}

func wholeVerdict(outs []string) (Verdict, bool) {
	for i := len(outs) - 1; i >= 0; i-- {
		s := outs[i]
		for at := strings.LastIndex(s, "{"); at >= 0; at = strings.LastIndex(s[:at], "{") {
			var v Verdict
			if json.NewDecoder(strings.NewReader(s[at:])).Decode(&v) == nil {
				v.Verdict = strings.ToLower(strings.TrimSpace(v.Verdict))
				if v.Verdict == "approved" || v.Verdict == "changes-requested" {
					return v, true
				}
			}
		}
	}
	return Verdict{}, false
}

// body is the verdict as a review mail.
func (v Verdict) body() string {
	var b strings.Builder
	if v.Summary != "" {
		b.WriteString(strings.TrimSpace(v.Summary) + "\n")
	}
	if len(v.Findings) > 0 {
		b.WriteString("\nFindings:\n")
		for _, f := range v.Findings {
			at := f.File
			if f.Line > 0 {
				at = fmt.Sprintf("%s:%d", f.File, f.Line)
			}
			fmt.Fprintf(&b, "- %s %s %s\n", f.Severity, at, strings.TrimSpace(f.Text))
		}
	}
	if b.Len() == 0 {
		b.WriteString(v.Verdict + "\n")
	}
	return b.String()
}

// reviewer is the remote agent that reviews t in Loops (D179), if there is one.
func (d *Dispatcher) reviewer(t *task.Task) (config.Agent, bool) {
	x := d.Config.Coxswain
	if x == nil || !x.ReviewLoops {
		return config.Agent{}, false
	}
	name := t.Reviewer
	if name == "" {
		name, _ = d.Config.Reviewer()
	}
	a, ok := d.Config.Agent(name)
	if !ok || !a.Remote() || !a.Persona.Has("review") {
		return config.Agent{}, false
	}
	return *a, true
}

// reviews runs review Loops (D179): for each task in review whose reviewer reviews in Loops, a
// read-only Loop on the delivered branch; its verdict is sent as the reviewer. A failed Loop or
// one with no verdict is re-run once for the branch, then the task is blocked to the managers.
func (d *Dispatcher) reviews(loops []coxswain.Loop, tasks []*task.Task, active map[string]int, room func(string, int) bool, started func(int), res *Result) {
	for _, t := range tasks {
		if t.State != task.InReview || t.Branch == "" {
			continue
		}
		a, ok := d.reviewer(t)
		if !ok {
			continue
		}
		// This branch's review Loops, and the highest round of any.
		// D186: an unblock starts the count again, as the block mail says.
		var mine []coxswain.Loop
		n := d.recorded(a.Name, t.ID)
		since := lastUnblock(t)
		for _, l := range loops {
			if l.Labels[coxswain.AgentLabel] != a.Name || l.Labels[TaskLabel] != t.ID {
				continue
			}
			n = max(n, round(l.Name))
			if l.Ref == t.Branch && !l.Created.Before(since) {
				mine = append(mine, l)
			}
		}
		var last *coxswain.Loop
		for i := range mine {
			if last == nil || round(mine[i].Name) > round(last.Name) {
				last = &mine[i]
			}
		}
		switch {
		case last != nil && !finished(last.Phase):
			continue // reviewing
		case last != nil && last.Phase == "Succeeded":
			if v, ok := parseVerdict(last.CheckOutputs); ok {
				if err := d.sendVerdict(a, t, *last, v); err != nil {
					res.Problems[t.ID] = err.Error()
					continue
				}
				res.Moved = append(res.Moved, t.ID+" "+v.Verdict)
				continue
			}
		}
		// D209: the same failure as the reviewer's last Loop, whatever its task, is a fault that
		// another run won't fix.
		if last != nil {
			if prev := before(loops, *last); prev != nil && coxswain.SameFailure(*last, *prev) {
				if err := d.block(a, t, d.sameFailure(t, *last, *prev), mail.Human); err != nil {
					res.Problems[t.ID] = err.Error()
					continue
				}
				res.Moved = append(res.Moved, t.ID+" blocked")
				continue
			}
		}
		if len(mine) >= 2 {
			why := "its review Loop failed"
			if last.Phase == "Succeeded" {
				why = "its review Loop ended with no verdict (" + verdictFile + " missing or not {\"verdict\": \"approved\"|\"changes-requested\", …})"
			} else if last.FailedReason != "" {
				why += " (" + last.FailedReason + ": " + strings.TrimSpace(last.FailedMessage+" "+last.Blocked) + ")"
			}
			if err := d.block(a, t, fmt.Sprintf("%s can't be reviewed automatically: %s, twice, on branch %s (Loops %s). "+
				"Review it yourself (aw loop logs %s), or unblock it to review it again.", t.ID, why, t.Branch, mineNames(mine), last.Name)); err != nil {
				res.Problems[t.ID] = err.Error()
				continue
			}
			res.Moved = append(res.Moved, t.ID+" blocked")
			continue
		}
		if active[a.Name] >= d.Config.Coxswain.MaxLoops || !room(t.ID, 0) {
			continue
		}
		name := strings.ToLower(fmt.Sprintf("%s-%s-%d", a.Name, t.ID, n+1))
		if err := d.dispatchReview(a, t, name); err != nil {
			res.Problems[t.ID] = err.Error()
			continue
		}
		active[a.Name]++
		started(0)
		res.Dispatched = append(res.Dispatched, t.ID+" "+name+" review")
	}
}

// before is the finished Loop its agent ran just before l, for any task.
func before(loops []coxswain.Loop, l coxswain.Loop) *coxswain.Loop {
	var prev *coxswain.Loop
	for i, p := range loops {
		if p.Labels[coxswain.AgentLabel] != l.Labels[coxswain.AgentLabel] || !finished(p.Phase) || !p.Created.Before(l.Created) {
			continue
		}
		if prev == nil || p.Created.After(prev.Created) {
			prev = &loops[i]
		}
	}
	return prev
}

// sameFailure is the blocked mail for a review Loop that failed like the one before it (D209).
func (d *Dispatcher) sameFailure(t *task.Task, l, prev coxswain.Loop) string {
	f := l.LastFailure
	return fmt.Sprintf("%s's review Loop failed the same way as the one before it, so aw didn't run it again: "+
		"%s and %s (%s) both failed %s with the same output (%s: %s). That points at the setup (the check, the sandbox or the cluster), not at %s.\n\n"+
		"What the check printed, for about a day after it ran:\n  kubectl --context %s -n %s logs job/%s --all-containers --ignore-errors\n\n"+
		"Once it's fixed, unblock %s to review it again, or review it yourself.",
		t.ID, l.Name, prev.Name, prev.Labels[TaskLabel], f.Check, l.FailedReason, strings.TrimSpace(l.FailedMessage), t.ID,
		d.Client.Context, l.Namespace, f.Job, t.ID)
}

func mineNames(ls []coxswain.Loop) string {
	var out []string
	for _, l := range ls {
		out = append(out, l.Name)
	}
	return strings.Join(out, ", ")
}

// sendVerdict sends the review Loop's verdict as the reviewer, to the task's owner, and reads
// the reviewer's review-requests for the task.
func (d *Dispatcher) sendVerdict(a config.Agent, t *task.Task, l coxswain.Loop, v Verdict) error {
	subject := fmt.Sprintf("%s %s (review Loop %s)", t.ID, v.Verdict, l.Name)
	if _, err := d.Mail.Send(&mail.Message{From: a.Name, To: []string{t.Owner}, Kind: v.Verdict, Task: t.ID,
		Subject: subject, Body: v.body()}); err != nil {
		return fmt.Errorf("sending review Loop %s's verdict: %w", l.Name, err)
	}
	es, err := d.Mail.List(a.Name, true)
	if err != nil {
		return nil
	}
	for _, e := range es {
		if e.Message.Task == t.ID && e.Message.Kind == "review-request" {
			d.Mail.Read(a.Name, e.Message.ID)
		}
	}
	return nil
}

// reviewGoal is what a review Loop is told.
func reviewGoal(t *task.Task, integ string) string {
	body, checks := splitChecks(t.Body)
	var b strings.Builder
	fmt.Fprintf(&b, "Review %s: %s\n\n", t.ID, t.Title)
	fmt.Fprintf(&b, "You are the reviewer. This is a read-only review: do NOT change, fix or commit any code. "+
		"You start on the branch a builder delivered for the task below. See what it changed with "+
		"`git fetch origin %s && git diff origin/%s...HEAD`, and read the code around the changes.\n\n", integ, integ)
	b.WriteString("Check: does it do what the task asks, fully? Is it correct (edge cases, errors, concurrency)? " +
		"Are there tests for the new behaviour, and do they test it? Does it break or bypass anything? " +
		"Request changes only for real problems (P1: wrong or broken; P2: missing tests or a likely bug), not style. " +
		"P3 findings are notes and don't block approval.\n\n")
	fmt.Fprintf(&b, "When you're done, write your verdict as JSON to the file %s in the repository root, exactly:\n"+
		"{\"verdict\": \"approved\" or \"changes-requested\", \"summary\": \"one or two sentences\", "+
		"\"findings\": [{\"severity\": \"P1|P2|P3\", \"file\": \"path\", \"line\": 0, \"text\": \"what is wrong and what to do\"}]}\n"+
		"Keep it short, under 1 KB: a one- or two-sentence summary and one line per finding. "+
		"That file is the only thing you write.\n\n", verdictFile)
	b.WriteString("The task:\n\n" + strings.TrimSpace(body) + "\n")
	if len(checks) > 0 {
		b.WriteString("\nIts acceptance checks (the build already passed them):\n")
		for _, c := range checks {
			b.WriteString("  " + c + "\n")
		}
	}
	return b.String()
}

// dispatchReview starts a review Loop: the reviewer's template, the delivered branch, no
// delivery, no plan approval, and one check that prints the verdict.
func (d *Dispatcher) dispatchReview(a config.Agent, t *task.Task, name string) error {
	return d.createLoop(a, t, name, func(m map[string]any) {
		set(m, strings.TrimSpace(reviewGoal(t, d.Config.Settings.IntegrationBranch)), "spec", "goal")
		set(m, t.Branch, "spec", "workspace", "ref")
		set(m, "None", "spec", "delivery", "mode")
		set(m, "Auto", "spec", "approval", "mode")
		set(m, []string{verdictCheck}, "spec", "verify", "acceptanceChecks")
	})
}
