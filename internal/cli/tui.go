package cli

import (
	"agent-watch/internal/config"
	"agent-watch/internal/coxswain"
	"agent-watch/internal/persona"
	"bytes"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/cobra"

	"agent-watch/internal/agent"
	"agent-watch/internal/decisions"
	"agent-watch/internal/fsutil"
	"agent-watch/internal/mail"
	"agent-watch/internal/plan"
	"agent-watch/internal/task"
	"agent-watch/internal/tmux"
	"agent-watch/internal/ui"
	"agent-watch/internal/usage"
	"agent-watch/internal/version"
	"agent-watch/internal/watch"
	"agent-watch/internal/workspace"
)

// tuiBackend is the real ui.Backend, built on the loaded project (D21).
type tuiBackend struct {
	// mu serializes Load and PlanFile: the UI runs them on command goroutines that can
	// overlap (a tick while a slow load is still going), and they share the caches below.
	mu sync.Mutex
	d  Deps
	p  *project
	// The shown project's caches, and those of every project shown so far, by its home: switching
	// back doesn't read again what is still fresh (D217).
	*projectCaches
	shown map[string]*projectCaches
	// shownMu guards shown, on top of mu, for saveUsage: it can't wait for a Load.
	shownMu sync.Mutex
	cfgErr  string // why a later edit of aw.toml failed to load (D114)
	// How many times more mail was asked for, by mailbox, or "" for every one (D218). A switch resets it.
	moreMail map[string]int
}

// projectCaches is what the TUI keeps of one project between loads.
type projectCaches struct {
	plans *plan.Scanner // its mtime cache spans refreshes (D64)
	usage *turnReader   // transcripts are read incrementally (D72)
	loops loopCache     // listed at most once per [coxswain] poll (D98)
	// Read again only when their files change (T-44). What they return is shared: Load, Turns and the
	// snapshots only read it.
	mail     mail.Lister
	tasks    task.Lister
	wakes    fsutil.Cache[[]usage.Wake]
	sessions fsutil.Cache[[]agent.SessionRecord]
	mailRows mailRows

	cfgMod time.Time // aw.toml's mtime when the project was loaded (D114)
	// The doctor's findings, re-checked at most every doctorEvery (D132).
	problems   []string
	problemsAt time.Time
	// The other projects on this machine, re-checked at most every doctorEvery (D134).
	projects   []ui.ProjectRow
	projectsAt time.Time
}

func (c *projectCaches) wakesOf(p *project) ([]usage.Wake, error) {
	return c.wakes.Get(p.wakeLog(), func() ([]usage.Wake, error) { return usage.ReadWakes(p.wakeLog()) })
}

func (c *projectCaches) sessionsOf(p *project, name string) ([]agent.SessionRecord, error) {
	return c.sessions.Get(p.Manager.SessionsLog(name), func() ([]agent.SessionRecord, error) { return p.Manager.Sessions(name) })
}

// turnReader is one project's usage.Reader with a lock of its own: a first read takes many
// seconds, and neither Load nor another project's turns must wait for it (T-4).
type turnReader struct {
	mu sync.Mutex
	usage.Reader
	path     string // where its state is kept between runs (D217)
	restored bool
	calls    atomic.Int32 // reads under way, those that wait for mu included
}

// saveEvery is how many new transcript bytes are worth writing the state file for during a run.
// Reading them again takes a tenth of a second; writing the file, 16 MB on a big project, takes more (T-44).
const saveEvery = 8 << 20

// saveUsage saves what every project's reader took in since its last save, when the TUI ends. It
// doesn't wait for a read or a Load still under way. The file is a cache, so an error only costs
// time later.
func (b *tuiBackend) saveUsage() {
	b.shownMu.Lock()
	defer b.shownMu.Unlock()
	for _, c := range b.shown {
		if r := c.usage; r.mu.TryLock() {
			_ = r.Save(r.path, 1)
			r.mu.Unlock()
		}
	}
}

// doctorEvery: the doctor reads /proc, so the TUI doesn't run it on every refresh (D132).
const doctorEvery = 30 * time.Second

// newTUIBackend loads the project once; the TUI then reads it through the backend.
func newTUIBackend(d Deps) (*tuiBackend, error) {
	p, err := d.load()
	if err != nil {
		return nil, err
	}
	b := &tuiBackend{d: d, shown: map[string]*projectCaches{}}
	b.use(p)
	return b, nil
}

