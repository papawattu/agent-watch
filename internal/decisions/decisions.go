// Package decisions works out what only the human can decide (D198, scheduled-jobs S6): a push
// waiting, a merge aw refused by its rules, a plan a rule stopped, an open PR whose branch is
// already merged. Each comes with the exact command that settles it. Nothing here uses an LLM
// or acts: aw never pushes, merges what it refused, or touches GitHub by itself.
//
// Two files under .aw/state: pending.json holds what aw recorded as it happened (refused merges,
// stopped plans), and decisions.json holds the last list worked out, with when each decision
// was first seen, so a decision open for days shows its age instead of coming back as new.
// Later jobs (cleanup, lessons) add their kinds to the same list.
package decisions

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"agent-watch/internal/coxswain"
	"agent-watch/internal/fsutil"
	"agent-watch/internal/task"
)

// Kinds, in the order the list shows them.
const (
	Push  = "push"
	Merge = "merge"
	Plan  = "plan"
	PR    = "PR"
	// Cleanup is the cleanup job's (D200): a dry run to approve, or an item only the human may
	// remove.
	Cleanup = "cleanup"
	// Groom is the groom job's (D202): a finding on the task board the orchestrator didn't
	// settle within [groom] escalate, or any finding when no agent holds task.manage.
	Groom = "groom"
	// Lesson is a lesson the coach filed (D203): the human accepts or rejects each one. The
	// self-review's proposals (D219) are one more, together.
	Lesson = "lesson"
	// Board is a task board that stayed dry after the product owner was asked and reminded
	// (D205): the watcher forgets it when work arrives.
	Board = "board"
)

var order = []string{Push, Merge, Plan, Board, Cleanup, Groom, PR, Lesson}

// Decision is one thing the human has to decide. Key is stable across days ("push",
// "merge:T-230", "plan:ns/name", "pr:605"); Since is when it was first seen.
type Decision struct {
	Kind    string    `json:"kind"`
	Text    string    `json:"text"`
	Command string    `json:"command"`
	Key     string    `json:"key"`
	Since   time.Time `json:"since,omitzero"`
	// Unchecked marks a stored decision whose source couldn't be read last time (gh down): kept
	// with its age, not shown.
	Unchecked bool `json:"unchecked,omitempty"`
}

// Pending is what aw recorded for the human as it happened: a refused merge or a stopped plan.
// Event is a plan's approval event ("approval:<iteration>:<attempt>"): the plan is still open
// while its Loop waits on that same event.
type Pending struct {
	Kind    string    `json:"kind"`
	Text    string    `json:"text"`
	Command string    `json:"command"`
	Event   string    `json:"event,omitempty"`
	At      time.Time `json:"at"`
}

// List is the current decisions, and notes on sources that couldn't be read.
type List struct {
	Decisions []Decision `json:"decisions"`
	Notes     []string   `json:"notes,omitempty"`
}

// Sources is where the decisions come from.
type Sources struct {
	StateDir string // .aw/state
	Branch   string // the integration branch
	// Git runs git in the project root; GH runs gh there (nil = PRs aren't checked).
	Git func(args ...string) (string, error)
	GH  func(args ...string) (string, error)
	// Tasks and Loops tell whether a recorded merge or plan is still open; nil = kept as recorded.
	Tasks func() ([]*task.Task, error)
	Loops func() ([]coxswain.Loop, error)
	// Cleanup is the cleanup job's decisions (D200): its dry run to approve and what only the
	// human may remove, as of its last run; nil = none.
	Cleanup func() ([]Decision, error)
	// Groom is the groom job's decisions (D202): its findings still open and past escalate; nil =
	// none.
	Groom func() ([]Decision, error)
	// Lessons are the proposed lessons (D203); nil = none.
	Lessons func() ([]Decision, error)
	// Reviews are the self-review's proposals to rule (D219), as one decision; nil = none.
	Reviews func() ([]Decision, error)
}

func pendingPath(dir string) string { return filepath.Join(dir, "pending.json") }
func listPath(dir string) string    { return filepath.Join(dir, "decisions.json") }

// lock serialises the watcher and aw decisions on the two files.
func lock(dir string) (func(), error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "decisions.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

func readJSON[T any](path string, v *T) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteAtomic(path, b, 0o644)
}

func loadPending(dir string) (map[string]*Pending, error) {
	m := map[string]*Pending{}
	err := readJSON(pendingPath(dir), &m)
	return m, err
}

// Note records a refused merge or a stopped plan under key. Recording one again keeps the time
// it was first recorded.
func Note(dir, key string, p Pending) error {
	unlock, err := lock(dir)
	if err != nil {
		return err
	}
	defer unlock()
	m, err := loadPending(dir)
	if err != nil {
		return err
	}
	if old := m[key]; old != nil && !old.At.IsZero() {
		p.At = old.At
	}
	m[key] = &p
	return writeJSON(pendingPath(dir), m)
}

