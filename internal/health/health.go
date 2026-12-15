// Package health is the built-in health job (D201, scheduled-jobs S5): what has gone quietly
// wrong, before an agent trips on it. Each check is deterministic and gives ok, warn or fail with
// one line. Health never acts: it reports in the summary, and mails the human at once only when
// a failure blocks the team, once when it starts and once when it recovers.
package health

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"agent-watch/internal/capacity"
	"agent-watch/internal/decisions"
	"agent-watch/internal/fsutil"
)

// Statuses of a check.
const (
	OK   = "ok"
	Warn = "warn"
	Fail = "fail"
)

// Result is one check's outcome, as health.json keeps it.
type Result struct {
	Check  string `json:"check"`
	Status string `json:"status"`
	Line   string `json:"line"`
	// Blocks: a failure that stops the team (every agent's endpoint down, the disk nearly full,
	// the cluster unreachable with remote work open). It's mailed at once.
	Blocks bool `json:"blocks,omitempty"`
	// FailingSince is the first run of the current failure; Mailed, that the human was told.
	FailingSince time.Time `json:"failing_since,omitzero"`
	Mailed       bool      `json:"mailed,omitempty"`
}

// Endpoint is a model endpoint the team's agents use.
type Endpoint struct {
	Name    string
	URL     string   // its base URL, as pi's models.json has it ("http://host:8000/v1")
	Agents  []string // the agents that use it
	Metrics []string // its group's vLLM /metrics URLs (D180); none = not read
}

// Timeout is how long an endpoint, the cluster or the git remote has to answer.
const Timeout = 5 * time.Second

// Checker runs the checks. A nil or empty source skips its check.
type Checker struct {
	// Doctor is aw doctor's findings as lines (D132, D184); nil = not checked.
	Doctor func() []string
	// Endpoints are checked with GET <base>/v1/models; Agents is every agent of the team with a
	// model endpoint, checked or not: when all of them are on endpoints that are down, the team
	// is blocked.
	Endpoints []Endpoint
	Agents    []string
	HTTP      *http.Client  // nil = a plain client with Timeout
	Timeout   time.Duration // 0 = Timeout
	// Cluster reaches coxswain the way aw already does (a Loop list); nil = the project uses no
	// cluster. RemoteOpen is the remote agents' open tasks. GitRemote is git ls-remote'd.
	Cluster    func() error
	RemoteOpen int
	GitRemote  string
	// Git runs git in the project root with a timeout; nil = git in Root.
	Git  func(timeout time.Duration, args ...string) (string, error)
	Root string
	// Paths are the project's root and the scratch dir; Free reads free bytes (nil = Free).
	Paths   []string
	Free    func(path string) (int64, error)
	DiskMin int64
	// Branch is the integration branch; more than Unpushed commits ahead of its upstream warns.
	Branch   string
	Unpushed int
}

func (c *Checker) timeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return Timeout
}

func (c *Checker) git(timeout time.Duration, args ...string) (string, error) {
	if c.Git != nil {
		return c.Git(timeout, args...)
	}
	return Git(c.Root, timeout, args...)
}

// Git runs git in dir, killed after timeout.
func Git(dir string, timeout time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return "", fmt.Errorf("no answer in %s", timeout)
	}
	if err != nil {
		return "", fmt.Errorf("%v: %s", err, firstLine(string(out)))
	}
	return string(out), nil
}

// Run runs the checks: doctor, endpoints, coxswain, disk, unpushed.
func (c *Checker) Run() []Result {
	var out []Result
	if c.Doctor != nil {
		out = append(out, c.doctor())
	}
	out = append(out, c.endpoints())
	if c.Cluster != nil {
		out = append(out, c.coxswain())
	}
	if len(c.Paths) > 0 {
		out = append(out, c.disk())
	}
	if c.Branch != "" {
		out = append(out, c.unpushed())
	}
	return out
}

func (c *Checker) doctor() Result {
	fs := c.Doctor()
	if len(fs) == 0 {
		return Result{Check: "doctor", Status: OK, Line: "doctor: no problems"}
	}
	return Result{Check: "doctor", Status: Warn, Line: "doctor: " + strings.Join(fs, "; ")}
}

// ModelsURL is where an endpoint lists its models: <base>/v1/models, the base's own /v1 kept.
func ModelsURL(base string) string {
	base = strings.TrimRight(base, "/")
	if strings.HasSuffix(base, "/v1") {
		return base + "/models"
	}
	return base + "/v1/models"
}

func (c *Checker) get(url string) (string, error) {
	h := c.HTTP
	if h == nil {
		h = &http.Client{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), c.timeout())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := h.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("no answer in %s", c.timeout())
		}
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return "", errors.New(resp.Status)
	}
	return string(b), err
}