// use makes p the project the backend shows, with the caches it had when last shown (D134, D217).
// Each is checked against its files, or has an age limit, just as when the project stays shown.
// An aw.toml edited meanwhile is seen by the next Load's reload.
func (b *tuiBackend) use(p *project) {
	b.p, b.cfgErr, b.moreMail = p, "", map[string]int{}
	c := b.shown[p.Home]
	if c == nil {
		c = &projectCaches{plans: &plan.Scanner{Root: p.Root, Now: b.d.Now},
			usage: &turnReader{path: filepath.Join(p.Home, "state", "usage-offsets.json")}, cfgMod: b.configMod()}
		b.shownMu.Lock()
		b.shown[p.Home] = c
		b.shownMu.Unlock()
	}
	b.projectCaches = c
	b.plans.Exclude = p.Config.Settings.PlansExclude
	b.d.remember(p.Home)
}

// Switch shows another project from now on (D134). Its teams keep running either way.
func (b *tuiBackend) Switch(home string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	p, err := b.d.loadHome(home)
	if err != nil {
		return err
	}
	b.use(p)
	return nil
}

func (b *tuiBackend) configMod() time.Time {
	fi, err := os.Stat(filepath.Join(b.p.Home, "aw.toml"))
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

// reload loads the project again when aw.toml has changed since it was loaded, so a running
// TUI sees agents added or removed (D114). A config that doesn't load keeps the last good one.
func (b *tuiBackend) reload() {
	mod := b.configMod()
	if mod.Equal(b.cfgMod) {
		return
	}
	b.cfgMod = mod
	p, err := b.d.loadHome(b.p.Home) // the shown project, not the one in the current directory
	if err != nil {
		b.cfgErr = err.Error()
		return
	}
	b.p, b.cfgErr = p, ""
	b.plans.Exclude = p.Config.Settings.PlansExclude
	b.loops.expire()
}

// boxes are the mailboxes the TUI lists: every agent's and the human's.
func (b *tuiBackend) boxes() []string {
	bs := []string{mail.Human}
	for _, a := range b.p.Config.Agents {
		bs = append(bs, a.Name)
	}
	return bs
}

// mailLimit is how many of box's messages Load lists: [settings] mail_list_cap, and as many again
// for each time OlderMail asked for more; 0 = all (D218).
func (b *tuiBackend) mailLimit(box string) int {
	return *b.p.Config.Settings.MailListCap * (1 + b.moreMail[box] + b.moreMail[""])
}

// OlderMail makes the next Load list more of box's mail, or of every mailbox's with "" (D218).
func (b *tuiBackend) OlderMail(box string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.moreMail[box]++
	return nil
}

// Turns reads the team's transcripts (T-4). It holds b.mu only to see whose: Load needs it.
func (b *tuiBackend) Turns() ([]usage.Turn, error) {
	b.mu.Lock()
	p, c, claudeHome, agents := b.p, b.projectCaches, b.d.claudeHome(), b.p.agentNames()
	lives := p.Config.CacheLives() // here: Load changes the agents (T-46)
	b.mu.Unlock()
	r := c.usage
	alone := r.calls.Add(1) == 1
	r.mu.Lock()
	defer r.mu.Unlock()
	defer func() {
		// The UI shows one result and waits for the next, so the reader may build in the one before (T-44).
		// A read from before a switch away and back can overlap one from after it, and then the UI may
		// show either.
		if r.calls.Add(-1) > 0 || !alone {
			r.Forget()
		}
	}()
	if !r.restored {
		r.Restore(r.path)
		r.restored = true
	}
	r.Prices, r.Lives = p.Config.Prices, lives // aw.toml may have been reloaded
	turns, err := p.readTurns(claudeHome, agents, &r.Reader,
		turnFiles{
			sessions: func(name string) ([]agent.SessionRecord, error) { return c.sessionsOf(p, name) },
			wakes:    func() ([]usage.Wake, error) { return c.wakesOf(p) },
			tasks:    func() ([]*task.Task, error) { return c.tasks.List(p.Tasks) },
		})
	if err == nil {
		_ = r.Save(r.path, saveEvery) // a cache: the turns are good without it
	}
	return turns, err
}

// sessionList is tmux as it was when it was asked: which sessions there are is answered from one list.
type sessionList struct {
	agent.Tmux
	list []tmux.Session
	err  error
}

func listSessions(t agent.Tmux) *sessionList {
	l := &sessionList{Tmux: t}
	l.list, l.err = t.ListSessions()
	return l
}

func (l *sessionList) ListSessions() ([]tmux.Session, error) { return l.list, l.err }

func (l *sessionList) HasSession(name string) bool {
	return slices.ContainsFunc(l.list, func(s tmux.Session) bool { return s.Name == name })
}

// parallel runs every f at once and returns when all have ended.
func parallel(fs ...func()) {
	var wg sync.WaitGroup
	for _, f := range fs {
		wg.Add(1)
		go func() { defer wg.Done(); f() }()
	}
	wg.Wait()
}

// Load reads everything but the turns. The slow reads don't depend on each other (mail and task
// files, plans, /proc, the other projects), so they run at once and the first view waits for the
// slowest instead of their sum (T-4). It only starts kubectl: the Loops are the last ones listed
// (D228). Each goroutine writes only its own fields.
func (b *tuiBackend) Load() (ui.Snapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.reload()
	p := b.p
	_ = p.Manager.ApplyOverrides() // D137: a switch made by another process
	team := *p.Manager             // with tmux asked once per Load, not two or three times per agent (T-44)
	sessions := listSessions(p.Tmux)
	team.Tmux = sessions
	s := ui.Snapshot{Project: p.Config.Settings.Project, WatcherUp: sessions.HasSession(tmux.WatcherSession), ConfigErr: b.cfgErr}
	if s.Project == "" {
		s.Project = filepath.Base(p.Root)
	}
	now := b.d.Now()
	boxes := b.boxes()
	entries := make([][]mail.Entry, len(boxes))
	olders := make([]mail.Older, len(boxes))
	boxErrs := make([]error, len(boxes))
	var tasks []*task.Task
	var sts []agent.Status
	var tasksErr, plansErr, endpointsErr, statusErr error
	cx, coxErr := b.d.cox(p)
	if coxErr == nil {
		b.loops.refresh(cx, p.Config.Coxswain, b.d.Now)
	}
	checks := b.d // both list the machine's processes: once will do
	if checks.Procs != nil {
		checks.Procs = sync.OnceValues(checks.Procs)
	}
	reads := []func(){
		func() { tasks, tasksErr = b.tasks.List(p.Tasks) },
		func() { s.Plans, plansErr = b.plans.Scan() },
		func() {
			if b.problemsAt.IsZero() || now.Sub(b.problemsAt) >= doctorEvery {
				b.problems, b.problemsAt = p.problems(checks), now
			}
		},
		func() {
			if b.projectsAt.IsZero() || now.Sub(b.projectsAt) >= doctorEvery {
				b.projects, b.projectsAt = checks.projectRows(p.Home), now
			}
		},
		func() { s.Endpoints, endpointsErr = endpointRows(p, &team) },
		func() { sts, statusErr = team.Status() },
	}
	for i, box := range boxes {
		limit := b.mailLimit(box)
		reads = append(reads, func() { entries[i], olders[i], boxErrs[i] = b.mail.Recent(p.Store, box, limit) })
	}
	parallel(reads...)
	if coxErr == nil { // after the other reads: a quick list is in already
		s.Coxswain = p.Config.Coxswain.Context
		b.loops.fill(&s)
	}
	if tasksErr != nil {
		return s, tasksErr
	}
	s.Tasks = tasks
	s.AfterUnblock = p.afterUnblock(&s)
	if plansErr != nil {
		return s, plansErr
	}
	s.BurnAlert = p.Config.Settings.BurnAlert
	if h := p.Config.Settings.ContextHandoff; h != nil {
		s.ContextHandoff = *h
	}
	s.Personas = personaRows(p)
	s.Problems = slices.Clone(b.problems) // the appends below mustn't reach the cached findings
	s.Projects = b.projects
	var err error
	// D132: a damaged watcher state costs the nudge and alert columns, not the agent list.
	unreadMail := func(box string) ([]mail.Entry, error) {
		i := slices.Index(boxes, box)
		if boxErrs[i] != nil || olders[i].Unread > 0 { // some of it isn't among the entries
			return p.Store.List(box, true)
		}
		var out []mail.Entry
		for _, e := range entries[i] {
			if !e.Seen {
				out = append(out, e)
			}
		}
		return out, nil
	}
	if s.Nudges, err = b.nudgeRows(unreadMail); err != nil {
		s.Problems = append(s.Problems, "nudges not shown: "+err.Error())
	}
	if endpointsErr != nil {
		s.Problems = append(s.Problems, "endpoints not shown: "+endpointsErr.Error())
	}
	if s.Queue, err = queueRows(p, tasks); err != nil {
		s.Problems = append(s.Problems, "queue not shown: "+err.Error())
	}
	if ds, err := decisions.Stored(filepath.Join(p.Home, "state")); err != nil { // D198: no git or gh per refresh
		s.Problems = append(s.Problems, "decisions not shown: "+err.Error())
	} else {
		for _, d := range ds {
			s.Decisions = append(s.Decisions, ui.DecisionRow{Kind: d.Kind, Age: decisions.Age(now.Sub(d.Since)), Text: d.Text, Command: d.Command, Key: d.Key})
		}
	}
	if ls, err := p.lessonStore(b.d).List(); err != nil { // D203
		s.Problems = append(s.Problems, "lessons not shown: "+err.Error())
	} else {
		for _, l := range ls {
			s.Lessons = append(s.Lessons, ui.LessonRow{ID: l.ID, State: l.State, Target: l.Target, By: l.By, Age: decisions.Age(now.Sub(l.Created)), Summary: l.Summary})
		}
	}
	if statusErr != nil {
		return s, statusErr
	}
	alerts, err := watch.Alerts(p.watcherState())
	if err != nil && s.Nudges != nil {
		s.Problems = append(s.Problems, "alerts not shown: "+err.Error())
	}
	for _, st := range sts {
		r := ui.AgentRow{Name: st.Agent, Persona: st.Persona, State: string(st.State), ExitStatus: st.ExitStatus,
			Activity: st.Activity, Status: p.Manager.HookStatus(st.Agent), Task: currentTask(tasks, st.Agent)}
		if st.State == agent.Running {
			r.Alert = p.alertText(alerts, st.Agent, now)
		}
		if e, err := team.Effective(st.Agent); err == nil && st.State != agent.Orphan {
			r.Runtime, r.Model = runtimeText(e), e.Model
			if st.State == agent.Running {
				r.ContextWindow = contextWindow(e, p.Config.ContextWindows, p.Manager.PiHome)
			}
		}
		if recs, err := b.sessionsOf(p, st.Agent); err == nil && len(recs) > 0 { // D83
			r.Restarts, r.Started = len(recs)-1, recs[len(recs)-1].Started
		}
		s.Agents = append(s.Agents, r)
	}
	unread := map[string]int{} // of the older ones, then of all
	s.MailOlder = map[string]ui.OlderMail{}
	for i, box := range boxes {
		if boxErrs[i] != nil {
			return s, boxErrs[i]
		}
		if o := olders[i]; o.N > 0 {
			s.MailOlder[box] = ui.OlderMail{N: o.N, Unread: o.Unread}
			unread[box] = o.Unread
		}
	}
	var recent map[string]int
	s.Mail, recent = b.mailRows.of(boxes, entries)
	for box, n := range recent {
		unread[box] += n
	}
	for i := range s.Agents {
		s.Agents[i].Unread = unread[s.Agents[i].Name]
	}
	for i := range s.Agents { // D108: a remote agent's status comes from its Loops
		if a := &s.Agents[i]; a.State == string(agent.Remote) {
			a.Runtime, a.Model, a.Status = "coxswain", "", "?"
			if o, _ := p.Manager.HarnessOverride(a.Name); o != nil { // D137
				a.Runtime = "coxswain (switched)"
			}
			switch {
			case s.LoopsLoading:
				a.Status = "…"
			case s.Coxswain != "" && s.LoopsErr == "":
				a.Status = coxswain.AgentStatus(s.Loops, a.Name, owns(s.Tasks, a.Name))
			}
		}
	}
	return s, nil
}

// mailRows are the mailboxes' messages as the UI shows them, made again only for other entries (T-44).
type mailRows struct {
	mu      sync.Mutex // loads can overlap
	boxes   []string
	entries [][]mail.Entry
	rows    []ui.MailRow
	unread  map[string]int
}

// of returns the rows of boxes, whose messages are entries, and how many of them are unread by box.
// Callers share both and mustn't change them.
func (r *mailRows) of(boxes []string, entries [][]mail.Entry) ([]ui.MailRow, map[string]int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	// The Lister returns the same entries while a mailbox is unchanged.
	if slices.Equal(boxes, r.boxes) && slices.EqualFunc(entries, r.entries, func(a, b []mail.Entry) bool {
		return len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0])
	}) {
		return r.rows, r.unread
	}
	n := 0
	for _, es := range entries {
		n += len(es)
	}
	r.boxes, r.entries, r.rows, r.unread = boxes, entries, make([]ui.MailRow, 0, n), map[string]int{}
	for i, box := range boxes {
		for _, e := range entries[i] {
			m := e.Message
			root := m.ID
			if len(m.References) > 0 {
				root = m.References[0]
			}
			r.rows = append(r.rows, ui.MailRow{Box: box, ID: m.ID, Root: root, From: m.From, To: m.To, Subject: m.Subject,
				Kind: m.Kind, Task: m.Task, Date: m.Date, Seen: e.Seen, Flagged: e.Flagged})
			if !e.Seen {
				r.unread[box]++
			}
		}
	}
	return r.rows, r.unread
}

