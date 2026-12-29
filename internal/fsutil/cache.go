package fsutil

import "sync"

// Cache keeps what was read from files, by path, for as long as they don't change (T-44). It is for
// a caller that asks again and again, as the TUI does each second. The zero value is ready, and safe
// for concurrent use.
type Cache[T any] struct {
	mu sync.Mutex
	m  map[string]cached[T]
}

type cached[T any] struct {
	stamp Stamp
	v     T
}

// Get is read(), which reads path, or what it returned last when path hasn't changed since. Callers
// share the value and mustn't change it. An error isn't kept.
func (c *Cache[T]) Get(path string, read func() (T, error)) (T, error) {
	stamp := StampOf(path)
	c.mu.Lock()
	was, ok := c.m[path]
	c.mu.Unlock()
	if ok && stamp.Same(was.stamp) {
		return was.v, nil
	}
	v, err := read()
	if err != nil {
		return v, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]cached[T]{}
	}
	c.m[path] = cached[T]{stamp, v}
	return v, nil
}
