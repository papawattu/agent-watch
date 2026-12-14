package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"agent-watch/internal/mail"
	"agent-watch/internal/schedule"
	"agent-watch/internal/task"
)

// scheduler runs [schedule]'s command jobs (D192). A failed run of an on_fail = "mail" job mails
// the human; on_fail = "task" files a task with the output and tells the task managers.
func (p *project) scheduler(now func() time.Time) *schedule.Runner {
	return &schedule.Runner{Root: p.Root, StateDir: filepath.Join(p.Home, "state"), Jobs: p.Config.Schedule.Jobs, Now: now,
		Mail: func(subject, body string) error {
			_, err := p.Store.Send(&mail.Message{From: mail.Watcher, To: []string{mail.Human}, Kind: "status", Subject: subject, Body: body})
			return err
		},
		File: func(title, body string) (string, error) {
			t, err := p.Tasks.New(mail.Watcher, task.Task{Title: title, Body: body})
			if err != nil {
				return "", err
			}
			_, err = p.Store.Send(&mail.Message{From: mail.Watcher, To: p.managersOrHuman(), Kind: "status", Task: t.ID,
				Subject: fmt.Sprintf("%s filed: %s", t.ID, title), Body: body})
			return t.ID, err
		}}
}

// digestOn reports whether the watcher sends the daily digest (D177): in auto mode, or with an
// empty [schedule.digest] (D192).
func (p *project) digestOn() bool { return p.Config.AutoOn() || p.Config.Schedule.Digest }

// ScheduleRow is one job in aw schedule.
type ScheduleRow struct {
	Job    string    `json:"job"`
	Kind   string    `json:"kind"` // command | built-in
	When   string    `json:"when"`
	Last   time.Time `json:"last,omitzero"`
	Result string    `json:"result,omitempty"`
	Next   time.Time `json:"next,omitzero"`
}

func scheduleRows(p *project, now time.Time) ([]ScheduleRow, error) {
	st, err := schedule.Load(filepath.Join(p.Home, "state"))
	if err != nil {
		return nil, err
	}
	rows := []ScheduleRow{}
	if p.digestOn() {
		row := ScheduleRow{Job: "digest", Kind: "built-in", When: "daily, when the day turns"}
		if rec := st.Jobs["digest"]; rec != nil {
			row.Last, row.Result = rec.Start, rec.Result
		}
		n := now.Local()
		row.Next = time.Date(n.Year(), n.Month(), n.Day()+1, 0, 0, 0, 0, time.Local)
		rows = append(rows, row)
	}
	for _, j := range p.Config.Schedule.Jobs {
		row := ScheduleRow{Job: j.Name, Kind: "command", When: "at " + j.At}
		if j.Every.D > 0 {
			row.When = "every " + j.Every.D.String()
		}
		rec := st.Jobs[j.Name]
		if rec != nil {
			row.Last, row.Result = rec.Start, rec.Result
		}
		if rec == nil || rec.Result != schedule.Running {
			row.Next = schedule.Next(j, rec, now)
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func scheduleCmd(d Deps) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:   "schedule",
		Short: "List the scheduled jobs ([schedule] in aw.toml): when they run, the last run and its result, the next",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			now := d.Now()
			rows, err := scheduleRows(p, now)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			if asJSON {
				return json.NewEncoder(w).Encode(rows)
			}
			if len(rows) == 0 {
				fmt.Fprintln(w, "no scheduled jobs (add [schedule.<name>] with every or at, and run, to .aw/aw.toml)")
				return nil
			}
			stamp := func(t time.Time) string {
				if t.IsZero() {
					return "-"
				}
				return t.Local().Format("2006-01-02 15:04")
			}
			tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "JOB\tKIND\tWHEN\tLAST\tRESULT\tNEXT")
			for _, r := range rows {
				res, next := r.Result, stamp(r.Next)
				if res == "" {
					res = "never ran"
				}
				if !r.Next.IsZero() && !r.Next.After(now) {
					next = "now"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", r.Job, r.Kind, r.When, stamp(r.Last), res, next)
			}
			return tw.Flush()
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "JSON output")
	c.AddCommand(&cobra.Command{
		Use:   "run <job>",
		Short: "Run a scheduled job now, in the foreground, recorded like the watcher's runs (human only)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if d.Getenv("AW_AGENT") != "" {
				return errors.New("aw schedule run is for the human")
			}
			p, err := d.load()
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			r := p.scheduler(d.Now)
			if args[0] == "digest" {
				if !p.digestOn() {
					return errors.New("the digest is off: it's sent in auto mode, or with an empty [schedule.digest] in aw.toml")
				}
				start := d.Now()
				err := p.watcher(d).DigestNow()
				if rerr := r.Record("digest", start, d.Now(), err); rerr != nil && err == nil {
					err = rerr
				}
				if err != nil {
					return err
				}
				fmt.Fprintln(out, "digest: mailed the human today's digest so far")
				return nil
			}
			if _, ok := r.Job(args[0]); !ok {
				names := []string{}
				if p.digestOn() {
					names = append(names, "digest")
				}
				for _, j := range p.Config.Schedule.Jobs {
					names = append(names, j.Name)
				}
				return fmt.Errorf("no scheduled job %q (jobs: %s)", args[0], strings.Join(names, ", "))
			}
			rec, err := r.RunNow(args[0], out)
			if err != nil {
				return err
			}
			took := rec.End.Sub(rec.Start).Round(time.Millisecond)
			if rec.Result != schedule.OK {
				return fmt.Errorf("%s: %s (exit %d) after %s", args[0], rec.Result, rec.Exit, took)
			}
			fmt.Fprintf(out, "%s: ok after %s\n", args[0], took)
			return nil
		},
	})
	return c
}
