// Package cleanup is the built-in scheduled job "cleanup" (D200, scheduled-jobs S1): what aw
// created, aw removes once it's no longer used, and only by rules that can't lose work. Each kind
// has a safe rule, checked again at the moment aw acts, and a rule for what goes to the human
// instead. A kind does nothing by itself until the human arms it: its first run is a dry run,
// which the summary asks about ("first run: remove 2 worktrees (180 MB) …", aw cleanup
// --approve). Nothing here uses an LLM, and nothing acts outside the project's .aw dir and its
// git repository: scratchpads are only reported, and nothing touches GitHub.
//
// .aw/state/cleanup.json keeps the armed kinds, the last dry run (what --approve may remove),
// what needs the human, and the recent runs' totals for the summary.
package cleanup

import (
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"agent-watch/internal/decisions"
	"agent-watch/internal/fsutil"
	"agent-watch/internal/task"
)

// The kinds. Scratch is report only (the human's decision): never an item, never armed.
const (
	Worktrees = "worktrees"
	Branches  = "branches"
	Prune     = "prune"
	Mail      = "mail"
	Logs      = "logs"
	Runs      = "runs"
	Scratch   = "scratch"
)

// Kinds are the kinds aw can be armed to do, in the order they're shown and done.
var Kinds = []string{Worktrees, Branches, Prune, Mail, Logs, Runs}

// ScratchAge is how old a scratchpad folder is before it's counted for the human.
const ScratchAge = 7 * 24 * time.Hour

// Item is one thing a kind's safe rule allows aw to remove. Key is stable across runs: the
// worktree's agent, the branch, the path under .aw (prune), the mailbox, the file under
// .aw/state (logs) or .aw/state/runs (runs).
type Item struct {
	Kind  string `json:"kind"`
	Key   string `json:"key"`
	Why   string `json:"why"`
	Bytes int64  `json:"bytes,omitempty"`
	Count int    `json:"count,omitempty"` // mail: messages
}

func (it Item) id() string { return it.Kind + ":" + it.Key }

// Ask is something only the human can settle, with the command to look or act. Kind is
// worktree, branch or scratch; Key is the decision's key ("cleanup:worktree:builder-3").
type Ask struct {
	Kind    string `json:"kind"`
	Key     string `json:"key"`
	Text    string `json:"text"`
	Command string `json:"command"`
}

// Plan is what the safe rules allow now, what needs the human, and notes on what couldn't be
// checked.
type Plan struct {
	Items []Item   `json:"items"`
	Asks  []Ask    `json:"asks"`
	Notes []string `json:"notes,omitempty"`
}

// Result is what Do did: the plan it worked from (made at that moment), the items done, the
// items asked for that no longer pass their rule (left alone), and failures.
type Result struct {
	Plan    Plan
	Done    []Item
	Skipped []Item
	Errors  []string
}

// Cleaner works out and does one project's cleanup.
type Cleaner struct {
	Root   string // the project root: the main checkout
	Home   string // its .aw dir
	Branch string // the integration branch
	// Agent says whether an agent is in the team, and whether it runs remotely now.
	Agent func(name string) (inTeam, remote bool)
	Tasks func() ([]*task.Task, error) // nil: every branch counts as having no task
	// Keep: finished tasks' merged branches and aw run records older than this go. LogKeep: rotated
	// logs older than this go. LogMax: a jsonl log bigger than this is rotated.
	Keep, LogKeep time.Duration
	LogMax        int64
	// Mail runs aw mail purge's rules over every mailbox: per mailbox, the stale messages,
	// marked read unless dry.
	Mail func(dry bool) (map[string]int, error)
	// ScratchDir holds Claude Code's scratchpads (/tmp/claude-<uid>/s): only reported.
	ScratchDir string
	Now        func() time.Time
}

func (c *Cleaner) stateDir() string { return filepath.Join(c.Home, "state") }

func (c *Cleaner) git(dir string, args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// inside reports whether path is dir or under it, both made absolute and with symlinks resolved
// where they exist. Nothing outside the project's .aw is ever removed.
func inside(path, dir string) bool {
	real := func(p string) string {
		p, _ = filepath.Abs(p)
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		if r, err := filepath.EvalSymlinks(filepath.Dir(p)); err == nil {
			return filepath.Join(r, filepath.Base(p))
		}
		return filepath.Clean(p)
	}
	for _, d := range []string{dir, real(dir)} {
		d, _ = filepath.Abs(d)
		for _, p := range []string{path, real(path)} {
			if rel, err := filepath.Rel(d, p); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") && rel != "." {
				return true
			}
		}
	}
	return false
}

