package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"agent-watch/internal/coxswain"
	"agent-watch/internal/usage"
)

// The activity panel beside :agents (D224): how hard each agent works now and how full its context
// is, on the same line as its row in the table. It has no state of its own.

const (
	panelWidth = 28  // with its frame
	panelFrom  = 120 // the narrowest terminal that has it (Q3)

	rateBar, rateText = 6, 6 // "12.35M"
	ctxBar, ctxText   = 4, 5 // "100%!"
	panelCells        = rateBar + 1 + rateText + 1 + ctxBar + 1 + ctxText
)

// panelOn says whether the panel is on screen, columnOn whether the ACTIVITY column may be. auto is
// the panel where it fits, else the column.
func (a *App) panelOn() bool {
	t, ok := a.top().(*tableView)
	return ok && t.res.meter > 0 && a.w >= panelFrom && a.opts.Activity != "column" && a.opts.Activity != "off"
}

func (a *App) columnOn() bool {
	switch a.opts.Activity {
	case "column":
		return true
	case "panel", "off":
		return false
	}
	return !a.panelOn()
}

// gauge is one agent's line in the panel.
type gauge struct {
	pending bool   // the turns aren't read yet
	remote  string // a remote agent's text instead of the bars, and its Loop's tokens
	tokens  string

	rate    float64 // usage.Rate, as the burning note and B go by
	meter   activity
	context int // percent, as the watcher counts it; -1 = unknown
	handoff int // context_handoff; 0 = off
}

// gauges are the agents' lines. rates and burning are the table's.
func (a *App) gauges(rates map[string]float64, burning map[string]bool) map[string]*gauge {
	alert, scale := float64(a.snap.BurnAlert), 0.0
	for _, r := range rates {
		scale = max(scale, r)
	}
	if a.opts.ActivityBurn && alert > 0 {
		scale = alert
	}
	out := map[string]*gauge{}
	for _, ag := range a.snap.Agents {
		g := &gauge{pending: !a.turnsIn, rate: rates[ag.Name], context: -1, handoff: a.snap.ContextHandoff,
			meter: activity{scale: scale, alert: alert, burning: burning[ag.Name]}}
		switch ag.State {
		case "remote":
			g.remote, g.tokens = a.loopGauge(ag.Name)
		case "running":
			g.context = usage.ContextPct(a.snap.Turns, ag.Name, ag.Started, ag.ContextWindow)
		}
		out[ag.Name] = g
	}
	return out
}

func (a *App) loopGauge(agent string) (text, tokens string) {
	if a.snap.Coxswain == "" || a.snap.LoopsErr != "" {
		return "?", "" // as its STATUS
	}
	if a.snap.LoopsLoading {
		return pending, ""
	}
	var l coxswain.Loop
	l, ok := agentLoop(a.snap.Loops, agent)
	if !ok {
		return "no Loop", ""
	}
	return "▸ " + dash(l.Phase), usage.Human(int64(l.Tokens))
}

// draw is the line, panelCells wide. The bars have colours of their own, the rest is in st.
func (g *gauge) draw(st lipgloss.Style) string {
	if g.remote != "" {
		return st.Render(fit(g.remote, panelCells-1-len(g.tokens)) + " " + g.tokens)
	}
	if g.pending {
		return st.Render(fit(pending, panelCells))
	}
	colour := min(g.meter.colour(g.rate), meterLevels-3) // red is for burning alone, as the note is
	if g.meter.burning {
		colour = meterLevels - 1
	}
	pct, mark, ctx := "-", " ", styles[""]
	if g.context >= 0 {
		pct = fmt.Sprintf("%d%%", min(g.context, 999))
	}
	if g.handoff > 0 && g.context >= g.handoff {
		mark, ctx = "!", styles["waiting"]
	}
	rest := lipgloss.NewStyle().Inherit(st)
	if mark == "!" {
		rest = rest.Foreground(ctx.GetForeground())
	}
	return ramp(colour, meterLevels).Render(bar(g.rate, g.meter.scale, rateBar, "█")) +
		st.Render(fmt.Sprintf(" %*s ", rateText, usage.Human(int64(g.rate)))) +
		ctx.Render(bar(float64(g.context), 100, ctxBar, "▓")) +
		rest.Render(fmt.Sprintf(" %*s%s", ctxText-1, pct, mark))
}

// bar is n of full in w cells: empty only for nothing, full only from full on.
func bar(n, full float64, w int, cell string) string {
	k := 0
	if n > 0 && full > 0 {
		k = min(max(int(n/full*float64(w)), 1), w)
	}
	return strings.Repeat(cell, k) + strings.Repeat("░", w-k)
}

// panel is the panel's box, h lines inside the frame, beside t as body last drew it.
func (a *App) panel(t *tableView, h int) []string {
	const title = " Activity "
	line := panelWidth - 2 - len(title)
	out := []string{frameStyle.Render("┌"+strings.Repeat("─", line/2)) + titleStyle.Render(title) +
		frameStyle.Render(strings.Repeat("─", line-line/2)+"┐")}
	side := frameStyle.Render("│")
	for i := range h {
		l := ""
		switch n := t.offset + i - t.rowsAt; {
		case i == t.rowsAt-1:
			head := "TOKENS/MIN"
			if t.sortBy != nil && t.sortBy.col == t.res.meter {
				head += sortArrow(t.desc)
			}
			l = headerStyle.Render(fit(head, rateBar+1+rateText+1) + "CONTEXT")
		case i >= t.rowsAt && n < len(t.rows) && t.rows[n].gauge != nil:
			r := t.rows[n]
			st := styles[r.style].Bold(r.bold)
			if n == t.cursor {
				st = st.Reverse(true)
			}
			l = r.gauge.draw(st)
		}
		out = append(out, side+" "+l+strings.Repeat(" ", max(panelCells-ansi.StringWidth(l), 0))+" "+side)
	}
	return append(out, frameStyle.Render("└"+strings.Repeat("─", panelWidth-2)+"┘"))
}
