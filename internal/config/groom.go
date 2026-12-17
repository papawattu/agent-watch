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

	// Refill (D205): the board is dry while fewer open tasks than this hold work for builders
	// (new, assigned, in progress or changes requested, not blocked or waiting). Unset: the
	// team's builder capacity (each local builder, plus each remote builder's [coxswain]
	// max_loops); 0: off.
	Refill *int `toml:"refill"`
	// RefillAfter: how long the board stays dry before the product owner is asked for work (30m).
	RefillAfter Age `toml:"refill_after"`
	// RefillRemind: one reminder this long after the first mail, if still dry (2h). The human
	// hears of it after escalate.
	RefillRemind Age `toml:"refill_remind"`
}

func groomDefaults(g *Groom) {
	for _, d := range []struct {
		a   *Age
		def time.Duration
	}{{&g.Unassigned, 2 * time.Hour}, {&g.Blocked, 24 * time.Hour}, {&g.Stale, 7 * 24 * time.Hour}, {&g.Escalate, 24 * time.Hour},
		{&g.RefillAfter, 30 * time.Minute}, {&g.RefillRemind, 2 * time.Hour}} {
		if d.a.D == 0 {
			d.a.D = d.def
		}
	}
}
