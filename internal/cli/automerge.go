package cli

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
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
	out, err := exec.Command("git", "-C", p.Root, "diff", "--name-only", integ+"...refs/heads/"+t.Branch, "--").CombinedOutput()
	if err != nil {
		return remote.MergeResult{Err: fmt.Errorf("listing %s's changes: %v: %s", t.Branch, err, strings.TrimSpace(string(out)))}
	}
	for _, f := range strings.Fields(string(out)) {
		for _, g := range p.Config.Auto.Protect {
			if auto.Match(g, f) {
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
	from := mail.Watcher
	if hs := p.holders("merge"); len(hs) > 0 {
		from = hs[0]
	}
	var check func() error
	if line := p.Config.Auto.AfterMergeCheck; line != "" {
		check = func() error { return afterMergeCheck(p.Root, line) }
	}
	head, _, _, err := mergeTask(p, from, t, check)
	var c errConflict
	var ce errCheck
	switch {
	case errors.As(err, &c):
		return remote.MergeResult{Conflict: strings.Join(c.files, ", ")}
	case errors.As(err, &ce):
		return p.revertMerge(t, head, ce.err)
	case err != nil:
		return remote.MergeResult{Err: err}
	}
	if len(p.holders("qa")) == 0 { // D175: no qa agent: the watcher passes QA and accepts
		for _, k := range []string{"qa-passed", "accepted"} {
			if _, err := p.Store.Send(&mail.Message{From: mail.Watcher, To: p.managersOrHuman(), Kind: k, Task: t.ID,
				Subject: fmt.Sprintf("%s %s (merged by rules, no qa agent)", t.ID, k),
				Body:    fmt.Sprintf("%s is merged by aw's rules and there's no qa agent, so the watcher sends %s.\n", t.ID, k)}); err != nil {
				return remote.MergeResult{Err: fmt.Errorf("merged %s, but %s failed: %w", t.ID, k, err)}
			}
		}
	}
	return remote.MergeResult{Merged: fmt.Sprintf("%.10s", head)}
}

// checkTimeout bounds [auto] after_merge_check; the watcher waits for it.
var checkTimeout = 30 * time.Minute

// runHook runs line with sh in dir, up to checkTimeout, and returns the output's last 4000 bytes.
func runHook(dir, line string) (string, error) {
	cx, cancel := context.WithTimeout(context.Background(), checkTimeout)
	defer cancel()
	c := exec.CommandContext(cx, "sh", "-c", line)
	c.Dir = dir
	out, err := c.CombinedOutput()
	if len(out) > 4000 {
		out = append([]byte("…"), out[len(out)-4000:]...)
	}
	return string(out), err
}

// afterMergeCheck runs line with sh in dir; a failure carries the output's tail.
func afterMergeCheck(dir, line string) error {
	out, err := runHook(dir, line)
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
	if _, err := p.Tasks.Block(mail.Watcher, t.ID, fmt.Sprintf("after_merge_check failed; merge reverted; %s filed", bug.ID)); err != nil {
		return remote.MergeResult{Err: fmt.Errorf("reverted %s and filed %s, but blocking it failed: %w", t.ID, bug.ID, err)}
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
