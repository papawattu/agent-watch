package ui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"agent-watch/internal/plan"
	"agent-watch/internal/task"
)

// boxLines are the lines inside the frame's box, without colours and the box's margins.
func boxLines(h *harness) (out []string) {
	for _, l := range strings.Split(ansi.Strip(h.view()), "\n") {
		if strings.HasPrefix(l, "│") {
			out = append(out, strings.TrimSuffix(strings.TrimPrefix(l, "│"), "│"))
		}
	}
	return out
}

// laneLabels are the first words of the lanes on screen; the selected one has a > before it.
func laneLabels(h *harness) string {
	var out []string
	for _, l := range boxLines(h) {
		l = strings.TrimSpace(l)
		if strings.HasSuffix(l, "h") && strings.Contains(l, "now ") { // the axis
			break
		}
		if f := strings.Fields(l); len(f) > 0 {
			out = append(out, f[0])
		}
	}
	return strings.Join(out, " ")
}

func manyTasks(n int) *fake {
	f := teamOfFour(0)
	f.snap.Tasks = nil
	for i := range n {
		f.snap.Tasks = append(f.snap.Tasks, history(fmt.Sprintf("T-%d", i+1), "", "", fmt.Sprintf("%dm human new", 60+i)))
	}
	return f
}

// F1: :timeline and :tl open the view, esc and other commands leave it, and it needs nothing of the backend.
func TestTimelineOpenClose(t *testing.T) {
	for _, name := range []string{"timeline", "tl"} {
		h := newOpts(t, stripTeam(), 100, 24, Options{Timeline: "off"})
		h.f.calls = nil
		h.cmd(name)
		h.has("Timeline(all)[3]", "<timeline>", "By agent", "Week")
		if got := laneLabels(h); got != ">T-3 T-2 T-1" {
			t.Errorf("lanes: %q", got)
		}
		if !strings.Contains(strings.Join(boxLines(h), "\n"), "█") {
			t.Error("the work doesn't show with the strip off")
		}
		h.keys("gW[]+-gWjk")
		if len(h.f.calls) != 0 {
			t.Errorf("calls: %q", h.f.calls)
		}
		h.key(tea.KeyEnter)
		h.has("Describe(task/T-3)")
		h.key(tea.KeyEsc)
		h.has("Timeline(all)[3]")
		h.cmd("agents")
		h.has("Agents(all)[4]")
	}
	if !ValidView("timeline") {
		t.Error("[ui] default_view can't be timeline")
	}
	h := newOpts(t, stripTeam(), 100, 24, Options{DefaultView: "timeline"})
	h.has("Timeline(all)[3]")
}

// F2: enter opens a lane, d is a task's diff.
func TestTimelineActions(t *testing.T) {
	f := stripTeam()
	f.snap.Plans = []*plan.Plan{{Path: "p.md", Name: "p", Slices: []plan.Slice{{ID: "B1"}}}}
	f.snap.Tasks[1].Spec = "p.md#b1"
	for keys, want := range map[string]string{"jE": "Describe(task/T-2)", "GE": "Slices(p)", "jd": "Diff(T-2)", "Gd": "only a task has a diff",
		"gE": "Pane(cox-builder-1)", "gd": "only a task has a diff"} {
		h := newOpts(t, f, 100, 24, Options{})
		h.cmd("tl")
		for _, k := range keys {
			if k == 'E' {
				h.key(tea.KeyEnter)
			} else {
				h.keys(string(k))
			}
		}
		if !strings.Contains(h.view(), want) {
			t.Errorf("%q: no %q in\n%s", keys, want, h.view())
		}
	}
}

// F3: every task has a lane, however many there are, and the usual keys move over them. The bars don't
// change place when the lanes scroll.
func TestTimelineScroll(t *testing.T) {
	f := manyTasks(60)
	f.snap.Tasks[0].Owner = "a-very-long-name" // scrolled away at the end
	h := newOpts(t, f, 100, 24, Options{})
	h.cmd("tl")
	h.has("Timeline(all)[60]", ">T-1 ")
	axis := func() string {
		ls := boxLines(h)
		return ls[len(ls)-1]
	}
	if len(boxLines(h)) != 17 || !strings.Contains(axis(), "now") {
		t.Fatalf("not full:\n%s", h.view())
	}
	first := axis()
	h.keys("j")
	h.has(">T-2 ", " T-1 ")
	h.keys("G")
	h.has(">T-60")
	h.lacks("T-1 ")
	if axis() != first {
		t.Errorf("the axis moved:\n%s\n%s", first, axis())
	}
	h.key(tea.KeyPgUp)
	h.has(">T-44")
	h.key(tea.KeyHome)
	h.has(">T-1 ")
	h.key(tea.KeyEnd)
	h.has(">T-60")
	h.keys("/T-5")
	h.key(tea.KeyEnter)
	h.has("Timeline(/T-5)[11]")
	h.key(tea.KeyEsc)
	h.has("Timeline(all)[60]")
}

