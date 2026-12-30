package cli

import (
	"errors"
	"fmt"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"agent-watch/internal/assign"
	"agent-watch/internal/mail"
	"agent-watch/internal/task"
)

// builders are the team's builders and how many tasks each may have under way: one for a local
// builder, [coxswain] max_loops for a remote one (D205, D261).
func (p *project) builders() []assign.Builder {
	var out []assign.Builder
	for _, a := range p.Config.Agents {
		if a.Persona == nil || a.Persona.Name != "builder" {
			continue
		}
		room := 1
		if x := p.Config.Coxswain; a.Remote() && x != nil {
			room = max(x.MaxLoops, 1)
		}
		out = append(out, assign.Builder{Name: a.Name, Room: room})
	}
	return out
}

// next is what aw would assign now, and why it holds the rest (D261).
func (p *project) next(tasks []*task.Task) ([]assign.Row, error) {
	ps, err := plans(p)
	if err != nil {
		return nil, err
	}
	return assign.Next(tasks, ps, p.builders(), p.Config.Auto.MaxBlocked), nil
}

// assignReady gives the ready tasks to builders with room, as the watcher (D261), and returns "T-n
// agent" for each. A task that somebody took meanwhile is left to them.
func (p *project) assignReady(tasks []*task.Task) ([]string, error) {
	rows, err := p.next(tasks)
	if err != nil {
		return nil, err
	}
	var done []string
	var errs []error
	for _, r := range rows {
		if r.Owner == "" {
			continue
		}
		reviewer := ""
		if r.Task.Reviewer == "" {
			reviewer, _ = p.Config.Reviewer()
		}
		taken := false
		board := p.Tasks.If(func(t *task.Task) error {
			if t.State != task.New || t.Owner != "" || t.Waiting() != "" {
				taken = true
				return errors.New("it changed meanwhile")
			}
			return nil
		})
		if _, err := assignOn(p, board, mail.Watcher, r.Task.ID, r.Owner, reviewer); err != nil {
			if !taken {
				errs = append(errs, fmt.Errorf("%s: %w", r.Task.ID, err))
			}
			continue
		}
		done = append(done, r.Task.ID+" "+r.Owner)
	}
	return done, errors.Join(errs...)
}

func taskNextCmd(d Deps) *cobra.Command {
	return &cobra.Command{
		Use: "next", Short: "Show which new tasks are ready, who would get each, and why the others are held", Args: cobra.NoArgs,
		Long: `Lists the new tasks that nobody owns, in the order aw takes them: by priority, then the oldest first.
A task is ready when everything it comes after is merged: the tasks set with --after (aw task new,
aw task amend), and the slices its plan says it needs (Needs **S1** in the slice's heading).

It only shows them. With [auto] assign = "rules" in aw.toml, the watcher assigns the ready ones to
builders with room.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			all, err := p.Tasks.List()
			if err != nil {
				return err
			}
			rows, err := p.next(all)
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			if len(rows) == 0 {
				fmt.Fprintln(w, "no new tasks without an owner")
				return nil
			}
			tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tTITLE\tGOES TO\tHELD")
			for _, r := range rows {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", r.Task.ID, short(r.Task.Title, 60), dash(r.Owner), dash(r.Why))
			}
			if err := tw.Flush(); err != nil {
				return err
			}
			if p.Config.Auto.Assign != "rules" {
				fmt.Fprintln(w, "\nNothing is assigned by itself: set [auto] assign = \"rules\" in aw.toml for that.")
			}
			return nil
		},
	}
}
