package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"agent-watch/internal/agent"
	"agent-watch/internal/coxswain"
	"agent-watch/internal/mail"
	"agent-watch/internal/task"
	"agent-watch/internal/tmux"
	"agent-watch/internal/watch"
)

func upCmd(d Deps) *cobra.Command {
	var noWatch bool
	c := &cobra.Command{
		Use:   "up [agent...]",
		Short: "Start the team (or the named agents) and the watcher",
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			if why := p.Config.AutoProblem(); why != "" { // D173
				return fmt.Errorf("aw up: %s", why)
			}
			d.remember(p.Home) // D134: the TUI's :projects offers it
			out := cmd.OutOrStdout()
			if err := startAgents(out, p, args); err != nil {
				return err
			}
			if noWatch {
				return nil
			}
			started, err := p.Manager.EnsureWatcher(watcherCommand(d))
			if started {
				fmt.Fprintln(out, "watcher started (aw-watcher)")
			}
			return err
		},
	}
	c.Flags().BoolVar(&noWatch, "no-watch", false, "don't start the watcher")
	return c
}

func startAgents(out io.Writer, p *project, names []string) error {
	if len(names) == 0 {
		started, err := p.Manager.Up()
		if len(started) > 0 {
			fmt.Fprintf(out, "started: %s\n", strings.Join(started, ", "))
		} else if err == nil {
			fmt.Fprintln(out, "all agents already running")
		}
		return err
	}
	for _, a := range names {
		switch err := p.Manager.Spawn(a); {
		case errors.Is(err, agent.ErrRunning):
			fmt.Fprintf(out, "%s already running\n", a)
		case err != nil:
			return err
		default:
			fmt.Fprintf(out, "started: %s\n", a)
		}
	}
	return nil
}

func downCmd(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "down",
		Short: "Stop every agent session and the watcher, and close the terminal of aw tui if nothing runs in it",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			if stoppedWatcher, err := p.Manager.StopWatcher(); err != nil {
				return err
			} else if stoppedWatcher {
				fmt.Fprintln(cmd.OutOrStdout(), "watcher stopped")
			}
			stopped, err := p.Manager.Down()
			if len(stopped) > 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "stopped: %s\n", strings.Join(stopped, ", "))
			}
			if err != nil {
				return err
			}
			said, err := closeTerminal(d, p) // D247
			if said != "" {
				fmt.Fprintln(cmd.OutOrStdout(), said)
			}
			return err
		},
	}
}

func restartCmd(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "restart [agent...]",
		Short: "Stop and start the team (or the named agents), leaving the watcher running",
		Long: "Stop and start the team (or the named agents). Stopped agents are started. The watcher\n" +
			"and its session (where aw tui may be running) are left alone. Only the human can restart.",
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			if me, err := d.me(p); err != nil {
				return err
			} else if me != mail.Human {
				return fmt.Errorf("only the human can restart agents (you are %s)", me)
			}
			names := args
			if len(names) == 0 {
				for _, a := range p.Config.Agents {
					if !a.Remote() { // D106: a remote agent has nothing to restart
						names = append(names, a.Name)
					}
				}
			}
			for _, n := range names { // check every name before touching anything
				if _, ok := p.Config.Agent(n); !ok {
					return fmt.Errorf("no agent %q in config", n)
				}
			}
			// D34: one agent that can't start doesn't stop the others.
			var done []string
			var errs []error
			for _, n := range names {
				if err := p.Manager.Restart(n); err != nil {
					errs = append(errs, fmt.Errorf("%s: %w", n, err))
				} else {
					done = append(done, n)
				}
			}
			if len(done) > 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "restarted: %s\n", strings.Join(done, ", "))
			}
			return errors.Join(errs...)
		},
	}
}

type whoRow struct {
	Name       string       `json:"name"`
	Persona    string       `json:"persona"`
	State      string       `json:"state"`
	Status     string       `json:"status"`
	ExitStatus int          `json:"exit_status"`
	Unread     int          `json:"unread"`
	Runtime    string       `json:"runtime"`
	Model      string       `json:"model"`
	Pool       string       `json:"pool,omitempty"` // the pool Model was picked from (D151)
	Fallback   bool         `json:"fallback"`
	Switched   bool         `json:"switched,omitempty"` // the human switched its harness (D135)
	Skipped    []agent.Skip `json:"skipped,omitempty"`
	MCP        *[]string    `json:"mcp"` // null = the harness default
	Tools      whoTools     `json:"tools"`
	Alert      *watch.Alert `json:"alert,omitempty"` // the watcher's alert for a stuck agent (D53)
}