// F4: g is by agent and back; here home is the top, and the help says so.
func TestTimelineGrouping(t *testing.T) {
	h := newOpts(t, stripTeam(), 100, 40, Options{})
	h.cmd("tl")
	h.keys("jg")
	h.has("Timeline(by agent)[4]")
	if got := laneLabels(h); got != ">cox-builder-1 cox-builder-2 orchestrator reviewer" {
		t.Errorf("%q", got)
	}
	h.keys("g")
	h.has("Timeline(all)[3]")
	if got := laneLabels(h); got != ">T-3 T-2 T-1" {
		t.Errorf("%q", got)
	}
	h.keys("?")
	h.has("<home/G>", "By agent/task", "<+ ->", "<ctrl-r>")
	h.lacks("<g/G>")
	h.key(tea.KeyEsc)
	h.cmd("tasks")
	h.keys("?")
	h.has("<g/G>")
}

// F5: W is the last seven days and back to the window there was. The strip keeps its own.
func TestTimelineWeek(t *testing.T) {
	f := stripTeam()
	f.snap.Tasks = append(f.snap.Tasks, history("T-9", "x", "", "90h human new", "60h o closed"))
	h := newOpts(t, f, 120, 30, Options{})
	h.cmd("tl")
	h.has("Timeline(all)[3]", " 24h ")
	h.keys("W")
	h.has("Timeline(all)[4]", " 7d ", "T-9", ago(7*24*time.Hour).Local().Format("Mon 15:04"))
	h.keys("W")
	h.has("Timeline(all)[3]", " 24h ")
	h.keys("+")
	h.has(" 12h ")
	h.keys("WW")
	h.has(" 12h ")
	h.keys("[")
	h.has("3h back")
	h.keys("W")
	h.has("7d, 3h back")
	h.cmd("agents")
	h.has(" 24h ")
	h.lacks("back")
	h.keys("[")
	h.has("24h, 6h back")
	h.cmd("tl") // and it begins at now
	h.has(" 24h ")
	h.lacks("back")
	// A configured week isn't a trap.
	h = newOpts(t, f, 120, 30, Options{TimelineWindow: 7 * 24 * time.Hour})
	h.cmd("tl")
	h.has(" 7d ")
	h.keys("W")
	h.has(" 24h ")
	h.keys("W")
	h.has(" 7d ")
}

// F6: an agent's lane: the task that waited on it, · where none did.
func TestAgentLanes(t *testing.T) {
	f := teamOfFour(0)
	f.snap.Turns = append(f.snap.Turns[:0:0], turn("cox-builder-1", 8*time.Hour+30*time.Minute, 10), turn("cox-builder-1", 90*time.Minute, 10), turn("reviewer", 150*time.Minute, 10))
	lanes := func(tasks ...*task.Task) map[string]lane {
		f.snap.Tasks = tasks
		h := newOpts(t, f, 100, 24, Options{})
		out := map[string]lane{}
		var order []string
		for _, l := range h.a.agentLanes(ago(10*time.Hour), t0) {
			out[l.label] = l
			order = append(order, l.label)
		}
		if !slices.Equal(order[:4], []string{"cox-builder-1", "cox-builder-2", "orchestrator", "reviewer"}) {
			t.Errorf("order: %q", order)
		}
		return out
	}
	want := func(what string, l lane, bar, text string) {
		t.Helper()
		if got := l.draw(10, ago(10*time.Hour), t0); got != bar || l.text != text {
			t.Errorf("%s: %q %q, want %q %q", what, got, l.text, bar, text)
		}
	}
	ls := lanes(history("T-1", "cox-builder-1", "reviewer", "10h human new", "8h o assigned owner cox-builder-1", "7h cox-builder-1 in-progress", "4h cox-builder-1 in-review"))
	want("the builder", ls["cox-builder-1"], "·█ap░░·░█░", "no task")
	want("the reviewer", ls["reviewer"], "·░░░░░r█░░", "T-1 in-review · 4h")
	want("no task at all", ls["orchestrator"], "·░░░░░░░░░", "no task")
	// Work in progress hides what is only assigned; of two alike the last begun shows. The rest are counted.
	ls = lanes(history("T-1", "cox-builder-2", "", "9h o in-progress owner cox-builder-2"), history("T-2", "cox-builder-2", "", "6h o assigned owner cox-builder-2"),
		history("T-3", "cox-builder-2", "", "5h o in-progress owner cox-builder-2", "3h o closed"))
	want("three at once", ls["cox-builder-2"], "·p░░░p░p░░", "T-1 in-progress · 9h · +1")
	// Others come after the team, by name.
	var names []string
	for i := range 6 {
		who := string(rune('f' - i))
		names = append([]string{who}, names...)
		f.snap.Tasks = append(f.snap.Tasks, history("T-1"+who, who, "", "2h o assigned owner "+who))
	}
	for _, l := range newOpts(t, f, 100, 24, Options{}).a.agentLanes(ago(10*time.Hour), t0)[4:] {
		if l.label != names[0] {
			t.Errorf("%s, want %s", l.label, names[0])
		}
		names = names[1:]
	}
	// Whoever isn't on the team shows only when something waited on them in the window.
	ls = lanes(history("T-1", "gone", "human", "30h o assigned owner gone", "20h o in-review"), history("T-2", "", "", "2h human new"))
	if _, ok := ls["gone"]; ok || len(ls) != 5 {
		t.Errorf("%d lanes", len(ls))
	}
	want("the human", ls["human"], "rT-1▒▒▒▒▒▒", "T-1 in-review · 20h")
	// The · after a task shorter than a cell doesn't hide its mark.
	ls = lanes(history("T-1", "cox-builder-2", "", "5h o in-progress owner cox-builder-2", "290m o closed"))
	want("a short one", ls["cox-builder-2"], "·░░░░p·░░░", "no task")
	// The human has no pane.
	h := newOpts(t, stripTeam(), 100, 24, Options{})
	h.f.snap.Tasks[2].Reviewer = "human"
	h.send(tickMsg{})
	h.cmd("tl")
	h.keys("gG")
	h.key(tea.KeyEnter)
	h.has("Timeline(by agent)[5]", "human isn't an agent of this team")
}

