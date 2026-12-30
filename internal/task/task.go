// Package task keeps the team's tasks as files and moves them through their states.
//
// Tasks live in <Dir>/T-<n>.md: YAML frontmatter followed by the description.
// Every write takes <Dir>/.lock (flock), so commands and mail never interleave.
package task

import (
	"agent-watch/internal/fsutil"
	"slices"
	"sync"

	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"gopkg.in/yaml.v3"
)

// ErrNotFound is returned when a task file doesn't exist.
var ErrNotFound = errors.New("task not found")

// Task states.
const (
	New              = "new"
	Assigned         = "assigned"
	InProgress       = "in-progress"
	InReview         = "in-review"
	ChangesRequested = "changes-requested"
	Approved         = "approved"
	InQA             = "in-qa"
	QAPassed         = "qa-passed"
	QAFailed         = "qa-failed"
	Accepted         = "accepted"
	Rejected         = "rejected"
	Blocked          = "blocked"
	Closed           = "closed"
)

// States lists every state, in workflow order.
var States = []string{New, Assigned, InProgress, InReview, ChangesRequested, Approved, InQA,
	QAPassed, QAFailed, Accepted, Rejected, Blocked, Closed}

// Event is one entry in a task's history.
type Event struct {
	At   time.Time `yaml:"at"`
	By   string    `yaml:"by"`
	From string    `yaml:"from,omitempty"`
	To   string    `yaml:"to,omitempty"`
	Note string    `yaml:"note,omitempty"`
}

// IsNote reports whether e is a progress note (D234), not something that happened to the task.
func (e Event) IsNote() bool { return e.To == "" }

// Task is one task file.
type Task struct {
	ID          string    `yaml:"id"`
	Title       string    `yaml:"title"`
	Type        string    `yaml:"type"` // task | bug
	State       string    `yaml:"state"`
	Owner       string    `yaml:"owner,omitempty"`
	Reviewer    string    `yaml:"reviewer,omitempty"`
	Spec        string    `yaml:"spec,omitempty"`
	Priority    string    `yaml:"priority,omitempty"` // urgent | normal | low; empty is normal (D163)
	After       []string  `yaml:"after,omitempty"`    // tasks that must be merged before aw assigns this one (D261)
	Branch      string    `yaml:"branch,omitempty"`   // set by Start for owners with a worktree
	Parent      string    `yaml:"parent,omitempty"`   // bugs: the task that failed QA
	Bugs        []string  `yaml:"bugs,omitempty"`
	BlockedFrom string    `yaml:"blocked_from,omitempty"`
	Unpushed    *Merge    `yaml:"unpushed,omitempty"` // merged, and not pushed yet (D233); read it with NotPushed
	Created     time.Time `yaml:"created"`
	Updated     time.Time `yaml:"updated"`
	History     []Event   `yaml:"history"`
	Notes       []Event   `yaml:"notes,omitempty"` // progress notes, with no From or To (D234); Since has them among the events
	Body        string    `yaml:"-"`
}

// Merge is a merge that nobody has been told of, as it isn't pushed yet (D233). It is never changed
// in place: tasks share it.
type Merge struct {
	Head  string    `yaml:"head"`            // the merge commit
	By    string    `yaml:"by"`              // who merged, and sends the merged mail
	Rules bool      `yaml:"rules,omitempty"` // merged by aw's rules (D174)
	At    time.Time `yaml:"at"`
}

// NotPushed is an open task's merge that waits for the push (D233), or nil.
func (t *Task) NotPushed() *Merge {
	if !t.Open() {
		return nil
	}
	return t.Unpushed
}

// StateWord is the state as aw shows it: "merged, not pushed" for an approved task whose merge waits
// for the push (D233).
func (t *Task) StateWord() string {
	if t.State == Approved && t.Unpushed != nil {
		return "merged, not pushed"
	}
	return t.State
}

// Priorities (D163). Empty means Normal, and normal is stored as empty.
const (
	Urgent = "urgent"
	Normal = "normal"
	Low    = "low"
)

// ValidPriority checks a priority: urgent, normal, low, or empty (normal).
func ValidPriority(p string) error {
	switch p {
	case "", Urgent, Normal, Low:
		return nil
	}
	return fmt.Errorf("unknown priority %q (priorities: urgent, normal, low)", p)
}

// Rank is a priority's sort key, lowest first: urgent 0, normal (or empty) 1, low 2. An unknown
// value ranks as normal. The dispatcher's queue orders by it (auto-loops A2).
func Rank(priority string) int {
	switch priority {
	case Urgent:
		return 0
	case Low:
		return 2
	}
	return 1
}

