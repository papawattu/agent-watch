package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/coxswain"
	"agent-watch/internal/watch"
)

// coxEnv is a project with [coxswain] on context kc, namespace samples, and a fake cluster.
func coxEnv(t *testing.T) *env {
	e := initialised(t)
	cfg := filepath.Join(e.root, ".aw", "aw.toml")
	orig, _ := os.ReadFile(cfg)
	os.WriteFile(cfg, append(orig, []byte("\n[coxswain]\ncontext = \"kc\"\nnamespaces = [\"samples\"]\n")...), 0o644)
	raw, err := os.ReadFile("../coxswain/testdata/states.json")
	if err != nil {
		t.Fatal(err)
	}
	e.cluster = map[string][]byte{"kubectl --context kc get loops.coxswain.wattu.com -n samples -o json": raw}
	return e
}

// C2 (D96)
func TestLoopList(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.fails("", "not configured", "loop", "list")
	if len(e.ran) != 0 {
		t.Fatal("no [coxswain]: no kubectl")
	}
	e = coxEnv(t)
	out := e.run("", "loop", "list")
	for _, want := range []string{"NAME", "PHASE", "WAITING", "awaiting", "AwaitingApproval", "approval", "Paused←Implementing", "blocked: token budget", "fresh", "Pending"} {
		if !strings.Contains(out, want) {
			t.Fatalf("list lacks %q:\n%s", want, out)
		}
	}
	if out := e.run("builder-1", "loop", "list"); !strings.Contains(out, "awaiting") {
		t.Fatal("agents may read loops (Q4)")
	}
}

// C3 (D96): acting on a loop is the human's, with exactly one argv and no shell.
func TestLoopActions(t *testing.T) {
	t.Parallel()
	e := coxEnv(t)
	n := len(e.ran)
	e.fails("orchestrator", "loop.approve capability", "loop", "approve", "awaiting") // D146: not in its persona
	e.fails("builder-1", "for the human", "loop", "pause", "paused")
	if len(e.ran) != n {
		t.Fatalf("an agent's action ran %q", e.ran[n:])
	}
	e.run("", "loop", "approve", "awaiting")
	if got := strings.Join(e.ran[len(e.ran)-1], " "); got != "kubectl-cox --context kc -n samples approve awaiting" {
		t.Fatalf("approve argv: %s", got)
	}
	e.fails("", "reason", "loop", "reject", "awaiting")
	e.run("", "loop", "reject", "awaiting", "--reason", "too broad; rm -rf /")
	last := e.ran[len(e.ran)-1]
	if last[len(last)-1] != "too broad; rm -rf /" || last[len(last)-2] != "--reason" {
		t.Fatalf("the reason must be one argv element: %q", last)
	}
	n = len(e.ran)
	e.fails("", "not a Loop name", "loop", "approve", "--", "-rf")
	e.fails("", "not a Loop name", "loop", "approve", "a;b")
	e.fails("", "no loop", "loop", "approve", "ghost")
	if len(e.ran) > n+1 { // the ghost lookup lists, and runs nothing else
		t.Fatalf("ran %q", e.ran[n:])
	}
	e.run("", "loop", "show", "samples/paused")
	if got := strings.Join(e.ran[len(e.ran)-1], " "); got != "kubectl-cox --context kc -n samples describe paused" {
		t.Fatalf("show argv: %s", got)
	}
	e.run("builder-1", "loop", "logs", "paused", "--component", "verify")
	if got := strings.Join(e.ran[len(e.ran)-1], " "); got != "kubectl-cox --context kc -n samples logs paused --component verify --tail 500" {
		t.Fatalf("logs argv: %s", got)
	}
}

// C4 (D97)
func TestWhoShowsLoops(t *testing.T) {
	t.Parallel()
	if out := initialised(t).run("", "who"); strings.Contains(out, "coxswain") {
		t.Fatalf("off: %s", out)
	}
	e := coxEnv(t)
	if out := e.run("", "who"); !strings.Contains(out, "coxswain (kc): 5 loops — 1 awaiting approval, 1 paused, 2 running, 1 done") {
		t.Fatalf("who:\n%s", out)
	}
	e.clusterErr = errors.New("error: context \"kc\" does not exist\nmore")
	if out := e.run("", "who"); !strings.Contains(out, `coxswain: unreachable (coxswain (kc): error: context "kc" does not exist)`) {
		t.Fatalf("unreachable:\n%s", out)
	}
}

// C1 (cycle 22, D98): the TUI backend lists Loops at most once per poll, and a cluster error
// never fails Load.
func TestTUIBackendLoops(t *testing.T) {
	t.Parallel()
	e := coxEnv(t)
	b, err := newTUIBackend(e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, ""))
	if err != nil {
		t.Fatal(err)
	}
	lists := func() int {
		n := 0
		for _, a := range e.ran {
			if len(a) > 3 && a[3] == "get" {
				n++
			}
		}
		return n
	}
	s := load(t, b)
	if s.Coxswain != "kc" || len(s.Loops) != 5 || s.LoopsErr != "" {
		t.Fatalf("load: %q %d %q", s.Coxswain, len(s.Loops), s.LoopsErr)
	}
	s = load(t, b) // a second later: the cached list
	if lists() != 1 || len(s.Loops) != 5 {
		t.Fatalf("listed %d times; %d loops", lists(), len(s.Loops))
	}
	e.clk = e.clk.Add(16 * time.Second)
	e.clusterErr = errors.New("connection refused")
	s = load(t, b)
	if lists() != 2 || len(s.Loops) != 5 || !strings.Contains(s.LoopsErr, "connection refused") {
		t.Fatalf("after the poll interval, unreachable: %d lists, %d loops, %q", lists(), len(s.Loops), s.LoopsErr)
	}
	e.clusterErr = nil
	e.clk = e.clk.Add(16 * time.Second)
	if s = load(t, b); lists() != 3 || s.LoopsErr != "" || len(s.Loops) != 5 {
		t.Fatalf("reachable again: %d lists, %d loops, %q", lists(), len(s.Loops), s.LoopsErr)
	}
	e.cluster["kubectl-cox --context kc -n samples history paused"] = []byte("decisions\n")
	if out, err := b.Loop("samples", "paused", "history"); err != nil || out != "decisions\n" {
		t.Fatalf("Loop: %q %v", out, err)
	}
	if _, err := b.Loop("samples", "-rf", "approve"); err == nil {
		t.Fatal("a bad name reached kubectl-cox")
	}
}

