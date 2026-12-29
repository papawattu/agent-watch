package ui

import (
	"cmp"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"agent-watch/internal/task"
	"agent-watch/internal/usage"
	"agent-watch/internal/version"
)

// Options configure the App.
type Options struct {
	Now     func() time.Time
	Refresh time.Duration // 0: no automatic refresh (tests send tickMsg themselves)
	Spin    time.Duration // D149: the spinner's frame time while an action runs; 0: no spinner
	Version string
	// [ui] in aw.toml (D86).
	DefaultView                    string   // a : command; "" = agents
	Favorites                      []string // agents for the number keys 2-9 (D87)
	Headless, Logoless, Crumbsless bool
	Colors                         string // the colour profile, shown when [ui] color_profile sets one (D220)
	// Activity is where :agents shows it: auto ("" too), column, panel or off (D224).
	Activity string
	// ActivityWindow is how far back ACTIVITY on :agents goes, 0 = 1h; ActivityBurn makes a full bar
	// burn_alert instead of the team's peak (D222).
	ActivityWindow time.Duration
	ActivityBurn   bool
	// TaskList is the list of tasks under :agents, auto ("" too) or off (D237).
	TaskList string
}

// view is one screen on the stack: a table or a text view.
type view interface {
	title() string
	crumb() string
	hints() []hint
	handle(a *App, k tea.KeyMsg) (tea.Cmd, bool)
	refresh(a *App) tea.Cmd
	body(a *App, w, h int) []string
}

type mode int

const (
	normal mode = iota
	command
	filtering
	prompting
	confirming
	searching
	composing
	unblocking
)

// prompt is the one-line input behind p, a and b (D40).
type prompt struct {
	label      string
	allowEmpty bool
	run        func(text string) tea.Cmd
	// D147: what the line may be, offered in a list like :'s; title heads it. The list shows
	// every choice while the line is as prefilled, then those containing what's typed.
	choices []suggestion
	title   string
	initial string
}

const flashFor = 5 * time.Second

// App is the Bubble Tea model.
type App struct {
	b    Backend
	opts Options
	w, h int
	snap Snapshot

	stack []view
	mode  mode
	input []rune

	prompt   prompt
	form     *form
	blocked  *blockedDialog // in mode unblocking (D244)
	question string
	action   func() error
	done     string
	onYes    func() // runs on the UI goroutine when the question is answered yes (D84)
	// yesCmd and noCmd make the question a choice (D136): y and n each run one; esc and enter
	// cancel. yesLabel and noLabel name them.
	yesCmd, noCmd     tea.Cmd
	yesLabel, noLabel string
	// doing is shown on the crumbs line from y until the action reports (D121); doingNext is
	// what the pending question will show, "" for its own wording.
	doing, doingNext string
	spinning         bool // D149: a spinner tick is pending
	spin             int  // the spinner's frame
	sel              int  // the highlighted : suggestion (D93)
	selMoved         bool // the user chose one with the arrows

	flash    string
	flashBad bool
	flashAt  time.Time

	gen int // bumped by each project switch (D134)

	// The snapshot comes in two stages (T-4): Load's, which is fast, then the turns, whose first
	// read parses every transcript. loaded and turnsIn say which stages this project has had;
	// turnsBusy is set while a read is under way, so refreshes don't pile up behind a slow one.
	loaded, turnsIn, turnsBusy bool
	loads                      int // loads under way; a refresh waits for them to end
	// loopsWait is set while a wait for the list of Loops runs (D228).
	loopsWait bool

	today *today // see usedToday; nil when the turns are new
	// frame is what View drew last, and drawn says that nothing has changed since. A refresh brings
	// three messages, and on an idle team only the load has something to show: after the others View
	// returns frame once, as same says (T-44).
	frame       string
	drawn, same bool
}

type tickMsg struct{}

// spinMsg turns the spinner by a frame while an action is under way (D149).
type spinMsg struct{}

var spinFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

func (a *App) spinTick() tea.Cmd {
	return tea.Tick(a.opts.Spin, func(time.Time) tea.Msg { return spinMsg{} })
}

type loadedMsg struct {
	snap Snapshot
	err  error
	gen  int // the project generation it was loaded in; a load from before a switch is dropped
}

// turnsMsg is the snapshot's second stage: the turns read from the transcripts (T-4).
type turnsMsg struct {
	turns []usage.Turn
	err   error
	gen   int // as loadedMsg's
}

// loopsMsg says that the list of Loops a load left under way has ended (D228).
type loopsMsg struct {
	gen int // as loadedMsg's
}

// switchedMsg reports a project switch (D134), with the new project's first snapshot, so the
// screen never shows an empty in-between state.
type switchedMsg struct {
	name    string
	snap    Snapshot
	err     error // the switch failed: nothing changed
	loadErr error // the switch happened, but its first load failed
}

// attachedMsg comes back when an agent's session or the terminal is left.
type attachedMsg struct {
	what string // for the error; "" = attach
	err  error
}

// editedMsg comes back when the editor exits (D88).
type editedMsg struct {
	what string
	err  error
}

// actionMsg reports a finished prompt, kill or restart.
type actionMsg struct {
	done string
	err  error
}

var globalKeys = []hint{
	{":", "Command"}, {"/", "Filter"}, {"esc", "Back"}, {"?", "Help"},
	{"j/k", "Down/Up"}, {"g/G", "Top/Bottom"}, {"pgup/pgdn", "Page"}, {"tab", "Agents/Loops"}, {"!", "Terminal (ctrl-q or exit comes back)"}, {"ctrl+r", "Refresh"}, {"ctrl+c", "Quit"},
}

