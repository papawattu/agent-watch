package config

import "time"

// Groom is [groom] in aw.toml: the groom job's thresholds (D202, scheduled-jobs S2). Each is a
// Go duration or days ("7d").
type Groom struct {
	// Unassigned: a new task with no owner older than this is a finding (2h).
	Unassigned Age `toml:"unassigned"`
	// Blocked: a task blocked longer than this is a finding, with its block note (24h).
	Blocked Age `toml:"blocked"`
	// Stale: an open task with no history entry for this long is a finding (7d).
	Stale Age `toml:"stale"`
	// Escalate: a finding mailed to the orchestrator and still open this long after goes to the
	// human's decisions (24h).
	Escalate Age `toml:"escalate"`
}

func groomDefaults(g *Groom) {
	for _, d := range []struct {
		a   *Age
		def time.Duration
	}{{&g.Unassigned, 2 * time.Hour}, {&g.Blocked, 24 * time.Hour}, {&g.Stale, 7 * 24 * time.Hour}, {&g.Escalate, 24 * time.Hour}} {
		if d.a.D == 0 {
			d.a.D = d.def
		}
	}
}