// F6b: the clock moves between two readings, and what waits on an agent now still goes on to the end.
func TestAgentLaneClockMoves(t *testing.T) {
	f := teamOfFour(0)
	f.snap.Tasks = []*task.Task{history("T-1", "cox-builder-1", "", "5h o in-progress owner cox-builder-1")}
	now := t0
	h := newOpts(t, f, 100, 24, Options{})
	h.a.opts.Now = func() time.Time { now = now.Add(time.Microsecond); return now }
	if got := h.a.agentLanes(ago(10*time.Hour), t0.Add(time.Second))[0].draw(10, ago(10*time.Hour), t0.Add(time.Second)); strings.Count(got, "·") != 1 {
		t.Errorf("%q", got)
	}
}

// F7: an empty view says why.
func TestTimelineEmpty(t *testing.T) {
	f := teamOfFour(0)
	f.snap.Tasks = []*task.Task{history("T-1", "x", "", "90h human new", "80h o closed")}
	h := newOpts(t, f, 100, 24, Options{})
	h.cmd("tl")
	h.has("Timeline(all)[0]", "nothing then")
	h.keys("W") // keys that need no lane still work
	h.has("Timeline(all)[1]", "T-1")
	f.snap.Tasks = nil
	a := New(f, Options{Now: func() time.Time { return t0 }})
	a.run("tl")
	if !strings.Contains(a.View(), "loading…") {
		t.Errorf("before the first load:\n%s", a.View())
	}
}

// F8: at every size the frame is whole, and a lane is drawn as the strip draws it.
func TestTimelineFrame(t *testing.T) {
	for w := 20; w <= 200; w += 3 {
		for _, hgt := range []int{4, 10, 24} {
			h := newOpts(t, stripTeam(), w, hgt, Options{})
			h.cmd("tl")
			for _, keys := range []string{"", "g", "W"} {
				h.keys(keys)
				ls := strings.Split(ansi.Strip(h.view()), "\n")
				if len(ls) != hgt {
					t.Fatalf("%dx%d: %d lines", w, hgt, len(ls))
				}
				for _, l := range ls {
					if ansi.StringWidth(l) > w {
						t.Fatalf("%dx%d: %d wide: %q", w, hgt, ansi.StringWidth(l), l)
					}
				}
			}
		}
	}
	strip := stripLines(t, newOpts(t, stripTeam(), 100, 24, Options{}))
	h := newOpts(t, stripTeam(), 104, 24, Options{}) // the box takes four
	h.cmd("tl")
	h.keys("j")
	if got := strings.TrimPrefix(boxLines(h)[2], " "); strings.TrimSpace(got) != strings.TrimSpace(strip[2]) {
		t.Errorf("not the strip's lane:\n%q\n%q", got, strip[2])
	}
}

// F9: g and W have no other use here, and the commands list has the view.
func TestTimelineKeysFree(t *testing.T) {
	seen := map[string]bool{}
	for _, b := range timelineRes.bindings {
		for _, k := range strings.Fields(b.key) {
			if seen[k] {
				t.Errorf("%s twice", k)
			}
			seen[k] = true
		}
	}
	for _, g := range globalKeys {
		for _, k := range strings.Split(g.key, "/") {
			if k != "" && k != "g" && seen[k] {
				t.Errorf("%s is a global key", k)
			}
		}
	}
	h := newOpts(t, stripTeam(), 100, 30, Options{})
	h.keys(":ti")
	h.has("timeline", "tl")
}

// F10: the view as it looks, by task and by agent.
func TestTimelineGolden(t *testing.T) {
	utc := time.Local
	time.Local = time.UTC
	defer func() { time.Local = utc }()
	f := stripTeam()
	f.snap.Plans = []*plan.Plan{{Path: "p.md", Name: "PLAN-BETA", Slices: []plan.Slice{{ID: "B1"}, {ID: "B2"}, {ID: "B3"}}}}
	f.snap.Tasks[0].Spec, f.snap.Tasks[1].Spec = "p.md#b1", "p.md#b2"
	h := newOpts(t, f, 120, 18, Options{})
	h.cmd("tl")
	byTask := h.view()
	h.keys("g")
	golden(t, "timeline-view", byTask+"\n"+h.view())
}
