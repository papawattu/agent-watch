package ui

import (
	"cmp"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"agent-watch/internal/coxswain"
	"agent-watch/internal/plan"
	"agent-watch/internal/task"
	"agent-watch/internal/usage"
)

// The timeline (D226): tasks, Loops and a plan as lanes over one stretch of time. It is drawn from the
// snapshot alone. The strip under :agents is timeline() with the lanes that fit; :timeline is the same
// with every lane (D227).

const (
	stripFrom   = 90 // the narrowest terminal, and the lowest body, that has the strip
	stripBody   = 14
	stripLeast  = 3 // lines, with the axis
	stripMost   = 5
	sliceLabels = 6 // cells per slice from which its ID shows
)

var timelineWindows = []time.Duration{12 * time.Hour, 24 * time.Hour, 48 * time.Hour, 7 * 24 * time.Hour}

// The fills of a lane's cells.
const (
	filled  = "█" // whoever the task waits on had a turn
	gap     = "░" // they had none, or it waits on nobody in particular
	unknown = "▒" // their turns aren't known: a remote agent, the human, or not read yet
)

// segment is a stretch of a task's history with one state and one owner.
type segment struct {
	start, end   time.Time
	state, owner string
	by           string // who ended it; "" = it goes on
}

// taskSegments cuts t's history where its state or its owner changes. The last segment goes on until
// now, but a finished task's is a moment.
func taskSegments(t *task.Task, now time.Time) []segment {
	first := ""
	for _, e := range t.History {
		if first = newOwner(e); first != "" {
			break
		}
	}
	cur := segment{start: t.Created, state: t.State}
	if first == "" { // nothing says when it got its owner
		cur.owner = t.Owner
	}
	if len(t.History) > 0 {
		cur.start, cur.state = t.History[0].At, t.History[0].To
		if o := newOwner(t.History[0]); o != "" {
			cur.owner = o
		}
	}
	var out []segment
	for i, e := range t.History {
		if i == 0 {
			continue
		}
		owner := cmp.Or(newOwner(e), cur.owner)
		state := cmp.Or(e.To, cur.state)
		if state == cur.state && owner == cur.owner {
			continue
		}
		cur.end, cur.by = e.At, e.By
		out = append(out, cur)
		cur = segment{start: e.At, state: state, owner: owner}
	}
	cur.end = now
	if finished(cur.state) || cur.end.Before(cur.start) {
		cur.end = cur.start
	}
	return append(out, cur)
}

// newOwner is the owner an event gives a task (task.Board.Assign's note), or "".
func newOwner(e task.Event) string {
	name, ok := strings.CutPrefix(e.Note, "owner ")
	if !ok || strings.Contains(name, " ") || (e.To != e.From && e.To != task.Assigned) {
		return ""
	}
	return name
}

func finished(state string) bool { return !(&task.Task{State: state}).Open() }

// look is how a state is drawn: the mark on its first cell, which tells it without colours, and its style.
type look struct{ mark, style string }

func stateLook(state string) look {
	switch state {
	case task.New:
		return look{"n", "timeline.new"}
	case task.Assigned:
		return look{"a", "timeline.assigned"}
	case task.InProgress:
		return look{"p", "timeline.progress"}
	case task.InReview:
		return look{"r", "timeline.review"}
	case task.InQA:
		return look{"q", "timeline.review"}
	case task.ChangesRequested:
		return look{"c", "timeline.failed"}
	case task.QAFailed:
		return look{"f", "timeline.failed"}
	case task.Blocked:
		return look{"b", "timeline.failed"}
	case task.Approved, task.QAPassed:
		return look{"✓", ""}
	case task.Accepted, task.Closed:
		return look{"■", "timeline.done"}
	case task.Rejected:
		return look{"✗", "timeline.done"}
	}
	return look{"?", ""}
}

// waitsOn is whose turn it is in s; "" is nobody in particular.
func (s segment) waitsOn(reviewer string) string {
	switch s.state {
	case task.Assigned, task.InProgress, task.ChangesRequested, task.QAFailed:
		return s.owner
	case task.InReview:
		return reviewer
	case task.InQA: // the task doesn't say who; whoever ended it did it
		return s.by
	}
	return ""
}

