package config

import (
	"strings"
	"testing"
	"time"
)

// D200: [cleanup] keeps the cleanup job's settings (keep, mail_keep, log_max, log_keep), in days
// or Go durations and sizes; [schedule.cleanup] moves the job (at, default 03:00) or turns it off.
func TestCleanupConfig(t *testing.T) {
	day := 24 * time.Hour
	c := parse(t, "")
	if k := c.Cleanup; k.Keep.D != 7*day || k.MailKeep.D != 72*time.Hour || k.LogMax.N != 10_000_000 || k.LogKeep.D != 30*day {
		t.Fatalf("defaults: %+v", k)
	}
	if s := c.Schedule; s.Cleanup || s.CleanupOff || s.CleanupTime() != "03:00" {
		t.Fatalf("schedule defaults: %+v", s)
	}
	c = parse(t, "[cleanup]\nkeep = \"14d\"\nmail_keep = \"36h\"\nlog_max = \"2MB\"\nlog_keep = \"7d\"\n\n[schedule.cleanup]\nat = \"04:15\"\n")
	if k := c.Cleanup; k.Keep.D != 14*day || k.MailKeep.D != 36*time.Hour || k.LogMax.N != 2_000_000 || k.LogKeep.D != 7*day {
		t.Fatalf("set: %+v", k)
	}
	if s := c.Schedule; !s.Cleanup || s.CleanupOff || s.CleanupTime() != "04:15" {
		t.Fatalf("schedule: %+v", s)
	}
	if s := parse(t, "[schedule.cleanup]\noff = true\n").Schedule; !s.CleanupOff {
		t.Fatalf("off: %+v", s)
	}
	for _, tc := range []struct{ doc, want string }{
		{"[cleanup]\nkeep = \"soon\"\n", "keep"},
		{"[cleanup]\nlog_max = \"big\"\n", "log_max"},
		{"[cleanup]\nlog_max = \"0MB\"\n", "log_max"},
		{"[cleanup]\nscratch = \"7d\"\n", "unknown keys: cleanup.scratch"},
	} {
		_, err := Parse([]byte(tc.doc), personas(t))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: want an error with %q, got %v", tc.doc, tc.want, err)
		}
	}
}