func New(b Backend, o Options) *App {
	if o.Now == nil {
		o.Now = time.Now
	}
	a := &App{b: b, opts: o, w: 80, h: 24}
	a.stack = []view{newTable(agentsRes, "", "")}
	if o.DefaultView != "" && o.DefaultView != "agents" && ValidView(o.DefaultView) {
		a.run(o.DefaultView) // D86
	}
	return a
}

func (a *App) now() time.Time { return a.opts.Now() }

func (a *App) Init() tea.Cmd { return a.tick() }

func (a *App) tick() tea.Cmd {
	var cmds []tea.Cmd
	if a.loads == 0 { // a load slower than the refresh time would queue up behind itself
		cmds = append(cmds, a.load())
	}
	if a.opts.Refresh > 0 {
		cmds = append(cmds, tea.Tick(a.opts.Refresh, func(time.Time) tea.Msg { return tickMsg{} }))
	}
	return tea.Batch(cmds...)
}

// load reads a snapshot off the UI goroutine (D24).
func (a *App) load() tea.Cmd {
	gen := a.gen
	a.loads++
	return func() tea.Msg {
		s, err := a.b.Load()
		return loadedMsg{snap: s, err: err, gen: gen}
	}
}

// loadTurns reads the transcripts off the UI goroutine, unless a read is still under way. It
// follows a load rather than running beside it, so the first view doesn't compete with the parse.
func (a *App) loadTurns() tea.Cmd {
	if a.turnsBusy {
		return nil
	}
	a.turnsBusy = true
	gen := a.gen
	return func() tea.Msg {
		ts, err := a.b.Turns()
		return turnsMsg{turns: ts, err: err, gen: gen}
	}
}

// awaitLoops waits off the UI goroutine for the list of Loops the last load left under way, if any,
// and then loads again: Load never waits for kubectl (D228).
func (a *App) awaitLoops() tea.Cmd {
	if !a.snap.LoopsBusy || a.loopsWait {
		return nil
	}
	a.loopsWait = true
	gen := a.gen
	return func() tea.Msg {
		a.b.AwaitLoops()
		return loopsMsg{gen: gen}
	}
}

// recomputeTop rebuilds the table on screen from the snapshot. Those below it on the stack are
// rebuilt when they show again (esc), not on every refresh (D218).
func (a *App) recomputeTop() {
	if t, ok := a.top().(*tableView); ok {
		t.recompute(a)
	}
}

func (a *App) top() view { return a.stack[len(a.stack)-1] }

// selected is the key of the row under the cursor in the top view ("" if none).
func (a *App) selected() string {
	if t, ok := a.top().(*tableView); ok {
		if r, ok := t.current(); ok {
			return r.key
		}
	}
	return ""
}

func (a *App) push(v view) tea.Cmd {
	a.stack = append(a.stack, v)
	return a.enter(v)
}

// reset replaces the whole stack (D27).
func (a *App) reset(v view) tea.Cmd {
	a.stack = []view{v}
	return a.enter(v)
}

func (a *App) enter(v view) tea.Cmd {
	switch v := v.(type) {
	case *tableView:
		v.recompute(a)
	case *textView:
		return v.fetch(a)
	}
	return nil
}

func (a *App) setFlash(s string, bad bool) {
	a.flash, a.flashBad, a.flashAt = s, bad, a.now()
}
func (a *App) flashError(s string) { a.setFlash(s, true) }

func (a *App) taskByID(id string) *task.Task {
	for _, t := range a.snap.Tasks {
		if t.ID == id {
			return t
		}
	}
	return nil
}

func (a *App) attach(agent string) tea.Cmd {
	c, err := a.b.Attach(agent)
	if err != nil {
		a.flashError(err.Error())
		return nil
	}
	return tea.ExecProcess(c, func(err error) tea.Msg { return attachedMsg{err: err} })
}

// terminal opens the human's shell in place of the TUI (D247).
func (a *App) terminal() tea.Cmd {
	c, err := a.b.Terminal()
	if err != nil {
		a.flashError(err.Error())
		return nil
	}
	return tea.ExecProcess(c, func(err error) tea.Msg { return attachedMsg{what: "terminal", err: err} })
}

// edit runs the editor on a persona or the config and reloads after (D88).
func (a *App) edit(kind, name, what string) tea.Cmd {
	c, err := a.b.Edit(kind, name)
	if err != nil {
		a.flashError(err.Error())
		return nil
	}
	return tea.ExecProcess(c, func(err error) tea.Msg { return editedMsg{what: what, err: err} })
}

func (a *App) startPrompt(p prompt) {
	a.mode, a.prompt, a.input, a.sel, a.selMoved = prompting, p, nil, 0, false
}

// harnessPrompt asks for the runtime and model to switch an agent to, prefilled with what it
// runs on now (D135). Empty puts it back on its persona's harnesses.
func (a *App) harnessPrompt(ag AgentRow) {
	name := ag.Name
	set := func(text string, handoff bool) tea.Cmd {
		return func() tea.Msg {
			done, err := a.b.SetHarness(name, text, handoff)
			return actionMsg{done: done, err: err}
		}
	}
	a.startPrompt(prompt{label: "harness " + name + " (runtime [model], or coxswain; empty = persona's)>", allowEmpty: true,
		run: func(text string) tea.Cmd {
			if ag.State != "running" { // nothing to hand off
				a.doing = "switching " + name
				return set(text, false)
			}
			// D136: a running agent can write a hand-off first.
			a.choose("Ask "+name+" for a hand-off before switching?",
				"Hand off first", set(text, true), "Switch now", set(text, false))
			return nil
		}})
	cur := harnessOf(ag)
	a.prompt.choices, a.prompt.title, a.prompt.initial = a.harnessChoices(name, cur), "Harnesses in use", cur
	a.input = []rune(cur)
}

