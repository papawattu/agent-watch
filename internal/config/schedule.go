package config

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"time"

	"github.com/BurntSushi/toml"
)

// Schedule is [schedule] in aw.toml: jobs the watcher runs on a timer (D192,
// docs/specs/scheduled-jobs.md). Absent = no jobs.
type Schedule struct {
	// Quiet is "HH:MM-HH:MM" local: jobs that use an LLM wait outside it (groom's mail, D202;
	// command jobs ignore it). See InQuiet.
	Quiet string
	// Summary is set by [schedule.summary] (or [schedule.digest], its old name): the daily
	// summary to the human (D198, replacing D177's digest) is sent even outside auto mode. In
	// auto mode it's sent anyway. SummaryAt is its at ("HH:MM" local; "" = 08:00).
	Summary   bool
	SummaryAt string
	// Cleanup is set by [schedule.cleanup]: the built-in cleanup job (D200) runs even outside
	// auto mode, daily at CleanupAt ("" = 03:00), unless CleanupOff (off = true), which turns it
	// off in auto mode too.
	Cleanup    bool
	CleanupAt  string
	CleanupOff bool
	// Health is set by [schedule.health]: the built-in health job (D201) runs even outside auto
	// mode, every HealthPeriod ("" = 1h), unless HealthOff (off = true), which turns it off in
	// auto mode too.
	Health       bool
	HealthPeriod Duration
	HealthOff    bool
	// Groom is set by [schedule.groom]: the built-in groom job (D202) runs even outside auto
	// mode, every GroomPeriod ("" = 6h), unless GroomOff (off = true), which turns it off in auto
	// mode too.
	Groom       bool
	GroomPeriod Duration
	GroomOff    bool
	// Lessons is set by [schedule.lessons]: the built-in lessons job (D203) runs even outside
	// auto mode, mailing a digest every LessonsPeriod ("" = 24h), unless LessonsOff.
	Lessons       bool
	LessonsPeriod Duration
	LessonsOff    bool
	Jobs          []ScheduleJob // command jobs, sorted by name
}

// ScheduleJob is one [schedule.<name>] command job.
type ScheduleJob struct {
	Name    string   `toml:"-"`
	Every   Duration `toml:"every"`   // since its last start; or
	At      string   `toml:"at"`      // "HH:MM" local, daily
	Run     string   `toml:"run"`     // a shell line, run with sh -c in the project root
	Timeout Duration `toml:"timeout"` // default 30m; the process group is killed after it
	OnFail  string   `toml:"on_fail"` // summary (default: recorded only) | mail (the human) | task (filed with the output)
}

// SummaryTime is when the daily summary goes: at in [schedule.summary], default 08:00 local.
func (s Schedule) SummaryTime() string {
	if s.SummaryAt == "" {
		return "08:00"
	}
	return s.SummaryAt
}

// CleanupTime is when the cleanup job runs: at in [schedule.cleanup], default 03:00 local.
func (s Schedule) CleanupTime() string {
	if s.CleanupAt == "" {
		return "03:00"
	}
	return s.CleanupAt
}

// HealthEvery is how often the health job runs: every in [schedule.health], default 1h.
func (s Schedule) HealthEvery() time.Duration {
	if s.HealthPeriod.D == 0 {
		return time.Hour
	}
	return s.HealthPeriod.D
}

// GroomEvery is how often the groom job runs: every in [schedule.groom], default 6h.
func (s Schedule) GroomEvery() time.Duration {
	if s.GroomPeriod.D == 0 {
		return 6 * time.Hour
	}
	return s.GroomPeriod.D
}

// LessonsEvery is how often the lessons digest goes out: every in [schedule.lessons], default 24h.
func (s Schedule) LessonsEvery() time.Duration {
	if s.LessonsPeriod.D == 0 {
		return 24 * time.Hour
	}
	return s.LessonsPeriod.D
}

// InQuiet reports whether t is in the quiet hours (local time, from inclusive, to exclusive; a
// range may span midnight), when LLM work waits (D202). No quiet hours: never.
func (s Schedule) InQuiet(t time.Time) bool {
	from, to, ok := cutRange(s.Quiet)
	fh, fm, ok1 := ParseClock(from)
	th, tm, ok2 := ParseClock(to)
	if !ok || !ok1 || !ok2 {
		return false
	}
	l := t.Local()
	now, start, end := l.Hour()*60+l.Minute(), fh*60+fm, th*60+tm
	if start <= end {
		return now >= start && now < end
	}
	return now >= start || now < end
}

// FutureBuiltins are the spec's built-in jobs that aren't built yet: a table with one of these
// names and no run is an error that says so.
var FutureBuiltins = []string{"trim", "tune", "scale", "mail"}

var (
	jobName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	clock   = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
)

// ParseClock reads "HH:MM" into hours and minutes.
func ParseClock(s string) (h, m int, ok bool) {
	if !clock.MatchString(s) {
		return 0, 0, false
	}
	fmt.Sscanf(s, "%d:%d", &h, &m)
	return h, m, true
}

