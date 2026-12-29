// Package tmux drives a private tmux server (tmux -L <socket>) for agent sessions.
package tmux

import (
	"bytes"
	"fmt"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"agent-watch/internal/names"
)

// Runner runs the tmux binary with args and returns stdout.
type Runner interface {
	Run(args ...string) (string, error)
}

// ExecRunner runs the real tmux binary.
type ExecRunner struct{ Bin string }

func (e ExecRunner) Run(args ...string) (string, error) {
	bin := e.Bin
	if bin == "" {
		bin = "tmux"
	}
	var out, stderr bytes.Buffer
	cmd := exec.Command(bin, args...)
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("tmux %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out.String(), nil
}

// Client talks to one tmux server, selected by socket name.
type Client struct {
	Socket string
	R      Runner
}

// Session is one agent session as tmux reports it.
type Session struct {
	Name       string
	Dead       bool
	ExitStatus int
	Activity   time.Time
	PID        int
	Attached   bool // someone has it open in a terminal
}

const prefix = "aw-"

// WatcherSession runs `aw watch`. It is not an agent.
const WatcherSession = prefix + "watcher"

// TerminalSession is the human's shell, opened from aw tui (D247). It is not an agent, and without
// the prefix no agent's session can have its name.
const TerminalSession = "terminal"

// TerminalEnv is set in the terminal's shell, to the server's socket name.
const TerminalEnv = "AW_TERMINAL"

// New returns a client for the real tmux on the given socket name.
func New(socket string) *Client { return &Client{Socket: socket, R: ExecRunner{}} }

// SessionName is the tmux session name for an agent.
func SessionName(agent string) string { return prefix + agent }

// AgentName is the inverse of SessionName ("" if name is not an agent session).
func AgentName(session string) string {
	if a, ok := strings.CutPrefix(session, prefix); ok && names.Valid(a) == nil {
		return a
	}
	return ""
}

func checkSession(name string) error {
	if AgentName(name) == "" && name != WatcherSession && name != TerminalSession {
		return fmt.Errorf("invalid session name %q (want %s<agent>)", name, prefix)
	}
	return nil
}

func (c *Client) run(args ...string) (string, error) {
	return c.R.Run(append([]string{"-L", c.Socket}, args...)...)
}

// NewSession starts cmd (a shell command string) in a detached session, with extended keys in
// csi-u format on the server. Dead panes are kept
// (remain-on-exit) so a crashed agent stays visible with its exit status; the terminal ends with
// its shell, whatever ~/.tmux.conf says.
func (c *Client) NewSession(name, dir string, env map[string]string, cmd string) error {
	if err := checkSession(name); err != nil {
		return err
	}
	// Extended keys in csi-u format, which pi needs, set on this private server before the program
	// starts, so ~/.tmux.conf can't leave them off or in xterm format.
	args := []string{"start-server", ";", "set-option", "-s", "extended-keys", "on", ";",
		"set-option", "-s", "extended-keys-format", "csi-u", ";",
		"new-session", "-d", "-s", name, "-c", dir, "-x", "200", "-y", "50"}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "-e", k+"="+env[k])
	}
	// Set remain-on-exit in the same command queue, before a fast-exiting command can be reaped.
	remain := "on"
	if name == TerminalSession {
		remain = "off"
	}
	args = append(args, cmd, ";", "set-option", "-w", "-t", name, "remain-on-exit", remain)
	_, err := c.run(args...)
	return err
}

// DetachKey takes you back from an attached agent session (D124).
const DetachKey = "C-q"

// AttachArgs are the tmux arguments (after "tmux") that attach a terminal to agent's session on socket.
// They bind DetachKey to detach and show it in the session's status line (D124). The TUI runs
// in the watcher session on this same server, and its client sees keys first, so a client in
// the watcher session passes the key on to the nested client instead of detaching itself.
func AttachArgs(socket, agent string) []string {
	return attachArgs(socket, SessionName(agent))
}

// TerminalArgs are AttachArgs for the human's shell (D247). Its status line is always on: it is
// where DetachKey is named, and ~/.tmux.conf may have turned it off. unset are variables of the
// server's that no window the human opens in it later may get.
func TerminalArgs(socket string, unset []string) []string {
	more := []string{"set-option", "-t", "=" + TerminalSession + ":", "status", "on", ";"}
	for _, k := range unset {
		more = append(more, "set-environment", "-t", "="+TerminalSession, "-r", k, ";")
	}
	return attachArgs(socket, TerminalSession, more...)
}

