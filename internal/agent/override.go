package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"agent-watch/internal/config"
	"agent-watch/internal/fsutil"
	"agent-watch/internal/runtime"
	"agent-watch/internal/tmux"
)

// Override is a harness the human picked for one agent while the team runs (D135). It takes the
// place of the persona's harness list, with no fallback, until it is cleared, across restarts and
// aw down/up. Model "" is the persona's model for that runtime, else the runtime's own default.
type Override struct {
	Runtime string `json:"runtime"`
	Model   string `json:"model,omitempty"`
}

func (m *Manager) overrideFile(name string) string {
	return filepath.Join(m.Home, "state", name+".harness-override.json")
}

// HarnessOverride is the agent's override, or nil when it runs on its persona's harnesses.
func (m *Manager) HarnessOverride(name string) (*Override, error) {
	raw, err := os.ReadFile(m.overrideFile(name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var o Override
	if err := json.Unmarshal(raw, &o); err != nil || o.Runtime == "" {
		return nil, fmt.Errorf("%s: not a harness override", m.overrideFile(name))
	}
	return &o, nil
}

// Coxswain is the runtime name that makes an agent a remote team member (D105, D137).
const Coxswain = "coxswain"

// Switched is what SetHarness did.
type Switched struct {
	Restarted bool   // a local agent restarted on its new harness
	Started   bool   // a remote agent became local, and its session started
	Stopped   bool   // a local agent became remote: its session was stopped
	Committed string // the task branch its uncommitted work was committed on, if any (D137)
}

// SetHarness switches an agent to o, or back to its persona's harnesses (and aw.toml's runtime)
// with o nil (D135). The harness is checked first, so one that can't run never replaces one that
// can. A running local agent is restarted on it at once: its notes, worktree, tasks and mail
// carry the work over, as on any restart. A stopped one uses it at its next start.
//
// coxswain makes it a remote team member (D137): its session is stopped, uncommitted work on its
// task branch is committed, and the watcher's dispatcher carries its open tasks over as Loops from
// that branch. Back from coxswain, its session is started. The caller checks that no Loop of its
// is still under way.
func (m *Manager) SetHarness(name string, o *Override) (Switched, error) {
	var sw Switched
	a, ok := m.Config.Agent(name)
	if !ok {
		return sw, fmt.Errorf("no agent %q in config", name)
	}
	if err := m.ApplyOverrides(); err != nil {
		return sw, err
	}
	wasRemote := a.Remote()
	if err := m.checkHarness(a, o); err != nil {
		return sw, err
	}
	if o != nil {
		b, err := json.MarshalIndent(o, "", "  ")
		if err != nil {
			return sw, err
		}
		if err := fsutil.WriteAtomic(m.overrideFile(name), b, 0o644); err != nil {
			return sw, err
		}
	} else if err := os.Remove(m.overrideFile(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return sw, err
	}
	if err := m.ClearPendingHarness(name); err != nil { // D136: a switch now supersedes a pending one
		return sw, err
	}
	if err := m.ApplyOverrides(); err != nil {
		return sw, err
	}
	running := m.Tmux.HasSession(tmux.SessionName(name))
	switch {
	case a.Remote() && running: // D137: to coxswain
		if err := m.Stop(name); err != nil {
			return sw, err
		}
		sw.Stopped = true
		fallthrough
	case a.Remote():
		branch, err := m.commitWork(a)
		sw.Committed = branch
		return sw, err
	case wasRemote: // back from coxswain: it's a team member with no session yet
		sw.Started = true
		return sw, m.Spawn(name)
	case running:
		sw.Restarted = true
		return sw, m.Restart(name)
	}
	return sw, nil
}

// DropOverride forgets an agent's switch without restarting it: aw harness --save calls it once
// aw.toml has the same harness as the agent's own (D139).
func (m *Manager) DropOverride(name string) error {
	if err := os.Remove(m.overrideFile(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// The running session's record says it was switched; its harness is aw.toml's now.
	if raw, err := os.ReadFile(m.harnessFile(name)); err == nil {
		var e Effective
		if json.Unmarshal(raw, &e) == nil && e.Override {
			e.Override = false
			if b, err := json.MarshalIndent(e, "", "  "); err == nil {
				if err := fsutil.WriteAtomic(m.harnessFile(name), b, 0o644); err != nil {
					return err
				}
			}
		}
	}
	return m.ApplyOverrides()
}

// checkHarness refuses a harness the agent can't run on: o nil checks the persona's harnesses
// (unless aw.toml makes it remote), coxswain checks [coxswain] and the Loop template (D137).
func (m *Manager) checkHarness(a *config.Agent, o *Override) error {
	switch {
	case o != nil && o.Runtime == Coxswain:
		return m.checkCoxswain(a)
	case o != nil:
		_, _, err := m.resolveOverride(a, o)
		return err
	}
	if m.baseRuntime(a.Name).runtime == Coxswain {
		return nil // aw.toml's own runtime, checked when it loaded
	}
	_, _, err := m.resolveWith(a, nil)
	return err
}

// checkCoxswain is aw.toml's check for runtime = "coxswain", plus the Loop template the
// dispatcher will need, so a switch never leaves an agent that can't take a task.
func (m *Manager) checkCoxswain(a *config.Agent) error {
	x := m.Config.Coxswain
	if x == nil {
		return fmt.Errorf("coxswain: add a [coxswain] section to aw.toml first")
	}
	if x.Repo == "" || x.GitRemote == "" || len(x.Namespaces) == 0 {
		return fmt.Errorf("coxswain: [coxswain] needs repo, git_remote and namespaces")
	}
	tmpl := m.baseRuntime(a.Name).template
	if tmpl == "" {
		tmpl = a.Persona.Name
	}
	if _, err := os.Stat(filepath.Join(m.Home, "loops", tmpl+".yaml")); err != nil {
		return fmt.Errorf("coxswain: no Loop template .aw/loops/%s.yaml (`aw loop template > .aw/loops/%s.yaml` writes a starter)", tmpl, tmpl)
	}
	return nil
}

// RemoteAfter reports whether the agent would be remote under o (nil: aw.toml's runtime).
func (m *Manager) RemoteAfter(name string, o *Override) bool {
	if o != nil {
		return o.Runtime == Coxswain
	}
	return m.baseRuntime(name).runtime == Coxswain
}

type baseRuntime struct{ runtime, template string }

// baseRuntime is the agent's runtime and template as aw.toml has them, before any override.
func (m *Manager) baseRuntime(name string) baseRuntime {
	m.ApplyOverrides() // records the bases on first use
	return m.bases[name]
}

// ApplyOverrides makes each agent's switch part of the config that every part of aw reads: an
// override to coxswain makes it remote, one to a local runtime makes it local, and none puts
// aw.toml's runtime back (D137). It's cheap, and called on every load and watcher pass, since a
// switch is made by another process.
func (m *Manager) ApplyOverrides() error {
	if m.bases == nil {
		m.bases = map[string]baseRuntime{}
		for _, a := range m.Config.Agents {
			m.bases[a.Name] = baseRuntime{a.Runtime, a.Template}
		}
	}
	var errs []error
	for i := range m.Config.Agents {
		a := &m.Config.Agents[i]
		b := m.bases[a.Name]
		o, err := m.HarnessOverride(a.Name)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		switch {
		case o == nil:
			a.Runtime, a.Template = b.runtime, b.template
		case o.Runtime == Coxswain:
			a.Runtime, a.Template = Coxswain, b.template
			if a.Template == "" {
				a.Template = a.Persona.Name
			}
		default:
			a.Runtime, a.Template = "", b.template
		}
	}
	return errors.Join(errs...)
}

// commitWork commits what an agent left uncommitted on its task branch, so the Loop that carries
// the task over starts from all of it (D137). Only a worktree on one of its task branches
// (aw/<agent>/T-n) is touched; it returns that branch, or "" when there was nothing to commit.
func (m *Manager) commitWork(a *config.Agent) (string, error) {
	if a.Persona.Workspace != "worktree" {
		return "", nil
	}
	dir := filepath.Join(m.Home, "worktrees", a.Name)
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return "", nil
	}
	branch, err := git(dir, "symbolic-ref", "--quiet", "--short", "HEAD")
	branch = strings.TrimSpace(branch)
	if err != nil || !strings.HasPrefix(branch, "aw/"+a.Name+"/T-") {
		return "", nil
	}
	status, err := git(dir, "status", "--porcelain")
	if err != nil {
		return "", fmt.Errorf("git status in %s: %v: %s", dir, err, strings.TrimSpace(status))
	}
	if strings.TrimSpace(status) == "" {
		return "", nil
	}
	if out, err := git(dir, "add", "-A"); err != nil {
		return "", fmt.Errorf("git add in %s: %v: %s", dir, err, strings.TrimSpace(out))
	}
	msg := fmt.Sprintf("aw: %s's work in progress, carried over to coxswain", a.Name)
	if out, err := git(dir, "commit", "-q", "--no-verify", "-m", msg); err != nil {
		return "", fmt.Errorf("git commit in %s: %v: %s", dir, err, strings.TrimSpace(out))
	}
	return branch, nil
}

// overrideCmd is whether aw.toml's cmd still applies under o: only on the runtime it was set for.
func overrideCmd(a *config.Agent, o *Override) bool {
	return a.Cmd != "" && len(a.Persona.Harnesses) > 0 && a.Persona.Harnesses[0].Runtime == o.Runtime
}

// resolveOverride is resolve for an agent with an override: that harness or an error.
func (m *Manager) resolveOverride(a *config.Agent, o *Override) (Effective, runtime.Adapter, error) {
	adapter, err := runtime.For(o.Runtime)
	if err != nil {
		return Effective{}, nil, err
	}
	if !overrideCmd(a, o) {
		look := m.LookPath
		if look == nil {
			look = m.lookPath
		}
		if err := look(adapter.Program()); err != nil {
			return Effective{}, nil, fmt.Errorf("%s: %q not found on PATH", o.Runtime, adapter.Program())
		}
	}
	model := o.Model
	if model == "" {
		for _, h := range a.Persona.Harnesses {
			if h.Runtime == o.Runtime {
				model = h.Model
				if len(a.Persona.Harnesses) == 1 {
					model = a.Model // the persona's model, or the aw.toml override
				}
				break
			}
		}
	}
	return Effective{Runtime: o.Runtime, Model: model, Override: true,
		MCP: a.Persona.MCP, Allow: a.Persona.Tools.Allow,
		Deny: runtime.EffectiveDeny(a.Persona.Readonly, a.Persona.Tools.Deny)}, adapter, nil
}

// HarnessText is how messages name a switch: "pi vllm/q", or "its persona's harnesses" for nil.
func HarnessText(o *Override) string {
	if o == nil {
		return "its persona's harnesses"
	}
	if o.Model == "" {
		return o.Runtime
	}
	return o.Runtime + " " + o.Model
}

// Pending is a harness switch waiting for the agent's hand-off (D136). Override nil means back to
// the persona's harnesses.
type Pending struct {
	Override *Override `json:"override,omitempty"`
	At       time.Time `json:"at"`
}

func (m *Manager) pendingFile(name string) string {
	return filepath.Join(m.Home, "state", name+".harness-pending.json")
}

// PendingHarness is the switch waiting for the agent's hand-off, or nil.
func (m *Manager) PendingHarness(name string) (*Pending, error) {
	raw, err := os.ReadFile(m.pendingFile(name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p Pending
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("%s: %w", m.pendingFile(name), err)
	}
	return &p, nil
}

// ClearPendingHarness drops a pending switch; none is fine.
func (m *Manager) ClearPendingHarness(name string) error {
	if err := os.Remove(m.pendingFile(name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// RequestHarness switches an agent after a hand-off (D136): the harness is checked now and kept
// as pending, and the watcher asks the agent to write a hand-off in its notes and applies the
// switch (SetHarness) once it has. A stopped agent has nothing to hand off and is switched at once;
// pending reports which happened.
func (m *Manager) RequestHarness(name string, o *Override, now time.Time) (pending bool, err error) {
	a, ok := m.Config.Agent(name)
	if !ok {
		return false, fmt.Errorf("no agent %q in config", name)
	}
	if !m.Tmux.HasSession(tmux.SessionName(name)) { // nothing to hand off
		_, err := m.SetHarness(name, o)
		return false, err
	}
	if err := m.checkHarness(a, o); err != nil {
		return false, err
	}
	b, err := json.MarshalIndent(Pending{Override: o, At: now}, "", "  ")
	if err != nil {
		return false, err
	}
	return true, fsutil.WriteAtomic(m.pendingFile(name), b, 0o644)
}