func (c *Checker) endpoints() Result {
	r := Result{Check: "endpoints", Status: OK}
	if len(c.Endpoints) == 0 {
		r.Line = "endpoints: none to check"
		return r
	}
	var parts []string
	served := map[string]bool{} // agents on an endpoint that answers, or one not checked
	for _, a := range c.Agents {
		served[a] = true
	}
	for _, ep := range c.Endpoints {
		if _, err := c.get(ModelsURL(ep.URL)); err != nil {
			r.Status = Warn
			parts = append(parts, fmt.Sprintf("%s down (%s): %s", ep.Name, strings.Join(ep.Agents, ", "), firstLine(err.Error())))
			for _, a := range ep.Agents {
				served[a] = false
			}
			continue
		}
		p := ep.Name + " up"
		if len(ep.Metrics) > 0 {
			l, err := c.load(ep.Metrics)
			if err != nil {
				r.Status = Warn
				p += " (metrics not read: " + firstLine(err.Error()) + ")"
			} else {
				p += fmt.Sprintf(" (%d waiting, KV %.0f%%)", l.Waiting, 100*l.KV)
			}
		}
		parts = append(parts, p)
	}
	down := 0
	for _, ok := range served {
		if !ok {
			down++
		}
	}
	if down > 0 && down == len(served) {
		r.Status, r.Blocks = Fail, true
	}
	r.Line = "endpoints: " + strings.Join(parts, "; ")
	return r
}

// load reads a group's vLLM servers as the load gate does (D180): waiting summed, the fullest KV.
func (c *Checker) load(urls []string) (capacity.Load, error) {
	var sum capacity.Load
	for _, u := range urls {
		page, err := c.get(u)
		if err != nil {
			return sum, fmt.Errorf("%s: %w", u, err)
		}
		l, err := capacity.ParseMetrics(page)
		if err != nil {
			return sum, fmt.Errorf("%s: %w", u, err)
		}
		sum.Running += l.Running
		sum.Waiting += l.Waiting
		sum.KV = max(sum.KV, l.KV)
	}
	return sum, nil
}

func (c *Checker) coxswain() Result {
	r := Result{Check: "coxswain", Status: OK}
	var parts []string
	done := make(chan error, 1)
	go func() { done <- c.Cluster() }()
	var err error
	select {
	case err = <-done:
	case <-time.After(6 * c.timeout()): // kubectl has its own timeouts; this one is a backstop
		err = fmt.Errorf("no answer in %s", 6*c.timeout())
	}
	if err != nil {
		r.Status = Fail
		p := "cluster unreachable"
		if c.RemoteOpen > 0 {
			r.Blocks = true
			p += fmt.Sprintf(" with %d open remote task%s", c.RemoteOpen, plural(c.RemoteOpen))
		}
		parts = append(parts, p+": "+firstLine(err.Error()))
	} else {
		parts = append(parts, "cluster reachable")
	}
	if c.GitRemote != "" {
		if _, err := c.git(2*c.timeout(), "ls-remote", "--heads", c.GitRemote); err != nil {
			r.Status = Fail
			parts = append(parts, fmt.Sprintf("git remote %s unreachable: %s", c.GitRemote, firstLine(err.Error())))
		} else {
			parts = append(parts, "git remote "+c.GitRemote+" reachable")
		}
	}
	r.Line = "coxswain: " + strings.Join(parts, ", ")
	return r
}

// Free is the bytes free to an unprivileged user on path's filesystem; a path that doesn't exist
// yet is measured at its nearest existing parent.
func Free(path string) (int64, error) {
	p := path
	for {
		var st syscall.Statfs_t
		err := syscall.Statfs(p, &st)
		if err == nil {
			return int64(st.Bavail) * int64(st.Bsize), nil
		}
		parent := filepath.Dir(p)
		if !errors.Is(err, syscall.ENOENT) || parent == p {
			return 0, fmt.Errorf("%s: %w", path, err)
		}
		p = parent
	}
}

func gbs(n int64) string { return fmt.Sprintf("%.1f GB", float64(n)/1e9) }

func (c *Checker) disk() Result {
	r := Result{Check: "disk", Status: OK}
	free := c.Free
	if free == nil {
		free = Free
	}
	var parts []string
	for _, p := range c.Paths {
		n, err := free(p)
		if err != nil {
			r.Status = Warn
			parts = append(parts, "not read: "+firstLine(err.Error()))
			continue
		}
		part := gbs(n) + " free on " + p
		switch {
		case n < c.DiskMin/5:
			r.Status, r.Blocks = Fail, true
			part += " (under " + gbs(c.DiskMin/5) + ", a fifth of disk_min)"
		case n < c.DiskMin:
			if r.Status == OK {
				r.Status = Warn
			}
			part += " (under " + gbs(c.DiskMin) + ")"
		}
		parts = append(parts, part)
	}
	r.Line = "disk: " + strings.Join(parts, ", ")
	return r
}

