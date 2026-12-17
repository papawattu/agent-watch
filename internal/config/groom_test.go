package config

import (
	"strings"
	"testing"
	"time"
)

// D202: [groom] keeps the groom job's thresholds (unassigned 2h, blocked 24h, stale 7d, escalate
// 24h); [schedule.groom] changes how often it runs (every, default 6h) or turns it off.
func TestGroomConfig(t *testing.T) {
	c := parse(t, "")
	if g := c.Groom; g.Unassigned.D != 2*time.Hour || g.Blocked.D != 24*time.Hour || g.Stale.D != 7*24*time.Hour || g.Escalate.D != 24*time.Hour {
		t.Fatalf("defaults: %+v", g)
	}
	if s := c.Schedule; s.Groom || s.GroomOff || s.GroomEvery() != 6*time.Hour {
		t.Fatalf("schedule defaults: %+v", s)
	}
	if g := c.Groom; g.Refill != nil || g.RefillAfter.D != 30*time.Minute || g.RefillRemind.D != 2*time.Hour { // D205
		t.Fatalf("refill defaults: %+v", g)
	}
	if g := parse(t, "[groom]\nrefill = 0\nrefill_after = \"1h\"\nrefill_remind = \"1d\"\n").Groom; g.Refill == nil || *g.Refill != 0 ||
		g.RefillAfter.D != time.Hour || g.RefillRemind.D != 24*time.Hour {
		t.Fatalf("refill set: %+v", g)
	}
	c = parse(t, "[groom]\nunassigned = \"30m\"\nblocked = \"2d\"\nstale = \"14d\"\nescalate = \"12h\"\n\n[schedule.groom]\nevery = \"3h\"\n")
	if g := c.Groom; g.Unassigned.D != 30*time.Minute || g.Blocked.D != 48*time.Hour || g.Stale.D != 14*24*time.Hour || g.Escalate.D != 12*time.Hour {
		t.Fatalf("set: %+v", g)
	}
	if s := c.Schedule; !s.Groom || s.GroomOff || s.GroomEvery() != 3*time.Hour {
		t.Fatalf("schedule: %+v", s)
	}
	if s := parse(t, "[schedule.groom]\noff = true\n").Schedule; !s.GroomOff {
		t.Fatalf("off: %+v", s)
	}
	for _, tc := range []struct{ doc, want string }{
		{"[groom]\nstale = \"soon\"\n", "stale"},
		{"[groom]\nnear = 3\n", "unknown keys: groom.near"},
		{"[groom]\nrefill = -1\n", "groom: refill is a number of tasks"},
		{"[schedule.groom]\nrun = \"true\"\n", "schedule.groom: the built-in groom job takes only every"},
		{"[schedule.groom]\nat = \"03:00\"\n", "schedule.groom: the built-in groom job takes only every"},
		{"[schedule.groom]\nstale = \"7d\"\n", "unknown keys: schedule.groom.stale"},
	} {
		_, err := Parse([]byte(tc.doc), personas(t))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: want an error with %q, got %v", tc.doc, tc.want, err)
		}
	}
}

// D202: [schedule] quiet is when LLM work (groom's mail) waits: a range in local time, which may
// span midnight; the end is outside it.
func TestQuiet(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 12, 15, h, m, 0, 0, time.Local) }
	night := Schedule{Quiet: "22:00-07:00"}
	for _, c := range []struct {
		t    time.Time
		want bool
	}{{at(21, 59), false}, {at(22, 0), true}, {at(3, 0), true}, {at(6, 59), true}, {at(7, 0), false}, {at(12, 0), false}} {
		if got := night.InQuiet(c.t); got != c.want {
			t.Errorf("22:00-07:00 at %s: %v", c.t.Format("15:04"), got)
		}
	}
	day := Schedule{Quiet: "12:00-13:00"}
	if !day.InQuiet(at(12, 30)) || day.InQuiet(at(13, 0)) || day.InQuiet(at(11, 59)) {
		t.Error("12:00-13:00")
	}
	if (Schedule{}).InQuiet(at(3, 0)) {
		t.Error("no quiet hours")
	}
}
