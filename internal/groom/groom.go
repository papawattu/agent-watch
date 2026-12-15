// Package groom is the built-in groom job (D202, scheduled-jobs S2): aw finds what on the task
// board needs someone to decide, without an LLM, and the orchestrator judges it. Each run mails
// the orchestrator (whoever holds task.manage) once, with the findings it hasn't been sent yet;
// what it hasn't settled within [groom] escalate goes to the human's decisions (D198).
//
// .aw/state/groom.json keeps each finding still open, by key, with when it was first seen and
// when it was mailed. A finding that goes away is forgotten.
package groom

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"agent-watch/internal/decisions"
	"agent-watch/internal/fsutil"
	"agent-watch/internal/task"
)

// Settings are [groom]'s thresholds.
type Settings struct {
	Unassigned, Blocked, Stale, Escalate time.Duration
}

// Kinds of finding, in the order they're listed.
const (
	Unassigned = "unassigned" // a new task with no owner, older than Unassigned
	Blocked    = "blocked"    // blocked longer than Blocked
	QAFailed   = "qa-failed"  // failed QA with no open bug
	Bug        = "bug"        // an open bug whose task is finished
	Stale      = "stale"      // an open task with no history entry for Stale
	Duplicate  = "duplicate"  // the same words in the title as another open task
)

var kinds = []string{Unassigned, Blocked, QAFailed, Bug, Stale, Duplicate}

// Finding is one thing on the board for the orchestrator to settle. Key is stable while it holds
// ("blocked:T-4", "duplicate:T-12:T-3"). Command is what might settle it. Human marks a command
// that closes a task the human created, which an agent may only propose.
type Finding struct {
	Kind    string   `json:"kind"`
	Key     string   `json:"key"`
	Tasks   []string `json:"tasks"`
	Text    string   `json:"text"`
	Command string   `json:"command"`
	Human   bool     `json:"human,omitempty"`
}

func num(id string) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(id, "T-"))
	return n
}

// blockedAt is when t was last blocked: its last entry moving it into blocked, else Updated.
func blockedAt(t *task.Task) (time.Time, string) {
	for i := len(t.History) - 1; i >= 0; i-- {
		if e := t.History[i]; e.To == task.Blocked && e.From != task.Blocked {
			note := strings.TrimPrefix(strings.TrimPrefix(e.Note, "blocked"), ": ")
			return e.At, note
		}
	}
	return t.Updated, ""
}

// last is when anything last happened to t: its last history entry.
func last(t *task.Task) time.Time {
	if len(t.History) == 0 {
		return t.Updated
	}
	return t.History[len(t.History)-1].At
}

// Find works out the findings from the board, each over its threshold (not at it). A task
// waiting for something outside the team (D171) isn't unassigned or blocked for groom: someone
// decided. A task found for anything else isn't also stale.
func Find(ts []*task.Task, s Settings, now time.Time) []Finding {
	byID := map[string]*task.Task{}
	for _, t := range ts {
		byID[t.ID] = t
	}
	openBug := map[string]bool{}
	for _, t := range ts {
		if t.Parent != "" && t.Open() {
			openBug[t.Parent] = true
		}
	}
	age := func(d time.Duration) string { return decisions.Age(d) }
	q := func(t *task.Task) string { return fmt.Sprintf("%s %q", t.ID, t.Title) }
	human := func(t *task.Task) bool { return t.Creator() == task.Human }
	closeCmd := func(t *task.Task, why string) string { return fmt.Sprintf("aw task close %s -m %q", t.ID, why) }

	var fs []Finding
	found := map[string]bool{}
	add := func(kind string, t *task.Task, f Finding) {
		f.Kind, f.Key, f.Tasks = kind, kind+":"+t.ID, append([]string{t.ID}, f.Tasks...)
		fs = append(fs, f)
		found[t.ID] = true
	}
	for _, t := range ts {
		if !t.Open() {
			continue
		}
		switch {
		case t.State == task.New && t.Owner == "" && t.Waiting() == "" && now.Sub(t.Created) > s.Unassigned:
			add(Unassigned, t, Finding{Text: fmt.Sprintf("%s: new and unassigned for %s", q(t), age(now.Sub(t.Created))),
				Command: "aw task assign " + t.ID + " <agent>"})
		case t.State == task.Blocked && t.Waiting() == "":
			at, note := blockedAt(t)
			if now.Sub(at) <= s.Blocked {
				break
			}
			text := fmt.Sprintf("%s: blocked for %s", q(t), age(now.Sub(at)))
			if t.Owner != "" {
				text += " (" + t.Owner + ")"
			}
			if note != "" {
				text += ": " + note
			}
			add(Blocked, t, Finding{Text: text, Command: "aw task unblock " + t.ID})
		case t.State == task.QAFailed && !openBug[t.ID]:
			add(QAFailed, t, Finding{Text: q(t) + ": failed QA and has no open bug", Command: closeCmd(t, "<why>"), Human: human(t)})
		case t.Parent != "":
			if p := byID[t.Parent]; p != nil && !p.Open() {
				add(Bug, t, Finding{Text: fmt.Sprintf("bug %s: open, but its task %s is %s", q(t), p.ID, p.State),
					Command: closeCmd(t, p.ID+" is "+p.State), Human: human(t), Tasks: []string{p.ID}})
			}
		}
	}
	for _, t := range ts {
		if t.Open() && !found[t.ID] && now.Sub(last(t)) > s.Stale {
			who := ""
			if t.Owner != "" {
				who = " (" + t.Owner + ")"
			}
			add(Stale, t, Finding{Text: fmt.Sprintf("%s: %s%s, nothing has happened for %s", q(t), t.State, who, age(now.Sub(last(t)))),
				Command: closeCmd(t, "<why>"), Human: human(t)})
		}
	}
	fs = append(fs, duplicates(ts, q, human)...)
	slices.SortStableFunc(fs, func(a, b Finding) int { return slices.Index(kinds, a.Kind) - slices.Index(kinds, b.Kind) })
	return fs
}

