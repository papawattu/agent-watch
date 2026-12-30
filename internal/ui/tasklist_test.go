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
	"agent-watch/internal/task"
)

func ago(d time.Duration) time.Time { return t0.Add(-d) }

// inState is a task that came into state so long ago, a day after it was made. wait is what it waits
// for since a minute ago, "" for nothing.
func inState(id, state string, since time.Duration, wait string) *task.Task {
	k := &task.Task{ID: id, Title: "Title of " + id, State: state, Owner: "cox-builder-1", Reviewer: "reviewer", Created: ago(since + 24*time.Hour),
		History: []task.Event{{At: ago(since + 24*time.Hour), To: task.New}, {At: ago(since), From: "before", To: state}}}
	if wait != "" {
		k.History = append(k.History, task.Event{At: ago(time.Minute), From: state, To: state, Note: "waiting: " + wait})
	}
	return k
}

// listTeam is teamOfFour with the capabilities of its personas and one task or more in each group.
func listTeam() *fake {
	f := teamOfFour(0)
	f.snap.Personas = []PersonaRow{{Name: "builder", Caps: []string{"task.report"}}, {Name: "reviewer", Caps: []string{"review"}},
		{Name: "orchestrator", Caps: []string{"task.manage", "accept"}}}
	f.snap.Tasks = []*task.Task{
		inState("T-1", task.Accepted, time.Hour, ""),
		inState("T-2", task.InQA, time.Hour, ""),
		inState("T-3", task.InProgress, 14*time.Minute, ""),
		inState("T-4", task.InReview, 3*time.Hour, ""),
		inState("T-5", task.Blocked, 2*time.Hour, ""),
		inState("T-6", task.New, 9*time.Minute, "T-3 approved, then cox-builder-2"),
		inState("T-7", task.New, 20*time.Minute, ""),
		inState("T-8", task.Approved, 5*time.Hour, ""),
		inState("T-9", task.InProgress, time.Hour, "human: which colour?"),
		inState("T-10", task.Rejected, time.Hour, ""),
		inState("T-11", task.InQA, time.Hour, ""),
	}
	return f
}

