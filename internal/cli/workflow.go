package cli

import (
	"fmt"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"

	"agent-watch/internal/mail"
	"agent-watch/internal/task"
	"agent-watch/internal/workspace"
)

// holders lists the agents whose persona has capability, sorted by name.
func (p *project) holders(capability string) []string {
	var out []string
	for _, a := range p.Config.Agents {
		if a.Persona.Has(capability) {
			out = append(out, a.Name)
		}
	}
	return out
}

// worktree returns an agent's worktree (creating it if needed), or "" if its persona has none.
func (p *project) worktree(name string) (string, error) {
	a, ok := p.Config.Agent(name)
	if !ok || a.Persona.Workspace != "worktree" {
		return "", nil
	}
	return p.Manager.Workspace(a)
}

// branchHook creates or switches to the task's branch in its owner's worktree (D14).
// It runs under the task lock, so a git failure means the task doesn't start.
func (p *project) branchHook(t *task.Task) error {
	if a, ok := p.Config.Agent(t.Owner); ok && a.Remote() { // D112
		return fmt.Errorf("the watcher starts %s's tasks: it dispatches them to coxswain as Loops", t.Owner)
	}
	dir, err := p.worktree(t.Owner)
	if err != nil || dir == "" {
		return err
	}
	branch := "aw/" + t.Owner + "/" + t.ID
	if err := workspace.Switch(dir, branch, p.Config.Settings.IntegrationBranch); err != nil {
		return err
	}
	t.Branch = branch
	return nil
}

func reviewCmd(d Deps) *cobra.Command {
	c := &cobra.Command{Use: "review", Short: "Reviewer tools"}
	c.AddCommand(&cobra.Command{
		Use:   "checkout <id>",
		Short: "Check out a task's branch (detached) in your worktree (review)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, me, err := d.caller()
			if err != nil {
				return err
			}
			if err := require(p, me, "review"); err != nil {
				return err
			}
			dir, err := p.worktree(me)
			if err != nil {
				return err
			}
			if dir == "" {
				return fmt.Errorf("%s has no worktree to check the branch out in", me)
			}
			t, err := p.Tasks.Get(args[0])
			if err != nil {
				return err
			}
			if t.Branch == "" {
				return fmt.Errorf("%s has no branch yet (its owner hasn't run aw task start)", t.ID)
			}
			if err := workspace.Detach(dir, t.Branch); err != nil {
				return err
			}
			head, _ := workspace.Head(dir, "HEAD")
			fmt.Fprintf(cmd.OutOrStdout(), "checked out %s (%.10s, detached) in %s\nDiff against %s: git diff %s...HEAD\n",
				t.Branch, head, dir, p.Config.Settings.IntegrationBranch, p.Config.Settings.IntegrationBranch)
			return nil
		},
	})
	return c
}

func mergeCmd(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "merge <id>",
		Short: "Merge an approved task's branch into the integration branch (merge)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, me, err := d.caller()
			if err != nil {
				return err
			}
			if err := require(p, me, "merge"); err != nil {
				return err
			}
			t, err := p.Tasks.Get(args[0])
			if err != nil {
				return err
			}
			if t.State != task.Approved {
				return fmt.Errorf("%s is %s: only approved tasks can be merged", t.ID, t.State)
			}
			if t.Branch == "" {
				return fmt.Errorf("%s has no branch to merge", t.ID)
			}
			integ := p.Config.Settings.IntegrationBranch
			if m := t.NotPushed(); m != nil { // D233
				fmt.Fprintf(cmd.OutOrStdout(), "%s is already merged into %s (%.10s), %s\n", t.ID, integ, m.Head, p.pushHint())
				return nil
			}
			head, told, notes, err := mergeTask(p, me, t, nil)
			if err != nil {
				return err
			}
			if told == "" {
				fmt.Fprintf(cmd.OutOrStdout(), "merged %s into %s (%.10s), %s. aw announces it then\n", t.ID, integ, head, p.pushHint())
				return nil
			}
			fmt.Fprintf(cmd.OutOrStdout(), "merged %s into %s (%.10s); told %s\n", t.ID, integ, head, told)
			fmt.Fprint(cmd.OutOrStdout(), notes)
			return nil
		},
	}
}