// span is a stretch of a lane as it is drawn.
type span struct {
	start, end time.Time
	mark       string // on its first cell
	style      string // the mark's and the note's, a name in styles
	note       string // after the mark, when the span has room
	yields     bool   // begins a cell later when its first has another span's mark
	// fill is the character and the style of a cell that covers a to b. nil = only the mark.
	fill func(a, b time.Time) (ch, style string)
}

// drawSpans draws the spans, which are in order, on w cells that cover from to to. The first cell of a
// span has its mark, so of several that begin in one cell the last one shows.
func drawSpans(spans []span, w int, from, to time.Time) string {
	if w <= 0 || !to.After(from) {
		return ""
	}
	type cell struct {
		ch, style string
		mark      bool
	}
	cells := make([]cell, w)
	length := to.Sub(from)
	at := func(t time.Time) int { return min(max(int(t.Sub(from)*time.Duration(w)/length), 0), w-1) }
	edge := func(i int) time.Time { return from.Add(length * time.Duration(i) / time.Duration(w)) }
	for _, s := range spans {
		if s.start.After(to) || (s.start.Before(from) && !s.end.After(from)) {
			continue
		}
		start, end := s.start, s.end
		if start.Before(from) {
			start = from
		}
		if end.After(to) {
			end = to
		}
		first, last := at(start), at(start)
		if end.After(start) {
			last = at(end.Add(-1))
		}
		if s.yields && cells[first].mark {
			if first++; first > last {
				continue
			}
		}
		for i := first; i <= last && s.fill != nil; i++ {
			a, b := edge(i), edge(i+1)
			if a.Before(start) {
				a = start
			}
			if b.After(end) {
				b = end
			}
			cells[i].ch, cells[i].style = s.fill(a, b)
			cells[i].mark = false
		}
		cells[first] = cell{s.mark, s.style, true}
		if n := []rune(s.note); len(n) > 0 && len(n)+1 < last-first+1 {
			for i, r := range n {
				cells[first+1+i] = cell{string(r), s.style, true}
			}
		}
	}
	var b, run strings.Builder
	var cur cell
	flush := func() {
		if run.Len() == 0 {
			return
		}
		if cur.ch == "" {
			b.WriteString(run.String())
		} else {
			b.WriteString(styles[cur.style].Bold(cur.style == "").Reverse(cur.mark).Render(run.String()))
		}
		run.Reset()
	}
	for i, c := range cells {
		if i > 0 && (c.style != cur.style || c.mark != cur.mark || (c.ch == "") != (cur.ch == "")) {
			flush()
		}
		cur = c
		run.WriteString(cmp.Or(c.ch, " "))
	}
	flush()
	return b.String()
}

// lane is one line of the timeline.
type lane struct {
	key, label, text string // text is after the bar
	task             string // the task's ID, if it is one's
	draw             func(w int, from, to time.Time) string
	open             func(a *App) tea.Cmd
}

func (l lane) diff(a *App) tea.Cmd {
	if l.task == "" {
		a.flashError("only a task has a diff")
		return nil
	}
	return a.push(newDiff(l.task))
}

func (a *App) agent(name string) (AgentRow, bool) {
	for _, ag := range a.snap.Agents {
		if ag.Name == name {
			return ag, true
		}
	}
	return AgentRow{}, false
}

// workTimes is when each agent had a turn, in order.
func workTimes(turns []usage.Turn) map[string][]time.Time {
	out := map[string][]time.Time{}
	for _, t := range turns {
		out[t.Agent] = append(out[t.Agent], t.Time)
	}
	for _, ts := range out {
		slices.SortFunc(ts, time.Time.Compare)
	}
	return out
}

// worked is the fill of a cell from a to b that waits on who.
func (a *App) worked(who string, from, to time.Time) string {
	if who == "" {
		return gap
	}
	if !a.turnsIn {
		return unknown
	}
	ts := a.work[who]
	i := sort.Search(len(ts), func(i int) bool { return !ts[i].Before(from) })
	if i < len(ts) && ts[i].Before(to) {
		return filled
	}
	// A remote agent may have turns from when it was local, but its work now isn't among them.
	if ag, ok := a.agent(who); ag.State == "remote" || (!ok && len(ts) == 0) {
		return unknown
	}
	return gap
}