// C1 (cycle 23): aw watch mails the human about a Loop event from the cluster.
func TestWatchLoops(t *testing.T) {
	t.Parallel()
	e := coxEnv(t)
	if out := e.run("", "watch", "--once"); strings.Contains(out, "loop") {
		t.Fatalf("the first pass mails nothing: %s", out)
	}
	raw := e.cluster["kubectl --context kc get loops.coxswain.wattu.com -n samples -o json"]
	e.cluster["kubectl --context kc get loops.coxswain.wattu.com -n samples -o json"] =
		bytes.Replace(raw, []byte(`"planAttempt": 2`), []byte(`"planAttempt": 3`), 1)
	e.clk = e.clk.Add(time.Minute)
	out := e.run("", "watch", "--once")
	if !strings.Contains(out, "mailed human: samples/awaiting approval") {
		t.Fatalf("watch output: %s", out)
	}
	if m := e.run("", "mail", "read", "latest"); !strings.Contains(m, "loop awaiting: awaiting approval") {
		t.Fatalf("human's mail:\n%s", m)
	}
	e.clusterErr = errors.New("connection refused")
	e.clk = e.clk.Add(time.Minute)
	if out := e.run("", "watch", "--once"); !strings.Contains(out, "coxswain unreachable: coxswain (kc): connection refused") {
		t.Fatalf("outage: %s", out)
	}
}

// remoteEnv is coxEnv plus a remote builder; its loop "delivered" is labelled for it.
func remoteEnv(t *testing.T) *env {
	e := coxEnv(t)
	cfg := filepath.Join(e.root, ".aw", "aw.toml")
	os.WriteFile(cfg, []byte("[team]\norchestrator = 1\narchitect = 1\n"+
		"[[agent]]\nname = \"cox-builder-1\"\npersona = \"builder\"\nruntime = \"coxswain\"\n"+
		"[coxswain]\ncontext = \"kc\"\nnamespaces = [\"samples\"]\nrepo = \"http://gitea/x.git\"\ngit_remote = \"cox\"\n"), 0o644)
	key := "kubectl --context kc get loops.coxswain.wattu.com -n samples -o json"
	e.cluster[key] = bytes.Replace(e.cluster[key], []byte(`"agent-watch/task": "T-9"`), []byte(`"agent-watch/task": "T-9", "agent-watch/agent": "cox-builder-1"`), 1)
	return e
}

// R4 (cycle 24, D106-D108)
func TestRemoteAgentCLI(t *testing.T) {
	t.Parallel()
	e := remoteEnv(t)
	e.run("", "up", "--no-watch")
	out := e.run("", "who")
	if !regexp.MustCompile(`cox-builder-1\s+builder\s+remote\s+idle\s+coxswain`).MatchString(out) {
		t.Fatalf("who:\n%s", out)
	}
	key := "kubectl --context kc get loops.coxswain.wattu.com -n samples -o json"
	e.cluster[key] = bytes.Replace(e.cluster[key], []byte(`"phase": "Succeeded"`), []byte(`"phase": "Implementing"`), 1)
	if out := e.run("", "who"); !regexp.MustCompile(`cox-builder-1\s+builder\s+remote\s+busy`).MatchString(out) {
		t.Fatalf("who while its loop works:\n%s", out)
	}
	for _, args := range [][]string{{"prompt", "cox-builder-1", "hi"}, {"peek", "cox-builder-1"}, {"attach", "cox-builder-1"}} {
		e.fails("", "runs on coxswain", args...)
	}
	if len(e.execd) != 0 {
		t.Fatalf("attach exec'd %q", e.execd)
	}
	out = e.run("", "restart")
	if strings.Contains(out, "cox-builder-1") || !strings.Contains(out, "restarted:") {
		t.Fatalf("restart all: %s", out)
	}
	e.fails("", "runs on coxswain", "restart", "cox-builder-1")
}

// R4b: the TUI shows the remote agent with its Loop status, and refuses its pane.
func TestTUIBackendRemote(t *testing.T) {
	t.Parallel()
	e := remoteEnv(t)
	b, err := newTUIBackend(e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, ""))
	if err != nil {
		t.Fatal(err)
	}
	if a := agentRow(t, load(t, b), "cox-builder-1"); a.State != "remote" || a.Status != "idle" || a.Runtime != "coxswain" {
		t.Fatalf("row: %+v", a)
	}
	if _, err := b.Capture("cox-builder-1", 10); err == nil || !strings.Contains(err.Error(), "runs on coxswain") {
		t.Fatalf("capture: %v", err)
	}
	if _, err := b.Attach("cox-builder-1"); err == nil {
		t.Fatal("attach")
	}
}

