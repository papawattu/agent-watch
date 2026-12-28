package lessons

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"agent-watch/internal/decisions"
	"agent-watch/internal/fsutil"
	"agent-watch/internal/mail"
	"agent-watch/internal/task"
	"agent-watch/internal/usage"
)

// The digest (D203, lessons §3 and scheduled-jobs S3): what the team's tokens, mail and checks
// did since the last review, worked out without an LLM, for the coach to read and turn into
// lessons. A section is there only when it has something.

// Inputs are what the digest is built from.
type Inputs struct {
	Since, Now time.Time
	// Last is when the previous digest was mailed (zero: none), for the review's own cost.
	Last  time.Time
	Turns []usage.Turn // attributed to wakes (usage.Attribute)
	Tasks []*task.Task
	Mail  []*mail.Message // every message the team sent, once each
	Wakes []usage.Wake    // state/typed.jsonl
	// Reapplied are the times each task's reverted merge was merged again unchanged (git's
	// "Reapply T-n:" commits, D190).
	Reapplied map[string][]time.Time
	Lessons   []*Lesson
	Decisions []decisions.Decision // what aw has for the human (D198)

	// For the process sections (D215): those that are on, [settings] idle_after and task_stale, and
	// who holds a capability.
	Sections             []string
	IdleAfter, TaskStale time.Duration
	Holders              func(capability string) []string
}

// Gate is one thing that waits for the human (D210): a task, or a push, merge or plan.
type Gate struct {
	What  string    `json:"what"` // the task's ID, or the decision's kind
	Since time.Time `json:"since"`
	Text  string    `json:"text"`
}

// Revert is a merge the check after merging reverted (D175), with the bug aw filed for it.
type Revert struct {
	Task  string    `json:"task"`
	Bug   string    `json:"bug"`
	At    time.Time `json:"at"`
	False string    `json:"false,omitempty"` // why it was judged false, if it was
}

// Event is one thing that happened to a task.
type Event struct {
	Task string    `json:"task"`
	At   time.Time `json:"at"`
	Kind string    `json:"kind,omitempty"`
	Note string    `json:"note,omitempty"`
}

// MailRef is a message worth reading.
type MailRef struct {
	ID      string    `json:"id"`
	From    string    `json:"from"`
	To      string    `json:"to"`
	Subject string    `json:"subject"`
	Text    string    `json:"text,omitempty"`
	Count   int       `json:"count,omitempty"` // a thread's messages
	At      time.Time `json:"at,omitzero"`
}

// Repeat is the same text the human typed or mailed more than once.
type Repeat struct {
	Text  string   `json:"text"`
	Count int      `json:"count"`
	Where []string `json:"where"` // the agents it went to
	How   string   `json:"how"`   // typed | mailed
}

// Digest is the lessons digest.
type Digest struct {
	Since        time.Time   `json:"since"`
	Now          time.Time   `json:"now"`
	Agents       []usage.Row `json:"agents,omitempty"`        // top agents by tokens
	Wakes        []usage.Row `json:"wakes,omitempty"`         // top wake reasons by tokens
	ToolFailures []usage.Row `json:"tool_failures,omitempty"` // agents whose tool calls failed
	ShortReplies []MailRef   `json:"short_replies,omitempty"`
	LongThreads  []MailRef   `json:"long_threads,omitempty"`
	Reverts      []Revert    `json:"reverts,omitempty"`
	SentBack     []Event     `json:"sent_back,omitempty"` // by before_merge_check (D199)
	Retries      []Event     `json:"retries,omitempty"`
	HandFixes    []Repeat    `json:"hand_fixes,omitempty"`
	Process      *Process    `json:"process,omitempty"` // D215
	// ReviewCost is the last review's own turns, by agent: those woken by the lessons mail.
	ReviewCost []usage.Row `json:"review_cost,omitempty"`
	LastReview time.Time   `json:"last_review,omitzero"`
	Gated      []Gate      `json:"gated,omitempty"`    // waiting for the human, oldest first
	Proposed   []string    `json:"proposed,omitempty"` // lessons waiting for the human
	Rejected   []string    `json:"rejected,omitempty"` // rejected since the last review, with why
}

