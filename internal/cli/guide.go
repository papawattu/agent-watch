package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"agent-watch/internal/mail"
	"agent-watch/internal/persona"
	"agent-watch/internal/skill"
)

// guideCmd prints one of the agent-watch skill's references on demand (D191), so a persona can
// point to the details without carrying them in every session's context. An agent sees the
// references its capabilities allow; the human sees them all.
func guideCmd(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "guide [topic]",
		Short: "Print a how-to on demand (with no topic, list the ones you can read)",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			me, err := d.me(p)
			if err != nil {
				return err
			}
			vars := persona.Vars{Agent: me, Project: p.Config.Settings.Project}
			can := func(string) bool { return true }
			if me != mail.Human {
				a, _ := p.Config.Agent(me)
				if a.Persona == nil {
					return fmt.Errorf("%s has no persona", me)
				}
				vars.Persona = a.Persona.Name
				can = a.Persona.Has
			}
			w := cmd.OutOrStdout()
			if len(args) == 0 {
				fs, err := skill.Render(vars, can)
				if err != nil {
					return err
				}
				fmt.Fprintln(w, strings.Join(skill.Topics(fs), "\n"))
				return nil
			}
			text, err := skill.Guide(vars, can, args[0])
			if err != nil {
				return err
			}
			fmt.Fprint(w, text)
			return nil
		},
	}
}
