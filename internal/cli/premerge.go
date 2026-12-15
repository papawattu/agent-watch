package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"agent-watch/internal/mail"
	"agent-watch/internal/remote"
	"agent-watch/internal/task"
	"agent-watch/internal/workspace"
)

// preCheck is one before_merge_check (D199): run on a trial merge of a task's branch tip into the
// integration branch, in a worktree of its own. Its file in .aw/state/pre-merge says it's running,
// or that this tip passed and with which tree, so a watcher restart neither loses nor repeats it.
type preCheck struct {
	Task, Tip, Tree string
	Passed          bool
	Started         time.Time
	done            chan struct{}
	err             error
}

func (p *project) preFile(id string) string {
	return filepath.Join(p.Home, "state", "pre-merge", id+".json")
}

func (p *project) savePre(c *preCheck) {
	if b, err := json.Marshal(c); err == nil {
		os.MkdirAll(filepath.Dir(p.preFile(c.Task)), 0o755)
		os.WriteFile(p.preFile(c.Task), b, 0o644)
	}
}

func (p *project) dropPre(id string) {
	os.Remove(p.preFile(id))
	p.checkMu.Lock()
	delete(p.pres, id)
	p.checkMu.Unlock()
}

// beforeMerge runs [auto] before_merge_check for t before it merges (D199). It returns busy with
// the result while the check runs, or another task's does, or when it failed and t went back to
// its owner. Not busy: merge, and tree is the tree the check passed on ("" with no check).
func (p *project) beforeMerge(t *task.Task) (res remote.MergeResult, tree string, busy bool) {
	line := p.Config.Auto.BeforeMergeCheck
	if line == "" {
		return res, "", false
	}
	tip, err := workspace.Head(p.Root, "refs/heads/"+t.Branch)
	if err != nil {
		return remote.MergeResult{Err: fmt.Errorf("reading %s's branch %s: %w", t.ID, t.Branch, err)}, "", true
	}
	// A branch already in the integration branch re-applies a reverted merge (D190): nothing new
	// to try, and the check after merging judges it.
	if exec.Command("git", "-C", p.Root, "merge-base", "--is-ancestor", tip, "HEAD").Run() == nil {
		return res, "", false
	}
	p.checkMu.Lock()
	c := p.pres[t.ID]
	p.checkMu.Unlock()
	if c == nil {
		saved := &preCheck{}
		if b, err := os.ReadFile(p.preFile(t.ID)); err == nil && json.Unmarshal(b, saved) == nil && saved.Task == t.ID && saved.Tip == tip && saved.Passed {
			return res, saved.Tree, false // passed before a restart
		}
	}
	if c != nil && c.Tip != tip { // a new round since: its result says nothing about this tip
		p.dropPre(t.ID)
		c = nil
	}
	if c == nil {
		if id := p.otherPre(t); id != "" {
			return remote.MergeResult{Wait: fmt.Sprintf("%s's check before merging is running", id)}, "", true
		}
		c, res, busy = p.startPre(t, tip, line)
		if busy || c == nil {
			return res, "", busy
		}
	}
	select {
	case <-c.done:
	default:
		return remote.MergeResult{Wait: fmt.Sprintf("before_merge_check running for %s", time.Since(c.Started).Round(time.Second))}, "", true
	}
	if c.err == nil {
		c.Passed = true
		p.savePre(c)
		return res, c.Tree, false
	}
	p.dropPre(t.ID)
	integ := p.Config.Settings.IntegrationBranch
	if _, err := p.Store.Send(&mail.Message{From: mail.Watcher, To: []string{t.Owner}, Cc: p.holders("task.manage"), Kind: "changes-requested", Task: t.ID,
		Subject: fmt.Sprintf("%s: the check before merging failed", t.ID),
		Body: fmt.Sprintf("%s was approved, but [auto] before_merge_check failed on a trial merge of %s (%.10s) into %s, so nothing was merged. "+
			"Fix it on your branch and ask for review again.\n\n%v\n", t.ID, t.Branch, tip, integ, c.err)}); err != nil {
		return remote.MergeResult{Err: fmt.Errorf("%s's check before merging failed, and sending it back failed: %w", t.ID, err)}, "", true
	}
	return remote.MergeResult{Checked: fmt.Sprintf("before_merge_check failed on %.10s", tip)}, "", true
}

// treeOf is ref's tree in dir, or "".
func treeOf(dir, ref string) string {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--verify", "--quiet", ref+"^{tree}").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// otherPre is the task whose before_merge_check is running, if it isn't t (D199): one check at a
// time, so other merges wait.
func (p *project) otherPre(t *task.Task) string {
	p.checkMu.Lock()
	defer p.checkMu.Unlock()
	for id, o := range p.pres {
		if id != t.ID && !o.Passed {
			return id
		}
	}
	return ""
}

// startPre makes the trial merge and starts the check on it in the background, waiting up to
// checkGrace. A trial merge that conflicts runs no check: the real merge reports the conflict.
func (p *project) startPre(t *task.Task, tip, line string) (*preCheck, remote.MergeResult, bool) {
	dir := filepath.Join(p.Home, "state", "pre-merge", t.ID+".tree")
	exec.Command("git", "-C", p.Root, "worktree", "remove", "--force", dir).Run()
	os.RemoveAll(dir)
	exec.Command("git", "-C", p.Root, "worktree", "prune").Run()
	integ := p.Config.Settings.IntegrationBranch
	if out, err := exec.Command("git", "-C", p.Root, "worktree", "add", "-q", "--detach", dir, integ).CombinedOutput(); err != nil {
		return nil, remote.MergeResult{Err: fmt.Errorf("making a trial merge of %s: %v: %s", t.ID, err, strings.TrimSpace(string(out)))}, true
	}
	cleanup := func() {
		exec.Command("git", "-C", p.Root, "worktree", "remove", "--force", dir).Run()
		os.RemoveAll(dir)
	}
	conflicts, err := workspace.Merge(dir, t.Branch, fmt.Sprintf("Trial merge %s (before_merge_check)", t.ID))
	if err != nil || len(conflicts) > 0 {
		cleanup()
		if err != nil {
			return nil, remote.MergeResult{Err: fmt.Errorf("trial merge of %s: %w", t.ID, err)}, true
		}
		return nil, remote.MergeResult{}, false
	}
	head, _ := workspace.Head(dir, "HEAD")
	tree := treeOf(dir, "HEAD")
	c := &preCheck{Task: t.ID, Tip: tip, Tree: tree, Started: time.Now(), done: make(chan struct{})}
	p.savePre(c)
	p.checkMu.Lock()
	if p.pres == nil {
		p.pres = map[string]*preCheck{}
	}
	p.pres[t.ID] = c
	p.checkMu.Unlock()
	go func() {
		c.err = afterMergeCheck(dir, line, "AW_TASK="+t.ID, "AW_MERGE_HEAD="+head, "AW_HOME="+p.Home)
		cleanup()
		close(c.done)
	}()
	select {
	case <-c.done:
	case <-time.After(checkGrace):
	}
	return c, remote.MergeResult{}, false
}
