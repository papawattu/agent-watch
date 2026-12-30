package cli

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"agent-watch/internal/coxswain"
	"agent-watch/internal/remote"
	"agent-watch/internal/task"
)

// notOurs is why the rules may not approve a Loop's plan, whatever it says, or "" (D262): only a Loop
// that aw made for a task of this project that is still under way.
func (p *project) notOurs(l coxswain.Loop) string {
	if got := l.Labels[remote.ProjectLabel]; got != p.Config.Settings.Project {
		return fmt.Sprintf("the Loop is labelled for project %q, not %q", got, p.Config.Settings.Project)
	}
	id := l.Labels[coxswain.TaskLabel]
	t, err := p.Tasks.Get(id)
	if err != nil {
		return fmt.Sprintf("the Loop's task %q isn't on the board", id)
	}
	if t.State != task.InProgress || t.Owner != l.Labels[coxswain.AgentLabel] {
		return fmt.Sprintf("the Loop's task %s is %s, owned by %s", t.ID, t.State, dash(t.Owner))
	}
	return ""
}

const (
	pushRetry   = 10 * time.Minute
	pushTimeout = 30 * time.Second
)

// pusher pushes the integration branch for the watcher (D262). After a failure it waits pushRetry, and
// told is true while the same commit keeps failing.
func (p *project) pusher(now func() time.Time) func() (did string, told bool, err error) {
	if now == nil {
		now = time.Now
	}
	var failed string
	var at time.Time
	return func() (string, bool, error) {
		head, remote, branch, err := p.toPush()
		if err != nil || head == "" {
			return "", false, err
		}
		if failed != "" && now().Sub(at) < pushRetry {
			return "", false, nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), pushTimeout)
		defer cancel()
		// The commit, not the branch: what was looked at is what is pushed.
		cmd := exec.CommandContext(ctx, "git", "-C", p.Root, "push", "-q", remote, head+":refs/heads/"+branch)
		cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -o BatchMode=yes")
		cmd.WaitDelay = time.Second
		out, err := cmd.CombinedOutput()
		if err != nil {
			told := failed == head
			failed, at = head, now()
			return "", told, fmt.Errorf("git push %s %.10s:%s: %w: %s", remote, head, branch, err, short(strings.TrimSpace(string(out)), 500))
		}
		failed = ""
		return fmt.Sprintf("pushed %.10s to %s/%s", head, remote, branch), false, nil
	}
}

// toPush is the integration branch's commit when its remote doesn't have it, and where it goes. head is
// "" when there is nothing to push, or while the check after a merge may still revert it.
func (p *project) toPush() (head, remote, branch string, err error) {
	if running, _ := filepath.Glob(p.checkFile("*")); len(running) > 0 {
		return "", "", "", nil
	}
	ref := p.trackingRef()
	remote, branch, ok := strings.Cut(strings.TrimPrefix(ref, "refs/remotes/"), "/")
	if !ok {
		return "", "", "", nil // no remote: aw doctor says so
	}
	integ := p.Config.Settings.IntegrationBranch
	out, err := exec.Command("git", "-C", p.Root, "rev-parse", "-q", "--verify", "refs/heads/"+integ+"^{commit}").Output()
	if err != nil {
		return "", "", "", errors.New("can't read the integration branch " + integ)
	}
	head = strings.TrimSpace(string(out))
	if p.gitOK("rev-parse", "-q", "--verify", ref+"^{commit}") {
		there, err := p.isAncestor(head, ref)
		if err != nil || there {
			return "", "", "", err
		}
	}
	return head, remote, branch, nil
}
