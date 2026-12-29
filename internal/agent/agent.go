// Package agent starts, stops and reports on the team's agent sessions.
package agent

import (
	"agent-watch/internal/fsutil"

	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"agent-watch/internal/config"
	"agent-watch/internal/persona"
	"agent-watch/internal/runtime"
	"agent-watch/internal/skill"
	"agent-watch/internal/tmux"
	"agent-watch/internal/workspace"
)

// ErrRunning is returned when spawning an agent whose session is alive.
var ErrRunning = errors.New("already running")

// Tmux is the subset of tmux.Client the manager uses.
type Tmux interface {
	NewSession(name, dir string, env map[string]string, cmd string) error
	HasSession(name string) bool
	ListSessions() ([]tmux.Session, error)
	Kill(name string) error
}

// Manager runs the team described by Config.
type Manager struct {
	Root   string // project root
	Home   string // $AW_HOME (.aw)
	Config *config.Config
	Tmux   Tmux
	AwBin  string // path of the aw binary, used in hooks
	// LookPath reports whether a program is on the session's PATH (D28); nil = the real lookup.
	LookPath func(program string) error
	// Notify tells the human something about a start, such as a fallback (D30); nil = nobody.
	Notify func(agent, subject, body string) error
	PiHome string // the user's pi agent dir (D33)
	// ClaudeConfig is Claude Code's global config (~/.claude.json), where Spawn marks the project
	// trusted so a claude-code agent doesn't stop at the folder-trust prompt (D133); "" = leave it.
	ClaudeConfig string
	bases        map[string]baseRuntime // aw.toml's runtime per agent, before overrides (D137)
}

// Skip is a harness entry that wasn't used, and why.
type Skip struct {
	Runtime string `json:"runtime"`
	Model   string `json:"model,omitempty"`
	Reason  string `json:"reason"`
}

// Effective is the harness an agent runs on, or would run on if started now (D31).
type Effective struct {
	Runtime  string    `json:"runtime"`
	Model    string    `json:"model"`
	Fallback bool      `json:"fallback"`
	Override bool      `json:"override,omitempty"` // the human switched it (D135)
	Pool     string    `json:"pool,omitempty"`     // the pool Model was picked from (D151)
	Skipped  []Skip    `json:"skipped,omitempty"`
	MCP      *[]string `json:"mcp"`
	Allow    []string  `json:"allow,omitempty"`
	Deny     []string  `json:"deny,omitempty"`
}

// Resolve picks the persona's first usable harness entry (D28).
func (m *Manager) Resolve(name string) (Effective, error) {
	a, ok := m.Config.Agent(name)
	if !ok {
		return Effective{}, fmt.Errorf("no agent %q in config", name)
	}
	e, _, err := m.resolve(a)
	return e, err
}

// Effective is what a running agent was started with, else what Resolve would pick now (D31).
func (m *Manager) Effective(name string) (Effective, error) {
	if m.Tmux.HasSession(tmux.SessionName(name)) {
		if raw, err := os.ReadFile(m.harnessFile(name)); err == nil {
			var e Effective
			if err := json.Unmarshal(raw, &e); err == nil {
				return e, nil
			}
		}
	}
	return m.Resolve(name)
}

func (m *Manager) harnessFile(name string) string {
	return filepath.Join(m.Home, "state", name+".harness.json")
}

// resolve walks the harness list in order. With aw.toml cmd set the program check is skipped:
// cmd is a shell string the human owns (D29).
func (m *Manager) resolve(a *config.Agent) (Effective, runtime.Adapter, error) {
	o, err := m.HarnessOverride(a.Name)
	if err != nil {
		return Effective{}, nil, err
	}
	return m.resolveWith(a, o)
}

