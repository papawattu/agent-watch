package ui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"agent-watch/internal/coxswain"
)

// panelTeam is teamOfFour with context windows. cox-builder-1's last turn fills its context for 90%
// and reviewer's for 25%; orchestrator has no turns, cox-builder-2 an unknown window.
func panelTeam(burnAlert int) *fake {
	f := teamOfFour(burnAlert)
	for i, w := range []int64{2_222_222, 0, 200_000, 200_000} {
		f.snap.Agents[i].ContextWindow = w
	}
	f.snap.ContextHandoff = 80
	return f
}

// sides are the frame's lines from the box on, cut where the panel begins.
func sides(t *testing.T, h *harness, w int) (left, right []string) {
	t.Helper()
	for _, l := range strings.Split(ansi.Strip(h.view()), "\n") {
		if !strings.ContainsAny(string([]rune(l + " ")[0]), "┌│└") {
			continue
		}
		r := []rune(l)
		if len(r) != w || ansi.StringWidth(l) != w {
			t.Fatalf("width %d: a line of %d: %s", w, ansi.StringWidth(l), l)
		}
		left, right = append(left, string(r[:w-panelWidth])), append(right, string(r[w-panelWidth:]))
	}
	return left, right
}

func panelLine(t *testing.T, h *harness, w int, agent string) string {
	t.Helper()
	left, right := sides(t, h, w)
	for i, l := range left {
		if strings.Contains(l, " "+agent+" ") || strings.Contains(l, ">"+agent+" ") {
			return strings.TrimSpace(strings.Trim(right[i], "│"))
		}
	}
	t.Fatalf("no %s in\n%s", agent, h.view())
	return ""
}

// P1 (Q3, D224): auto is the panel from 120 columns and the column below; the others are what they say.
func TestPanelWhere(t *testing.T) {
	for _, c := range []struct {
		mode          string
		w             int
		panel, column bool
	}{
		{"", 119, false, true}, {"", 120, true, false}, {"auto", 119, false, true}, {"auto", 200, true, false},
		{"panel", 119, false, false}, {"panel", 120, true, false},
		{"column", 119, false, true}, {"column", 200, false, true},
		{"off", 119, false, false}, {"off", 200, false, false},
	} {
		h := newOpts(t, panelTeam(0), c.w, 20, Options{Activity: c.mode})
		if panel, column := strings.Contains(h.view(), " Activity "), strings.Contains(h.view(), "ACTIVITY 1h"); panel != c.panel || column != c.column {
			t.Errorf("%q at %d: panel %v, column %v", c.mode, c.w, panel, column)
		}
	}
	// Only :agents has it, and it comes back with the view.
	h := newOpts(t, panelTeam(0), 160, 20, Options{})
	h.keys("t")
	h.lacks(" Activity ")
	h.key(tea.KeyEsc)
	h.has(" Activity ")
}

// P2 (Q3, D224): the table is drawn narrower beside the panel, never under it, and what stays is whole.
func TestPanelTable(t *testing.T) {
	for w := panelFrom; w <= 220; w++ {
		for _, alert := range []int{0, 1000} {
			h := newOpts(t, panelTeam(alert), w, 20, Options{})
			left, right := sides(t, h, w)
			for i := range left {
				if l, r := []rune(left[i]), []rune(right[i]); !strings.ContainsRune("┐│┘", l[len(l)-1]) || !strings.ContainsRune("┌│└", r[0]) {
					t.Fatalf("width %d: the boxes don't meet: %s%s", w, left[i], right[i])
				}
			}
			h.has("cox-builder-1", "orchestrator", "claude-opus-5-6", "T-10", "TOKENS/MIN", "CONTEXT")
			if alert > 0 {
				h.has("busy (burning)")
			}
		}
	}
	for alert, want := range map[int]string{
		0:    "NAME PERSONA STATE STATUS TASK MODEL UNREAD TOKENS AGE",
		1000: "NAME STATE STATUS TASK MODEL UNREAD TOKENS ACTIVE",
	} {
		left, _ := sides(t, newOpts(t, panelTeam(alert), 120, 20, Options{}), 120)
		if got := strings.Join(strings.Fields(strings.Trim(left[1], "│")), " "); got != want {
			t.Errorf("120 columns, burn_alert %d:\n got %s\nwant %s", alert, got, want)
		}
	}
}

// P3 (D224): what a row says, without colours too.
func TestPanelRows(t *testing.T) {
	h := newOpts(t, panelTeam(0), 120, 20, Options{})
	for agent, want := range map[string]string{
		"cox-builder-1": "██████  2.00M ▓▓▓░  90%!", // at context_handoff or over: marked, not only coloured
		"cox-builder-2": "░░░░░░      0 ░░░░    -",  // an unknown window
		"orchestrator":  "░░░░░░      0 ░░░░    -",  // no turns
		"reviewer":      "░░░░░░      0 ▓░░░  25%",  // its turns are more than ten minutes old
	} {
		if got := panelLine(t, h, 120, agent); got != want {
			t.Errorf("%s: %q, want %q", agent, got, want)
		}
	}
	// peak: the team's highest rate is the full bar; burn: burn_alert is.
	f := panelTeam(4_000_000)
	f.snap.Turns = append(f.snap.Turns, turn("orchestrator", time.Minute, 100_000))
	if got := panelLine(t, newOpts(t, f, 120, 20, Options{}), 120, "orchestrator"); !strings.HasPrefix(got, "█░░░░░  10.0k") {
		t.Errorf("a little is never nothing: %q", got)
	}
	if got := panelLine(t, newOpts(t, f, 120, 20, Options{ActivityBurn: true}), 120, "cox-builder-1"); !strings.HasPrefix(got, "███░░░  2.00M") {
		t.Errorf("half of burn_alert: %q", got)
	}
	// Exactly at context_handoff is when the watcher asks.
	f = panelTeam(0)
	f.snap.ContextHandoff = 90
	newOpts(t, f, 120, 20, Options{}).has("90%!")
	f.snap.ContextHandoff = 91
	newOpts(t, f, 120, 20, Options{}).lacks("90%!")
	// Hand-offs off: nothing to warn of.
	f.snap.ContextHandoff = 0
	newOpts(t, f, 120, 20, Options{}).lacks("90%!")
	// A session's first turn is still to come: the last one's context says nothing.
	f = panelTeam(0)
	f.snap.Agents[0].Started = t0
	f.snap.Turns = f.snap.Turns[2:]
	if got := panelLine(t, newOpts(t, f, 120, 20, Options{}), 120, "cox-builder-1"); !strings.HasSuffix(got, "░░░░    -") {
		t.Errorf("restarted: %q", got)
	}
	// A stopped agent has no context.
	f = panelTeam(0)
	f.snap.Agents[0].State = "stopped"
	if got := panelLine(t, newOpts(t, f, 120, 20, Options{}), 120, "cox-builder-1"); !strings.HasSuffix(got, "░░░░    -") {
		t.Errorf("stopped: %q", got)
	}
}