// currentTask is the open task the agent owns that changed most recently.
func currentTask(ts []*task.Task, owner string) string {
	var best *task.Task
	for _, t := range ts {
		if t.Owner == owner && t.Open() && (best == nil || !t.Updated.Before(best.Updated)) {
			best = t
		}
	}
	if best == nil {
		return ""
	}
	return best.ID
}

func (b *tuiBackend) Capture(name string, lines int) (string, error) {
	s, err := runningSession(b.p, name)
	if err != nil {
		return "", err
	}
	return b.p.Tmux.Capture(s, lines, true)
}

func (b *tuiBackend) Prompt(name, text string) error {
	s, err := runningSession(b.p, name)
	if err != nil {
		return err
	}
	if err := b.p.Tmux.SendText(s, text); err != nil {
		return err
	}
	quiet := b.d
	quiet.Stderr = nil // the TUI owns the screen
	b.p.logPrompt(quiet, name, text)
	return nil
}

func (b *tuiBackend) Kill(name string) error {
	if _, ok := b.p.Config.Agent(name); !ok {
		return fmt.Errorf("no agent %q in config", name)
	}
	return b.p.Manager.Stop(name)
}

// Restart is kill then spawn (D23); a stopped agent is just started.
func (b *tuiBackend) Restart(name string) error { return b.p.Manager.Restart(name) }