// workFill fills a span that waits on who: in style, but idle where they had no turn.
func (a *App) workFill(who, style, idle string) func(from, to time.Time) (string, string) {
	return func(from, to time.Time) (string, string) {
		ch := a.worked(who, from, to)
		if ch == gap {
			return ch, idle
		}
		return ch, style
	}
}

func (a *App) taskLane(t *task.Task) lane {
	segs := taskSegments(t, a.now())
	done := !t.Open()
	owners := map[string]bool{}
	for _, s := range segs {
		if s.owner != "" {
			owners[s.owner] = true
		}
	}
	var spans []span
	was := ""
	for _, s := range segs {
		lk, idle := stateLook(s.state), "timeline.waiting"
		if done { // Q7: finished tasks stay, dimmed
			lk.style, idle = "timeline.done", "timeline.done"
		}
		sp := span{start: s.start, end: s.end, mark: lk.mark, style: lk.style}
		if len(owners) > 1 && s.owner != was {
			sp.note = s.owner
		}
		was = s.owner
		if !finished(s.state) {
			sp.fill = a.workFill(s.waitsOn(t.Reviewer), lk.style, idle)
		}
		spans = append(spans, sp)
	}
	last := segs[len(segs)-1]
	since := last.start
	for i := len(segs) - 1; i >= 0 && segs[i].state == last.state; i-- { // a new owner isn't a new state
		since = segs[i].start
	}
	text := t.State
	if who := cmp.Or(last.waitsOn(t.Reviewer), t.Owner); who != "" {
		text += " · " + who
	}
	id := t.ID
	return lane{key: "task " + id, label: id, task: id, text: text + " · " + age(a.now(), since),
		draw: func(w int, from, to time.Time) string { return drawSpans(spans, w, from, to) },
		open: func(a *App) tea.Cmd { return a.push(newDescribe("task", id)) }}
}

// timelineTasks are the open tasks, the last updated first, then the finished ones that from to to still holds.
func (a *App) timelineTasks(from, to time.Time) []*task.Task {
	var ts []*task.Task
	for _, t := range a.snap.Tasks {
		if t.Open() || (!t.Updated.Before(from) && !t.Created.After(to)) {
			ts = append(ts, t)
		}
	}
	slices.SortStableFunc(ts, func(x, y *task.Task) int {
		if x.Open() != y.Open() {
			if x.Open() {
				return -1
			}
			return 1
		}
		return y.Updated.Compare(x.Updated)
	})
	return ts
}

// stint is a stretch of a task that waited on one agent.
type stint struct {
	segment
	task string
}

// over says whether s shows rather than o where an agent had both: what is only assigned gives way, then
// the last begun shows.
func (s stint) over(o stint) bool {
	if x, y := s.state == task.Assigned, o.state == task.Assigned; x != y {
		return y
	}
	return s.start.After(o.start)
}

// flatten makes stints that overlap into ones that follow each other, with the one that shows in each.
func flatten(all []stint) []stint {
	var cuts []time.Time
	for _, s := range all {
		cuts = append(cuts, s.start, s.end)
	}
	slices.SortFunc(cuts, time.Time.Compare)
	var out []stint
	was := -1 // the stint the last of out is part of
	for i := 1; i < len(cuts); i++ {
		from, to := cuts[i-1], cuts[i]
		if !to.After(from) {
			continue
		}
		best := -1
		for j, s := range all {
			if !s.start.After(from) && !s.end.Before(to) && (best < 0 || s.over(all[best])) {
				best = j
			}
		}
		switch {
		case best < 0:
		case best == was:
			out[len(out)-1].end = to
		default:
			s := all[best]
			s.start, s.end = from, to
			out = append(out, s)
		}
		was = best
	}
	return out
}

// agentLanes are a lane for each agent, then for whoever else a task waited on between from and to.
func (a *App) agentLanes(from, to time.Time) []lane {
	now := a.now()
	shown, open := map[string][]stint{}, map[string][]stint{}
	for _, t := range a.snap.Tasks {
		for _, s := range taskSegments(t, now) {
			who := s.waitsOn(t.Reviewer)
			if who == "" {
				continue
			}
			if s.end.After(from) && s.start.Before(to) {
				shown[who] = append(shown[who], stint{s, t.ID})
			}
			if s.by == "" {
				open[who] = append(open[who], stint{s, t.ID})
			}
		}
	}
	var names, others []string
	for _, ag := range a.snap.Agents {
		names = append(names, ag.Name)
	}
	for who := range shown {
		if !slices.Contains(names, who) {
			others = append(others, who)
		}
	}
	slices.Sort(others)
	var out []lane
	for _, who := range append(names, others...) {
		out = append(out, a.agentLane(who, flatten(shown[who]), open[who], now))
	}
	return out
}