// C1 (cycle 25): aw watch dispatches a remote agent's task; aw task start refuses it.
func TestWatchDispatches(t *testing.T) {
	t.Parallel()
	e := gitProject(t)
	bare := t.TempDir()
	e.git(bare, "init", "-q", "--bare")
	e.git(e.root, "remote", "add", "cox", bare)
	cfg := filepath.Join(e.root, ".aw", "aw.toml")
	os.WriteFile(cfg, []byte("[team]\norchestrator = 1\nreviewer = 1\n"+
		"[[agent]]\nname = \"cox-builder-1\"\npersona = \"builder\"\nruntime = \"coxswain\"\n"+
		"[coxswain]\ncontext = \"kc\"\nnamespaces = [\"aw-cox\"]\nrepo = \"https://github.com/o/r.git\"\ngit_remote = \"cox\"\ngit_secret = \"git-cred\"\n"), 0o644)
	e.cluster = map[string][]byte{"kubectl --context kc get loops.coxswain.wattu.com -n aw-cox -o json": []byte(`{"items":[]}`)}
	e.run("", "task", "new", "-s", "Remote work")
	e.run("", "task", "assign", "T-1", "cox-builder-1", "--reviewer", "reviewer")
	e.fails("", "the watcher starts", "task", "start", "T-1")
	out := e.run("", "watch", "--once")
	if !strings.Contains(out, "not dispatched T-1") {
		t.Fatalf("no template: %s", out)
	}
	tmpl := e.run("", "loop", "template")
	if !strings.Contains(tmpl, "endpointSecretRef") || !strings.Contains(tmpl, "acceptanceChecks") {
		t.Fatalf("template:\n%s", tmpl)
	}
	os.MkdirAll(filepath.Join(e.root, ".aw", "loops"), 0o755)
	os.WriteFile(filepath.Join(e.root, ".aw", "loops", "builder.yaml"), []byte(tmpl), 0o644)
	e.clk = e.clk.Add(time.Minute)
	out = e.run("", "watch", "--once")
	if !strings.Contains(out, "dispatched T-1 to cox-builder-1-t-1-1") {
		t.Fatalf("dispatch: %s", out)
	}
	if s := taskState(t, e, "T-1"); s != "in-progress" {
		t.Fatalf("T-1 %s", s)
	}
	var created bool
	for _, a := range e.ran {
		if strings.Contains(strings.Join(a, " "), "-n aw-cox create -f") {
			created = true
		}
	}
	if !created {
		t.Fatalf("no kubectl create in %q", e.ran)
	}

	// K3 (D130): a task whose Loop is paused, once unblocked, resumes it.
	e.run("", "task", "block", "T-1", "-m", "crash-looping")
	e.run("", "task", "unblock", "T-1")
	e.cluster["kubectl --context kc get loops.coxswain.wattu.com -n aw-cox -o json"] = []byte(`{"items":[{"metadata":{"name":"cox-builder-1-t-1-1","namespace":"aw-cox",
		"labels":{"agent-watch/task":"T-1","agent-watch/agent":"cox-builder-1"}},"status":{"phase":"Paused","pausedFrom":"Implementing"}}]}`)
	e.clk = e.clk.Add(time.Minute)
	if out = e.run("", "watch", "--once"); !strings.Contains(out, "T-1: resumed its paused Loop cox-builder-1-t-1-1") {
		t.Fatalf("resume: %s", out)
	}

	// F5 (D150): it failed in its sandbox; the watcher retries it in place, once.
	e.cluster["kubectl --context kc get loops.coxswain.wattu.com -n aw-cox -o json"] = []byte(`{"items":[{"metadata":{"name":"cox-builder-1-t-1-1","namespace":"aw-cox",
		"labels":{"agent-watch/task":"T-1","agent-watch/agent":"cox-builder-1"}},
		"status":{"phase":"Failed","conditions":[{"type":"Failed","status":"True","reason":"SandboxFailed","lastTransitionTime":"2026-12-06T10:00:00Z"}]}}]}`)
	e.clk = e.clk.Add(time.Minute)
	if out = e.run("", "watch", "--once"); !strings.Contains(out, "T-1: retried after an infrastructure failure (SandboxFailed), as Loop cox-builder-1-t-1-1") {
		t.Fatalf("infra retry: %s", out)
	}

	// R2 (D128): its delivery failed; the watcher re-runs it.
	e.cluster["kubectl --context kc get loops.coxswain.wattu.com -n aw-cox -o json"] = []byte(`{"items":[{"metadata":{"name":"cox-builder-1-t-1-1","namespace":"aw-cox",
		"labels":{"agent-watch/task":"T-1","agent-watch/agent":"cox-builder-1"}},
		"status":{"phase":"Succeeded","conditions":[{"type":"Delivered","status":"False","reason":"DeliveryFailed","lastTransitionTime":"2026-12-06T10:00:00Z"}]}}]}`)
	e.clk = e.clk.Add(time.Minute)
	if out = e.run("", "watch", "--once"); !strings.Contains(out, "T-1: re-ran the failed delivery of Loop cox-builder-1-t-1-1") {
		t.Fatalf("redeliver: %s", out)
	}
	var redelivered bool
	for _, a := range e.ran {
		redelivered = redelivered || strings.Join(a, " ") == "kubectl-cox --context kc -n aw-cox redeliver cox-builder-1-t-1-1"
	}
	if !redelivered {
		t.Fatalf("no kubectl-cox redeliver in %q", e.ran)
	}

	// C2 (cycle 26): the Loop delivers; the next pass fetches its branch and asks for review.
	const br = "aw/cox-builder-1/cox-builder-1-t-1-1-0123abcd"
	e.git(e.root, "push", "-q", "cox", "main:refs/heads/"+br)
	e.cluster["kubectl --context kc get loops.coxswain.wattu.com -n aw-cox -o json"] = []byte(`{"items":[{"metadata":{"name":"cox-builder-1-t-1-1","namespace":"aw-cox",
		"labels":{"agent-watch/task":"T-1","agent-watch/agent":"cox-builder-1"}},
		"status":{"phase":"Succeeded","delivery":{"branch":"` + br + `","prURL":"https://github.com/o/r/pull/9"},
		"conditions":[{"type":"Delivered","status":"True","reason":"PullRequestOpened"}]}}]}`)
	e.clk = e.clk.Add(time.Minute)
	out = e.run("", "watch", "--once")
	if !strings.Contains(out, "T-1: review-request (from its coxswain Loop)") || taskState(t, e, "T-1") != "in-review" {
		t.Fatalf("delivered: %s / %s", out, taskState(t, e, "T-1"))
	}
	if !strings.Contains(e.run("", "task", "show", "T-1"), "Branch: "+br) {
		t.Fatal("no branch on T-1")
	}
}

