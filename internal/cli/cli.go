// Package cli implements the aw command line.
package cli

import (
	"sync"
	"syscall"

	"agent-watch/internal/fsutil"
	"agent-watch/internal/procs"

	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/cobra"

	"agent-watch/internal/agent"
	"agent-watch/internal/capacity"
	"agent-watch/internal/config"
	"agent-watch/internal/mail"
	"agent-watch/internal/persona"
	"agent-watch/internal/task"
	"agent-watch/internal/version"
)

// Tmux is what the CLI needs from tmux: the agent manager's subset plus typing and reading panes.
type Tmux interface {
	agent.Tmux
	SendText(name, text string) error
	Capture(name string, lines int, ansi bool) (string, error)
	PanePIDs(name string) ([]int, error)
}

// Deps are the outside-world dependencies, injected so the CLI can run in tests.
type Deps struct {
	Stdout, Stderr io.Writer
	Stdin          io.Reader
	Getenv         func(string) string
	Getwd          func() (string, error)
	Tmux           func(socket string) Tmux
	Exec           func(argv []string) error // replaces the process (attach)
	Now            func() time.Time
	AwBin          string
	RunTUI         func(m tea.Model) error             // runs the TUI program; nil means a real full-screen one
	LookPath       func(program string) error          // finds an agent CLI (D28); nil means the real PATH lookup
	Run            func(argv []string) ([]byte, error) // runs kubectl and kubectl-cox (D94); nil means the real ones
	// D132: the doctor's view of the machine. Procs nil = no process scan; Signal nil = --fix can't stop anything.
	Procs  func() ([]procs.Proc, error)
	Signal func(pid int, sig syscall.Signal) error
	Sleep  func(time.Duration) // aw run's polling (D154); nil means time.Sleep
}

// NewRoot builds the aw command tree.
func NewRoot(d Deps) *cobra.Command {
	root := &cobra.Command{
		Use:              "aw",
		Short:            "agent-watch: run a team of coding agents in tmux, talking by mail",
		SilenceUsage:     true,
		SilenceErrors:    true,
		Version:          version.Get().String(),                                     // aw --version
		PersistentPreRun: func(cmd *cobra.Command, _ []string) { d.noticePush(cmd) }, // D233
	}
	root.SetVersionTemplate("{{.Version}}\n")
	root.SetIn(d.Stdin)
	root.SetOut(d.Stdout)
	root.AddCommand(
		initCmd(d),
		upCmd(d), downCmd(d), restartCmd(d), harnessCmd(d), whoCmd(d), attachCmd(d), statusCmd(d),
		promptCmd(d), peekCmd(d), watchCmd(d), doctorCmd(d),
		mailCmd(d), taskCmd(d), reviewCmd(d), mergeCmd(d), checkCmd(d), tuiCmd(d), planCmd(d), backlogCmd(d), usageCmd(d), loopCmd(d), runCmd(d), queueCmd(d), progressCmd(d), guideCmd(d), scheduleCmd(d), decisionsCmd(d), cleanupCmd(d), healthCmd(d), groomCmd(d), lessonsCmd(d), lessonCmd(d), skillCmd(d), editGuardCmd(d),
	)
	return root
}

const (
	homeDir    = ".aw"
	configFile = "aw.toml"
)

// project is a loaded agent-watch workspace.
type project struct {
	Root, Home string
	Config     *config.Config
	Socket     string
	Tmux       Tmux
	Manager    *agent.Manager
	Store      *mail.Store
	Tasks      *task.Board
	Personas   map[string]*persona.Persona // every persona the project knows: built-ins and .aw/personas
	Cluster    *config.Cluster             // ~/.config/aw/cluster.toml: limits every project shares (D159)
	others     func() map[string]int       // the other projects' busy local agents per endpoint (D162)
	stateDir   string                      // aw's per-user state dir, shared by every project; "" = none
	gateMap    map[string]*capacity.Gate   // groups' load-aware gates (D180), made once
	checkMu    sync.Mutex
	checks     map[string]*mergeCheck // after_merge_checks running in the background, by task (D183)
	pres       map[string]*preCheck   // before_merge_checks, by task (D199)
	// The limits of those checks, the defaults outside tests: each project has its own, so that tests
	// with different ones can run at the same time (D243).
	checkTimeout, checkGrace time.Duration
}