// agentLane is who's lane: stints in order, · where there is none, and what waits on them now. now is
// the one the stints were cut with: a later one would add a · after a stint that goes on.
func (a *App) agentLane(who string, stints, open []stint, now time.Time) lane {
	var spans []span
	var at time.Time
	free := func(until time.Time) {
		if until.After(at) {
			spans = append(spans, span{start: at, end: until, mark: "·", style: "timeline.waiting", yields: true,
				fill: a.workFill(who, "timeline.waiting", "timeline.waiting")})
		}
	}
	for _, s := range stints {
		free(s.start)
		lk := stateLook(s.state)
		spans = append(spans, span{start: s.start, end: s.end, mark: lk.mark, style: lk.style, note: s.task,
			fill: a.workFill(who, lk.style, "timeline.waiting")})
		at = s.end
	}
	free(now)
	text := "no task"
	if len(open) > 0 {
		best := open[0]
		for _, s := range open[1:] {
			if s.over(best) {
				best = s
			}
		}
		text = best.task + " " + best.state + " · " + age(now, best.start)
		if n := len(open) - 1; n > 0 {
			text += fmt.Sprintf(" · +%d", n)
		}
	}
	return lane{key: "agent " + who, label: who, text: text,
		draw: func(w int, from, to time.Time) string { return drawSpans(spans, w, from, to) },
		open: func(a *App) tea.Cmd {
			if _, ok := a.agent(who); !ok {
				a.flashError(who + " isn't an agent of this team")
				return nil
			}
			return a.openPane(who)
		}}
}

// loopLanes are the unfinished Loops of the team's remote agents, the newest first. The snapshot has
// only the phase a Loop is in now, so a lane is one span in its colour.
func (a *App) loopLanes() []lane {
	if a.snap.Coxswain == "" || a.snap.LoopsErr != "" {
		return nil
	}
	var ls []coxswain.Loop
	for _, l := range a.snap.Loops {
		if ag, ok := a.agent(l.Labels[coxswain.AgentLabel]); ok && ag.State == "remote" && !finishedPhase(l.Phase) {
			ls = append(ls, l)
		}
	}
	slices.SortStableFunc(ls, func(x, y coxswain.Loop) int { return y.Created.Compare(x.Created) })
	var out []lane
	for _, l := range ls {
		agent, style := l.Labels[coxswain.AgentLabel], phaseStyle(l.Phase)
		sp := span{start: l.Created, end: a.now(), mark: "▸", style: style, note: fmt.Sprintf("iteration %d", l.Iteration),
			fill: func(_, _ time.Time) (string, string) { return unknown, style }}
		out = append(out, lane{key: "loop " + l.Namespace + "/" + l.Name, label: "LOOP",
			text: dash(l.Phase) + " · " + agent + " · " + age(a.now(), l.Created),
			draw: func(w int, from, to time.Time) string { return drawSpans([]span{sp}, w, from, to) },
			open: func(a *App) tea.Cmd { return a.openPane(agent) }})
	}
	return out
}

func phaseStyle(phase string) string {
	switch phase {
	case "Verifying":
		return "loop.verify"
	case "Delivering":
		return "loop.deliver"
	}
	if s := loopStyle(phase); s != "busy" {
		return s
	}
	return "loop.build"
}

func (a *App) planLanes() []lane {
	if l, ok := a.planLane(); ok {
		return []lane{l}
	}
	return nil
}

