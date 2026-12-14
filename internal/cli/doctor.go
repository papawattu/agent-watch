package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"agent-watch/internal/doctor"
)

// serverPIDer is the part of tmux.Client the doctor needs; a fake without it disables the
// orphan check, so a live server is never mistaken for an orphan (D132).
type serverPIDer interface{ ServerPID() (int, error) }

// doctorInput gathers what the doctor looks at. Without a process scan or a server pid, only
// the state file is checked.
func (p *project) doctorInput(d Deps) (doctor.Input, error) {
	in := doctor.Input{Socket: p.Socket, Root: p.Root, Home: p.Home, StateFile: p.watcherState(), Self: os.Getpid()}
	sp, ok := p.Tmux.(serverPIDer)
	if d.Procs == nil || !ok {
		return in, nil
	}
	live, err := sp.ServerPID()
	if err != nil {
		return in, fmt.Errorf("tmux server pid: %w", err)
	}
	ps, err := d.Procs()
	if err != nil {
		return in, fmt.Errorf("process list: %w", err)
	}
	in.LiveServer, in.Procs = live, ps
	return in, nil
}

// problems are the doctor's findings as lines, for aw who and the TUI.
func (p *project) problems(d Deps) []string {
	in, err := p.doctorInput(d)
	var out []string
	if err != nil {
		out = append(out, "aw doctor: "+err.Error())
	}
	for _, f := range doctor.Check(in) {
		out = append(out, f.Text)
	}
	if why := p.Config.AutoProblem(); why != "" { // D173
		out = append(out, why)
	}
	return out
}

func fixable(fs []doctor.Finding) bool {
	for _, f := range fs {
		if f.Kind == doctor.OrphanServer || f.Kind == doctor.State {
			return true
		}
	}
	return false
}

func doctorCmd(d Deps) *cobra.Command {
	var fix bool
	c := &cobra.Command{
		Use:   "doctor",
		Short: "Find orphaned tmux servers, duplicate watchers, stale aw binaries and a damaged watcher state",
		Long: "Checks for leftovers that break a team (D132): tmux servers on this project's socket name that lost\n" +
			"the socket but still run agents, more than one aw watch, aw processes running a replaced binary, and a\n" +
			"damaged state/watcher.json. Exits 1 when it finds anything. --fix stops the orphaned servers (their\n" +
			"agents and watchers go with them; the live server is never touched) and repairs the state file.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			p, err := d.load()
			if err != nil {
				return err
			}
			in, err := p.doctorInput(d)
			if err != nil {
				return err
			}
			fs := doctor.Check(in)
			if why := p.Config.AutoProblem(); why != "" { // D173
				fs = append(fs, doctor.Finding{Kind: "auto", Text: why})
			}
			out := cmd.OutOrStdout()
			if len(fs) == 0 {
				fmt.Fprintln(out, "no problems found")
				return nil
			}
			if !fix {
				printFindings(out, "problem: ", fs)
				if fixable(fs) {
					fmt.Fprintln(out, "run `aw doctor --fix` to stop the orphaned tmux servers and repair the watcher state")
				}
				return fmt.Errorf("%d problem(s) found", len(fs))
			}
			if d.Signal == nil {
				return fmt.Errorf("aw doctor --fix: can't signal processes here")
			}
			done, err := doctor.Fix(in, fs, d.Signal)
			for _, l := range done {
				fmt.Fprintln(out, l)
			}
			for _, f := range fs {
				if f.Kind == doctor.StaleBinary {
					fmt.Fprintln(out, "not fixed: "+f.Text)
				}
			}
			return err
		},
	}
	c.Flags().BoolVar(&fix, "fix", false, "stop orphaned tmux servers (SIGTERM) and repair the watcher state")
	return c
}

func printFindings(w io.Writer, prefix string, fs []doctor.Finding) {
	for _, f := range fs {
		fmt.Fprintln(w, prefix+f.Text)
	}
}

// watchLockPath is the one-watcher lock (D132).
func watchLockPath(home string) string { return filepath.Join(home, "state", "watcher.lock") }