// Top is how many agents and wake reasons the digest lists.
const Top = 5

// ShortWords is the most words a reply with no task has to be a "thanks/ok" candidate.
const ShortWords = 15

// LongThread is the most messages a thread has before it's listed.
const LongThread = 6

func in(t time.Time, since, now time.Time) bool { return !t.Before(since) && t.Before(now) }

// revertTitle is the title of the bug aw files when the check after merging reverts a task (D175).
const revertTitle = " broke the check after merging"

// Build works out the digest.
func Build(in_ Inputs) Digest {
	d := Digest{Since: in_.Since, Now: in_.Now, LastReview: in_.Last}
	var turns []usage.Turn
	for _, t := range in_.Turns {
		if in(t.Time, in_.Since, in_.Now) {
			turns = append(turns, t)
		}
	}
	byTokens := func(rows []usage.Row) []usage.Row {
		sort.SliceStable(rows, func(i, j int) bool { return rows[i].Tokens() > rows[j].Tokens() })
		return rows
	}
	agents := byTokens(usage.Sum(turns, time.Time{}, usage.ByAgent))
	for _, r := range agents {
		if r.ToolErrors > 0 {
			d.ToolFailures = append(d.ToolFailures, r)
		}
	}
	d.Agents = agents[:min(Top, len(agents))]
	wakes := byTokens(usage.Sum(turns, time.Time{}, usage.ByWake))
	d.Wakes = wakes[:min(Top, len(wakes))]
	if !in_.Last.IsZero() {
		var review []usage.Turn
		for _, t := range turns {
			if t.Time.Before(in_.Last) {
				continue
			}
			if kinds, ok := strings.CutPrefix(t.Wake, "mail: "); ok && slices.Contains(strings.Split(kinds, ","), "lessons") {
				review = append(review, t)
			}
		}
		d.ReviewCost = usage.Sum(review, time.Time{}, usage.ByAgent)
	}

	d.mailEvidence(in_)
	d.taskEvidence(in_)
	d.handFixes(in_)
	d.gated(in_)
	d.Process = process(in_)
	for _, l := range in_.Lessons {
		switch {
		case l.State == Proposed:
			d.Proposed = append(d.Proposed, fmt.Sprintf("%s %s: %s (%s)", l.ID, l.Target, l.Summary, decisions.Age(in_.Now.Sub(l.Created))))
		case l.State == Rejected && in(l.Decided, in_.Since, in_.Now):
			d.Rejected = append(d.Rejected, fmt.Sprintf("%s %s: %s (rejected: %s)", l.ID, l.Target, l.Summary, l.Reason))
		}
	}
	return d
}

// gated: open tasks that wait for the human, and the decisions that hold work up (D210).
func (d *Digest) gated(in_ Inputs) {
	for _, t := range in_.Tasks {
		if since, ok := t.WaitsForHuman(); ok && t.Open() {
			d.Gated = append(d.Gated, Gate{What: t.ID, Since: since, Text: oneLine(t.Waiting(), 100)})
		}
	}
	for _, x := range in_.Decisions {
		if x.Kind == decisions.Push || x.Kind == decisions.Merge || x.Kind == decisions.Plan {
			d.Gated = append(d.Gated, Gate{What: x.Kind, Since: x.Since, Text: oneLine(x.Text, 100)})
		}
	}
	sort.SliceStable(d.Gated, func(i, j int) bool { return d.Gated[i].Since.Before(d.Gated[j].Since) })
}

func words(s string) int { return len(strings.Fields(s)) }

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len([]rune(s)) > n {
		s = string([]rune(s)[:n-1]) + "…"
	}
	return s
}

func team(from string) bool { return from != mail.Human && from != mail.Watcher }