// planLane is the plan with the most linked tasks (Q6), the first of equals.
func (a *App) planLane() (lane, bool) {
	linked := map[string]int{}
	for _, t := range a.snap.Tasks {
		if t.Spec != "" {
			linked[strings.ToLower(t.Spec)]++
		}
	}
	var best *plan.Plan
	most := 0
	for _, p := range a.snap.Plans {
		n := 0
		for _, s := range p.Slices {
			n += linked[strings.ToLower(plan.SpecFor(p.Path, s.ID))]
		}
		if n > most {
			best, most = p, n
		}
	}
	if best == nil {
		return lane{}, false
	}
	done, total := best.Progress(a.snap.Tasks)
	name := best.Name
	return lane{key: "plan", label: "PLAN", text: fmt.Sprintf("%d/%d %s", done, total, name),
		draw: func(w int, _, _ time.Time) string { return drawSlices(best, a.snap.Tasks, w) },
		open: func(a *App) tea.Cmd { return a.push(newTable(slicesRes, name, "")) }}, true
}

// drawSlices draws a plan's slices as cells of one width, with their IDs where there is room.
func drawSlices(p *plan.Plan, tasks []*task.Task, w int) string {
	each := min(w/len(p.Slices), 2*sliceLabels)
	space := 1 // between two slices
	if each < 3 {
		each, space = max(each, 1), 0
	}
	var b strings.Builder
	for _, s := range p.Slices {
		ch, style := "▱", "slice.pending"
		if t := p.Linked(tasks, s.ID); t != nil {
			switch t.State {
			case task.Accepted, task.Closed:
				ch, style = "▰", "slice.done"
			case task.New, task.Assigned, task.Rejected:
			default: // started
				ch, style = "▓", "slice.active"
			}
		}
		n, label := each-space, ""
		if each >= sliceLabels && ansi.StringWidth(s.ID) < n {
			label = s.ID
		}
		b.WriteString(styles[style].Render(label + strings.Repeat(ch, n-ansi.StringWidth(label))))
		b.WriteString(strings.Repeat(" ", space))
	}
	return fit(b.String(), w)
}

// pickLanes shares n lines out: one is the plan's when there are two, half of the rest at most are the
// Loops' unless the tasks leave more, and the tasks have the others. more is how many tasks and Loops
// don't show.
func pickLanes(tasks, loops, plans []lane, n int) (out []lane, more int) {
	if n < 2 && len(tasks)+len(loops) > 0 {
		plans = nil
	}
	rest := max(n-len(plans), 0)
	nl := min(len(loops), max(rest/2, rest-len(tasks)))
	nt := min(len(tasks), rest-nl)
	out = append(append(append(out, tasks[:nt]...), loops[:nl]...), plans...)
	return out, len(tasks) - nt + len(loops) - nl
}

// timeline draws the lanes from first on, on at most lines lines of w cells, the last of them the axis of
// from to to. selected is a lane's key; note goes beside the axis. The columns are as wide as all the
// lanes need, so they stay in place when first changes.
func (a *App) timeline(lanes []lane, first, lines, w int, from, to time.Time, selected, note string) []string {
	labelW, textW := 0, ansi.StringWidth(note)
	for _, l := range lanes {
		labelW, textW = max(labelW, ansi.StringWidth(l.label)), max(textW, ansi.StringWidth(l.text))
	}
	textW = min(textW, w/3)
	bar := w - labelW - textW - 5 // the margins, a space each side of the bar, and the now marker
	if bar <= 0 {
		return nil
	}
	now := a.now().Sub(to) < to.Sub(from)/time.Duration(bar) // the clock has moved on since to was read
	edge := " "
	if now {
		edge = frameStyle.Render("▏")
	}
	var out []string
	for _, l := range lanes[first:min(len(lanes), first+max(lines-1, 0))] {
		margin, st := " ", labelStyle
		if l.key == selected {
			margin, st = ">", labelStyle.Reverse(true)
		}
		out = append(out, margin+st.Render(fit(l.label, labelW))+" "+l.draw(bar, from, to)+edge+" "+styles[""].Render(fit(l.text, textW))+" ")
	}
	return append(out, strings.Repeat(" ", labelW+2)+headerStyle.Render(axis(bar, from, to, now))+"  "+labelStyle.Render(fit(note, textW))+" ")
}

