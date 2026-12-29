package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"agent-watch/internal/task"
	"agent-watch/internal/workspace"
)

// Git counts the commits of a reverted merge as merged, so merging the branch again brings in only
// what is new on it. aw puts the reverted work back first (D190, D239).

// logged is one commit of the history takenOut reads.
type logged struct {
	sha, subject string
	parents      []string
}

// oldReapplyRE is a re-apply from before D239, which names what it reverts only in its subject.
var oldReapplyRE = regexp.MustCompile(`^Reapply T-\d+: .*\(revert ([0-9a-f]{7,40})\)$`)

// quotedRE is the subject git gives a revert, and from 2.43 on a revert of a revert.
var quotedRE = regexp.MustCompile(`^(Revert|Reapply) "(.*)"$`)

// history is what base and t's branch have, newest first, with the commits that revert each one.
func (p *project) history(t *task.Task, base string) ([]logged, map[string][]string, error) {
	out, err := exec.Command("git", "-C", p.Root, "log", "--topo-order", "--format=%H%n%P%n%s%n%b%x00", base, "refs/heads/"+t.Branch, "--").Output()
	if err != nil {
		return nil, nil, fmt.Errorf("reading the history: %w", err)
	}
	var cs []logged
	var bodies []string
	for _, e := range strings.Split(string(out), "\x00") {
		f := strings.SplitN(strings.TrimPrefix(e, "\n"), "\n", 4)
		if len(f) < 4 {
			continue
		}
		cs = append(cs, logged{sha: f[0], parents: strings.Fields(f[1]), subject: f[2]})
		bodies = append(bodies, f[3])
	}
	reverts := map[string][]string{}
	older := func(i int, is func(logged) bool) {
		if j := slices.IndexFunc(cs[i+1:], is); j >= 0 {
			x := cs[i+1+j].sha
			reverts[x] = append(reverts[x], cs[i].sha)
		}
	}
	for i, c := range cs {
		if ms := revertsRE.FindAllStringSubmatch(bodies[i], -1); ms != nil {
			for _, m := range ms {
				reverts[m[1]] = append(reverts[m[1]], c.sha)
			}
		} else if m := oldReapplyRE.FindStringSubmatch(c.subject); m != nil {
			older(i, func(o logged) bool { return strings.HasPrefix(o.sha, m[1]) })
		} else if m := quotedRE.FindStringSubmatch(c.subject); m != nil { // its message was rewritten
			was := m[2]
			if m[1] == "Reapply" {
				was = `Revert "` + was + `"`
			}
			older(i, func(o logged) bool { return o.subject == was })
		}
	}
	return cs, reverts, nil
}

// takenOut is the reverts on base that keep work of t's branch out of it, newest first: each
// reverts a merge of t, nothing has reverted it since, on base or on the branch, and the branch
// still has the work. A later merge of a branch without that work replaced it. A revert made on
// the branch, merged since or not, isn't one of them: there the builder took the work out.
func (p *project) takenOut(t *task.Task, base string) ([]string, error) {
	branch := "refs/heads/" + t.Branch
	if !p.gitOK("rev-parse", "-q", "--verify", branch+"^{commit}") {
		return nil, fmt.Errorf("no branch %q to merge", t.Branch)
	}
	cs, reverts, err := p.history(t, base)
	if err != nil {
		return nil, err
	}
	index := map[string]int{}
	var merges []logged
	for i, c := range cs {
		index[c.sha] = i
		if strings.HasPrefix(c.subject, "Merge "+t.ID+": ") || strings.HasPrefix(c.subject, "Reapply "+t.ID+": ") {
			merges = append(merges, c)
		}
	}
	// tips are the branch tips whose work a merge, or a re-apply of one, brought in.
	var tips func(c logged) []string
	tips = func(c logged) (out []string) {
		if len(c.parents) > 1 {
			return c.parents[1:]
		}
		for _, r := range cs[index[c.sha]+1:] {
			if !slices.Contains(reverts[r.sha], c.sha) {
				continue
			}
			for _, m := range merges {
				if slices.Contains(reverts[m.sha], r.sha) {
					out = append(out, tips(m)...)
				}
			}
		}
		return out
	}
	hasAll := func(ref string, tips []string) (bool, error) {
		for _, tip := range tips {
			if ok, err := p.isAncestor(tip, ref); !ok || err != nil {
				return false, err
			}
		}
		return true, nil
	}
	// builders reports whether revert r was made on t's branch.
	builders := func(r string) (bool, error) {
		if ok, err := p.isAncestor(r, base); !ok || err != nil {
			return true, err
		}
		for _, n := range merges {
			if len(n.parents) < 2 {
				continue
			}
			theirs, err := p.isAncestor(r, n.parents[1])
			if err != nil {
				return false, err
			}
			before, err := p.isAncestor(r, n.parents[0])
			if err != nil {
				return false, err
			}
			if theirs && !before {
				return true, nil
			}
		}
		return false, nil
	}
	var out []string
next:
	for _, m := range merges {
		var rs []string
		for _, r := range reverts[m.sha] {
			if standing(r, reverts) != "" {
				continue
			}
			if own, err := builders(r); err != nil {
				return nil, err
			} else if !own {
				rs = append(rs, r)
			}
		}
		if len(rs) == 0 {
			continue
		}
		work := tips(m)
		if ok, err := hasAll(branch, work); err != nil {
			return nil, err
		} else if !ok {
			continue
		}
		for _, n := range merges {
			if index[n.sha] > index[rs[0]] || len(n.parents) < 2 {
				continue
			}
			if ok, err := hasAll(n.parents[1], work); err != nil {
				return nil, err
			} else if !ok {
				continue next
			}
		}
		out = append(out, rs[0])
		for _, r := range rs { // m is back, and with it what it had put back itself
			reverts[r] = append(reverts[r], "put back")
		}
	}
	return out, nil
}

