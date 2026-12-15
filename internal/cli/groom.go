package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"agent-watch/internal/decisions"
	"agent-watch/internal/groom"
	"agent-watch/internal/mail"
)

// groomOn reports whether the watcher runs the groom job (D202): in auto mode, or with
// [schedule.groom]; off = true turns it off either way.
func (p *project) groomOn() bool {
	s := p.Config.Schedule
	return !s.GroomOff && (p.Config.AutoOn() || s.Groom)
}

func (p *project) groomSettings() groom.Settings {
	g := p.Config.Groom
	return groom.Settings{Unassigned: g.Unassigned.D, Blocked: g.Blocked.D, Stale: g.Stale.D, Escalate: g.Escalate.D}
}

// groomFind is groom's findings on the board now.
func (p *project) groomFind(now time.Time) ([]groom.Finding, error) {
	ts, err := p.Tasks.List()
	if err != nil {
		return nil, err
	}
	return groom.Find(ts, p.groomSettings(), now), nil
}

// groomJob is the built-in job: the findings, kept in groom.json, and one mail at Normal priority
// to the task.manage holders with those not mailed before, outside [schedule] quiet only. With
// no task.manage holder they go to the human's decisions instead.
func (p *project) groomJob(d Deps, w io.Writer) error {
	now := d.Now()
	fs, err := p.groomFind(now)
	if err != nil {
		return err
	}
	to := p.holders("task.manage")
	var send func(subject, body string) error
	if len(to) > 0 {
		send = func(subject, body string) error {
			_, err := p.Store.Send(&mail.Message{From: mail.Watcher, To: to, Kind: "groom", Priority: "normal", Subject: subject, Body: body})
			return err
		}
	}
	quiet := p.Config.Schedule.InQuiet(now)
	r, err := groom.Run(filepath.Join(p.Home, "state"), fs, now, p.Config.Groom.Escalate.D, quiet, send)
	fmt.Fprint(w, groom.Format(fs))
	switch {
	case len(fs) == 0:
	case send == nil:
		fmt.Fprintln(w, "no agent holds task.manage: the findings go to the human's decisions")
	case len(r.Mailed) > 0:
		n := fmt.Sprintf("%d new finding", len(r.Mailed))
		if len(r.Mailed) != 1 {
			n += "s"
		}
		fmt.Fprintf(w, "mailed %s %s\n", strings.Join(to, ", "), n)
	case quiet && len(r.Mailed) == 0 && err == nil:
		fmt.Fprintf(w, "quiet hours (%s): the mail waits for the next run\n", p.Config.Schedule.Quiet)
	default:
		fmt.Fprintln(w, "nothing new to mail")
	}
	return err
}

// groomDecisions is groom's part of aw decisions and the summary: findings the orchestrator
// didn't settle within [groom] escalate of their mail, or every finding with no orchestrator.
func (p *project) groomDecisions(d Deps) func() ([]decisions.Decision, error) {
	return func() ([]decisions.Decision, error) {
		now := d.Now()
		fs, err := p.groomFind(now)
		if err != nil {
			return nil, err
		}
		return groom.Decisions(filepath.Join(p.Home, "state"), fs, now, p.Config.Groom.Escalate.D, len(p.holders("task.manage")) == 0)
	}
}

func groomCmd(d Deps) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:   "groom",
		Short: "What on the task board needs deciding, found now: unassigned, blocked, stale, duplicates, ...",
		Long: `Prints what the groom job finds on the task board now, each with the command that might
settle it (D202). Nothing is changed and nobody is mailed.

  unassigned  a new task with no owner older than [groom] unassigned (2h)
  blocked     blocked longer than [groom] blocked (24h), with the block note
  qa-failed   failed QA with no open bug
  bug         an open bug whose task is closed, accepted or rejected
  stale       an open task with no history entry for [groom] stale (7d)
  duplicate   an open task whose title has the same words as another's, ignoring order,
              case, punctuation and a leading "P1:" to "P4:" or "T12 follow-up:"; the one kept is
              the oldest the human created, else the oldest

A task waiting for something outside the team (aw task wait) isn't unassigned or blocked here.
The job (every 6h in auto mode, or with [schedule.groom]) mails the orchestrator (whoever holds
task.manage) once with the findings it hasn't been sent, outside [schedule] quiet hours, and
keeps them in .aw/state/groom.json. One still open [groom] escalate (24h) after its mail goes to
the human's decisions; with no task.manage holder, every finding does.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			fs, err := p.groomFind(d.Now())
			if err != nil {
				return err
			}
			if asJSON {
				if fs == nil {
					fs = []groom.Finding{}
				}
				return json.NewEncoder(cmd.OutOrStdout()).Encode(fs)
			}
			fmt.Fprint(cmd.OutOrStdout(), groom.Format(fs))
			return nil
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "JSON output")
	return c
}