// axis labels every quarter of w cells, and now when it is the right edge.
func axis(w int, from, to time.Time, now bool) string {
	layout := "15:04"
	if !now || to.Sub(from) > 24*time.Hour {
		layout = "Mon 15:04"
	}
	var b strings.Builder
	for q := range 4 {
		next := (q + 1) * w / 4
		if q == 3 && now {
			next = max(w-3, 0)
		}
		b.WriteString(fit(from.Add(to.Sub(from)*time.Duration(q)/4).Local().Format(layout), next-q*w/4))
	}
	if now {
		b.WriteString("now")
	}
	return fit(b.String(), w)
}

// The strip under :agents.

// stripOn says whether the strip has the room and the view to show in. It goes by the body without the
// line a filter or a prompt takes, so typing one doesn't make it jump; a list or a form over the table
// has its lines.
func (a *App) stripOn() bool {
	t, ok := a.top().(*tableView)
	return ok && t.res == agentsRes && a.opts.Timeline != "off" && a.w >= stripFrom && a.fullBody() >= stripBody &&
		a.mode != command && a.mode != composing && !a.choosing()
}

// period is the stretch of time a timeline shows: how far before now it ends, and its window when a key
// changed it. was is the window before W made it a week.
type period struct{ back, zoom, was time.Duration }

func (a *App) window(p period) time.Duration {
	return cmp.Or(p.zoom, a.opts.TimelineWindow, 24*time.Hour)
}

func (a *App) span(p period) (from, to time.Time) {
	to = a.now().Add(-p.back)
	return to.Add(-a.window(p)), to
}

// spell is p as the axis' note has it.
func (a *App) spell(p period) string {
	s := spell(a.window(p))
	if p.back > 0 {
		s += ", " + spell(p.back) + " back"
	}
	return s
}

// periodKey moves p by a quarter of its window with [ and ], and changes the window with + and -.
func (a *App) periodKey(p *period, k string) bool {
	switch k {
	case "[":
		if from, _ := a.span(*p); from.After(a.oldest()) {
			p.back += a.window(*p) / 4
		}
	case "]":
		p.back = max(p.back-a.window(*p)/4, 0)
	case "+", "=", "-":
		i := slices.Index(timelineWindows, a.window(*p))
		if k == "-" {
			i++
		} else {
			i--
		}
		p.zoom = timelineWindows[min(max(i, 0), len(timelineWindows)-1)]
	default:
		return false
	}
	return true
}

// stripLanes are the lanes the strip shows, and how many tasks and Loops it doesn't. It takes the lines
// the agents leave, 3 to 5 with the axis.
func (a *App) stripLanes() ([]lane, int) {
	if !a.stripOn() {
		return nil, 0
	}
	lines := min(max(a.fullBody()-1-len(a.snap.Agents), stripLeast), stripMost)
	from, to := a.span(a.stripAt)
	plans := a.planLanes()
	ts := a.timelineTasks(from, to)
	var tasks []lane
	for _, t := range ts[:min(len(ts), lines-1)] { // no more than can show: this runs for every frame
		tasks = append(tasks, a.taskLane(t))
	}
	lanes, more := pickLanes(tasks, a.loopLanes(), plans, lines-1)
	return lanes, more + len(ts) - len(tasks)
}

// strip is the strip's lines, none when it doesn't show.
func (a *App) strip() []string {
	lanes, more := a.stripLanes()
	if len(lanes) == 0 {
		return nil
	}
	note := a.spell(a.stripAt)
	if more > 0 {
		note += fmt.Sprintf(" · +%d more", more)
	}
	from, to := a.span(a.stripAt)
	return a.timeline(lanes, 0, len(lanes)+1, a.w, from, to, a.lane, note)
}

// spell is whole hours as [ui] timeline_window has them: 48h, 7d.
func spell(d time.Duration) string {
	if d > 48*time.Hour && d%(24*time.Hour) == 0 {
		return fmt.Sprintf("%dd", d/(24*time.Hour))
	}
	return fmt.Sprintf("%dh", d/time.Hour)
}