// The TUI picks up aw.toml edits on its next refresh: a remote agent added while it runs
// shows up without restarting it (D114).
func TestTUIBackendReloadsConfig(t *testing.T) {
	t.Parallel()
	e := remoteEnv(t)
	cfg := filepath.Join(e.root, ".aw", "aw.toml")
	full, _ := os.ReadFile(cfg)
	os.WriteFile(cfg, []byte("[team]\norchestrator = 1\narchitect = 1\n"), 0o644)
	b, err := newTUIBackend(e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, ""))
	if err != nil {
		t.Fatal(err)
	}
	names := func() []string {
		s, err := b.Load()
		if err != nil {
			t.Fatal(err)
		}
		var ns []string
		for _, a := range s.Agents {
			ns = append(ns, a.Name+":"+a.State)
		}
		return ns
	}
	if got := strings.Join(names(), ","); strings.Contains(got, "cox-builder-1") {
		t.Fatalf("before: %s", got)
	}
	os.WriteFile(cfg, full, 0o644)
	later := time.Now().Add(time.Minute)
	os.Chtimes(cfg, later, later)
	if got := strings.Join(names(), ","); !strings.Contains(got, "cox-builder-1:remote") {
		t.Fatalf("after the edit: %s", got)
	}
	os.WriteFile(cfg, []byte("[team]\nnot valid"), 0o644)
	os.Chtimes(cfg, later.Add(time.Minute), later.Add(time.Minute))
	if got := strings.Join(names(), ","); !strings.Contains(got, "cox-builder-1:remote") {
		t.Fatalf("a broken edit keeps the last good config: %s", got)
	}
	if s, _ := b.Load(); !strings.Contains(s.ConfigErr, "aw.toml") {
		t.Fatalf("ConfigErr: %q", s.ConfigErr)
	}
}

// C4 (D126): aw loop purge deletes old Loops now; --dry-run lists them; it's for the human.
func TestLoopPurge(t *testing.T) {
	t.Parallel()
	e := gitProject(t)
	os.WriteFile(filepath.Join(e.root, ".aw", "aw.toml"), []byte("[settings]\nproject = \"acme\"\n[team]\norchestrator = 1\nreviewer = 1\n"+
		"[[agent]]\nname = \"cox-builder-1\"\npersona = \"builder\"\nruntime = \"coxswain\"\n"+
		"[coxswain]\ncontext = \"kc\"\nnamespaces = [\"aw-cox\"]\nrepo = \"https://github.com/o/r.git\"\ngit_remote = \"cox\"\n"), 0o644)
	e.run("", "task", "new", "-s", "Remote work")
	e.run("", "task", "close", "T-1", "-m", "done")
	bare := t.TempDir()
	e.git(bare, "init", "-q", "--bare")
	e.git(e.root, "remote", "add", "cox", bare)
	e.git(e.root, "push", "-q", "cox", "HEAD:refs/heads/aw/cox-builder-1/T-1-base")
	const get = "kubectl --context kc get loops.coxswain.wattu.com -n aw-cox -o json"
	loop := func(name, task, phase string) string {
		return `{"metadata":{"name":"` + name + `","namespace":"aw-cox","creationTimestamp":"` + e.clk.Format(time.RFC3339) + `",
			"labels":{"agent-watch/task":"` + task + `","agent-watch/agent":"cox-builder-1","agent-watch/project":"acme"}},
			"status":{"phase":"` + phase + `"}}`
	}
	e.cluster = map[string][]byte{get: []byte(`{"items":[` + loop("cox-builder-1-t-1-1", "T-1", "Succeeded") + `,` +
		loop("cox-builder-1-t-2-1", "T-2", "Implementing") + `]}`)}
	deletes := func() (n int) {
		for _, a := range e.ran {
			if strings.Contains(strings.Join(a, " "), " delete ") {
				n++
			}
		}
		return n
	}
	e.fails("qa", "for the human", "loop", "purge")
	if out := e.run("", "loop", "purge", "--dry-run"); !strings.Contains(out, "would delete cox-builder-1-t-1-1") ||
		!strings.Contains(out, "would delete branch aw/cox-builder-1/T-1-base") ||
		strings.Contains(out, "t-2-1") || deletes() != 0 {
		t.Fatalf("dry run: %s (%d deletes)", out, deletes())
	}
	out := e.run("", "loop", "purge")
	if !strings.Contains(out, "deleted cox-builder-1-t-1-1") || !strings.Contains(out, "deleted branch aw/cox-builder-1/T-1-base") || deletes() != 1 {
		t.Fatalf("purge: %s (%d deletes)", out, deletes())
	}
	e.cluster[get] = []byte(`{"items":[` + loop("cox-builder-1-t-2-1", "T-2", "Implementing") + `]}`)
	if out := e.run("", "loop", "purge", "--all"); !strings.Contains(out, "nothing to purge") {
		t.Fatalf("nothing: %s", out)
	}
}

