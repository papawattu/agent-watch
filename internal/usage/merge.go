package usage

import (
	"maps"
	"slices"
	"sort"
	"time"
)

// merged is what Attributed returned last, and from what.
type merged struct {
	turns   []Turn
	files   []*file // in the sources' order; nil = no transcript, or one that Since skips
	prices  map[string]Price
	wakes   []Wake
	windows []Window

	// The slice returned before turns, to build the next one in: a copy of every turn each second, for
	// a new one at the end, is most of what a refresh would cost. Its first same turns are those of turns.
	spare []Turn
	same  int
}

// touch notes that turn i is new or has changed since the last merge.
func (f *file) touch(i int) {
	if t := f.turns[i].Time; !f.dirty || t.Before(f.from) {
		f.from, f.dirty = t, true
	}
}

// Attributed is Read followed by Attribute, for a caller that asks again and again (T-44). Only the
// turns from the first one that can have changed on are sorted, priced and attributed again, and with
// nothing new the result is the last one. So callers mustn't change it, and it is good only until the
// second call after the one that returned it (see Forget). The turns are in time order. wakes are in
// time order too, as ReadWakes has them, and like windows are kept.
func (r *Reader) Attributed(srcs []Source, wakes []Wake, windows []Window) ([]Turn, error) {
	files, err := r.readAll(srcs)
	if err != nil {
		return nil, err
	}
	is := merged{files: files, prices: maps.Clone(r.Prices), wakes: wakes, windows: windows}
	was := r.merged
	var from time.Time // turns before it are as they were
	if was.turns != nil && slices.Equal(files, was.files) && maps.Equal(is.prices, was.prices) &&
		slices.EqualFunc(windows, was.windows, sameWindow) {
		changed := false
		for _, f := range files {
			if f != nil && f.dirty && (!changed || f.from.Before(from)) {
				from, changed = f.from, true
			}
		}
		if at, ok := firstChange(was.wakes, wakes); ok && (!changed || at.Before(from)) {
			from, changed = at, true
		}
		if !changed {
			return was.turns, nil
		}
	}
	keep := sort.Search(len(was.turns), func(i int) bool { return !was.turns[i].Time.Before(from) })
	n := 0
	for _, f := range files {
		if f != nil {
			n += len(f.turns)
		}
	}
	out, same := was.spare[:0], min(was.same, keep)
	if cap(out) < n || out == nil {
		out, same = make([]Turn, 0, n+n/8+64), 0 // room for a while
	}
	out = append(out[:same], was.turns[same:keep]...)
	out = appendFrom(out, files, from)
	redone := out[keep:]
	for i := range redone {
		r.price(&redone[i])
	}
	attribute(out, keep, wakes, windows)
	r.Redone += len(redone)
	is.turns, is.spare, is.same = out, was.turns, keep
	r.merged = is
	for _, f := range files {
		if f != nil && f.dirty {
			f.dirty, f.latest = false, time.Time{}
			for i := range f.turns {
				if t := f.turns[i].Time; t.After(f.latest) {
					f.latest = t
				}
			}
		}
	}
	return out, nil
}

// Forget makes the turns returned before the last ones good for ever: r won't build in them.
func (r *Reader) Forget() { r.merged.spare = nil }

// appendFrom adds the files' turns at or after from to out, in time order; at the same time they
// are in the files' order.
func appendFrom(out []Turn, files []*file, from time.Time) []Turn {
	n := len(out)
	for _, f := range files {
		if f == nil || !f.dirty && f.latest.Before(from) {
			continue
		}
		for i := range f.turns {
			if !f.turns[i].Time.Before(from) {
				out = append(out, f.turns[i])
			}
		}
	}
	slices.SortStableFunc(out[n:], func(a, b Turn) int { return a.Time.Compare(b.Time) })
	return out
}

func sameWindow(a, b Window) bool {
	return a.Task == b.Task && a.Agent == b.Agent && a.From.Equal(b.From) && a.To.Equal(b.To)
}

// firstChange is the time of the first wake that a and b don't share.
func firstChange(a, b []Wake) (time.Time, bool) {
	if len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0]) {
		return time.Time{}, false
	}
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	switch {
	case i < len(a) && i < len(b) && a[i].At.Before(b[i].At), i < len(a) && i == len(b):
		return a[i].At, true
	case i < len(b):
		return b[i].At, true
	}
	return time.Time{}, false
}

// From is the turns at or after t of turns in time order.
func From(turns []Turn, t time.Time) []Turn {
	return turns[sort.Search(len(turns), func(i int) bool { return !turns[i].Time.Before(t) }):]
}

// Rates is each agent's Rate, of turns in time order; an agent without a turn in the window has none.
func Rates(turns []Turn, now time.Time) map[string]float64 {
	out := map[string]float64{}
	for _, t := range From(turns, now.Add(-RateWindow)) {
		if !t.Time.After(now) && t.Wake != Heartbeat { // D249, as in Rate
			out[t.Agent] += float64(t.Tokens()) / RateWindow.Minutes()
		}
	}
	return out
}
