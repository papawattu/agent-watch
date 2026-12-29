package mail

import (
	"path/filepath"
	"sync"

	"agent-watch/internal/fsutil"
)

// Lister is Store.Recent for a caller that asks again and again, as the TUI does each second: a
// mailbox whose directories haven't changed isn't listed again (T-44). A new, read, flagged or
// deleted message changes them. The zero value is ready, and safe for concurrent use.
type Lister struct {
	mu    sync.Mutex
	boxes map[string]listing
}

type listing struct {
	root     string
	limit    int
	new, cur fsutil.Stamp
	es       []Entry
	older    Older
}

// Recent is s.Recent(box, limit). Callers share the entries and mustn't change them.
func (l *Lister) Recent(s *Store, box string, limit int) ([]Entry, Older, error) {
	is := listing{root: s.Root, limit: limit,
		new: fsutil.StampOf(filepath.Join(s.Root, box, "new")), cur: fsutil.StampOf(filepath.Join(s.Root, box, "cur"))}
	l.mu.Lock()
	was, ok := l.boxes[box]
	l.mu.Unlock()
	if ok && was.root == is.root && was.limit == limit && is.new.Same(was.new) && is.cur.Same(was.cur) {
		return was.es, was.older, nil
	}
	var err error
	if is.es, is.older, err = s.Recent(box, limit); err != nil {
		return nil, Older{}, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.boxes == nil {
		l.boxes = map[string]listing{}
	}
	l.boxes[box] = is
	return is.es, is.older, nil
}
