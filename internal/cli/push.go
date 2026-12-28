package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/spf13/cobra"

	"agent-watch/internal/mail"
	"agent-watch/internal/remote"
	"agent-watch/internal/task"
)

// With [settings] merged_after_push, a merge is only recorded on its task (task.Merge) until the
// integration branch's remote-tracking ref has it (D233). The watcher and the next aw command
// notice that; then the merged mail goes out and moves the task to in-qa.

// noticesPush are the commands that look for a push before they run: those that show or move tasks,
// or read the mail.
var noticesPush = []string{"mail", "merge", "queue", "review", "task"}

// noticePush announces the merges pushed since the last look, before cmd runs. A problem is only
// said: the command still runs, and the merge is tried again.
func (d Deps) noticePush(cmd *cobra.Command) {
	for cmd.HasParent() && cmd.Parent().HasParent() {
		cmd = cmd.Parent()
	}
	if !slices.Contains(noticesPush, cmd.Name()) {
		return
	}
	p, err := d.load()
	if err != nil || !p.Config.Settings.MergedAfterPush {
		return // the command says what is wrong
	}
	if _, err := p.settlePushed(); err != nil {
		fmt.Fprintln(cmd.ErrOrStderr(), "aw:", err)
	}
}

// settlePushed looks at each merge that waits for the push: a pushed one is announced, and one that
// is gone from the integration branch is forgotten. It returns a line for each. One process does
// this at a time, so each merge is announced once.
func (p *project) settlePushed() (lines []string, err error) {
	tasks, err := p.Tasks.List()
	if err != nil || !slices.ContainsFunc(tasks, func(t *task.Task) bool { return t.NotPushed() != nil }) {
		return nil, err
	}
	path := filepath.Join(p.Home, "state", "push.lock")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	defer f.Close() // lets go of the lock too
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return nil, err
	}
	if tasks, err = p.Tasks.List(); err != nil { // another process may have announced some meanwhile
		return nil, err
	}
	var errs []error
	for _, t := range tasks {
		if t.NotPushed() == nil {
			continue
		}
		line, err := p.settleMerge(t)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s's merge: %w", t.ID, err))
		} else if line != "" {
			lines = append(lines, line)
		}
	}
	return lines, errors.Join(errs...)
}

// settleMerge does settlePushed's work for t.
func (p *project) settleMerge(t *task.Task) (string, error) {
	m := t.NotPushed()
	pushed, gone, err := p.pushState(m.Head)
	switch {
	case err != nil:
		return "", err
	case gone != "":
		return p.forgetMerge(t, gone)
	case !pushed && p.Config.Settings.MergedAfterPush:
		return "", nil
	case t.State != task.Approved:
		return "", nil // blocked: once it is unblocked
	}
	from := m.By
	if a, ok := p.Config.Agent(from); from != mail.Human && (!ok || !a.Persona.Has("merge")) {
		from = mail.Watcher // it left the team
	}
	if m.Rules {
		if res := p.mergeDone(t, from, m.Head); res.Err != nil {
			return "", res.Err
		}
	} else if _, _, err := announceMerge(p, from, t, m.Head, "Ready for QA."); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s's merge %.10s is pushed: announced", t.ID, m.Head), nil
}

// forgetMerge drops the record of a merge that was undone before the push: nobody hears of it, and
// t is approved again. Where aw's rules would merge it straight back, it is blocked and the human is
// told, as when its check fails (D175).
func (p *project) forgetMerge(t *task.Task, why string) (string, error) {
	m := t.NotPushed()
	owner, ok := p.Config.Agent(t.Owner)
	if t.State == task.Approved && (m.Rules || p.Config.Auto.Merge == "rules" && ok && owner.Remote()) {
		if _, err := p.Tasks.Block(mail.Watcher, t.ID, why+" before it was pushed"); err != nil {
			return "", err
		}
		if _, err := p.Store.Send(&mail.Message{From: mail.Watcher, To: []string{mail.Human}, Cc: p.holders("task.manage"), Kind: "status", Task: t.ID,
			Subject: fmt.Sprintf("%s blocked: its merge was undone before it was pushed", t.ID),
			Body: fmt.Sprintf("%s (%s) was merged as %.10s, and %s before it was pushed. Nobody was told of the merge. "+
				"%s is blocked, as aw's rules would merge it again: `aw task unblock %s` lets them.\n", t.ID, t.Branch, m.Head, why, t.ID, t.ID)}); err != nil {
			return "", err
		}
	}
	if _, err := p.Tasks.Unhold(mail.Watcher, t.ID, m.Head, why); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s's merge won't be announced: %s", t.ID, why), nil
}

// holdMerge records that by merged t as head, if merges wait for the push. held is false if they
// don't: then the caller announces it.
func (p *project) holdMerge(t *task.Task, by, head string, rules bool) (held bool, err error) {
	if !p.Config.Settings.MergedAfterPush {
		return false, nil
	}
	if _, err := p.Tasks.Hold(by, t.ID, task.Merge{Head: head, Rules: rules}); err != nil {
		return true, fmt.Errorf("merged %s into %s as %.10s, but recording it failed: %w", t.ID, p.Config.Settings.IntegrationBranch, head, err)
	}
	return true, nil
}

