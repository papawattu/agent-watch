package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"agent-watch/internal/cleanup"
	"agent-watch/internal/config"
	"agent-watch/internal/decisions"
	"agent-watch/internal/mail"
	"agent-watch/internal/schedule"
)

// cleanupOn reports whether the watcher runs the cleanup job (D200): in auto mode, or with
// [schedule.cleanup]; off = true turns it off either way.
func (p *project) cleanupOn() bool {
	s := p.Config.Schedule
	return !s.CleanupOff && (p.Config.AutoOn() || s.Cleanup)
}

// scratchDir is where Claude Code keeps its scratchpads: /tmp/claude-<uid>/s, or under
// $CLAUDE_CODE_TMPDIR. aw only reports on it.
func scratchDir(d Deps) string {
	tmp := d.Getenv("CLAUDE_CODE_TMPDIR")
	if tmp == "" {
		tmp = "/tmp"
	}
	return filepath.Join(tmp, fmt.Sprintf("claude-%d", os.Getuid()), "s")
}

// cleaner is the project's cleanup (D200), with [cleanup]'s settings. Mail goes by aw mail
// purge's own rules over every mailbox (D169), with mail_keep as its --older-than.
func (p *project) cleaner(d Deps) *cleanup.Cleaner {
	k := p.Config.Cleanup
	c := &cleanup.Cleaner{Root: p.Root, Home: p.Home, Branch: p.Config.Settings.IntegrationBranch,
		Agent: func(name string) (bool, bool) {
			a, ok := p.Config.Agent(name)
			return ok, ok && a.Remote()
		},
		Tasks: p.Tasks.List, Keep: k.Keep.D, LogKeep: k.LogKeep.D, LogMax: k.LogMax.N, ScratchDir: scratchDir(d), Now: d.Now}
	c.Mail = func(dry bool) (map[string]int, error) {
		boxes, err := purgeBoxes(p, mail.Human, nil, true)
		if err != nil {
			return nil, err
		}
		rule, now, out := p.purgeRule(k.MailKeep.D, false), d.Now(), map[string]int{}
		for _, box := range boxes {
			t, err := purgeBox(io.Discard, p.Store, box, rule, now, k.MailKeep.D.String(), dry)
			if err != nil {
				return out, err
			}
			if n := t.finished + t.old; n > 0 {
				out[box] = n
			}
		}
		return out, nil
	}
	return c
}

// jobs is the scheduler with the built-in jobs that run in it: cleanup and health, when they're on.
//
// Each runs beside the watcher's pass, which changes the agents' runtimes in p.Config (D137), so it
// loads a project of its own (D263).
func (p *project) jobs(d Deps) *schedule.Runner {
	own := func(run func(*project, io.Writer) error) func(io.Writer) error {
		return func(w io.Writer) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			return run(p, w)
		}
	}
	r := p.scheduler(d.Now)
	r.Jobs, r.Builtins = slices.Clone(r.Jobs), map[string]func(io.Writer) error{}
	if p.healthOn() { // D201: its own mail is the alert, so a failed run is only recorded
		r.Jobs = append(r.Jobs, config.ScheduleJob{Name: "health", Every: config.Duration{D: p.Config.Schedule.HealthEvery()},
			Timeout: config.Duration{D: 10 * time.Minute}, OnFail: "summary"})
		r.Builtins["health"] = own(func(p *project, w io.Writer) error { return p.healthJob(d, w) })
	}
	if p.groomOn() { // D202: its findings and its mail are the run's output
		r.Jobs = append(r.Jobs, config.ScheduleJob{Name: "groom", Every: config.Duration{D: p.Config.Schedule.GroomEvery()},
			Timeout: config.Duration{D: 10 * time.Minute}, OnFail: "summary"})
		r.Builtins["groom"] = own(func(p *project, w io.Writer) error { return p.groomJob(d, w) })
	}
	if p.lessonsOn() { // D203: looks hourly; mails a digest once a period, outside quiet hours
		r.Jobs = append(r.Jobs, config.ScheduleJob{Name: "lessons", Every: config.Duration{D: p.lessonsCheck()},
			Timeout: config.Duration{D: 10 * time.Minute}, OnFail: "summary"})
		r.Builtins["lessons"] = own(func(p *project, w io.Writer) error { return p.lessonsJob(d, w, false) })
	}
	if p.reviewOn() { // D219: looks hourly; asks once a week, outside quiet hours
		r.Jobs = append(r.Jobs, config.ScheduleJob{Name: "review", Every: config.Duration{D: time.Hour},
			Timeout: config.Duration{D: 10 * time.Minute}, OnFail: "summary"})
		r.Builtins["review"] = own(func(p *project, w io.Writer) error { return p.reviewJob(d, w, false) })
	}
	if p.cleanupOn() {
		r.Jobs = append(r.Jobs, config.ScheduleJob{Name: "cleanup", At: p.Config.Schedule.CleanupTime(),
			Timeout: config.Duration{D: 30 * time.Minute}, OnFail: "mail"})
		r.Builtins["cleanup"] = own(func(p *project, w io.Writer) error {
			rep, err := p.cleaner(d).Run(filepath.Join(p.Home, "state"), false)
			if err != nil {
				return err
			}
			fmt.Fprint(w, cleanup.Format(rep))
			return nil
		})
	}
	return r
}

