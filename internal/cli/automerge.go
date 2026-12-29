package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"agent-watch/internal/auto"
	"agent-watch/internal/mail"
	"agent-watch/internal/remote"
	"agent-watch/internal/task"
	"agent-watch/internal/workspace"
)

// autoMerge merges an approved remote task by aw's rules (D174). The dispatcher has checked that
// its current Loop delivered (verify passed) the branch the reviewer approved. Here: the diff
// against the integration branch touches no protected path, and the main checkout is clean on
// the integration branch; then it merges as aw merge does, as the first merge holder, or the
// watcher with none.
func (p *project) autoMerge(t *task.Task) remote.MergeResult {
	integ := p.Config.Settings.IntegrationBranch
	res, busy := p.pendingCheck(t)
	if m := t.NotPushed(); m != nil && res.Err == nil { // D233: merged already
		return remote.MergeResult{Wait: fmt.Sprintf("merged as %.10s, not pushed", m.Head)}
	}
	if busy {
		return res
	}
	if id := p.otherPre(t); id != "" {
		return remote.MergeResult{Wait: fmt.Sprintf("%s's check before merging is running", id)}
	}
	out, err := exec.Command("git", "-C", p.Root, "diff", "--name-only", "--no-renames", integ+"...refs/heads/"+t.Branch, "--").CombinedOutput()
	if err != nil {
		return remote.MergeResult{Err: fmt.Errorf("listing %s's changes: %v: %s", t.Branch, err, strings.TrimSpace(string(out)))}
	}
	files := strings.Fields(string(out))
	reverts, err := p.takenOut(t, "refs/heads/"+integ)
	if err != nil {
		return remote.MergeResult{Err: err}
	}
	back, err := p.putBackFiles(reverts) // D239: merged too, though the diff doesn't show them
	if err != nil {
		return remote.MergeResult{Err: err}
	}
	for _, f := range append(files, back...) {
		for _, g := range p.Config.Auto.Protect {
			if auto.Match(g, f) {
				p.noteRefusal(t, f, g) // D198: a decision in the summary
				return remote.MergeResult{Refused: fmt.Sprintf("%s's branch %s touches %s (protected: %s), so aw won't merge it by itself. "+
					"Merge it yourself with `aw merge %s` if it's right.", t.ID, t.Branch, f, g, t.ID)}
			}
		}
	}
	if br, err := workspace.Branch(p.Root); err != nil {
		return remote.MergeResult{Err: err}
	} else if br != integ {
		return remote.MergeResult{Wait: fmt.Sprintf("the main checkout is on %q, not %q", br, integ)}
	}
	if err := workspace.Clean(p.Root); err != nil {
		return remote.MergeResult{Wait: "the main checkout has uncommitted changes"}
	}
	res, checked, busy := p.beforeMerge(t)
	if busy {
		return res
	}
	from := mail.Watcher
	if hs := p.holders("merge"); len(hs) > 0 {
		from = hs[0]
	}
	head, err := mergeBranch(p, from, t)
	var c errConflict
	switch {
	case errors.As(err, &c):
		return remote.MergeResult{Conflict: strings.Join(c.files, ", ")}
	case err != nil:
		return remote.MergeResult{Err: err}
	}
	if checked != "" {
		p.dropPre(t.ID)
	}
	if p.Config.Auto.AfterMergeCheck == "" {
		return p.mergedByRules(t, from, head)
	}
	if checked != "" && treeOf(p.Root, head) == checked {
		return p.mergedByRules(t, from, head) // D199: before_merge_check passed on this very tree
	}
	return p.startCheck(t, from, head)
}

// mergeDone tells qa that t is merged as head. With no qa agent it tells the human, passes QA and
// accepts: those two are recorded, and mailed to nobody, as nobody has to act on them (D232).
func (p *project) mergeDone(t *task.Task, from, head string) remote.MergeResult {
	noQA, next := len(p.holders("qa")) == 0, "Ready for QA."
	if noQA {
		next = "There's no qa agent, so aw's rules pass QA and accept it: nothing is left to do."
	}
	if _, _, err := announceMerge(p, from, t, head, next); err != nil {
		return remote.MergeResult{Err: err}
	}
	if noQA { // D175: no qa agent: the watcher passes QA and accepts
		for _, k := range []string{"qa-passed", "accepted"} {
			if _, err := p.Store.Send(&mail.Message{From: mail.Watcher, Kind: k, Task: t.ID,
				Subject: fmt.Sprintf("%s %s (merged by rules, no qa agent)", t.ID, k),
				Body:    fmt.Sprintf("%s is merged by aw's rules and there's no qa agent, so the watcher sends %s.\n", t.ID, k)}); err != nil {
				return remote.MergeResult{Err: fmt.Errorf("merged %s, but %s failed: %w", t.ID, k, err)}
			}
		}
	}
	return remote.MergeResult{Merged: fmt.Sprintf("%.10s", head)}
}