// C5 (D126): the watcher deletes old Loops itself, after the default loop_retention (24h).
func TestWatchCleansUpLoops(t *testing.T) {
	t.Parallel()
	e := gitProject(t)
	os.WriteFile(filepath.Join(e.root, ".aw", "aw.toml"), []byte("[settings]\nproject = \"acme\"\n[team]\norchestrator = 1\nreviewer = 1\n"+
		"[[agent]]\nname = \"cox-builder-1\"\npersona = \"builder\"\nruntime = \"coxswain\"\n"+
		"[coxswain]\ncontext = \"kc\"\nnamespaces = [\"aw-cox\"]\nrepo = \"https://github.com/o/r.git\"\ngit_remote = \"cox\"\n"), 0o644)
	e.run("", "task", "new", "-s", "one")
	e.run("", "task", "close", "T-1", "-m", "done")
	e.run("", "task", "new", "-s", "two")
	e.run("", "task", "close", "T-2", "-m", "done")
	bare := t.TempDir()
	e.git(bare, "init", "-q", "--bare")
	e.git(e.root, "remote", "add", "cox", bare)
	e.git(e.root, "push", "-q", "cox", "HEAD:refs/heads/aw/cox-builder-1/T-1-base")
	e.clk = e.clk.Add(25 * time.Hour) // D129: T-1 was closed 25h ago, so its branch goes too
	loop := func(name, task string, ago time.Duration) string {
		return `{"metadata":{"name":"` + name + `","namespace":"aw-cox","creationTimestamp":"` + e.clk.Add(-ago).Format(time.RFC3339) + `",
			"labels":{"agent-watch/task":"` + task + `","agent-watch/agent":"cox-builder-1","agent-watch/project":"acme"}},
			"status":{"phase":"Succeeded"}}`
	}
	e.cluster = map[string][]byte{"kubectl --context kc get loops.coxswain.wattu.com -n aw-cox -o json": []byte(`{"items":[` +
		loop("cox-builder-1-t-1-1", "T-1", 25*time.Hour) + `,` + loop("cox-builder-1-t-2-1", "T-2", 2*time.Hour) + `]}`)}
	out := e.run("", "watch", "--once")
	if !strings.Contains(out, "deleted old Loop cox-builder-1-t-1-1") || strings.Contains(out, "t-2-1") ||
		!strings.Contains(out, "deleted finished task's branch aw/cox-builder-1/T-1-base") {
		t.Fatalf("watch: %s", out)
	}
}

// The watcher's dispatcher gets loop_stall and loop_retention from aw.toml (D126, D127).
func TestDispatcherSettings(t *testing.T) {
	t.Parallel()
	e := gitProject(t)
	os.WriteFile(filepath.Join(e.root, ".aw", "aw.toml"), []byte("[team]\norchestrator = 1\n"+
		"[[agent]]\nname = \"cox-builder-1\"\npersona = \"builder\"\nruntime = \"coxswain\"\n"+
		"[coxswain]\ncontext = \"kc\"\nnamespaces = [\"aw-cox\"]\nrepo = \"https://github.com/o/r.git\"\ngit_remote = \"cox\"\n"+
		"loop_stall = \"45m\"\nloop_retention = \"3h\"\nmax_restarts = 5\n"), 0o644)
	d := e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "")
	p, err := d.load()
	if err != nil {
		t.Fatal(err)
	}
	if disp := p.dispatcher(nil, d.Now); disp.Stall != 45*time.Minute || disp.Keep != 3*time.Hour || disp.MaxRestarts != 5 {
		t.Fatalf("stall %v, keep %v, max restarts %d", disp.Stall, disp.Keep, disp.MaxRestarts)
	}
	if disp := p.dispatcher(nil, d.Now); !disp.FoldMail { // D156: fold_mail defaults on when unset
		t.Fatalf("fold_mail default: %v", disp.FoldMail)
	}
}

// TestDispatcherSettingsFoldMailOff: fold_mail = false disables mail folding in the dispatcher (D156).
func TestDispatcherSettingsFoldMailOff(t *testing.T) {
	t.Parallel()
	e := gitProject(t)
	os.WriteFile(filepath.Join(e.root, ".aw", "aw.toml"), []byte("[team]\norchestrator = 1\n"+
		"[[agent]]\nname = \"cox-builder-1\"\npersona = \"builder\"\nruntime = \"coxswain\"\n"+
		"[coxswain]\ncontext = \"kc\"\nnamespaces = [\"aw-cox\"]\nrepo = \"https://github.com/o/r.git\"\ngit_remote = \"cox\"\n"+
		"fold_mail = false\n"), 0o644)
	d := e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "")
	p, err := d.load()
	if err != nil {
		t.Fatal(err)
	}
	if disp := p.dispatcher(nil, d.Now); disp.FoldMail {
		t.Fatalf("fold_mail = false should be false, got %v", disp.FoldMail)
	}
}

// The watcher's lines for remote-agent events nothing else in a one-pass CLI run can produce:
// a resumed Loop needs two passes (pause, then unblock), and a failed pod list a broken cluster.
func TestPrintRemoteReport(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	printReport(&b, watch.Report{Resumed: []string{"T-4 cox-builder-1-t-4-1"}, Retried: []string{"T-5 cox-builder-1-t-5-2 VerifyInfraFailed"},
		Held:    map[string]string{"builder-2": "vllm is full (1 of 1 slots busy)"},
		Waiting: map[string]string{"T-6": "3/3 Loops active"},
		NotDispatched: map[string]string{"restarts": "pods is forbidden", "branches": "git push: denied", "loop x-1": "forbidden", "T-2": "no template",
			"cluster": "loops is forbidden", "budget": "today's Loop tokens reached tokens_per_day (50.0M)", "merge T-7": "protected"}})
	for _, want := range []string{
		"T-4: resumed its paused Loop cox-builder-1-t-4-1",
		"T-5: retried after an infrastructure failure (VerifyInfraFailed), as Loop cox-builder-1-t-5-2",
		"holding builder-2's nudge: vllm is full (1 of 1 slots busy)",
		"couldn't read remote agents' restarts: pods is forbidden",
		"couldn't clean up finished tasks' branches: git push: denied",
		"couldn't delete old Loop x-1: forbidden",
		"not dispatched T-2: no template",
		"T-6 waits for a Loop slot: 3/3 Loops active",
		"couldn't count the cluster's Loops: loops is forbidden",
		"no Loop starts: today's Loop tokens reached tokens_per_day (50.0M)",
		"T-7 not merged automatically: protected",
	} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("no %q in:\n%s", want, b.String())
		}
	}
}

