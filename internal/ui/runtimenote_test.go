package ui

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// movedTeam is teamOfFour with one agent fallen back, one switched, and one switched to coxswain.
// cox-builder-1 is the one that burns.
func movedTeam(burnAlert int) *fake {
	f := teamOfFour(burnAlert)
	f.snap.Agents[0].Runtime = "claude-code (fallback)"
	f.snap.Agents[3].Runtime = "pi (switched)"
	f.snap.Agents = append(f.snap.Agents, AgentRow{Name: "far", Persona: "builder", State: "remote", Status: "busy", Runtime: "coxswain (switched)"})
	return f
}

// tableLines are the rows of :agents by agent, without colours or the panel. Names may be cut.
func tableLines(t *testing.T, h *harness) map[string]string {
	t.Helper()
	out := map[string]string{}
	all := strings.Split(ansi.Strip(h.view()), "\n")
	at := slices.IndexFunc(all, func(l string) bool { return strings.HasPrefix(l, "│ NAME") })
	if at < 0 || len(all) < at+1+len(h.f.snap.Agents) {
		t.Fatalf("no table in\n%s", h.view())
	}
	for i, ag := range h.f.snap.Agents {
		out[ag.Name] = all[at+1+i]
	}
	return out
}

var burningNote = regexp.MustCompile(`\(burning(, (fallback|switched))?\)`)

// D229: whoever runs on another runtime than configured says so once at every width: in RUNTIME, or in
// STATUS when that column is gone.
func TestRuntimeNote(t *testing.T) {
	for _, activity := range []string{"column", "auto"} {
		for _, colours := range []termenv.Profile{termenv.Ascii, termenv.TrueColor} {
			for _, alert := range []int{0, 1000} {
				both := 0 // from this width on, the agent with both notes shows both
				for w := 60; w <= 220; w++ {
					if colours != termenv.Ascii && w%10 != 0 { // the layout doesn't depend on them
						continue
					}
					restore := SetColorProfile(colours)
					h := newOpts(t, movedTeam(alert), w, 20, Options{Activity: activity})
					lines, header, view := tableLines(t, h), agentsHeader(t, h), h.view()
					restore()
					runtime := strings.Contains(header, "RUNTIME")
					for name, word := range map[string]string{"cox-builder-1": "fallback", "reviewer": "switched", "far": "switched", "cox-builder-2": "", "orchestrator": ""} {
						l := lines[name]
						n := strings.Count(l, "fallback") + strings.Count(l, "switched")
						if name == "cox-builder-1" && alert > 0 {
							if !burningNote.MatchString(l) {
								t.Errorf("%s, width %d: burning is cut: %s", activity, w, l)
							}
							if n == 0 && both == 0 {
								continue
							}
							if both == 0 {
								both = w
							}
						}
						want := 1
						if word == "" {
							want = 0
						}
						if n != want || strings.Count(l, word) < want {
							t.Errorf("%s, burn_alert %d, width %d: %s says it %d times: %s", activity, alert, w, name, n, l)
						}
						if runtime && word != "" && !strings.Contains(l, " ("+word+")") {
							t.Errorf("%s, width %d: not in RUNTIME: %s", activity, w, l)
						}
						if runtime && strings.Contains(l, "busy ("+word) {
							t.Errorf("%s, width %d: in STATUS beside RUNTIME: %s", activity, w, l)
						}
					}
					for _, l := range strings.Split(view, "\n") {
						if p := ansi.Strip(l); strings.HasPrefix(p, "│") && ansi.StringWidth(l) != w {
							t.Errorf("%s, width %d: a line of %d: %s", activity, w, ansi.StringWidth(l), p)
						}
					}
				}
				if alert > 0 && colours == termenv.Ascii && both != bothNotesFrom {
					t.Errorf("%s: both notes from %d columns, want %d", activity, both, bothNotesFrom)
				}
			}
		}
	}
}

// bothNotesFrom is where movedTeam's burning agent has room for "busy (burning, fallback)" too.
const bothNotesFrom = 83

