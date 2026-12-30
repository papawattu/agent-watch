// Package progress tells how far a task built by coxswain Loops is (D268): the stages it has passed,
// the one it is in, and signs of life. It gives no percentage, as a Loop doesn't know how much is left.
package progress

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"
	"time"

	"agent-watch/internal/coxswain"
	"agent-watch/internal/task"
)

// Stages are what each round of a task goes through, in order.
var Stages = []string{"plan", "build", "checks", "deliver", "review", "merge"}

const (
	plan = iota
	build
	checks
	deliver
	review
	merge
)

// phases are the stages of a builder's Loop by its phase.
var phases = map[string]int{"Pending": plan, "Planning": plan, "AwaitingApproval": plan, "Implementing": build,
	"Verifying": checks, "Succeeded": deliver}

// Progress is where a task is.
type Progress struct {
	Stage int       // the index in Stages
	Round int       // the n of its builder's newest Loop, 0 when unknown
	Calls int       // model calls of the Loop at work, 0 when none is
	Since time.Time // when that Loop was made, or zero
	Note  string    // what is odd about the stage: "paused", "failed", "to approve"
}

// Of is the progress of a task that a Loop of project's builds, builds no more or waits to merge. It is
// false for any other: a local agent's, one not started, or one that waits for its next round.
func Of(t *task.Task, loops []coxswain.Loop, project string) (Progress, bool) {
	b, ok := newest(t, loops, project, t.Owner)
	if !ok {
		return Progress{}, false
	}
	p := Progress{Round: round(b.Name)}
	switch t.State {
	case task.InProgress:
		phase := b.Phase
		if phase == "Paused" {
			p.Note, phase = "paused", b.PausedFrom
		}
		if phase == "AwaitingApproval" {
			p.Note = cmp.Or(p.Note, "to approve")
		}
		if phase == "Failed" {
			return Progress{Round: p.Round, Stage: -1, Note: "failed"}, true // coxswain doesn't say where
		}
		if p.Stage, ok = phases[phase]; !ok {
			return Progress{}, false
		}
		p.at(b)
	case task.InReview:
		p.Stage = review
		if r, ok := newest(t, loops, project, t.Reviewer); ok && !r.Created.Before(b.Created) { // not the last round's
			if r.Phase == "Failed" {
				p.Note = "failed"
			}
			p.at(r)
		}
	case task.Approved:
		if t.NotPushed() != nil {
			return Progress{}, false
		}
		p.Stage = merge
	default:
		return Progress{}, false
	}
	return p, true
}

func (p *Progress) at(l coxswain.Loop) {
	if l.Phase != "Succeeded" && l.Phase != "Failed" {
		p.Calls, p.Since = l.Requests, l.Created
	}
}

// newest is an agent's newest Loop for t.
func newest(t *task.Task, loops []coxswain.Loop, project, agent string) (best coxswain.Loop, ok bool) {
	for _, l := range loops {
		if agent != "" && l.Labels[coxswain.AgentLabel] == agent && l.Labels[coxswain.TaskLabel] == t.ID &&
			l.Labels[coxswain.ProjectLabel] == project && (!ok || l.Created.After(best.Created)) {
			best, ok = l, true
		}
	}
	return best, ok
}

func round(name string) int {
	n, _ := strconv.Atoi(name[strings.LastIndex(name, "-")+1:])
	return n
}

// mark is the sign of a stage: passed, the one it is in, or to come.
func (p Progress) mark(i int) string {
	switch {
	case i < p.Stage:
		return "✓"
	case i == p.Stage && p.Note == "failed":
		return "✗"
	case i == p.Stage:
		return "▶"
	}
	return "·"
}

// Long names every stage: "✓ plan  ▶ build  · checks …".
func (p Progress) Long() string {
	out := make([]string, len(Stages))
	for i, s := range Stages {
		out[i] = p.mark(i) + " " + s
	}
	return strings.Join(out, "  ")
}

// Short has a sign for each stage and names the one it is in: "✓▶···· build".
func (p Progress) Short() string {
	var b strings.Builder
	for i := range Stages {
		b.WriteString(p.mark(i))
	}
	word := ""
	if p.Stage >= 0 {
		word = " " + Stages[p.Stage]
	}
	if p.Note != "" {
		word += " " + p.Note
	}
	return b.String() + word
}

// Detail is the round and the model calls: "round 2, 38 calls".
func (p Progress) Detail() string {
	var out []string
	if p.Round > 0 {
		out = append(out, fmt.Sprintf("round %d", p.Round))
	}
	if p.Calls > 0 {
		out = append(out, fmt.Sprintf("%d calls", p.Calls))
	}
	return strings.Join(out, ", ")
}

// Count is how many tasks are merged, of those that are or still can be.
func Count(tasks []*task.Task) (merged, total int) {
	for _, t := range tasks {
		switch {
		case t.Merged():
			merged++
			total++
		case t.Open():
			total++
		}
	}
	return merged, total
}

// Bar is "████░░░░░░░░ 4/12 merged", "" without tasks. It is full only when every task is merged.
func Bar(merged, total, width int) string {
	if total == 0 {
		return ""
	}
	n := merged * width / total
	return strings.Repeat("█", n) + strings.Repeat("░", width-n) + fmt.Sprintf(" %d/%d merged", merged, total)
}
