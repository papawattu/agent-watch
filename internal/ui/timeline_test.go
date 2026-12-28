package ui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"agent-watch/internal/coxswain"
	"agent-watch/internal/plan"
	"agent-watch/internal/task"
)

func ago(d time.Duration) time.Time { return t0.Add(-d) }

// history is a task whose events are given as "hours-ago by state [note]"; the first one creates it.
func history(id, owner, reviewer string, events ...string) *task.Task {
	t := &task.Task{ID: id, Owner: owner, Reviewer: reviewer}
	for _, e := range events {
		f := strings.SplitN(e, " ", 4)
		d, err := time.ParseDuration(f[0])
		if err != nil {
			panic(err)
		}
		ev := task.Event{At: ago(d), By: f[1], From: t.State, To: f[2]}
		if len(f) == 4 {
			ev.Note = f[3]
		}
		if t.Created.IsZero() {
			t.Created = ev.At
		}
		t.History, t.State, t.Updated = append(t.History, ev), ev.To, ev.At
	}
	return t
}

// stripTeam is teamOfFour with one task in progress (20h old), one in review and one accepted.
func stripTeam() *fake {
	f := teamOfFour(0)
	f.snap.Tasks = []*task.Task{
		history("T-1", "cox-builder-1", "reviewer", "30h human new", "20h orchestrator assigned owner cox-builder-1", "18h cox-builder-1 in-progress start",
			"12h cox-builder-1 in-review", "6h reviewer accepted"),
		history("T-2", "cox-builder-1", "reviewer", "20h human new", "12h orchestrator assigned owner cox-builder-1", "6h cox-builder-1 in-progress start"),
		history("T-3", "cox-builder-2", "reviewer", "10h human new", "8h orchestrator assigned owner cox-builder-2", "7h cox-builder-2 in-progress start", "3h cox-builder-2 in-review"),
	}
	return f
}

// stripLines are the frame's lines between the boxes and the crumbs line, without colours.
func stripLines(t *testing.T, h *harness) []string {
	t.Helper()
	ls := strings.Split(ansi.Strip(h.view()), "\n")
	if len(ls) != h.h {
		t.Fatalf("%d lines in a frame of %d", len(ls), h.h)
	}
	last := 0
	for i, l := range ls {
		if ansi.StringWidth(l) > h.w {
			t.Fatalf("a line of %d in %d columns: %s", ansi.StringWidth(l), h.w, l)
		}
		if strings.HasPrefix(l, "└") {
			last = i
		}
	}
	return ls[last+1 : len(ls)-1]
}

// L1: a history is one segment per state, up to now; notes that change nothing don't cut it.
func TestTaskSegments(t *testing.T) {
	show := func(k *task.Task) string {
		var out []string
		for _, s := range taskSegments(k, t0) {
			out = append(out, fmt.Sprintf("%v-%v %s %s/%s", t0.Sub(s.start).Hours(), t0.Sub(s.end).Hours(), s.state, s.owner, s.by))
		}
		return strings.Join(out, "\n")
	}
	for name, c := range map[string]struct {
		k    *task.Task
		want string
	}{
		"open": {history("T-1", "b", "r", "9h human new", "8h o new amend: more", "7h o assigned owner b", "6h b in-progress start", "2h b in-review"),
			"9-7 new /o\n7-6 assigned b/b\n6-2 in-progress b/b\n2-0 in-review b/"},
		"finished": {history("T-1", "b", "r", "9h human new", "7h o assigned owner b", "1h o closed"),
			"9-7 new /o\n7-1 assigned b/o\n1-1 closed b/"},
		// A new owner cuts the segment, in whatever state the task is.
		"reassigned": {history("T-1", "c", "r", "9h human new", "7h o assigned owner b", "6h b in-progress start", "4h o in-progress owner c", "3h o in-progress owner c"),
			"9-7 new /o\n7-6 assigned b/b\n6-4 in-progress b/o\n4-0 in-progress c/"},
		// Only aw's own note names an owner.
		"a note about the owner": {history("T-1", "b", "r", "9h human new", "7h o assigned owner b", "6h o blocked owner away"),
			"9-7 new /o\n7-6 assigned b/o\n6-0 blocked b/"},
		"no history": {&task.Task{ID: "T-1", State: task.InReview, Owner: "b", Created: ago(2 * time.Hour)}, "2-0 in-review b/"},
	} {
		if got := show(c.k); got != c.want {
			t.Errorf("%s:\n%s\nwant\n%s", name, got, c.want)
		}
	}
}

