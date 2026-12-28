package cli

import (
	"reflect"
	"sync"
	"time"

	"agent-watch/internal/config"
	"agent-watch/internal/coxswain"
	"agent-watch/internal/ui"
)

// loopCache is one project's Loops as last listed (D98). Lists run on a goroutine of their own, one
// at a time, so no view waits for kubectl (D228).
type loopCache struct {
	mu    sync.Mutex
	loops []coxswain.Loop
	err   string
	at    time.Time // when the last list answered; zero = list now
	known bool      // a list has answered, if only with an error
	// cfg is the [coxswain] these Loops were listed with. A list under way for another one is of no use.
	cfg  *config.Coxswain
	busy chan struct{} // closed when the list under way ends; nil = none is
}

// refresh starts a list when one is due and none is under way. With another [coxswain] than last
// time, it drops the Loops first.
func (c *loopCache) refresh(cx *coxswain.Client, x *config.Coxswain, now func() time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cfg == nil || !reflect.DeepEqual(*c.cfg, *x) {
		c.loops, c.err, c.at, c.known, c.cfg = nil, "", time.Time{}, false, x
	}
	if c.busy != nil || !c.at.IsZero() && now().Sub(c.at) < x.Poll.D {
		return
	}
	done, cfg := make(chan struct{}), c.cfg
	c.busy = done
	go func() {
		ls, err := cx.List()
		c.mu.Lock()
		defer c.mu.Unlock()
		c.busy = nil
		close(done)
		if c.cfg != cfg {
			return // dropped meanwhile: the next Load lists again
		}
		c.at, c.known = now(), true // when it answered: a list that timed out isn't retried at once (D213)
		if err != nil {
			c.err = err.Error()
		} else {
			c.loops, c.err = ls, ""
		}
	}()
}

// expire makes the next refresh list again, whatever the poll interval. The Loops stay meanwhile.
func (c *loopCache) expire() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = time.Time{}
}

// wait returns when no list is under way.
func (c *loopCache) wait() {
	c.mu.Lock()
	busy := c.busy
	c.mu.Unlock()
	if busy != nil {
		<-busy
	}
}

// fill puts the Loops in the snapshot, as they are now.
func (c *loopCache) fill(s *ui.Snapshot) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s.Loops, s.LoopsErr, s.LoopsLoading, s.LoopsBusy = c.loops, c.err, !c.known, c.busy != nil
}

// AwaitLoops returns when the shown project's list of Loops, if one is under way, has ended (D228).
func (b *tuiBackend) AwaitLoops() {
	b.mu.Lock()
	c := &b.loops
	b.mu.Unlock()
	c.wait()
}
