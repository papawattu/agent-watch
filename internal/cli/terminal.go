package cli

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"agent-watch/internal/agent"
	"agent-watch/internal/tmux"
)

// humanShell is $SHELL, or bash or sh when it isn't set. A SHELL that can't run is an error, not a
// reason to open another one.
func humanShell(d Deps) (string, error) {
	if s := d.Getenv("SHELL"); s != "" {
		p, err := exec.LookPath(s)
		if err != nil {
			return "", fmt.Errorf("terminal: SHELL=%s: %w", s, errors.Unwrap(err))
		}
		return p, nil
	}
	for _, s := range []string{"bash", "sh"} {
		if p, err := exec.LookPath(s); err == nil {
			return p, nil
		}
	}
	return "", errors.New("terminal: SHELL isn't set, and there is no bash or sh")
}

// Terminal starts the human's shell if none runs, and returns the command that shows it (D247).
func (b *tuiBackend) Terminal() (*exec.Cmd, error) {
	p := b.p
	if b.d.Getenv(tmux.TerminalEnv) == p.Socket { // it would show itself in itself
		return nil, errors.New("aw tui runs in the terminal already: quit it to get to the shell")
	}
	shell, err := humanShell(b.d)
	if err != nil {
		return nil, err
	}
	if err := p.Manager.EnsureTerminal(p.Socket, shell); err != nil {
		return nil, fmt.Errorf("terminal: %w", err)
	}
	argv := nested(b.d, tmux.TerminalArgs(p.Socket, agent.EnvKeys))
	return exec.Command(argv[0], argv[1:]...), nil
}

// shells are programs that wait for a command when nothing runs under them.
var shells = []string{"sh", "bash", "zsh", "fish", "dash", "ash", "ksh", "mksh", "tcsh", "csh", "nu", "elvish"}

// closeTerminal ends the human's shell for aw down and says so. With something running in it, in the
// background too, it stays open: aw down stops the team, not the human's work.
func closeTerminal(d Deps, p *project) (string, error) {
	if !p.Tmux.HasSession(tmux.TerminalSession) {
		return "", nil
	}
	panes, err := p.Tmux.PanePIDs(tmux.TerminalSession) // the human may have opened windows in it
	if err != nil {
		return "", err
	}
	const how = "; to close it, press ! in aw tui and exit the shell"
	if d.Procs == nil {
		return "the terminal stays open: can't tell whether something runs in it" + how, nil
	}
	ps, err := d.Procs()
	if err != nil {
		return "the terminal stays open: can't tell whether something runs in it (" + err.Error() + ")" + how, nil
	}
	var runs []string
	for _, x := range ps {
		if len(x.Args) == 0 || x.Args[0] == "" { // ended, and not yet collected by the shell
			continue
		}
		name := strings.TrimPrefix(filepath.Base(x.Args[0]), "-") // -bash: a login shell
		switch {
		case slices.Contains(panes, x.PID):
			if slices.Contains(shells, name) || name == filepath.Base(cmp.Or(d.Getenv("SHELL"), "sh")) {
				continue // the shell itself; anything else was started with exec
			}
		case !slices.Contains(panes, x.PPID):
			continue
		case x.PID == os.Getpid():
			name = "this aw down"
		}
		if !slices.Contains(runs, name) {
			runs = append(runs, name)
		}
	}
	if len(runs) > 0 {
		return "the terminal stays open, still running in it: " + strings.Join(runs, ", ") + how, nil
	}
	if err := p.Tmux.Kill(tmux.TerminalSession); err != nil {
		return "", err
	}
	return "terminal closed", nil
}