// Rank is the task's priority sort key (see Rank).
func (t *Task) Rank() int { return Rank(t.Priority) }

// stored is how a priority is written: normal is left out.
func stored(priority string) string {
	if priority == Normal {
		return ""
	}
	return priority
}

// Human is the operator, who may act on any task.
const Human = "human"

var terminal = map[string]bool{Accepted: true, Rejected: true, Closed: true}

// Open reports whether the task can still change state.
func (t *Task) Open() bool { return !terminal[t.State] }

// resolved reports whether a bug no longer stands in the way of its parent:
// it has been merged (or got further), or was closed or rejected.
func resolved(state string) bool {
	switch state {
	case InQA, QAPassed, QAFailed, Accepted, Rejected, Closed:
		return true
	}
	return false
}

var idRE = regexp.MustCompile(`^T-[1-9][0-9]{0,8}$`)

// ValidID checks that id has the form T-<n>.
func ValidID(id string) error {
	if !idRE.MatchString(id) {
		return fmt.Errorf("task id %q: want T-<n>, e.g. T-7", id)
	}
	return nil
}

// ValidTitle checks that a title is one non-empty line of at most 120 runes.
func ValidTitle(title string) error {
	switch {
	case strings.TrimSpace(title) == "":
		return errors.New("task title is empty")
	case strings.ContainsAny(title, "\r\n"):
		return errors.New("task title must be one line")
	case utf8.RuneCountInString(title) > 120:
		return fmt.Errorf("task title is %d characters, the limit is 120", utf8.RuneCountInString(title))
	}
	return nil
}

type move struct {
	from []string
	to   string
}

// moves is the transition table: which kinds move a task, from where, to where.
var moves = map[string]move{
	"review-request":    {[]string{Assigned, InProgress, ChangesRequested}, InReview},
	"changes-requested": {[]string{InReview, Approved}, ChangesRequested}, // from approved: merge conflict (D12)
	"approved":          {[]string{InReview}, Approved},
	"merged":            {[]string{Approved}, InQA},
	"qa-passed":         {[]string{InQA}, QAPassed},
	"qa-failed":         {[]string{InQA}, QAFailed},
	"accepted":          {[]string{QAPassed}, Accepted},
	"rejected":          {[]string{QAPassed}, Rejected},
	"blocked":           {[]string{New, Assigned, InProgress, InReview, ChangesRequested, Approved, InQA, QAPassed, QAFailed}, Blocked},
}

// MovesTask reports whether mail of kind moves a task (or, as task, hands one over), so its
// recipient has to act on it: the watcher always wakes them for it (D204).
func MovesTask(kind string) bool {
	_, ok := moves[kind]
	return ok || kind == "task"
}

// Movers are the agents whose move the task is in its state (D51), by who holds each capability;
// nil when nobody's: it is finished, or has no owner or reviewer to act. The watcher reminds them,
// and Hears mails them.
func (t *Task) Movers(holders func(capability string) []string) []string {
	one := func(name string) []string {
		if name == "" {
			return nil
		}
		return []string{name}
	}
	switch t.State {
	case Assigned, InProgress, ChangesRequested:
		return one(t.Owner)
	case InReview:
		return one(t.Reviewer)
	case Approved:
		return holders("merge")
	case InQA:
		return holders("qa")
	case QAPassed:
		return holders("accept")
	case New, Blocked, QAFailed:
		return holders("task.manage")
	}
	return nil
}

// Routed reports whether aw, not the sender, decides who gets mail of kind about a task (D232):
// every kind that moves one, but review-request, whose sender picks the reviewer.
func Routed(kind string) bool {
	_, ok := moves[kind]
	return ok && kind != "review-request"
}

// Hears is who gets mail of a Routed kind that by sends about t (D232): whoever has to act once it
// has moved t. That is the human when nobody on the team can, and never by itself. Nobody hears of
// accepted, which ends the task. rejected ends it too, but the managers decide what comes next.
func (t *Task) Hears(by, kind string, holders func(capability string) []string) []string {
	after := *t
	after.State = moves[kind].to
	var who []string
	switch after.State {
	case Accepted:
		return nil
	case Rejected:
		who = holders("task.manage")
	default:
		who = after.Movers(holders)
	}
	if len(who) == 0 {
		who = []string{Human}
	}
	return slices.DeleteFunc(slices.Clone(who), func(n string) bool { return n == by })
}

