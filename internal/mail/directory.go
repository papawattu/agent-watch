package mail

import (
	"fmt"
	"sort"
	"strings"
)

// Human is the operator's mailbox. It is always a valid recipient.
const Human = "human"

// AgentInfo is what addressing needs to know about an agent.
type AgentInfo struct {
	Name    string
	Persona string
}

// Directory resolves addresses (names, persona aliases, @groups) to mailboxes.
type Directory struct {
	Agents []AgentInfo
}

// Resolve expands addrs into a sorted, de-duplicated list of mailbox names.
//
//	name       an agent, or "human"
//	persona    alias for the only agent with that persona
//	@persona   every agent with that persona
//	@team      every agent except the sender
func (d Directory) Resolve(sender string, addrs []string) ([]string, error) {
	if len(addrs) == 0 {
		return nil, errNoRecipients
	}
	set := map[string]bool{}
	for _, a := range addrs {
		names, err := d.resolveOne(sender, strings.TrimSpace(a))
		if err != nil {
			return nil, err
		}
		for _, n := range names {
			set[n] = true
		}
	}
	out := make([]string, 0, len(set))
	for n := range set {
		out = append(out, n)
	}
	sort.Strings(out)
	return out, nil
}

func (d Directory) resolveOne(sender, a string) ([]string, error) {
	if a == Human {
		return []string{Human}, nil
	}
	if a == "@team" {
		var out []string
		for _, ag := range d.Agents {
			if ag.Name != sender {
				out = append(out, ag.Name)
			}
		}
		return out, nil
	}
	if p, ok := strings.CutPrefix(a, "@"); ok {
		if out := d.withPersona(p); len(out) > 0 {
			return out, nil
		}
		return nil, fmt.Errorf("unknown group %q", a)
	}
	for _, ag := range d.Agents {
		if ag.Name == a {
			return []string{a}, nil
		}
	}
	switch out := d.withPersona(a); len(out) {
	case 0:
		return nil, fmt.Errorf("unknown recipient %q", a)
	case 1:
		return out, nil
	default:
		return nil, fmt.Errorf("%q matches %d agents (%s); use @%s to mail them all or pick one",
			a, len(out), strings.Join(out, ", "), a)
	}
}

func (d Directory) withPersona(p string) []string {
	var out []string
	for _, ag := range d.Agents {
		if ag.Persona == p {
			out = append(out, ag.Name)
		}
	}
	return out
}