// harnessOf is what an agent runs on, as aw harness takes it: "runtime [model]", or coxswain.
func harnessOf(ag AgentRow) string {
	if ag.State == "remote" {
		return "coxswain" // D137: its harness is the Loop's; edit to switch it back
	}
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(ag.Runtime, " (switched)"), " (fallback)") + " " + ag.Model)
}

// harnessChoices are the harnesses the team's other agents run on now, most used first, each
// with who uses it (D147): switching an agent is mostly moving it to one of those.
func (a *App) harnessChoices(except, current string) []suggestion {
	users := map[string][]string{}
	var order []string
	for _, ag := range a.snap.Agents {
		h := harnessOf(ag)
		if ag.Name == except || h == current || h == "" || h == "-" || strings.HasPrefix(h, "-") || ag.Runtime == "" {
			continue
		}
		if _, ok := users[h]; !ok {
			order = append(order, h)
		}
		users[h] = append(users[h], ag.Name)
	}
	sort.SliceStable(order, func(i, j int) bool { return len(users[order[i]]) > len(users[order[j]]) })
	out := make([]suggestion, 0, len(order))
	for _, h := range order {
		who := users[h]
		help := strings.Join(who[:min(len(who), 3)], ", ")
		if len(who) > 3 {
			help += fmt.Sprintf(" +%d", len(who)-3)
		}
		out = append(out, suggestion{name: h, help: help})
	}
	return out
}

// act runs a backend action off the UI goroutine and flashes done or the error (D24).
func act(done string, f func() error) tea.Cmd {
	return func() tea.Msg { return actionMsg{done: done, err: f()} }
}

func (a *App) ask(question string, action func() error, done string) {
	a.mode, a.question, a.action, a.done, a.onYes, a.doingNext = confirming, question, action, done, nil, ""
	a.yesCmd, a.noCmd = nil, nil
}

// choose asks a question whose y and n each do something; esc and enter do neither (D136).
func (a *App) choose(question, yesLabel string, yes tea.Cmd, noLabel string, no tea.Cmd) {
	a.mode, a.question, a.onYes = confirming, question, nil
	a.yesCmd, a.yesLabel, a.noCmd, a.noLabel = yes, yesLabel, no, noLabel
}

// Update runs update, and keeps a spinner turning for as long as an action is under way (D149).
func (a *App) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if _, ok := msg.(spinMsg); ok {
		if a.doing == "" {
			a.spinning = false
			return a, nil
		}
		a.same = false
		a.spin++
		return a, a.spinTick()
	}
	m, cmd := a.update(msg)
	if a.doing != "" && !a.spinning && a.opts.Spin > 0 {
		a.spinning = true
		cmd = tea.Batch(cmd, a.spinTick())
	}
	return m, cmd
}

func (a *App) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	drawn := a.drawn
	a.drawn, a.same = false, false
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		a.w, a.h = m.Width, m.Height
	case tickMsg:
		if drawn && a.loads == 0 { // the load it starts draws what the time changes
			a.drawn, a.same = true, true
		}
		return a, a.tick()
	case loadedMsg:
		if m.gen != a.gen {
			return a, nil // loaded from the project before a switch
		}
		a.loads = max(a.loads-1, 0)
		if m.err != nil {
			a.flashError("load: " + m.err.Error())
			return a, nil
		}
		m.snap.Turns = a.snap.Turns // the last ones read stay until newer ones land
		a.snap, a.loaded = m.snap, true
		a.recomputeTop()
		return a, tea.Batch(a.top().refresh(a), a.loadTurns(), a.awaitLoops())
	case loopsMsg:
		if m.gen != a.gen {
			return a, nil // of the project before a switch
		}
		a.loopsWait = false
		return a, a.load()
	case turnsMsg:
		if m.gen != a.gen {
			return a, nil // read from the project before a switch
		}
		a.turnsBusy = false
		if m.err != nil {
			a.flashError("usage: " + m.err.Error())
			return a, nil
		}
		if a.turnsIn && sameTurns(m.turns, a.snap.Turns) {
			a.drawn, a.same = drawn, drawn // the load just before it drew them
			return a, nil
		}
		a.snap.Turns, a.turnsIn, a.today = m.turns, true, nil
		if t, ok := a.top().(*tableView); !ok || !t.res.noTurns { // D218
			a.recomputeTop()
		}
	case textMsg:
		m.v.set(m.text, m.err)
		if m.v.after != nil && m.err == nil {
			return a, m.v.after(a)
		}
	case reasonMsg:
		if m.text != "" {
			m.d.why = m.text
		}
	case formMsg:
		if a.form == nil {
			return a, nil
		}
		if m.err != nil {
			a.form.sending = false
			a.flashError(m.err.Error())
			return a, nil
		}
		a.mode, a.form = normal, nil
		a.setFlash(m.done, false)
		return a, a.load()
	case switchedMsg:
		a.doing = ""
		if m.err != nil {
			a.flashError("switch: " + m.err.Error())
			return a, nil
		}
		a.gen++
		a.snap, a.today = m.snap, nil
		a.loaded, a.turnsIn, a.turnsBusy, a.loads, a.loopsWait = m.loadErr == nil, false, false, 0, false
		if m.loadErr != nil {
			a.flashError("switched to " + m.name + ", but loading it failed: " + m.loadErr.Error())
		} else {
			a.setFlash("switched to "+m.name, false)
		}
		return a, tea.Batch(a.reset(newTable(agentsRes, "", "")), a.loadTurns(), a.awaitLoops())
	case actionMsg:
		a.doing = ""
		if m.err != nil {
			a.flashError(m.err.Error())
		} else {
			a.setFlash(m.done, false)
		}
		return a, a.load()
	case attachedMsg:
		if m.err != nil {
			a.flashError(cmp.Or(m.what, "attach") + ": " + m.err.Error())
		}
		return a, a.load()
	case editedMsg:
		if m.err != nil {
			a.flashError("edit: " + m.err.Error())
		} else {
			a.setFlash("edited "+m.what+": restart the agents it affects (r) to apply", false)
		}
		return a, a.load()
	case tea.KeyMsg:
		if m.Type == tea.KeyCtrlC {
			return a, tea.Quit
		}
		if m.Type == tea.KeyRunes && len(m.Runes) > 1 && !m.Paste && a.mode == normal {
			// A burst (tmux send-keys, a fast terminal) is several keys: replay them one at a time,
			// so ":tasks" opens command mode and types "tasks".
			var cmds []tea.Cmd
			for _, r := range m.Runes {
				_, c := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
				cmds = append(cmds, c)
			}
			return a, tea.Batch(cmds...)
		}
		return a, a.keyMsg(m)
	}
	return a, nil
}