// What a project's checkTimeout and checkGrace start as. checkTimeout bounds one run of an [auto]
// hook. checkGrace is how long the watcher's tick waits for a check around a merge before going on
// and picking up the result on a later tick (D183).
const (
	defaultCheckTimeout = 30 * time.Minute
	defaultCheckGrace   = 2 * time.Second
)

// mergeCheck is one after_merge_check running in the background (D183). Its file in
// .aw/state/merge-checks says a merge is waiting on it, so a watcher restart runs it again.
type mergeCheck struct {
	Task, From, Head string
	Started          time.Time
	done             chan struct{}
	err              error
}

func (p *project) checkFile(id string) string {
	return filepath.Join(p.Home, "state", "merge-checks", id+".json")
}

// startCheck runs after_merge_check on merge commit head in the background and waits up to
// checkGrace for it, so a quick check is settled on this tick.
func (p *project) startCheck(t *task.Task, from, head string) remote.MergeResult {
	c := &mergeCheck{Task: t.ID, From: from, Head: head, Started: time.Now()}
	if b, err := json.Marshal(c); err == nil {
		os.MkdirAll(filepath.Dir(p.checkFile(t.ID)), 0o755)
		os.WriteFile(p.checkFile(t.ID), b, 0o644)
	}
	p.runCheck(c)
	res, _ := p.pendingCheck(t)
	return res
}

func (p *project) runCheck(c *mergeCheck) {
	c.done = make(chan struct{})
	p.checkMu.Lock()
	if p.checks == nil {
		p.checks = map[string]*mergeCheck{}
	}
	p.checks[c.Task] = c
	p.checkMu.Unlock()
	line := p.Config.Auto.AfterMergeCheck
	go func() {
		c.err = p.afterMergeCheck(p.Root, line, "AW_TASK="+c.Task, "AW_MERGE_HEAD="+c.Head)
		close(c.done)
	}()
	select {
	case <-c.done:
	case <-time.After(p.checkGrace):
	}
}

// settleOther settles a finished check whose task wasn't the one merging (D195): it was blocked,
// or otherwise left approved, while the check ran. A failure is reverted as usual. A pass keeps
// the merge, but a task that isn't approved any more isn't announced: the human and the managers
// are told, and decide.
func (p *project) settleOther(id string, c *mergeCheck) error {
	drop := func() {
		os.Remove(p.checkFile(id))
		p.checkMu.Lock()
		delete(p.checks, id)
		p.checkMu.Unlock()
	}
	t, err := p.Tasks.Get(id)
	if err != nil {
		drop() // the task is gone: nothing to settle
		return nil
	}
	if t.State == task.Approved {
		res, _ := p.pendingCheck(t)
		return res.Err
	}
	drop()
	if c.err != nil {
		return p.revertMerge(t, c.Head, c.err).Err
	}
	_, err = p.Store.Send(&mail.Message{From: mail.Watcher, To: []string{mail.Human}, Cc: p.holders("task.manage"), Kind: "status", Task: id,
		Subject: fmt.Sprintf("%s's check after merging passed, but it is %s", id, t.State),
		Body: fmt.Sprintf("The watcher merged %s as %.10s and its check after merging passed, but %s was moved to %s while the check ran, "+
			"so the merge stays on %s and nothing was announced. Revert it, or send it on to qa, as you decide.\n",
			id, c.Head, id, t.State, p.Config.Settings.IntegrationBranch)})
	return err
}

// pendingCheck settles a merge waiting on its check (D183): still running, wait; passed, tell
// everyone; failed, revert. A check left by a watcher that stopped runs again. While any merge
// waits on its check, no other task merges, so each check judges one merge.
func (p *project) pendingCheck(t *task.Task) (remote.MergeResult, bool) {
	files, _ := filepath.Glob(p.checkFile("*"))
	for _, f := range files {
		id := strings.TrimSuffix(filepath.Base(f), ".json")
		p.checkMu.Lock()
		c := p.checks[id]
		p.checkMu.Unlock()
		if c == nil { // left by a watcher that stopped
			c = &mergeCheck{}
			b, err := os.ReadFile(f)
			if err != nil || json.Unmarshal(b, c) != nil || c.Task != id ||
				exec.Command("git", "-C", p.Root, "merge-base", "--is-ancestor", c.Head, "HEAD").Run() != nil {
				os.Remove(f) // unreadable, or the merge is no longer there
				continue
			}
			p.runCheck(c)
		}
		if id != t.ID {
			select {
			case <-c.done: // D195: its task no longer comes here (blocked meanwhile): settle it now
				if err := p.settleOther(id, c); err != nil {
					return remote.MergeResult{Err: err}, true
				}
				continue
			default:
			}
			return remote.MergeResult{Wait: fmt.Sprintf("%s's check after merging is running", id)}, true
		}
		select {
		case <-c.done:
		default:
			return remote.MergeResult{Wait: fmt.Sprintf("merged as %.10s; after_merge_check running for %s",
				c.Head, time.Since(c.Started).Round(time.Second))}, true
		}
		os.Remove(f)
		p.checkMu.Lock()
		delete(p.checks, id)
		p.checkMu.Unlock()
		if c.err != nil {
			return p.revertMerge(t, c.Head, c.err), true
		}
		return p.mergedByRules(t, c.From, c.Head), true
	}
	return remote.MergeResult{}, false
}