// errConflict is a merge that conflicted; mergeTask has sent the task back as changes-requested.
type errConflict struct{ files []string }

// errCheck is a merge whose check after merging failed (D175); nobody has been told.
type errCheck struct{ err error }

func (e errCheck) Error() string { return e.err.Error() }

func (e errConflict) Error() string {
	return fmt.Sprintf("not merged: conflict in %s. Sent back to its owner as changes-requested", strings.Join(e.files, ", "))
}

// mergeTask merges an approved task's branch into the integration branch in the main checkout,
// as me, and tells qa (D12, D90, D232). It's aw merge's work, and the watcher's when
// it merges by rules (D174). A conflict sends the task back to its owner and returns errConflict.
// check, if set, runs after the merge commit and before anyone is told (D175); its error comes
// back as errCheck with the merge still in place, for the caller to revert. told is "" when the
// merge waits for the push (D233).
func mergeTask(p *project, me string, t *task.Task, check func() error) (head, told, notes string, err error) {
	if head, err = mergeBranch(p, me, t); err != nil {
		return head, "", "", err
	}
	if check != nil {
		if err := check(); err != nil {
			return head, "", "", errCheck{err}
		}
	}
	if held, err := p.holdMerge(t, me, head, false); held {
		return head, "", "", err
	}
	told, notes, err = announceMerge(p, me, t, head, "Ready for QA.")
	return head, told, notes, err
}

// mergeBranch merges t's branch into the integration branch in the main checkout and returns
// the merge commit; a conflict tells the owner and is errConflict.
func mergeBranch(p *project, me string, t *task.Task) (string, error) {
	integ := p.Config.Settings.IntegrationBranch
	if br, err := workspace.Branch(p.Root); err != nil {
		return "", err
	} else if br != integ {
		return "", fmt.Errorf("the main checkout is on %q, not the integration branch %q: switch it first", br, integ)
	}
	if err := workspace.Clean(p.Root); err != nil {
		return "", err
	}
	// D190: a branch already in the integration branch merges as nothing. After aw reverted its
	// merge, re-merging means reverting that revert; otherwise there's nothing to merge.
	if exec.Command("git", "-C", p.Root, "merge-base", "--is-ancestor", "refs/heads/"+t.Branch, "HEAD").Run() == nil {
		rev, err := revertOf(p.Root, t.ID)
		if err != nil {
			return "", err
		}
		if rev == "" {
			return "", fmt.Errorf("%s's branch %s is already in %s: there's nothing to merge", t.ID, t.Branch, integ)
		}
		msg := fmt.Sprintf("Reapply %s: %s (revert %.10s)", t.ID, t.Title, rev)
		if out, err := exec.Command("git", "-C", p.Root, "revert", "--no-edit", rev).CombinedOutput(); err != nil {
			exec.Command("git", "-C", p.Root, "revert", "--abort").Run()
			return "", fmt.Errorf("re-applying %s by reverting its revert %.10s failed: %v: %s", t.ID, rev, err, strings.TrimSpace(string(out)))
		}
		if out, err := exec.Command("git", "-C", p.Root, "commit", "--amend", "-q", "--no-verify", "-m", msg).CombinedOutput(); err != nil {
			return "", fmt.Errorf("re-applied %s, but naming the commit failed: %v: %s", t.ID, err, strings.TrimSpace(string(out)))
		}
		head, _ := workspace.Head(p.Root, "HEAD")
		return head, nil
	}
	conflicts, err := workspace.Merge(p.Root, t.Branch, fmt.Sprintf("Merge %s: %s (%s)", t.ID, t.Title, t.Branch))
	if err != nil {
		return "", err
	}
	if len(conflicts) > 0 {
		_, err := p.Store.Send(&mail.Message{From: me, To: []string{t.Owner}, Kind: "changes-requested", Task: t.ID,
			Subject: fmt.Sprintf("%s: merge conflict with %s", t.ID, integ),
			Body: fmt.Sprintf("Merging %s into %s conflicts in:\n  %s\nRebase or merge %s into your branch, resolve the conflicts, and ask for review again.\n",
				t.Branch, integ, strings.Join(conflicts, "\n  "), integ)})
		if err != nil {
			return "", fmt.Errorf("merge conflict in %s, and telling %s failed: %w", strings.Join(conflicts, ", "), t.Owner, err)
		}
		return "", errConflict{conflicts}
	}
	head, _ := workspace.Head(p.Root, "HEAD")
	return head, nil
}