// rel is p relative to the project root when it's under it (for the commands shown).
func (c *Cleaner) rel(p string) string {
	if r, err := filepath.Rel(c.Root, p); err == nil && !strings.HasPrefix(r, "..") {
		return r
	}
	return p
}

// worktree is one entry of git worktree list --porcelain.
type worktree struct {
	path, branch string
	prunable     bool
}

func (c *Cleaner) worktrees() ([]worktree, error) {
	out, err := c.git(c.Root, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var ws []worktree
	for _, block := range strings.Split(out, "\n\n") {
		var w worktree
		for _, line := range strings.Split(block, "\n") {
			k, v, _ := strings.Cut(line, " ")
			switch k {
			case "worktree":
				w.path = v
			case "branch":
				w.branch = strings.TrimPrefix(v, "refs/heads/")
			case "prunable":
				w.prunable = true
			}
		}
		if w.path != "" {
			ws = append(ws, w)
		}
	}
	return ws, nil
}

func registered(ws []worktree, dir string) bool {
	for _, w := range ws {
		if w.path == dir || sameDir(w.path, dir) {
			return true
		}
	}
	return false
}

func sameDir(a, b string) bool {
	ia, err1 := os.Stat(a)
	ib, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(ia, ib)
}

// worktreeBlocked is why a worktree mustn't be removed, or "": uncommitted changes or untracked
// files (ignored ones don't count), or commits that are on neither the integration branch nor
// any remote-tracking branch. Anything that can't be checked blocks it.
func (c *Cleaner) worktreeBlocked(dir string) string {
	st, err := c.git(dir, "status", "--porcelain")
	if err != nil {
		return "can't be checked: " + firstLine(err.Error())
	}
	if lines := nonEmpty(st); len(lines) > 0 {
		shown := lines
		if len(shown) > 3 {
			shown = append(slices.Clone(shown[:3]), fmt.Sprintf("+%d more", len(lines)-3))
		}
		return "has changes: " + strings.Join(shown, ", ")
	}
	out, err := c.git(dir, "rev-list", "--count", "HEAD", "--not", c.Branch, "--remotes")
	if err != nil {
		return "can't be checked: " + firstLine(err.Error())
	}
	if n, _ := strconv.Atoi(strings.TrimSpace(out)); n > 0 {
		return fmt.Sprintf("has %d commit%s on no remote branch and not in %s", n, plural(n), c.Branch)
	}
	return ""
}

func nonEmpty(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, strings.TrimRight(l, " "))
		}
	}
	return out
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// worktreeWhy is why an agent's worktree is no longer used ("not in the team", "now remote"),
// or "" while it's in use.
func (c *Cleaner) worktreeWhy(name string) string {
	in, remote := c.Agent(name)
	switch {
	case !in:
		return "not in the team"
	case remote:
		return "now remote"
	}
	return ""
}

func (c *Cleaner) planWorktrees(ws []worktree, p *Plan) {
	base := filepath.Join(c.Home, "worktrees")
	ents, err := os.ReadDir(base)
	if err != nil {
		return
	}
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		name, dir := e.Name(), filepath.Join(base, e.Name())
		why := c.worktreeWhy(name)
		if why == "" {
			continue
		}
		if !registered(ws, dir) {
			p.Notes = append(p.Notes, fmt.Sprintf("%s is not a git worktree; left alone", c.rel(dir)))
			continue
		}
		if blocked := c.worktreeBlocked(dir); blocked != "" {
			p.Asks = append(p.Asks, Ask{Kind: "worktree", Key: "cleanup:worktree:" + name,
				Text:    fmt.Sprintf("worktree %s (%s) %s", c.rel(dir), why, blocked),
				Command: "git -C " + c.rel(dir) + " status"})
			continue
		}
		p.Items = append(p.Items, Item{Kind: Worktrees, Key: name, Why: why, Bytes: du(dir)})
	}
}

// du is the bytes in regular files under dir.
func du(dir string) int64 {
	var n int64
	filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}