// resolveWith is resolve with o in place of the agent's override (nil: the persona's harnesses).
// A model "pool:<name>" becomes the pool member with the fewest agents on it (D151).
func (m *Manager) resolveWith(a *config.Agent, o *Override) (Effective, runtime.Adapter, error) {
	e, adapter, err := m.resolveHarness(a, o)
	if err != nil {
		return e, adapter, err
	}
	if pool, ok := strings.CutPrefix(e.Model, "pool:"); ok {
		model, err := m.pick(a.Name, pool)
		if err != nil {
			return Effective{}, nil, fmt.Errorf("%s: %w", a.Name, err)
		}
		e.Model, e.Pool = model, pool
	}
	return e, adapter, nil
}

// resolveHarness picks the harness entry: o's, or the persona's first usable one.
func (m *Manager) resolveHarness(a *config.Agent, o *Override) (Effective, runtime.Adapter, error) {
	if o != nil && o.Runtime == Coxswain {
		return Effective{}, nil, fmt.Errorf("%s %w", a.Name, ErrRemote)
	}
	if o != nil {
		return m.resolveOverride(a, o)
	}
	look := m.LookPath
	if look == nil {
		look = m.lookPath
	}
	hs := a.Persona.Harnesses
	var skipped []Skip
	for i, h := range hs {
		adapter, err := runtime.For(h.Runtime)
		if err != nil {
			skipped = append(skipped, Skip{Runtime: h.Runtime, Model: h.Model, Reason: err.Error()})
			continue
		}
		if a.Cmd == "" {
			if err := look(adapter.Program()); err != nil {
				skipped = append(skipped, Skip{Runtime: h.Runtime, Model: h.Model,
					Reason: fmt.Sprintf("%q not found on PATH", adapter.Program())})
				continue
			}
		}
		model := h.Model
		if len(hs) == 1 {
			model = a.Model // the persona's model, or the aw.toml override
		}
		return Effective{Runtime: h.Runtime, Model: model, Fallback: i > 0, Skipped: skipped,
			MCP: a.Persona.MCP, Allow: a.Persona.Tools.Allow,
			Deny: runtime.EffectiveDeny(a.Persona.Readonly, a.Persona.Tools.Deny)}, adapter, nil
	}
	var why []string
	for _, sk := range skipped {
		why = append(why, sk.Runtime+": "+sk.Reason)
	}
	return Effective{}, nil, fmt.Errorf("no usable harness: %s", strings.Join(why, "; "))
}

// lookPath is the default program lookup: aw's own directory first, as in the session's PATH
// (see prepare), then $PATH.
func (m *Manager) lookPath(program string) error {
	dirs := filepath.SplitList(os.Getenv("PATH"))
	if filepath.IsAbs(m.AwBin) {
		dirs = append([]string{filepath.Dir(m.AwBin)}, dirs...)
	}
	for _, d := range dirs {
		if d == "" {
			continue
		}
		if fi, err := os.Stat(filepath.Join(d, program)); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return nil
		}
	}
	return fmt.Errorf("%q not found on PATH", program)
}

