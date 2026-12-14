package capacity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"time"

	"agent-watch/internal/fsutil"
)

// Turns is the file every project's watcher shares to take turns at the shared limits (D168):
// per project, whether it has tasks waiting on them and when its last Loop started.
type Turns struct {
	Path string
	Now  func() time.Time
}

type turn struct {
	Waiting bool      `json:"waiting"`
	Last    time.Time `json:"last"` // its newest Loop's start
	At      time.Time `json:"at"`   // when its watcher wrote this
}

// fresh is how long a record counts: a watcher that stopped stops holding others back.
const fresh = 5 * time.Minute

func (t Turns) read() (map[string]turn, error) {
	out := map[string]turn{}
	raw, err := os.ReadFile(t.Path)
	if os.IsNotExist(err) {
		return out, nil
	} else if err != nil {
		return nil, err
	}
	if json.Unmarshal(raw, &out) != nil {
		return map[string]turn{}, nil
	}
	return out, nil
}

// last is when project's last Loop started: the later of its record and seen (from the cluster).
func last(ts map[string]turn, project string, seen time.Time) time.Time {
	if r := ts[project].Last; r.After(seen) {
		return r
	}
	return seen
}

// Ahead are the other projects, freshly recorded as waiting, whose last Loop started before
// project's (seen: its newest Loop in the cluster), ties going by name. project waits for them.
func (t Turns) Ahead(project string, seen time.Time) ([]string, error) {
	ts, err := t.read()
	if err != nil {
		return nil, err
	}
	mine, now := last(ts, project, seen), t.Now()
	var out []string
	for p, r := range ts {
		if p == project || !r.Waiting || now.Sub(r.At) > fresh {
			continue
		}
		if r.Last.Before(mine) || r.Last.Equal(mine) && p < project {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out, nil
}

// Record writes project's turn: whether it has tasks waiting on the shared limits, and when its
// last Loop started (never earlier than recorded before).
func (t Turns) Record(project string, waiting bool, seen time.Time) error {
	ts, err := t.read()
	if err != nil {
		return err
	}
	ts[project] = turn{Waiting: waiting, Last: last(ts, project, seen), At: t.Now()}
	raw, err := json.Marshal(ts)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(t.Path), 0o755); err != nil {
		return err
	}
	return fsutil.WriteAtomic(t.Path, raw, 0o644)
}