type whoTools struct {
	Allow []string `json:"allow"`
	Deny  []string `json:"deny"`
}

// runtimeText, mcpText and toolsText are how aw who and the TUI show an effective harness (AC 13).
func runtimeText(e agent.Effective) string {
	if e.Override {
		return e.Runtime + " (switched)" // D135
	}
	if e.Fallback {
		return e.Runtime + " (fallback)"
	}
	return e.Runtime
}

func mcpText(e agent.Effective) string {
	switch {
	case e.MCP == nil:
		return "default"
	case len(*e.MCP) == 0:
		return "none"
	}
	return strings.Join(*e.MCP, ",")
}

func toolsText(e agent.Effective) string {
	var parts []string
	if len(e.Allow) > 0 {
		parts = append(parts, "allow "+strings.Join(e.Allow, ","))
	}
	if len(e.Deny) > 0 {
		parts = append(parts, "deny "+strings.Join(e.Deny, ","))
	}
	if len(parts) == 0 {
		return "default"
	}
	return strings.Join(parts, "; ")
}

func whoCmd(d Deps) *cobra.Command {
	var asJSON bool
	c := &cobra.Command{
		Use:   "who",
		Short: "List agents with persona, session state, hook status and unread mail",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			sts, err := p.Manager.Status()
			if err != nil {
				return err
			}
			alerts, alertErr := watch.Alerts(p.watcherState()) // D132: a damaged state costs the alerts, not the list
			now := d.Now()
			remote := remoteStatuses(d, p)
			defer func() {
				warn := cmd.ErrOrStderr()
				if alertErr != nil {
					fmt.Fprintf(warn, "warning: no alerts shown: %v\n", alertErr)
				}
				ps := p.problems(d)
				for _, l := range ps {
					fmt.Fprintf(warn, "warning: %s\n", l)
				}
				if len(ps) > 0 {
					fmt.Fprintln(warn, "warning: run `aw doctor` for details and `aw doctor --fix` to clean up")
				}
			}()
			rows := []whoRow{}
			for _, s := range sts {
				unread, _ := p.Store.List(s.Agent, true)
				r := whoRow{Name: s.Agent, Persona: s.Persona, State: string(s.State),
					Status: dash(p.Manager.HookStatus(s.Agent)), ExitStatus: s.ExitStatus, Unread: len(unread)}
				if s.State == agent.Remote { // D108
					r.Status, r.Runtime = remote(s.Agent), "coxswain"
					if o, _ := p.Manager.HarnessOverride(s.Agent); o != nil { // D137
						r.Switched = true // runtimeText adds "(switched)"
					}
					rows = append(rows, r)
					continue
				}
				if s.State != agent.Orphan {
					// A stopped agent with no usable harness shows "none"; aw up gives the reasons.
					r.Runtime = "none"
					if e, err := p.Manager.Effective(s.Agent); err == nil {
						r.Runtime, r.Model, r.Fallback, r.Switched, r.Skipped, r.MCP = e.Runtime, e.Model, e.Fallback, e.Override, e.Skipped, e.MCP
						r.Pool = e.Pool
						r.Tools = whoTools{Allow: e.Allow, Deny: e.Deny}
					}
				}
				if a, ok := alerts[s.Agent]; ok {
					r.Alert = &a
				}
				rows = append(rows, r)
			}
			out := cmd.OutOrStdout()
			if asJSON {
				return json.NewEncoder(out).Encode(rows)
			}
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tPERSONA\tSTATE\tSTATUS\tRUNTIME\tMODEL\tMCP\tTOOLS\tUNREAD")
			for _, r := range rows {
				state := r.State
				if r.State == string(agent.Exited) {
					state = fmt.Sprintf("exited(%d)", r.ExitStatus)
				}
				e := agent.Effective{Runtime: r.Runtime, Fallback: r.Fallback, Override: r.Switched, MCP: r.MCP, Allow: r.Tools.Allow, Deny: r.Tools.Deny}
				status := r.Status
				if a := p.alertText(alerts, r.Name, now); a != "" {
					status += " (" + a + ")"
				}
				model := dash(r.Model)
				if r.Pool != "" {
					model += " (pool " + r.Pool + ")"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%d\n", r.Name, r.Persona, state, status,
					dash(runtimeText(e)), model, mcpText(e), toolsText(e), r.Unread)
			}
			if err := tw.Flush(); err != nil {
				return err
			}
			if cx, err := d.cox(p); err == nil { // D97
				fmt.Fprintln(out, loopSummary(cx))
			}
			return nil
		},
	}
	c.Flags().BoolVar(&asJSON, "json", false, "JSON output")
	return c
}