func parseSchedule(md toml.MetaData, raw map[string]toml.Primitive) (Schedule, error) {
	var s Schedule
	names := make([]string, 0, len(raw))
	for k := range raw {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, name := range names {
		prim := raw[name]
		if name == "quiet" {
			if err := md.PrimitiveDecode(prim, &s.Quiet); err != nil {
				return s, fmt.Errorf("schedule: quiet: %w", err)
			}
			from, to, ok := cutRange(s.Quiet)
			if _, _, ok1 := ParseClock(from); !ok || !ok1 {
				return s, fmt.Errorf("schedule: quiet must be HH:MM-HH:MM, got %q", s.Quiet)
			}
			if _, _, ok2 := ParseClock(to); !ok2 {
				return s, fmt.Errorf("schedule: quiet must be HH:MM-HH:MM, got %q", s.Quiet)
			}
			continue
		}
		if !jobName.MatchString(name) {
			return s, fmt.Errorf("schedule: %q is not a job name (lower-case letters, digits, - and _)", name)
		}
		if name == "cleanup" { // D200: built in
			var cj struct {
				ScheduleJob
				Off bool `toml:"off"`
			}
			if err := md.PrimitiveDecode(prim, &cj); err != nil {
				return s, fmt.Errorf("schedule.cleanup: %w", err)
			}
			if cj.Every.D != 0 || cj.Run != "" || cj.Timeout.D != 0 || cj.OnFail != "" {
				return s, fmt.Errorf("schedule.cleanup: the built-in cleanup job takes only at = \"HH:MM\" (local, default 03:00) or off = true; its settings are in [cleanup]")
			}
			if _, _, ok := ParseClock(cj.At); cj.At != "" && !ok {
				return s, fmt.Errorf("schedule.cleanup: at must be HH:MM (24-hour, local), got %q", cj.At)
			}
			s.Cleanup, s.CleanupAt, s.CleanupOff = true, cj.At, cj.Off
			continue
		}
		if name == "health" { // D201: built in; its thresholds are in [health]
			var hj struct {
				ScheduleJob
				Off bool `toml:"off"`
			}
			if err := md.PrimitiveDecode(prim, &hj); err != nil {
				return s, fmt.Errorf("schedule.health: %w", err)
			}
			if hj.At != "" || hj.Run != "" || hj.Timeout.D != 0 || hj.OnFail != "" {
				return s, fmt.Errorf("schedule.health: the built-in health job takes only every (default 1h) or off = true; its thresholds are in [health]")
			}
			if hj.Every.D < 0 {
				return s, fmt.Errorf("schedule.health: every must be positive")
			}
			s.Health, s.HealthPeriod, s.HealthOff = true, hj.Every, hj.Off
			continue
		}
		if name == "groom" { // D202: built in; its thresholds are in [groom]
			var gj struct {
				ScheduleJob
				Off bool `toml:"off"`
			}
			if err := md.PrimitiveDecode(prim, &gj); err != nil {
				return s, fmt.Errorf("schedule.groom: %w", err)
			}
			if gj.At != "" || gj.Run != "" || gj.Timeout.D != 0 || gj.OnFail != "" {
				return s, fmt.Errorf("schedule.groom: the built-in groom job takes only every (default 6h) or off = true; its thresholds are in [groom]")
			}
			s.Groom, s.GroomPeriod, s.GroomOff = true, gj.Every, gj.Off
			continue
		}
		if name == "lessons" { // D203: built in
			var lj struct {
				ScheduleJob
				Off bool `toml:"off"`
			}
			if err := md.PrimitiveDecode(prim, &lj); err != nil {
				return s, fmt.Errorf("schedule.lessons: %w", err)
			}
			if lj.At != "" || lj.Run != "" || lj.Timeout.D != 0 || lj.OnFail != "" {
				return s, fmt.Errorf("schedule.lessons: the built-in lessons job takes only every (default 24h) or off = true")
			}
			s.Lessons, s.LessonsPeriod, s.LessonsOff = true, lj.Every, lj.Off
			continue
		}
		if name == "review" { // D219: built in, set in [review]
			return s, fmt.Errorf("schedule.review: review is the built-in weekly self-review: turn it on or off with enabled in [review]; a command job needs another name")
		}
		j := ScheduleJob{Name: name}
		if err := md.PrimitiveDecode(prim, &j); err != nil {
			return s, fmt.Errorf("schedule.%s: %w", name, err)
		}
		if name == "summary" || name == "digest" { // D198: digest is the summary's old name
			if _, both := raw["summary"]; name == "digest" && both {
				return s, fmt.Errorf("schedule.digest is the old name of schedule.summary; keep one")
			}
			if j.Every.D != 0 || j.Run != "" || j.Timeout.D != 0 || j.OnFail != "" {
				return s, fmt.Errorf("schedule.%s: the summary takes only at = \"HH:MM\" (local, default 08:00); an empty table turns it on outside auto mode", name)
			}
			if _, _, ok := ParseClock(j.At); j.At != "" && !ok {
				return s, fmt.Errorf("schedule.%s: at must be HH:MM (24-hour, local), got %q", name, j.At)
			}
			s.Summary, s.SummaryAt = true, j.At
			continue
		}
		if j.Run == "" {
			if slices.Contains(FutureBuiltins, name) {
				return s, fmt.Errorf("schedule.%s: the built-in %s job isn't built yet; give it run = \"…\" to make it a command job", name, name)
			}
			return s, fmt.Errorf("schedule.%s: run is required (a shell line)", name)
		}
		if (j.Every.D == 0) == (j.At == "") {
			return s, fmt.Errorf("schedule.%s: needs exactly one of every or at", name)
		}
		if _, _, ok := ParseClock(j.At); j.At != "" && !ok {
			return s, fmt.Errorf("schedule.%s: at must be HH:MM (24-hour, local), got %q", name, j.At)
		}
		switch j.OnFail {
		case "":
			j.OnFail = "summary"
		case "summary", "mail", "task":
		default:
			return s, fmt.Errorf("schedule.%s: on_fail must be summary, mail or task, got %q", name, j.OnFail)
		}
		if j.Timeout.D == 0 {
			j.Timeout.D = 30 * time.Minute
		}
		s.Jobs = append(s.Jobs, j)
	}
	return s, nil
}

func cutRange(s string) (from, to string, ok bool) {
	for i := 0; i < len(s); i++ {
		if s[i] == '-' {
			return s[:i], s[i+1:], true
		}
	}
	return "", "", false
}