// mailEvidence: replies under ShortWords words with no task, threads over LongThread messages,
// and review Loops that failed twice (D185), from the period's mail.
func (d *Digest) mailEvidence(in_ Inputs) {
	threads := map[string][]*mail.Message{}
	var roots []string
	byID := map[string]*mail.Message{}
	for _, m := range in_.Mail {
		byID[m.ID] = m
	}
	for _, m := range in_.Mail {
		if !in(m.Date, in_.Since, in_.Now) {
			continue
		}
		if m.InReplyTo != "" && m.Task == "" && team(m.From) && words(m.Body) < ShortWords {
			d.ShortReplies = append(d.ShortReplies, MailRef{ID: m.ID, From: m.From, To: strings.Join(m.To, ","), Subject: m.Subject, Text: oneLine(m.Body, 80)})
		}
		root := m.ID
		if len(m.References) > 0 {
			root = m.References[0]
		}
		if threads[root] == nil {
			roots = append(roots, root)
		}
		threads[root] = append(threads[root], m)
		if m.Kind == "blocked" && m.Task != "" && strings.Contains(m.Body, "can't be reviewed automatically") {
			d.Retries = append(d.Retries, Event{Task: m.Task, At: m.Date, Kind: "review Loop re-run, failed again (D185)"})
		}
		if m.Kind == "blocked" && m.Task != "" && strings.Contains(m.Body, "review Loop failed the same way") {
			d.Retries = append(d.Retries, Event{Task: m.Task, At: m.Date, Kind: "review Loop failed like the last one, not re-run (D209)"})
		}
	}
	for _, r := range roots {
		ms := threads[r]
		if len(ms) <= LongThread {
			continue
		}
		first := ms[0]
		if m := byID[r]; m != nil {
			first = m
		}
		var who []string
		for _, m := range ms {
			if !slices.Contains(who, m.From) {
				who = append(who, m.From)
			}
		}
		d.LongThreads = append(d.LongThreads, MailRef{ID: r, From: strings.Join(who, ","), Subject: first.Subject, Count: len(ms)})
	}
}

// taskEvidence: reverts by the check after merging and whether they were judged false; tasks the
// check before merging sent back; aw's own retries of Loops (D172, D150).
func (d *Digest) taskEvidence(in_ Inputs) {
	byID := map[string]*task.Task{}
	for _, t := range in_.Tasks {
		byID[t.ID] = t
	}
	for _, bug := range in_.Tasks {
		if bug.Parent == "" || bug.Creator() != mail.Watcher || bug.Title != bug.Parent+revertTitle {
			continue
		}
		r := Revert{Task: bug.Parent, Bug: bug.ID, At: bug.Created}
		when := time.Time{}
		if bug.State == task.Closed || bug.State == task.Rejected {
			last := bug.History[len(bug.History)-1]
			r.False, when = fmt.Sprintf("%s %s: %s", bug.ID, bug.State, strings.TrimSpace(strings.TrimPrefix(last.Note, "close"))), last.At
			r.False = strings.TrimSuffix(r.False, ": ")
		}
		for _, at := range in_.Reapplied[bug.Parent] {
			if at.After(bug.Created) && r.False == "" {
				r.False, when = bug.Parent+" merged again unchanged", at
			}
		}
		if in(r.At, in_.Since, in_.Now) || (r.False != "" && in(when, in_.Since, in_.Now)) {
			d.Reverts = append(d.Reverts, r)
		}
	}
	for _, t := range in_.Tasks {
		for _, e := range t.History {
			if !in(e.At, in_.Since, in_.Now) {
				continue
			}
			switch {
			case e.By == mail.Watcher && e.To == task.ChangesRequested && strings.Contains(e.Note, "the check before merging failed"):
				d.SentBack = append(d.SentBack, Event{Task: t.ID, At: e.At})
			case strings.HasPrefix(e.Note, "auto-steps"):
				d.Retries = append(d.Retries, Event{Task: t.ID, At: e.At, Kind: "maxSteps doubled (D172)", Note: strings.TrimPrefix(e.Note, "auto-steps: ")})
			case strings.HasPrefix(e.Note, "auto-retry"):
				d.Retries = append(d.Retries, Event{Task: t.ID, At: e.At, Kind: "infrastructure retry (D150)", Note: strings.TrimPrefix(e.Note, "auto-retry: ")})
			}
		}
	}
	sort.SliceStable(d.Retries, func(i, j int) bool { return d.Retries[i].At.Before(d.Retries[j].At) })
}

