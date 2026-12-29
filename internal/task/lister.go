package task

import (
	"sync"

	"agent-watch/internal/fsutil"
)

// Lister is Board.List for a caller that asks again and again, as the TUI does each second: a task
// whose file hasn't changed isn't read again (T-44). The zero value is ready, and safe for
// concurrent use.
type Lister struct {
	mu    sync.Mutex
	tasks map[string]listed // by path
}

type listed struct {
	stamp fsutil.Stamp
	t     *Task
}

// List is b.List. Callers share the tasks and mustn't change them.
func (l *Lister) List(b *Board) ([]*Task, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ids, err := b.ids()
	if err != nil {
		return nil, err
	}
	out, now := make([]*Task, 0, len(ids)), make(map[string]listed, len(ids))
	for _, id := range ids {
		p := b.path(id)
		is, was := listed{stamp: fsutil.StampOf(p)}, l.tasks[p]
		if was.t != nil && is.stamp.Same(was.stamp) {
			is.t = was.t
		} else if is.t, err = b.read(id); err != nil {
			return nil, err
		}
		now[p] = is
		out = append(out, is.t)
	}
	l.tasks = now
	return out, nil
}