func (a *App) keyMsg(k tea.KeyMsg) tea.Cmd {
	switch a.mode {
	case command, filtering, prompting, searching:
		return a.typing(k)
	case composing:
		return a.formKey(k)
	case unblocking:
		return a.blockedKey(k)
	case confirming:
		if a.yesCmd != nil {
			var run tea.Cmd
			switch k.String() {
			case "y", "Y":
				run, a.doing = a.yesCmd, strings.ToLower(a.yesLabel)+"…"
			case "n", "N":
				run, a.doing = a.noCmd, strings.ToLower(a.noLabel)+"…"
			case "esc", "enter":
			default:
				return nil
			}
			a.mode, a.yesCmd, a.noCmd = normal, nil, nil
			return run
		}
		switch k.String() {
		case "y", "Y":
			a.mode = normal
			action, done := a.action, a.done
			a.doing = a.doingNext
			if a.doing == "" {
				a.doing = strings.TrimSuffix(a.question, "?") + "…"
			}
			if a.onYes != nil {
				a.onYes()
				a.onYes = nil
			}
			return func() tea.Msg { return actionMsg{done: done, err: action()} }
		case "n", "N", "esc", "enter":
			a.mode = normal
		}
		return nil
	}
	switch k.String() {
	case ":":
		a.mode, a.input, a.sel, a.selMoved = command, nil, 0, false
		return nil
	case "/":
		switch a.top().(type) {
		case *tableView:
			a.mode, a.input = filtering, nil
		case *textView:
			a.mode, a.input = searching, nil
		}
		return nil
	case "?":
		if _, ok := a.top().(*textView); ok && strings.HasPrefix(a.top().title(), "Help(") {
			return nil
		}
		hs := a.top().hints()
		if t, ok := a.top().(*tableView); ok {
			hs = t.helpHints()
		}
		return a.push(newHelp(a.top().crumb(), hs, globalKeys))
	case "!":
		return a.terminal()
	case "ctrl+r":
		return a.load() // D45: now, not at the next tick
	case "tab": // D125: toggle the agents and Loops views
		if t, ok := a.top().(*tableView); ok {
			switch t.res {
			case agentsRes:
				return a.run("loops")
			case loopsRes:
				return a.run("agents")
			}
		}
		return nil
	case "esc":
		if t, ok := a.top().(*tableView); ok && t.filter != "" {
			t.filter = ""
			t.recompute(a)
			return nil
		}
		if len(a.stack) > 1 {
			a.stack = a.stack[:len(a.stack)-1]
			if t, ok := a.top().(*tableView); ok {
				t.recompute(a)
			}
			return a.top().refresh(a)
		}
		return nil
	}
	cmd, _ := a.top().handle(a, k)
	return cmd
}

// typing edits the one-line input of the command, filter and prompt modes.
func (a *App) typing(k tea.KeyMsg) tea.Cmd {
	if a.mode == command || a.choosing() { // D93, D147: the suggestion list follows the input
		switch k.Type {
		case tea.KeyUp, tea.KeyCtrlP:
			a.moveSel(-1)
			return nil
		case tea.KeyDown, tea.KeyCtrlN:
			a.moveSel(1)
			return nil
		case tea.KeyBackspace, tea.KeySpace, tea.KeyRunes:
			a.sel, a.selMoved = 0, false
		}
	}
	switch k.Type {
	case tea.KeyEsc:
		a.mode, a.input = normal, nil
	case tea.KeyBackspace:
		if len(a.input) > 0 {
			a.input = a.input[:len(a.input)-1]
		}
	case tea.KeySpace:
		a.input = append(a.input, ' ')
	case tea.KeyRunes:
		a.input = append(a.input, k.Runes...)
	case tea.KeyTab:
		if a.mode == command {
			a.complete()
		} else if a.choosing() { // D147: tab takes the highlighted choice
			if _, ss := a.suggestions(); len(ss) > 0 {
				a.input = []rune(ss[min(a.sel, len(ss)-1)].name)
				a.sel, a.selMoved = 0, false
			}
		}
	case tea.KeyEnter:
		text := string(a.input)
		md := a.mode
		if md == command {
			text = a.chosen(strings.TrimSpace(text)) // reads the input, so before it's cleared
		}
		a.mode, a.input = normal, nil
		switch md {
		case command:
			return a.run(text)
		case filtering:
			a.setFilter(a.top().(*tableView), text)
		case prompting:
			// D147: enter takes the highlighted choice, as the list shows; an empty line that
			// the arrows never touched stays empty (the persona's harnesses).
			if len(a.prompt.choices) > 0 && (a.selMoved || strings.TrimSpace(text) != "") {
				if _, ss := a.promptSuggestions(text); len(ss) > 0 {
					text = ss[min(a.sel, len(ss)-1)].name
				}
			}
			a.sel, a.selMoved = 0, false
			if strings.TrimSpace(text) == "" && !a.prompt.allowEmpty {
				return nil
			}
			return a.prompt.run(text)
		case searching:
			if v, ok := a.top().(*textView); ok && text != "" {
				v.search(a, text)
			}
		}
	}
	return nil
}