// cleanupDecisions is the cleanup job's decisions for aw decisions and the summary.
func (p *project) cleanupDecisions() ([]decisions.Decision, error) {
	return cleanup.Decisions(filepath.Join(p.Home, "state"))
}

func cleanupCmd(d Deps) *cobra.Command {
	var dry, approve, asJSON bool
	c := &cobra.Command{
		Use:   "cleanup [--dry-run] [--approve [kind...]]",
		Short: "Remove what aw made and no longer uses (worktrees, branches, logs, ...), each kind once you've approved its dry run (human only)",
		Long: `Remove what aw made and no longer uses, by rules that can't lose work (D200):

  worktrees  .aw/worktrees/<agent> of an agent no longer in the team, or now remote, when clean
             and with no commits outside the integration branch and the remote branches
  branches   local aw/* branches merged into the integration branch, with no task or a task
             finished more than [cleanup] keep (7d) ago; never one checked out anywhere
  prune      git's entries for aw's worktrees whose folder is gone; never anyone else's
  mail       aw mail purge's rules on every mailbox, with [cleanup] mail_keep (72h)
  logs       .aw/state/*.jsonl over log_max (10MB) rotated into .aw/state/old/ and gzipped;
             files in old/ older than log_keep (30d) removed
  runs       .aw/state/runs/*.json older than keep

What needs you instead (a worktree with changes or commits found nowhere else, an unmerged
branch of a finished task, scratchpads older than 7 days, which aw never removes) is listed
with its command, and in aw decisions and the summary.

Each kind does nothing until you arm it: a run lists what it would do (the dry run), and
--approve arms the kinds named (none: every kind in the dry run) and removes what the dry run
listed, each checked again first. After that the daily job (03:00; [schedule.cleanup]) does
them by itself and the summary shows the totals.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if d.Getenv("AW_AGENT") != "" {
				return errors.New("aw cleanup is for the human")
			}
			if len(args) > 0 && !approve {
				return errors.New("kinds go with --approve: aw cleanup --approve worktrees branches")
			}
			if dry && approve {
				return errors.New("--dry-run or --approve, not both")
			}
			p, err := d.load()
			if err != nil {
				return err
			}
			state := filepath.Join(p.Home, "state")
			var rep cleanup.Report
			if approve {
				rep, err = p.cleaner(d).Approve(state, args)
			} else {
				rep, err = p.cleaner(d).Run(state, dry)
			}
			if err != nil {
				return err
			}
			if asJSON {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(rep)
			}
			fmt.Fprint(cmd.OutOrStdout(), cleanup.Format(rep))
			return nil
		},
	}
	f := c.Flags()
	f.BoolVar(&dry, "dry-run", false, "list what cleanup would do and change nothing")
	f.BoolVar(&approve, "approve", false, "arm the kinds named (none: every kind in the last dry run) and remove what that dry run listed")
	f.BoolVar(&asJSON, "json", false, "JSON output")
	return c
}
