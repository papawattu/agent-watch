package ui

import (
	"slices"
	"strings"
	"time"

	"agent-watch/internal/usage"
)

// The ACTIVITY meters on :agents (D222): tokens per minute over [ui] activity_window. They are worked
// out from the snapshot's turns at each recompute; nothing is kept between refreshes.

const (
	maxBuckets  = 240 // Q2
	minMeter    = 20  // cells; with less room the column goes
	maxMeter    = 40
	meterLevels = 8
)

var meterBars = [meterLevels]string{"▁", "▂", "▃", "▄", "▅", "▆", "▇", "█"}

// activity is one agent's meter.
type activity struct {
	rates   []float64 // tokens per minute in each bucket, oldest first
	scale   float64   // the rate of a full bar
	alert   float64   // burn_alert; 0 = none
	burning bool      // over burn_alert by usage.Rate, as the row's note says
}

// bucketWidth is the shortest whole number of minutes that cuts window into at most maxBuckets.
func bucketWidth(window time.Duration) time.Duration {
	const most = maxBuckets * time.Minute
	return max((window+most-1)/most, 1) * time.Minute
}

func bucketCount(window time.Duration) int {
	width := bucketWidth(window)
	return int((window + width - 1) / width)
}

// buckets is each agent's tokens per minute over the window. The buckets are aligned to the clock and
// the last one holds now, so they stay put until the next one begins.
func buckets(turns []usage.Turn, now time.Time, window time.Duration) map[string][]float64 {
	width := bucketWidth(window)
	n := bucketCount(window)
	from := now.Truncate(width).Add(-time.Duration(n-1) * width)
	out := map[string][]float64{}
	for _, t := range turns {
		if t.Time.Before(from) || t.Time.After(now) || t.Wake == usage.Heartbeat { // D249: not activity, as in usage.Rate
			continue
		}
		if out[t.Agent] == nil {
			out[t.Agent] = make([]float64, n)
		}
		out[t.Agent][int(t.Time.Sub(from)/width)] += float64(t.Tokens()) / width.Minutes()
	}
	return out
}

// draw is the meter in at most w cells, oldest first. A cell that covers several buckets shows the
// highest, so no spike is lost. The newest cell of a burning agent is full and red, whatever its
// own minute was, so the meter and the row's note agree.
func (m *activity) draw(w int) string {
	n := len(m.rates)
	w = min(w, n)
	var b, run strings.Builder
	last := 0 // the colour level of run
	flush := func() {
		if run.Len() > 0 {
			b.WriteString(ramp(last, meterLevels).Render(run.String()))
			run.Reset()
		}
	}
	for i := range w {
		rate := slices.Max(m.rates[i*n/w : (i+1)*n/w])
		bar, colour := meterLevel(rate, m.scale), m.colour(rate)
		if m.burning && i == w-1 {
			bar, colour = meterLevels-1, meterLevels-1
		}
		if colour != last {
			flush()
		}
		last = colour
		run.WriteString(meterBars[bar])
	}
	flush()
	return b.String()
}

// meterLevel is rate's height: 0 only for nothing at all, the top only from scale on.
func meterLevel(rate, scale float64) int {
	switch {
	case rate <= 0:
		return 0
	case rate >= scale:
		return meterLevels - 1
	}
	return 1 + int(rate/scale*(meterLevels-2))
}

// colour is rate's level on the ramp. It goes by burn_alert when there is one, and only a rate that
// reaches it gets the burn colour: a full bar on the peak scale isn't an alert.
func (m *activity) colour(rate float64) int {
	if m.alert <= 0 {
		return min(meterLevel(rate, m.scale), meterLevels-3) // the last level still in meter.high
	}
	if rate >= m.alert {
		return meterLevels - 1
	}
	return min(meterLevel(rate, m.alert), meterLevels-3)
}

// activityWindow is Options.ActivityWindow, or its default.
func (a *App) activityWindow() time.Duration {
	if w := a.opts.ActivityWindow; w > 0 {
		return w
	}
	return time.Hour
}

// activities are the agents' meters, on one scale so that they compare. An agent without turns has a
// flat one, but a remote agent has none: its turns aren't in the snapshot.
func (a *App) activities(burning map[string]bool) map[string]*activity {
	if !a.turnsIn {
		return nil
	}
	window := a.activityWindow()
	rates := buckets(usage.From(a.snap.Turns, a.now().Add(-window-bucketWidth(window))), a.now(), window)
	alert, scale := float64(a.snap.BurnAlert), 0.0
	out := map[string]*activity{}
	for _, ag := range a.snap.Agents {
		rs := rates[ag.Name]
		if rs == nil {
			if ag.State == "remote" {
				continue
			}
			rs = make([]float64, bucketCount(a.activityWindow()))
		}
		scale = max(scale, slices.Max(rs))
		out[ag.Name] = &activity{rates: rs, alert: alert, burning: burning[ag.Name]}
	}
	if a.opts.ActivityBurn && alert > 0 {
		scale = alert
	}
	for _, m := range out {
		m.scale = scale
	}
	return out
}

// windowName is a window as [ui] activity_window spells it: 15m, 1h.
func windowName(d time.Duration) string {
	s := strings.TrimSuffix(d.String(), "0s")
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}
