package ui

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// Team views (cycle 18, D79-D83).
var personasRes, teamRes, groupsRes, nudgesRes, endpointsRes *resource

func restarts(ag AgentRow) string {
	if ag.Started.IsZero() {
		return "-"
	}
	return fmt.Sprint(ag.Restarts)
}

func startedAge(a *App, ag AgentRow) string {
	if ag.Started.IsZero() {
		return "-"
	}
	return age(a.now(), ag.Started)
}

// agentsOf opens :agents filtered to exactly these agents.
func agentsOf(a *App, names []string) tea.Cmd {
	if len(names) == 0 {
		a.flashError("no agents")
		return nil
	}
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = regexp.QuoteMeta(n)
	}
	return a.push(newTable(agentsRes, "", "^(?:✓ )?(?:"+strings.Join(q, "|")+") "))
}

func (a *App) agentsWithPersona(p string) []string {
	var out []string
	for _, ag := range a.snap.Agents {
		if ag.Persona == p {
			out = append(out, ag.Name)
		}
	}
	return out
}

// teamPersonas are the personas the team's agents use, in the agents' order.
func (a *App) teamPersonas() []string {
	seen := map[string]bool{}
	var out []string
	for _, ag := range a.snap.Agents {
		if ag.Persona != "" && !seen[ag.Persona] {
			seen[ag.Persona] = true
			out = append(out, ag.Persona)
		}
	}
	return out
}

func count(n int) string { return fmt.Sprint(n) }

func init() {
	personasRes = &resource{
		name: "Personas", crumb: "personas",
		cols: []string{"PERSONA", "RUNTIME", "MODEL", "WORKSPACE", "INSTANCES", "CAPS"},
		wide: 5,
		rows: func(a *App, _ string) []row {
			var out []row
			for _, p := range a.snap.Personas {
				n := len(a.agentsWithPersona(p.Name))
				style := "stopped"
				if n > 0 {
					style = "idle"
				}
				out = append(out, row{key: p.Name, style: style, data: p, cells: []string{
					p.Name, dash(p.Runtime), dash(p.Model), dash(p.Workspace), count(n), dash(strings.Join(p.Caps, ", "))}})
			}
			return out
		},
		bindings: []binding{
			{hint{"enter", "Agents"}, func(a *App, _ *tableView, r row) tea.Cmd { return agentsOf(a, a.agentsWithPersona(r.key)) }},
			{hint{"e", "Edit"}, func(a *App, _ *tableView, r row) tea.Cmd {
				return a.edit("persona", r.key, "persona "+r.key)
			}},
		},
	}
	teamRes = &resource{
		name: "Team", crumb: "team",
		cols: []string{"PERSONA", "WANT", "RUNNING", "EXITED", "STOPPED"},
		wide: 0,
		rows: func(a *App, _ string) []row {
			var out []row
			for _, p := range a.teamPersonas() {
				var want, running, exited, stopped int
				for _, ag := range a.snap.Agents {
					if ag.Persona != p {
						continue
					}
					want++
					switch ag.State {
					case "running":
						running++
					case "exited":
						exited++
					default:
						stopped++
					}
				}
				style := "idle"
				if running < want {
					style = "waiting"
				}
				out = append(out, row{key: p, style: style, cells: []string{p, count(want), count(running), count(exited), count(stopped)}})
			}
			return out
		},
		bindings: []binding{
			{hint{"enter", "Agents"}, func(a *App, _ *tableView, r row) tea.Cmd { return agentsOf(a, a.agentsWithPersona(r.key)) }},
		},
	}
	groupsRes = &resource{
		name: "Groups", crumb: "groups",
		cols: []string{"GROUP", "MEMBERS"},
		wide: 1,
		rows: func(a *App, _ string) []row {
			var all []string
			for _, ag := range a.snap.Agents {
				all = append(all, ag.Name)
			}
			out := []row{{key: "@team", data: all, cells: []string{"@team", strings.Join(all, ", ")}}}
			for _, p := range a.teamPersonas() {
				ms := a.agentsWithPersona(p)
				out = append(out, row{key: "@" + p, data: ms, cells: []string{"@" + p, strings.Join(ms, ", ")}})
			}
			return out
		},
		bindings: []binding{
			{hint{"enter", "Agents"}, func(a *App, _ *tableView, r row) tea.Cmd { return agentsOf(a, r.data.([]string)) }},
			{hint{"m", "Mail"}, func(a *App, _ *tableView, r row) tea.Cmd { a.openForm(composeForm(r.key, "")); return nil }},
		},
	}
	nudgesRes = &resource{
		name: "Nudges", crumb: "nudges",
		cols: []string{"AGENT", "STATUS", "UNREAD", "QUEUED", "TOLD", "LAST WAKE", "AGO"},
		wide: 5,
		rows: func(a *App, _ string) []row {
			by := map[string]NudgeRow{}
			for _, n := range a.snap.Nudges {
				by[n.Agent] = n
			}
			var out []row
			for _, ag := range a.snap.Agents {
				n := by[ag.Name]
				ago := "-"
				if !n.LastWakeAt.IsZero() {
					ago = age(a.now(), n.LastWakeAt)
				}
				style := "idle"
				if n.Queued > 0 {
					style = "waiting"
				}
				out = append(out, row{key: ag.Name, style: style, cells: []string{ag.Name, dash(ag.Status),
					count(ag.Unread), count(n.Queued), count(n.Told), dash(n.LastWake), ago}})
			}
			return out
		},
		bindings: []binding{
			{hint{"enter", "Pane"}, func(a *App, _ *tableView, r row) tea.Cmd { return a.openPane(r.key) }},
		},
	}
	// D152: the serving endpoints the running agents use (D151).
	endpointsRes = &resource{
		name: "Endpoints", crumb: "endpoints",
		cols: []string{"ENDPOINT", "KIND", "SLOTS", "BUSY", "AGENTS", "HELD"},
		wide: 4,
		rows: func(a *App, _ string) []row {
			var out []row
			for _, e := range a.snap.Endpoints {
				kind, slots, busy := "hosted", "∞", fmt.Sprint(len(e.Busy))
				if e.Local {
					kind = "local"
				}
				if e.Slots > 0 {
					slots, busy = fmt.Sprint(e.Slots), fmt.Sprintf("%d/%d", len(e.Busy), e.Slots)
				}
				style := "idle"
				switch {
				case len(e.Held) > 0 || e.Slots > 0 && len(e.Busy) >= e.Slots:
					style = "waiting"
				case len(e.Busy) > 0:
					style = "busy"
				}
				held := slices.Sorted(maps.Keys(e.Held))
				out = append(out, row{key: e.Name, style: style, data: e.Agents, cells: []string{e.Name, kind, slots, busy,
					strings.Join(e.Agents, ", "), dash(strings.Join(held, ", "))}})
			}
			return out
		},
		bindings: []binding{
			{hint{"enter", "Agents"}, func(a *App, _ *tableView, r row) tea.Cmd { return agentsOf(a, r.data.([]string)) }},
		},
	}
}