var taskOf = regexp.MustCompile(`^aw/[^/]+/(T-[0-9]+)(?:$|[^0-9])`)

// branchVerdict is what the rules say about one local aw/* branch: delete (the item's why), ask
// the human, or neither.
func (c *Cleaner) branchVerdict(b string, ws []worktree, tasks map[string]*task.Task, now time.Time) (why string, ask *Ask) {
	for _, w := range ws {
		if w.branch == b {
			return "", nil // checked out somewhere: never
		}
	}
	_, err := c.git(c.Root, "merge-base", "--is-ancestor", "refs/heads/"+b, c.Branch)
	merged := err == nil
	var t *task.Task
	if m := taskOf.FindStringSubmatch(b); m != nil {
		t = tasks[m[1]]
	}
	if t == nil {
		if merged {
			return "merged into " + c.Branch, nil
		}
		return "", nil
	}
	if t.Open() {
		return "", nil
	}
	age := now.Sub(t.Updated)
	if age < c.Keep {
		return "", nil
	}
	if merged {
		return fmt.Sprintf("merged into %s; %s %s %s ago", c.Branch, t.ID, t.State, decisions.Age(age)), nil
	}
	n := "some"
	if out, err := c.git(c.Root, "rev-list", "--count", "refs/heads/"+b, "--not", c.Branch); err == nil {
		n = strings.TrimSpace(out)
	}
	return "", &Ask{Kind: "branch", Key: "cleanup:branch:" + b,
		Text:    fmt.Sprintf("branch %s (%s %s %s ago) has %s commit(s) not in %s", b, t.ID, t.State, decisions.Age(age), n, c.Branch),
		Command: "git branch -D " + b}
}

func (c *Cleaner) branches() ([]string, error) {
	out, err := c.git(c.Root, "for-each-ref", "--format=%(refname:short)", "refs/heads/aw/")
	if err != nil {
		return nil, err
	}
	return nonEmpty(out), nil
}

func (c *Cleaner) taskMap() (map[string]*task.Task, error) {
	m := map[string]*task.Task{}
	if c.Tasks == nil {
		return m, nil
	}
	ts, err := c.Tasks()
	if err != nil {
		return nil, err
	}
	for _, t := range ts {
		m[t.ID] = t
	}
	return m, nil
}

func (c *Cleaner) planBranches(ws []worktree, now time.Time, p *Plan) {
	tasks, err := c.taskMap()
	if err != nil {
		p.Notes = append(p.Notes, "branches not checked: tasks: "+firstLine(err.Error()))
		return
	}
	bs, err := c.branches()
	if err != nil {
		p.Notes = append(p.Notes, "branches not checked: "+firstLine(err.Error()))
		return
	}
	for _, b := range bs {
		why, ask := c.branchVerdict(b, ws, tasks, now)
		if ask != nil {
			p.Asks = append(p.Asks, *ask)
		}
		if why != "" {
			p.Items = append(p.Items, Item{Kind: Branches, Key: b, Why: why})
		}
	}
}

// planPrune lists worktree entries whose folder is gone, aw's own only (under .aw).
func (c *Cleaner) planPrune(ws []worktree, p *Plan) {
	for _, w := range ws {
		if !w.prunable || !inside(w.path, c.Home) {
			continue
		}
		if _, err := os.Lstat(w.path); err == nil {
			continue
		}
		p.Items = append(p.Items, Item{Kind: Prune, Key: c.rel(w.path), Why: "its folder is gone"})
	}
}

func (c *Cleaner) planMail(dry bool, p *Plan) []Item {
	if c.Mail == nil {
		return nil
	}
	m, err := c.Mail(dry)
	if err != nil {
		p.Notes = append(p.Notes, "mail not checked: "+firstLine(err.Error()))
		return nil
	}
	var items []Item
	boxes := make([]string, 0, len(m))
	for b := range m {
		boxes = append(boxes, b)
	}
	slices.Sort(boxes)
	for _, b := range boxes {
		if m[b] > 0 {
			items = append(items, Item{Kind: Mail, Key: b, Count: m[b], Why: "stale by aw mail purge's rules"})
		}
	}
	return items
}