// waitingNotifications are the Claude Code notification types that wait on the human (D142).
// Others, such as idle_prompt (sent after ~60s idle) and auth_success, don't.
var waitingNotifications = map[string]bool{"permission_prompt": true, "elicitation_dialog": true}

func statusCmd(d Deps) *cobra.Command {
	var notification bool
	c := &cobra.Command{
		Use:   "status <" + strings.Join(append(append([]string{}, agent.HookStates...), agent.CompactFailed), "|") + ">",
		Short: "Report this agent's status (called by runtime hooks)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if d.Getenv("AW_AGENT") == "" {
				return errors.New("AW_AGENT is not set: aw status is run from inside an agent session")
			}
			if notification && d.Stdin != nil { // D142: the hook's JSON input names the notification
				var in struct {
					Type string `json:"notification_type"`
				}
				b, _ := io.ReadAll(io.LimitReader(d.Stdin, 1<<16))
				if json.Unmarshal(b, &in) == nil && in.Type != "" && !waitingNotifications[in.Type] {
					return nil // not waiting on the human: leave the status as it is
				}
			}
			p, err := d.load()
			if err != nil {
				return err
			}
			me, err := d.me(p)
			if err != nil {
				return err
			}
			if args[0] == agent.CompactFailed { // D206: recorded beside the status, not as it
				return p.Manager.NoteCompactFailed(me)
			}
			return p.Manager.SetHookStatus(me, args[0])
		},
	}
	c.Flags().BoolVar(&notification, "notification", false,
		"read a Claude Code Notification hook's input from stdin, and report only one that waits on the human")
	return c
}

func attachCmd(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "attach <agent>",
		Short: "Attach your terminal to an agent's tmux session (C-q to come back)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			argv, err := attachArgv(d, p, args[0])
			if err != nil {
				return err
			}
			return d.Exec(argv)
		},
	}
}

// attachArgv is the command that attaches a terminal to an agent's session. aw attach and the
// TUI's s key share it (D22).
func attachArgv(d Deps, p *project, name string) ([]string, error) {
	if err := hasPane(p, name); err != nil {
		return nil, err
	}
	return nested(d, tmux.AttachArgs(p.Socket, name)), nil
}

// nested is the tmux command with args, in a form that also attaches from inside a tmux.
func nested(d Deps, args []string) []string {
	argv := append([]string{"tmux"}, args...)
	if d.Getenv("TMUX") != "" {
		argv = append([]string{"env", "-u", "TMUX"}, argv...) // nested attach to our private server
	}
	return argv
}

// remoteStatuses lists Loops once and gives each remote agent's status from them (D108):
// "?" when the cluster can't be reached.
func remoteStatuses(d Deps, p *project) func(agent string) string {
	var loops []coxswain.Loop
	var err error = errors.New("off")
	listed := false
	return func(name string) string {
		if !listed {
			listed = true
			if cx, cerr := d.cox(p); cerr == nil {
				loops, err = cx.List()
			}
		}
		if err != nil {
			return "?"
		}
		var ow func(string) bool
		if ts, terr := p.Tasks.List(); terr == nil {
			ow = owns(ts, name)
		}
		return coxswain.AgentStatus(loops, name, ow)
	}
}

// owns reports whether a task is still the agent's to do: it owns it and it's open (D143).
func owns(ts []*task.Task, agent string) func(string) bool {
	return func(id string) bool {
		for _, t := range ts {
			if t.ID == id {
				return t.Owner == agent && t.Open()
			}
		}
		return false
	}
}
