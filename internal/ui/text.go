package ui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"agent-watch/internal/task"
)

// textView shows text: an agent's pane, a describe, a message or the help.
type textView struct {
	page    int    // lines the last render showed, for pgup/pgdown
	name    string // box title
	crumbS  string
	keys    []hint
	lines   []string
	offset  int
	pane    string // agent name for a pane view
	remote  string // agent name for a remote agent's pane: its Loop (D138)
	follow  bool
	bottom  bool     // show the end of the text (panes)
	wrap    bool     // wrap long lines instead of clipping them (D39)
	query   string   // the last search
	disp    []string // the lines as last displayed (wrapped or not); search and scroll use these
	box, id string   // the message shown, for R (D36)
	task    string   // the task shown, for b (D244)
	// taskEvents is how many events and notes the task had when the page was read.
	taskEvents int
	load       func(a *App, lines int) (string, error)
	after      func(a *App) tea.Cmd // run after the text arrives (e.g. reload after reading mail)
}

// textMsg carries text loaded for v.
type textMsg struct {
	v    *textView
	text string
	err  error
}

var textKeys = []hint{{"esc", "Back"}, {"j/k", "Scroll"}, {"g/G", "Top/Bottom"},
	{"/", "Search"}, {"n", "Next match"}, {"N", "Prev match"}, {"w", "Wrap"}}

func newPane(agent string) *textView {
	return &textView{pane: agent, crumbS: agent, follow: true, bottom: true,
		keys: append([]hint{{"a", "Attach"}, {"f", "Follow"}}, textKeys...),
		load: func(a *App, lines int) (string, error) { return a.b.Capture(agent, lines) }}
}

func newDescribe(kind, id string) *textView {
	return &textView{name: "Describe(" + kind + "/" + id + ")", crumbS: "describe", keys: textKeys,
		load: func(a *App, _ int) (string, error) { return a.b.Describe(kind, id) }}
}

func newDiff(id string) *textView {
	return &textView{name: "Diff(" + id + ")", crumbS: "diff", keys: textKeys,
		load: func(a *App, _ int) (string, error) { return a.b.Diff(id) }}
}

// newThread shows a conversation: box's view of it, or with box "" all of it (D42).
func newThread(box, id string) *textView {
	scope := box
	if scope == "" {
		scope = "all"
	}
	return &textView{name: "Thread(" + scope + "/" + id + ")", crumbS: "thread", keys: textKeys,
		load: func(a *App, _ int) (string, error) { return a.b.Thread(box, id) }}
}

func newMessage(box, id string) *textView {
	return &textView{name: "Message(" + box + "/" + id + ")", crumbS: "message", box: box, id: id,
		keys:  append([]hint{{"R", "Reply"}}, textKeys...),
		load:  func(a *App, _ int) (string, error) { return a.b.Open(box, id) },
		after: func(a *App) tea.Cmd { return a.load() }}
}

func newHelp(of string, view, global []hint) *textView {
	var lines []string
	add := func(hs []hint) {
		for _, h := range hs {
			lines = append(lines, "  "+fit(keyLabel(h.key), 12)+h.label)
		}
	}
	lines = append(lines, of+":")
	add(view)
	lines = append(lines, "", "Global:")
	add(global)
	return &textView{name: "Help(" + of + ")", crumbS: "help", keys: []hint{{"esc", "Back"}}, lines: lines}
}

func (v *textView) title() string {
	if v.pane != "" || v.remote != "" {
		kind, name := "Pane", v.pane
		if v.remote != "" {
			kind, name = "Remote", v.remote
		}
		state := "following"
		if !v.follow {
			state = "paused"
		}
		return kind + "(" + name + ")[" + state + "]"
	}
	return v.name
}

func (v *textView) crumb() string { return v.crumbS }
func (v *textView) hints() []hint { return v.keys }

// fetch loads the text as a command (off the UI goroutine).
func (v *textView) fetch(a *App) tea.Cmd {
	if v.remote != "" {
		return remoteFetch(a, v)
	}
	if v.load == nil {
		return nil
	}
	lines := a.bodyHeight()
	return func() tea.Msg {
		text, err := v.load(a, lines)
		return textMsg{v: v, text: text, err: err}
	}
}

