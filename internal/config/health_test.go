package config

import (
	"strings"
	"testing"
	"time"
)

// D201: [health] keeps the health job's thresholds (disk_min, default 5GB; unpushed, default
// 10); [schedule.health] changes how often it runs (every, default 1h) or turns it off.
func TestHealthConfig(t *testing.T) {
	c := parse(t, "")
	if h := c.Health; h.DiskMin.N != 5_000_000_000 || h.Unpushed != 10 {
		t.Fatalf("defaults: %+v", h)
	}
	if s := c.Schedule; s.Health || s.HealthOff || s.HealthEvery() != time.Hour {
		t.Fatalf("schedule defaults: %+v", s)
	}
	c = parse(t, "[health]\ndisk_min = \"20GB\"\nunpushed = 3\n\n[schedule.health]\nevery = \"30m\"\n")
	if h := c.Health; h.DiskMin.N != 20_000_000_000 || h.Unpushed != 3 {
		t.Fatalf("set: %+v", h)
	}
	if s := c.Schedule; !s.Health || s.HealthOff || s.HealthEvery() != 30*time.Minute {
		t.Fatalf("schedule: %+v", s)
	}
	if s := parse(t, "[schedule.health]\n").Schedule; !s.Health || s.HealthEvery() != time.Hour {
		t.Fatalf("an empty table turns it on: %+v", s)
	}
	if s := parse(t, "[schedule.health]\noff = true\n").Schedule; !s.HealthOff {
		t.Fatalf("off: %+v", s)
	}
	for _, tc := range []struct{ doc, want string }{
		{"[health]\ndisk_min = \"lots\"\n", "disk_min"},
		{"[health]\nunpushed = -1\n", "health.unpushed"},
		{"[health]\nendpoints = 3\n", "unknown keys: health.endpoints"},
		{"[schedule.health]\nrun = \"true\"\n", "schedule.health: the built-in health job takes only every"},
		{"[schedule.health]\nat = \"03:00\"\n", "schedule.health: the built-in health job takes only every"},
		{"[schedule.health]\ndisk_min = \"5GB\"\n", "unknown keys: schedule.health.disk_min"},
	} {
		_, err := Parse([]byte(tc.doc), personas(t))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: want an error with %q, got %v", tc.doc, tc.want, err)
		}
	}
}