// Next returns the state a message of kind moves a task in state to.
// moves is false for kinds that don't change state. A refused move returns an error saying why.
func Next(state, kind string) (to string, moved bool, err error) {
	m, ok := moves[kind]
	if !ok {
		return state, false, nil
	}
	if terminal[state] {
		return "", false, fmt.Errorf("can't send %s: the task is %s (finished)", kind, state)
	}
	for _, f := range m.from {
		if f == state {
			return m.to, true, nil
		}
	}
	return "", false, fmt.Errorf("%s is not allowed while the task is %s (only from %s)", kind, state, strings.Join(m.from, ", "))
}

// Board is the set of tasks in Dir.
type Board struct {
	Dir string
	Now func() time.Time
	// Can, if set, reports whether agent has a capability; it turns on kind permissions (Allowed).
	Can func(agent, capability string) bool
	// MayAnnounce, if set, is asked before an agent or the watcher sends merged about a task whose
	// merge waits for the push (D233).
	MayAnnounce func(*Merge) error
	check       func(*Task) error // see If
}

// If is the board, with every change of a task refused when ok returns an error for the task as it is.
// ok is asked under the lock, so nothing happens to the task between it and the change (D244).
func (b *Board) If(ok func(*Task) error) *Board {
	c := *b
	c.check = ok
	return &c
}

// StillBlocked says why the task isn't as it was when it was blocked and its history had events
// entries, or nil (D244).
func (t *Task) StillBlocked(events int) error {
	if err := blocked(t); err != nil {
		return err
	}
	if len(t.History) != events {
		return errors.New("it changed meanwhile (still blocked), so nothing was done: look at it again")
	}
	return nil
}

func blocked(t *Task) error {
	if t.State != Blocked {
		return fmt.Errorf("the task is not blocked (it is %s)", t.State)
	}
	return nil
}

// BlockedBy is the event that last blocked the task, and its reason, which may be "".
func (t *Task) BlockedBy() (e Event, why string, ok bool) {
	for i := len(t.History) - 1; i >= 0; i-- {
		if e := t.History[i]; e.To == Blocked && e.From != Blocked {
			why, _ := strings.CutPrefix(e.Note, "blocked")
			return e, strings.TrimSpace(strings.TrimPrefix(why, ":")), true
		}
	}
	return Event{}, "", false
}

// UnblocksTo is the state a blocked task goes back to when it is unblocked. state is another task's
// state, false if it can't be read.
func (t *Task) UnblocksTo(state func(id string) (string, bool)) string {
	if t.BlockedFrom == "" {
		return New
	}
	if t.BlockedFrom != QAFailed || len(t.Bugs) == 0 {
		return t.BlockedFrom
	}
	// D188: a qa-failed task blocked to wait for its bugs goes back to qa if they were all
	// resolved meanwhile: settleParent only moves a task that's in qa-failed.
	for _, id := range t.Bugs {
		if s, ok := state(id); !ok || !resolved(s) {
			return QAFailed
		}
	}
	return InQA
}

// Allowed says whether by may send a message of kind about t (D11, D12).
// can reports whether by has a capability. The human may send anything.
func Allowed(t *Task, by, kind string, can func(capability string) bool) error {
	if by == Human {
		return nil
	}
	if by == "watcher" && (kind == "merged" || kind == "changes-requested" && t.State == Approved) {
		return nil // D174: merging by rules with no merge holder
	}
	if by == "watcher" && (kind == "qa-passed" && t.State == InQA || kind == "accepted" && t.State == QAPassed) {
		return nil // D175: merged by rules, with no qa agent
	}
	need := func(capability string) error {
		if can(capability) {
			return nil
		}
		return fmt.Errorf("%s can't send %s: it needs the %s capability", by, kind, capability)
	}
	switch kind {
	case "review-request":
		if by != t.Owner {
			return fmt.Errorf("%s can't send review-request for %s: only its owner (%s) can", by, t.ID, t.Owner)
		}
	case "approved", "changes-requested":
		if kind == "changes-requested" && t.State == Approved {
			return need("merge") // a merge conflict sends it back (D12)
		}
		if err := need("review"); err != nil {
			return err
		}
		if t.Reviewer != "" && by != t.Reviewer {
			return fmt.Errorf("%s can't send %s for %s: its reviewer is %s", by, kind, t.ID, t.Reviewer)
		}
	case "merged":
		return need("merge")
	case "qa-passed", "qa-failed":
		return need("qa")
	case "accepted", "rejected":
		return need("accept")
	}
	return nil
}

func (b *Board) now() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