// stripKey handles the strip's keys on :agents (Q5).
func (a *App) stripKey(k string) (tea.Cmd, bool) {
	switch k {
	case "j", "k", "down", "up", "pgdown", "pgup", "g", "G", "home", "end": // back to the table
		a.lane = ""
		return nil, false
	case "[", "]", "+", "=", "-", "J", "K", "enter", "d":
	default:
		return nil, false
	}
	lanes, _ := a.stripLanes()
	if len(lanes) == 0 {
		return nil, false
	}
	if a.periodKey(&a.stripAt, k) {
		return nil, true
	}
	at := slices.IndexFunc(lanes, func(l lane) bool { return l.key == a.lane })
	switch k {
	case "J":
		a.lane = lanes[min(at+1, len(lanes)-1)].key
	case "K":
		if at < 0 {
			at = len(lanes)
		}
		a.lane = lanes[max(at-1, 0)].key
	case "enter", "d": // the table's, unless a lane is selected
		if a.lane == "" {
			return nil, false
		}
		if at < 0 {
			_, name, _ := strings.Cut(a.lane, " ")
			a.flashError(cmp.Or(name, "the plan") + " is no longer on the strip")
			a.lane = ""
			return nil, true
		}
		if k == "enter" {
			return lanes[at].open(a), true
		}
		return lanes[at].diff(a), true
	}
	return nil, true
}

// oldest is when the first task or Loop began: there is nothing to see before it.
func (a *App) oldest() time.Time {
	out := a.now()
	for _, t := range a.snap.Tasks {
		if t.Created.Before(out) {
			out = t.Created
		}
	}
	for _, l := range a.snap.Loops {
		if l.Created.Before(out) {
			out = l.Created
		}
	}
	return out
}

var stripHints = []hint{{"[ ]", "Timeline earlier/later"}, {"+ -", "Timeline closer/wider"}, {"J K", "Select a timeline line; then"},
	{"enter", "Open the selected line"}, {"d", "Diff of the selected task"}, {"esc", "Back to the table"}}

// :timeline (D227): a table whose rows are lanes, so the cursor, the filter and scrolling are every view's.

const byAgent = "by agent" // the view's scope after g

var timelineRes *resource

func init() {
	timelineRes = &resource{
		name: "Timeline", crumb: "timeline",
		none:  "nothing then: [ goes back, - shows more time",
		empty: func(string) string { return "no agents" },
		rows: func(a *App, scope string) []row {
			from, to := a.span(a.viewAt)
			var lanes []lane
			if scope == byAgent {
				lanes = a.agentLanes(from, to)
			} else {
				for _, t := range a.timelineTasks(from, to) {
					lanes = append(lanes, a.taskLane(t))
				}
			}
			var out []row
			for _, l := range append(append(lanes, a.loopLanes()...), a.planLanes()...) {
				out = append(out, row{key: l.key, cells: []string{l.label, l.text}, data: l})
			}
			return out
		},
		draw: drawTimeline,
		keys: timelineKey,
		bindings: []binding{
			{hint{"enter", "Open"}, func(a *App, _ *tableView, r row) tea.Cmd { return r.data.(lane).open(a) }},
			{hint{"d", "Diff"}, func(a *App, _ *tableView, r row) tea.Cmd { return r.data.(lane).diff(a) }},
			{hint{"g", "By agent/task"}, nil},
			{hint{"W", "Week"}, nil},
			{hint{"[ ]", "Earlier/Later"}, nil},
			{hint{"+ -", "Closer/Wider"}, nil},
		},
	}
}

func drawTimeline(a *App, v *tableView, w, h int) []string {
	if len(v.rows) == 0 {
		return []string{labelStyle.Render(fit(" "+v.emptyText(a), w))}
	}
	v.scroll(h - 1)
	lanes := make([]lane, len(v.rows))
	for i, r := range v.rows {
		lanes[i] = r.data.(lane)
	}
	from, to := a.span(a.viewAt)
	return a.timeline(lanes, v.offset, h, w, from, to, v.key, a.spell(a.viewAt))
}

// timelineKey handles the keys of :timeline that need no lane. g is its grouping (Q4), so only home is
// the top here.
func timelineKey(a *App, v *tableView, k string) bool {
	const week = 7 * 24 * time.Hour
	p := &a.viewAt
	switch k {
	case "g":
		if v.scope == "" {
			v.scope = byAgent
		} else {
			v.scope = ""
		}
		v.move(0)
		v.key = ""
	case "W":
		if w := a.window(*p); w != week {
			p.was, p.zoom = w, week
		} else {
			p.zoom = cmp.Or(p.was, 24*time.Hour)
		}
	default:
		if !a.periodKey(p, k) {
			return false
		}
	}
	v.recompute(a)
	return true
}
