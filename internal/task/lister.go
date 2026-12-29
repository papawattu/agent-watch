package task

import "agent-watch/internal/fsutil"

// Lister is Board.List for a caller that asks again and again, as the TUI does each second: a task
// whose file hasn't changed isn't read again (T-44). The zero value is ready, and safe for
// concurrent use.
type Lister struct{ tasks fsutil.Cache[*Task] }

// List is b.List. Callers share the tasks and mustn't change them.
func (l *Lister) List(b *Board) ([]*Task, error) {
	ids, err := b.ids()
	if err != nil {
		return nil, err
	}
	out := make([]*Task, 0, len(ids))
	for _, id := range ids {
		t, err := l.tasks.Get(b.path(id), func() (*Task, error) { return b.read(id) })
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}
