package cli

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"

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
	head, _, _, err := mergeTask(p, from, t)
	var c errConflict
	switch {
	case errors.As(err, &c):
		return remote.MergeResult{Conflict: strings.Join(c.files, ", ")}
	case err != nil:
		return remote.MergeResult{Err: err}
	}
	return remote.MergeResult{Merged: fmt.Sprintf("%.10s", head)}
}