// Start starts a stopped agent (D148); Spawn refuses one that's running.
func (b *tuiBackend) Start(name string) error { return b.p.Manager.Spawn(name) }

func (b *tuiBackend) SetHarness(name, harness string, handoff bool) (string, error) {
	o, err := parseHarness(harness)
	if err != nil {
		return "", err
	}
	return switchHarness(b.d, b.p, name, o, handoff)
}

func (b *tuiBackend) SaveHarness(name string) (string, error) {
	return saveHarness(b.d, b.p, name)
}

func (b *tuiBackend) Attach(name string) (*exec.Cmd, error) {
	argv, err := attachArgv(b.d, b.p, name)
	if err != nil {
		return nil, err
	}
	return exec.Command(argv[0], argv[1:]...), nil
}

func (b *tuiBackend) Describe(kind, id string) (string, error) {
	var w bytes.Buffer
	switch kind {
	case "agent":
		return b.describeAgent(id)
	case "task":
		t, err := b.p.Tasks.Get(id)
		if err != nil {
			return "", err
		}
		showTask(&w, b.p, t)
	case "mail":
		box, ref, ok := strings.Cut(id, "/")
		if !ok {
			return "", fmt.Errorf("mail %q: want <box>/<id>", id)
		}
		e, err := b.p.Store.Get(box, ref)
		if err != nil {
			return "", fmt.Errorf("mail %s: %w", id, err)
		}
		fmt.Fprintf(&w, "Mailbox: %s\nPath: %s\nSeen: %v\nReplied: %v\nFlagged: %v\nHops: %d\n",
			box, e.Path(), e.Seen, e.Replied, e.Flagged, e.Message.Hops)
		if e.Message.InReplyTo != "" {
			fmt.Fprintf(&w, "In-Reply-To: %s\n", e.Message.InReplyTo)
		}
		w.WriteString("\n")
		printMessage(&w, e.Message)
	default:
		return "", fmt.Errorf("cannot describe %q", kind)
	}
	return w.String(), nil
}