// prefixRE is a title's leading "P1:" to "P4:" or "T12 follow-up:" (or "T-12 follow-up:"), which
// near-duplicate titles ignore.
var prefixRE = regexp.MustCompile(`(?i)^\s*(?:p[1-4]|t-?\d+\s+follow-?up)\s*:`)

// Words is a title's near-duplicate key: its set of words (letters and digits), lower-case,
// sorted, without a leading priority or follow-up prefix. "" for a title with no words.
func Words(title string) string {
	title = prefixRE.ReplaceAllString(title, "")
	ws := strings.FieldsFunc(strings.ToLower(title), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	sort.Strings(ws)
	return strings.Join(slices.Compact(ws), " ")
}

// duplicates are open tasks with the same Words as another: in each group the task kept is the
// oldest the human created, else the oldest, and every other one is a finding.
func duplicates(ts []*task.Task, q func(*task.Task) string, human func(*task.Task) bool) []Finding {
	groups := map[string][]*task.Task{}
	var order []string
	for _, t := range ts {
		w := Words(t.Title)
		if !t.Open() || w == "" {
			continue
		}
		if groups[w] == nil {
			order = append(order, w)
		}
		groups[w] = append(groups[w], t)
	}
	var fs []Finding
	for _, w := range order {
		g := groups[w]
		if len(g) < 2 {
			continue
		}
		slices.SortFunc(g, func(a, b *task.Task) int { return num(a.ID) - num(b.ID) })
		keep := g[0]
		if i := slices.IndexFunc(g, human); i >= 0 {
			keep = g[i]
		}
		for _, t := range g {
			if t == keep {
				continue
			}
			fs = append(fs, Finding{Kind: Duplicate, Key: Duplicate + ":" + t.ID + ":" + keep.ID, Tasks: []string{t.ID, keep.ID},
				Text:    fmt.Sprintf("%s has the same words as %s", q(t), q(keep)),
				Command: fmt.Sprintf("aw task close %s --duplicate-of %s", t.ID, keep.ID), Human: human(t)})
		}
	}
	return fs
}

// Entry is a finding as groom.json keeps it.
type Entry struct {
	First time.Time `json:"first"`
	Sent  time.Time `json:"sent,omitzero"`
}

// State is groom.json.
type State struct {
	Findings map[string]*Entry `json:"findings"`
	Run      time.Time         `json:"run,omitzero"`
}

func path(dir string) string { return filepath.Join(dir, "groom.json") }

// Load reads groom.json; none is an empty state.
func Load(dir string) (*State, error) {
	st := &State{Findings: map[string]*Entry{}}
	b, err := os.ReadFile(path(dir))
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, st); err != nil {
		return nil, fmt.Errorf("%s: %w", path(dir), err)
	}
	if st.Findings == nil {
		st.Findings = map[string]*Entry{}
	}
	return st, nil
}