// runHook runs line with sh in dir, up to checkTimeout, and returns the output's last 4000 bytes.
func (p *project) runHook(dir, line string, env ...string) (string, error) {
	cx, cancel := context.WithTimeout(context.Background(), p.checkTimeout)
	defer cancel()
	c := exec.CommandContext(cx, "sh", "-c", line)
	c.Dir = dir
	if len(env) > 0 {
		c.Env = append(os.Environ(), env...)
	}
	out, err := c.CombinedOutput()
	if len(out) > 4000 {
		out = append([]byte("…"), out[len(out)-4000:]...)
	}
	return string(out), err
}

// afterMergeCheck runs line with sh in dir; a failure carries the output's tail. The watcher's
// check gets AW_TASK and AW_MERGE_HEAD (D189), so it can diff the merge itself
// ("$AW_MERGE_HEAD^1" "$AW_MERGE_HEAD") even if HEAD has moved on since.
func (p *project) afterMergeCheck(dir, line string, env ...string) error {
	out, err := p.runHook(dir, line, env...)
	if err == nil {
		return nil
	}
	return fmt.Errorf("`%s` failed (%v):\n%s", line, err, strings.TrimRight(out, "\n"))
}

// revertMerge undoes merge commit head after its check failed (D175): git revert -m 1, an
// urgent bug with the output, the task blocked, the human told.
func (p *project) revertMerge(t *task.Task, head string, why error) remote.MergeResult {
	integ := p.Config.Settings.IntegrationBranch
	if out, err := exec.Command("git", "-C", p.Root, "revert", "-m", "1", "--no-edit", head).CombinedOutput(); err != nil {
		return remote.MergeResult{Err: fmt.Errorf("%s's check after merging failed and reverting %.10s failed too: %v: %s. "+
			"%s is broken until someone reverts it by hand. The check said: %v", t.ID, head, err, strings.TrimSpace(string(out)), integ, why)}
	}
	bug, err := p.Tasks.Report(mail.Watcher, t.ID, task.Task{Title: fmt.Sprintf("%s broke the check after merging", t.ID), Priority: task.Urgent,
		Body: fmt.Sprintf("Merging %s (%s) into %s as %.10s failed [auto] after_merge_check, so aw reverted it.\n\n%v\n", t.ID, t.Branch, integ, head, why)})
	if err != nil {
		return remote.MergeResult{Err: fmt.Errorf("reverted %s, but filing the bug failed: %w", t.ID, err)}
	}
	if t.State != task.Blocked { // D195: already blocked while its check ran
		if _, err := p.Tasks.Block(mail.Watcher, t.ID, fmt.Sprintf("after_merge_check failed; merge reverted; %s filed", bug.ID)); err != nil {
			return remote.MergeResult{Err: fmt.Errorf("reverted %s and filed %s, but blocking it failed: %w", t.ID, bug.ID, err)}
		}
	}
	if _, err := p.Store.Send(&mail.Message{From: mail.Watcher, To: []string{mail.Human}, Cc: p.holders("task.manage"), Kind: "status", Task: t.ID,
		Subject: fmt.Sprintf("%s merged and reverted: after_merge_check failed (%s filed)", t.ID, bug.ID),
		Body: fmt.Sprintf("The watcher merged %s by aw's rules, the check after merging failed, and the merge is reverted on %s. "+
			"%s is filed as urgent and %s is blocked.\n\n%v\n", t.ID, integ, bug.ID, t.ID, why)}); err != nil {
		return remote.MergeResult{Err: fmt.Errorf("reverted %s and filed %s, but telling the human failed: %w", t.ID, bug.ID, err)}
	}
	return remote.MergeResult{Reverted: bug.ID}
}

// managersOrHuman is who hears about task moves: the task managers, or the human with none.
func (p *project) managersOrHuman() []string {
	if to := p.holders("task.manage"); len(to) > 0 {
		return to
	}
	return []string{mail.Human}
}
