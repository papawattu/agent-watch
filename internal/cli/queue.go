package cli

import (
	"encoding/json"
	"fmt"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"agent-watch/internal/remote"
	"agent-watch/internal/task"
	"agent-watch/internal/ui"
	"agent-watch/internal/watch"
)

// queueRows are the tasks queued for remote agents (D167): a remote agent's assigned and
// changes-requested tasks, in the dispatcher's order (D165), each with the watcher's last wait
// reason. With none recorded the first is next and the rest are queued.
func queueRows(p *project, tasks []*task.Task) ([]ui.QueueRow, error) {
	waiting, err := watch.Waiting(p.watcherState())
	if err != nil {
		return nil, err
	}
	var queued []*task.Task
	for _, t := range tasks {
		a, ok := p.Config.Agent(t.Owner)
		if ok && a.Remote() && (t.State == task.Assigned || t.State == task.ChangesRequested) {
			queued = append(queued, t)
		}
	}
	remote.Queue(queued)
	rows := []ui.QueueRow{}
	for i, t := range queued {
		why := waiting[t.ID]
		switch {
		case why != "":
		case i == 0:
			why = "next"
		default:
			why = "queued"
		}
		rows = append(rows, ui.QueueRow{Position: i + 1, ID: t.ID, Mark: priorityMark[t.Priority], Priority: t.Priority,
			Title: t.Title, Owner: t.Owner, State: t.State, Why: why})
	}
	// D187: then the tasks waiting for a review Loop or to merge (or on the check after merging),
	// unnumbered: they aren't in the queue, but they wait for the same things.
	for _, t := range tasks {
		if why := waiting[t.ID]; why != "" && (t.State == task.InReview || t.State == task.Approved) {
			rows = append(rows, ui.QueueRow{ID: t.ID, Mark: priorityMark[t.Priority], Priority: t.Priority,
				Title: t.Title, Owner: t.Owner, State: t.State, Why: why})
		}
	}
	return rows, nil
}

func queueCmd(d Deps) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use: "queue", Short: "List the tasks queued for remote agents, in order, with why each waits", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			tasks, err := p.Tasks.List()
			if err != nil {
				return err
			}
			rows, err := queueRows(p, tasks)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			if asJSON {
				return json.NewEncoder(w).Encode(rows)
			}
			if len(rows) == 0 {
				fmt.Fprintln(w, "nothing queued for remote agents")
				return nil
			}
			tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "#\tID\tTITLE\tOWNER\tSTATE\tWHY")
			for _, r := range rows {
				fmt.Fprintf(tw, "%s\t%s%s\t%s\t%s\t%s\t%s\n", r.Pos(), r.ID, r.Mark, r.Title, r.Owner, r.State, r.Why)
			}
			return tw.Flush()
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "JSON output")
	return c
}