func (b *tuiBackend) describeAgent(name string) (string, error) {
	a, ok := b.p.Config.Agent(name)
	if !ok {
		return "", fmt.Errorf("no agent %q in config", name)
	}
	var w bytes.Buffer
	ps := a.Persona
	fmt.Fprintf(&w, "Name: %s\nPersona: %s\nDescription: %s\n", a.Name, ps.Name, ps.Description)
	if e, err := b.p.Manager.Effective(name); err != nil {
		fmt.Fprintf(&w, "Runtime: none (%v)\n", err)
	} else {
		fmt.Fprintf(&w, "Runtime: %s\n", runtimeText(e))
		for _, sk := range e.Skipped {
			fmt.Fprintf(&w, "Skipped: %s (%s)\n", sk.Runtime, sk.Reason)
		}
		fmt.Fprintf(&w, "Model: %s\nMCP: %s\nTools: %s\n", dash(e.Model), mcpText(e), toolsText(e))
	}
	fmt.Fprintf(&w, "Workspace: %s\n", dash(ps.Workspace))
	fmt.Fprintf(&w, "Capabilities: %s\nWrites: %s\nAllow from: %s\n",
		dash(strings.Join(ps.Capabilities, ", ")), dash(strings.Join(ps.Writes, ", ")), dash(strings.Join(ps.Mail.AllowFrom, ", ")))
	sts, err := b.p.Manager.Status()
	if err != nil {
		return "", err
	}
	for _, st := range sts {
		if st.Agent == name {
			fmt.Fprintf(&w, "State: %s\n", st.State)
			if st.State == agent.Exited {
				fmt.Fprintf(&w, "Exit status: %d\n", st.ExitStatus)
			}
			if st.State != agent.Stopped {
				fmt.Fprintf(&w, "Status: %s\nLast activity: %s\n", dash(b.p.Manager.HookStatus(name)), st.Activity.Format(time.RFC3339))
			}
		}
	}
	all, err := b.p.Store.List(name, false)
	if err != nil {
		return "", err
	}
	unread, _ := b.p.Store.List(name, true)
	fmt.Fprintf(&w, "Mail: %d (%d unread)\n", len(all), len(unread))
	ts, err := b.p.Tasks.List()
	if err != nil {
		return "", err
	}
	var owned, reviewing []string
	for _, t := range ts {
		if !t.Open() {
			continue
		}
		if t.Owner == name {
			owned = append(owned, t.ID+" ("+t.StateWord()+")")
		}
		if t.Reviewer == name {
			reviewing = append(reviewing, t.ID+" ("+t.StateWord()+")")
		}
	}
	fmt.Fprintf(&w, "Tasks: %s\nReviewing: %s\n", dash(strings.Join(owned, ", ")), dash(strings.Join(reviewing, ", ")))
	return w.String(), nil
}