// putBackFiles are the files that putting back what reverts took out touches, a moved one under both
// names.
func (p *project) putBackFiles(reverts []string) ([]string, error) {
	var files []string
	for _, r := range reverts {
		out, err := exec.Command("git", "-C", p.Root, "diff", "--name-only", "--no-renames", r+"^1", r, "--").Output()
		if err != nil {
			return nil, fmt.Errorf("listing what %.10s reverted: %w", r, err)
		}
		files = append(files, strings.Fields(string(out))...)
	}
	return files, nil
}

// scratch checks base out in a worktree of aw's own at dir; call remove when done with it.
func (p *project) scratch(dir, base string) (remove func(), err error) {
	remove = func() {
		exec.Command("git", "-C", p.Root, "worktree", "remove", "--force", dir).Run()
		os.RemoveAll(dir)
		exec.Command("git", "-C", p.Root, "worktree", "prune").Run()
	}
	remove() // left by an aw that was stopped
	if out, err := exec.Command("git", "-C", p.Root, "worktree", "add", "-q", "--detach", dir, base).CombinedOutput(); err != nil {
		remove()
		return nil, fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return remove, nil
}

// mergeIn merges t's branch into the commit checked out in dir, with what reverts took out put back
// first. All of it is one commit, so that one revert takes all of it out again; it says which reverts
// it undoes in git's own words. On a conflict dir is left as it is: it has to be a scratch worktree
// when there are reverts.
func mergeIn(dir string, t *task.Task, reverts []string, subject string) (conflicts []string, err error) {
	if len(reverts) == 0 {
		return workspace.Merge(dir, t.Branch, subject)
	}
	git := func(args ...string) (string, error) {
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		if err != nil {
			err = fmt.Errorf("git %s: %v: %s", args[0], err, strings.TrimSpace(string(out)))
		}
		return strings.TrimSpace(string(out)), err
	}
	base, err := workspace.Head(dir, "HEAD")
	if err != nil {
		return nil, err
	}
	tip, err := workspace.Head(dir, "refs/heads/"+t.Branch)
	if err != nil {
		return nil, err
	}
	msg := subject + "\n\nThis has the work of " + t.ID + " that was reverted before.\n"
	for _, r := range reverts {
		if _, err := git("revert", "--no-commit", r); err != nil {
			if u, e := git("diff", "--name-only", "--diff-filter=U"); e == nil && u != "" {
				return strings.Fields(u), nil
			}
			return nil, fmt.Errorf("putting back what %.10s reverted: %w", r, err)
		}
		if _, err := git("commit", "-q", "--no-verify", "--allow-empty", "-m", "Put back "+t.ID); err != nil {
			return nil, err
		}
		msg += "\nThis reverts commit " + r + "."
	}
	parents := []string{"-p", base}
	if exec.Command("git", "-C", dir, "merge-base", "--is-ancestor", tip, base).Run() != nil {
		if conflicts, err := workspace.Merge(dir, t.Branch, subject); err != nil || len(conflicts) > 0 {
			return conflicts, err
		}
		parents = append(parents, "-p", tip)
	} else if treeOf(dir, "HEAD") == treeOf(dir, base) {
		return nil, fmt.Errorf("%s's work is already there: there's nothing to merge", t.ID)
	}
	commit, err := git(append([]string{"commit-tree", "HEAD^{tree}", "-m", msg}, parents...)...)
	if err != nil {
		return nil, err
	}
	_, err = git("reset", "-q", "--hard", commit)
	return nil, err
}

// putBackAndMerge is mergeIn on the main checkout. The work is done in a scratch worktree, and the
// main checkout only moves on to a finished commit.
func (p *project) putBackAndMerge(t *task.Task, reverts []string, subject string) (conflicts []string, err error) {
	dir := filepath.Join(p.Home, "state", "merge", t.ID+".tree")
	remove, err := p.scratch(dir, "HEAD")
	if err != nil {
		return nil, fmt.Errorf("making a worktree to put %s back in: %w", t.ID, err)
	}
	defer remove()
	if conflicts, err = mergeIn(dir, t, reverts, subject); err != nil || len(conflicts) > 0 {
		return conflicts, err
	}
	head, err := workspace.Head(dir, "HEAD")
	if err != nil {
		return nil, err
	}
	if out, err := exec.Command("git", "-C", p.Root, "merge", "-q", "--ff-only", head).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("moving %s on to %.10s: %v: %s", p.Config.Settings.IntegrationBranch, head, err, strings.TrimSpace(string(out)))
	}
	return nil, nil
}
