package capacity

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"agent-watch/internal/config"
)

// Priority orders who may start a turn on a group that's short of capacity (D180).
type Priority int

const (
	// Normal is new work: a work reminder, ordinary mail.
	Normal Priority = iota
	// Loop is a coxswain Loop starting.
	Loop
	// Urgent is mail that moves a task along: merged, a review request or verdict, a QA result.
	// Urgent waiters reserve capacity, so Loops and new work wait for them.
	Urgent
)

// UrgentKinds are the mail kinds that move a task along (D180): an agent with one unread is an
// urgent waiter.
var UrgentKinds = map[string]bool{"merged": true, "review-request": true, "approved": true, "changes-requested": true,
	"qa-passed": true, "qa-failed": true}

// Load is a group's vLLM servers' load: queued and running requests summed, and the fullest
// server's KV cache use (0-1).
type Load struct {
	Running, Waiting int
	KV               float64
}

// ParseMetrics reads one vLLM server's Prometheus /metrics page.
func ParseMetrics(page string) (Load, error) {
	var l Load
	seen := false
	sc := bufio.NewScanner(strings.NewReader(page))
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "#") {
			continue
		}
		name, rest := line, ""
		if i := strings.IndexAny(line, "{ "); i >= 0 {
			name, rest = line[:i], line[i:]
		}
		if j := strings.LastIndex(rest, "}"); j >= 0 {
			rest = rest[j+1:]
		}
		f := strings.Fields(rest)
		if len(f) == 0 {
			continue
		}
		v, err := strconv.ParseFloat(f[0], 64)
		if err != nil {
			continue
		}
		switch name {
		case "vllm:num_requests_running":
			l.Running += int(v)
			seen = true
		case "vllm:num_requests_waiting":
			l.Waiting += int(v)
			seen = true
		case "vllm:kv_cache_usage_perc", "vllm:gpu_cache_usage_perc":
			l.KV = max(l.KV, v)
			seen = true
		}
	}
	if !seen {
		return l, fmt.Errorf("no vLLM metrics on the page")
	}
	return l, nil
}

// loadTTL is how long one reading of the servers' metrics is used.
const loadTTL = 5 * time.Second

// Gate gates a group on its servers' real load (D180). It lives as long as the watcher, so its
// record of recent starts carries across passes.
type Gate struct {
	Name  string
	Group config.Group
	Get   func(url string) (string, error) // nil = HTTP GET with a 3s timeout
	Now   func() time.Time

	mu     sync.Mutex
	at     time.Time
	last   Load
	err    error
	starts []time.Time
}

// NewGate is a gate for a group with metrics.
func NewGate(name string, g config.Group) *Gate { return &Gate{Name: name, Group: g} }

func (g *Gate) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

func httpGet(url string) (string, error) {
	c := &http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: %s", url, resp.Status)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return string(b), err
}

// Load reads the servers' metrics, at most once per loadTTL. Any server unreadable is an error.
func (g *Gate) Load() (Load, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	if !g.at.IsZero() && now.Sub(g.at) < loadTTL {
		return g.last, g.err
	}
	get := g.Get
	if get == nil {
		get = httpGet
	}
	var sum Load
	var err error
	for _, u := range g.Group.Metrics {
		page, gerr := get(u)
		if gerr != nil {
			err = gerr
			break
		}
		l, perr := ParseMetrics(page)
		if perr != nil {
			err = fmt.Errorf("%s: %w", u, perr)
			break
		}
		sum.Running += l.Running
		sum.Waiting += l.Waiting
		sum.KV = max(sum.KV, l.KV)
	}
	g.at, g.last, g.err = now, sum, err
	return sum, err
}

// Start records a turn or Loop started on the group, against the burst.
func (g *Gate) Start() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.starts = append(g.starts, g.now())
}

func (g *Gate) recent() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	cut := g.now().Add(-g.Group.Window.D)
	keep := g.starts[:0]
	for _, t := range g.starts {
		if t.After(cut) {
			keep = append(keep, t)
		}
	}
	g.starts = keep
	return len(keep)
}

// Full says why the group can take no new turn at priority p, with reserved starts held for
// urgent waiters. live is false when the metrics can't be read: the caller counts slots.
func (g *Gate) Full(p Priority, reserved int) (why string, full, live bool) {
	l, err := g.Load()
	if err != nil {
		return "", false, false
	}
	switch {
	case l.Waiting > g.Group.MaxWaiting:
		return fmt.Sprintf("%s busy: %d requests waiting in vLLM", g.Name, l.Waiting), true, true
	case l.KV >= g.Group.MaxKV:
		return fmt.Sprintf("%s busy: KV cache %.0f%%", g.Name, 100*l.KV), true, true
	}
	n := g.recent()
	left := g.Group.Burst - n
	if left <= 0 {
		return fmt.Sprintf("%s: %d new turns in the last %s", g.Name, n, g.Group.Window.D), true, true
	}
	if p < Urgent && left-reserved <= 0 {
		return fmt.Sprintf("%s: after %d waiting with merged, review or QA work", g.Name, reserved), true, true
	}
	return "", false, true
}