// D146: an agent whose persona has loop.approve may approve or reject a plan, and nothing else
// the human does with a Loop. One without it may do neither.
func TestLoopApproveCapability(t *testing.T) {
	t.Parallel()
	e := coxEnv(t)
	path := filepath.Join(e.root, ".aw", "personas", "orchestrator.md")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	doc := strings.Replace(string(raw), "capabilities: [task.manage, team.scale]", "capabilities: [task.manage, team.scale, loop.approve]", 1)
	if doc == string(raw) {
		t.Fatal("setup: the orchestrator persona's capabilities line moved")
	}
	if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	e.run("orchestrator", "loop", "approve", "awaiting")
	if got := strings.Join(e.ran[len(e.ran)-1], " "); got != "kubectl-cox --context kc -n samples approve awaiting" {
		t.Fatalf("approve argv: %s", got)
	}
	e.run("orchestrator", "loop", "reject", "awaiting", "--reason", "split it")
	if got := strings.Join(e.ran[len(e.ran)-1], " "); !strings.HasSuffix(got, "reject awaiting --reason split it") {
		t.Fatalf("reject argv: %s", got)
	}
	n := len(e.ran)
	e.fails("orchestrator", "for the human", "loop", "pause", "paused")
	e.fails("orchestrator", "for the human", "loop", "purge")
	e.fails("reviewer", "loop.approve capability", "loop", "approve", "awaiting")
	e.fails("reviewer", "loop.approve capability", "loop", "reject", "awaiting", "--reason", "x")
	if len(e.ran) != n {
		t.Fatalf("a refused action ran %q", e.ran[n:])
	}
}

// coxSelEnv is coxEnv with a [coxswain] selector: the selector-scoped list is what the
// client sees, so a qualified ref must name a Loop in it.
func coxSelEnv(t *testing.T) *env {
	e := coxEnv(t)
	cfg := filepath.Join(e.root, ".aw", "aw.toml")
	orig, _ := os.ReadFile(cfg)
	os.WriteFile(cfg, append(orig, []byte(`selector = "team=aw"`+"\n")...), 0o644)
	raw := e.cluster["kubectl --context kc get loops.coxswain.wattu.com -n samples -o json"]
	sel := "kubectl --context kc get loops.coxswain.wattu.com -n samples -l team=aw -o json"
	e.cluster[sel] = bytes.ReplaceAll(raw, []byte(`"name": "awaiting"`), []byte(`"name": "ours"`))
	return e
}

// D158: with a [coxswain] selector set, aw loop acts only on Loops the selector lists — by
// bare name or ns/name — so one project's agents can't act on another's Loops in a shared
// namespace. Without a selector, a qualified ref passes through unchecked as before.
func TestLoopSelectorScopesActions(t *testing.T) {
	t.Parallel()
	e := coxSelEnv(t)
	path := filepath.Join(e.root, ".aw", "personas", "orchestrator.md")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	doc := strings.Replace(string(raw), "capabilities: [task.manage, team.scale]", "capabilities: [task.manage, team.scale, loop.approve]", 1)
	if doc == string(raw) {
		t.Fatal("setup: the orchestrator persona's capabilities line moved")
	}
	if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	n := len(e.ran)
	// A qualified ref the selector doesn't list fails without running cox approve.
	e.fails("orchestrator", "not one of this project's Loops", "loop", "approve", "other-ns/other-loop")
	e.fails("orchestrator", "selector team=aw", "loop", "approve", "samples/awaiting")
	for _, argv := range e.ran[n:] { // the refused refs only listed (the selector's list), ran no cox verb
		if argv[0] != "kubectl" {
			t.Fatalf("an unlisted ref ran %q", argv)
		}
	}
	if len(e.ran) != n+2 { // one list per refused ref
		t.Fatalf("unexpected runs: %q", e.ran[n:])
	}
	// A listed Loop still approves, by bare name and by ns/name.
	e.run("orchestrator", "loop", "approve", "ours")
	if got := strings.Join(e.ran[len(e.ran)-1], " "); got != "kubectl-cox --context kc -n samples approve ours" {
		t.Fatalf("bare-name approve argv: %s", got)
	}
	e.run("orchestrator", "loop", "approve", "samples/ours")
	if got := strings.Join(e.ran[len(e.ran)-1], " "); got != "kubectl-cox --context kc -n samples approve ours" {
		t.Fatalf("qualified approve argv: %s", got)
	}
	// A bare name the selector lists nothing for names the selector.
	e.fails("orchestrator", "no loop", "loop", "approve", "ghost")
	e.fails("orchestrator", "selector team=aw", "loop", "approve", "ghost")
	// Without a selector, a qualified ref still passes through unchecked (today's behaviour).
	e = coxEnv(t)
	e.run("", "loop", "approve", "samples/awaiting")
	if got := strings.Join(e.ran[len(e.ran)-1], " "); got != "kubectl-cox --context kc -n samples approve awaiting" {
		t.Fatalf("unscoped qualified approve argv: %s", got)
	}
}

