package config

import (
	"strings"
	"testing"
	"time"
)

// D192: [schedule] and its jobs. Absent = no jobs; a command job needs run and exactly one of
// every or at. D198: summary is the one built-in so far (digest is its old name) and takes only at.
func TestScheduleConfig(t *testing.T) {
	if c := parse(t, ""); c.Schedule.Quiet != "" || len(c.Schedule.Jobs) != 0 || c.Schedule.Summary || c.Schedule.SummaryTime() != "08:00" {
		t.Fatalf("absent: %+v", c.Schedule)
	}
	c := parse(t, `
[schedule]
quiet = "22:00-07:00"

[schedule.vulncheck]
every = "168h"
run = "govulncheck ./..."
on_fail = "task"

[schedule.backup]
at = "03:30"
run = "make backup"
timeout = "5m"
on_fail = "mail"

[schedule.summary]
at = "07:30"
`)
	s := c.Schedule
	if s.Quiet != "22:00-07:00" || !s.Summary || s.SummaryTime() != "07:30" || len(s.Jobs) != 2 {
		t.Fatalf("schedule: %+v", s)
	}
	b, v := s.Jobs[0], s.Jobs[1] // sorted by name
	if b.Name != "backup" || b.At != "03:30" || b.Every.D != 0 || b.Run != "make backup" || b.Timeout.D != 5*time.Minute || b.OnFail != "mail" {
		t.Fatalf("backup: %+v", b)
	}
	if v.Name != "vulncheck" || v.Every.D != 168*time.Hour || v.Timeout.D != 30*time.Minute || v.OnFail != "task" {
		t.Fatalf("vulncheck: %+v", v)
	}
	if c := parse(t, "[schedule.x]\nevery = \"1h\"\nrun = \"true\"\n"); c.Schedule.Jobs[0].OnFail != "summary" {
		t.Fatalf("on_fail default: %+v", c.Schedule.Jobs[0])
	}

	if c := parse(t, "[schedule.digest]\n"); !c.Schedule.Summary || c.Schedule.SummaryTime() != "08:00" {
		t.Fatalf("[schedule.digest], the old name, turns the summary on: %+v", c.Schedule)
	}
	if c := parse(t, "[schedule.digest]\nat = \"06:00\"\n"); c.Schedule.SummaryTime() != "06:00" {
		t.Fatalf("the old name takes at too: %+v", c.Schedule)
	}

	for _, tc := range []struct{ doc, want string }{
		{"[schedule.x]\nrun = \"true\"\n", "schedule.x: needs exactly one of every or at"},
		{"[schedule.x]\nevery = \"1h\"\nat = \"03:00\"\nrun = \"true\"\n", "schedule.x: needs exactly one of every or at"},
		{"[schedule.x]\nevery = \"1h\"\n", "schedule.x: run is required"},
		{"[schedule.lessons]\nevery = \"24h\"\n", "built-in lessons job isn't built yet"},
		{"[schedule.cleanup]\nrun = \"true\"\nevery = \"24h\"\n", "schedule.cleanup: the built-in cleanup job takes only at"},
		{"[schedule.cleanup]\nat = \"3am\"\n", "schedule.cleanup: at must be HH:MM"},
		{"[schedule.x]\nat = \"25:00\"\nrun = \"true\"\n", "at must be HH:MM"},
		{"[schedule.x]\nat = \"3pm\"\nrun = \"true\"\n", "at must be HH:MM"},
		{"[schedule.x]\nevery = \"1h\"\nrun = \"true\"\non_fail = \"page\"\n", "on_fail must be summary, mail or task"},
		{"[schedule.x]\nevery = \"1h\"\nrun = \"true\"\nwhen = 3\n", "unknown keys: schedule.x.when"},
		{"[schedule.summary]\nevery = \"1h\"\n", "schedule.summary: the summary takes only at"},
		{"[schedule.summary]\nrun = \"true\"\n", "schedule.summary: the summary takes only at"},
		{"[schedule.digest]\nrun = \"true\"\n", "schedule.digest: the summary takes only at"},
		{"[schedule.summary]\nat = \"8am\"\n", "schedule.summary: at must be HH:MM"},
		{"[schedule.summary]\n[schedule.digest]\n", "schedule.digest is the old name of schedule.summary"},
		{"[schedule]\nquiet = \"late\"\n", "schedule: quiet must be HH:MM-HH:MM"},
		{"[schedule]\nquiet = 3\n", "schedule: quiet"},
		{"[schedule.\"Bad Name\"]\nevery = \"1h\"\nrun = \"true\"\n", "is not a job name"},
	} {
		_, err := Parse([]byte(tc.doc), personas(t))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: want error %q, got %v", tc.doc, tc.want, err)
		}
	}
}