// listLines are the frame's lines between the boxes and the crumbs line, without colours.
func listLines(t *testing.T, h *harness) []string {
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

// listedIDs are the tasks on the list, from the top.
func listedIDs(lines []string) string {
	var ids []string
	for _, l := range lines {
		if f := strings.Fields(l); len(f) > 1 && strings.HasPrefix(f[1], "T-") {
			ids = append(ids, f[1])
		}
	}
	return strings.Join(ids, " ")
}

// K1 (D237): every state has its group, its word, and who moves next.
func TestTaskStates(t *testing.T) {
	want := map[string]string{ // state: group word, who; without and with a wait
		task.New:              "waiting new, orchestrator | waiting waiting, after T-9 merged",
		task.Assigned:         "active assigned, cox-builder-1 | waiting waiting, after T-9 merged",
		task.InProgress:       "active building, cox-builder-1 | waiting waiting, after T-9 merged",
		task.InReview:         "active in review, reviewer | waiting waiting, after T-9 merged",
		task.ChangesRequested: "stuck changes requested, cox-builder-1 | stuck changes requested, after T-9 merged",
		task.Approved:         "active to merge, human | waiting waiting, after T-9 merged", // nobody here has merge or qa
		task.InQA:             "in QA in QA, human | in QA in QA, after T-9 merged",
		task.QAPassed:         "active to accept, orchestrator | waiting waiting, after T-9 merged",
		task.QAFailed:         "stuck QA failed, orchestrator | stuck QA failed, after T-9 merged",
		task.Blocked:          "stuck blocked, orchestrator | stuck blocked, after T-9 merged",
	}
	h := newWith(t, listTeam(), 100, 40)
	for _, state := range task.States {
		k := inState("T-1", state, time.Hour, "")
		if !k.Open() {
			if want[state] != "" {
				t.Errorf("%s is finished", state)
			}
			continue
		}
		show := func(k *task.Task) string {
			g, word := groupOf(k)
			return fmt.Sprintf("%s %s, %s", taskGroups[g].name, word, h.a.nextMove(k))
		}
		if got := show(k) + " | " + show(inState("T-1", state, time.Hour, "T-9 merged")); got != want[state] {
			t.Errorf("%s: %s, want %s", state, got, want[state])
		}
	}
	for wait, want := range map[string]string{"human: which colour?": "human", "the human's answer": "human", "a new API key": "a new API key"} {
		if got := h.a.nextMove(inState("T-1", task.InProgress, time.Hour, wait)); got != want {
			t.Errorf("waiting for %q: %s, want %s", wait, got, want)
		}
	}
	for _, state := range []string{task.Assigned, task.InReview} { // nobody to do it
		if got := h.a.nextMove(&task.Task{ID: "T-1", State: state}); got != "human" {
			t.Errorf("%s without an owner or a reviewer: %s", state, got)
		}
	}
	h.f.snap.Personas[0].Caps = append(h.f.snap.Personas[0].Caps, "merge")
	h.f.snap.Agents[1].State = "orphan" // not of the team any more
	h.f.snap.Agents = append(h.f.snap.Agents, AgentRow{Name: "ux", Persona: "builder", State: "stopped"})
	h.send(tickMsg{})
	if got := h.a.nextMove(inState("T-1", task.Approved, time.Hour, "")); got != "cox-builder-1, ux" {
		t.Errorf("two who merge: %s", got)
	}
}

// K2, D265: stuck and the human's first, then the rest, each by number; what is
// in QA is counted, what is finished isn't there.
func TestTaskListOrder(t *testing.T) {
	h := newWith(t, listTeam(), 120, 40)
	got := listLines(t, h)
	if ids := listedIDs(got); ids != "T-5 T-8 T-9 T-3 T-4 T-6 T-7" {
		t.Errorf("order: %s", ids)
	}
	if got[0] != " Tasks" || got[len(got)-2] != "" || got[len(got)-1] != " ● 3 active   ✗ 1 stuck   ○ 3 waiting   ◆ 2 in QA" {
		t.Errorf("heading and totals:\n%s", strings.Join(got, "\n"))
	}
	for _, want := range []string{" ✗ T-5  Title of T-5  blocked    orchestrator          2h", " ○ T-6  Title of T-6  waiting    after T-3 approved, the…   9m",
		" ○ T-9  Title of T-9  waiting    human                     1h"} {
		if !slices.ContainsFunc(got, func(l string) bool {
			return strings.Join(strings.Fields(l), " ") == strings.Join(strings.Fields(want), " ")
		}) {
			t.Errorf("no %q in\n%s", want, strings.Join(got, "\n"))
		}
	}
	// An amendment or a note isn't a new state; a task without a history has been there since it was made.
	k := inState("T-1", task.InProgress, 3*time.Hour, "")
	k.History = append(k.History, task.Event{At: ago(time.Minute), From: k.State, To: k.State, Note: "amend"}, task.Event{At: ago(time.Second), Note: "a note"})
	if got := inStateSince(k); got != ago(3*time.Hour) {
		t.Errorf("since %v", got)
	}
	if got := inStateSince(&task.Task{Created: ago(time.Hour)}); got != ago(time.Hour) {
		t.Errorf("no history: since %v", got)
	}
}

// K3: with less room fewer tasks show, then none; the agents always do. The totals count them all.
func TestTaskListRoom(t *testing.T) {
	for _, opts := range []Options{{}, {Crumbsless: true}, {Headless: true}} {
		was := 8
		for height := 40; height >= 8; height-- {
			h := newOpts(t, listTeam(), 100, height, opts)
			for _, ag := range h.f.snap.Agents {
				if room := h.a.fullBody(); room > len(h.f.snap.Agents) && !strings.Contains(ansi.Strip(h.view()), " "+ag.Name+" ") && !strings.Contains(ansi.Strip(h.view()), ">"+ag.Name+" ") {
					t.Fatalf("%+v, %d lines: no row for %s:\n%s", opts, height, ag.Name, h.view())
				}
			}
			list := h.a.taskList()
			n := 0
			if len(list) > 0 {
				n = len(strings.Fields(listedIDs(strings.Split(ansi.Strip(strings.Join(list, "\n")), "\n"))))
				last := ansi.Strip(list[len(list)-1])
				if !strings.HasPrefix(last, " ● 3 active   ✗ 1 stuck   ○ 3 waiting   ◆ 2 in QA") || strings.Contains(last, fmt.Sprintf("+%d more", 7-n)) != (n < 7) {
					t.Fatalf("%d lines, %d tasks: %s", height, n, last)
				}
				if n == 0 {
					t.Fatalf("%d lines: a list without tasks", height)
				}
				if spare := h.a.fullBody() - len(list) - 1 - len(h.f.snap.Agents); spare < 1 {
					t.Fatalf("%d lines: no spare line", height)
				}
			}
			if n > was || n < was-1 {
				t.Fatalf("%+v: %d tasks at %d lines, %d at one more", opts, n, height, was)
			}
			was = n
		}
		if was != 0 {
			t.Errorf("%+v: %d tasks at 8 lines", opts, was)
		}
	}
	// Typing a filter moves neither the list nor the table's rows.
	h := newWith(t, listTeam(), 100, 20)
	before := listLines(t, h)
	h.keys("/")
	if got := listLines(t, h); !slices.Equal(got, before) || len(got) == 0 {
		t.Errorf("while a filter is typed:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(before, "\n"))
	}
	h.has("│ orchestrator ", "│ reviewer ")
	h.key(tea.KeyEsc)
	h.keys(":") // the commands need the lines
	if h.a.taskList() != nil {
		t.Error("the list shows under the commands")
	}
}

// K4: on a narrow terminal the title is cut first, and the word never.
func TestTaskListWidths(t *testing.T) {
	f := listTeam()
	f.snap.Tasks[2].Title = "A long title that says a lot, 説明 and more, about what there is to do for this task and why"
	for w := 24; w <= 200; w++ {
		h := newWith(t, f, w, 40)
		row := ""
		for _, l := range listLines(t, h) {
			if strings.HasPrefix(l, " ● T-3 ") {
				row = l
			}
		}
		if !strings.Contains(row, " building") {
			t.Fatalf("%d columns: no word in %q", w, row)
		}
		whole := strings.Contains(row, "cox-builder-1") && strings.HasSuffix(strings.TrimRight(row, " "), "14m")
		if strings.Contains(row, "A long") && !whole {
			t.Errorf("%d columns: a title, but the rest is cut: %q", w, row)
		}
		if w >= 60 && !strings.Contains(row, "A long") {
			t.Errorf("%d columns: no title in %q", w, row)
		}
		if w == 200 && !strings.Contains(row, f.snap.Tasks[2].Title) {
			t.Errorf("the title is cut in %d columns: %q", w, row)
		}
	}
}

// K4b: agents write what a task waits for, and titles: a line break or an escape in one doesn't break the frame.
func TestTaskListOneLine(t *testing.T) {
	const bad = "T-9\n\n\tmerged\r\x1b[31m and\x1b[0m\x07 checked\v"
	f := listTeam()
	f.snap.Tasks = []*task.Task{inState("T-1", task.InProgress, time.Hour, bad), inState("T-2", task.InProgress, time.Hour, "")}
	f.snap.Tasks[1].Title = bad
	h := newWith(t, f, 160, 24)
	got := listLines(t, h) // fails when the frame is higher than the terminal
	if len(got) != 5 || !strings.Contains(got[1], " after T-9 merged and checked ") || !strings.Contains(got[2], " T-9 merged and checked  building") {
		t.Errorf("the list:\n%q", got)
	}
	if s := strings.Join(h.a.taskList(), ""); strings.ContainsAny(s, "\n\r\t\v\x07\x1b") {
		t.Errorf("control characters: %q", s)
	}
}

// K5: nothing to list: no open tasks, or the list is off, or another view. With only tasks in QA there
// are the totals.
func TestTaskListEmpty(t *testing.T) {
	f := listTeam()
	f.snap.Tasks = nil
	if got := listLines(t, newWith(t, f, 100, 40)); len(got) != 0 {
		t.Errorf("an empty board: %q", got)
	}
	f.snap.Tasks = listTeam().snap.Tasks[:1]
	if got := listLines(t, newWith(t, f, 100, 40)); len(got) != 0 {
		t.Errorf("only finished tasks: %q", got)
	}
	f.snap.Tasks = listTeam().snap.Tasks[:2]
	if got := listLines(t, newWith(t, f, 100, 40)); !slices.Equal(got, []string{" Tasks", " ● 0 active   ✗ 0 stuck   ○ 0 waiting   ◆ 1 in QA"}) {
		t.Errorf("only a task in QA: %q", got)
	}
	if got := listLines(t, newOpts(t, listTeam(), 100, 40, Options{TaskList: "off"})); len(got) != 0 {
		t.Errorf("off: %q", got)
	}
	h := newWith(t, listTeam(), 100, 40)
	h.cmd("tasks")
	if got := listLines(t, h); len(got) != 0 {
		t.Errorf("under :tasks: %q", got)
	}
}

// K6: the list has no keys; those of the timeline that was there are gone, and so is its view.
func TestTaskListNoKeys(t *testing.T) {
	h := newWith(t, listTeam(), 120, 40)
	before := h.view()
	for _, k := range []string{"J", "K", "[", "]", "+", "-", "="} {
		h.keys(k)
		if h.view() != before {
			t.Fatalf("%s changed the view:\n%s", k, h.view())
		}
	}
	h.keys("?")
	for _, l := range strings.Split(strings.ToLower(ansi.Strip(strings.Join(h.a.top().(*textView).lines, "\n"))), "\n") {
		if strings.Contains(l, "timeline") || strings.Contains(l, "<j k>") || strings.Contains(l, "<[ ]>") || strings.Contains(l, "<+ ->") {
			t.Errorf("the help has %q", l)
		}
	}
	h.key(tea.KeyEsc)
	h.f.texts["agent/cox-builder-1"] = "Name: cox-builder-1"
	h.keys("d")
	if got := h.a.Current(); got != "Describe(agent/cox-builder-1)" {
		t.Errorf("d opened %s", got)
	}
	h.key(tea.KeyEsc)
	h.key(tea.KeyEnter)
	if got := h.a.Current(); !strings.Contains(got, "cox-builder-1") {
		t.Errorf("enter opened %s", got)
	}
	for _, name := range []string{"timeline", "tl"} {
		h.cmd(name)
		h.has(fmt.Sprintf("unknown command %q", name))
		if ValidView(name) {
			t.Errorf("%s is a view", name)
		}
	}
}

// K7: a group's icon and word have its colour, and nothing is told by colour alone.
func TestTaskListColours(t *testing.T) {
	h := newWith(t, listTeam(), 120, 40)
	defer SetColorProfile(termenv.TrueColor)()
	view := strings.Join(h.a.taskList(), "\n")
	for g, words := range map[taskGroup][]string{groupActive: {"building ", "in review"}, groupStuck: {"blocked  "}, groupWaiting: {"waiting  ", "new      "}, groupQA: nil} {
		look := taskGroups[g]
		for _, s := range append(words, look.icon) {
			if !strings.Contains(view, styles[look.style].Render(s)) {
				t.Errorf("no %q in the colour of %s:\n%s", s, look.name, view)
			}
		}
	}
	seen := map[string]bool{}
	for _, look := range taskGroups {
		if seen[look.icon] || seen[look.style] {
			t.Errorf("%s shares its icon or its colour", look.name)
		}
		seen[look.icon], seen[look.style] = true, true
	}
}

// K8: the list as it looks, without colours.
func TestTaskListGolden(t *testing.T) {
	golden(t, "agents-tasks", newWith(t, listTeam(), 100, 26).view())
}

// D265, issue 32: with aw assigning, new tasks aren't the human's, and tasks are listed by number
// whatever their state and however long they have been in it.
func TestTaskListInOrder(t *testing.T) {
	ids := func(s Snapshot) string {
		a := &App{snap: s}
		ls, _ := a.openTasks()
		var out []string
		for _, l := range ls {
			out = append(out, l.id+":"+l.who)
		}
		return strings.Join(out, " ")
	}
	tasks := []*task.Task{inState("T-1", task.InProgress, time.Minute, ""), inState("T-2", task.New, time.Hour, ""), inState("T-3", task.Approved, 2*time.Hour, ""),
		inState("T-9", task.InReview, time.Second, ""), inState("T-10", task.New, 3*time.Hour, "")}
	if got, want := ids(Snapshot{Tasks: tasks, AwAssigns: true, AwMerges: true}), "T-1:cox-builder-1 T-2:aw T-3:aw T-9:reviewer T-10:aw"; got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	if got, want := ids(Snapshot{Tasks: tasks}), "T-2:human T-3:human T-10:human T-1:cox-builder-1 T-9:reviewer"; got != want {
		t.Errorf("without the rules\ngot  %s\nwant %s", got, want)
	}
	tasks[3].State = task.Blocked
	if got := ids(Snapshot{Tasks: tasks, AwAssigns: true, AwMerges: true}); !strings.HasPrefix(got, "T-9:") {
		t.Errorf("a stuck task isn't first: %s", got)
	}
}

// D268: a task that a Loop builds has its stage for its word, and the round and calls on a wide screen;
// the heading has how many tasks are merged. Without an answer from coxswain the stages aren't known.
func TestTaskListProgress(t *testing.T) {
	f := listTeam()
	f.snap.Project, f.snap.Coxswain = "p", "kc"
	f.snap.Loops = []coxswain.Loop{{Name: "cox-builder-1-t-3-2", Phase: "Implementing", Requests: 38, Created: ago(time.Minute),
		Labels: map[string]string{coxswain.AgentLabel: "cox-builder-1", coxswain.TaskLabel: "T-3", coxswain.ProjectLabel: "p"}}}
	line := func(ls []string) string {
		for _, l := range ls {
			if strings.Contains(l, " T-3 ") {
				return l
			}
		}
		return ""
	}
	got := listLines(t, newWith(t, f, 120, 40))
	if !strings.HasPrefix(got[0], " Tasks  ███░░░░░░░░░ 3/10 merged") || !strings.Contains(line(got), "✓▶···· build, round 2, 38 calls  cox-builder-1") {
		t.Errorf("wide:\n%s", strings.Join(got, "\n"))
	}
	if got := line(listLines(t, newWith(t, f, 80, 40))); !strings.Contains(got, "✓▶···· build") || strings.Contains(got, "calls") {
		t.Errorf("narrow: %s", got)
	}
	f.snap.LoopsErr = "no answer"
	if got := line(listLines(t, newWith(t, f, 120, 40))); !strings.Contains(got, "building") {
		t.Errorf("unreachable: %s", got)
	}
}
