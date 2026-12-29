package cli

import (
	"fmt"
	"slices"
	"strings"

	"agent-watch/internal/mail"
	"agent-watch/internal/task"
)

// route decides who gets mail that moves a task (D232): whoever acts next (task.Hears), whomever
// the sender named. Copies to the human stay. The human's own mail reaches everyone they named, and
// whoever acts next as well.
func (p *project) route(m *mail.Message) (bool, error) {
	if m.Task == "" || !task.Routed(m.Kind) {
		return false, nil
	}
	t, err := p.Tasks.Get(m.Task)
	if err != nil {
		return false, fmt.Errorf("not sent: %w", err)
	}
	next := p.hears(t, m.From, m.Kind)
	named := func(n string) bool { return slices.Contains(m.To, n) || slices.Contains(m.Cc, n) }
	keep := func(n string) bool { return m.From == mail.Human || n == mail.Human }
	var to, cc, dropped []string
	for _, n := range m.To {
		switch {
		case keep(n):
			to = append(to, n)
		case !slices.Contains(next, n):
			dropped = append(dropped, n)
		}
	}
	for _, n := range next {
		if !slices.Contains(to, n) {
			to = append(to, n)
		}
	}
	for _, n := range m.Cc {
		switch {
		case slices.Contains(to, n) || slices.Contains(dropped, n):
		case keep(n):
			cc = append(cc, n)
		default:
			dropped = append(dropped, n)
		}
	}
	if len(to) == 0 && named(mail.Human) { // accepted, cc the human: the only one who gets it
		to, cc = cc, nil
	}
	m.To, m.Cc, m.Dropped = to, cc, dropped
	return true, nil
}

// hears is task.Hears with this project's team. Where the watcher itself acts next, nobody else is
// told to: it merges a remote task by rules with no merge holder (D174), and accepts what it passed
// (D175).
func (p *project) hears(t *task.Task, by, kind string) []string {
	if by == mail.Watcher && kind == "qa-passed" {
		return nil
	}
	owner, inTeam := p.Config.Agent(t.Owner)
	if kind == "approved" && inTeam && owner.Remote() && p.Config.Auto.Merge == "rules" && len(p.holders("merge")) == 0 {
		return nil
	}
	if !inTeam && t.Owner != mail.Human { // it left the team: nobody reads its mail
		c := *t
		c.Owner = ""
		t = &c
	}
	return t.Hears(by, kind, p.holders)
}

// sentTo says who got m, and whom the sender named in vain and why.
func sentTo(m *mail.Message) string {
	all := slices.Concat(m.To, m.Cc)
	who := strings.Join(all, ", ")
	if len(all) == 0 {
		who = "nobody"
	}
	if !task.Routed(m.Kind) || m.Task == "" {
		return who
	}
	switch {
	case len(m.Dropped) > 0:
		who += fmt.Sprintf(" (not to %s: aw mails %s only to whoever acts next)", strings.Join(m.Dropped, ", "), m.Kind)
	case len(all) == 0:
		who += " (nobody else has to act on it)"
	}
	if len(all) == 0 {
		who += fmt.Sprintf("; %s is recorded on %s", m.Kind, m.Task)
	}
	return who
}
