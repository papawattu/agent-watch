package cli

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"agent-watch/internal/decisions"
	"agent-watch/internal/task"
)

// decide is where the human's decisions come from (D198): git in the project root, gh for a
// GitHub origin only, the task board, and the project's Loops when coxswain is configured.
func (p *project) decide(d Deps) *decisions.Sources {
	git := func(args ...string) (string, error) {
		out, err := exec.Command("git", append([]string{"-C", p.Root}, args...)...).CombinedOutput()
		if err != nil {
			return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
		return string(out), nil
	}
	s := &decisions.Sources{StateDir: filepath.Join(p.Home, "state"), Branch: p.Config.Settings.IntegrationBranch, Git: git, Tasks: p.Tasks.List,
		Cleanup: p.cleanupDecisions} // D200
	if p.groomOn() { // D202
		s.Groom = p.groomDecisions(d)
	}
	s.Lessons = p.lessonDecisions(d) // D203
	s.Reviews = p.reviewDecisions    // D219
	if url, err := git("remote", "get-url", "origin"); err == nil && strings.Contains(url, "github.com") {
		s.GH = func(args ...string) (string, error) { return d.gh(p.Root, args) }
	}
	if cx, err := d.cox(p); err == nil {
		s.Loops = cx.List
	}
	return s
}

// gh runs the GitHub CLI in dir (through Deps.Run in tests). aw only reads with it.
func (d Deps) gh(dir string, args []string) (string, error) {
	argv := append([]string{"gh"}, args...)
	if d.Run != nil {
		out, err := d.Run(argv)
		return string(out), err
	}
	c := exec.Command("gh", args...)
	c.Dir = dir
	out, err := c.Output()
	if ee, ok := err.(*exec.ExitError); ok && len(ee.Stderr) > 0 {
		err = fmt.Errorf("%v: %s", err, strings.TrimSpace(string(ee.Stderr)))
	}
	return string(out), err
}

// noteRefusal records a merge aw refused by its rules (D174) as a decision for the human (D198).
// A failure to record doesn't change the refusal, which is mailed anyway.
func (p *project) noteRefusal(t *task.Task, file, glob string) {
	now := time.Now
	if p.Store.Now != nil {
		now = p.Store.Now
	}
	decisions.Note(filepath.Join(p.Home, "state"), "merge:"+t.ID, decisions.Pending{Kind: decisions.Merge, At: now(),
		Text:    fmt.Sprintf("%s not merged by rules: touches %s (protected: %s)", t.ID, file, glob),
		Command: "aw merge " + t.ID})
}

func decisionsCmd(d Deps) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:   "decisions",
		Short: "What only you can decide, each with its command: pushes waiting, merges aw refused, plans a rule stopped, PRs to close",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			now := d.Now()
			l, err := p.decide(d).Current(now)
			if err != nil {
				return err
			}
			if asJSON {
				if l.Decisions == nil {
					l.Decisions = []decisions.Decision{}
				}
				return json.NewEncoder(cmd.OutOrStdout()).Encode(l)
			}
			fmt.Fprint(cmd.OutOrStdout(), decisions.Format(l, now))
			return nil
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "JSON output")
	return c
}