// Forget removes what Note recorded under key, if anything (D205).
func Forget(dir, key string) error {
	unlock, err := lock(dir)
	if err != nil {
		return err
	}
	defer unlock()
	m, err := loadPending(dir)
	if err != nil {
		return err
	}
	if _, ok := m[key]; !ok {
		return nil
	}
	delete(m, key)
	return writeJSON(pendingPath(dir), m)
}

// Stored is the last list worked out (for the TUI, which mustn't run git and gh on every
// refresh).
func Stored(dir string) ([]Decision, error) {
	var ds []Decision
	if err := readJSON(listPath(dir), &ds); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(ds, func(d Decision) bool { return d.Unchecked }), nil
}

// Current works out the decisions now, records them with their first-seen times in
// decisions.json (dropping those that no longer hold), and forgets recorded merges and plans
// that are settled.
func (s Sources) Current(now time.Time) (List, error) {
	unlock, err := lock(s.StateDir)
	if err != nil {
		return List{}, err
	}
	defer unlock()
	var l List
	unchecked := map[string]bool{}
	note := func(kind, what string, err error) {
		unchecked[kind] = true
		msg := strings.TrimSpace(err.Error())
		if i := strings.IndexByte(msg, '\n'); i >= 0 {
			msg = msg[:i]
		}
		l.Notes = append(l.Notes, what+" not checked: "+msg)
	}
	var ds []Decision
	if d, err := s.push(); err != nil {
		note(Push, "the push", err)
	} else if d != nil {
		ds = append(ds, *d)
	}
	pend, err := loadPending(s.StateDir)
	if err != nil {
		return l, err
	}
	rec, err := s.recorded(pend, note)
	if err != nil {
		return l, err
	}
	ds = append(ds, rec...)
	if s.Cleanup != nil {
		cl, err := s.Cleanup()
		if err != nil {
			note(Cleanup, "cleanup", err)
		}
		ds = append(ds, cl...)
	}
	if s.Groom != nil {
		gr, err := s.Groom()
		if err != nil {
			note(Groom, "groom", err)
		}
		ds = append(ds, gr...)
	}
	if s.Lessons != nil {
		ls, err := s.Lessons()
		if err != nil {
			note(Lesson, "lessons", err)
		}
		ds = append(ds, ls...)
	}
	if s.Reviews != nil {
		rs, err := s.Reviews()
		if err != nil {
			note(Lesson, "the self-review", err)
		}
		ds = append(ds, rs...)
	}
	if s.GH != nil {
		prs, err := s.prs()
		if err != nil {
			note(PR, "PRs", err)
		}
		ds = append(ds, prs...)
	}

	var old []Decision
	if err := readJSON(listPath(s.StateDir), &old); err != nil {
		return l, err
	}
	seen := map[string]Decision{}
	for _, d := range old {
		seen[d.Key] = d
	}
	for i := range ds {
		d := &ds[i]
		if o, ok := seen[d.Key]; ok && !o.Since.IsZero() && (d.Since.IsZero() || o.Since.Before(d.Since)) {
			d.Since = o.Since
		}
		if d.Since.IsZero() {
			d.Since = now
		}
	}
	rank := func(k string) int { return slices.Index(order, k) }
	slices.SortStableFunc(ds, func(a, b Decision) int {
		if r := rank(a.Kind) - rank(b.Kind); r != 0 {
			return r
		}
		return strings.Compare(a.Key, b.Key)
	})
	l.Decisions = ds
	keep := append([]Decision{}, ds...)
	for _, o := range old { // a source that couldn't be read keeps its decisions' ages
		if unchecked[o.Kind] && !slices.ContainsFunc(ds, func(d Decision) bool { return d.Key == o.Key }) {
			o.Unchecked = true
			keep = append(keep, o)
		}
	}
	if err := writeJSON(listPath(s.StateDir), keep); err != nil {
		return l, err
	}
	return l, writeJSON(pendingPath(s.StateDir), pend)
}

var taskSubject = regexp.MustCompile(`^(?:Merge|Reapply) (T-[0-9]+):`)

