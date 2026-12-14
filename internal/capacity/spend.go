package capacity

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"agent-watch/internal/coxswain"
	"agent-watch/internal/fsutil"
)

// spent is the shared record of today's Loop tokens: by Loop ("ns/name"), the most seen.
type spent struct {
	Day   string           `json:"day"` // UTC, 2006-01-02
	Loops map[string]int64 `json:"loops"`
}

// Spend records the tokens of every Loop in all created today (UTC) in the file at path, shared
// by every project's watcher, and returns today's total (D166). A Loop keeps the most tokens it
// was seen with, so one deleted later in the day still counts. A new day starts at zero.
// Watchers writing at once can lose each other's update; a Loop still listed is put back on
// the next pass.
func Spend(path string, all []coxswain.Loop, now time.Time) (int64, error) {
	day := now.UTC().Format(time.DateOnly)
	s := spent{Day: day, Loops: map[string]int64{}}
	if raw, err := os.ReadFile(path); err == nil {
		var old spent
		if json.Unmarshal(raw, &old) == nil && old.Day == day && old.Loops != nil {
			s = old
		}
	} else if !os.IsNotExist(err) {
		return 0, err
	}
	for _, l := range all {
		if l.Created.UTC().Format(time.DateOnly) != day {
			continue
		}
		ref := l.Namespace + "/" + l.Name
		s.Loops[ref] = max(s.Loops[ref], int64(l.Tokens))
	}
	var total int64
	for _, n := range s.Loops {
		total += n
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return 0, err
	}
	if err := fsutil.WriteAtomic(path, raw, 0o644); err != nil {
		return 0, fmt.Errorf("recording Loop tokens: %w", err)
	}
	return total, nil
}

// Tokens shows a token count briefly: 950, 12.3k, 50.1M.
func Tokens(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1e3)
	}
	return fmt.Sprint(n)
}

// SpentToday reads today's Loop tokens from the record at path without changing it (D170).
func SpentToday(path string, now time.Time) (int64, error) {
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	var s spent
	if json.Unmarshal(raw, &s) != nil || s.Day != now.UTC().Format(time.DateOnly) {
		return 0, nil
	}
	var total int64
	for _, n := range s.Loops {
		total += n
	}
	return total, nil
}