func (a *App) setFilter(t *tableView, f string) bool {
	if _, _, err := compileFilter(f); err != nil {
		a.flashError(fmt.Sprintf("invalid filter %q", f))
		return false
	}
	t.filter = f
	t.recompute(a)
	return true
}

// cmdList is what : offers (D38, D93), in order, with its alias and what it shows.
var cmdList = []struct{ name, alias, help string }{
	{"agents", "ag", "every agent: state, status, task, tokens"},
	{"tasks", "t", "the task board"},
	{"personas", "pe", "persona definitions and their agents"},
	{"team", "", "wanted vs running agents per persona"},
	{"groups", "", "@team and @<persona> mail groups"},
	{"nudges", "", "what the watcher has told each agent"},
	{"endpoints", "ep", "model servers: slots, busy agents, held nudges"},
	{"mail", "m", "every mailbox (mail <name>: one)"},
	{"inbox", "i", "your mailbox"},
	{"threads", "th", "mail grouped by conversation"},
	{"log", "", "every message, newest first"},
	{"plans", "pl", "plans found in the project and their slices"},
	{"backlog", "bl", "open decisions, risks and deferred work"},
	{"usage", "us", "token use and cost by agent, model or wake"},
	{"loops", "lo", "coxswain Loops: phase, approval, PR"},
	{"queue", "qu", "tasks queued for remote agents, in order, and why each waits"},
	{"decisions", "de", "what only you can decide, with the command for each"},
	{"lessons", "le", "lessons the coach filed: proposed, accepted, rejected, applied"},
	{"projects", "pj", "agent-watch projects on this machine; enter switches"},
	{"terminal", "sh", "your shell in the project; ctrl-q or exit comes back"},
	{"quit", "q", "leave aw tui"},
}

// commands are the names : completes; aliases still run but aren't offered.
var commands, cmdHelp, cmdKnown = func() ([]string, map[string]string, map[string]bool) {
	var names []string
	help, known := map[string]string{}, map[string]bool{}
	for _, c := range cmdList {
		names = append(names, c.name)
		help[c.name], known[c.name] = c.help, true
		if c.alias != "" {
			known[c.alias] = true
		}
	}
	return names, help, known
}()

// suggestion is one entry in the : list.
type suggestion struct{ name, alias, help string }

// suggestions are what the : line could become: commands, or mailboxes after "mail " (D93).
func (a *App) suggestions() (head string, out []suggestion) {
	if a.mode == prompting {
		return a.promptSuggestions(string(a.input))
	}
	line := string(a.input)
	if cmd, arg, ok := strings.Cut(line, " "); ok {
		if cmd != "mail" && cmd != "m" {
			return "", nil
		}
		boxes := []suggestion{{name: "human", help: "you"}}
		for _, ag := range a.snap.Agents {
			boxes = append(boxes, suggestion{name: ag.Name, help: ag.Persona})
		}
		for _, b := range boxes {
			if strings.HasPrefix(b.name, arg) {
				out = append(out, b)
			}
		}
		return cmd + " ", out
	}
	var rest []suggestion
	for _, c := range cmdList {
		switch {
		case line != "" && (c.name == line || c.alias == line):
			out = append(out, suggestion{c.name, c.alias, c.help}) // an exact name or alias comes first
		case strings.HasPrefix(c.name, line):
			rest = append(rest, suggestion{c.name, c.alias, c.help})
		}
	}
	return "", append(out, rest...)
}

// choosing reports whether the prompt offers a list of choices (D147).
func (a *App) choosing() bool { return a.mode == prompting && len(a.prompt.choices) > 0 }

// promptSuggestions are the prompt's choices that fit line: all of them while it's as prefilled
// (or empty), else those containing it, ignoring case, then the line itself "as typed" unless it
// is one of them (D147), so enter can always take what was typed.
func (a *App) promptSuggestions(line string) (string, []suggestion) {
	t := strings.ToLower(strings.TrimSpace(line))
	if t == "" || t == strings.ToLower(strings.TrimSpace(a.prompt.initial)) {
		return "", a.prompt.choices
	}
	var out []suggestion
	exact := false
	for _, c := range a.prompt.choices {
		if strings.Contains(strings.ToLower(c.name), t) {
			out = append(out, c)
			exact = exact || strings.ToLower(c.name) == t
		}
	}
	if !exact {
		out = append(out, suggestion{name: strings.TrimSpace(line), help: "as typed"})
	}
	return "", out
}

func (a *App) moveSel(d int) {
	_, ss := a.suggestions()
	if len(ss) == 0 {
		return
	}
	if a.mode == prompting && len(a.input) == 0 && !a.selMoved && d > 0 {
		d = 0 // D147: nothing is highlighted on an empty line, so the first ↓ takes the top one
	}
	a.sel = min(max(a.sel+d, 0), len(ss)-1)
	a.selMoved = true
}

