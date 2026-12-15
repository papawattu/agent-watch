package cleanup

import (
	"compress/gzip"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/task"
)

// repo is a real git project with an .aw home, a team, a task board and a clock.
type repo struct {
	t          *testing.T
	root, home string
	clk        time.Time
	agents     map[string]string // name: "local" or "remote"
	tasks      []*task.Task
	marked     []bool // Mail's calls: dry or not
	c          *Cleaner
}

func newRepo(t *testing.T) *repo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	r := &repo{t: t, root: t.TempDir(), clk: time.Now(), agents: map[string]string{}}
	r.home = filepath.Join(r.root, ".aw")
	os.MkdirAll(filepath.Join(r.home, "state"), 0o755)
	r.git(r.root, "init", "-q", "-b", "main")
	r.git(r.root, "config", "user.email", "t@example.com")
	r.git(r.root, "config", "user.name", "t")
	r.write(r.root, ".gitignore", "build/\n.aw/\n")
	r.write(r.root, "README.md", "hello\n")
	r.git(r.root, "add", "-A")
	r.git(r.root, "commit", "-q", "-m", "init")
	r.c = &Cleaner{Root: r.root, Home: r.home, Branch: "main",
		Agent: func(name string) (bool, bool) {
			v, ok := r.agents[name]
			return ok, v == "remote"
		},
		Tasks:      func() ([]*task.Task, error) { return r.tasks, nil },
		Keep:       7 * 24 * time.Hour,
		LogKeep:    30 * 24 * time.Hour,
		LogMax:     1000,
		ScratchDir: filepath.Join(t.TempDir(), "s"),
		Now:        func() time.Time { return r.clk },
		Mail: func(dry bool) (map[string]int, error) {
			r.marked = append(r.marked, dry)
			return map[string]int{"qa": 3}, nil
		}}
	return r
}

func (r *repo) git(dir string, args ...string) string {
	r.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r *repo) write(dir, file, content string) {
	r.t.Helper()
	p := filepath.Join(dir, file)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *repo) commit(dir, file, content, msg string) {
	r.t.Helper()
	r.write(dir, file, content)
	r.git(dir, "add", "-A")
	r.git(dir, "commit", "-q", "-m", msg)
}