// P4 (D224): the bar is red exactly when the row says burning, the context yellow exactly with its !.
func TestPanelColours(t *testing.T) {
	const yellow = "38;2;255;255;0"
	defer SetColorProfile(termenv.TrueColor)()
	panelPart := func(h *harness) string {
		l := agentLine(t, h, "cox-builder-1")
		return l[strings.LastIndex(l[:strings.Index(l, "█")], "│"):]
	}
	if p := panelPart(newOpts(t, panelTeam(1000), 120, 20, Options{})); red(p) != 6 || !strings.Contains(p[strings.Index(p, "2.00M"):], yellow) {
		t.Errorf("burning and full: %q", p)
	}
	// The team's peak, exactly at burn_alert: no note, so no red.
	f := panelTeam(2_000_000)
	f.snap.ContextHandoff = 95
	h := newOpts(t, f, 120, 20, Options{})
	h.lacks("burning")
	if p := panelPart(h); red(p) != 0 || strings.Contains(p[strings.Index(p, "2.00M"):], yellow) {
		t.Errorf("neither: %q", p)
	}
}

// P5 (D224): the lines stay beside their agents, whatever the table does.
func TestPanelFollows(t *testing.T) {
	want := map[string]string{"cox-builder-1": "2.00M", "reviewer": "25%"}
	check := func(h *harness, what string, agents ...string) {
		t.Helper()
		for _, a := range agents {
			if got := panelLine(t, h, 120, a); !strings.Contains(got, want[a]) {
				t.Errorf("%s: %s has %q", what, a, got)
			}
		}
	}
	h := newOpts(t, panelTeam(0), 120, 20, Options{})
	h.keys("N")
	h.keys("N")
	check(h, "sorted down", "reviewer", "cox-builder-1")
	h.keys("B")
	h.has("TOKENS/MIN↑")
	check(h, "sorted by rate", "reviewer", "cox-builder-1")
	h.keys("B")
	h.has("TOKENS/MIN↓")
	// Two rows fit: the table scrolls to the cursor.
	h = newOpts(t, panelTeam(0), 120, 6, Options{})
	h.keys("G")
	h.lacks("cox-builder-1")
	check(h, "scrolled", "reviewer")
	// A note above the header moves the rows down.
	defer func() { agentsRes.note = nil }()
	agentsRes.note = func(*App, string) string { return "a note" }
	h = newOpts(t, panelTeam(0), 120, 20, Options{})
	h.has("a note")
	check(h, "below a note", "reviewer", "cox-builder-1")
	agentsRes.note = nil
	// A dialog covers the table, not the panel.
	h = newOpts(t, panelTeam(0), 120, 20, Options{})
	h.key(tea.KeyCtrlD)
	h.has("Confirm", "TOKENS/MIN")
	sides(t, h, 120)
}

// P6 (D224): a remote agent shows its Loop's phase and tokens: its turns aren't here.
func TestPanelRemote(t *testing.T) {
	f := panelTeam(0)
	f.snap.Coxswain = "cox"
	f.snap.Agents[1].State = "remote"
	loop := coxswain.Loop{Name: "l", Phase: "Verifying", Tokens: 1_200_000, Created: t0, Labels: map[string]string{coxswain.AgentLabel: "cox-builder-2"}}
	line := func() string {
		t.Helper()
		return panelLine(t, newOpts(t, f, 120, 20, Options{}), 120, "cox-builder-2")
	}
	if got := line(); got != "no Loop" {
		t.Errorf("no Loop: %q", got)
	}
	f.snap.Loops = []coxswain.Loop{loop}
	if got := line(); got != "▸ Verifying        1.20M" {
		t.Errorf("verifying: %q", got)
	}
	f.snap.Loops[0].Phase, f.snap.Loops[0].Tokens = "AwaitingApproval", 12_345_678
	if got := line(); got != "▸ AwaitingApprov… 12.35M" {
		t.Errorf("a long one: %q", got)
	}
	f.snap.LoopsErr = "timeout"
	if got := line(); got != "?" {
		t.Errorf("Loops unknown: %q", got)
	}
}

// P7 (T-4, D224): before the turns are read nothing is known, which isn't the same as nothing done.
func TestPanelPending(t *testing.T) {
	h := newOpts(t, panelTeam(0), 120, 20, Options{})
	h.a.turnsIn = false
	h.a.recomputeTop()
	if got := panelLine(t, h, 120, "cox-builder-1"); got != pending {
		t.Errorf("%q", got)
	}
}