// L2: where spans fall on the cells: ten hours in ten cells.
func TestDrawSpans(t *testing.T) {
	sp := func(start, end time.Duration, mark string) span {
		return span{start: ago(start), end: ago(end), mark: mark, fill: func(a, b time.Time) (string, string) { return "█", "" }}
	}
	const h = time.Hour
	note := sp(8*h, 0, "p")
	note.note = "bob"
	long := note
	long.note = "a-long-name"
	final := span{start: ago(4 * h), end: ago(4 * h), mark: "■"}
	for name, c := range map[string]struct {
		spans []span
		want  string
	}{
		"nothing":                         {nil, "          "},
		"whole":                           {[]span{sp(10*h, 0, "p")}, "p█████████"},
		"on the boundaries":               {[]span{sp(10*h, 5*h, "a"), sp(5*h, 0, "p")}, "a████p████"},
		"over, and nothing after it":      {[]span{sp(10*h, 5*h, "a")}, "a████     "},
		"inside a cell":                   {[]span{sp(10*h, 5*h-1, "a"), sp(5*h-1, 0, "p")}, "a████p████"},
		"began before the window":         {[]span{sp(30*h, 5*h, "a"), sp(5*h, 0, "p")}, "a████p████"},
		"over before the window":          {[]span{sp(30*h, 11*h, "a")}, "          "},
		"begins after the window":         {[]span{sp(-h, -2*h, "a")}, "          "},
		"ends after the window":           {[]span{sp(3*h, -2*h, "a")}, "       a██"},
		"begins now":                      {[]span{sp(10*h, 0, "a"), sp(0, 0, "p")}, "a████████p"},
		"the last in a cell wins":         {[]span{sp(10*h, 5*h, "a"), sp(5*h, 5*h-time.Minute, "p"), sp(5*h-time.Minute, 0, "r")}, "a████r████"},
		"a final mark, then nothing":      {[]span{sp(10*h, 4*h, "p"), final}, "p█████■   "},
		"a gap before it was created":     {[]span{sp(2*h, 0, "n")}, "        n█"},
		"a note that fits":                {[]span{note}, "  pbob████"},
		"a note that doesn't":             {[]span{long}, "  p███████"},
		"a note that would hide the fill": {[]span{{start: ago(4 * h), end: t0, mark: "p", note: "bob", fill: note.fill}}, "      p███"},
		"a note beside another's cell":    {[]span{sp(10*h, 8*h, "a"), {start: ago(8 * h), end: ago(5 * h), mark: "p", note: "bob", fill: note.fill}, sp(5*h, 0, "r")}, "a█p██r████"},
	} {
		if got := drawSpans(c.spans, 10, ago(10*h), t0); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// L3: a cell is worked when whoever the task waits on had a turn in it, a gap when they had none, and
// neither when their turns aren't known. The states read without colours.
func TestTaskLane(t *testing.T) {
	bar := func(f *fake, k *task.Task, prepare func(*App)) string {
		t.Helper()
		h := newOpts(t, f, 100, 24, Options{})
		if prepare != nil {
			prepare(h.a)
		}
		return h.a.taskLane(k).draw(10, ago(10*time.Hour), t0)
	}
	f := teamOfFour(0)
	f.snap.Turns = append(f.snap.Turns[:0:0], turn("cox-builder-1", 6*time.Hour, 10), turn("cox-builder-1", 90*time.Minute, 10), turn("reviewer", 150*time.Minute, 10))
	k := history("T-1", "cox-builder-1", "reviewer", "10h human new", "8h o assigned owner cox-builder-1", "7h cox-builder-1 in-progress", "4h cox-builder-1 in-review")
	if got := bar(f, k, nil); got != "n░ap█░r█░░" { // the builder's turn 90m ago isn't the reviewer's
		t.Errorf("in review: %q", got)
	}
	if got := bar(f, k, func(a *App) { a.turnsIn = false }); got != "n░ap▒▒r▒▒▒" {
		t.Errorf("before the turns are read: %q", got)
	}
	f.snap.Agents[3].State = "remote"
	if got := bar(f, k, nil); got != "n░ap█░r█▒▒" { // its turn is from when it was local
		t.Errorf("a remote reviewer: %q", got)
	}
	f.snap.Agents[3].State = "running"
	k.Reviewer = "human"
	if got := bar(f, k, nil); got != "n░ap█░r▒▒▒" {
		t.Errorf("the human reviews: %q", got)
	}
	// What the amendment asks: new, done and waiting are one grey, and still differ.
	k = history("T-1", "cox-builder-1", "reviewer", "9h human new", "5h o closed")
	if got := bar(f, k, nil); got != " n░░░■    " {
		t.Errorf("closed: %q", got)
	}
	// QA is done by whoever ends it.
	k = history("T-1", "cox-builder-1", "reviewer", "10h o in-qa", "2h reviewer qa-failed")
	if got := bar(f, k, nil); got != "q░░░░░░█f░" {
		t.Errorf("qa: %q", got)
	}
	// Two owners: each part says whose it is, where it fits.
	k = history("T-1", "reviewer", "", "10h o assigned owner bob", "4h o assigned owner reviewer")
	k.History[0].From = task.New
	h := newOpts(t, f, 100, 24, Options{})
	if got := h.a.taskLane(k).draw(30, ago(10*time.Hour), t0); !strings.HasPrefix(got, "abob") || !strings.Contains(got, "areviewer") {
		t.Errorf("two owners: %q", got)
	}
	marks := map[string]string{}
	for _, s := range task.States {
		if m := stateLook(s).mark; m == "" || ansi.StringWidth(m) != 1 {
			t.Errorf("%s has mark %q", s, m)
		} else if o := marks[m]; o != "" && !(o == task.Approved && s == task.QAPassed) && !(o == task.Accepted && s == task.Closed) {
			t.Errorf("%s and %s share %q", o, s, m)
		} else {
			marks[m] = s
		}
	}
}

// L4: the colours, one of each kind.
func TestTimelineColours(t *testing.T) {
	defer SetColorProfile(termenv.TrueColor)()
	const green, yellow, grey = "38;2;0;255;0", "38;2;255;255;0", "38;2;128;128;128"
	h := newOpts(t, stripTeam(), 100, 24, Options{})
	draw := func(id string) string { return h.a.taskLane(h.a.taskByID(id)).draw(24, ago(24*time.Hour), t0) }
	if d := draw("T-2"); !strings.Contains(d, green) || strings.Contains(d, yellow) {
		t.Errorf("in progress: %q", d)
	}
	if d := draw("T-3"); !strings.Contains(d, yellow) || !strings.Contains(d, grey) { // the mark, then the gap
		t.Errorf("in review: %q", d)
	}
	// The review alone: the gap isn't in the review's colour.
	if d := h.a.taskLane(h.a.taskByID("T-3")).draw(24, ago(150*time.Minute), t0); !strings.Contains(d, grey) {
		t.Errorf("a gap in the review: %q", d)
	}
	if d := draw("T-1"); strings.Contains(d, green) || strings.Contains(d, yellow) || !strings.Contains(d, grey) { // Q7
		t.Errorf("accepted isn't dim: %q", d)
	}
}

// L5 (Q6): the plan lane is the plan most tasks are linked to.
func TestPlanLane(t *testing.T) {
	mk := func(path string, n int) *plan.Plan {
		p := &plan.Plan{Path: path, Name: path}
		for i := range n {
			p.Slices = append(p.Slices, plan.Slice{ID: fmt.Sprintf("B%d", i+1)})
		}
		return p
	}
	link := func(p, id, state string) *task.Task {
		return &task.Task{ID: "T-1", State: state, Spec: p + "#" + id, Created: t0}
	}
	f := teamOfFour(0)
	f.snap.Plans = []*plan.Plan{mk("a.md", 3), mk("b.md", 6), mk("c.md", 6)}
	h := newOpts(t, f, 100, 24, Options{})
	lane := func(ks ...*task.Task) (lane, bool) { h.a.snap.Tasks = ks; return h.a.planLane() }
	if _, ok := lane(link("a.md", "b9", task.New), link("other.md", "b1", task.New)); ok {
		t.Error("a plan nothing is linked to has a lane")
	}
	l, _ := lane(link("a.md", "b1", task.New), link("b.md", "B1", task.Accepted), link("b.md", "b2", task.InProgress),
		link("b.md", "b3", task.InReview), link("b.md", "b4", task.Assigned), link("c.md", "b1", task.New))
	if l.label != "PLAN" || l.text != "1/6 b.md" {
		t.Errorf("%q %q", l.label, l.text)
	}
	for w, want := range map[int]string{
		6:  "▰▓▓▱▱▱",
		20: "▰▰ ▓▓ ▓▓ ▱▱ ▱▱ ▱▱   ",
		36: "B1▰▰▰ B2▓▓▓ B3▓▓▓ B4▱▱▱ B5▱▱▱ B6▱▱▱ ",
		4:  "▰▓▓…",
	} {
		if got := l.draw(w, ago(time.Hour), t0); got != want {
			t.Errorf("%d cells: %q, want %q", w, got, want)
		}
	}
	// Two tasks for one slice are two links; equal plans: the first.
	if l, _ := lane(link("a.md", "b1", task.New), link("b.md", "b1", task.Closed), link("b.md", "b1", task.New)); l.text != "0/6 b.md" {
		t.Errorf("most links: %q", l.text)
	}
	if l, _ := lane(link("c.md", "b1", task.New), link("b.md", "b1", task.New)); l.text != "0/6 b.md" {
		t.Errorf("a tie: %q", l.text)
	}
}

// L6: each unfinished Loop of the team's remote agents has a lane from its creation on.
func TestLoopLanes(t *testing.T) {
	f := teamOfFour(0)
	f.snap.Coxswain = "cox"
	f.snap.Agents[1].State = "remote"
	loop := func(agent, phase string, created time.Duration) coxswain.Loop {
		return coxswain.Loop{Name: agent + phase, Phase: phase, Iteration: 3, Created: ago(created), Labels: map[string]string{coxswain.AgentLabel: agent}}
	}
	f.snap.Loops = []coxswain.Loop{loop("cox-builder-2", "Failed", 9*time.Hour), loop("cox-builder-2", "Verifying", 5*time.Hour), loop("someone-else", "Verifying", time.Hour)}
	h := newOpts(t, f, 100, 24, Options{})
	ls := h.a.loopLanes()
	if len(ls) != 1 || ls[0].label != "LOOP" || ls[0].text != "Verifying · cox-builder-2 · 5h" {
		t.Fatalf("%+v", ls)
	}
	if got := ls[0].draw(40, ago(10*time.Hour), t0); got != strings.Repeat(" ", 20)+"▸iteration 3"+strings.Repeat("▒", 8) {
		t.Errorf("%q", got)
	}
	h.a.snap.LoopsErr = "timeout"
	if ls := h.a.loopLanes(); len(ls) != 0 {
		t.Errorf("stale Loops: %+v", ls)
	}
}

// L7: which lanes get the lines there are.
func TestPickLanes(t *testing.T) {
	mk := func(kind string, n int) (out []lane) {
		for i := range n {
			out = append(out, lane{key: fmt.Sprint(kind, i)})
		}
		return out
	}
	for _, c := range []struct {
		tasks, loops, plans, n int
		want                   string
		more                   int
	}{
		{1, 0, 0, 4, "t0", 0},
		{9, 0, 0, 4, "t0 t1 t2 t3", 5},
		{9, 0, 1, 4, "t0 t1 t2 p0", 6},
		{9, 3, 1, 4, "t0 t1 l0 p0", 9},
		{9, 3, 1, 2, "t0 p0", 11},
		{0, 3, 1, 2, "l0 p0", 2},
		{0, 0, 1, 4, "p0", 0},
		{1, 5, 0, 4, "t0 l0 l1 l2", 2},
		{3, 1, 1, 1, "t0", 3},
		{0, 0, 0, 4, "", 0},
	} {
		got, more := pickLanes(mk("t", c.tasks), mk("l", c.loops), mk("p", c.plans), c.n)
		var keys []string
		for _, l := range got {
			keys = append(keys, l.key)
		}
		if s := strings.Join(keys, " "); s != c.want || more != c.more {
			t.Errorf("%+v: %q, %d more", c, s, more)
		}
	}
}

// L8: the strip shows from 90 columns and a body of 14 lines (21 in all), is the first thing to go, and
// comes back.
func TestStripWhere(t *testing.T) {
	shown := func(h *harness) bool { return len(stripLines(t, h)) > 0 }
	for _, c := range []struct {
		w, h int
		o    Options
		want bool
	}{
		{90, 21, Options{}, true}, {89, 21, Options{}, false}, {90, 20, Options{}, false},
		{90, 21, Options{Timeline: "auto"}, true}, {200, 60, Options{Timeline: "off"}, false},
		{90, 17, Options{Headless: true}, true}, {90, 16, Options{Headless: true}, false},
		{90, 21, Options{Activity: "panel"}, true}, {120, 21, Options{}, true}, {119, 21, Options{}, true},
	} {
		if got := shown(newOpts(t, stripTeam(), c.w, c.h, c.o)); got != c.want {
			t.Errorf("%dx%d %+v: shown %v", c.w, c.h, c.o, got)
		}
	}
	h := newOpts(t, stripTeam(), 120, 30, Options{})
	table := func() int { return strings.Count(h.view(), "\n│") }
	with := table()
	for _, size := range [][2]int{{120, 20}, {80, 30}} {
		h.w, h.h = size[0], size[1]
		h.send(tea.WindowSizeMsg{Width: h.w, Height: h.h})
		if shown(h) {
			t.Errorf("%v: the strip stays", size)
		}
	}
	h.w, h.h = 120, 30
	h.send(tea.WindowSizeMsg{Width: h.w, Height: h.h})
	if !shown(h) || table() != with {
		t.Error("the strip doesn't come back")
	}
	// Only under :agents, and not when the team has nothing to show.
	h.cmd("tasks")
	if shown(h) {
		t.Error(":tasks has a strip")
	}
	f := teamOfFour(0)
	f.snap.Tasks = nil
	if h := newOpts(t, f, 120, 30, Options{}); shown(h) {
		t.Error("an empty strip")
	}
	// A list or a form over the table gets the room; a one-line filter doesn't make the strip jump.
	h = newOpts(t, stripTeam(), 120, 21, Options{})
	h.keys("/")
	if !shown(h) {
		t.Error("gone while filtering")
	}
	h.key(tea.KeyEsc)
	h.keys(":")
	h.lacks(" PLAN ", "now")
	h.key(tea.KeyEsc)
	h.keys("m")
	h.lacks("now")
}

// L9: at every size the frame is whole, the agents all show, and beside the panel the strip has the full width.
func TestStripFrame(t *testing.T) {
	for w := stripFrom; w <= 200; w++ {
		for _, hgt := range []int{21, 23, 40} {
			h := newOpts(t, stripTeam(), w, hgt, Options{})
			ls := stripLines(t, h)
			if len(ls) != 4 { // three tasks and the axis
				t.Fatalf("%dx%d: %d lines\n%s", w, hgt, len(ls), h.view())
			}
			for i, l := range ls {
				if ansi.StringWidth(l) != w {
					t.Fatalf("%dx%d: line %d is %d wide: %q", w, hgt, i, ansi.StringWidth(l), l)
				}
			}
			if !strings.HasPrefix(ls[0], " T-3 ") || !strings.HasPrefix(ls[1], " T-2 ") || !strings.HasPrefix(ls[2], " T-1 ") || !strings.Contains(ls[3], "now") {
				t.Fatalf("%dx%d:\n%s", w, hgt, strings.Join(ls, "\n"))
			}
			h.has("cox-builder-1", "cox-builder-2", "orchestrator", "reviewer")
		}
	}
	// More agents leave the strip fewer lines, but never fewer than three.
	f := stripTeam()
	for i := range 8 {
		f.snap.Agents = append(f.snap.Agents, AgentRow{Name: fmt.Sprintf("extra-%d", i), State: "running"})
	}
	h := newOpts(t, f, 100, 21, Options{})
	if ls := stripLines(t, h); len(ls) != 3 || !strings.Contains(ls[2], "+1 more") {
		t.Errorf("%q", ls)
	}
	for i := range 9 { // and never more than five
		f.snap.Tasks = append(f.snap.Tasks, history(fmt.Sprintf("T-%d", 10+i), "", "", "40h human new"))
	}
	if ls := stripLines(t, newOpts(t, f, 100, 50, Options{})); len(ls) != 5 || !strings.Contains(ls[4], "+8 more") {
		t.Errorf("%q", ls)
	}
}

// L10 (Q7): open tasks first, the last updated at the top; finished ones after them while the window holds them.
func TestStripOrder(t *testing.T) {
	f := stripTeam()
	f.snap.Tasks = append(f.snap.Tasks, history("T-4", "x", "", "90h human new", "80h o assigned owner x"), history("T-5", "x", "", "90h human new", "30h o closed"))
	h := newOpts(t, f, 100, 40, Options{})
	keys := func() (out []string) {
		from, to := h.a.span(h.a.stripAt)
		for _, k := range h.a.timelineTasks(from, to) {
			out = append(out, k.ID)
		}
		return out
	}
	if got := strings.Join(keys(), " "); got != "T-3 T-2 T-4 T-1" {
		t.Errorf("24h: %s", got)
	}
	h.keys("-")
	if got := strings.Join(keys(), " "); got != "T-3 T-2 T-4 T-1 T-5" {
		t.Errorf("48h: %s", got)
	}
}

// L11: [ and ] move the window by a quarter of it, + and - change its length; the axis says which.
func TestStripKeys(t *testing.T) {
	h := newOpts(t, stripTeam(), 100, 24, Options{})
	axis := func() string { ls := stripLines(t, h); return ls[len(ls)-1] }
	clock := func(d time.Duration) string { return ago(d).Local().Format("15:04") }
	day := func(d time.Duration) string { return ago(d).Local().Format("Mon 15:04") }
	want := func(what string, parts ...string) {
		t.Helper()
		l, at := axis(), 0
		for _, p := range parts {
			i := strings.Index(l[at:], p)
			if i < 0 {
				t.Fatalf("%s: no %q in order in %q", what, p, l)
			}
			at += i + len(p)
		}
	}
	want("at first", clock(24*time.Hour), clock(18*time.Hour), clock(12*time.Hour), clock(6*time.Hour), "now", "24h")
	h.keys("]") // there is nothing after now
	want("at now", "now", "24h")
	h.keys("[")
	want("back", day(30*time.Hour), day(24*time.Hour), "24h, 6h back")
	if strings.Contains(axis(), "now") {
		t.Errorf("now is off the strip: %q", axis())
	}
	h.keys("[[[[[") // the oldest task is 30h old
	want("at the oldest", "24h, 6h back")
	h.keys("]")
	h.keys("+")
	want("closer", clock(12*time.Hour), "now", "12h")
	h.keys("+")
	want("closest", "now", "12h")
	h.keys("---")
	want("furthest", day(7*24*time.Hour), "now", "7d")
	h.keys("-")
	want("furthest", "now", "7d")
	if got := h.f.calls; !slices.Equal(got, []string{"load", "load"}) { // a pure drawing of the snapshot
		t.Errorf("the strip called the backend: %q", got)
	}
	// Another project begins at now.
	h.keys("++[")
	h.send(switchedMsg{name: "other", snap: h.f.snap})
	want("switched", "now")
	h = newOpts(t, stripTeam(), 100, 24, Options{TimelineWindow: 48 * time.Hour})
	want("[ui] timeline_window", "now", "48h")
	// Without a strip the keys do nothing.
	h = newOpts(t, stripTeam(), 80, 24, Options{})
	h.keys("[[-J")
	h.w = 100
	h.send(tea.WindowSizeMsg{Width: 100, Height: 24})
	want("hidden", "now", "24h")
}

// L11b: time passes while a frame is drawn; the strip still ends at now.
func TestStripClockMoves(t *testing.T) {
	h := newOpts(t, stripTeam(), 100, 24, Options{})
	h.a.opts.Now = func() time.Time { h.now = h.now.Add(time.Millisecond); return h.now }
	if ls := stripLines(t, h); !strings.Contains(ls[len(ls)-1], "now") || !strings.Contains(ls[0], "▏") {
		t.Errorf("%q", ls)
	}
	h.keys("+[") // three hours back, well over a cell
	if ls := stripLines(t, h); strings.Contains(ls[len(ls)-1], "now") || strings.Contains(ls[0], "▏") {
		t.Errorf("back: %q", ls)
	}
}

// L12 (Q5): J and K select a lane, enter opens it; without one enter is the pane, as ever.
func TestStripOpen(t *testing.T) {
	f := stripTeam()
	f.snap.Coxswain = "cox"
	f.snap.Agents[1].State = "remote"
	f.snap.Loops = []coxswain.Loop{{Name: "l", Phase: "Verifying", Created: ago(time.Hour), Labels: map[string]string{coxswain.AgentLabel: "cox-builder-2"}}}
	f.snap.Plans = []*plan.Plan{{Path: "p.md", Name: "p", Slices: []plan.Slice{{ID: "B1"}}}}
	f.snap.Tasks[1].Spec = "p.md#b1"
	marked := func(h *harness) string {
		for _, l := range stripLines(t, h) {
			if strings.HasPrefix(l, ">") {
				return strings.Fields(l[1:])[0]
			}
		}
		return ""
	}
	open := func(keys string) *harness {
		h := newOpts(t, f, 120, 40, Options{})
		h.keys(keys)
		h.key(tea.KeyEnter)
		return h
	}
	for keys, want := range map[string]string{"": "cox-builder-1", "J": "task T-3", "JJ": "task T-2", "JJK": "task T-3", "JK": "task T-3",
		"JJJ": "cox-builder-2", "JJJJ": "Slices(p)", "K": "Slices(p)", "Jj": "cox-builder-2", "KJJ": "Slices(p)"} {
		if h := open(keys); !strings.Contains(strings.ToLower(h.a.Current()), strings.ToLower(want)) && !strings.Contains(strings.Join(h.f.calls, "|"), "describe "+want) {
			t.Errorf("%q then enter: %s %q", keys, h.a.Current(), h.f.calls)
		}
	}
	h := newOpts(t, f, 120, 40, Options{})
	if marked(h) != "" {
		t.Error("a lane is selected from the start")
	}
	h.keys("J")
	if marked(h) != "T-3" {
		t.Errorf("J: %q", marked(h))
	}
	h.key(tea.KeyEsc)
	if marked(h) != "" || h.a.Current() != "Agents(all)[4]" {
		t.Errorf("esc: %q in %s", marked(h), h.a.Current())
	}
	h.keys("J")
	h.f.snap.Tasks = h.f.snap.Tasks[:2] // T-3 is gone
	h.send(tickMsg{})
	h.key(tea.KeyEnter)
	h.has("Agents(all)", "is no longer on the strip")
}

// L12b: d on a selected task lane is its diff (spec §2 A); on another lane there is none, and with no lane
// selected d describes the agent.
func TestStripDiff(t *testing.T) {
	f := stripTeam()
	f.snap.Plans = []*plan.Plan{{Path: "p.md", Name: "p", Slices: []plan.Slice{{ID: "B1"}}}}
	f.snap.Tasks[1].Spec = "p.md#b1"
	for keys, want := range map[string]string{"d": "describe agent cox-builder-1", "Jd": "diff T-3", "Jjd": "describe agent cox-builder-2"} {
		h := newOpts(t, f, 120, 40, Options{})
		h.f.calls = nil
		h.keys(keys)
		if h.f.count(want) != 1 {
			t.Errorf("%q: %q", keys, h.f.calls)
		}
	}
	h := newOpts(t, f, 120, 40, Options{})
	h.keys("Kd")
	h.has("Agents(all)", "only a task has a diff")
}

// L12c: the strip's keys are its own, are in the help, and are text while a filter is typed.
func TestStripKeysFree(t *testing.T) {
	mine := []string{"[", "]", "+", "=", "-", "J", "K"}
	var taken []string
	for _, b := range agentsRes.bindings {
		taken = append(taken, b.key)
	}
	for _, s := range agentsRes.sorts {
		taken = append(taken, s.key)
	}
	for _, g := range globalKeys {
		taken = append(taken, strings.Split(g.key, "/")...)
	}
	for _, k := range mine {
		if slices.Contains(taken, k) {
			t.Errorf("%s has another use on :agents", k)
		}
	}
	h := newOpts(t, stripTeam(), 120, 40, Options{})
	h.keys("/[JK]-+")
	h.has("/[JK]-+█", "now", " 24h ")
	h.lacks(">T-3")
	h.key(tea.KeyEsc)
	h.keys("?")
	h.has("Timeline earlier/later", "Timeline closer/wider", "Select a timeline line", "Diff of the selected task")
}

// L13: the strip as it looks, without colours.
func TestStripGolden(t *testing.T) {
	utc := time.Local
	time.Local = time.UTC
	defer func() { time.Local = utc }()
	f := stripTeam()
	f.snap.Plans = []*plan.Plan{{Path: "p.md", Name: "PLAN-BETA", Slices: []plan.Slice{{ID: "B1"}, {ID: "B2"}, {ID: "B3"}}}}
	f.snap.Tasks[0].Spec, f.snap.Tasks[1].Spec = "p.md#b1", "p.md#b2"
	golden(t, "timeline", newOpts(t, f, 120, 24, Options{}).view())
}
