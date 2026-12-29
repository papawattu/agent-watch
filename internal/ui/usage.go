package ui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"agent-watch/internal/usage"
)

// Token and cost views (cycle 16, D73-D74).
var usageRes, usageModelRes, usageWakeRes, turnsRes *resource

// today is what was used since midnight, by agent and in all. It is summed again only for new turns,
// which set App.today to nil, or another day: every frame shows it (T-44).
type today struct {
	since   time.Time
	byAgent map[string]usage.Row
	all     []usage.Row // one row, none without turns
}

func (a *App) usedToday() *today {
	since, _ := usage.Since("today", a.now())
	if t := a.today; t != nil && t.since.Equal(since) {
		return t
	}
	turns := usage.From(a.snap.Turns, since)
	t := &today{since: since, byAgent: map[string]usage.Row{},
		all: usage.Sum(turns, since, func(usage.Turn) string { return "" })}
	for _, r := range usage.Sum(turns, since, usage.ByAgent) {
		t.byAgent[r.Key] = r
	}
	a.today = t
	return t
}

// sameTurns says whether a and b are one slice: Backend.Turns returns the last one while nothing is new.
func sameTurns(a, b []usage.Turn) bool {
	return len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0])
}

// usageToday is today's usage per agent.
func (a *App) usageToday() map[string]usage.Row { return a.usedToday().byAgent }

// pending is what a cell made of turns shows until they are read: 0 would be a claim (T-4).
const pending = "…"

// waitingTurns says why a view made of turns is still empty.
const waitingTurns = "reading transcripts…"

// tokenLine is the crumbs line's "115.3k today · $3.41 · 5.13k/min" (D73).
func (a *App) tokenLine() string {
	if !a.turnsIn {
		if !a.loaded {
			return ""
		}
		return waitingTurns
	}
	rows := a.usedToday().all
	if len(rows) == 0 {
		if len(a.snap.Turns) == 0 {
			return "" // no harness transcripts yet: say nothing
		}
		return "0 today"
	}
	r := rows[0]
	return fmt.Sprintf("%s today · %s · %s/min", usage.Human(r.Tokens()), usage.Money(r.Cost, r.CostKnown),
		usage.Human(int64(usage.Rate(usage.From(a.snap.Turns, a.now().Add(-usage.RateWindow)), a.now()))))
}

// A usage scope is "<period>" or "<period>, by model|wake"; a turns scope is "<agent>, <period>",
// "model <name>, <period>" or "wake <label>, <period>".
func splitUsageScope(scope string) (period, by string) {
	period, rest, _ := strings.Cut(scope, ", ")
	by, _ = strings.CutPrefix(rest, "by ")
	if by == "" {
		by = "agent"
	}
	return period, by
}

var usageBy = map[string]func(usage.Turn) string{"agent": usage.ByAgent, "model": usage.ByModel, "wake": usage.ByWake}

func usageScope(period, by string) (string, *resource) {
	switch by {
	case "model":
		return period + ", by model", usageModelRes
	case "wake":
		return period + ", by wake", usageWakeRes
	}
	return period, usageRes
}

// toggleBy switches the usage view between rows by agent and rows by `by`.
func toggleBy(by string) func(a *App, v *tableView, r row) tea.Cmd {
	return func(a *App, v *tableView, _ row) tea.Cmd {
		period, cur := splitUsageScope(v.scope)
		if cur == by {
			by = "agent"
		}
		v.scope, v.res = usageScope(period, by)
		v.sortBy = nil
		v.recompute(a)
		return nil
	}
}

func perTurn(r usage.Row) string {
	if r.Turns == 0 {
		return "0"
	}
	return usage.Human(r.Tokens() / int64(r.Turns))
}

func setPeriod(p string) func(a *App, v *tableView, r row) tea.Cmd {
	return func(a *App, v *tableView, _ row) tea.Cmd {
		_, by := splitUsageScope(v.scope)
		v.scope, _ = usageScope(p, by)
		v.recompute(a)
		return nil
	}
}