// logVerdict is why a file under .aw/state goes (rotated or removed), or "". name is relative to
// .aw/state: "typed.jsonl" or "old/typed-….jsonl.gz".
func (c *Cleaner) logVerdict(name string, now time.Time) (string, int64) {
	path := filepath.Join(c.stateDir(), name)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", 0
	}
	if dir, base := filepath.Split(name); dir == "old/" {
		if c.LogKeep > 0 && now.Sub(info.ModTime()) > c.LogKeep {
			return "older than " + decisions.Age(c.LogKeep), info.Size()
		}
		return "", 0
	} else if dir == "" && strings.HasSuffix(base, ".jsonl") && c.LogMax > 0 && info.Size() > c.LogMax {
		return fmt.Sprintf("%s, over %s", Size(info.Size()), Size(c.LogMax)), info.Size()
	}
	return "", 0
}

func (c *Cleaner) planLogs(now time.Time, p *Plan) {
	var names []string
	if ms, err := filepath.Glob(filepath.Join(c.stateDir(), "*.jsonl")); err == nil {
		for _, m := range ms {
			names = append(names, filepath.Base(m))
		}
	}
	if ents, err := os.ReadDir(filepath.Join(c.stateDir(), "old")); err == nil {
		for _, e := range ents {
			names = append(names, "old/"+e.Name())
		}
	}
	slices.Sort(names)
	for _, n := range names {
		if why, size := c.logVerdict(n, now); why != "" {
			p.Items = append(p.Items, Item{Kind: Logs, Key: n, Why: why, Bytes: size})
		}
	}
}

func (c *Cleaner) runVerdict(name string, now time.Time) string {
	info, err := os.Lstat(filepath.Join(c.stateDir(), "runs", name))
	if err != nil || !info.Mode().IsRegular() || !strings.HasSuffix(name, ".json") || c.Keep <= 0 {
		return ""
	}
	if now.Sub(info.ModTime()) > c.Keep {
		return "older than " + decisions.Age(c.Keep)
	}
	return ""
}

func (c *Cleaner) planRuns(now time.Time, p *Plan) {
	ents, err := os.ReadDir(filepath.Join(c.stateDir(), "runs"))
	if err != nil {
		return
	}
	for _, e := range ents {
		if why := c.runVerdict(e.Name(), now); why != "" {
			p.Items = append(p.Items, Item{Kind: Runs, Key: e.Name(), Why: why})
		}
	}
}

// planScratch counts the scratchpad folders older than ScratchAge for the human. aw never
// removes them: they're Claude Code's, including other projects'.
func (c *Cleaner) planScratch(now time.Time, p *Plan) {
	if c.ScratchDir == "" {
		return
	}
	ents, err := os.ReadDir(c.ScratchDir)
	if err != nil {
		return
	}
	n, bytes := 0, int64(0)
	for _, e := range ents {
		info, err := e.Info()
		if err != nil || !e.IsDir() || now.Sub(info.ModTime()) <= ScratchAge {
			continue
		}
		n++
		bytes += du(filepath.Join(c.ScratchDir, e.Name()))
	}
	if n == 0 {
		return
	}
	p.Asks = append(p.Asks, Ask{Kind: "scratch", Key: "cleanup:scratch",
		Text: fmt.Sprintf("scratch: %d folder%s under %s older than %s (%s), Claude Code's; aw doesn't remove them",
			n, plural(n), c.ScratchDir, decisions.Age(ScratchAge), Size(bytes)),
		Command: fmt.Sprintf("find %s -mindepth 1 -maxdepth 1 -type d -mtime +7 -exec rm -rf {} +", c.ScratchDir)})
}

// isRepo reports whether the project root is a git repository.
func (c *Cleaner) isRepo() bool {
	_, err := c.git(c.Root, "rev-parse", "--git-dir")
	return err == nil
}

// Plan works out what each kind's safe rule allows now and what needs the human. It changes
// nothing (mail is only counted).
func (c *Cleaner) Plan() Plan {
	now := c.Now()
	var p Plan
	if c.isRepo() {
		ws, err := c.worktrees()
		if err != nil {
			p.Notes = append(p.Notes, "worktrees and branches not checked: "+firstLine(err.Error()))
		} else {
			c.planWorktrees(ws, &p)
			c.planBranches(ws, now, &p)
			c.planPrune(ws, &p)
		}
	}
	p.Items = append(p.Items, c.planMail(true, &p)...)
	c.planLogs(now, &p)
	c.planRuns(now, &p)
	c.planScratch(now, &p)
	return p
}