// findHome returns $AW_HOME, or the nearest .aw/ with an aw.toml walking up from cwd.
func (d Deps) findHome() (string, error) {
	if h := d.Getenv("AW_HOME"); h != "" {
		return filepath.Abs(h)
	}
	dir, err := d.Getwd()
	if err != nil {
		return "", err
	}
	for {
		h := filepath.Join(dir, homeDir)
		if _, err := os.Stat(filepath.Join(h, configFile)); err == nil {
			return h, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("not in an agent-watch project (no .aw/aw.toml found): run `aw init`")
		}
		dir = parent
	}
}

func (d Deps) load() (*project, error) {
	home, err := d.findHome()
	if err != nil {
		return nil, err
	}
	return d.loadHome(home)
}

// loadHome loads the project whose .aw is home, wherever the current directory is (D134).
func (d Deps) loadHome(home string) (*project, error) {
	ps, err := persona.Load(filepath.Join(home, "personas"))
	if err != nil {
		return nil, err
	}
	cfg, err := config.Load(filepath.Join(home, configFile), ps)
	if err != nil {
		return nil, err
	}
	cluster, err := config.LoadCluster(config.ClusterPath(d.Getenv))
	if err != nil {
		return nil, err
	}
	root := filepath.Dir(home)
	socket := socketFor(root)
	tm := d.Tmux(socket)
	tasks := &task.Board{Dir: filepath.Join(home, "tasks"), Now: d.Now, Can: func(agent, capability string) bool {
		a, ok := cfg.Agent(agent)
		return ok && a.Persona.Has(capability)
	}}
	store := &mail.Store{Root: filepath.Join(home, "mail"), Now: d.Now, MaxHops: cfg.Settings.MaxHops,
		Directory: cfg.Directory(), Policy: cfg.Policy, RateLimit: cfg.Settings.RateLimit,
		Guard: taskGuard(tasks)}
	p := &project{
		Root: root, Home: home, Config: cfg, Socket: socket, Tmux: tm,
		Manager: &agent.Manager{Root: root, Home: home, Config: cfg, Tmux: tm, AwBin: d.AwBin,
			LookPath: d.LookPath, PiHome: d.piHome(), ClaudeConfig: d.claudeConfig(),
			// D30: the same status mail from the watcher as the crash-loop notice.
			Notify: func(_, subject, body string) error {
				_, err := store.Send(&mail.Message{From: mail.Watcher, To: []string{mail.Human}, Kind: "status",
					Subject: subject, Body: body})
				return err
			}},
		Store:    store,
		Tasks:    tasks,
		Cluster:  cluster,
		others:   d.otherBusy(home),
		stateDir: d.stateDir(),
		Personas: ps,

		checkTimeout: defaultCheckTimeout, checkGrace: defaultCheckGrace,
	}
	store.Route = func(m *mail.Message) (bool, error) {
		p.flagNoTest(m)   // D236
		return p.route(m) // D232
	}
	tasks.MayAnnounce = p.mayAnnounce // D233
	// D137: harness switches to and from coxswain are part of the config every command reads. An
	// unreadable override is reported where it's used (aw harness, starting the agent).
	_ = p.Manager.ApplyOverrides()
	return p, nil
}

// piHome is the user's pi agent dir: $PI_CODING_AGENT_DIR, else ~/.pi/agent (D33).
func (d Deps) piHome() string {
	if h := d.Getenv("PI_CODING_AGENT_DIR"); h != "" {
		return h
	}
	return filepath.Join(d.Getenv("HOME"), ".pi", "agent")
}

// claudeConfig is Claude Code's global config: $CLAUDE_CONFIG_DIR/.claude.json, else ~/.claude.json
// (D133). "" when neither is set, so aw never writes a relative .claude.json.
func (d Deps) claudeConfig() string {
	if dir := d.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, ".claude.json")
	}
	if h := d.Getenv("HOME"); h != "" {
		return filepath.Join(h, ".claude.json")
	}
	return ""
}

// socketFor gives each project its own tmux server, so agent names never collide across projects.
func socketFor(root string) string {
	sum := sha256.Sum256([]byte(root))
	return "aw-" + filepath.Base(root) + "-" + hex.EncodeToString(sum[:3])
}

// me is the caller's mailbox: $AW_AGENT, or human for the operator.
func (d Deps) me(p *project) (string, error) {
	a := d.Getenv("AW_AGENT")
	if a == "" {
		return mail.Human, nil
	}
	if _, ok := p.Config.Agent(a); !ok {
		return "", fmt.Errorf("AW_AGENT=%q is not an agent in this project", a)
	}
	return a, nil
}

func writeAtomic(path string, b []byte) error { return fsutil.WriteAtomic(path, b, 0o644) } // D132