// Open returns a message; only the human's own mail is marked read (D26).
func (b *tuiBackend) Open(box, id string) (string, error) {
	get := b.p.Store.Get
	if box == mail.Human {
		get = b.p.Store.Read
	}
	e, err := get(box, id)
	if err != nil {
		return "", err
	}
	var w bytes.Buffer
	printMessage(&w, e.Message)
	return w.String(), nil
}

// Send sends mail from the human, with the same addressing and policy as aw mail send (D35).
func (b *tuiBackend) Send(m ui.Outgoing) error {
	_, err := b.p.Store.Send(&mail.Message{From: mail.Human, To: m.To, Subject: m.Subject, Kind: m.Kind,
		Task: m.Task, Body: m.Body})
	return err
}

// Reply replies from the human's mailbox only: the store replies as the mailbox's owner (D36).
func (b *tuiBackend) Reply(box, id, kind, body string) error {
	if box != mail.Human {
		return fmt.Errorf("reply only from your own mailbox (human), not %s", box)
	}
	_, err := b.p.Store.Reply(mail.Human, id, mail.Message{Kind: kind, Body: body})
	return err
}

func (b *tuiBackend) Assign(id, owner, reviewer string) error {
	_, err := assignTask(b.p, mail.Human, id, owner, reviewer)
	return err
}

func (b *tuiBackend) Block(id, note string) error {
	_, err := b.p.Tasks.Block(mail.Human, id, note)
	return err
}

// Diff is the task branch's change against the integration branch (D37).
func (b *tuiBackend) Diff(id string) (string, error) {
	t, err := b.p.Tasks.Get(id)
	if err != nil {
		return "", err
	}
	if t.Branch == "" {
		return "", fmt.Errorf("%s has no branch (it gets one when its owner starts it)", id)
	}
	return workspace.Diff(b.p.Root, b.p.Config.Settings.IntegrationBranch, t.Branch)
}

// SetSeen, SetFlagged and Delete are explicit operator actions, allowed in any mailbox (D41).
func (b *tuiBackend) SetSeen(box, id string, seen bool) error {
	_, err := b.p.Store.SetFlag(box, id, 'S', seen)
	return err
}

func (b *tuiBackend) SetFlagged(box, id string, on bool) error {
	_, err := b.p.Store.SetFlag(box, id, 'F', on)
	return err
}

func (b *tuiBackend) Delete(box, id string) error { return b.p.Store.Delete(box, id) }