// Do does the kinds named: it works the plan out afresh, and acts on each of its items of those
// kinds (only those in only, when only isn't nil), checking the item's rule once more just before.
// An item in only that no longer passes its rule is skipped and left alone.
func (c *Cleaner) Do(kinds []string, only map[string]bool) Result {
	now := c.Now()
	res := Result{Plan: c.Plan()}
	picked := func(it Item) bool { return slices.Contains(kinds, it.Kind) && (only == nil || only[it.id()]) }
	seen := map[string]bool{}
	mailWanted := false
	var ws []worktree
	if c.isRepo() {
		ws, _ = c.worktrees()
	}
	tasks, _ := c.taskMap()
	for _, it := range res.Plan.Items {
		if !picked(it) {
			continue
		}
		seen[it.id()] = true
		if it.Kind == Mail {
			mailWanted = true
			continue
		}
		if err := c.act(it, ws, tasks, now); err != nil {
			if errors.Is(err, errStale) {
				res.Skipped = append(res.Skipped, it)
			} else {
				res.Errors = append(res.Errors, fmt.Sprintf("%s %s: %s", it.Kind, it.Key, firstLine(err.Error())))
			}
			continue
		}
		res.Done = append(res.Done, it)
	}
	if mailWanted {
		var p Plan
		res.Done = append(res.Done, c.planMail(false, &p)...)
		res.Errors = append(res.Errors, p.Notes...)
	}
	for id := range only {
		kind, key, _ := strings.Cut(id, ":")
		if slices.Contains(kinds, kind) && !seen[id] {
			res.Skipped = append(res.Skipped, Item{Kind: kind, Key: key, Why: "no longer passes its rule; left alone"})
		}
	}
	slices.SortFunc(res.Skipped, func(a, b Item) int { return strings.Compare(a.id(), b.id()) })
	return res
}

var errStale = errors.New("no longer passes its rule")

// act checks one item's rule again and does it.
func (c *Cleaner) act(it Item, ws []worktree, tasks map[string]*task.Task, now time.Time) error {
	switch it.Kind {
	case Worktrees:
		dir := filepath.Join(c.Home, "worktrees", it.Key)
		if !inside(dir, c.Home) || strings.Contains(it.Key, "/") || c.worktreeWhy(it.Key) == "" || !registered(ws, dir) || c.worktreeBlocked(dir) != "" {
			return errStale
		}
		_, err := c.git(c.Root, "worktree", "remove", dir) // never --force: git refuses a dirty one too
		return err
	case Branches:
		if !strings.HasPrefix(it.Key, "aw/") {
			return errStale
		}
		if why, _ := c.branchVerdict(it.Key, ws, tasks, now); why == "" {
			return errStale
		}
		_, err := c.git(c.Root, "branch", "-d", it.Key) // -d: git refuses an unmerged branch too
		return err
	case Prune:
		path := filepath.Join(c.Root, it.Key)
		if filepath.IsAbs(it.Key) {
			path = it.Key
		}
		if !inside(path, c.Home) {
			return errStale
		}
		if _, err := os.Lstat(path); err == nil {
			return errStale
		}
		_, err := c.git(c.Root, "worktree", "remove", path) // the folder is gone: only git's entry goes
		return err
	case Logs:
		path := filepath.Join(c.stateDir(), it.Key)
		if !inside(path, c.stateDir()) {
			return errStale
		}
		if why, _ := c.logVerdict(it.Key, now); why == "" {
			return errStale
		}
		if strings.HasPrefix(it.Key, "old/") {
			return os.Remove(path)
		}
		return c.rotate(path, now)
	case Runs:
		path := filepath.Join(c.stateDir(), "runs", it.Key)
		if !inside(path, filepath.Join(c.stateDir(), "runs")) || c.runVerdict(it.Key, now) == "" {
			return errStale
		}
		return os.Remove(path)
	}
	return errStale
}

// rotate moves a log into state/old/ and gzips it there. A writer that opens the log for each
// append starts a new one.
func (c *Cleaner) rotate(path string, now time.Time) error {
	old := filepath.Join(c.stateDir(), "old")
	if err := os.MkdirAll(old, 0o755); err != nil {
		return err
	}
	moved := filepath.Join(old, strings.TrimSuffix(filepath.Base(path), ".jsonl")+"-"+now.Format("20060102-150405")+".jsonl")
	if err := os.Rename(path, moved); err != nil {
		return err
	}
	if err := gzipFile(moved, moved+".gz"); err != nil {
		return fmt.Errorf("moved to %s, not gzipped: %w", moved, err)
	}
	return os.Remove(moved)
}

func gzipFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := to + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	zw := gzip.NewWriter(out)
	_, err = io.Copy(zw, in)
	err = errors.Join(err, zw.Close(), out.Close())
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, to)
}

// Size is n bytes for people: "830 B", "45 KB", "4.2 MB", "180 MB", "11.0 GB" (powers of 1000).
func Size(n int64) string {
	switch {
	case n < 1000:
		return fmt.Sprintf("%d B", n)
	case n < 1_000_000:
		return fmt.Sprintf("%d KB", n/1000)
	case n < 10_000_000:
		return fmt.Sprintf("%.1f MB", float64(n)/1e6)
	case n < 1_000_000_000:
		return fmt.Sprintf("%d MB", n/1_000_000)
	}
	return fmt.Sprintf("%.1f GB", float64(n)/1e9)
}

// Phrase sums items up per kind: what a run would do ("remove 2 worktrees (180 MB), delete 211
// branches, rotate 3 logs (40 MB)") or, done, what it did ("2 worktrees (180 MB), 211 branches,
// 3 logs rotated").
func Phrase(items []Item, done bool) string {
	type sum struct {
		n     int
		bytes int64
	}
	sums := map[string]*sum{}
	add := func(k string, it Item) {
		s := sums[k]
		if s == nil {
			s = &sum{}
			sums[k] = s
		}
		if it.Kind == Mail {
			s.n += it.Count
		} else {
			s.n++
		}
		s.bytes += it.Bytes
	}
	for _, it := range items {
		k := it.Kind
		if k == Logs && strings.HasPrefix(it.Key, "old/") {
			k = "oldlogs"
		}
		add(k, it)
	}
	n := func(k, one, many string) string {
		s := sums[k]
		if s.n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %s", s.n, many)
	}
	size := func(k string) string {
		if sums[k].bytes > 0 {
			return " (" + Size(sums[k].bytes) + ")"
		}
		return ""
	}
	var parts []string
	for _, k := range []string{Worktrees, Branches, Prune, Mail, Logs, "oldlogs", Runs} {
		if sums[k] == nil {
			continue
		}
		var s string
		switch k {
		case Worktrees:
			s = n(k, "worktree", "worktrees") + size(k)
			if !done {
				s = "remove " + s
			}
		case Branches:
			s = n(k, "branch", "branches")
			if !done {
				s = "delete " + s
			}
		case Prune:
			s = n(k, "worktree entry", "worktree entries")
			if done {
				s += " pruned"
			} else {
				s = "prune " + s
			}
		case Mail:
			s = n(k, "mail", "mails")
			if done {
				s += " marked read"
			} else {
				s = "mark " + s + " read"
			}
		case Logs:
			if done {
				s = n(k, "log", "logs") + " rotated"
			} else {
				s = "rotate " + n(k, "log", "logs") + size(k)
			}
		case "oldlogs":
			s = n(k, "old log", "old logs")
			if done {
				s += " removed"
			} else {
				s = "remove " + s
			}
		case Runs:
			s = n(k, "run record", "run records")
			if done {
				s += " removed"
			} else {
				s = "remove " + s
			}
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, ", ")
}

// State is cleanup.json.
type State struct {
	Armed map[string]time.Time `json:"armed,omitempty"` // kind: when the human armed it
	// DryRun is the last dry run of the kinds not armed: what aw cleanup --approve may remove.
	DryRun *RunRecord  `json:"dry_run,omitempty"`
	Asks   []Ask       `json:"asks,omitempty"` // what needs the human, as of the last run
	Runs   []RunRecord `json:"runs,omitempty"` // the last runs that acted, for the summary's totals
}

// RunRecord is a run's time and its items.
type RunRecord struct {
	At    time.Time `json:"at"`
	Items []Item    `json:"items"`
}

// keepRuns bounds State.Runs.
const keepRuns = 30

func statePath(dir string) string { return filepath.Join(dir, "cleanup.json") }

// Load reads cleanup.json; a missing file is a state with nothing armed.
func Load(dir string) (*State, error) {
	st := &State{}
	b, err := os.ReadFile(statePath(dir))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		if err := json.Unmarshal(b, st); err != nil {
			return nil, fmt.Errorf("%s: %w", statePath(dir), err)
		}
	}
	if st.Armed == nil {
		st.Armed = map[string]time.Time{}
	}
	return st, nil
}