// worktree adds .aw/worktrees/<name> on aw/<name>/base, as aw does for a worktree agent.
func (r *repo) worktree(name string) string {
	r.t.Helper()
	dir := filepath.Join(r.home, "worktrees", name)
	r.git(r.root, "worktree", "add", "-q", "-B", "aw/"+name+"/base", dir, "main")
	return dir
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func keys(items []Item, kind string) []string {
	var ks []string
	for _, it := range items {
		if it.Kind == kind {
			ks = append(ks, it.Key)
		}
	}
	slices.Sort(ks)
	return ks
}

func askFor(p Plan, key string) *Ask {
	for i := range p.Asks {
		if p.Asks[i].Key == key {
			return &p.Asks[i]
		}
	}
	return nil
}

// D200 (S1): a worktree of an agent no longer in the team, or now remote, goes when it's clean
// and its commits are all on the integration branch or a remote branch; ignored files don't
// count. Changes, untracked files or commits found nowhere else send it to the human with a
// short git status, and it's never removed. A local agent's worktree is in use.
func TestWorktrees(t *testing.T) {
	r := newRepo(t)
	bare := filepath.Join(t.TempDir(), "origin.git")
	r.git(r.root, "init", "-q", "--bare", "-b", "main", bare)
	r.git(r.root, "remote", "add", "origin", bare)
	r.agents["local"], r.agents["remote"] = "local", "remote"
	r.worktree("gone")
	r.write(r.worktree("ignored"), "build/out.bin", strings.Repeat("x", 5000))
	pushed := r.worktree("remote")
	r.commit(pushed, "r.go", "package r\n", "remote work")
	r.git(pushed, "push", "-q", "origin", "aw/remote/base")
	r.worktree("local")
	r.write(r.worktree("dirty"), "README.md", "changed\n")
	r.write(r.worktree("untracked"), "new.txt", "new\n")
	r.commit(r.worktree("unpushed"), "u.go", "package u\n", "only here")

	p := r.c.Plan()
	if got := keys(p.Items, Worktrees); !slices.Equal(got, []string{"gone", "ignored", "remote"}) {
		t.Fatalf("removable worktrees %v; notes %v; asks %+v", got, p.Notes, p.Asks)
	}
	for _, it := range p.Items {
		if it.Key == "remote" && it.Why != "now remote" || it.Key == "gone" && it.Why != "not in the team" {
			t.Errorf("why: %+v", it)
		}
		if it.Key == "ignored" && it.Bytes < 5000 {
			t.Errorf("size: %+v", it)
		}
	}
	for key, want := range map[string]string{"dirty": "M README.md", "untracked": "?? new.txt", "unpushed": "1 commit"} {
		a := askFor(p, "cleanup:worktree:"+key)
		if a == nil || !strings.Contains(a.Text, want) || a.Command != "git -C .aw/worktrees/"+key+" status" {
			t.Errorf("%s: want an ask with %q, got %+v", key, want, a)
		}
	}
	if a := askFor(p, "cleanup:worktree:local"); a != nil {
		t.Errorf("a local agent's worktree is in use: %+v", a)
	}
	for _, n := range []string{"gone", "ignored", "remote"} {
		if !exists(filepath.Join(r.home, "worktrees", n)) {
			t.Fatalf("the plan removed %s", n)
		}
	}

	res := r.c.Do([]string{Worktrees}, nil)
	if got := keys(res.Done, Worktrees); !slices.Equal(got, []string{"gone", "ignored", "remote"}) || len(res.Errors) > 0 {
		t.Fatalf("done %v, errors %v", got, res.Errors)
	}
	list := r.git(r.root, "worktree", "list")
	for _, n := range []string{"gone", "ignored", "remote"} {
		if exists(filepath.Join(r.home, "worktrees", n)) || strings.Contains(list, "/"+n+" ") {
			t.Errorf("%s not removed:\n%s", n, list)
		}
	}
	for _, n := range []string{"local", "dirty", "untracked", "unpushed"} {
		if !exists(filepath.Join(r.home, "worktrees", n, ".git")) {
			t.Errorf("%s removed", n)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(r.home, "worktrees", "dirty", "README.md")); string(b) != "changed\n" {
		t.Errorf("dirty's change lost: %q", b)
	}
	if r.git(r.root, "branch", "--list", "aw/remote/base") == "" {
		t.Error("removing a worktree deleted its branch")
	}
}

// D200: local aw/* branches merged into the integration branch go when no task names them, or
// their task finished more than keep ago. A branch of an open task, of a task finished within
// keep, or checked out in any worktree stays; an unmerged branch of a finished task goes to the
// human; branches aw didn't make are never touched.
func TestBranches(t *testing.T) {
	r := newRepo(t)
	day := 24 * time.Hour
	r.tasks = []*task.Task{
		{ID: "T-1", State: task.Accepted, Updated: r.clk.Add(-10 * day)},
		{ID: "T-2", State: task.Accepted, Updated: r.clk.Add(-1 * day)},
		{ID: "T-3", State: task.InProgress, Updated: r.clk.Add(-10 * day)},
		{ID: "T-4", State: task.Rejected, Updated: r.clk.Add(-10 * day)},
		{ID: "T-5", State: task.Closed, Updated: r.clk.Add(-10 * day)},
	}
	merged := func(b string) {
		r.git(r.root, "branch", b, "main")
		r.git(r.root, "checkout", "-q", b)
		r.commit(r.root, strings.ReplaceAll(b, "/", "-")+".txt", "x\n", "on "+b)
		r.git(r.root, "checkout", "-q", "main")
		r.git(r.root, "merge", "-q", "--no-ff", "-m", "Merge "+b, b)
	}
	unmerged := func(b string) {
		r.git(r.root, "branch", b, "main")
		r.git(r.root, "checkout", "-q", b)
		r.commit(r.root, strings.ReplaceAll(b, "/", "-")+".txt", "x\n", "on "+b)
		r.git(r.root, "checkout", "-q", "main")
	}
	merged("aw/b/T-1")
	merged("aw/b/T-2")
	r.git(r.root, "branch", "aw/b/T-3", "main")
	unmerged("aw/b/T-4")
	merged("aw/x/base")
	unmerged("aw/y/wip")
	merged("feature")
	merged("aw/z/T-5")
	r.agents["z"] = "local"
	r.git(r.root, "worktree", "add", "-q", filepath.Join(r.home, "worktrees", "z"), "aw/z/T-5")

	p := r.c.Plan()
	if got := keys(p.Items, Branches); !slices.Equal(got, []string{"aw/b/T-1", "aw/x/base"}) {
		t.Fatalf("branches to delete %v; notes %v", got, p.Notes)
	}
	a := askFor(p, "cleanup:branch:aw/b/T-4")
	if a == nil || !strings.Contains(a.Text, "T-4 rejected") || !strings.Contains(a.Text, "not in main") || a.Command != "git branch -D aw/b/T-4" {
		t.Fatalf("the unmerged branch of a finished task: %+v", a)
	}
	if len(p.Asks) != 1 {
		t.Fatalf("asks: %+v", p.Asks)
	}
	res := r.c.Do([]string{Branches}, nil)
	if got := keys(res.Done, Branches); !slices.Equal(got, []string{"aw/b/T-1", "aw/x/base"}) || len(res.Errors) > 0 {
		t.Fatalf("done %v errors %v", got, res.Errors)
	}
	left := r.git(r.root, "for-each-ref", "--format=%(refname:short)", "refs/heads/")
	for _, b := range []string{"aw/b/T-2", "aw/b/T-3", "aw/b/T-4", "aw/y/wip", "feature", "aw/z/T-5", "main"} {
		if !slices.Contains(strings.Fields(left), b) {
			t.Errorf("%s deleted:\n%s", b, left)
		}
	}
	for _, b := range []string{"aw/b/T-1", "aw/x/base"} {
		if slices.Contains(strings.Fields(left), b) {
			t.Errorf("%s kept:\n%s", b, left)
		}
	}
}

// D200: worktree entries whose folder is gone are pruned, aw's only: a linked worktree aw didn't
// make is never touched, even when its folder is gone.
func TestPrune(t *testing.T) {
	r := newRepo(t)
	mine := r.worktree("old")
	other := filepath.Join(t.TempDir(), "other")
	r.git(r.root, "worktree", "add", "-q", "-b", "other", other, "main")
	away := t.TempDir()
	os.Rename(mine, filepath.Join(away, "old"))
	os.Rename(other, filepath.Join(away, "other"))
	p := r.c.Plan()
	if got := keys(p.Items, Prune); !slices.Equal(got, []string{".aw/worktrees/old"}) {
		t.Fatalf("prune %v", got)
	}
	r.c.Do([]string{Prune}, nil)
	list := r.git(r.root, "worktree", "list", "--porcelain")
	if strings.Contains(list, "worktrees/old") || !strings.Contains(list, "other") {
		t.Fatalf("after the prune:\n%s", list)
	}
}

// D200: a jsonl log in .aw/state over log_max is rotated into state/old/, gzipped; files in old/
// older than log_keep go; aw run records older than keep go. Nothing else is touched.
func TestLogsAndRuns(t *testing.T) {
	r := newRepo(t)
	st := filepath.Join(r.home, "state")
	big := strings.Repeat("{\"a\":1}\n", 200)
	r.write(st, "typed.jsonl", big)
	r.write(st, "wake.jsonl", "{}\n")
	r.write(st, "notes.txt", strings.Repeat("x", 5000))
	r.write(st, "old/a-1.jsonl.gz", "x")
	r.write(st, "old/b-1.jsonl.gz", "x")
	r.write(st, "runs/old.json", "{}")
	r.write(st, "runs/new.json", "{}")
	age := func(p string, d time.Duration) { os.Chtimes(filepath.Join(st, p), r.clk.Add(-d), r.clk.Add(-d)) }
	age("old/a-1.jsonl.gz", 31*24*time.Hour)
	age("old/b-1.jsonl.gz", 2*24*time.Hour)
	age("runs/old.json", 8*24*time.Hour)
	age("runs/new.json", 24*time.Hour)

	p := r.c.Plan()
	if got := keys(p.Items, Logs); !slices.Equal(got, []string{"old/a-1.jsonl.gz", "typed.jsonl"}) {
		t.Fatalf("logs %v", got)
	}
	if got := keys(p.Items, Runs); !slices.Equal(got, []string{"old.json"}) {
		t.Fatalf("runs %v", got)
	}
	res := r.c.Do([]string{Logs, Runs}, nil)
	if len(res.Errors) > 0 || len(res.Done) != 3 {
		t.Fatalf("done %+v errors %v", res.Done, res.Errors)
	}
	if exists(filepath.Join(st, "typed.jsonl")) || exists(filepath.Join(st, "old/a-1.jsonl.gz")) || exists(filepath.Join(st, "runs/old.json")) {
		t.Fatal("not removed")
	}
	for _, f := range []string{"wake.jsonl", "notes.txt", "old/b-1.jsonl.gz", "runs/new.json"} {
		if !exists(filepath.Join(st, f)) {
			t.Errorf("%s removed", f)
		}
	}
	gz, _ := filepath.Glob(filepath.Join(st, "old", "typed-*.jsonl.gz"))
	if len(gz) != 1 {
		t.Fatalf("rotated: %v", gz)
	}
	f, _ := os.Open(gz[0])
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := io.ReadAll(zr); string(b) != big {
		t.Fatalf("rotated content: %d bytes", len(b))
	}
	if left, _ := filepath.Glob(filepath.Join(st, "old", "*")); len(left) != 2 {
		t.Fatalf("old/ holds %v", left)
	}
}

// D200 (decided: report only): scratchpad folders older than 7 days are counted and sized for
// the human, with the command to remove them; aw never removes any.
func TestScratchReportOnly(t *testing.T) {
	r := newRepo(t)
	s := r.c.ScratchDir
	r.write(s, "a/f", strings.Repeat("x", 1500))
	r.write(s, "b/g/h", strings.Repeat("x", 1500))
	r.write(s, "c/f", "new")
	for _, d := range []string{"a", "b"} {
		old := r.clk.Add(-8 * 24 * time.Hour)
		os.Chtimes(filepath.Join(s, d), old, old)
	}
	p := r.c.Plan()
	a := askFor(p, "cleanup:scratch")
	if a == nil || !strings.Contains(a.Text, "2 folders") || !strings.Contains(a.Text, "older than 7d") || !strings.Contains(a.Text, "3 KB") ||
		!strings.Contains(a.Command, s) || !strings.Contains(a.Command, "-mtime +7") {
		t.Fatalf("scratch: %+v", a)
	}
	if len(keys(p.Items, Scratch)) != 0 {
		t.Fatal("scratch is never an item to remove")
	}
	r.c.Do(Kinds, nil)
	for _, d := range []string{"a/f", "b/g/h", "c/f"} {
		if !exists(filepath.Join(s, d)) {
			t.Fatalf("%s removed", d)
		}
	}
}

// D200: an item is checked again when aw acts on it: a worktree the dry run listed that has
// changed since is left alone and reported as skipped; a branch with new commits stays.
func TestDoRechecks(t *testing.T) {
	r := newRepo(t)
	dir := r.worktree("gone")
	r.git(r.root, "branch", "aw/x/base", "main")
	p := r.c.Plan()
	only := map[string]bool{}
	for _, it := range p.Items {
		only[it.Kind+":"+it.Key] = true
	}
	if !only["worktrees:gone"] || !only["branches:aw/x/base"] {
		t.Fatalf("plan: %+v", p.Items)
	}
	r.write(dir, "late.txt", "work\n")
	r.git(r.root, "checkout", "-q", "aw/x/base")
	r.commit(r.root, "late.go", "package late\n", "late")
	r.git(r.root, "checkout", "-q", "main")
	res := r.c.Do([]string{Worktrees, Branches}, only)
	if len(res.Done) != 0 || !exists(filepath.Join(dir, "late.txt")) || r.git(r.root, "branch", "--list", "aw/x/base") == "" {
		t.Fatalf("acted on a stale list: %+v", res.Done)
	}
	if got := keys(res.Skipped, Worktrees); !slices.Equal(got, []string{"gone"}) {
		t.Fatalf("skipped: %+v", res.Skipped)
	}
}

// snapshot is everything on disk under root except cleanup's own state, and git's refs and
// worktrees.
func (r *repo) snapshot() string {
	var b strings.Builder
	filepath.WalkDir(r.root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(r.root, p)
		if strings.HasPrefix(rel, ".git") && rel != ".gitignore" || strings.HasPrefix(filepath.Base(p), "cleanup.") || strings.HasPrefix(filepath.Base(p), "decisions.") {
			return nil
		}
		if info, err := d.Info(); err == nil && !d.IsDir() { // a dir's mtime moves with cleanup.json
			b.WriteString(rel + " " + info.ModTime().String() + " " + strings.Repeat("+", int(info.Size()%7)) + "\n")
		}
		return nil
	})
	b.WriteString(r.git(r.root, "for-each-ref"))
	b.WriteString(r.git(r.root, "worktree", "list", "--porcelain"))
	return b.String()
}

// D200 (S1 "Dry run first"): the first run of a kind not armed removes nothing and leaves a dry
// run, which is a decision for the human: "first run: remove …", aw cleanup --approve. A dry
// run changes nothing on disk but cleanup's own state. --approve arms the kinds and removes what
// the dry run listed; after that, a run does those kinds by itself and the summary gets totals.
func TestRunArming(t *testing.T) {
	r := newRepo(t)
	st := filepath.Join(r.home, "state")
	r.worktree("gone")
	r.write(r.worktree("dirty"), "x.txt", "x")
	r.git(r.root, "branch", "aw/x/base", "main")
	r.write(st, "typed.jsonl", strings.Repeat("y", 2000))
	r.write(st, "runs/old.json", "{}")
	old := r.clk.Add(-8 * 24 * time.Hour)
	os.Chtimes(filepath.Join(st, "runs/old.json"), old, old)

	before := r.snapshot()
	rep, err := r.c.Run(st, true)
	if err != nil || !rep.DryRun || len(rep.Done) != 0 || len(rep.Would) != 5 {
		t.Fatalf("--dry-run: %v %+v", err, rep)
	}
	rep, err = r.c.Run(st, false) // the first scheduled run: nothing armed
	if err != nil || len(rep.Done) != 0 || len(rep.Would) != 5 {
		t.Fatalf("first run: %v %+v", err, rep)
	}
	if after := r.snapshot(); after != before {
		t.Fatalf("a dry run changed the disk:\n%s\n---\n%s", before, after)
	}
	if slices.Contains(r.marked, false) {
		t.Fatal("a dry run marked mail read")
	}
	ds, err := Decisions(st)
	if err != nil || len(ds) != 2 || ds[0].Key != "cleanup:arm" || ds[0].Command != "aw cleanup --approve" ||
		!strings.HasPrefix(ds[0].Text, "first run: remove 1 worktree (") || !strings.Contains(ds[0].Text, "1 branch") ||
		!strings.Contains(ds[0].Text, "rotate 1 log") || !strings.Contains(ds[0].Text, "mark 3 mails read") ||
		ds[1].Key != "cleanup:worktree:dirty" || ds[1].Kind != "cleanup" {
		t.Fatalf("decisions: %v %+v", err, ds)
	}

	if _, err := r.c.Approve(st, []string{"scratch"}); err == nil || !strings.Contains(err.Error(), "report only") {
		t.Fatalf("scratch approved: %v", err)
	}
	if _, err := r.c.Approve(st, []string{"nope"}); err == nil {
		t.Fatal("an unknown kind approved")
	}
	rep, err = r.c.Approve(st, []string{Worktrees})
	if err != nil || len(rep.Done) != 1 || rep.Done[0].Key != "gone" || exists(filepath.Join(r.home, "worktrees", "gone")) {
		t.Fatalf("approve worktrees: %v %+v", err, rep)
	}
	if !exists(filepath.Join(st, "typed.jsonl")) || r.git(r.root, "branch", "--list", "aw/x/base") == "" {
		t.Fatal("approving worktrees acted on other kinds")
	}
	ds, _ = Decisions(st)
	if len(ds) != 2 || !strings.HasPrefix(ds[0].Text, "first run: delete 1 branch") || strings.Contains(ds[0].Text, "worktree") {
		t.Fatalf("after arming worktrees: %+v", ds)
	}
	rep, err = r.c.Approve(st, nil) // the rest of the dry run
	if err != nil || len(rep.Done) != 4 || exists(filepath.Join(st, "typed.jsonl")) || exists(filepath.Join(st, "runs/old.json")) ||
		r.git(r.root, "branch", "--list", "aw/x/base") != "" || !slices.Contains(r.marked, false) {
		t.Fatalf("approve: %v %+v", err, rep)
	}
	s, _ := Load(st)
	for _, k := range []string{Worktrees, Branches, Logs, Runs, Mail} {
		if s.Armed[k].IsZero() {
			t.Errorf("%s not armed: %+v", k, s.Armed)
		}
	}
	if !s.Armed[Prune].IsZero() {
		t.Errorf("prune armed without being in the dry run")
	}
	if ds, _ := Decisions(st); len(ds) != 1 || ds[0].Key != "cleanup:worktree:dirty" {
		t.Fatalf("armed: only the dirty worktree is left for the human: %+v", ds)
	}

	// Armed: the next run removes by itself, and the summary line has the totals since.
	since := r.clk
	r.clk = r.clk.Add(time.Hour)
	r.worktree("gone2")
	rep, err = r.c.Run(st, false)
	if err != nil || len(keys(rep.Done, Worktrees)) != 1 || exists(filepath.Join(r.home, "worktrees", "gone2")) {
		t.Fatalf("armed run: %v %+v", err, rep)
	}
	if l := Line(st, since); !strings.HasPrefix(l, "Cleanup: 1 worktree (") || !strings.Contains(l, "3 mails marked read") {
		t.Fatalf("line: %q", l)
	}
	if l := Line(st, r.clk.Add(time.Minute)); l != "" {
		t.Fatalf("nothing since: %q", l)
	}
	if ds, _ := Decisions(st); len(ds) != 1 {
		t.Fatalf("armed runs leave no first-run decision: %+v", ds)
	}
}
