package config

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Cleanup is [cleanup] in aw.toml: the cleanup job's settings (D200, scheduled-jobs S1).
type Cleanup struct {
	// Keep: a finished task's merged branch, and an aw run record, older than this goes (7d).
	Keep Age `toml:"keep"`
	// MailKeep is aw mail purge's --older-than for the daily purge (72h, its default).
	MailKeep Age `toml:"mail_keep"`
	// LogMax: a jsonl log in .aw/state bigger than this is rotated into state/old/ (10MB).
	LogMax Size `toml:"log_max"`
	// LogKeep: a rotated log older than this goes (30d).
	LogKeep Age `toml:"log_keep"`
}

func cleanupDefaults(c *Cleanup) {
	if c.Keep.D == 0 {
		c.Keep.D = 7 * 24 * time.Hour
	}
	if c.MailKeep.D == 0 {
		c.MailKeep.D = 72 * time.Hour
	}
	if c.LogMax.N == 0 {
		c.LogMax.N = 10_000_000
	}
	if c.LogKeep.D == 0 {
		c.LogKeep.D = 30 * 24 * time.Hour
	}
}

// Age is a Go duration or a number of days ("7d"), positive.
type Age struct{ D time.Duration }

func (a *Age) UnmarshalText(b []byte) error {
	s := string(b)
	var d time.Duration
	if n, ok := strings.CutSuffix(s, "d"); ok {
		f, err := strconv.ParseFloat(n, 64)
		if err != nil {
			return fmt.Errorf("%q: want a duration such as 72h or 7d", s)
		}
		d = time.Duration(f * float64(24*time.Hour))
	} else {
		var err error
		if d, err = time.ParseDuration(s); err != nil {
			return fmt.Errorf("%q: want a duration such as 72h or 7d", s)
		}
	}
	if d <= 0 {
		return fmt.Errorf("%q must be positive", s)
	}
	a.D = d
	return nil
}

// Size is a number of bytes, with B, KB, MB or GB (powers of 1000), positive: "10MB".
type Size struct{ N int64 }

func (z *Size) UnmarshalText(b []byte) error {
	s := strings.TrimSpace(string(b))
	mult := int64(1)
	for _, u := range []struct {
		suffix string
		n      int64
	}{{"GB", 1e9}, {"MB", 1e6}, {"KB", 1e3}, {"B", 1}} {
		if n, ok := strings.CutSuffix(s, u.suffix); ok {
			s, mult = strings.TrimSpace(n), u.n
			break
		}
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f <= 0 {
		return fmt.Errorf("%q: want a positive size such as 10MB", string(b))
	}
	z.N = int64(f * float64(mult))
	return nil
}