func (c *Checker) unpushed() Result {
	r := Result{Check: "unpushed", Status: OK}
	up, err := c.git(c.timeout(), "rev-parse", "--abbrev-ref", "--symbolic-full-name", c.Branch+"@{upstream}")
	if err != nil {
		r.Line = "unpushed: " + c.Branch + " has no upstream"
		return r
	}
	up = strings.TrimSpace(up)
	out, err := c.git(c.timeout(), "rev-list", "--count", up+".."+c.Branch)
	n, cerr := strconv.Atoi(strings.TrimSpace(out))
	if err != nil || cerr != nil {
		r.Status = Warn
		r.Line = "unpushed: not counted: " + firstLine(errors.Join(err, cerr).Error())
		return r
	}
	r.Line = fmt.Sprintf("unpushed: %s is %d commit%s ahead of %s", c.Branch, n, plural(n), up)
	if n > c.Unpushed {
		r.Status = Warn
		r.Line += fmt.Sprintf(" (over %d)", c.Unpushed)
	}
	return r
}

// State is .aw/state/health.json: the last run.
type State struct {
	At     time.Time `json:"at"`
	Checks []Result  `json:"checks"`
}

// Path is health.json under a project's .aw/state.
func Path(stateDir string) string { return filepath.Join(stateDir, "health.json") }

// Load reads health.json; a missing file is a state with no run.
func Load(stateDir string) (*State, error) {
	st := &State{}
	b, err := os.ReadFile(Path(stateDir))
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, st); err != nil {
		return nil, fmt.Errorf("%s: %w", Path(stateDir), err)
	}
	return st, nil
}

// Record keeps a run's results in health.json: since when each failing check has failed, and
// whether the human was told. A blocking failure mails the human once (mail(subject, body)) and
// once more when it's over, not at every run in between. A mail that fails is tried again at the
// next run, and Record returns its error after saving.
func Record(stateDir string, rs []Result, now time.Time, mail func(subject, body string) error) ([]Result, error) {
	prev, err := Load(stateDir)
	if err != nil {
		prev = &State{} // a damaged file is replaced; at worst a failure is mailed again
	}
	before := map[string]Result{}
	for _, r := range prev.Checks {
		before[r.Check] = r
	}
	var errs []error
	out := slices.Clone(rs)
	for i := range out {
		r, was := &out[i], before[out[i].Check]
		r.FailingSince = time.Time{}
		if r.Status == Fail {
			r.FailingSince = now
			if was.Status == Fail && !was.FailingSince.IsZero() {
				r.FailingSince = was.FailingSince
			}
		}
		blocking := r.Status == Fail && r.Blocks
		switch {
		case blocking && was.Mailed:
			r.Mailed = true
		case blocking:
			err := mail("health: "+r.Check+" failing, the team is blocked",
				r.Line+"\n\nThis blocks the team. aw mails once more when it recovers; the rest waits for the summary.\n")
			r.Mailed = err == nil
			errs = append(errs, err)
		case was.Mailed:
			err := mail("health: "+r.Check+" recovered", r.Line+"\n")
			r.Mailed = err != nil // try again next run
			errs = append(errs, err)
		}
	}
	// A check that didn't run this time but was mailed as failing stays in the file, so its
	// recovery is still mailed when it runs again.
	for _, was := range prev.Checks {
		if was.Mailed && !slices.ContainsFunc(out, func(r Result) bool { return r.Check == was.Check }) {
			out = append(out, was)
		}
	}
	b, err := json.MarshalIndent(State{At: now, Checks: out}, "", "  ")
	if err == nil {
		if err = os.MkdirAll(stateDir, 0o755); err == nil {
			err = fsutil.WriteAtomic(Path(stateDir), b, 0o644)
		}
	}
	errs = append(errs, err)
	return out, errors.Join(errs...)
}

// Line is the summary's line (D198's summary): "Health: ok", or "Health: ok, except" the lines
// of the checks that warn or fail, a failure with how long it has failed. "" before any run.
func Line(stateDir string, now time.Time) string {
	st, err := Load(stateDir)
	if err != nil {
		return "Health: not read: " + firstLine(err.Error())
	}
	if st.At.IsZero() {
		return ""
	}
	var bad []string
	for _, r := range st.Checks {
		switch r.Status {
		case OK:
		case Fail:
			l := r.Line
			if age := decisions.Age(now.Sub(r.FailingSince)); r.FailingSince.IsZero() || age == "new" {
				l += ", just started failing"
			} else {
				l += ", failing for " + age
			}
			bad = append(bad, l)
		default:
			bad = append(bad, r.Line)
		}
	}
	if len(bad) == 0 {
		return "Health: ok"
	}
	return "Health: ok, except " + strings.Join(bad, "; ")
}

// Format is aw health's output and the job's: one line per check, its status first.
func Format(rs []Result) string {
	var b strings.Builder
	for _, r := range rs {
		s := r.Status
		if s == Fail {
			s = "FAIL"
		}
		fmt.Fprintf(&b, "%-6s%s\n", s, r.Line)
	}
	return b.String()
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}