// D229: what the note costs. The columns go in D223's order, nothing is cut at 80, and the meter
// keeps its 20 cells.
func TestRuntimeNoteColumns(t *testing.T) {
	for _, alert := range []int{0, 1000} {
		meterFrom, twenty := 0, false
		for w := 220; w >= 60; w-- {
			h := newOpts(t, movedTeam(alert), w, 20, Options{Activity: "column"})
			n := cells(tableLines(t, h)["cox-builder-1"])
			if n != 0 && (n < 20 || n > 40) {
				t.Errorf("width %d: %d cells", w, n)
			}
			twenty = twenty || n == 20
			if n > 0 {
				meterFrom = w
			}
		}
		if want := map[int]int{0: 104, 1000: 113}[alert]; meterFrom != want || !twenty {
			t.Errorf("burn_alert %d: ACTIVITY from %d columns, want %d (20 cells seen: %v)", alert, meterFrom, want, twenty)
		}
		h := newOpts(t, movedTeam(alert), 80, 20, Options{Activity: "column"})
		if l := tableLines(t, h)["cox-builder-1"]; !strings.Contains(l, "cox-builder-1 ") || !strings.Contains(l, "claude-opus-5-6 ") {
			t.Errorf("burn_alert %d: cut at 80 columns: %s", alert, l)
		}
	}
	var order []string
	for w := 220; w >= 60; w-- {
		got := " " + agentsHeader(t, newOpts(t, movedTeam(0), w, 20, Options{Activity: "column"})) + " "
		for _, c := range []string{"AGE", "RESTARTS", "COST", "RUNTIME", "ACTIVE", "PERSONA", "ACTIVITY", "TOKENS"} {
			if !strings.Contains(got, " "+c+" ") && !slices.Contains(order, c) {
				order = append(order, c)
			}
		}
	}
	if got := strings.Join(order, " "); got != "AGE RESTARTS COST RUNTIME ACTIVE PERSONA ACTIVITY TOKENS" {
		t.Errorf("dropped in the order %s", got)
	}
}

// D229: a plan to approve is a note as well, and wins like burning does.
func TestRuntimeNoteRemote(t *testing.T) {
	f := remoteFixture(coxLoop("cox-b-t-5-1", "AwaitingApproval", t0))
	h := newOpts(t, f, 110, 20, Options{Activity: "off"})
	h.lacks("RUNTIME")
	h.has("(approve plan, switched)")
	h = newOpts(t, f, 64, 20, Options{Activity: "off"})
	h.has("(approve plan)")
	h.lacks("switched")
}

// D229: the note is only how the row is drawn: the filter and the sort see the row as before.
func TestRuntimeNoteFilterAndSort(t *testing.T) {
	for _, w := range []int{80, 220} {
		h := newOpts(t, movedTeam(0), w, 20, Options{Activity: "column"})
		h.keys("S")
		if got := h.rowKeys(); got != "cox-builder-1,cox-builder-2,reviewer,far,orchestrator" {
			t.Errorf("width %d, sorted: %s", w, got)
		}
		h.keys("/switched")
		h.key(tea.KeyEnter)
		if got := h.rowKeys(); got != "reviewer,far" {
			t.Errorf("width %d, filtered: %s", w, got)
		}
	}
}

// D229: a dropped RUNTIME stays away when the wider STATUS drops a column that is wider still.
func TestRuntimeNoteOnceWithWidePersona(t *testing.T) {
	for w := 60; w <= 220; w++ {
		f := teamOfFour(0)
		for i := range f.snap.Agents {
			f.snap.Agents[i].Persona, f.snap.Agents[i].Runtime = "integration-test-engineer", "pi"
		}
		f.snap.Agents[3].Runtime = "pi (switched)"
		h := newOpts(t, f, w, 20, Options{Activity: "column"})
		if l := tableLines(t, h)["reviewer"]; strings.Count(l, "switched") != 1 {
			t.Errorf("width %d: %s", w, l)
		}
	}
}

// D229: nothing of the note stays behind when the terminal grows or the agent is back on its own runtime.
func TestRuntimeNoteLeavesNothing(t *testing.T) {
	size := func(h *harness, w int) { h.send(tea.WindowSizeMsg{Width: w, Height: 20}) }
	h := newOpts(t, movedTeam(1000), 80, 20, Options{Activity: "column"})
	h.has("busy (switched)")
	size(h, 200)
	if got, want := h.view(), newOpts(t, movedTeam(1000), 200, 20, Options{Activity: "column"}).view(); got != want {
		t.Errorf("after growing:\n%s\nwant\n%s", got, want)
	}
	size(h, 80)
	h.f.snap.Agents[0].Runtime, h.f.snap.Agents[3].Runtime, h.f.snap.Agents[4].Runtime = "claude-code", "claude-code", "coxswain"
	h.send(tickMsg{})
	h.lacks("fallback", "switched")
	if got := agentsHeader(t, h); strings.Contains(h.view(), "STATUS           ") {
		t.Errorf("STATUS is still as wide as the note: %s", got)
	}
}

// D229: where STATUS needs more than there is, it is cut before the names are gone.
func TestLongStatusLeavesNames(t *testing.T) {
	f := movedTeam(1000)
	f.snap.Agents[0].Alert = "stalled 1h25m"
	h := newOpts(t, f, 60, 20, Options{Activity: "column"})
	if l := tableLines(t, h)["cox-builder-1"]; !strings.Contains(l, "cox-b… ") || !strings.Contains(l, "busy (stalled 1h2") {
		t.Error(l)
	}
}