// chosen is the line enter runs: the highlighted suggestion, which is the first match unless
// the arrows chose another. With nothing matching (an argument, an unknown name) it's the line
// as typed; an empty line runs nothing unless one was chosen.
func (a *App) chosen(line string) string {
	head, ss := a.suggestions()
	if len(ss) == 0 || (line == "" && !a.selMoved) {
		return line
	}
	return head + ss[min(a.sel, len(ss)-1)].name
}

// suggestBox draws the : list over the top of the body, keeping the highlighted entry in view.
func (a *App) suggestBox(body []string, w, h int) []string {
	_, ss := a.suggestions()
	if len(ss) == 0 || h < 3 {
		return body
	}
	rows := min(len(ss), h-2)
	first := min(max(a.sel-rows+1, 0), len(ss)-rows)
	nameW, aliasW := 0, 0
	for _, s := range ss {
		nameW, aliasW = max(nameW, len(s.name)), max(aliasW, len(s.alias))
	}
	var lines []string
	for _, s := range ss[first : first+rows] {
		l := "  " + fit(s.name, nameW)
		if aliasW > 0 {
			l += "  " + fit(s.alias, aliasW)
		}
		l += "  " + s.help + " "
		lines = append(lines, l)
	}
	dw := 0
	for _, l := range lines {
		dw = max(dw, ansi.StringWidth(l))
	}
	title := "─ Commands ↑↓ tab enter "
	if head, _ := a.suggestions(); head != "" {
		title = "─ Mailboxes ↑↓ tab enter "
	}
	if a.mode == prompting {
		title = "─ " + a.prompt.title + " ↑↓ tab enter "
	}
	dw = min(max(dw, ansi.StringWidth(title)+1), w-2)
	out := make([]string, h)
	copy(out, body)
	out[0] = dialogStyle.Render("┌" + clip(title+strings.Repeat("─", max(dw-ansi.StringWidth(title), 0)), dw) + "┐")
	for i, l := range lines {
		if first+i == a.sel && !(a.mode == prompting && len(a.input) == 0 && !a.selMoved) { // D147: an empty line takes none
			l = "▸ " + strings.TrimPrefix(l, "  ")
			out[i+1] = "│" + crumbStyle.Render(fit(l, dw)) + dialogStyle.Render("│")
			continue
		}
		out[i+1] = dialogStyle.Render("│" + fit(l, dw) + "│")
	}
	out[rows+1] = dialogStyle.Render("└" + strings.Repeat("─", dw) + "┘")
	return out
}

// complete is tab in : (D38): a command name, or a mailbox after "mail ".
func (a *App) complete() {
	line := string(a.input)
	head, word, cands := "", line, commands
	if cmd, arg, ok := strings.Cut(line, " "); ok {
		if cmd != "mail" && cmd != "m" {
			return
		}
		head, word, cands = cmd+" ", arg, []string{"human"}
		for _, ag := range a.snap.Agents {
			cands = append(cands, ag.Name)
		}
	}
	var match []string
	for _, c := range cands {
		if strings.HasPrefix(c, word) {
			match = append(match, c)
		}
	}
	if len(match) == 0 {
		return
	}
	prefix := match[0]
	for _, m := range match[1:] {
		for !strings.HasPrefix(m, prefix) {
			prefix = prefix[:len(prefix)-1]
		}
	}
	if prefix == word || a.selMoved { // nothing common to add, or one was chosen: take the highlighted one (D93)
		if _, ss := a.suggestions(); len(ss) > 0 {
			prefix = ss[min(a.sel, len(ss)-1)].name
		}
	}
	a.input = []rune(head + prefix)
	a.sel, a.selMoved = 0, false
}

// run executes a : command (V5).
func (a *App) run(line string) tea.Cmd {
	f := strings.Fields(line)
	if len(f) == 0 {
		return nil
	}
	arg := ""
	if len(f) > 1 {
		arg = f[1]
	}
	var v *tableView
	switch f[0] {
	case "q", "quit":
		return tea.Quit
	case "terminal", "sh":
		return a.terminal()
	case "agents", "ag":
		v = newTable(agentsRes, "", "")
		if arg != "" {
			if _, _, err := compileFilter(arg); err != nil {
				a.flashError(fmt.Sprintf("invalid filter %q", arg))
				return nil
			}
			v.filter = arg
		}
	case "tasks", "t":
		v = newTable(tasksRes, "", "")
	case "mail", "m":
		v = newTable(mailRes, arg, "")
	case "inbox", "i":
		v = newTable(mailRes, "human", "")
	case "threads", "th":
		v = newTable(threadsRes, "", "")
	case "log":
		v = newTable(logRes, "", "")
	case "plans", "pl":
		v = newTable(plansRes, "", "")
	case "backlog", "bl":
		v = newTable(backlogRes, "", "")
	case "personas", "pe":
		v = newTable(personasRes, "", "")
	case "team":
		v = newTable(teamRes, "", "")
	case "groups":
		v = newTable(groupsRes, "", "")
	case "nudges":
		v = newTable(nudgesRes, "", "")
	case "endpoints", "ep":
		v = newTable(endpointsRes, "", "")
	case "loops", "lo":
		if a.snap.Coxswain == "" {
			a.flashError("coxswain is not configured (add [coxswain] to .aw/aw.toml)")
			return nil
		}
		v = newTable(loopsRes, "", "")
	case "usage", "us":
		v = newTable(usageRes, "today", "")
	case "projects", "pj":
		v = newTable(projectsRes, "", "")
	case "queue", "qu":
		v = newTable(queueRes, "", "")
	case "decisions", "de":
		v = newTable(decisionsRes, "", "")
	case "lessons", "le":
		v = newTable(lessonsRes, "", "")
	default:
		a.flashError(fmt.Sprintf("unknown command %q", f[0]))
		return nil
	}
	return a.reset(v)
}