func norm(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

// handFixes: the same line the human typed into agents, or the same mail the human sent, more
// than once in the period.
func (d *Digest) handFixes(in_ Inputs) {
	add := func(how string, items []struct{ text, to string }) {
		count, where := map[string]int{}, map[string][]string{}
		first := map[string]string{}
		var order []string
		for _, it := range items {
			k := norm(it.text)
			if k == "" {
				continue
			}
			if count[k] == 0 {
				order = append(order, k)
				first[k] = it.text
			}
			count[k]++
			if !slices.Contains(where[k], it.to) {
				where[k] = append(where[k], it.to)
			}
		}
		for _, k := range order {
			if count[k] > 1 {
				d.HandFixes = append(d.HandFixes, Repeat{Text: oneLine(first[k], 100), Count: count[k], Where: where[k], How: how})
			}
		}
	}
	var typed []struct{ text, to string }
	for _, w := range in_.Wakes {
		if w.Kind == "prompt" && in(w.At, in_.Since, in_.Now) {
			typed = append(typed, struct{ text, to string }{w.Detail, w.Agent})
		}
	}
	add("typed", typed)
	var mailed []struct{ text, to string }
	for _, m := range in_.Mail {
		if m.From == mail.Human && in(m.Date, in_.Since, in_.Now) {
			mailed = append(mailed, struct{ text, to string }{m.Body, strings.Join(m.To, ",")})
		}
	}
	add("mailed", mailed)
}

func row(r usage.Row) string {
	s := fmt.Sprintf("%d turn%s, %s tokens", r.Turns, map[bool]string{true: "s"}[r.Turns != 1], usage.Human(r.Tokens()))
	if r.CostKnown && r.Cost > 0 {
		s += ", " + usage.Money(r.Cost, true)
	}
	return s
}

func stamp(t time.Time) string { return t.Local().Format("2006-01-02 15:04") }

// Empty reports whether the digest has nothing in any section.
func (d Digest) Empty() bool {
	return len(d.Agents) == 0 && len(d.ShortReplies) == 0 && len(d.LongThreads) == 0 && len(d.Reverts) == 0 &&
		len(d.SentBack) == 0 && len(d.Retries) == 0 && len(d.HandFixes) == 0 && len(d.ReviewCost) == 0 &&
		len(d.Gated) == 0 && len(d.Proposed) == 0 && len(d.Rejected) == 0 && !d.Process.findings()
}

// Format is the digest as the coach's mail and aw lessons digest print it.
func Format(d Digest) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Lessons digest, %s to %s.\n", stamp(d.Since), stamp(d.Now))
	if d.Empty() {
		b.WriteString("\nNothing happened worth a lesson.\n")
		return b.String()
	}
	if len(d.Agents) > 0 {
		b.WriteString("\nTokens by agent:\n")
		for _, r := range d.Agents {
			fmt.Fprintf(&b, "  %-16s %s\n", r.Key, row(r))
		}
	}
	if len(d.Wakes) > 0 {
		b.WriteString("\nWhat woke them (by tokens):\n")
		for _, r := range d.Wakes {
			fmt.Fprintf(&b, "  %-24s %s\n", r.Key, row(r))
		}
	}
	if len(d.ToolFailures) > 0 {
		var xs []string
		for _, r := range d.ToolFailures {
			xs = append(xs, fmt.Sprintf("%s %d of %d", r.Key, r.ToolErrors, r.Tools))
		}
		fmt.Fprintf(&b, "\nFailed tool calls: %s\n", strings.Join(xs, ", "))
	}
	if len(d.ShortReplies) > 0 {
		fmt.Fprintf(&b, "\nReplies under %d words with no task (aw lessons read <id>):\n", ShortWords)
		for _, m := range d.ShortReplies {
			fmt.Fprintf(&b, "  %s %s to %s: %q\n", m.ID, m.From, m.To, m.Text)
		}
	}
	if len(d.LongThreads) > 0 {
		fmt.Fprintf(&b, "\nThreads over %d messages (aw lessons read --thread <id>):\n", LongThread)
		for _, m := range d.LongThreads {
			fmt.Fprintf(&b, "  %s %q: %d messages (%s)\n", m.ID, m.Subject, m.Count, m.From)
		}
	}
	if len(d.Reverts) > 0 {
		b.WriteString("\nReverted by the check after merging:\n")
		for _, r := range d.Reverts {
			judged := "not judged yet"
			if r.False != "" {
				judged = "judged false: " + r.False
			}
			fmt.Fprintf(&b, "  %s at %s, bug %s: %s\n", r.Task, stamp(r.At), r.Bug, judged)
		}
	}
	if len(d.SentBack) > 0 {
		var xs []string
		for _, e := range d.SentBack {
			xs = append(xs, e.Task+" ("+stamp(e.At)+")")
		}
		fmt.Fprintf(&b, "\nSent back by the check before merging: %s\n", strings.Join(xs, ", "))
	}
	if len(d.Retries) > 0 {
		b.WriteString("\nRetries:\n")
		for _, e := range d.Retries {
			s := fmt.Sprintf("  %s %s", e.Task, e.Kind)
			if e.Note != "" {
				s += ": " + e.Note
			}
			b.WriteString(s + "\n")
		}
	}
	if len(d.HandFixes) > 0 {
		b.WriteString("\nThe human repeated themselves:\n")
		for _, r := range d.HandFixes {
			fmt.Fprintf(&b, "  %s %d times (to %s): %q\n", r.How, r.Count, strings.Join(r.Where, ", "), r.Text)
		}
	}
	d.Process.format(&b, d.Now)
	if !d.LastReview.IsZero() && len(d.ReviewCost) > 0 {
		var xs []string
		for _, r := range d.ReviewCost {
			xs = append(xs, r.Key+" "+row(r))
		}
		fmt.Fprintf(&b, "\nThe last review (mailed %s) cost: %s\n", stamp(d.LastReview), strings.Join(xs, "; "))
	}
	if len(d.Gated) > 0 {
		fmt.Fprintf(&b, "\nWaiting for the human: %d, oldest %s. Check that each still needs them, and settle those that don't:\n",
			len(d.Gated), decisions.Age(d.Now.Sub(d.Gated[0].Since)))
		for _, g := range d.Gated {
			fmt.Fprintf(&b, "  %s %s: %s\n", g.What, decisions.Age(d.Now.Sub(g.Since)), g.Text)
		}
	}
	if len(d.Proposed) > 0 {
		fmt.Fprintf(&b, "\nLessons waiting for the human: %s\n", strings.Join(d.Proposed, "; "))
	}
	if len(d.Rejected) > 0 {
		fmt.Fprintf(&b, "\nRejected since the last review: %s\n", strings.Join(d.Rejected, "; "))
	}
	b.WriteString("\nFile a lesson for what would have saved the most, with its evidence and one concrete change:\n" +
		"  aw lesson new --target persona:<name>|protocol|skill|settings|tools|aw -s \"…\" -m \"Evidence: … Change: …\" [--patch file.diff]\n")
	return b.String()
}

