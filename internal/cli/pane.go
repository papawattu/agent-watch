package cli

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"agent-watch/internal/agent"
	"agent-watch/internal/tmux"
	"agent-watch/internal/usage"
	"agent-watch/internal/watch"
)

// runningSession returns the tmux session of a configured, running agent.
func runningSession(p *project, name string) (string, error) {
	if err := hasPane(p, name); err != nil {
		return "", err
	}
	sts, err := p.Manager.Status()
	if err != nil {
		return "", err
	}
	for _, s := range sts {
		if s.Agent == name && s.State == agent.Running {
			return tmux.SessionName(name), nil
		}
	}
	return "", fmt.Errorf("agent %s is not running (start it with `aw up %s`)", name, name)
}

// hasPane refuses an unknown agent, and a remote one, which has no pane (D107).
func hasPane(p *project, name string) error {
	a, ok := p.Config.Agent(name)
	if !ok {
		return fmt.Errorf("no agent %q in config", name)
	}
	if a.Remote() {
		return fmt.Errorf("%s runs on coxswain: it has no pane (its work is a Loop: aw loop list)", name)
	}
	return nil
}

// prompt types a line that a person sends into an agent's session, and fails if it stays unsent in the
// input (D256).
func (p *project) prompt(d Deps, name, text string) error {
	if _, err := runningSession(p, name); err != nil {
		return err
	}
	l, err := watch.TypeLine(p.Manager, p.Tmux, name, text)
	if err != nil {
		return err
	}
	at := d.Now()
	p.logPrompt(d, at, name, "prompt", text) // now, not after the wait: the turn it brings comes after it
	sleep := d.Sleep
	if sleep == nil {
		sleep = time.Sleep
	}
	err = l.Confirm(sleep)
	if errors.Is(err, watch.ErrUnsent) {
		p.logPrompt(d, at, name, usage.Unsent, "") // it woke nobody (D259)
	}
	return err
}

func promptCmd(d Deps) *cobra.Command {
	c := &cobra.Command{
		Use:   "prompt <agent> <text...>",
		Short: "Type a line into an agent's session and press Enter",
		Args:  cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			return p.prompt(d, args[0], strings.Join(args[1:], " "))
		},
	}
	c.Flags().SetInterspersed(false) // everything after <agent> is text, even "-la" or "--help"
	return c
}

func peekCmd(d Deps) *cobra.Command {
	var lines int
	c := &cobra.Command{
		Use:   "peek <agent>",
		Short: "Print the last lines of an agent's session",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			session, err := runningSession(p, args[0])
			if err != nil {
				return err
			}
			out, err := p.Tmux.Capture(session, lines, false)
			if err != nil {
				return err
			}
			fmt.Fprint(cmd.OutOrStdout(), out)
			return nil
		},
	}
	c.Flags().IntVarP(&lines, "lines", "n", 50, "number of lines")
	return c
}
