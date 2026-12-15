package health

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const gb = 1_000_000_000

// vllm is an httptest endpoint: /v1/models answers while up, /metrics with its load.
func vllm(t *testing.T, up *bool, waiting int, kv float64) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !*up {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"m"}]}`)
		case "/metrics":
			fmt.Fprintf(w, "# HELP x\nvllm:num_requests_running{m=\"x\"} 1\nvllm:num_requests_waiting{m=\"x\"} %d\nvllm:kv_cache_usage_perc{m=\"x\"} %g\n", waiting, kv)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func find(rs []Result, check string) Result {
	for _, r := range rs {
		if r.Check == check {
			return r
		}
	}
	return Result{}
}

// fakeGit answers the git commands the checks run.
type fakeGit struct {
	upstream string // "" = none
	ahead    int
	lsErr    error
	ran      [][]string
	timeouts []time.Duration
}

func (g *fakeGit) run(timeout time.Duration, args ...string) (string, error) {
	g.ran = append(g.ran, args)
	g.timeouts = append(g.timeouts, timeout)
	switch args[0] {
	case "rev-parse":
		if g.upstream == "" {
			return "", errors.New("no upstream configured")
		}
		return g.upstream + "\n", nil
	case "rev-list":
		return fmt.Sprintf("%d\n", g.ahead), nil
	case "ls-remote":
		return "", g.lsErr
	}
	return "", fmt.Errorf("unexpected git %v", args)
}

// D201 (scheduled-jobs S5): each check is deterministic and gives ok, warn or fail with one line.
func TestChecks(t *testing.T) {
	up6, up8 := true, true
	pi6, pi8 := vllm(t, &up6, 2, 0.45), vllm(t, &up8, 0, 0.1)
	git := &fakeGit{upstream: "origin/main", ahead: 3}
	free := map[string]int64{"/proj": 120 * gb, "/scratch": 30 * gb}
	var doctor []string
	clusterErr := error(nil)
	c := &Checker{
		Doctor: func() []string { return doctor },
		Endpoints: []Endpoint{
			{Name: "vllm-pi6", URL: pi6.URL + "/v1", Agents: []string{"builder-1", "qa"}, Metrics: []string{pi6.URL + "/metrics"}},
			{Name: "vllm-pi8", URL: pi8.URL, Agents: []string{"orchestrator"}},
		},
		Agents:     []string{"builder-1", "orchestrator", "qa"},
		Cluster:    func() error { return clusterErr },
		RemoteOpen: 0,
		GitRemote:  "origin",
		Git:        git.run,
		Paths:      []string{"/proj", "/scratch"},
		Free: func(p string) (int64, error) {
			n, ok := free[p]
			if !ok {
				return 0, fmt.Errorf("no such path %s", p)
			}
			return n, nil
		},
		DiskMin:  5 * gb,
		Branch:   "main",
		Unpushed: 10,
	}
	rs := c.Run()
	var names []string
	for _, r := range rs {
		names = append(names, r.Check)
		if r.Status != OK {
			t.Errorf("all well, but %s is %s: %s", r.Check, r.Status, r.Line)
		}
	}
	if strings.Join(names, ",") != "doctor,endpoints,coxswain,disk,unpushed" {
		t.Fatalf("checks: %v", names)
	}
	if l := find(rs, "endpoints").Line; !strings.Contains(l, "vllm-pi6 up (2 waiting, KV 45%)") || !strings.Contains(l, "vllm-pi8 up") {
		t.Errorf("endpoints line: %s", l)
	}
	if l := find(rs, "disk").Line; !strings.Contains(l, "120.0 GB free on /proj") || !strings.Contains(l, "30.0 GB free on /scratch") {
		t.Errorf("disk line: %s", l)
	}
	if l := find(rs, "unpushed").Line; !strings.Contains(l, "main is 3 commits ahead of origin/main") {
		t.Errorf("unpushed line: %s", l)
	}
	ls := false
	for i, a := range git.ran {
		if strings.Join(a, " ") == "ls-remote --heads origin" {
			ls = true
			if git.timeouts[i] <= 0 || git.timeouts[i] > time.Minute {
				t.Errorf("ls-remote without a short timeout: %s", git.timeouts[i])
			}
		}
	}
	if !ls {
		t.Errorf("the git remote wasn't asked: %v", git.ran)
	}

	// doctor: its findings are a warning.
	doctor = []string{"aw process(es) running a binary that has since been replaced; restart them: 1770824 (aw tui)"}
	if r := find(c.Run(), "doctor"); r.Status != Warn || !strings.Contains(r.Line, "1770824 (aw tui)") || r.Blocks {
		t.Errorf("doctor: %+v", r)
	}
	doctor = nil

	// endpoints: one down while another serves part of the team is a warning; every agent's
	// endpoint down is a failure that blocks the team.
	up8 = false
	r := find(c.Run(), "endpoints")
	if r.Status != Warn || r.Blocks || !strings.Contains(r.Line, "vllm-pi8 down (orchestrator)") || !strings.Contains(r.Line, "vllm-pi6 up") {
		t.Errorf("one down: %+v", r)
	}
	up6 = false
	if r := find(c.Run(), "endpoints"); r.Status != Fail || !r.Blocks || !strings.Contains(r.Line, "vllm-pi6 down (builder-1, qa)") {
		t.Errorf("all down: %+v", r)
	}
	// An agent on an endpoint aw doesn't check (Claude Code's) isn't blocked by vLLM being down.
	c.Agents = append(c.Agents, "architect")
	if r := find(c.Run(), "endpoints"); r.Status != Warn || r.Blocks {
		t.Errorf("all checked endpoints down, one agent elsewhere: %+v", r)
	}
	c.Agents = c.Agents[:3]
	up6, up8 = true, true
	// A slow endpoint is down after the timeout.
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { time.Sleep(300 * time.Millisecond) }))
	defer slow.Close()
	c.Endpoints[1].URL, c.Timeout = slow.URL, 100*time.Millisecond
	if r := find(c.Run(), "endpoints"); r.Status != Warn || !strings.Contains(r.Line, "vllm-pi8 down") {
		t.Errorf("slow: %+v", r)
	}
	c.Endpoints[1].URL, c.Timeout = pi8.URL, 0
	// Metrics unreadable: a warning, the endpoint itself up.
	c.Endpoints[0].Metrics = []string{pi6.URL + "/nope"}
	if r := find(c.Run(), "endpoints"); r.Status != Warn || !strings.Contains(r.Line, "vllm-pi6 up (metrics not read") {
		t.Errorf("metrics unreadable: %+v", r)
	}
	c.Endpoints[0].Metrics = []string{pi6.URL + "/metrics"}
	if r := find((&Checker{}).Run(), "endpoints"); r.Status != OK || r.Line != "endpoints: none to check" {
		t.Errorf("no endpoints: %+v", r)
	}

	// coxswain: the cluster unreachable is a failure, blocking only while remote agents have open
	// tasks; the git remote unreachable is a failure that doesn't block.
	clusterErr = errors.New("dial tcp 192.168.1.59:6443: connect: no route to host")
	if r := find(c.Run(), "coxswain"); r.Status != Fail || r.Blocks || !strings.Contains(r.Line, "cluster unreachable: dial tcp") {
		t.Errorf("cluster down, no remote work: %+v", r)
	}
	c.RemoteOpen = 2
	if r := find(c.Run(), "coxswain"); r.Status != Fail || !r.Blocks || !strings.Contains(r.Line, "2 open remote tasks") {
		t.Errorf("cluster down with remote work: %+v", r)
	}
	clusterErr = nil
	git.lsErr = errors.New("fatal: unable to access")
	if r := find(c.Run(), "coxswain"); r.Status != Fail || r.Blocks || !strings.Contains(r.Line, "git remote origin unreachable: fatal: unable to access") {
		t.Errorf("git remote down: %+v", r)
	}
	git.lsErr = nil
	if r := find((&Checker{}).Run(), "coxswain"); r.Check != "" {
		t.Errorf("coxswain checked without a cluster: %+v", r)
	}

	// disk: under disk_min a warning; under a fifth of it a failure that blocks.
	free["/scratch"] = 4 * gb
	if r := find(c.Run(), "disk"); r.Status != Warn || r.Blocks || !strings.Contains(r.Line, "4.0 GB free on /scratch (under 5.0 GB)") {
		t.Errorf("low: %+v", r)
	}
	free["/scratch"] = 5 * gb
	if r := find(c.Run(), "disk"); r.Status != OK {
		t.Errorf("exactly disk_min: %+v", r)
	}
	free["/proj"] = gb - 1
	if r := find(c.Run(), "disk"); r.Status != Fail || !r.Blocks || !strings.Contains(r.Line, "/proj") {
		t.Errorf("nearly full: %+v", r)
	}
	free["/proj"] = gb
	if r := find(c.Run(), "disk"); r.Status != Warn {
		t.Errorf("exactly a fifth: %+v", r)
	}
	free["/proj"] = 120 * gb

	// unpushed: more than the setting is a warning; no upstream is nothing to say.
	git.ahead = 10
	if r := find(c.Run(), "unpushed"); r.Status != OK {
		t.Errorf("at the limit: %+v", r)
	}
	git.ahead = 11
	if r := find(c.Run(), "unpushed"); r.Status != Warn || !strings.Contains(r.Line, "main is 11 commits ahead of origin/main (over 10)") {
		t.Errorf("over: %+v", r)
	}
	git.upstream = ""
	if r := find(c.Run(), "unpushed"); r.Status != OK || !strings.Contains(r.Line, "no upstream") {
		t.Errorf("no upstream: %+v", r)
	}
}

// The real disk reading: a path that doesn't exist yet is measured at its nearest parent.
func TestFree(t *testing.T) {
	dir := t.TempDir()
	n, err := Free(filepath.Join(dir, "not", "yet"))
	if err != nil || n <= 0 {
		t.Fatalf("free: %d %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "not")); err == nil {
		t.Fatal("Free created the path")
	}
}

// D201: results are kept in health.json with since when each check has been failing. A blocking
// failure mails the human once, and once more when it recovers; not each run in between.
func TestRecord(t *testing.T) {
	dir := t.TempDir()
	type mail struct{ subject, body string }
	var mails []mail
	var mailErr error
	send := func(s, b string) error {
		if mailErr != nil {
			return mailErr
		}
		mails = append(mails, mail{s, b})
		return nil
	}
	t0 := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	ok := []Result{{Check: "doctor", Status: OK, Line: "doctor: no problems"}, {Check: "disk", Status: OK, Line: "disk: 120.0 GB free on /proj"}}
	down := []Result{{Check: "doctor", Status: OK, Line: "doctor: no problems"},
		{Check: "disk", Status: Fail, Blocks: true, Line: "disk: 0.5 GB free on /proj (under 1.0 GB)"}}
	if _, err := Record(dir, ok, t0, send); err != nil || len(mails) != 0 {
		t.Fatalf("all well: %v %v", err, mails)
	}
	st, err := Load(dir)
	if err != nil || !st.At.Equal(t0) || len(st.Checks) != 2 {
		t.Fatalf("health.json: %+v %v", st, err)
	}
	for h := 1; h <= 3; h++ {
		if _, err := Record(dir, down, t0.Add(time.Duration(h)*time.Hour), send); err != nil {
			t.Fatal(err)
		}
	}
	if len(mails) != 1 || !strings.Contains(mails[0].subject, "disk") || !strings.Contains(mails[0].body, "disk: 0.5 GB free on /proj") {
		t.Fatalf("one mail for the failure: %+v", mails)
	}
	st, _ = Load(dir)
	if d := st.Checks[1]; d.Status != Fail || !d.FailingSince.Equal(t0.Add(time.Hour)) || !d.Mailed {
		t.Fatalf("failing since its first failing run: %+v", d)
	}
	if st.Checks[0].FailingSince != (time.Time{}) {
		t.Fatalf("an ok check has no failing time: %+v", st.Checks[0])
	}
	if _, err := Record(dir, ok, t0.Add(4*time.Hour), send); err != nil {
		t.Fatal(err)
	}
	if len(mails) != 2 || !strings.Contains(mails[1].subject, "recovered") || !strings.Contains(mails[1].body, "120.0 GB") {
		t.Fatalf("one mail on recovery: %+v", mails)
	}
	Record(dir, ok, t0.Add(5*time.Hour), send)
	if len(mails) != 2 {
		t.Fatalf("mail while well: %+v", mails)
	}
	// A failure that doesn't block waits for the summary.
	Record(dir, []Result{{Check: "coxswain", Status: Fail, Line: "coxswain: git remote origin unreachable"}}, t0.Add(6*time.Hour), send)
	if len(mails) != 2 {
		t.Fatalf("mail for a failure that doesn't block: %+v", mails)
	}
	// A mail that couldn't be sent is tried again at the next run.
	mailErr = errors.New("mailbox full")
	if _, err := Record(dir, down, t0.Add(7*time.Hour), send); err == nil {
		t.Fatal("a failed mail isn't reported")
	}
	mailErr = nil
	Record(dir, down, t0.Add(8*time.Hour), send)
	if len(mails) != 3 {
		t.Fatalf("not retried: %+v", mails)
	}
}

// D201: the summary's line: "Health: ok", or "Health: ok, except" the warn and fail lines, a
// failure with how long it has failed; nothing before the first run.
func TestLine(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	if l := Line(dir, t0); l != "" {
		t.Fatalf("before any run: %q", l)
	}
	nop := func(string, string) error { return nil }
	Record(dir, []Result{{Check: "doctor", Status: OK, Line: "doctor: no problems"}, {Check: "disk", Status: OK, Line: "disk: fine"}}, t0, nop)
	if l := Line(dir, t0); l != "Health: ok" {
		t.Fatalf("all ok: %q", l)
	}
	Record(dir, []Result{{Check: "doctor", Status: Warn, Line: "doctor: the aw tui (pid 1770824) runs an old binary"},
		{Check: "disk", Status: Fail, Blocks: true, Line: "disk: 0.5 GB free on /proj (under 1.0 GB)"}}, t0, nop)
	Record(dir, []Result{{Check: "doctor", Status: Warn, Line: "doctor: the aw tui (pid 1770824) runs an old binary"},
		{Check: "disk", Status: Fail, Blocks: true, Line: "disk: 0.5 GB free on /proj (under 1.0 GB)"}}, t0.Add(3*time.Hour), nop)
	want := "Health: ok, except doctor: the aw tui (pid 1770824) runs an old binary; disk: 0.5 GB free on /proj (under 1.0 GB), failing for 3h"
	if l := Line(dir, t0.Add(3*time.Hour)); l != want {
		t.Fatalf("got  %q\nwant %q", l, want)
	}
}

// aw health's output: one line per check, its status first.
func TestFormat(t *testing.T) {
	out := Format([]Result{{Check: "doctor", Status: OK, Line: "doctor: no problems"}, {Check: "disk", Status: Fail, Line: "disk: 0.5 GB free"}})
	if out != "ok    doctor: no problems\nFAIL  disk: 0.5 GB free\n" {
		t.Fatalf("%q", out)
	}
}