// State is .aw/state/lessons.json: when the last digest was mailed, and to whom.
type State struct {
	Last time.Time `json:"last,omitzero"`
	To   []string  `json:"to,omitempty"`
}

func statePath(dir string) string { return filepath.Join(dir, "lessons.json") }

// LoadState reads lessons.json; none is the zero state.
func LoadState(dir string) (State, error) {
	var st State
	b, err := os.ReadFile(statePath(dir))
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return st, fmt.Errorf("%s: %w", statePath(dir), err)
	}
	return st, nil
}

// SaveState writes lessons.json.
func SaveState(dir string, st State) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return fsutil.WriteAtomic(statePath(dir), b, 0o644)
}

// Since is where the next digest starts: the last one's mail, or one period back for the first.
func (st State) Since(now time.Time, period time.Duration) time.Time {
	if st.Last.IsZero() {
		return now.Add(-period)
	}
	return st.Last
}

// Slack is how early a review may go out: the job looks hourly, and a review due a few seconds
// after this hour's look would otherwise wait an hour, and slip an hour every day.
const Slack = 5 * time.Minute

// Due reports whether a period (less Slack) has passed since the last digest, or there has been none.
func (st State) Due(now time.Time, period time.Duration) bool {
	return st.Last.IsZero() || now.Sub(st.Last) >= period-Slack
}