// D159: the cluster file's max_active reaches the dispatcher, which counts every Loop in the
// namespaces (no project selector); a broken cluster file stops aw with its path.
func TestDispatcherClusterSettings(t *testing.T) {
	t.Parallel()
	e := gitProject(t)
	os.WriteFile(filepath.Join(e.root, ".aw", "aw.toml"), []byte("[team]\norchestrator = 1\n"+
		"[[agent]]\nname = \"cox-builder-1\"\npersona = \"builder\"\nruntime = \"coxswain\"\n"+
		"[coxswain]\ncontext = \"kc\"\nnamespaces = [\"aw-cox\"]\nselector = \"agent-watch/project=acme\"\nrepo = \"https://github.com/o/r.git\"\ngit_remote = \"cox\"\n"), 0o644)
	cluster := filepath.Join(t.TempDir(), "cluster.toml")
	e.vars["AW_CLUSTER_CONFIG"] = cluster
	d := e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "")
	p, err := d.load()
	if err != nil {
		t.Fatal(err)
	}
	if disp := p.dispatcher(nil, d.Now); disp.MaxActive != 0 || disp.AllLoops != nil || disp.Merge == nil {
		t.Fatalf("no cluster file, no limit: %d", disp.MaxActive)
	}
	os.WriteFile(cluster, []byte("[loops]\nmax_active = 2\n"), 0o644)
	if p, err = d.load(); err != nil {
		t.Fatal(err)
	}
	var argvs []string
	cx := &coxswain.Client{Context: "kc", Namespaces: []string{"aw-cox"}, Selector: "agent-watch/project=acme",
		KubectlBin: "kubectl", CoxBin: "kubectl-cox", Run: runFunc(func(argv []string) ([]byte, error) {
			argvs = append(argvs, strings.Join(argv, " "))
			return []byte(`{"items":[]}`), nil
		})}
	disp := p.dispatcher(cx, d.Now)
	if disp.MaxActive != 2 || disp.AllLoops == nil {
		t.Fatalf("max_active %d", disp.MaxActive)
	}
	if _, err := disp.AllLoops(); err != nil || len(argvs) != 1 || strings.Contains(argvs[0], " -l ") || cx.Selector == "" {
		t.Fatalf("counting lists every project's Loops, leaving the project's client alone: %q, %v", argvs, err)
	}
	if disp := p.dispatcher(cx, d.Now); disp.Model != nil {
		t.Fatal("no Loop endpoint, no model gate")
	}
	// D164: with a Loop endpoint the model gate is on, with cluster.toml's groups.
	os.WriteFile(cluster, []byte("[loops]\nendpoint = \"vllm\"\n[groups.gpus]\nendpoints = [\"vllm\", \"vllm-pi6\"]\nslots = 1\n"), 0o644)
	if p, err = d.load(); err != nil {
		t.Fatal(err)
	}
	disp = p.dispatcher(cx, d.Now)
	if disp.Model == nil || disp.ModelEndpoint != "vllm" || disp.AllLoops == nil {
		t.Fatalf("model gate: %q", disp.ModelEndpoint)
	}
	l := disp.Model()
	if _, full := l.Full("vllm"); full {
		t.Fatal("nothing busy yet")
	}
	l.AddLoop("vllm-pi6")
	if why, full := l.Full("vllm"); !full || !strings.HasPrefix(why, "gpus is full") {
		t.Fatalf("the group: %q", why)
	}
	// D166: tokens_per_day turns on the budget gate, recorded under the state dir.
	e.vars["XDG_STATE_HOME"] = t.TempDir()
	os.WriteFile(cluster, []byte("[loops]\ntokens_per_day = 1000\n"), 0o644)
	d = e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "")
	if p, err = d.load(); err != nil {
		t.Fatal(err)
	}
	disp = p.dispatcher(cx, d.Now)
	if disp.TokensPerDay != 1000 || disp.Spent == nil || disp.AllLoops == nil || disp.Turns == nil ||
		disp.Turns.Path != filepath.Join(e.vars["XDG_STATE_HOME"], "agent-watch", "loop-turns.json") {
		t.Fatalf("budget: %d", disp.TokensPerDay)
	}
	if n, err := disp.Spent([]coxswain.Loop{{Name: "x-1", Namespace: "aw-cox", Created: d.Now(), Tokens: 7}}); err != nil || n != 7 {
		t.Fatalf("spent: %d %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(e.vars["XDG_STATE_HOME"], "agent-watch", "loop-tokens.json")); err != nil {
		t.Fatalf("the shared record: %v", err)
	}
	os.WriteFile(cluster, []byte("[loops\n"), 0o644)
	if _, err := d.load(); err == nil || !strings.Contains(err.Error(), cluster) {
		t.Fatalf("a broken cluster file: %v", err)
	}
}

// D160: approve and reject retry, 15s apart and 3 tries in all, while coxswain's plan-reading
// peek pod is still pending; any other error fails at once.
func TestLoopApproveRetriesPendingPeek(t *testing.T) {
	t.Parallel()
	const pending = "Error: read the plan (to compute its hash): cli: plan peek pod did not run (phase=Pending)\n"
	// script answers cox approve/reject calls in turn with fails (pending or other), then succeeds.
	script := func(e *env, fails ...string) *[][]string {
		var cox [][]string
		e.respond = func(argv []string) ([]byte, error) {
			if argv[0] != "kubectl-cox" {
				return e.cluster[strings.Join(argv, " ")], nil
			}
			cox = append(cox, argv)
			if i := len(cox) - 1; i < len(fails) {
				return []byte(fails[i]), errors.New("exit status 1")
			}
			return []byte("approved\n"), nil
		}
		return &cox
	}
	e := coxEnv(t)
	cox := script(e, pending, pending)
	if out := e.run("", "loop", "approve", "awaiting"); out != "approved\n" {
		t.Fatalf("only the successful attempt's output is printed: %q", out)
	}
	if len(*cox) != 3 {
		t.Fatalf("cox ran %d times, want 3", len(*cox))
	}
	if len(e.slept) != 2 || e.slept[0] != 15*time.Second || e.slept[1] != 15*time.Second {
		t.Fatalf("slept %v, want 15s twice", e.slept)
	}

	e = coxEnv(t)
	cox = script(e, pending, pending, pending, pending, pending, pending)
	e.fails("", "tried 3 times", "loop", "approve", "awaiting")
	e.fails("", "never started", "loop", "approve", "awaiting") // a fresh run: 3 more pending answers
	if len(*cox) != 6 {
		t.Fatalf("cox ran %d times over two failing approves, want 3 each", len(*cox))
	}

	e = coxEnv(t)
	cox = script(e, "Error: loop is not awaiting approval\n")
	e.fails("", "exit status 1", "loop", "approve", "awaiting")
	if len(*cox) != 1 || len(e.slept) != 0 {
		t.Fatalf("another error must fail at once: ran %d, slept %v", len(*cox), e.slept)
	}

	e = coxEnv(t)
	cox = script(e, pending)
	e.run("", "loop", "reject", "awaiting", "--reason", "split it")
	if len(*cox) != 2 {
		t.Fatalf("reject ran %d times, want 2", len(*cox))
	}
	for _, argv := range *cox {
		if got := strings.Join(argv, " "); !strings.HasSuffix(got, "reject awaiting --reason split it") {
			t.Fatalf("reject argv: %s", got)
		}
	}
}