// Thread is box's view of the conversation, or with box "" all of it (D42).
func (b *tuiBackend) Thread(box, id string) (string, error) {
	boxes := []string{box}
	if box == "" {
		boxes = b.boxes()
	}
	es, err := b.p.Store.Conversation(boxes, id)
	if err != nil {
		return "", fmt.Errorf("thread %s: %w", id, err)
	}
	var w bytes.Buffer
	for i, e := range es {
		if i > 0 {
			w.WriteString("\n")
		}
		m := e.Message
		fmt.Fprintf(&w, "── %s  %s → %s: %s\n", m.Date.Local().Format("2006-01-02 15:04"), m.From, strings.Join(m.To, ", "), m.Subject)
		w.WriteString(strings.TrimRight(m.Body, "\n") + "\n")
	}
	return w.String(), nil
}

// uiOptions is [ui] as the TUI takes it.
func uiOptions(u config.UI) (ui.Options, error) {
	window, err := time.ParseDuration(u.ActivityWindow)
	if err != nil {
		return ui.Options{}, fmt.Errorf("[ui] activity_window: %w", err)
	}
	colors := string(u.ColorProfile)
	if colors == "auto" {
		colors = ""
	}
	return ui.Options{Refresh: time.Duration(u.RefreshMS) * time.Millisecond, Spin: 100 * time.Millisecond, Version: version.Get().Version,
		DefaultView: u.DefaultView, Favorites: u.Favorites, Headless: u.Headless, Logoless: u.Logoless, Crumbsless: u.Crumbsless,
		Colors: colors, Activity: u.Activity, ActivityWindow: window, ActivityBurn: u.ActivityScale == "burn",
		TaskList: u.TaskList}, nil
}

func tuiCmd(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "tui",
		Short: "Open the k9s-style terminal UI",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			b, err := newTUIBackend(d)
			if err != nil {
				return err
			}
			defer b.saveUsage()
			u := b.p.Config.UI
			if u.DefaultView != "" && !ui.ValidView(u.DefaultView) {
				return fmt.Errorf("[ui] default_view: %q is not a view", u.DefaultView)
			}
			userConfig := d.Getenv("XDG_CONFIG_HOME")
			if userConfig == "" && d.Getenv("HOME") != "" {
				userConfig = filepath.Join(d.Getenv("HOME"), ".config")
			}
			skin, err := ui.LoadSkin(b.p.Home, userConfig)
			if err != nil {
				return err
			}
			defer ui.ApplySkin(skin)()
			defer ui.SetColorProfile(ui.ColorProfile(string(u.ColorProfile), d.Getenv))()
			o, err := uiOptions(u)
			if err != nil {
				return err
			}
			o.Now = d.Now
			m := ui.New(b, o)
			if d.RunTUI != nil {
				return d.RunTUI(m)
			}
			_, err = tea.NewProgram(m, tea.WithAltScreen()).Run()
			return err
		},
	}
}

func (b *tuiBackend) PlanTask(name, id string) error {
	_, err := planTask(b.p, mail.Human, name, id)
	return err
}

// PlanFile reads a plan by its path relative to the project root; only listed plans are read.
func (b *tuiBackend) PlanFile(rel string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ps, err := b.plans.Scan()
	if err != nil {
		return "", err
	}
	for _, pl := range ps {
		if pl.Path == rel {
			raw, err := os.ReadFile(filepath.Join(b.p.Root, filepath.FromSlash(rel)))
			return string(raw), err
		}
	}
	return "", fmt.Errorf("no plan %s", rel)
}

// personaRows are every persona the project knows, by name (D79).
func personaRows(p *project) []ui.PersonaRow {
	var out []ui.PersonaRow
	for _, name := range sortedPersonaNames(p) {
		ps := p.Personas[name]
		r := ui.PersonaRow{Name: ps.Name, Runtime: ps.Runtime, Model: ps.Model, Workspace: ps.Workspace, Caps: ps.Capabilities}
		if len(ps.Harnesses) > 0 {
			r.Runtime, r.Model = ps.Harnesses[0].Runtime, ps.Harnesses[0].Model
		}
		out = append(out, r)
	}
	return out
}