func attachArgs(socket, session string, more ...string) []string {
	s := "=" + session
	args := []string{"-L", socket,
		"bind-key", "-n", DetachKey, "if-shell", "-F", "#{==:#{client_session}," + WatcherSession + "}",
		"send-keys " + DetachKey, "detach-client", ";",
		"set-option", "-t", s + ":", "status-right", DetachKey + ": back to aw ", ";"}
	return append(append(args, more...), "attach-session", "-t", s)
}

// HasSession reports whether the session exists.
func (c *Client) HasSession(name string) bool {
	if checkSession(name) != nil {
		return false
	}
	_, err := c.run("has-session", "-t", "="+name)
	return err == nil
}

const listFormat = "#{session_name}\t#{pane_dead}\t#{pane_dead_status}\t#{session_activity}\t#{pane_pid}\t#{session_attached}"

// ListSessions returns every session on the server; none if the server isn't running.
func (c *Client) ListSessions() ([]Session, error) {
	out, err := c.run("list-sessions", "-F", listFormat)
	if err != nil {
		if msg := err.Error(); strings.Contains(msg, "no server running") || strings.Contains(msg, "error connecting") {
			return nil, nil
		}
		return nil, err
	}
	var ss []Session
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 6 {
			continue
		}
		s := Session{Name: f[0], Dead: f[1] == "1"}
		s.ExitStatus, _ = strconv.Atoi(f[2])
		if sec, err := strconv.ParseInt(f[3], 10, 64); err == nil {
			s.Activity = time.Unix(sec, 0)
		}
		s.PID, _ = strconv.Atoi(f[4])
		s.Attached = f[5] != "0"
		ss = append(ss, s)
	}
	return ss, nil
}

// PanePIDs are the processes tmux started in the session's panes, in all its windows; Session has
// only the active pane's.
func (c *Client) PanePIDs(name string) ([]int, error) {
	if err := checkSession(name); err != nil {
		return nil, err
	}
	out, err := c.run("list-panes", "-s", "-t", "="+name, "-F", "#{pane_pid}")
	if err != nil {
		return nil, err
	}
	var pids []int
	for _, f := range strings.Fields(out) {
		pid, err := strconv.Atoi(f)
		if err != nil {
			return nil, fmt.Errorf("tmux list-panes: pid %q", f)
		}
		pids = append(pids, pid)
	}
	return pids, nil
}

// enterPause is the wait between typing a line and pressing Enter (D141).
const enterPause = 150 * time.Millisecond

// SendText types text literally into the session, then presses Enter; with no text, Enter alone.
func (c *Client) SendText(name, text string) error {
	if err := checkSession(name); err != nil {
		return err
	}
	if text != "" {
		if _, err := c.run("send-keys", "-t", name, "-l", "--", text); err != nil {
			return err
		}
		// D141: a pause, so a harness doesn't read the Enter as part of a pasted burst.
		time.Sleep(enterPause)
	}
	_, err := c.run("send-keys", "-t", name, "Enter")
	return err
}

// Capture returns the last lines of the session's pane, with ANSI colour if ansi is set.
func (c *Client) Capture(name string, lines int, ansi bool) (string, error) {
	if err := checkSession(name); err != nil {
		return "", err
	}
	args := []string{"capture-pane", "-p", "-t", name, "-S", strconv.Itoa(-lines)}
	if ansi {
		args = append(args, "-e")
	}
	return c.run(args...)
}

// Kill ends the session.
func (c *Client) Kill(name string) error {
	if err := checkSession(name); err != nil {
		return err
	}
	_, err := c.run("kill-session", "-t", "="+name)
	return err
}

// ServerPID is the pid of the server that owns the socket; 0 if none is running (D132).
func (c *Client) ServerPID() (int, error) {
	out, err := c.run("display-message", "-p", "#{pid}")
	if err != nil {
		if msg := err.Error(); strings.Contains(msg, "no server running") || strings.Contains(msg, "error connecting") {
			return 0, nil
		}
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(out))
}

// SocketPath is the socket's file path, as tmux resolves -L (D132).
func (c *Client) SocketPath() (string, error) {
	out, err := c.run("display-message", "-p", "#{socket_path}")
	return strings.TrimSpace(out), err
}