// D161: cluster.toml's endpoint slots, groups and Loop endpoint reach the watcher, and with a Loop
// endpoint it lists every project's Loops (no selector) to count them on the model.
func TestWatcherClusterSettings(t *testing.T) {
	t.Parallel()
	e := gitProject(t)
	os.WriteFile(filepath.Join(e.root, ".aw", "aw.toml"), []byte("[team]\norchestrator = 1\n"+
		"[coxswain]\ncontext = \"kc\"\nnamespaces = [\"aw-cox\"]\nselector = \"agent-watch/project=acme\"\n"), 0o644)
	cluster := filepath.Join(t.TempDir(), "cluster.toml")
	e.vars["AW_CLUSTER_CONFIG"] = cluster
	var argvs []string
	e.respond = func(argv []string) ([]byte, error) {
		argvs = append(argvs, strings.Join(argv, " "))
		return []byte(`{"items":[]}`), nil
	}
	d := e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "")
	p, err := d.load()
	if err != nil {
		t.Fatal(err)
	}
	if w := p.watcher(d); w.LoopEndpoint != "" || w.AllLoops != nil || len(w.Groups) != 0 || len(w.EndpointSlots) != 0 || w.OtherBusy != nil {
		t.Fatalf("no cluster file: %+v %+v", w.Groups, w.EndpointSlots)
	}
	os.WriteFile(cluster, []byte("[loops]\nendpoint = \"vllm\"\n[endpoints.vllm]\nslots = 2\n[endpoints.anthropic]\n"+
		"[groups.gpus]\nendpoints = [\"vllm\", \"vllm-pi6\"]\nslots = 2\n"), 0o644)
	if p, err = d.load(); err != nil {
		t.Fatal(err)
	}
	w := p.watcher(d)
	if w.LoopEndpoint != "vllm" || w.Groups["gpus"].Slots != 2 || w.EndpointSlots["vllm"] != 2 || w.OtherBusy == nil {
		t.Fatalf("settings: %q %+v %+v", w.LoopEndpoint, w.Groups, w.EndpointSlots)
	}
	if _, set := w.EndpointSlots["anthropic"]; set {
		t.Fatalf("an endpoint without slots in cluster.toml keeps the project's: %+v", w.EndpointSlots)
	}
	argvs = nil
	if _, err := w.AllLoops(); err != nil || len(argvs) != 1 || strings.Contains(argvs[0], " -l ") {
		t.Fatalf("lists every project's Loops: %q %v", argvs, err)
	}
}

// D170 (auto-loops A3): an agent's approve is re-checked against aw's rules and refused with the
// rule's reason; the human's isn't. A plan that can't be read refuses an agent's approve too.
func TestLoopApproveRules(t *testing.T) {
	t.Parallel()
	e := coxEnv(t)
	path := filepath.Join(e.root, ".aw", "personas", "orchestrator.md")
	raw, _ := os.ReadFile(path)
	os.WriteFile(path, []byte(strings.Replace(string(raw), "capabilities: [task.manage, team.scale]", "capabilities: [task.manage, team.scale, loop.approve]", 1)), 0o644)
	plan := "kubectl-cox --context kc -n samples plan awaiting"
	e.cluster[plan] = []byte("1. Update .github/workflows/ci.yml to run the new suite.\n")
	n := len(e.ran)
	e.fails("orchestrator", `protected path ".github/workflows/ci.yml"`, "loop", "approve", "awaiting")
	for _, argv := range e.ran[n:] {
		if strings.Contains(strings.Join(argv, " "), " approve ") {
			t.Fatalf("a refused approve ran: %q", argv)
		}
	}
	e.run("orchestrator", "loop", "reject", "awaiting", "--reason", "don't touch CI") // rejecting is always allowed
	e.run("", "loop", "approve", "awaiting")                                          // the human decides for themselves
	if got := strings.Join(e.ran[len(e.ran)-1], " "); got != "kubectl-cox --context kc -n samples approve awaiting" {
		t.Fatalf("the human's approve: %s", got)
	}
	e.cluster[plan] = []byte("1. Edit internal/cli/queue.go.\n")
	e.run("orchestrator", "loop", "approve", "awaiting")
	if got := strings.Join(e.ran[len(e.ran)-1], " "); got != "kubectl-cox --context kc -n samples approve awaiting" {
		t.Fatalf("a clean plan: %s", got)
	}
}

// D170: [auto] approve and approve_wait reach the watcher, whose plan check reads the plan with
// cox and applies the rules.
func TestWatcherAutoApprove(t *testing.T) {
	t.Parallel()
	e := coxEnv(t)
	cfg := filepath.Join(e.root, ".aw", "aw.toml")
	orig, _ := os.ReadFile(cfg)
	os.WriteFile(cfg, append([]byte("[auto]\napprove = \"orchestrator\"\napprove_wait = \"20m\"\n"), orig...), 0o644)
	e.cluster["kubectl-cox --context kc -n samples plan awaiting"] = []byte("edit go.sum\n")
	d := e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "")
	p, err := d.load()
	if err != nil {
		t.Fatal(err)
	}
	w := p.watcher(d)
	if w.Approve != "orchestrator" || w.ApproveWait != 20*time.Minute || w.CheckPlan == nil {
		t.Fatalf("watcher: %q %s", w.Approve, w.ApproveWait)
	}
	if why, note, err := w.CheckPlan(coxswain.Loop{Namespace: "samples", Name: "awaiting"}); err != nil || !strings.Contains(why, "go.sum") || !strings.Contains(note, "go.sum") {
		t.Fatalf("check: %q %q %v", why, note, err)
	}
	e.cluster["kubectl-cox --context kc -n samples plan awaiting"] = []byte("CI's .github/workflows/ci.yml runs the tests.\n")
	if why, note, err := w.CheckPlan(coxswain.Loop{Namespace: "samples", Name: "awaiting"}); err != nil || why != "" || !strings.Contains(note, "ci.yml") {
		t.Fatalf("a mention isn't a stop (D197): %q %q %v", why, note, err)
	}
}