// Layout.

const headerLines = 4

func (a *App) showHeader() bool { return a.h >= 10 && !a.opts.Headless }

// fullBody is bodyHeight without the line a command, a filter or a prompt is typed on.
func (a *App) fullBody() int {
	h := a.h - 2 // box borders
	if !a.opts.Crumbsless {
		h-- // the crumbs line
	}
	if a.showHeader() {
		h -= headerLines
	}
	return max(h, 0)
}

// bodyHeight is the number of content lines inside the box, the task list's included.
func (a *App) bodyHeight() int {
	h := a.fullBody()
	if a.mode == command || a.mode == filtering || a.mode == prompting || a.mode == searching {
		h--
	}
	return max(h, 0)
}

func (a *App) View() string {
	if !a.same {
		a.frame, a.drawn = a.draw(), true
	}
	a.same = false
	return a.frame
}

func (a *App) draw() string {
	if a.w <= 0 || a.h <= 0 {
		return ""
	}
	var lines []string
	if a.showHeader() {
		lines = append(lines, a.header()...)
	}
	switch a.mode {
	case command:
		lines = append(lines, clip(" "+titleStyle.Render(":")+string(a.input)+"█", a.w))
	case filtering:
		lines = append(lines, clip(" "+titleStyle.Render("/")+string(a.input)+"█", a.w))
	case searching:
		lines = append(lines, clip(" "+titleStyle.Render("/")+string(a.input)+"█", a.w))
	case prompting:
		lines = append(lines, clip(" "+titleStyle.Render(a.prompt.label)+" "+string(a.input)+"█", a.w))
	}
	list := a.taskList()
	lines = append(lines, a.box(max(a.bodyHeight()-len(list), 0))...)
	lines = append(lines, list...)
	if !a.opts.Crumbsless {
		lines = append(lines, a.footer())
	} else if f := a.footer(); a.flash != "" && a.now().Sub(a.flashAt) < flashFor {
		lines = append(lines, f) // without crumbs, the line still carries a flash
	}
	for len(lines) < a.h {
		lines = append(lines, "")
	}
	return strings.Join(lines[:a.h], "\n")
}

func (a *App) header() []string {
	busy, open, review, unread := 0, 0, 0, 0
	for _, ag := range a.snap.Agents {
		if ag.State == "running" && ag.Status == "busy" {
			busy++
		}
	}
	for _, t := range a.snap.Tasks {
		if t.Open() {
			open++
		}
		if t.State == task.InReview {
			review++
		}
	}
	for _, m := range a.snap.Mail {
		if m.Box == "human" && !m.Seen {
			unread++
		}
	}
	unread += a.snap.MailOlder["human"].Unread
	watcher := "ok"
	if !a.snap.WatcherUp {
		watcher = "down"
	}
	if n := len(a.snap.Problems); n > 0 { // D132: aw doctor has findings
		watcher = flashErr.Render(strconv.Itoa(n) + "!")
	}
	left := []string{
		labelStyle.Render(" Project: ") + dash(a.snap.Project),
		labelStyle.Render(" Team:    ") + fmt.Sprintf("%d (%d busy)", len(a.snap.Agents), busy),
		labelStyle.Render(" Tasks:   ") + fmt.Sprintf("%d (%d in review)", open, review),
		labelStyle.Render(" Unread:  ") + strconv.Itoa(unread) + "   watcher: " + watcher,
	}
	logo := []string{"┌─┐┬ ┬", "├─┤│││", "┴ ┴└┴┘"}
	const leftW, logoW = 30, 9
	hintsW := a.w - leftW - logoW
	showLogo := hintsW >= 20 && !a.opts.Logoless
	if !showLogo {
		hintsW = a.w - leftW
	}
	cols := hintColumns(a.top().hints(), hintsW)
	out := make([]string, headerLines)
	for i := range out {
		l := fit(left[i], leftW) + fit(cols[i], hintsW)
		if showLogo && i < len(logo) {
			l += fit(logoStyle.Render(logo[i]), logoW)
		} else if showLogo {
			used := leftW + ansi.StringWidth(strings.TrimRight(cols[i], " "))
			v := versionIn(dash(a.opts.Version), max(a.w-used-2, logoW))
			w := max(ansi.StringWidth(v), logoW)
			l = ansi.Truncate(l, a.w-w, "") + fit(logoStyle.Render(v), w)
		}
		out[i] = clip(l, a.w)
	}
	return out
}

// versionIn is v whole where it fits in w cells, which are free of hints, else in short (D230).
func versionIn(v string, w int) string {
	if ansi.StringWidth(v) > w {
		v = clip(version.Short(v), w)
	}
	return v
}

func keyLabel(k string) string { return "<" + strings.ReplaceAll(k, "ctrl+", "ctrl-") + ">" }

// hintColumns lays hints out in columns of four rows, as k9s does, within w cells.
func hintColumns(hs []hint, w int) []string {
	rows := make([]string, headerLines)
	used := 0
	for c := 0; c*headerLines < len(hs); c++ {
		col := hs[c*headerLines : min(len(hs), (c+1)*headerLines)]
		kw, lw := 0, 0
		for _, h := range col {
			kw = max(kw, len(keyLabel(h.key)))
			lw = max(lw, len(h.label))
		}
		cw := kw + 1 + lw + 2
		if used+cw > w {
			break
		}
		for i := range rows {
			cell := strings.Repeat(" ", cw)
			if i < len(col) {
				cell = keyStyle.Render(fit(keyLabel(col[i].key), kw)) + " " + fit(col[i].label, lw+2)
			}
			rows[i] += cell
		}
		used += cw
	}
	return rows
}

