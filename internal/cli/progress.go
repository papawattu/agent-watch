package cli

import (
	"cmp"
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"agent-watch/internal/coxswain"
	"agent-watch/internal/progress"
	"agent-watch/internal/task"
)

// progressCmd is aw progress (D268): the tasks under way with the stage each is in, and how many of the
// project's tasks are merged.
func progressCmd(d Deps) *cobra.Command {
	return &cobra.Command{
		Use: "progress", Short: "Show how far the tasks under way are, and how many are merged", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			tasks, err := p.Tasks.List()
			if err != nil {
				return err
			}
			var loops []coxswain.Loop
			var down error
			if p.Config.Coxswain != nil {
				cx, err := d.cox(p)
				if err != nil {
					return err
				}
				loops, down = cx.List()
			}
			w := cmd.OutOrStdout()
			if err := writeProgress(w, tasks, loops, p.Config.Settings.Project, d.Now()); err != nil {
				return err
			}
			if down != nil {
				fmt.Fprintf(w, "\ncoxswain unreachable, so no stages: %v\n", down)
			}
			return nil
		},
	}
}

func writeProgress(w io.Writer, tasks []*task.Task, loops []coxswain.Loop, project string, now time.Time) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	waiting, shown := 0, 0
	for _, t := range tasks {
		switch t.State {
		case task.New, task.InQA, task.QAPassed:
			if t.State == task.New {
				waiting++
			}
			continue
		}
		if !t.Open() {
			continue
		}
		shown++
		stage, detail, since := t.StateWord(), "", stateSince(t)
		if pr, ok := progress.Of(t, loops, project); ok {
			stage, detail = pr.Long(), pr.Detail()
			if pr.Note != "" {
				stage += "  (" + pr.Note + ")"
			}
			if !pr.Since.IsZero() {
				since = pr.Since
			}
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", t.ID, stage, cmp.Or(detail, "-"), ago(now, since))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	bar := progress.Bar(countWidth(tasks))
	if bar == "" {
		_, err := fmt.Fprintln(w, "no tasks")
		return err
	}
	if shown > 0 {
		fmt.Fprintln(w)
	}
	_, err := fmt.Fprintf(w, "%s   %d under way   %d not started\n", bar, shown, waiting)
	return err
}

func countWidth(tasks []*task.Task) (merged, total, width int) {
	merged, total = progress.Count(tasks)
	return merged, total, 24
}

// stateSince is when t came into its state.
func stateSince(t *task.Task) time.Time {
	for i := len(t.History) - 1; i >= 0; i-- {
		if e := t.History[i]; e.From != e.To {
			return e.At
		}
	}
	return t.Created
}