// lock takes the board's exclusive lock; call the returned func to release it.
func (b *Board) lock() (func(), error) {
	if err := os.MkdirAll(b.Dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(b.Dir, ".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

func (b *Board) path(id string) string { return filepath.Join(b.Dir, id+".md") }

func num(id string) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(id, "T-"))
	return n
}

// nextID reads and bumps the counter. IDs are never reused: the counter is at least
// one more than the highest existing task, even if .next is lost. Call with the lock held.
func (b *Board) nextID() (string, error) {
	counter := filepath.Join(b.Dir, ".next")
	n := 1
	if raw, err := os.ReadFile(counter); err == nil {
		if v, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil && v > n {
			n = v
		}
	}
	ids, err := b.ids()
	if err != nil {
		return "", err
	}
	if len(ids) > 0 && num(ids[len(ids)-1]) >= n {
		n = num(ids[len(ids)-1]) + 1
	}
	if err := writeAtomic(counter, []byte(strconv.Itoa(n+1)+"\n")); err != nil {
		return "", err
	}
	return "T-" + strconv.Itoa(n), nil
}

// ids lists the task IDs that have files, in number order. Other files are ignored.
func (b *Board) ids() ([]string, error) {
	ents, err := os.ReadDir(b.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range ents {
		id, ok := strings.CutSuffix(e.Name(), ".md")
		if ok && ValidID(id) == nil {
			out = append(out, id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return num(out[i]) < num(out[j]) })
	return out, nil
}

// parsedTasks holds the last parse of each task file, by path, with the bytes it came from: the
// TUI lists every task each second, and parsing is the cost, not reading.
var parsedTasks sync.Map

type parsedTask struct {
	raw string
	t   *Task
}

// parseCached parses raw, the content of the task file at p, unless it is what was parsed last
// time. The caller gets its own copy, slices included, since callers change tasks.
func parseCached(p string, raw []byte) (*Task, error) {
	if v, ok := parsedTasks.Load(p); ok && v.(parsedTask).raw == string(raw) {
		return v.(parsedTask).t.clone(), nil
	}
	t, err := parse(raw)
	if err != nil {
		return nil, err
	}
	parsedTasks.Store(p, parsedTask{raw: string(raw), t: t.clone()})
	return t, nil
}

func (t *Task) clone() *Task {
	c := *t
	c.Bugs = slices.Clone(t.Bugs)
	c.After = slices.Clone(t.After)
	c.History = slices.Clone(t.History)
	c.Notes = slices.Clone(t.Notes)
	return &c
}

func (b *Board) read(id string) (*Task, error) {
	if err := ValidID(id); err != nil {
		return nil, err
	}
	p := b.path(id)
	raw, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("task %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	t, err := parseCached(p, raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	return t, nil
}

func parse(raw []byte) (*Task, error) {
	rest, ok := bytes.CutPrefix(raw, []byte("---\n"))
	if !ok {
		return nil, errors.New("missing frontmatter")
	}
	front, body, ok := bytes.Cut(rest, []byte("\n---\n"))
	if !ok {
		return nil, errors.New("unterminated frontmatter")
	}
	var t Task
	if err := yaml.Unmarshal(front, &t); err != nil {
		return nil, err
	}
	if t.ID == "" || t.State == "" {
		return nil, errors.New("frontmatter needs id and state")
	}
	t.Body = string(body)
	return &t, nil
}

func (b *Board) write(t *Task) error {
	front, err := yaml.Marshal(t)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	buf.WriteString("---\n")
	buf.Write(front)
	buf.WriteString("---\n")
	buf.WriteString(t.Body)
	return writeAtomic(b.path(t.ID), buf.Bytes())
}

func writeAtomic(path string, data []byte) error { return fsutil.WriteAtomic(path, data, 0o644) } // D132

// record appends a history event and moves the task to `to` (which may equal its state).
func (b *Board) record(t *Task, by, to, note string) {
	now := b.now()
	t.History = append(t.History, Event{At: now, By: by, From: t.State, To: to, Note: note})
	t.State, t.Updated = to, now
}

// New creates a task in state new and assigns its ID.
func (b *Board) New(by string, t Task) (*Task, error) {
	unlock, err := b.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	return b.create(by, t)
}

func (b *Board) create(by string, t Task) (*Task, error) {
	if err := ValidTitle(t.Title); err != nil {
		return nil, err
	}
	if err := ValidPriority(t.Priority); err != nil {
		return nil, err
	}
	id, err := b.nextID()
	if err != nil {
		return nil, err
	}
	after, err := b.checkAfter(id, t.After)
	if err != nil {
		return nil, err
	}
	k := Task{ID: id, Title: t.Title, Type: "task", Spec: t.Spec, Priority: stored(t.Priority), After: after, Body: t.Body, Created: b.now()}
	k.Updated = k.Created
	k.History = []Event{{At: k.Created, By: by, To: New}}
	k.State = New
	if k.Body != "" && !strings.HasSuffix(k.Body, "\n") {
		k.Body += "\n"
	}
	return &k, b.write(&k)
}

// Report files a bug against parent.
func (b *Board) Report(by, parent string, t Task) (*Task, error) {
	unlock, err := b.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	p, err := b.read(parent)
	if err != nil {
		return nil, err
	}
	if err := ValidTitle(t.Title); err != nil {
		return nil, err
	}
	bug, err := b.create(by, t)
	if err != nil {
		return nil, err
	}
	bug.Type, bug.Parent = "bug", p.ID
	if err := b.write(bug); err != nil {
		return nil, err
	}
	p.Bugs = append(p.Bugs, bug.ID)
	p.Updated = b.now()
	return bug, b.write(p)
}

// Get reads one task.
func (b *Board) Get(id string) (*Task, error) { return b.read(id) }

// List returns every task, ordered by number.
func (b *Board) List() ([]*Task, error) {
	ids, err := b.ids()
	if err != nil {
		return nil, err
	}
	out := make([]*Task, 0, len(ids))
	for _, id := range ids {
		t, err := b.read(id)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

// update runs change on task id under the lock and saves the result if change recorded an event.
// after, if set, runs once change succeeded and before saving; its error cancels the save.
func (b *Board) update(id string, change func(*Task) error, after func() error) (*Task, error) {
	unlock, err := b.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	t, err := b.read(id)
	if err != nil {
		return nil, err
	}
	if b.check != nil {
		if err := b.check(t); err != nil {
			return nil, fmt.Errorf("%s: %w", id, err)
		}
	}
	events := len(t.History)
	if err := change(t); err != nil {
		return nil, fmt.Errorf("%s: %w", id, err)
	}
	if after != nil {
		if err := after(); err != nil {
			return nil, err
		}
	}
	if len(t.History) == events { // nothing changed (a kind that doesn't move tasks)
		return t, nil
	}
	if err := b.write(t); err != nil {
		return nil, err
	}
	return t, b.settleParent(t)
}

// settleParent returns a bug's parent from qa-failed to in-qa once all its bugs are resolved.
// Call with the lock held.
func (b *Board) settleParent(bug *Task) error {
	if bug.Parent == "" || !resolved(bug.State) {
		return nil
	}
	p, err := b.read(bug.Parent)
	if err != nil || p.State != QAFailed {
		return err
	}
	for _, id := range p.Bugs {
		other := bug
		if id != bug.ID {
			if other, err = b.read(id); err != nil {
				return err
			}
		}
		if !resolved(other.State) {
			return nil
		}
	}
	b.record(p, bug.History[len(bug.History)-1].By, InQA, "all bugs resolved (last: "+bug.ID+")")
	return b.write(p)
}

func open(t *Task) error {
	if !t.Open() {
		return fmt.Errorf("the task is %s (finished)", t.State)
	}
	return nil
}

// Assign sets the owner (and reviewer, if given). A new task becomes assigned.
func (b *Board) Assign(by, id, owner, reviewer string) (*Task, error) {
	return b.update(id, func(t *Task) error {
		if err := open(t); err != nil {
			return err
		}
		to := t.State
		if to == New {
			to = Assigned
		}
		t.Owner = owner
		if reviewer != "" {
			t.Reviewer = reviewer
		}
		b.record(t, by, to, "owner "+owner)
		return nil
	}, nil)
}

// Start moves the owner's task to in-progress. hook, if set, runs under the lock before
// saving (it may set t.Branch); if it fails, the task doesn't start.
func (b *Board) Start(by, id string, hook func(*Task) error) (*Task, error) {
	return b.update(id, func(t *Task) error {
		if t.State != Assigned && t.State != ChangesRequested {
			return fmt.Errorf("can't start a task that is %s (only from %s, %s)", t.State, Assigned, ChangesRequested)
		}
		if by != t.Owner && by != Human {
			return fmt.Errorf("only the owner (%s) can start it", t.Owner)
		}
		if hook != nil {
			if err := hook(t); err != nil {
				return err
			}
		}
		b.record(t, by, InProgress, "start")
		return nil
	}, nil)
}

func (b *Board) apply(t *Task, by, kind, note string) error {
	to, moved, err := Next(t.State, kind)
	if err != nil || !moved {
		return err
	}
	if b.Can != nil {
		if err := Allowed(t, by, kind, func(c string) bool { return b.Can(by, c) }); err != nil {
			return err
		}
	}
	if kind == "merged" && by != Human && t.Unpushed != nil && b.MayAnnounce != nil {
		if err := b.MayAnnounce(t.Unpushed); err != nil {
			return err
		}
	}
	from := t.State
	if note == "" {
		note = kind
	} else {
		note = kind + ": " + note
	}
	b.record(t, by, to, note)
	if to == Blocked {
		t.BlockedFrom = from
	} else {
		t.Unpushed = nil // announced, or sent back: the next merge is another one
	}
	return nil
}

// Retry starts an in-progress task's work over (a remote agent's failed Loop, D122): hook runs
// under the lock, and on success a retry event is recorded; the task stays in-progress.
func (b *Board) Retry(by, id string, hook func(*Task) error) (*Task, error) {
	return b.RetryAs(by, id, "retry", hook)
}

// RetryAs is Retry with its own history note, such as aw's own retry of a Loop that failed for
// infrastructure reasons (D150).
func (b *Board) RetryAs(by, id, note string, hook func(*Task) error) (*Task, error) {
	return b.update(id, func(t *Task) error {
		if t.State != InProgress {
			return fmt.Errorf("can't retry a task that is %s (only %s)", t.State, InProgress)
		}
		if err := hook(t); err != nil {
			return err
		}
		b.record(t, by, InProgress, note)
		return nil
	}, nil)
}

// SetBranch records the branch a task's work is on, without moving it (a remote agent's
// branch is known only once coxswain delivers it, D116). Setting the same branch again is a
// no-op: no history event, nothing saved (D157).
func (b *Board) SetBranch(by, id, branch string) error {
	_, err := b.update(id, func(t *Task) error {
		if t.Branch == branch {
			return nil // already set (D157): no duplicate history line
		}
		t.Branch = branch
		b.record(t, by, t.State, "branch "+branch) // an event, so the change is saved
		return nil
	}, nil)
	return err
}

// SetPriority changes an open task's priority, with a history event; the state doesn't move.
// The same priority again records nothing (D163).
func (b *Board) SetPriority(by, id, priority string) (*Task, error) {
	if err := ValidPriority(priority); err != nil {
		return nil, err
	}
	return b.update(id, func(t *Task) error {
		if err := open(t); err != nil {
			return err
		}
		if t.Priority == stored(priority) {
			return nil
		}
		t.Priority = stored(priority)
		note := priority
		if note == "" {
			note = Normal
		}
		b.record(t, by, t.State, "priority "+note)
		return nil
	}, nil)
}

// SetAfter sets the tasks that must be merged before aw assigns an open task by itself (D261); none
// clears them. It doesn't stop anyone from assigning the task by hand.
func (b *Board) SetAfter(by, id string, after []string) (*Task, error) {
	return b.update(id, func(t *Task) error {
		if err := open(t); err != nil {
			return err
		}
		ids, err := b.checkAfter(id, after)
		if err != nil {
			return err
		}
		t.After = ids
		note := "after nothing"
		if len(ids) > 0 {
			note = "after " + strings.Join(ids, ", ")
		}
		b.record(t, by, t.State, note)
		return nil
	}, nil)
}

// checkAfter returns the tasks id comes after without repeats, or an error when one doesn't exist or
// comes after id itself, as neither could ever be assigned then.
func (b *Board) checkAfter(id string, after []string) ([]string, error) {
	var ids []string
	for _, a := range after {
		if slices.Contains(ids, a) {
			continue
		}
		if a == id {
			return nil, fmt.Errorf("%s can't come after itself", id)
		}
		seen := map[string]bool{}
		for todo := []string{a}; len(todo) > 0; {
			next := todo[0]
			todo = todo[1:]
			if seen[next] {
				continue
			}
			seen[next] = true
			t, err := b.read(next)
			if err != nil {
				return nil, fmt.Errorf("after %s: %w", next, err)
			}
			if slices.Contains(t.After, id) {
				return nil, fmt.Errorf("%s can't come after %s: %s comes after %s", id, a, next, id)
			}
			todo = append(todo, t.After...)
		}
		ids = append(ids, a)
	}
	return ids, nil
}

// Merged reports whether the task's work is in the integration branch: it is merged and announced, or
// got further. A task closed after its merge counts, one closed or rejected instead doesn't (D261).
func (t *Task) Merged() bool {
	state := t.State
	if state == Closed && len(t.History) > 0 {
		state = t.History[len(t.History)-1].From
	}
	switch state {
	case InQA, QAPassed, Accepted:
		return true
	}
	return false
}

// Hold records that by merged a task, which nobody is told until the merge is pushed (D233). The
// task stays where it is.
func (b *Board) Hold(by, id string, m Merge) (*Task, error) {
	return b.update(id, func(t *Task) error {
		if t.State != Approved {
			return fmt.Errorf("the task is %s, not %s", t.State, Approved)
		}
		m.By, m.At = by, b.now()
		t.Unpushed = &m
		b.record(t, by, t.State, fmt.Sprintf("merged, not pushed: %.10s", m.Head))
		return nil
	}, nil)
}

// Unhold forgets the merge head, which was undone before the push; why goes in the history. It does
// nothing if the task has another merge by now, or none.
func (b *Board) Unhold(by, id, head, why string) (*Task, error) {
	return b.update(id, func(t *Task) error {
		if t.Unpushed == nil || t.Unpushed.Head != head {
			return nil
		}
		t.Unpushed = nil
		b.record(t, by, t.State, "not announced: "+why)
		return nil
	}, nil)
}

// waitNote starts the history note of a wait (D171).
const waitNote = "waiting: "

// Wait records that a new or blocked task waits for something outside the team (D171), such as
// a release cut or another task merging, so the watcher stops nudging and escalating about it.
// The wait lasts until anything else happens to the task.
func (b *Board) Wait(by, id, until string) (*Task, error) {
	until = strings.TrimSpace(until)
	if until == "" {
		return nil, errors.New("say what the task waits for")
	}
	return b.update(id, func(t *Task) error {
		if t.State != New && t.State != Blocked {
			return fmt.Errorf("only a new or blocked task can wait (it is %s)", t.State)
		}
		b.record(t, by, t.State, waitNote+until)
		return nil
	}, nil)
}

// Waiting is what the task waits for (D171), or "": a wait is the task's last event.
func (t *Task) Waiting() string {
	if len(t.History) == 0 {
		return ""
	}
	if w, ok := strings.CutPrefix(t.History[len(t.History)-1].Note, waitNote); ok {
		return w
	}
	return ""
}

// onHuman matches a wait on the human: its text starts with "human" or "the human" (D210).
var onHuman = regexp.MustCompile(`(?i)^(the )?human\b`)

// WaitsForHuman reports whether the task waits for the human, and since when: the first such wait
// since the task last moved, so asking again doesn't make it look new (D210).
func (t *Task) WaitsForHuman() (since time.Time, ok bool) {
	if !onHuman.MatchString(t.Waiting()) {
		return time.Time{}, false
	}
	for i := len(t.History) - 1; i >= 0; i-- {
		e := t.History[i]
		if e.From != e.To {
			break
		}
		if w, is := strings.CutPrefix(e.Note, waitNote); is {
			if !onHuman.MatchString(w) {
				break
			}
			since = e.At
		}
	}
	return since, true
}

// Block moves a task to blocked, remembering where it was.
func (b *Board) Block(by, id, note string) (*Task, error) {
	return b.update(id, func(t *Task) error { return b.apply(t, by, "blocked", note) }, nil)
}

// Unblock returns a blocked task to the state it was blocked from.
func (b *Board) Unblock(by, id string) (*Task, error) {
	return b.update(id, func(t *Task) error {
		if err := blocked(t); err != nil {
			return err
		}
		to := t.UnblocksTo(func(id string) (string, bool) {
			o, err := b.read(id)
			if err != nil {
				return "", false
			}
			return o.State, true
		})
		t.BlockedFrom = ""
		b.record(t, by, to, "unblock")
		return nil
	}, nil)
}

// Amend appends text to an open task's description, as a dated amendment by by (D145). The
// description is what a builder, or a remote agent's next Loop, is told, so this is how to change
// a task once it's been created. The history notes the amendment; the state doesn't move.
func (b *Board) Amend(by, id, text string) (*Task, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, errors.New("nothing to amend with: give the text")
	}
	return b.update(id, func(t *Task) error {
		if err := open(t); err != nil {
			return err
		}
		now := b.now()
		t.Body = strings.TrimRight(t.Body, "\n") + fmt.Sprintf("\n\n## Amendment (%s, %s)\n\n%s\n", by, now.UTC().Format(time.RFC3339), text)
		first, _, _ := strings.Cut(text, "\n")
		if r := []rune(first); len(r) > 60 {
			first = string(r[:60]) + "…"
		}
		b.record(t, by, t.State, "amend: "+first)
		return nil
	}, nil)
}

// Note adds by's progress note to an open task (D234). It is kept apart from the history, and Updated
// stays, so nothing that asks when the task last moved, or what happened to it last, sees a note: a
// builder that writes notes but doesn't move is still found, and a wait goes on.
func (b *Board) Note(by, id, text string) (*Task, error) {
	text = strings.ReplaceAll(strings.ToValidUTF8(text, string(utf8.RuneError)), "\r\n", "\n")
	text = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1 // a terminal would obey it
		}
		return r
	}, ansi.Strip(text)))
	if text == "" {
		return nil, errors.New("the note is empty: say it with -m \"...\"")
	}
	unlock, err := b.lock()
	if err != nil {
		return nil, err
	}
	defer unlock()
	t, err := b.read(id)
	if err != nil {
		return nil, err
	}
	if err := b.MayNote(t, by); err != nil {
		return nil, fmt.Errorf("%s: %w", id, err)
	}
	t.Notes = append(t.Notes, Event{At: b.now(), By: by, Note: text})
	return t, b.write(t)
}

// MayNote says why by can't write a note on t, or nil (D234): it is for whoever has the task,
// reviews it or handles it on its way, and the human.
func (b *Board) MayNote(t *Task, by string) error {
	if err := open(t); err != nil {
		return err
	}
	if by == Human || by != "" && (by == t.Owner || by == t.Reviewer) || b.Can == nil {
		return nil
	}
	for _, c := range []string{"task.manage", "merge", "qa", "accept"} {
		if b.Can(by, c) {
			return nil
		}
	}
	return fmt.Errorf("%s can't write a note on it: its owner, its reviewer and those who manage, merge, test or accept tasks can", by)
}

// Since is what happened to the task after its first events and notes, both in the order they were
// written (D234). Since(0, 0) is all of it.
func (t *Task) Since(events, notes int) []Event {
	hs, ns := t.History[min(events, len(t.History)):], t.Notes[min(notes, len(t.Notes)):]
	out := make([]Event, 0, len(hs)+len(ns))
	for _, e := range hs {
		for len(ns) > 0 && ns[0].At.Before(e.At) {
			out, ns = append(out, ns[0]), ns[1:]
		}
		out = append(out, e)
	}
	return append(out, ns...)
}

// Creator is who made the task: its first history entry's author ("human", an agent, or the
// watcher).
func (t *Task) Creator() string {
	if len(t.History) == 0 {
		return ""
	}
	return t.History[0].By
}

// mayClose is the close rule (D202, scheduled-jobs Open question 5): only the human closes a task
// the human created. An agent (the orchestrator, with task.manage, which the CLI checks) may close
// one it or another agent or aw created, and any of those as a duplicate; a task the human made
// it can only propose for closing.
func mayClose(t *Task, by string) error {
	if by != Human && t.Creator() == Human {
		return fmt.Errorf("it was created by the human, so only the human can close it: propose it instead "+
			"(aw mail send human --task %s -s \"Close %s?\" -m \"why\")", t.ID, t.ID)
	}
	return nil
}

// Close ends an open task without finishing it. A task the human created is closed only by the
// human (D202).
func (b *Board) Close(by, id, note string) (*Task, error) {
	return b.update(id, func(t *Task) error {
		if err := open(t); err != nil {
			return err
		}
		if err := mayClose(t, by); err != nil {
			return err
		}
		t.BlockedFrom = ""
		b.record(t, by, Closed, strings.TrimSpace("close "+note))
		return nil
	}, nil)
}

// CloseDuplicate closes task id as a duplicate of task of, which must exist and be open (D202).
// The history notes "close: duplicate of T-y", then note if any. Close's rule applies.
func (b *Board) CloseDuplicate(by, id, of, note string) (*Task, error) {
	if err := ValidID(of); err != nil {
		return nil, err
	}
	if of == id {
		return nil, fmt.Errorf("%s can't be a duplicate of itself", id)
	}
	return b.update(id, func(t *Task) error {
		if err := open(t); err != nil {
			return err
		}
		if err := mayClose(t, by); err != nil {
			return err
		}
		other, err := b.read(of)
		if err != nil {
			return err
		}
		if !other.Open() {
			return fmt.Errorf("%s is %s: a duplicate is closed in favour of an open task", of, other.State)
		}
		msg := "close: duplicate of " + of
		if note = strings.TrimSpace(note); note != "" {
			msg += ": " + note
		}
		t.BlockedFrom = ""
		b.record(t, by, Closed, msg)
		return nil
	}, nil)
}

// OnMail checks that a message of kind may be sent about task id, calls deliver,
// and then saves the state change, all under the task lock.
// If the check fails, deliver is not called; if deliver fails, nothing is saved.
func (b *Board) OnMail(by, id, kind, note string, deliver func() error) error {
	_, err := b.update(id, func(t *Task) error { return b.apply(t, by, kind, note) }, deliver)
	return err
}