// box is the view on top in its frame, with inner lines.
func (a *App) box(inner int) []string {
	w := a.w
	if a.panelOn() { // the table is drawn narrower, never covered (Q3, D224)
		w -= panelWidth
	}
	cw := w - 4
	title := " " + a.top().title() + " "
	if ansi.StringWidth(title) > w-2 {
		title = clip(title, max(w-2, 0))
	}
	tw := ansi.StringWidth(title)
	lft := max((w-2-tw)/2, 0)
	rgt := max(w-2-tw-lft, 0)
	top := frameStyle.Render("┌"+strings.Repeat("─", lft)) + titleStyle.Render(title) + frameStyle.Render(strings.Repeat("─", rgt)+"┐")
	out := []string{clip(top, w)}
	body := a.top().body(a, cw, inner)
	pointed, row := -1, "" // the selected row, when no colours show it (D221)
	if t, ok := a.top().(*tableView); ok && t.line >= 0 && !hasColours() {
		pointed, row = t.line, body[t.line]
	}
	if a.mode == confirming {
		body = a.dialog(body, cw, inner)
	}
	if a.mode == command || a.choosing() {
		body = a.suggestBox(body, cw, inner)
	}
	if a.mode == composing && a.form != nil {
		body = overlay(body, a.form.box(cw, inner), cw, inner)
	}
	if a.mode == unblocking && a.blocked != nil {
		body = overlay(body, a.blocked.box(a, cw, inner), cw, inner)
	}
	side := frameStyle.Render("│")
	for i := 0; i < inner; i++ {
		l := ""
		if i < len(body) {
			l = body[i]
		}
		margin := " "
		if i == pointed && l == row { // not when a box covers it
			margin = ">"
		}
		out = append(out, clip(side+margin+fit(l, cw)+" "+side, w))
	}
	out = append(out, clip(frameStyle.Render("└"+strings.Repeat("─", max(w-2, 0))+"┘"), w))
	if w < a.w {
		for i, l := range a.panel(a.top().(*tableView), inner) {
			out[i] += l
		}
	}
	return out
}

// dialog draws the k9s-style centred confirmation over the body. No is the default (D23).
func (a *App) dialog(body []string, w, h int) []string {
	q := " " + a.question + " "
	opts := " <y> Yes   [<n> No] "
	if a.yesCmd != nil {
		opts = fmt.Sprintf(" <y> %s   <n> %s   [<esc> Cancel] ", a.yesLabel, a.noLabel)
	}
	dw := min(max(ansi.StringWidth(q), ansi.StringWidth(opts))+2, w)
	box := []string{
		"┌" + clip("─ Confirm "+strings.Repeat("─", max(dw-12, 0)), dw-2) + "┐",
		"│" + fit(q, dw-2) + "│",
		"│" + fit(opts, dw-2) + "│",
		"└" + strings.Repeat("─", max(dw-2, 0)) + "┘",
	}
	return overlay(body, box, w, h)
}

// overlay centres box over body in w×h cells.
func overlay(body, box []string, w, h int) []string {
	out := make([]string, h)
	copy(out, body)
	dw := 0
	for _, l := range box {
		dw = max(dw, ansi.StringWidth(l))
	}
	start := max((h-len(box))/2, 0)
	pad := strings.Repeat(" ", max((w-dw)/2, 0))
	for i, l := range box {
		if start+i < h {
			out[start+i] = pad + dialogStyle.Render(clip(l, w))
		}
	}
	return out
}

func (a *App) footer() string {
	var cs []string
	for _, v := range a.stack {
		cs = append(cs, crumbStyle.Render("<"+v.crumb()+">"))
	}
	left := " " + strings.Join(cs, " > ")
	right := ""
	if a.doing != "" { // D121: an action under way, however long it takes
		right = flashStyle.Render(spinFrames[a.spin%len(spinFrames)]+" "+a.doing) + " "
	} else if a.flash != "" && a.now().Sub(a.flashAt) < flashFor {
		st := flashStyle
		if a.flashBad {
			st = flashErr
		}
		right = st.Render(a.flash) + " "
	} else {
		if e := a.snap.ConfigErr; e != "" { // D114
			right = flashErr.Render("aw.toml not reloaded: "+e) + "  "
		}
		if l := a.loopLine(); l != "" { // D100
			right = labelStyle.Render(l) + "  "
		}
		if c := a.opts.Colors; c != "" { // D220
			right += labelStyle.Render("Colors: ") + c + "  "
		}
		if t := a.tokenLine(); t != "" {
			right += labelStyle.Render("Tokens: ") + t + " " // D73: on the crumbs line, so no view loses a row
		}
		if ps := a.snap.Problems; len(ps) > 0 { // D132: a broken team outranks the loop and token lines
			right = flashErr.Render(ps[0]+" (aw doctor)") + " "
		}
		if l := a.approvalLine(); l != "" { // D140: a plan waiting on the human is never hidden
			if ps := a.snap.Problems; len(ps) > 0 {
				right = l + right
			} else {
				right = l
			}
		}
	}
	rw := ansi.StringWidth(right)
	if rw > a.w {
		return clip(right, a.w)
	}
	return fit(left, a.w-rw) + right
}