func save(dir string, st *State) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteAtomic(statePath(dir), b, 0o644)
}

// lock serialises cleanup runs (the watcher's job and aw cleanup) on cleanup.json.
func lock(dir string) (func(), error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "cleanup.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

// Report is one run of aw cleanup or the job.
type Report struct {
	At      time.Time `json:"at"`
	DryRun  bool      `json:"dry_run"`
	Armed   []string  `json:"armed"`
	Done    []Item    `json:"done"`
	Would   []Item    `json:"would"` // not done: a dry run, or kinds not armed
	Skipped []Item    `json:"skipped,omitempty"`
	Asks    []Ask     `json:"asks"`
	Notes   []string  `json:"notes,omitempty"`
}

func armedKinds(st *State) []string {
	var ks []string
	for _, k := range Kinds {
		if !st.Armed[k].IsZero() {
			ks = append(ks, k)
		}
	}
	return ks
}

func ofKinds(items []Item, kinds []string, in bool) []Item {
	var out []Item
	for _, it := range items {
		if slices.Contains(kinds, it.Kind) == in {
			out = append(out, it)
		}
	}
	return out
}

func (st *State) addRun(at time.Time, done []Item) {
	st.Runs = append(st.Runs, RunRecord{At: at, Items: done})
	if len(st.Runs) > keepRuns {
		st.Runs = st.Runs[len(st.Runs)-keepRuns:]
	}
}

// Run is one cleanup run, the scheduled job's and aw cleanup's: the armed kinds are done; the
// others are a dry run, kept in cleanup.json for --approve. With dry, nothing is done at all.
// Either way, what needs the human is recorded for the summary.
func (c *Cleaner) Run(stateDir string, dry bool) (Report, error) {
	unlock, err := lock(stateDir)
	if err != nil {
		return Report{}, err
	}
	defer unlock()
	st, err := Load(stateDir)
	if err != nil {
		return Report{}, err
	}
	now := c.Now()
	armed := armedKinds(st)
	rep := Report{At: now, DryRun: dry, Armed: armed}
	var p Plan
	if dry {
		p = c.Plan()
		rep.Would = p.Items
	} else {
		res := c.Do(armed, nil)
		p = res.Plan
		rep.Done, rep.Notes = res.Done, res.Errors
		rep.Would = ofKinds(p.Items, armed, false)
		st.addRun(now, res.Done)
	}
	rep.Asks, rep.Notes = p.Asks, append(rep.Notes, p.Notes...)
	st.DryRun = &RunRecord{At: now, Items: ofKinds(p.Items, armed, false)}
	st.Asks = p.Asks
	return rep, save(stateDir, st)
}

// Approve arms kinds (none named: every kind in the last dry run) and removes what that dry run
// listed of them, each checked again now. What no longer passes its rule is skipped.
func (c *Cleaner) Approve(stateDir string, kinds []string) (Report, error) {
	for _, k := range kinds {
		if k == Scratch {
			return Report{}, errors.New("scratch is report only: aw never removes scratchpads (the command to do it is in the summary)")
		}
		if !slices.Contains(Kinds, k) {
			return Report{}, fmt.Errorf("no cleanup kind %q (kinds: %s)", k, strings.Join(Kinds, ", "))
		}
	}
	unlock, err := lock(stateDir)
	if err != nil {
		return Report{}, err
	}
	defer unlock()
	st, err := Load(stateDir)
	if err != nil {
		return Report{}, err
	}
	if st.DryRun == nil {
		return Report{}, errors.New("no dry run to approve yet: aw cleanup --dry-run shows what cleanup would do")
	}
	if len(kinds) == 0 {
		for _, k := range Kinds {
			if slices.ContainsFunc(st.DryRun.Items, func(it Item) bool { return it.Kind == k }) {
				kinds = append(kinds, k)
			}
		}
		if len(kinds) == 0 {
			return Report{}, errors.New("the last dry run found nothing to remove; name a kind to arm it anyway (aw cleanup --approve worktrees)")
		}
	}
	now := c.Now()
	only := map[string]bool{}
	for _, it := range ofKinds(st.DryRun.Items, kinds, true) {
		only[it.id()] = true
	}
	for _, k := range kinds {
		if st.Armed[k].IsZero() {
			st.Armed[k] = now
		}
	}
	res := c.Do(kinds, only)
	st.DryRun.Items = ofKinds(st.DryRun.Items, kinds, false)
	st.Asks = res.Plan.Asks
	st.addRun(now, res.Done)
	rep := Report{At: now, Armed: armedKinds(st), Done: res.Done, Skipped: res.Skipped, Asks: res.Plan.Asks,
		Notes: append(res.Errors, res.Plan.Notes...)}
	return rep, save(stateDir, st)
}

// Decisions is what cleanup asks of the human, for the summary and aw decisions (D198): the
// last dry run of the kinds not armed ("first run: …", aw cleanup --approve), and each item
// that needs the human, with its command.
func Decisions(stateDir string) ([]decisions.Decision, error) {
	st, err := Load(stateDir)
	if err != nil {
		return nil, err
	}
	var ds []decisions.Decision
	if st.DryRun != nil {
		if items := ofKinds(st.DryRun.Items, armedKinds(st), false); len(items) > 0 {
			ds = append(ds, decisions.Decision{Kind: decisions.Cleanup, Key: "cleanup:arm",
				Text: "first run: " + Phrase(items, false), Command: "aw cleanup --approve"})
		}
	}
	for _, a := range st.Asks {
		ds = append(ds, decisions.Decision{Kind: decisions.Cleanup, Key: a.Key, Text: a.Text, Command: a.Command})
	}
	return ds, nil
}

// Line is the summary's cleanup line: the totals of the runs after since ("Cleanup: 2 worktrees
// (180 MB), 14 branches, 1 log rotated"), "Cleanup: nothing to remove" when they did nothing,
// or "" when none ran.
func Line(stateDir string, since time.Time) string {
	st, err := Load(stateDir)
	if err != nil {
		return "Cleanup: state not read: " + firstLine(err.Error())
	}
	ran := false
	var done []Item
	for _, r := range st.Runs {
		if r.At.After(since) {
			ran = true
			done = append(done, r.Items...)
		}
	}
	switch {
	case !ran:
		return ""
	case len(done) == 0:
		return "Cleanup: nothing to remove"
	}
	return "Cleanup: " + Phrase(done, true)
}

// Format is aw cleanup's output and the job's.
func Format(r Report) string {
	var b strings.Builder
	switch {
	case r.DryRun:
		b.WriteString("cleanup dry run: nothing changed\n")
	case len(r.Done) == 0:
		b.WriteString("cleanup: nothing removed\n")
	default:
		fmt.Fprintf(&b, "cleanup: %s\n", Phrase(r.Done, true))
	}
	tw := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	line := func(verb string, it Item) {
		extra := ""
		if it.Bytes > 0 {
			extra = Size(it.Bytes)
		}
		if it.Count > 0 {
			extra = fmt.Sprintf("%d", it.Count)
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\n", verb, it.Kind, it.Key, extra, it.Why)
	}
	for _, it := range r.Done {
		line("done", it)
	}
	for _, it := range r.Would {
		verb := "would"
		if !slices.Contains(r.Armed, it.Kind) {
			verb = "not armed"
		}
		line(verb, it)
	}
	for _, it := range r.Skipped {
		line("skipped", it)
	}
	tw.Flush()
	if len(r.Asks) > 0 {
		fmt.Fprintf(&b, "Needs you (%d):\n", len(r.Asks))
		tw = tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
		for _, a := range r.Asks {
			fmt.Fprintf(tw, "  %s\t%s\n", a.Text, a.Command)
		}
		tw.Flush()
	}
	for _, n := range r.Notes {
		fmt.Fprintf(&b, "  (%s)\n", n)
	}
	var unarmed []string
	for _, k := range Kinds {
		if !slices.Contains(r.Armed, k) && slices.ContainsFunc(r.Would, func(it Item) bool { return it.Kind == k }) {
			unarmed = append(unarmed, k)
		}
	}
	if len(unarmed) > 0 {
		fmt.Fprintf(&b, "Not armed: %s. aw cleanup --approve [kind...] arms them and removes what this dry run lists.\n", strings.Join(unarmed, ", "))
	}
	return b.String()
}