// mergedByRules is what follows a merge by rules: mergeDone, now or once it is pushed.
func (p *project) mergedByRules(t *task.Task, from, head string) remote.MergeResult {
	held, err := p.holdMerge(t, from, head, true)
	switch {
	case err != nil:
		return remote.MergeResult{Err: err}
	case held:
		return remote.MergeResult{Merged: fmt.Sprintf("%.10s", head)}
	}
	return p.mergeDone(t, from, head)
}

// mayAnnounce refuses a merged mail for a merge that isn't pushed (D233). The board asks it with
// its lock held.
func (p *project) mayAnnounce(m *task.Merge) error {
	if !p.Config.Settings.MergedAfterPush {
		return nil
	}
	pushed, gone, err := p.pushState(m.Head)
	switch {
	case err != nil:
		return err
	case gone != "":
		return errors.New(gone)
	case !pushed:
		return fmt.Errorf("the merge %.10s is %s. aw sends merged by itself then", m.Head, p.pushHint())
	}
	return nil
}

var revertsRE = regexp.MustCompile(`This reverts commit ([0-9a-f]{40,64})\b`)

// pushState says whether the merge commit head is pushed, or why it is gone from the integration
// branch: dropped, or reverted. No network is needed: git push moves the remote-tracking ref.
func (p *project) pushState(head string) (pushed bool, gone string, err error) {
	integ := p.Config.Settings.IntegrationBranch
	local := "refs/heads/" + integ
	if !p.gitOK("rev-parse", "-q", "--verify", local+"^{commit}") {
		return false, "", fmt.Errorf("can't read the integration branch %s", integ)
	}
	if !p.gitOK("cat-file", "-e", head+"^{commit}") {
		return false, fmt.Sprintf("the merge %.10s is no longer on %s", head, integ), nil
	}
	refs := []string{local}
	if ref := p.trackingRef(); ref != "" && p.gitOK("rev-parse", "-q", "--verify", ref+"^{commit}") {
		if pushed, err = p.isAncestor(head, ref); err != nil {
			return false, "", err
		}
		refs = append(refs, ref)
	}
	here, err := p.isAncestor(head, local)
	if err != nil {
		return false, "", err
	}
	if !here && !pushed {
		return false, fmt.Sprintf("the merge %.10s is no longer on %s", head, integ), nil
	}
	by, err := p.revertedBy(head, refs)
	if err != nil {
		return false, "", err
	}
	if by != "" {
		return false, fmt.Sprintf("the merge %.10s was reverted by %.10s", head, by), nil
	}
	return pushed, "", nil
}

// revertedBy is the commit on refs that reverts head and isn't itself reverted, or "". It goes by
// the line git revert writes in the message.
func (p *project) revertedBy(head string, refs []string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", p.Root, "log", "--format=%H%n%B%x00", "^" + head}, refs...)...).Output()
	if err != nil {
		return "", fmt.Errorf("reading the history: %w", err)
	}
	reverts := map[string][]string{} // the commits that revert each commit
	for _, c := range strings.Split(string(out), "\x00") {
		sha, msg, _ := strings.Cut(strings.TrimLeft(c, "\n"), "\n")
		for _, m := range revertsRE.FindAllStringSubmatch(msg, -1) {
			reverts[m[1]] = append(reverts[m[1]], sha)
		}
	}
	return standing(head, reverts), nil
}

// standing is a commit that reverts sha and stands, as nothing standing reverts it, or "". A
// commit's message can only name an older one, so this ends.
func standing(sha string, reverts map[string][]string) string {
	for _, r := range reverts[sha] {
		if standing(r, reverts) == "" {
			return r
		}
	}
	return ""
}

// trackingRef is the integration branch's remote-tracking ref: its upstream, else the branch of
// that name on the only remote, or on origin. "" without either.
func (p *project) trackingRef() string {
	integ := p.Config.Settings.IntegrationBranch
	up, _ := exec.Command("git", "-C", p.Root, "for-each-ref", "--format=%(upstream)", "refs/heads/"+integ).Output()
	if ref := strings.TrimSpace(string(up)); strings.HasPrefix(ref, "refs/remotes/") {
		return ref
	}
	out, _ := exec.Command("git", "-C", p.Root, "remote").Output()
	switch rs := strings.Fields(string(out)); {
	case len(rs) == 1:
		return "refs/remotes/" + rs[0] + "/" + integ
	case slices.Contains(rs, "origin"):
		return "refs/remotes/origin/" + integ
	}
	return ""
}

// pushHint is "not pushed" with how to push the integration branch.
func (p *project) pushHint() string {
	integ := p.Config.Settings.IntegrationBranch
	ref := strings.TrimPrefix(p.trackingRef(), "refs/remotes/")
	if ref == "" {
		return fmt.Sprintf("not pushed: git has no remote to push %s to", integ)
	}
	remote, branch, _ := strings.Cut(ref, "/")
	if branch != integ {
		branch = integ + ":" + branch
	}
	return fmt.Sprintf("not pushed: %s doesn't have it yet. Run `git push %s %s`", ref, remote, branch)
}

func (p *project) gitOK(args ...string) bool {
	return exec.Command("git", append([]string{"-C", p.Root}, args...)...).Run() == nil
}

func (p *project) isAncestor(commit, of string) (bool, error) {
	err := exec.Command("git", "-C", p.Root, "merge-base", "--is-ancestor", commit, of).Run()
	if e := (*exec.ExitError)(nil); errors.As(err, &e) && e.ExitCode() == 1 {
		return false, nil
	}
	return err == nil, err
}
