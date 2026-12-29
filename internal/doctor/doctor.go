// Package doctor finds the leftovers that break a team (D132). It looks for tmux servers that
// lost their socket but still run a team. It looks for more than one watcher per project, for
// aw processes running a deleted binary, and for a damaged watcher state.
package doctor

import (
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"agent-watch/internal/procs"
	"agent-watch/internal/tmux"
	"agent-watch/internal/watch"
)

// Kinds of finding.
const (
	OrphanServer = "orphan-server"
	Watchers     = "watchers"
	StaleBinary  = "stale-binary"
	State        = "state"
)

// Input is what Check looks at.
type Input struct {
	Socket     string // the project's tmux -L name
	LiveServer int    // pid of the server that owns the socket; 0 = none
	Root, Home string // project root and AW_HOME
	StateFile  string // the watcher's state; "" = don't check
	Self       int    // this process's pid, labelled in findings
	Procs      []procs.Proc
}

// Finding is one problem.
type Finding struct {
	Kind string
	Text string
	PIDs []int // OrphanServer: the server Fix stops
}

// serverOf is the tmux server pid a process runs inside, from $TMUX ("path,pid,session"), if
// that server is on socket; else 0.
func serverOf(p procs.Proc, socket string) int {
	f := strings.Split(p.Env["TMUX"], ",")
	if len(f) < 3 || filepath.Base(f[0]) != socket {
		return 0
	}
	pid, _ := strconv.Atoi(f[len(f)-2])
	return pid
}

// onSocket: a tmux process for this -L name. Check counts it as a server only when processes
// name it in $TMUX, which no client (attached or passing) ever is.
func onSocket(p procs.Proc, socket string) bool {
	if len(p.Args) == 0 || filepath.Base(p.Args[0]) != "tmux" {
		return false
	}
	i := slices.Index(p.Args, "-L")
	return i >= 0 && i+1 < len(p.Args) && p.Args[i+1] == socket
}

func isAw(p procs.Proc) bool { return len(p.Args) > 0 && filepath.Base(p.Args[0]) == "aw" }

func awCmd(p procs.Proc) string {
	if len(p.Args) > 1 {
		return "aw " + p.Args[1]
	}
	return "aw"
}

// longLived: aw watch and aw tui (bare aw too) run until stopped, so an old binary stays in use
// until someone restarts them. Any other command, aw run included, ends by itself (D184).
func longLived(p procs.Proc) bool {
	return len(p.Args) < 2 || p.Args[1] == "watch" || p.Args[1] == "tui"
}

// ours: an aw process of this project, by AW_HOME or by running inside the project root.
func (in Input) ours(p procs.Proc) bool {
	if h := p.Env["AW_HOME"]; h != "" {
		return h == in.Home
	}
	return p.Cwd != "" && (p.Cwd == in.Root || strings.HasPrefix(p.Cwd, in.Root+string(filepath.Separator)))
}

// Check returns the problems, orphaned servers first.
func Check(in Input) []Finding {
	var out []Finding
	// Agents and watchers per server, from their $TMUX. A server with nothing in it is a
	// passing tmux command, not a server.
	inside := map[int][]procs.Proc{}
	for _, p := range in.Procs {
		// D247: the human's own shell and what runs in it are no team, and no reason to stop a server.
		if s := serverOf(p, in.Socket); s != 0 && p.Env[tmux.TerminalEnv] != in.Socket {
			inside[s] = append(inside[s], p)
		}
	}
	var orphans []int
	var lines []string
	for _, p := range in.Procs {
		if !onSocket(p, in.Socket) || p.PID == in.LiveServer || len(inside[p.PID]) == 0 {
			continue
		}
		orphans = append(orphans, p.PID)
		var agents []string
		for _, c := range inside[p.PID] {
			if a := c.Env["AW_AGENT"]; a != "" && !slices.Contains(agents, a) {
				agents = append(agents, a)
			}
		}
		sort.Strings(agents)
		var about []string
		if !p.Start.IsZero() {
			about = append(about, "started "+p.Start.Local().Format("2006-01-02 15:04"))
		}
		if len(agents) > 0 {
			about = append(about, "runs "+strings.Join(agents, ", "))
		}
		l := fmt.Sprintf("orphaned tmux server %d", p.PID)
		if len(about) > 0 {
			l += " (" + strings.Join(about, "; ") + ")"
		}
		lines = append(lines, l)
	}
	if len(orphans) > 0 {
		tail := fmt.Sprintf("lost the -L %s socket but still run agents that write this project's state", in.Socket)
		if in.LiveServer == 0 {
			tail = fmt.Sprintf("lost the -L %s socket, and no server owns it now", in.Socket)
		}
		out = append(out, Finding{Kind: OrphanServer, PIDs: orphans, Text: strings.Join(lines, ", ") + ": " + tail})
	}

	var watchers []string
	for _, p := range in.Procs {
		if !isAw(p) || len(p.Args) < 2 || p.Args[1] != "watch" || p.Env["AW_HOME"] != in.Home {
			continue
		}
		where := "outside this project's tmux"
		if s := serverOf(p, in.Socket); s != 0 {
			state := "live"
			if s != in.LiveServer {
				state = "orphaned"
			}
			where = fmt.Sprintf("server %d, %s", s, state)
		}
		watchers = append(watchers, fmt.Sprintf("%d (%s)", p.PID, where))
	}
	if len(watchers) > 1 {
		out = append(out, Finding{Kind: Watchers,
			Text: fmt.Sprintf("%d aw watch processes for this project; they overwrite each other's state: %s", len(watchers), strings.Join(watchers, ", "))})
	}

	var stale []string
	for _, p := range in.Procs {
		if !isAw(p) || !p.ExeGone || !in.ours(p) || !longLived(p) && p.PID != in.Self {
			continue
		}
		l := fmt.Sprintf("%d (%s", p.PID, awCmd(p))
		if p.PID == in.Self {
			l += ", this process"
		}
		stale = append(stale, l+")")
	}
	if len(stale) > 0 {
		out = append(out, Finding{Kind: StaleBinary,
			Text: "aw process(es) running a binary that has since been replaced; restart them: " + strings.Join(stale, ", ")})
	}

	if in.StateFile != "" {
		if d, err := watch.StateDamage(in.StateFile); err != nil {
			out = append(out, Finding{Kind: State, Text: fmt.Sprintf("watcher state %s: %v", in.StateFile, err)})
		} else if d != "" {
			out = append(out, Finding{Kind: State, Text: fmt.Sprintf("watcher state %s: %s", in.StateFile, d)})
		}
	}
	return out
}

// Fix stops orphaned servers with SIGTERM (never the live one) and repairs a damaged state file.
// It returns one line per thing done.
func Fix(in Input, fs []Finding, signal func(pid int, sig syscall.Signal) error) ([]string, error) {
	var done []string
	for _, f := range fs {
		switch f.Kind {
		case OrphanServer:
			for _, pid := range f.PIDs {
				if pid == in.LiveServer {
					continue
				}
				if err := signal(pid, syscall.SIGTERM); err != nil {
					return done, fmt.Errorf("stop tmux server %d: %w", pid, err)
				}
				done = append(done, fmt.Sprintf("stopped orphaned tmux server %d (SIGTERM)", pid))
			}
		case State:
			l, err := watch.RepairState(in.StateFile)
			if err != nil {
				return done, err
			}
			if l != "" {
				done = append(done, l)
			}
		}
	}
	return done, nil
}