func init() {
	usageRes = &resource{
		name: "Usage", crumb: "usage",
		cols:  []string{"AGENT", "TURNS", "IN", "OUT", "CACHE", "COST", "TOK/TURN", "TOOLS", "ERRS", "LAST"},
		wide:  0,
		turns: true,
		rows: func(a *App, scope string) []row {
			period, by := splitUsageScope(scope)
			since, _ := usage.Since(period, a.now())
			var out []row
			for _, r := range usage.Sum(a.snap.Turns, since, usageBy[by]) {
				style := "idle"
				if r.ToolErrors > 0 {
					style = "waiting"
				}
				out = append(out, row{key: r.Key, style: style, data: r, cells: []string{
					r.Key, fmt.Sprint(r.Turns), usage.Human(r.In), usage.Human(r.Out), usage.Human(r.CacheWrite + r.CacheRead),
					usage.Money(r.Cost, r.CostKnown), perTurn(r), fmt.Sprint(r.Tools), fmt.Sprint(r.ToolErrors), age(a.now(), r.Last)}})
			}
			return out
		},
		bindings: []binding{
			{hint{"enter", "Turns"}, func(a *App, v *tableView, r row) tea.Cmd {
				period, by := splitUsageScope(v.scope)
				who := r.key
				if by != "agent" {
					who = by + " " + r.key
				}
				return a.push(newTable(turnsRes, who+", "+period, ""))
			}},
			{hint{"1", "Hour"}, setPeriod("hour")},
			{hint{"2", "Today"}, setPeriod("today")},
			{hint{"3", "7 days"}, setPeriod("7d")},
			{hint{"4", "All"}, setPeriod("all")},
			{hint{"m", "By model"}, toggleBy("model")},
			{hint{"w", "By wake"}, toggleBy("wake")},
		},
		noRow: map[string]bool{"1": true, "2": true, "3": true, "4": true, "m": true, "w": true},
		sorts: []sortKey{
			{"T", "tokens", 1, func(x, y row) bool { return x.data.(usage.Row).Tokens() < y.data.(usage.Row).Tokens() }},
			{"C", "cost", 5, func(x, y row) bool { return x.data.(usage.Row).Cost < y.data.(usage.Row).Cost }},
		},
	}
	byModel, byWake := *usageRes, *usageRes
	byModel.cols = append([]string{"MODEL"}, usageRes.cols[1:]...)
	byWake.cols = append([]string{"WAKE"}, usageRes.cols[1:]...)
	usageModelRes, usageWakeRes = &byModel, &byWake
	turnsRes = &resource{
		name: "Turns", crumb: "turns",
		cols:     []string{"TIME", "AGENT", "MODEL", "IN", "OUT", "CACHE", "COST", "TOOLS", "WAKE", "TASK"},
		wide:     7,
		tail:     true,
		turns:    true,
		optional: []int{2, 9, 8},
		rows: func(a *App, scope string) []row {
			who, period, _ := strings.Cut(scope, ", ")
			since, _ := usage.Since(period, a.now())
			key := usage.ByAgent
			if k, rest, ok := strings.Cut(who, " "); ok && usageBy[k] != nil && k != "agent" {
				key, who = usageBy[k], rest
			}
			var out []row
			for i, t := range a.snap.Turns {
				if t.Time.Before(since) || key(t) != who {
					continue
				}
				tools := strings.Join(t.Tools, ", ")
				if t.ToolErrors > 0 {
					tools += fmt.Sprintf(" (%d err)", t.ToolErrors)
				}
				out = append(out, row{key: fmt.Sprint(i), data: t, cells: []string{
					t.Time.Local().Format("01-02 15:04:05"), t.Agent, dash(t.Model), usage.Human(t.In), usage.Human(t.Out),
					usage.Human(t.CacheWrite + t.CacheRead), usage.Money(t.Cost, t.CostKnown), dash(tools), dash(t.Wake), dash(t.Task)}})
			}
			return out
		},
	}
}

// rates is each agent's usage.Rate: tokens per minute now.
func (a *App) rates() map[string]float64 {
	return usage.Rates(a.snap.Turns, a.now())
}

// burning is the agents whose rate is above the snapshot's BurnAlert (D78).
func (a *App) burning(rates map[string]float64) map[string]bool {
	out := map[string]bool{}
	for name, r := range rates {
		if alert := a.snap.BurnAlert; alert > 0 && r > float64(alert) {
			out[name] = true
		}
	}
	return out
}

// taskTokens is all tokens attributed to each task (D76).
func (a *App) taskTokens() map[string]int64 {
	out := map[string]int64{}
	for _, t := range a.snap.Turns {
		if t.Task != "" {
			out[t.Task] += t.Tokens()
		}
	}
	return out
}