// push is the integration branch's commits not on its upstream; none without an upstream.
func (s Sources) push() (*Decision, error) {
	up, err := s.Git("rev-parse", "--abbrev-ref", "--symbolic-full-name", s.Branch+"@{upstream}")
	if err != nil {
		return nil, nil // no upstream: nothing to push to
	}
	up = strings.TrimSpace(up)
	out, err := s.Git("rev-list", "--count", up+".."+s.Branch)
	if err != nil {
		return nil, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return nil, fmt.Errorf("rev-list: %q", out)
	}
	if n == 0 {
		return nil, nil
	}
	text := fmt.Sprintf("%s is %d commit%s ahead of %s", s.Branch, n, plural(n), up)
	if log, err := s.Git("log", "--format=%s", up+".."+s.Branch); err == nil {
		var ids []string
		for _, line := range strings.Split(log, "\n") {
			if m := taskSubject.FindStringSubmatch(line); m != nil && !slices.Contains(ids, m[1]) {
				ids = append(ids, m[1])
			}
		}
		if len(ids) > 0 {
			slices.Reverse(ids) // oldest first
			text += " (" + strings.Join(ids, ", ") + " merged)"
		}
	}
	remote, _, _ := strings.Cut(up, "/")
	return &Decision{Kind: Push, Key: "push", Text: text, Command: "git push " + remote + " " + s.Branch}, nil
}

// recorded is the refused merges and stopped plans still open; settled ones leave pend.
func (s Sources) recorded(pend map[string]*Pending, note func(kind, what string, err error)) ([]Decision, error) {
	var tasks map[string]*task.Task
	if s.Tasks != nil {
		ts, err := s.Tasks()
		if err != nil {
			return nil, err
		}
		tasks = map[string]*task.Task{}
		for _, t := range ts {
			tasks[t.ID] = t
		}
	}
	var loops map[string]coxswain.Loop
	if s.Loops != nil {
		if ls, err := s.Loops(); err != nil {
			note(Plan, "stopped plans", err)
		} else {
			loops = map[string]coxswain.Loop{}
			for _, l := range ls {
				loops[l.Namespace+"/"+l.Name] = l
			}
		}
	}
	var ds []Decision
	for key, p := range pend {
		open := true
		switch {
		case p.Kind == Merge && tasks != nil:
			t := tasks[strings.TrimPrefix(key, "merge:")]
			open = t != nil && t.State == task.Approved && t.NotPushed() == nil
		case p.Kind == Plan && loops != nil:
			l, ok := loops[strings.TrimPrefix(key, "plan:")]
			open = ok && l.Phase == "AwaitingApproval" && fmt.Sprintf("approval:%d:%d", l.Iteration, l.PlanAttempt) == p.Event
		}
		if !open {
			delete(pend, key)
			continue
		}
		ds = append(ds, Decision{Kind: p.Kind, Key: key, Text: p.Text, Command: p.Command, Since: p.At})
	}
	return ds, nil
}

// prs is the open PRs whose head commit is already in the integration branch. Closing them is
// the human's call (aw never acts on GitHub).
func (s Sources) prs() ([]Decision, error) {
	out, err := s.GH("pr", "list", "--state", "open", "--json", "number,headRefName,headRefOid", "--limit", "100")
	if err != nil {
		return nil, err
	}
	var prs []struct {
		Number int    `json:"number"`
		Head   string `json:"headRefName"`
		Oid    string `json:"headRefOid"`
	}
	if strings.TrimSpace(out) != "" {
		if err := json.Unmarshal([]byte(out), &prs); err != nil {
			return nil, fmt.Errorf("gh pr list: %v", err)
		}
	}
	var ds []Decision
	for _, pr := range prs {
		if pr.Oid == "" {
			continue
		}
		if _, err := s.Git("merge-base", "--is-ancestor", pr.Oid, s.Branch); err != nil {
			continue // not merged, or a commit this clone doesn't have
		}
		ds = append(ds, Decision{Kind: PR, Key: fmt.Sprintf("pr:%d", pr.Number),
			Text:    fmt.Sprintf("close #%d: its branch %s is merged into %s", pr.Number, pr.Head, s.Branch),
			Command: fmt.Sprintf("gh pr close %d", pr.Number)})
	}
	return ds, nil
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// Age is how long a decision has been open: new under a minute, then minutes, hours up to 48,
// then days.
func Age(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "new"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
}

// Format is the summary's first section and aw decisions' output: "Needs you (n):", one line
// per decision (kind, age, what, the command), then the notes.
func Format(l List, now time.Time) string {
	var b strings.Builder
	if len(l.Decisions) == 0 {
		b.WriteString("Needs you: nothing.\n")
	} else {
		fmt.Fprintf(&b, "Needs you (%d):\n", len(l.Decisions))
		tw := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
		for _, d := range l.Decisions {
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", d.Kind, Age(now.Sub(d.Since)), d.Text, d.Command)
		}
		tw.Flush()
	}
	for _, n := range l.Notes {
		fmt.Fprintf(&b, "  (%s)\n", n)
	}
	return b.String()
}