// Result is what a run found and mailed.
type Result struct {
	Findings []Finding `json:"findings"`
	Mailed   []Finding `json:"mailed"`
	Quiet    bool      `json:"quiet,omitempty"`
}

// Run records the findings in groom.json and mails the ones not mailed before in one message
// through send, unless quiet (the quiet hours: they wait for the next run) or send is nil (no
// orchestrator: they go to the human's decisions at once). A failed send is an error, and the
// findings are tried again next run.
func Run(dir string, fs []Finding, now time.Time, escalate time.Duration, quiet bool, send func(subject, body string) error) (Result, error) {
	r := Result{Findings: fs, Quiet: quiet}
	st, err := Load(dir)
	if err != nil {
		return r, err
	}
	next := map[string]*Entry{}
	var fresh []Finding
	for _, f := range fs {
		e := st.Findings[f.Key]
		if e == nil {
			e = &Entry{First: now}
		}
		next[f.Key] = e
		if e.Sent.IsZero() {
			fresh = append(fresh, f)
		}
	}
	st.Findings, st.Run = next, now
	var serr error
	if send != nil && !quiet && len(fresh) > 0 {
		n := fmt.Sprintf("%d finding", len(fresh))
		if len(fresh) != 1 {
			n += "s"
		}
		if serr = send("groom: "+n, Body(fresh, escalate)); serr == nil {
			for _, f := range fresh {
				next[f.Key].Sent = now
			}
			r.Mailed = fresh
		}
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return r, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return r, err
	}
	if err := fsutil.WriteAtomic(path(dir), b, 0o644); err != nil {
		return r, err
	}
	if serr != nil {
		return r, fmt.Errorf("mailing the findings: %w", serr)
	}
	return r, nil
}

// propose is how an agent asks the human to close a task the human created.
func propose(id string) string {
	return fmt.Sprintf("aw mail send human --task %s -s \"Close %s?\" -m \"<why>\"", id, id)
}

// Body is the orchestrator's groom mail: each finding with the command that might settle it.
func Body(fs []Finding, escalate time.Duration) string {
	var b strings.Builder
	fmt.Fprintf(&b, "aw's backlog check found these on the task board. Settle what you can: assign, unblock, close with a reason,\n"+
		"or close a duplicate. Each comes with a command that might do it. What's still open in %s goes to the human's summary.\n\n",
		decisions.Age(escalate))
	for _, f := range fs {
		fmt.Fprintf(&b, "%s\n  %s\n", f.Text, f.Command)
		if f.Human {
			fmt.Fprintf(&b, "  the human created %s: propose closing it (%s), don't close it\n", f.Tasks[0], propose(f.Tasks[0]))
		}
	}
	b.WriteString("\nYou may close a task an agent or aw created, and close any of those as a duplicate of an open task\n" +
		"(aw task close T-x --duplicate-of T-y). Only the human closes a task the human created: aw refuses it, so propose it.\n")
	return b.String()
}

// Decisions is groom's part of the human's decisions (D198): each current finding the job has
// recorded and mailed more than escalate ago, or every recorded one when there's no orchestrator
// to mail. Its age is from when it was first seen.
func Decisions(dir string, current []Finding, now time.Time, escalate time.Duration, noOrchestrator bool) ([]decisions.Decision, error) {
	st, err := Load(dir)
	if err != nil {
		return nil, err
	}
	var ds []decisions.Decision
	for _, f := range current {
		e := st.Findings[f.Key]
		if e == nil {
			continue
		}
		text := f.Text
		switch {
		case noOrchestrator:
		case !e.Sent.IsZero() && now.Sub(e.Sent) > escalate:
			text += fmt.Sprintf(" (mailed to the orchestrator %s ago)", decisions.Age(now.Sub(e.Sent)))
		default:
			continue
		}
		ds = append(ds, decisions.Decision{Kind: decisions.Groom, Key: "groom:" + f.Key, Text: text, Command: f.Command, Since: e.First})
	}
	return ds, nil
}

// Format is aw groom's output: each finding with its command.
func Format(fs []Finding) string {
	if len(fs) == 0 {
		return "groom: nothing found\n"
	}
	var b strings.Builder
	for _, f := range fs {
		fmt.Fprintf(&b, "%-10s %s\n           %s\n", f.Kind, f.Text, f.Command)
		if f.Human {
			fmt.Fprintf(&b, "           (the human created %s: an agent may only propose closing it)\n", f.Tasks[0])
		}
	}
	return b.String()
}