func sortedPersonaNames(p *project) []string {
	var out []string
	for n := range p.Personas {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// nudgeRows are each agent's unread mail split by whether the watcher has told it (D82),
// and the last line aw typed into it. unreadMail lists a mailbox's unread mail.
func (b *tuiBackend) nudgeRows(unreadMail func(box string) ([]mail.Entry, error)) ([]ui.NudgeRow, error) {
	p := b.p
	told, err := watch.Nudged(p.watcherState())
	if err != nil {
		return nil, err
	}
	wakes, err := b.wakesOf(p)
	if err != nil {
		return nil, err
	}
	last := map[string]usage.Wake{}
	for _, w := range wakes {
		if w.Kind != usage.Heartbeat && w.Kind != usage.Enter { // D249: it didn't wake the agent to anything
			last[w.Agent] = w
		}
	}
	var out []ui.NudgeRow
	for _, a := range p.Config.Agents {
		unread, err := unreadMail(a.Name)
		if err != nil {
			return nil, err
		}
		was := map[string]bool{}
		for _, id := range told[a.Name] {
			was[id] = true
		}
		r := ui.NudgeRow{Agent: a.Name}
		for _, e := range unread {
			if was[e.Message.ID] {
				r.Told++
			} else {
				r.Queued++
			}
		}
		if w, ok := last[a.Name]; ok {
			r.LastWake, r.LastWakeAt = w.Label(), w.At
		}
		out = append(out, r)
	}
	return out, nil
}

// Edit returns the user's editor on a persona's file or aw.toml (D88). A built-in persona is
// first copied, unchanged, to .aw/personas/<name>.md; an existing file is never overwritten.
func (b *tuiBackend) Edit(kind, name string) (*exec.Cmd, error) {
	p := b.p
	var path string
	switch kind {
	case "config":
		path = filepath.Join(p.Home, configFile)
	case "persona":
		if p.Personas[name] == nil {
			return nil, fmt.Errorf("no persona %q", name)
		}
		var err error
		if path, err = personaFile(p.Home, name); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("can't edit %q", kind)
	}
	editor := b.d.Getenv("VISUAL")
	if editor == "" {
		editor = b.d.Getenv("EDITOR")
	}
	if editor == "" {
		editor = "vi"
	}
	argv := append(strings.Fields(editor), path)
	return exec.Command(argv[0], argv[1:]...), nil
}

// personaFile finds the project's file for a persona, copying the built-in there if it has none.
func personaFile(home, name string) (string, error) {
	dir := filepath.Join(home, "personas")
	files, _ := filepath.Glob(filepath.Join(dir, "*.md"))
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			return "", err
		}
		if ps, err := persona.Parse(raw); err == nil && ps.Name == name {
			return f, nil
		}
	}
	raw, err := fs.ReadFile(persona.BuiltinFiles(), name+".md")
	if err != nil {
		return "", fmt.Errorf("persona %s has no file to edit", name)
	}
	path := filepath.Join(dir, name+".md")
	if _, err := os.Stat(path); err == nil {
		return "", fmt.Errorf("%s exists but doesn't define persona %s", path, name)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return path, os.WriteFile(path, raw, 0o644)
}

// Loop runs kubectl-cox <verb> <name> <rest...> for one Loop (D99).
func (b *tuiBackend) Loop(ns, name string, args ...string) (string, error) {
	cx, err := b.d.cox(b.p)
	if err != nil {
		return "", err
	}
	if err := coxswain.ValidName(name); err != nil {
		return "", err
	}
	if err := coxswain.ValidName(ns); err != nil {
		return "", err
	}
	if len(args) == 0 {
		return "", fmt.Errorf("no kubectl-cox command")
	}
	out, err := cx.Cox(ns, append([]string{args[0], name}, args[1:]...)...)
	return string(out), err
}

// endpointRows groups the running agents by endpoint (D152), with who is busy and whose nudge
// the watcher is holding back.
func endpointRows(p *project, team *agent.Manager) ([]ui.EndpointRow, error) {
	eps, err := team.Endpoints()
	if err != nil {
		return nil, err
	}
	held, err := watch.Held(p.watcherState())
	if err != nil {
		return nil, err
	}
	by := map[string]*ui.EndpointRow{}
	for _, name := range slices.Sorted(maps.Keys(eps)) {
		ep := eps[name]
		r := by[ep.Name]
		if r == nil {
			r = &ui.EndpointRow{Name: ep.Name, Slots: ep.Slots, Local: ep.Local, Held: map[string]string{}}
			by[ep.Name] = r
		}
		r.Agents = append(r.Agents, name)
		if p.Manager.HookStatus(name) == "busy" {
			r.Busy = append(r.Busy, name)
		}
		if why := held[name]; why != "" {
			r.Held[name] = why
		}
	}
	var out []ui.EndpointRow
	for _, n := range slices.Sorted(maps.Keys(by)) {
		out = append(out, *by[n])
	}
	return out, nil
}
