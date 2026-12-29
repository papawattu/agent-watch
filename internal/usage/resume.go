package usage

import (
	"encoding/json"
	"os"

	"agent-watch/internal/fsutil"
)

// savedVersion changes when the saved form, or what a turn is made of, does.
const savedVersion = 4

// saved is a Reader's state on disk (D217). An offset is only of use with the turns before it, so
// both are kept.
type saved struct {
	Version int                   `json:"version"`
	Files   map[string]*savedFile `json:"files"` // by transcript path
	Lives   Lives                 `json:"lives"` // the lifetimes its turns were judged by
}

type savedFile struct {
	Offset int64          `json:"offset"`
	Turns  []Turn         `json:"turns,omitempty"`
	Msgs   map[string]int `json:"msgs,omitempty"`
	Tools  map[string]int `json:"tools,omitempty"`
	Cache  cacheState     `json:"cache"`
}

// openTurns is how many of a transcript's last turns can still get lines after a restart: the
// rest of a message, or a tool's result. Only their ids are saved.
const openTurns = 64

// Save writes what r knows to path, for Restore, when it has taken in at least min bytes since the
// last Save. The file holds every turn, so writing it on each refresh would cost more than reading
// those bytes again.
func (r *Reader) Save(path string, min int64) error {
	if r.unsaved == 0 || r.unsaved < min {
		return nil
	}
	s := saved{Version: savedVersion, Files: map[string]*savedFile{}, Lives: r.lives}
	for p, f := range r.files {
		from := len(f.turns) - openTurns
		s.Files[p] = &savedFile{Offset: f.offset, Turns: f.turns, Msgs: idsFrom(f.byMsg, from), Tools: idsFrom(f.byTool, from), Cache: f.state}
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := fsutil.WriteAtomic(path, b, 0o644); err != nil {
		return err
	}
	r.unsaved = 0
	return nil
}

func idsFrom(ids map[string]int, from int) map[string]int {
	out := map[string]int{}
	for id, i := range ids {
		if i >= from {
			out[id] = i
		}
	}
	return out
}

// Restore makes a new Reader continue where the one that saved path stopped. The file is a cache:
// what is missing, damaged or from another version is read from the transcripts again.
func (r *Reader) Restore(path string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var s saved
	if json.Unmarshal(raw, &s) != nil || s.Version != savedVersion {
		return
	}
	r.files, r.lives = map[string]*file{}, s.Lives
	for p, f := range s.Files {
		if f == nil || f.Offset < 0 || !within(f.Msgs, len(f.Turns)) || !within(f.Tools, len(f.Turns)) ||
			f.Cache.Last < 0 || f.Cache.Last > len(f.Turns) {
			continue
		}
		// dirty: to Attributed its turns are all new (T-44).
		r.files[p] = &file{offset: f.Offset, turns: f.Turns, byMsg: orEmpty(f.Msgs), byTool: orEmpty(f.Tools), state: f.Cache, dirty: true}
	}
}

func within(ids map[string]int, n int) bool {
	for _, i := range ids {
		if i < 0 || i >= n {
			return false
		}
	}
	return true
}

func orEmpty(m map[string]int) map[string]int {
	if m == nil {
		return map[string]int{}
	}
	return m
}