// mcpServers picks the listed servers from .aw/mcp.json (D33). Nil means the harness default.
func (m *Manager) mcpServers(list *[]string) (*runtime.Servers, error) {
	if list == nil {
		return nil, nil
	}
	out := runtime.Servers{}
	if len(*list) == 0 {
		return &out, nil
	}
	path := filepath.Join(m.Home, "mcp.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("mcp server %q: no server definitions (%v)", (*list)[0], err)
	}
	var f struct {
		MCPServers runtime.Servers `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for _, n := range *list {
		def, ok := f.MCPServers[n]
		if !ok {
			return nil, fmt.Errorf("mcp server %q is not defined in %s", n, path)
		}
		out[n] = def
	}
	return &out, nil
}

type State string

const (
	Running State = "running"
	Exited  State = "exited"  // session kept with a dead pane (remain-on-exit)
	Stopped State = "stopped" // in config, no session
	Orphan  State = "orphan"  // aw-* session not in config
)

type Status struct {
	Agent, Persona string
	State          State
	ExitStatus     int
	Activity       time.Time
	Attached       bool // someone has its session open in a terminal
}

// Spawn starts one agent. A dead session is replaced; a live one gives ErrRunning.
func (m *Manager) Spawn(name string) error {
	a, ok := m.Config.Agent(name)
	if !ok {
		return fmt.Errorf("no agent %q in config", name)
	}
	if a.Remote() {
		return fmt.Errorf("%s %w", name, ErrRemote)
	}
	session := tmux.SessionName(name)
	if m.Tmux.HasSession(session) {
		dead, err := m.isDead(session)
		if err != nil {
			return err
		}
		if !dead {
			return fmt.Errorf("%s: %w", name, ErrRunning)
		}
		if err := m.Tmux.Kill(session); err != nil {
			return err
		}
	}

	ws, err := m.Workspace(a)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	launch, eff, err := m.prepare(a, ws)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if eff.Runtime == "claude-code" {
		if err := m.trustClaude(name, ws); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	m.clearHookStatus(name)
	if err := m.Tmux.NewSession(session, ws, launch.Env, launch.Command); err != nil {
		return err
	}
	if eff.Fallback && m.Notify != nil { // D30: never a silent fallback
		var why []string
		for _, sk := range eff.Skipped {
			why = append(why, fmt.Sprintf("- %s %s: %s", sk.Runtime, sk.Model, sk.Reason))
		}
		subject := fmt.Sprintf("%s started on fallback %s (%s skipped)", name, eff.Runtime, eff.Skipped[0].Runtime)
		body := fmt.Sprintf("%s started on %s %s instead of its first choice. Skipped:\n%s\n\nFix that, then restart it (`aw down` and `aw up`, or r in aw tui).\n",
			name, eff.Runtime, eff.Model, strings.Join(why, "\n"))
		if err := m.Notify(name, subject, body); err != nil {
			return fmt.Errorf("%s started on a fallback, but telling the human failed: %w", name, err)
		}
	}
	return nil
}

// trustClaude marks the project trusted for Claude Code before an agent starts in ws (D133),
// and tells the human the first time, since it changes their ~/.claude.json.
func (m *Manager) trustClaude(name, ws string) error {
	changed, err := TrustClaude(m.ClaudeConfig, m.Root, ws)
	if err != nil {
		return fmt.Errorf("marking %s trusted for Claude Code: %w", m.Root, err)
	}
	if changed && m.Notify != nil {
		subject := fmt.Sprintf("marked %s trusted for Claude Code", m.Root)
		body := fmt.Sprintf("Claude Code asks whether to trust a new folder before it starts, and inside tmux nobody answers, "+
			"so %s would have waited at that prompt. aw set projects[%q].hasTrustDialogAccepted in %s, "+
			"which is what answering yes does. Its worktrees and scratch folders are under it.\n", name, m.Root, m.ClaudeConfig)
		if err := m.Notify(name, subject, body); err != nil {
			return fmt.Errorf("telling the human about trusting %s: %w", m.Root, err)
		}
	}
	return nil
}

// prepare renders the persona prompt, asks the runtime adapter how to start the agent,
// writes the files the launch needs, and returns the launch with the AW_* env merged in.
func (m *Manager) prepare(a *config.Agent, ws string) (runtime.Launch, Effective, error) {
	fail := func(err error) (runtime.Launch, Effective, error) { return runtime.Launch{}, Effective{}, err }
	promptFile := filepath.Join(m.Home, "prompts", a.Name+".md")
	vars := persona.Vars{
		Agent:     a.Name,
		Persona:   a.Persona.Name,
		Project:   m.Config.Settings.Project,
		Roster:    m.roster(a.Name),
		Workspace: ws,
		Branch:    m.branch(a),
	}
	if r := m.Config.Run; r != nil {
		vars.RunImage = r.Image
	}
	// D58: the rules always; the how-to as a skill, or inline for a persona without one.
	var skillFiles map[string][]byte
	var err error
	vars.MailProtocol = persona.MailProtocol()
	if a.Persona.HasSkill() {
		if skillFiles, err = skill.Render(vars, a.Persona.Has); err != nil {
			return fail(err)
		}
		vars.MailProtocol += "- For how to use `aw` (mail, tasks, hand-offs), use the agent-watch skill.\n"
	} else {
		howto, err := skill.Inline(vars, a.Persona.Has)
		if err != nil {
			return fail(err)
		}
		vars.MailProtocol += "\n" + howto
	}
	prompt, err := a.Persona.Render(vars)
	if err != nil {
		return fail(err)
	}
	session, err := m.newSession(a, vars, promptFile)
	if err != nil {
		return fail(err)
	}
	eff, adapter, err := m.resolve(a)
	if err != nil {
		return fail(err)
	}
	servers, err := m.mcpServers(eff.MCP)
	if err != nil {
		return fail(err)
	}
	cmd := a.Cmd
	if eff.Override && !overrideCmd(a, &Override{Runtime: eff.Runtime}) {
		cmd = "" // D135: aw.toml's cmd is for the runtime it was set for
	}
	notesFile := ""
	if a.Persona.EditNotes { // D212
		notesFile = filepath.Join(m.Home, "notes", a.Name+".md")
	}
	launch, err := adapter.Launch(runtime.Spec{
		Agent: a.Name, Persona: a.Persona.Name, Model: eff.Model, Cmd: cmd, Readonly: a.Persona.Readonly,
		NotesFile:    notesFile,
		PromptFile:   promptFile,
		SettingsFile: filepath.Join(m.Home, "state", a.Name+".settings.json"),
		AwBin:        m.AwBin,
		MCP:          servers, Allow: a.Persona.Tools.Allow, Deny: a.Persona.Tools.Deny, PiHome: m.PiHome,
		Skill:     skillFiles,
		SessionID: session.ID, SessionDir: m.SessionDir(a.Name),
	})
	if err != nil {
		return fail(err)
	}
	if err := writeFile(promptFile, []byte(prompt)); err != nil {
		return fail(err)
	}
	for _, dir := range launch.Clean { // D59: a restart leaves no stale skill files
		if err := os.RemoveAll(dir); err != nil {
			return fail(err)
		}
	}
	for p, b := range launch.Files {
		if err := writeFile(p, b); err != nil {
			return fail(err)
		}
	}
	for p, target := range launch.Links {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return fail(err)
		}
		os.Remove(p) // a restart replaces the old link
		if err := os.Symlink(target, p); err != nil {
			return fail(err)
		}
	}
	record, err := json.MarshalIndent(eff, "", "  ")
	if err != nil {
		return fail(err)
	}
	if err := writeFile(m.harnessFile(a.Name), record); err != nil {
		return fail(err)
	}
	if record, err = json.MarshalIndent(session, "", "  "); err != nil {
		return fail(err)
	}
	if err := writeFile(m.sessionFile(a.Name), record); err != nil {
		return fail(err)
	}
	if err := m.logSession(a.Name, SessionRecord{ID: session.ID, Runtime: eff.Runtime, Model: eff.Model, Started: time.Now().UTC()}); err != nil {
		return fail(err)
	}
	env := map[string]string{"AW_AGENT": a.Name, "AW_PERSONA": a.Persona.Name, "AW_HOME": m.Home}
	if filepath.IsAbs(m.AwBin) {
		// Personas tell agents to run plain `aw`, so this aw must be first on PATH. It has to be set
		// in the command itself: tmux overrides a session's PATH with the attaching client's PATH.
		launch.Command = "export PATH=" + runtime.ShellQuote(filepath.Dir(m.AwBin)) + `:"$PATH"; ` + launch.Command
	}
	for k, v := range launch.Env {
		env[k] = v
	}
	launch.Env = env
	return launch, eff, nil
}

func writeFile(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

func (m *Manager) isDead(session string) (bool, error) {
	ss, err := m.Tmux.ListSessions()
	if err != nil {
		return false, err
	}
	for _, s := range ss {
		if s.Name == session {
			return s.Dead, nil
		}
	}
	return false, nil
}

// roster lists every agent with its persona and description, marking self.
func (m *Manager) roster(self string) string {
	var b strings.Builder
	for _, a := range m.Config.Agents {
		you := ""
		if a.Name == self {
			you = ", you"
		}
		fmt.Fprintf(&b, "- %s (%s%s): %s\n", a.Name, a.Persona.Name, you, a.Persona.Description)
	}
	b.WriteString("- human: the operator. Mail them only for decisions the team can't make.\n")
	return b.String()
}

func (m *Manager) branch(a *config.Agent) string {
	if a.Persona.Workspace == "worktree" {
		return "aw/" + a.Name + "/base"
	}
	return m.Config.Settings.IntegrationBranch
}

// Workspace returns (and for worktrees, creates) the directory the agent works in.
func (m *Manager) Workspace(a *config.Agent) (string, error) {
	switch a.Persona.Workspace {
	case "worktree":
		return m.ensureWorktree(a)
	case "none":
		dir := filepath.Join(m.Home, "scratch", a.Name)
		return dir, os.MkdirAll(dir, 0o755)
	default:
		dir := filepath.Join(m.Root, a.Cwd)
		if _, err := os.Stat(dir); err != nil {
			return "", fmt.Errorf("workspace: %w", err)
		}
		return filepath.Clean(dir), nil
	}
}

func (m *Manager) ensureWorktree(a *config.Agent) (string, error) {
	dir := filepath.Join(m.Home, "worktrees", a.Name)
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		return dir, nil
	}
	if out, err := git(m.Root, "rev-parse", "--verify", "HEAD"); err != nil {
		return "", fmt.Errorf("persona %s needs a git repository with at least one commit at %s: %s",
			a.Persona.Name, m.Root, strings.TrimSpace(out))
	}
	if out, err := git(m.Root, "worktree", "add", "-q", "-B", m.branch(a), dir); err != nil {
		return "", fmt.Errorf("git worktree add: %v: %s", err, strings.TrimSpace(out))
	}
	return dir, nil
}

// WriteViolations returns, for each worktree agent whose worktree exists, the changed files that
// its persona's writes globs don't allow (D15). Agents in the main checkout aren't checked:
// their changes can't be told apart.
func (m *Manager) WriteViolations() (map[string][]string, error) {
	out := map[string][]string{}
	for i := range m.Config.Agents {
		a := &m.Config.Agents[i]
		if a.Persona.Workspace != "worktree" {
			continue
		}
		dir := filepath.Join(m.Home, "worktrees", a.Name)
		if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
			continue
		}
		changed, err := workspace.Changed(dir, m.Config.Settings.IntegrationBranch, "aw/"+a.Name+"/")
		if err != nil {
			return nil, fmt.Errorf("%s: %w", a.Name, err)
		}
		for _, f := range changed {
			if !workspace.Allowed(a.Persona.Writes, f) {
				out[a.Name] = append(out[a.Name], f)
			}
		}
	}
	return out, nil
}

func git(dir string, args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	return string(out), err
}

// Up starts every configured agent that isn't running, returning the names started.
func (m *Manager) Up() ([]string, error) {
	// D34: one agent that can't start doesn't stop the others.
	started := []string{}
	var errs []error
	for _, a := range m.Config.Agents {
		if a.Remote() {
			continue // D106: a remote agent's work is its Loops
		}
		err := m.Spawn(a.Name)
		switch {
		case errors.Is(err, ErrRunning):
		case err != nil:
			errs = append(errs, err)
		default:
			started = append(started, a.Name)
		}
	}
	return started, errors.Join(errs...)
}

// Down kills every agent session (aw-*) on the server, returning the agent names.
func (m *Manager) Down() ([]string, error) {
	ss, err := m.Tmux.ListSessions()
	if err != nil {
		return nil, err
	}
	stopped := []string{}
	for _, s := range ss {
		if a := tmux.AgentName(s.Name); a != "" {
			if err := m.Tmux.Kill(s.Name); err != nil {
				return stopped, err
			}
			m.clearHookStatus(a)
			stopped = append(stopped, a)
		}
	}
	sort.Strings(stopped)
	return stopped, nil
}

// Status merges the configured team with the sessions tmux reports.
func (m *Manager) Status() ([]Status, error) {
	ss, err := m.Tmux.ListSessions()
	if err != nil {
		return nil, err
	}
	bySession := map[string]tmux.Session{}
	for _, s := range ss {
		bySession[s.Name] = s
	}
	out := []Status{}
	for _, a := range m.Config.Agents {
		st := Status{Agent: a.Name, Persona: a.Persona.Name, State: Stopped}
		if a.Remote() {
			st.State = Remote
			out = append(out, st)
			continue
		}
		if s, ok := bySession[tmux.SessionName(a.Name)]; ok {
			st.State, st.ExitStatus, st.Activity, st.Attached = Running, s.ExitStatus, s.Activity, s.Attached
			if s.Dead {
				st.State = Exited
			}
			delete(bySession, s.Name)
		}
		out = append(out, st)
	}
	for _, s := range bySession {
		if a := tmux.AgentName(s.Name); a != "" {
			out = append(out, Status{Agent: a, State: Orphan, ExitStatus: s.ExitStatus, Activity: s.Activity})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Agent < out[j].Agent })
	return out, nil
}

// HookStates are the statuses a runtime hook may report.
var HookStates = []string{"busy", "idle", "waiting", "error"}

func (m *Manager) statusFile(name string) string {
	return filepath.Join(m.Home, "state", name+".status")
}

// SetHookStatus records the status a runtime hook reported for an agent.
func (m *Manager) SetHookStatus(name, status string) error {
	valid := false
	for _, s := range HookStates {
		valid = valid || s == status
	}
	if !valid {
		return fmt.Errorf("invalid status %q: want one of %s", status, strings.Join(HookStates, ", "))
	}
	if _, ok := m.Config.Agent(name); !ok {
		return fmt.Errorf("no agent %q in config", name)
	}
	return fsutil.WriteAtomic(m.statusFile(name), []byte(status+"\n"), 0o644) // D132
}

// CompactFailed is what a harness reports when it couldn't compact the agent's context (D206):
// aw status compact-failed. It isn't a hook state, so the agent's status stays as it was.
const CompactFailed = "compact-failed"

func (m *Manager) compactFile(name string) string {
	return filepath.Join(m.Home, "state", name+".compact-failed")
}

// NoteCompactFailed records that the agent's harness failed to compact its context (D206).
func (m *Manager) NoteCompactFailed(name string) error {
	if _, ok := m.Config.Agent(name); !ok {
		return fmt.Errorf("no agent %q in config", name)
	}
	return fsutil.WriteAtomic(m.compactFile(name), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o644)
}

// CompactFailedAt is when the agent's harness last failed to compact its context; zero when
// never (D206).
func (m *Manager) CompactFailedAt(name string) time.Time {
	fi, err := os.Stat(m.compactFile(name))
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

// HookStatus returns the last status reported for the current session, or "".
func (m *Manager) HookStatus(name string) string {
	b, err := os.ReadFile(m.statusFile(name))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// Stop kills one agent's session, alive or exited, and clears its hook status.
func (m *Manager) Stop(name string) error {
	s := tmux.SessionName(name)
	if !m.Tmux.HasSession(s) {
		return fmt.Errorf("agent %s is not running", name)
	}
	if err := m.Tmux.Kill(s); err != nil {
		return err
	}
	m.clearHookStatus(name)
	return nil
}

// HookStatusStamp is HookStatus plus a marker that changes on every report (D50). The marker
// is only compared with an earlier one, never with a clock.
func (m *Manager) HookStatusStamp(name string) (status, stamp string) {
	fi, err := os.Stat(m.statusFile(name))
	if err != nil {
		return "", ""
	}
	// SetHookStatus renames a new file into place, so the inode changes even when two reports
	// share a timestamp.
	stamp = strconv.FormatInt(fi.ModTime().UnixNano(), 10)
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		stamp += "." + strconv.FormatUint(st.Ino, 10)
	}
	return m.HookStatus(name), stamp
}

// NoteTyped records that aw is about to type a line for an agent. owed: the line typed before it came
// after the agent's last report, so the next report may be that line's (D259). Without the note aw can't
// know, and says that it is: the line is then looked after by the agent's input.
func (m *Manager) NoteTyped(name string) (owed bool) {
	path := filepath.Join(m.Home, "state", name+".typed")
	before, err := os.Stat(path)
	if err != nil && !os.IsNotExist(err) {
		return true
	}
	report, rerr := os.Stat(m.statusFile(name))
	owed = err == nil && rerr == nil && report.ModTime().Before(before.ModTime())
	return fsutil.WriteAtomic(path, nil, 0o644) != nil || owed
}

// Session is one start of an agent: a fresh id and the lines the watcher types first (D46).
type Session struct {
	ID      string `json:"id"`
	Kickoff string `json:"kickoff,omitempty"` // first start
	Restart string `json:"restart,omitempty"` // any later start
}

// SessionRecord is one start of an agent, as logged in state/<agent>.sessions.jsonl (D69).
type SessionRecord struct {
	ID      string    `json:"id"`
	Runtime string    `json:"runtime"`
	Model   string    `json:"model,omitempty"`
	Started time.Time `json:"started"`
}

// Sessions lists every start of the agent, oldest first.
func (m *Manager) Sessions(name string) ([]SessionRecord, error) {
	raw, err := os.ReadFile(m.SessionsLog(name))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []SessionRecord
	for _, l := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(l) == "" {
			continue
		}
		var r SessionRecord
		if json.Unmarshal([]byte(l), &r) == nil {
			out = append(out, r)
		}
	}
	return out, nil
}

// SessionsLog is the file that Sessions reads.
func (m *Manager) SessionsLog(name string) string {
	return filepath.Join(m.Home, "state", name+".sessions.jsonl")
}

// SessionDir is where a pi agent keeps its transcripts (D69).
func (m *Manager) SessionDir(name string) string {
	return filepath.Join(m.Home, "state", name+".sessions")
}

func (m *Manager) logSession(name string, r SessionRecord) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(m.SessionsLog(name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// newUUID is a random (version 4) UUID.
func newUUID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:], nil
}

// Session returns the agent's current session, or the zero Session if it never started.
func (m *Manager) Session(name string) (Session, error) {
	var s Session
	b, err := os.ReadFile(m.sessionFile(name))
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return s, fmt.Errorf("%s: %w", m.sessionFile(name), err)
	}
	return s, nil
}

func (m *Manager) sessionFile(name string) string {
	return filepath.Join(m.Home, "state", name+".session.json")
}

// newSession renders the kickoff and restart lines for one start (D46, D49).
func (m *Manager) newSession(a *config.Agent, vars persona.Vars, promptFile string) (Session, error) {
	id, err := newUUID()
	if err != nil {
		return Session{}, err
	}
	s := Session{ID: id}
	p := a.Persona
	if p.Kickoff != nil && *p.Kickoff == "" {
		return s, nil
	}
	s.Restart = fmt.Sprintf("🔁 You were restarted. Read your notes (%s), then aw task mine and aw mail inbox, and continue where you left off.",
		filepath.Join(m.Home, "notes", a.Name+".md"))
	if p.Kickoff != nil {
		k, err := p.RenderKickoff(vars)
		s.Kickoff = k
		return s, err
	}
	on := ""
	if vars.Project != "" {
		on = " on " + vars.Project
	}
	useSkill := ""
	if p.HasSkill() { // D61
		useSkill = " Use the agent-watch skill for aw commands."
	}
	s.Kickoff = fmt.Sprintf("👋 You are %s, the %s%s. Your role and the team rules are in your system prompt (also %s).%s Start now: aw task mine, then aw mail inbox.",
		a.Name, p.Name, on, promptFile, useSkill)
	return s, nil
}

func (m *Manager) clearHookStatus(name string) {
	os.Remove(m.statusFile(name))
}

// EnsureWatcher starts the watcher session running cmd unless a live one exists.
// It reports whether it started one.
func (m *Manager) EnsureWatcher(cmd string) (bool, error) {
	if m.Tmux.HasSession(tmux.WatcherSession) {
		dead, err := m.isDead(tmux.WatcherSession)
		if err != nil || !dead {
			return false, err
		}
		if err := m.Tmux.Kill(tmux.WatcherSession); err != nil {
			return false, err
		}
	}
	return true, m.Tmux.NewSession(tmux.WatcherSession, m.Root, map[string]string{"AW_HOME": m.Home}, cmd)
}

// EnvKeys are the variables aw gives its agents.
var EnvKeys = []string{"AW_AGENT", "AW_PERSONA", "AW_HOME", "AW_PERSONA_PROMPT", "AW_SKILL_DIR"}

// EnsureTerminal starts the human's shell in the project's root unless it runs already (D247).
// The tmux server may have been started from an agent's session and then passes that environment on
// to everything in it, so the variables of agents are taken out: aw must see the human in there.
// For windows opened in it later, tmux.TerminalArgs does the same.
func (m *Manager) EnsureTerminal(socket, shell string) error {
	if m.Tmux.HasSession(tmux.TerminalSession) {
		return nil
	}
	cmd := "exec env" // exec: the pane's process is the shell itself
	for _, k := range EnvKeys {
		cmd += " -u " + k
	}
	q := runtime.ShellQuote(shell)
	// tmux sets SHELL to its own default-shell, so it's set here and not in the session's environment.
	cmd += " SHELL=" + q + " " + q
	return m.Tmux.NewSession(tmux.TerminalSession, m.Root, map[string]string{tmux.TerminalEnv: socket}, cmd)
}

// StopWatcher kills the watcher session if there is one, reporting whether it did.
// ErrRemote: the agent runs on coxswain and has no session (D106).
var ErrRemote = errors.New("runs on coxswain: it has no session")

// Remote is the state of an agent that runs on coxswain.
const Remote State = "remote"

// Restart stops the agent's session if it has one and starts it again. The watcher is never
// touched, so a TUI in the watcher's session survives.
func (m *Manager) Restart(name string) error {
	a, ok := m.Config.Agent(name)
	if !ok {
		return fmt.Errorf("no agent %q in config", name)
	}
	if a.Remote() {
		return fmt.Errorf("%s %w", name, ErrRemote)
	}
	if m.Tmux.HasSession(tmux.SessionName(name)) {
		if err := m.Stop(name); err != nil {
			return err
		}
	}
	return m.Spawn(name)
}

func (m *Manager) StopWatcher() (bool, error) {
	if !m.Tmux.HasSession(tmux.WatcherSession) {
		return false, nil
	}
	return true, m.Tmux.Kill(tmux.WatcherSession)
}

// Sync is what SyncQA did with one qa worktree (D89).
type Sync struct {
	Agent string
	Moved bool
	To    string // the commit it moved to
	Skip  string // why it wasn't moved; "" = moved or already up to date
}

// SyncQA fast-forwards each existing qa worktree to the integration branch, when it's on its
// base branch, clean, and has no commits of its own (D89). Other worktrees are never touched.
func (m *Manager) SyncQA() ([]Sync, error) {
	var out []Sync
	for i := range m.Config.Agents {
		a := &m.Config.Agents[i]
		if a.Persona.Workspace != "worktree" || !a.Persona.Has("qa") {
			continue
		}
		dir := filepath.Join(m.Home, "worktrees", a.Name)
		if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
			continue
		}
		to, skip, err := workspace.FastForward(dir, m.branch(a), m.Config.Settings.IntegrationBranch)
		if err != nil {
			return out, fmt.Errorf("%s: %w", a.Name, err)
		}
		out = append(out, Sync{Agent: a.Name, Moved: to != "", To: to, Skip: skip})
	}
	return out, nil
}