// revertOf is the newest commit on HEAD that reverts task id's merge and hasn't been re-applied
// since (D190), or "".
func revertOf(root, id string) (string, error) {
	out, err := exec.Command("git", "-C", root, "log", "--format=%H %s", "HEAD").Output()
	if err != nil {
		return "", fmt.Errorf("reading the history: %w", err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		sha, subject, _ := strings.Cut(line, " ")
		switch {
		case strings.HasPrefix(subject, "Reapply "+id+":"), strings.HasPrefix(subject, `Revert "Revert "Merge `+id+":"):
			return "", nil // re-applied after its newest revert
		case strings.HasPrefix(subject, `Revert "Merge `+id+":"), strings.HasPrefix(subject, `Revert "Reapply `+id+":"):
			return sha, nil
		}
	}
	return "", nil
}

// announceMerge tells qa (the human with none) that t is merged as head and what is next, with the
// notes synced (D90). Nobody else hears of it (D232). told is who, as aw mail send says it.
func announceMerge(p *project, me string, t *task.Task, head, next string) (told, notes string, err error) {
	integ := p.Config.Settings.IntegrationBranch
	notes = syncNotes(p, integ) // D90
	m, err := p.Store.Send(&mail.Message{From: me, Kind: "merged", Task: t.ID,
		Subject: fmt.Sprintf("%s merged into %s", t.ID, integ),
		Body:    fmt.Sprintf("%s (%s) is merged into %s as %.10s. %s\n", t.ID, t.Branch, integ, head, next) + notes})
	if err != nil {
		return "", notes, fmt.Errorf("merged %s into %s, but the merged mail failed: %w", t.ID, integ, err)
	}
	return sentTo(m), notes, nil
}

func checkCmd(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "check",
		Short: "List files worktree agents changed outside their persona's writes globs",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			v, err := p.Manager.WriteViolations()
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if len(v) == 0 {
				fmt.Fprintln(out, "no violations")
				return nil
			}
			n := 0
			for _, a := range p.Config.Agents {
				for _, f := range v[a.Name] {
					fmt.Fprintf(out, "%s\t%s\n", a.Name, f)
					n++
				}
			}
			return fmt.Errorf("%d file(s) changed outside their writes globs", n)
		},
	}
}

// syncNotes fast-forwards the qa worktrees after a merge and says what happened, one line each (D90).
func syncNotes(p *project, integ string) string {
	syncs, err := p.Manager.SyncQA()
	var b strings.Builder
	for _, s := range syncs {
		switch {
		case s.Moved:
			fmt.Fprintf(&b, "%s's worktree is now at %.10s.\n", s.Agent, s.To)
		case s.Skip != "":
			fmt.Fprintf(&b, "%s's worktree wasn't updated: %s. Run `git merge --ff-only %s` there when it's free.\n", s.Agent, s.Skip, integ)
		}
	}
	if err != nil {
		fmt.Fprintf(&b, "Updating the qa worktrees failed: %v\n", err)
	}
	return b.String()
}