func (v *textView) set(text string, err error) {
	if err != nil {
		text = "error: " + err.Error()
	}
	text = strings.NewReplacer("\r\n", "\n", "\t", "    ").Replace(text)
	text = strings.TrimRight(text, "\n ")
	v.lines = strings.Split(text, "\n")
}

func (v *textView) refresh(a *App) tea.Cmd {
	if (v.pane != "" || v.remote != "") && v.follow {
		return v.fetch(a)
	}
	if v.task != "" && v.taskChanged(a) {
		return v.fetch(a)
	}
	return nil
}

func (v *textView) handle(a *App, k tea.KeyMsg) (tea.Cmd, bool) {
	if v.remote != "" {
		if cmd, ok := v.remoteKey(a, k.String()); ok {
			return cmd, true
		}
	}
	switch k.String() {
	case "a": // D123, D148: attach from the pane, as from the Agents row
		if v.pane == "" {
			return nil, false
		}
		return a.attach(v.pane), true
	case "f":
		if v.pane == "" && v.remote == "" {
			return nil, false
		}
		v.follow = !v.follow
		if v.follow {
			return v.fetch(a), true
		}
	case "j", "down":
		v.offset++
	case "k", "up":
		v.offset--
	case "pgdown":
		v.offset += max(v.page, 1)
	case "pgup":
		v.offset -= max(v.page, 1)
	case "g", "home":
		v.offset = 0
	case "G", "end":
		v.offset = len(v.lines) + len(v.disp)
	case "n", "N":
		if v.query != "" {
			dir := 1
			if k.String() == "N" {
				dir = -1
			}
			if i, ok := v.find(v.offset+dir, dir); ok {
				v.offset = i
			}
		}
	case "w":
		v.wrap = !v.wrap
	case "b":
		t := a.taskByID(v.task)
		if t == nil || t.State != task.Blocked {
			return nil, false
		}
		return a.openBlocked(t), true
	case "R":
		if v.box == "" {
			return nil, false
		}
		for _, m := range a.snap.Mail {
			if m.Box == v.box && m.ID == v.id {
				return a.reply(m), true
			}
		}
		a.flashError("message " + v.box + "/" + v.id + " is gone")
	default:
		return nil, false
	}
	return nil, true
}

// search jumps to the first line at or below the top of the screen that contains q (D39).
// A following pane is paused, or the next capture would scroll the match away.
func (v *textView) search(a *App, q string) {
	v.query = q
	if v.pane != "" {
		v.follow = false
	}
	if i, ok := v.find(v.offset, 1); ok {
		v.offset = i
		return
	}
	a.flashError(fmt.Sprintf("no match for %q", q))
}

// find looks for the query from line i in direction dir, wrapping around once.
func (v *textView) find(i, dir int) (int, bool) {
	ls := v.disp
	if ls == nil {
		ls = v.lines
	}
	n := len(ls)
	q := strings.ToLower(v.query)
	for k := 0; k < n; k++ {
		j := ((i+dir*k)%n + n) % n
		if strings.Contains(strings.ToLower(ansi.Strip(ls[j])), q) {
			return j, true
		}
	}
	return 0, false
}

// display is the text as shown at width w: wrapped, or one line per line.
func (v *textView) display(w int) []string {
	if !v.wrap {
		return v.lines
	}
	var out []string
	for _, l := range v.lines {
		out = append(out, strings.Split(ansi.Hardwrap(l, w, true), "\n")...)
	}
	return out
}

func (v *textView) body(a *App, w, h int) []string {
	if h <= 0 {
		return nil
	}
	v.disp = v.display(w)
	v.page = h
	maxOff := len(v.disp) - h
	if maxOff < 0 {
		maxOff = 0
	}
	if v.bottom && v.follow {
		v.offset = maxOff
	}
	if v.offset > maxOff {
		v.offset = maxOff
	}
	if v.offset < 0 {
		v.offset = 0
	}
	var out []string
	for i := v.offset; i < len(v.disp) && len(out) < h; i++ {
		out = append(out, clip(v.disp[i], w))
	}
	return out
}
