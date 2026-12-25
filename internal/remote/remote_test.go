package remote

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"agent-watch/internal/capacity"
	"agent-watch/internal/config"
	"agent-watch/internal/coxswain"
	"agent-watch/internal/mail"
	"agent-watch/internal/persona"
	"agent-watch/internal/task"
)

const team = "[settings]\nproject = \"acme\"\n[team]\norchestrator = 1\nbuilder = 1\nreviewer = 1\n" +
	"[[agent]]\nname = \"cox-builder-1\"\npersona = \"builder\"\nruntime = \"coxswain\"\n" +
	"[coxswain]\ncontext = \"kc\"\nnamespaces = [\"aw-cox\"]\nrepo = \"https://github.com/o/r.git\"\ngit_remote = \"cox\"\ngit_secret = \"git-cred\"\n"

const template = `spec:
  agent:
    model: qwen3.8-27b
    modelEndpoint: 192.168.1.20:8000
    endpointSecretRef: aw-model
  verify:
    preset: go
    acceptanceChecks: ["go test ./..."]
  approval:
    mode: Auto
  delivery:
    mode: None
  goal: not this
`

type fx struct {
	t          *testing.T
	d          *Dispatcher
	root, bare string
	ran        [][]string
	failCreate bool
	clk        time.Time
	out        map[string][]byte // canned stdout by argv
	failPods   bool
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (f *fx) Run(argv []string) ([]byte, error) {
	f.ran = append(f.ran, argv)
	if f.failPods && strings.Contains(strings.Join(argv, " "), " get pods ") {
		return nil, os.ErrPermission
	}
	if out, ok := f.out[strings.Join(argv, " ")]; ok {
		return out, nil
	}
	if f.failCreate && len(argv) > 5 && argv[5] == "create" {
		return nil, os.ErrPermission
	}
	return []byte("loop.coxswain.wattu.com/x created\n"), nil
}

func setup(t *testing.T, withTemplate bool) *fx {
	t.Helper()
	return setupWith(t, team, withTemplate)
}

func setupWith(t *testing.T, team string, withTemplate bool) *fx {
	t.Helper()
	ps, err := persona.Builtins()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Parse([]byte(team), ps)
	if err != nil {
		t.Fatal(err)
	}
	root, bare := t.TempDir(), t.TempDir()
	git(t, bare, "init", "-q", "--bare")
	git(t, root, "init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(root, "README.md"), []byte("hi\n"), 0o644)
	git(t, root, "add", ".")
	git(t, root, "commit", "-q", "-m", "init")
	git(t, root, "remote", "add", "cox", bare)
	home := filepath.Join(root, ".aw")
	if withTemplate {
		os.MkdirAll(filepath.Join(home, "loops"), 0o755)
		os.WriteFile(filepath.Join(home, "loops", "builder.yaml"), []byte(template), 0o644)
	}
	f := &fx{t: t, root: root, bare: bare, clk: time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)}
	now := func() time.Time { f.clk = f.clk.Add(time.Second); return f.clk }
	x := cfg.Coxswain
	tasks := &task.Board{Dir: filepath.Join(home, "tasks"), Now: now, Can: func(string, string) bool { return true }}
	store := &mail.Store{Root: filepath.Join(home, "mail"), Now: now, Directory: cfg.Directory(),
		Guard: func(m *mail.Message, deliver func() error) error {
			if m.Task == "" {
				return deliver()
			}
			return tasks.OnMail(m.From, m.Task, m.Kind, m.Subject, deliver)
		}}
	f.d = &Dispatcher{Config: cfg, Root: root, Home: home, Project: "acme", Tasks: tasks, Mail: store, ReportTo: []string{"orchestrator"}, FoldMail: true,
		Client: &coxswain.Client{Context: x.Context, Namespaces: x.Namespaces, KubectlBin: "kubectl", CoxBin: "kubectl-cox", Run: f}}
	return f
}

func (f *fx) task(title, body, owner string) *task.Task {
	f.t.Helper()
	t, err := f.d.Tasks.New(task.Human, task.Task{Title: title, Body: body})
	if err != nil {
		f.t.Fatal(err)
	}
	if t, err = f.d.Tasks.Assign(task.Human, t.ID, owner, "reviewer"); err != nil {
		f.t.Fatal(err)
	}
	return t
}

func (f *fx) state(id string) *task.Task {
	f.t.Helper()
	t, err := f.d.Tasks.Get(id)
	if err != nil {
		f.t.Fatal(err)
	}
	return t
}

func (f *fx) creates() [][]string {
	var out [][]string
	for _, a := range f.ran {
		if len(a) > 5 && a[5] == "create" {
			out = append(out, a)
		}
	}
	return out
}

func (f *fx) manifest(name string) map[string]any {
	f.t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.d.Home, "state", "loops", name+".json"))
	if err != nil {
		f.t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		f.t.Fatal(err)
	}
	return m
}

func dig(m map[string]any, path ...string) any {
	var v any = m
	for _, p := range path {
		mm, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = mm[p]
	}
	return v
}

func active(name, agent, id, phase string) coxswain.Loop {
	return coxswain.Loop{Name: name, Namespace: "aw-cox", Phase: phase,
		Labels: map[string]string{coxswain.AgentLabel: agent, TaskLabel: id}}
}

// D1 + D5 (D109, D110)
func TestDispatch(t *testing.T) {
	f := setup(t, true)
	tk := f.task("Add a flag", "Make --x work.\n\n```checks\ngo build ./...\ngo test ./cmd/...\n```\nThanks.\n", "cox-builder-1")
	res := f.d.Pass(nil)
	if len(res.Problems) != 0 || strings.Join(res.Dispatched, ",") != "T-1 cox-builder-1-t-1-1" {
		t.Fatalf("pass: %+v", res)
	}
	head := git(t, f.root, "rev-parse", "HEAD")
	if got := git(t, f.bare, "rev-parse", "refs/heads/aw/cox-builder-1/T-1-base"); got != head {
		t.Fatalf("base ref %s, main %s", got, head)
	}
	cs := f.creates()
	path := filepath.Join(f.d.Home, "state", "loops", "cox-builder-1-t-1-1.json")
	if len(cs) != 1 || strings.Join(cs[0], " ") != "kubectl --context kc -n aw-cox create -f "+path {
		t.Fatalf("creates: %q", cs)
	}
	m := f.manifest("cox-builder-1-t-1-1")
	for want, got := range map[string]any{
		"coxswain.wattu.com/v1alpha1": dig(m, "apiVersion"),
		"Loop":                        dig(m, "kind"),
		"cox-builder-1-t-1-1":         dig(m, "metadata", "name"),
		"aw-cox":                      dig(m, "metadata", "namespace"),
		"T-1":                         dig(m, "metadata", "labels", "agent-watch/task"),
		"cox-builder-1":               dig(m, "metadata", "labels", "agent-watch/agent"),
		"acme":                        dig(m, "metadata", "labels", "agent-watch/project"),
		"https://github.com/o/r.git":  dig(m, "spec", "workspace", "repo"),
		"aw/cox-builder-1/T-1-base":   dig(m, "spec", "workspace", "ref"),
		"git-cred":                    dig(m, "spec", "workspace", "gitCredentialSecret"),
		"PullRequest":                 dig(m, "spec", "delivery", "mode"),
		"main":                        dig(m, "spec", "delivery", "baseBranch"),
		"aw/cox-builder-1/":           dig(m, "spec", "delivery", "branchPrefix"),
		"Manual":                      dig(m, "spec", "approval", "mode"),
		"qwen3.8-27b":                 dig(m, "spec", "agent", "model"),
		"go":                          dig(m, "spec", "verify", "preset"),
	} {
		if got != want {
			t.Errorf("manifest: got %v, want %v", got, want)
		}
	}
	goal, _ := dig(m, "spec", "goal").(string)
	if !strings.HasPrefix(goal, "T-1: Add a flag\n") || !strings.Contains(goal, "Make --x work.") || !strings.Contains(goal, "Thanks.") || strings.Contains(goal, "```") {
		t.Fatalf("goal: %q", goal)
	}
	checks, _ := dig(m, "spec", "verify", "acceptanceChecks").([]any)
	if len(checks) != 2 || checks[0] != "go build ./..." || checks[1] != "go test ./cmd/..." {
		t.Fatalf("checks: %v", checks)
	}
	got := f.state(tk.ID)
	if got.State != task.InProgress || got.Branch != "" || got.History[len(got.History)-1].By != "cox-builder-1" {
		t.Fatalf("task: %s %s %+v", got.State, got.Branch, got.History[len(got.History)-1])
	}
}

// D2 (max_loops) + D3 (rule 37)
func TestDispatchWaitsAndSkips(t *testing.T) {
	f := setup(t, true)
	f.task("one", "", "cox-builder-1")
	f.task("local", "", "builder")
	f.task("two", "", "cox-builder-1")
	if res := f.d.Pass(nil); strings.Join(res.Dispatched, ",") != "T-1 cox-builder-1-t-1-1" || len(res.Problems) != 0 {
		t.Fatalf("first: %+v", res)
	}
	loops := []coxswain.Loop{active("cox-builder-1-t-1-1", "cox-builder-1", "T-1", "Planning")}
	if res := f.d.Pass(loops); len(res.Dispatched) != 0 || len(f.creates()) != 1 {
		t.Fatalf("while T-1's loop is active: %+v", res)
	}
	if s := f.state("T-2").State; s != task.Assigned {
		t.Fatalf("the local builder's task: %s", s)
	}
	loops[0].Phase = "Succeeded"
	if res := f.d.Pass(loops); strings.Join(res.Dispatched, ",") != "T-3 cox-builder-1-t-3-1" {
		t.Fatalf("after: %+v", res)
	}
	if res := f.d.Pass(append(loops, active("cox-builder-1-t-3-1", "cox-builder-1", "T-3", "Implementing"))); len(res.Dispatched) != 0 {
		t.Fatalf("in-progress tasks aren't dispatched again: %+v", res)
	}
}

// D4 (D111)
func TestDispatchProblems(t *testing.T) {
	f := setup(t, false)
	f.task("one", "", "cox-builder-1")
	res := f.d.Pass(nil)
	p := res.Problems["T-1"]
	if !strings.Contains(p, filepath.Join(".aw", "loops", "builder.yaml")) || !strings.Contains(p, "aw loop template") {
		t.Fatalf("no template: %+v", res)
	}
	if len(f.ran) != 0 || f.state("T-1").State != task.Assigned {
		t.Fatalf("ran %q; state %s", f.ran, f.state("T-1").State)
	}
	if out, _ := exec.Command("git", "-C", f.bare, "for-each-ref").CombinedOutput(); len(out) != 0 {
		t.Fatalf("pushed: %s", out)
	}
	g := setup(t, true)
	g.task("one", "", "cox-builder-1")
	g.failCreate = true
	res = g.d.Pass(nil)
	if !strings.Contains(res.Problems["T-1"], "permission denied") || g.state("T-1").State != task.Assigned || len(res.Dispatched) != 0 {
		t.Fatalf("create failed: %+v, %s", res, g.state("T-1").State)
	}
	// D126: the failed create left no record of a round, so the next try is still round 1.
	g.failCreate = false
	if res = g.d.Pass(nil); strings.Join(res.Dispatched, ",") != "T-1 cox-builder-1-t-1-1" {
		t.Fatalf("after a failed create: %+v", res)
	}
}

// A task's next round gets the next Loop name, and its base is moved to main's head even if
// an old base ref is in the way; a remote agent's task that is already in progress is left alone.
func TestDispatchNextRound(t *testing.T) {
	f := setup(t, true)
	git(t, f.root, "checkout", "-q", "-b", "side")
	os.WriteFile(filepath.Join(f.root, "side.txt"), []byte("x\n"), 0o644)
	git(t, f.root, "add", "side.txt")
	git(t, f.root, "commit", "-q", "-m", "side")
	git(t, f.root, "push", "-q", "cox", "side:refs/heads/aw/cox-builder-1/T-1-base")
	git(t, f.root, "checkout", "-q", "main")
	f.task("again", "", "cox-builder-1")
	res := f.d.Pass([]coxswain.Loop{active("cox-builder-1-t-1-1", "cox-builder-1", "T-1", "Failed")})
	if strings.Join(res.Dispatched, ",") != "T-1 cox-builder-1-t-1-2" {
		t.Fatalf("round 2: %+v", res)
	}
	if got, head := git(t, f.bare, "rev-parse", "refs/heads/aw/cox-builder-1/T-1-base"), git(t, f.root, "rev-parse", "main"); got != head {
		t.Fatalf("base %s, main %s", got, head)
	}

	g := setup(t, true)
	g.task("started by hand", "", "cox-builder-1")
	if _, err := g.d.Tasks.Start(task.Human, "T-1", nil); err != nil {
		t.Fatal(err)
	}
	if res := g.d.Pass(nil); len(res.Dispatched)+len(res.Problems) != 0 || len(g.ran) != 0 {
		t.Fatalf("in progress: %+v %q", res, g.ran)
	}
}

// deliver makes the remote hold a delivered branch one commit past main, as a Loop's deliver
// Job would, and returns the Loop as listed.
func (f *fx) deliver(name, id, branch string) coxswain.Loop {
	f.t.Helper()
	tmp := f.t.TempDir()
	git(f.t, tmp, "clone", "-q", f.bare, ".")
	git(f.t, tmp, "checkout", "-q", "-B", "work", "origin/aw/cox-builder-1/"+id+"-base")
	os.WriteFile(filepath.Join(tmp, name+".txt"), []byte(name+"\n"), 0o644)
	git(f.t, tmp, "add", ".")
	git(f.t, tmp, "commit", "-q", "-m", name)
	git(f.t, tmp, "push", "-q", "origin", "HEAD:refs/heads/"+branch)
	l := active(name, "cox-builder-1", id, "Succeeded")
	l.Delivered, l.Branch, l.PR, l.Judge = true, branch, "https://github.com/o/r/pull/7", "all checks pass"
	return l
}

func (f *fx) inbox(box, kind string) []*mail.Message {
	f.t.Helper()
	es, err := f.d.Mail.List(box, false)
	if err != nil {
		f.t.Fatal(err)
	}
	var out []*mail.Message
	for _, e := range es {
		if e.Message.Kind == kind {
			out = append(out, e.Message)
		}
	}
	return out
}

// E1 (D116, D117)
func TestDelivered(t *testing.T) {
	f := setup(t, true)
	f.task("Add a flag", "Make --x work.", "cox-builder-1")
	f.d.Pass(nil)
	const br = "aw/cox-builder-1/cox-builder-1-t-1-1-0123abcd"
	l := f.deliver("cox-builder-1-t-1-1", "T-1", br)
	res := f.d.Pass([]coxswain.Loop{l})
	if len(res.Problems) != 0 || strings.Join(res.Moved, ",") != "T-1 review-request" {
		t.Fatalf("pass: %+v", res)
	}
	if got, want := git(t, f.root, "rev-parse", br), git(t, f.bare, "rev-parse", br); got != want {
		t.Fatalf("local %s, remote %s", got, want)
	}
	tk := f.state("T-1")
	if tk.State != task.InReview || tk.Branch != br {
		t.Fatalf("task: %s %q", tk.State, tk.Branch)
	}
	ms := f.inbox("reviewer", "review-request")
	if len(ms) != 1 || ms[0].From != "cox-builder-1" || ms[0].Task != "T-1" {
		t.Fatalf("review-request: %+v", ms)
	}
	for _, want := range []string{br, "https://github.com/o/r/pull/7", "all checks pass", "cox-builder-1-t-1-1"} {
		if !strings.Contains(ms[0].Body, want) {
			t.Errorf("body lacks %q:\n%s", want, ms[0].Body)
		}
	}
	if res := f.d.Pass([]coxswain.Loop{l}); len(res.Moved)+len(res.Problems) != 0 || len(f.inbox("reviewer", "review-request")) != 1 {
		t.Fatalf("again: %+v", res)
	}
}

// D157: two passes over a Delivered Loop whose review-request can't be delivered record the
// branch on the task once.
func TestSetBranchOnceWhenReviewRequestFails(t *testing.T) {
	f := setup(t, true)
	f.task("Add a flag", "Make --x work.", "cox-builder-1")
	f.d.Pass(nil)
	// Make the reviewer unknown to the mail directory so the review-request can't be sent.
	if _, err := f.d.Tasks.Assign(task.Human, "T-1", "cox-builder-1", "ghost-reviewer"); err != nil {
		t.Fatal(err)
	}
	const br = "aw/cox-builder-1/cox-builder-1-t-1-1-0123abcd"
	l := f.deliver("cox-builder-1-t-1-1", "T-1", br)
	// Pass 1: SetBranch runs, Send fails (unknown recipient), problem reported.
	res := f.d.Pass([]coxswain.Loop{l})
	if len(res.Moved) != 0 {
		t.Fatalf("pass 1 moved: %+v", res)
	}
	if p, ok := res.Problems["T-1"]; !ok || !strings.Contains(p, "ghost-reviewer") {
		t.Fatalf("pass 1 problem: %v", res.Problems)
	}
	// Pass 2: SetBranch is a no-op, Send fails again, problem reported again.
	res = f.d.Pass([]coxswain.Loop{l})
	if len(res.Moved) != 0 {
		t.Fatalf("pass 2 moved: %+v", res)
	}
	if p, ok := res.Problems["T-1"]; !ok || !strings.Contains(p, "ghost-reviewer") {
		t.Fatalf("pass 2 problem: %v", res.Problems)
	}
	// The task's branch is set, with exactly one branch history event.
	tk := f.state("T-1")
	if tk.Branch != br {
		t.Fatalf("branch: %q", tk.Branch)
	}
	var branchEvents int
	for _, e := range tk.History {
		if e.Note == "branch "+br {
			branchEvents++
		}
	}
	if branchEvents != 1 {
		t.Fatalf("expected one branch event, got %d: %+v", branchEvents, tk.History)
	}
}

// E2 (D118)
func TestFailed(t *testing.T) {
	f := setup(t, true)
	f.task("Add a flag", "", "cox-builder-1")
	f.d.Pass(nil)
	l := active("cox-builder-1-t-1-1", "cox-builder-1", "T-1", "Failed")
	l.FailedReason = "MaxIterationsExceeded" // D150: not an infra failure, so not retried
	res := f.d.Pass([]coxswain.Loop{l})
	if strings.Join(res.Moved, ",") != "T-1 blocked" || f.state("T-1").State != task.Blocked {
		t.Fatalf("pass: %+v, %s", res, f.state("T-1").State)
	}
	ms := f.inbox("orchestrator", "blocked")
	if len(ms) != 1 || ms[0].From != "cox-builder-1" || !strings.Contains(ms[0].Body, "MaxIterationsExceeded") || !strings.Contains(ms[0].Body, "cox-builder-1-t-1-1") {
		t.Fatalf("blocked mail: %+v", ms)
	}
}

// E3 (D119)
func TestChangesRequestedForks(t *testing.T) {
	f := setup(t, true)
	f.task("Add a flag", "Make --x work.", "cox-builder-1")
	f.d.Pass(nil)
	base := git(t, f.bare, "rev-parse", "aw/cox-builder-1/T-1-base")
	const br1 = "aw/cox-builder-1/cox-builder-1-t-1-1-0123abcd"
	l1 := f.deliver("cox-builder-1-t-1-1", "T-1", br1)
	f.d.Pass([]coxswain.Loop{l1})
	if _, err := f.d.Mail.Send(&mail.Message{From: "reviewer", To: []string{"cox-builder-1"}, Kind: "changes-requested", Task: "T-1",
		Subject: "T-1: changes", Body: "Rename the flag to --y."}); err != nil {
		t.Fatal(err)
	}
	res := f.d.Pass([]coxswain.Loop{l1})
	if strings.Join(res.Dispatched, ",") != "T-1 cox-builder-1-t-1-2" {
		t.Fatalf("fork: %+v", res)
	}
	m := f.manifest("cox-builder-1-t-1-2")
	goal, _ := dig(m, "spec", "goal").(string)
	if dig(m, "spec", "workspace", "ref") != br1 || !strings.Contains(goal, "Make --x work.") ||
		!strings.Contains(goal, "Review feedback to address:\n\nRename the flag to --y.") {
		t.Fatalf("ref %v, goal %q", dig(m, "spec", "workspace", "ref"), goal)
	}
	if got := git(t, f.bare, "rev-parse", "aw/cox-builder-1/T-1-base"); got != base || f.state("T-1").State != task.InProgress {
		t.Fatalf("base moved or task %s", f.state("T-1").State)
	}

	// Round 2 delivers; more changes: round 3 gets the newest feedback only.
	const br2 = "aw/cox-builder-1/cox-builder-1-t-1-2-4567cdef"
	l2 := f.deliver("cox-builder-1-t-1-2", "T-1", br2)
	f.d.Pass([]coxswain.Loop{l1, l2})
	f.d.Mail.Send(&mail.Message{From: "reviewer", To: []string{"cox-builder-1"}, Kind: "changes-requested", Task: "T-1", Subject: "again", Body: "Add a test."})
	if res = f.d.Pass([]coxswain.Loop{l1, l2}); strings.Join(res.Dispatched, ",") != "T-1 cox-builder-1-t-1-3" {
		t.Fatalf("round 3: %+v", res)
	}
	m = f.manifest("cox-builder-1-t-1-3")
	goal, _ = dig(m, "spec", "goal").(string)
	if dig(m, "spec", "workspace", "ref") != br2 || !strings.Contains(goal, "Add a test.") || strings.Contains(goal, "Rename the flag") {
		t.Fatalf("round 3: ref %v, goal %q", dig(m, "spec", "workspace", "ref"), goal)
	}

	// After max_rounds (2) forks, more changes block the task instead.
	const br3 = "aw/cox-builder-1/cox-builder-1-t-1-3-89abef01"
	l3 := f.deliver("cox-builder-1-t-1-3", "T-1", br3)
	f.d.Pass([]coxswain.Loop{l1, l2, l3})
	f.d.Mail.Send(&mail.Message{From: "reviewer", To: []string{"cox-builder-1"}, Kind: "changes-requested", Task: "T-1", Subject: "again", Body: "More."})
	res = f.d.Pass([]coxswain.Loop{l1, l2, l3})
	if len(res.Dispatched) != 0 || strings.Join(res.Moved, ",") != "T-1 blocked" || f.state("T-1").State != task.Blocked {
		t.Fatalf("max_rounds: %+v %s", res, f.state("T-1").State)
	}
	if ms := f.inbox("orchestrator", "blocked"); len(ms) != 1 || !strings.Contains(ms[0].Body, "max_rounds is 2") {
		t.Fatalf("blocked mail: %+v", ms)
	}
}

// E4 (D122): unblocking a task whose Loop failed runs a new round.
func TestUnblockRetries(t *testing.T) {
	f := setup(t, true)
	f.task("Add a flag", "", "cox-builder-1")
	f.d.Pass(nil)
	l1 := active("cox-builder-1-t-1-1", "cox-builder-1", "T-1", "Failed")
	l1.FailedReason = "MaxIterationsExceeded" // D150: an infra failure would be retried first
	f.d.Pass([]coxswain.Loop{l1})
	if s := f.state("T-1").State; s != task.Blocked {
		t.Fatalf("after failing: %s", s)
	}
	if _, err := f.d.Tasks.Unblock(task.Human, "T-1"); err != nil {
		t.Fatal(err)
	}
	busy := active("cox-builder-1-t-9-1", "cox-builder-1", "T-9", "Implementing")
	if res := f.d.Pass([]coxswain.Loop{l1, busy}); len(res.Dispatched)+len(res.Moved) != 0 || f.state("T-1").State != task.InProgress {
		t.Fatalf("a retry waits for max_loops: %+v %s", res, f.state("T-1").State)
	}
	res := f.d.Pass([]coxswain.Loop{l1})
	if strings.Join(res.Dispatched, ",") != "T-1 cox-builder-1-t-1-2" || len(res.Moved) != 0 || f.state("T-1").State != task.InProgress {
		t.Fatalf("retry: %+v %s", res, f.state("T-1").State)
	}
	if dig(f.manifest("cox-builder-1-t-1-2"), "spec", "workspace", "ref") != "aw/cox-builder-1/T-1-base" {
		t.Fatal("round 2 doesn't start from a base")
	}
	l2 := active("cox-builder-1-t-1-2", "cox-builder-1", "T-1", "Implementing")
	if res := f.d.Pass([]coxswain.Loop{l1, l2}); len(res.Dispatched)+len(res.Moved) != 0 {
		t.Fatalf("while round 2 runs: %+v", res)
	}
	l2.Phase = "Failed"
	if res := f.d.Pass([]coxswain.Loop{l1, l2}); strings.Join(res.Moved, ",") != "T-1 blocked" {
		t.Fatalf("round 2 failed: %+v", res)
	}
	if n := len(f.inbox("orchestrator", "blocked")); n != 2 {
		t.Fatalf("blocked mails: %d", n)
	}
}

func (f *fx) deletes() []string {
	var out []string
	for _, a := range f.ran {
		if len(a) > 5 && a[5] == "delete" {
			out = append(out, strings.Join(a, " "))
		}
	}
	return out
}

// mine is a Loop of this project's, finished (or not) at the fixture clock's time minus ago.
func (f *fx) mine(name, id, phase string, ago time.Duration) coxswain.Loop {
	l := active(name, "cox-builder-1", id, phase)
	l.Labels[ProjectLabel] = "acme"
	l.Created, l.Active = f.clk.Add(-ago-48*time.Hour), f.clk.Add(-ago) // created long before: age counts from its last activity
	return l
}

// C1 (D126): the watcher deletes this project's finished Loops once they're loop_retention
// old, when a later round replaced them or their task is over or gone. It keeps a running Loop,
// an open task's latest round (aw needs it to retry, redeliver or fork), a young Loop, and any
// Loop that isn't this project's.
func TestCleanupOldLoops(t *testing.T) {
	f := setup(t, true)
	f.d.Keep = 24 * time.Hour
	f.d.Now = func() time.Time { return f.clk }
	f.task("open", "", "cox-builder-1")   // T-1
	f.task("closed", "", "cox-builder-1") // T-2
	f.task("young", "", "cox-builder-1")  // T-3
	f.task("busy", "", "cox-builder-1")   // T-4
	if _, err := f.d.Tasks.Close(task.Human, "T-2", "done with"); err != nil {
		t.Fatal(err)
	}
	day := 25 * time.Hour
	other := f.mine("cox-builder-1-t-1-1", "T-1", "Succeeded", day)
	other.Name, other.Labels[ProjectLabel] = "theirs", "elsewhere"
	loops := []coxswain.Loop{
		f.mine("cox-builder-1-t-1-1", "T-1", "Succeeded", day),       // replaced by round 2: goes
		f.mine("cox-builder-1-t-1-2", "T-1", "Failed", day),          // T-1's latest round: kept
		f.mine("cox-builder-1-t-2-1", "T-2", "Succeeded", day),       // T-2 is closed: goes
		f.mine("cox-builder-1-t-9-1", "T-9", "Failed", day),          // no T-9: goes
		f.mine("cox-builder-1-t-3-1", "T-3", "Succeeded", time.Hour), // replaced, but young: kept
		f.mine("cox-builder-1-t-3-2", "T-3", "Implementing", day),
		f.mine("cox-builder-1-t-4-1", "T-4", "Implementing", day), // running: kept
		other,
	}
	res := f.d.Pass(loops)
	want := []string{"cox-builder-1-t-1-1", "cox-builder-1-t-2-1", "cox-builder-1-t-9-1"}
	if strings.Join(res.Deleted, ",") != strings.Join(want, ",") {
		t.Fatalf("deleted %q, want %q (problems %v)", res.Deleted, want, res.Problems)
	}
	ds := f.deletes()
	if len(ds) != 3 || ds[0] != "kubectl --context kc -n aw-cox delete "+coxswain.Resource+" cox-builder-1-t-1-1 --wait=false" {
		t.Fatalf("kubectl: %q", ds)
	}
	// A deleted Loop can still be listed while coxswain cleans up: it isn't deleted again.
	if res = f.d.Pass(loops); len(res.Deleted) != 0 || len(f.deletes()) != 3 {
		t.Fatalf("second pass deleted %q", res.Deleted)
	}
}

// C2 (D126): rounds are counted from aw's own record of its dispatches, so a deleted round
// still counts: the next round gets a new name, and max_rounds still applies.
func TestRoundsSurviveCleanup(t *testing.T) {
	f := setup(t, true)
	f.task("Add a flag", "Make --x work.", "cox-builder-1")
	f.d.Pass(nil)
	changes := func() {
		f.d.Mail.Send(&mail.Message{From: "reviewer", To: []string{"cox-builder-1"}, Kind: "changes-requested", Task: "T-1", Subject: "again", Body: "More."})
	}
	l1 := f.deliver("cox-builder-1-t-1-1", "T-1", "aw/cox-builder-1/cox-builder-1-t-1-1-0123abcd")
	f.d.Pass([]coxswain.Loop{l1})
	changes()
	if res := f.d.Pass([]coxswain.Loop{l1}); strings.Join(res.Dispatched, ",") != "T-1 cox-builder-1-t-1-2" {
		t.Fatalf("round 2: %+v", res)
	}
	l2 := f.deliver("cox-builder-1-t-1-2", "T-1", "aw/cox-builder-1/cox-builder-1-t-1-2-4567cdef")
	f.d.Pass([]coxswain.Loop{l2}) // round 1 is gone from the cluster
	changes()
	if res := f.d.Pass([]coxswain.Loop{l2}); strings.Join(res.Dispatched, ",") != "T-1 cox-builder-1-t-1-3" {
		t.Fatalf("round 3 with round 1 deleted: %+v", res)
	}
	l3 := f.deliver("cox-builder-1-t-1-3", "T-1", "aw/cox-builder-1/cox-builder-1-t-1-3-89abef01")
	f.d.Pass([]coxswain.Loop{l3})
	changes()
	if res := f.d.Pass([]coxswain.Loop{l3}); len(res.Dispatched) != 0 || f.state("T-1").State != task.Blocked {
		t.Fatalf("max_rounds with rounds 1-2 deleted: %+v %s", res, f.state("T-1").State)
	}
}

// C3 (D126): purge deletes now what cleanup would delete later; with all it also deletes open
// tasks' finished latest rounds. It never deletes a running Loop. A task whose latest round was
// purged still forks when changes are requested.
func TestPurge(t *testing.T) {
	f := setup(t, true)
	f.d.Keep = 24 * time.Hour
	f.d.Now = func() time.Time { return f.clk }
	f.task("open", "", "cox-builder-1") // T-1
	f.task("busy", "", "cox-builder-1") // T-2
	f.d.Pass(nil)
	loops := []coxswain.Loop{
		f.mine("cox-builder-1-t-1-1", "T-1", "Succeeded", time.Minute),
		f.mine("cox-builder-1-t-1-2", "T-1", "Succeeded", time.Minute),
		f.mine("cox-builder-1-t-2-1", "T-2", "Implementing", time.Minute),
	}
	got, err := f.d.Purge(loops, false, true)
	if err != nil || len(got.Loops) != 1 || got.Loops[0] != "cox-builder-1-t-1-1" || len(f.deletes()) != 0 {
		t.Fatalf("dry run: %+v %v, ran %q", got, err, f.deletes())
	}
	if got, err = f.d.Purge(loops, false, false); err != nil || strings.Join(got.Loops, ",") != "cox-builder-1-t-1-1" {
		t.Fatalf("purge: %+v %v", got, err)
	}
	if got, err = f.d.Purge(loops[1:], true, false); err != nil || strings.Join(got.Loops, ",") != "cox-builder-1-t-1-2" {
		t.Fatalf("purge --all: %+v %v", got, err)
	}
	if len(f.deletes()) != 2 {
		t.Fatalf("kubectl: %q", f.deletes())
	}

	// T-1's rounds are all gone; changes requested still fork, as round 3.
	g := setup(t, true)
	g.task("Add a flag", "", "cox-builder-1")
	g.d.Pass(nil)
	l1 := g.deliver("cox-builder-1-t-1-1", "T-1", "aw/cox-builder-1/cox-builder-1-t-1-1-0123abcd")
	g.d.Pass([]coxswain.Loop{l1})
	g.d.Mail.Send(&mail.Message{From: "reviewer", To: []string{"cox-builder-1"}, Kind: "changes-requested", Task: "T-1", Subject: "c", Body: "More."})
	if res := g.d.Pass(nil); strings.Join(res.Dispatched, ",") != "T-1 cox-builder-1-t-1-2" {
		t.Fatalf("fork with no Loops left: %+v", res)
	}
}

// S1 (D127): a remote task whose Loop is gone from the cluster, two passes running, is blocked;
// unblocking it runs the next round.
func TestLoopGone(t *testing.T) {
	f := setup(t, true)
	f.task("Add a flag", "", "cox-builder-1")
	if res := f.d.Pass(nil); len(res.Dispatched) != 1 {
		t.Fatalf("dispatch: %+v", res)
	}
	if res := f.d.Pass(nil); len(res.Moved) != 0 || f.state("T-1").State != task.InProgress {
		t.Fatalf("one pass without the Loop blocked: %+v", res)
	}
	res := f.d.Pass(nil)
	if strings.Join(res.Moved, ",") != "T-1 blocked" || f.state("T-1").State != task.Blocked {
		t.Fatalf("gone: %+v %s", res, f.state("T-1").State)
	}
	if ms := f.inbox("orchestrator", "blocked"); len(ms) != 1 || !strings.Contains(ms[0].Body, "cox-builder-1-t-1-1 is gone") {
		t.Fatalf("mail: %+v", ms)
	}
	if _, err := f.d.Tasks.Unblock(task.Human, "T-1"); err != nil {
		t.Fatal(err)
	}
	if res = f.d.Pass(nil); strings.Join(res.Dispatched, ",") != "T-1 cox-builder-1-t-1-2" {
		t.Fatalf("unblock: %+v", res)
	}
	// The Loop showing up again resets the count.
	l2 := active("cox-builder-1-t-1-2", "cox-builder-1", "T-1", "Implementing")
	if res = f.d.Pass(nil); len(res.Moved) != 0 {
		t.Fatalf("the new round's first pass: %+v", res) // its Loop wasn't in that pass's list yet
	}
	f.d.Pass([]coxswain.Loop{l2})
	if res = f.d.Pass(nil); len(res.Moved) != 0 {
		t.Fatalf("missing once after being seen: %+v", res)
	}
}

// S2 (D127): a Loop whose phase and tokens don't change for loop_stall blocks its task, once.
// Unblocking deletes the stuck Loop and runs the next round; if it moved again meanwhile,
// unblocking leaves it be.
func TestLoopStalls(t *testing.T) {
	f := setup(t, true)
	f.d.Stall = 30 * time.Minute
	f.d.Now = func() time.Time { return f.clk }
	f.task("Add a flag", "", "cox-builder-1")
	f.d.Pass(nil)
	l := active("cox-builder-1-t-1-1", "cox-builder-1", "T-1", "Implementing")
	l.Tokens = 100
	pass := func(after time.Duration, ls ...coxswain.Loop) Result {
		f.clk = f.clk.Add(after)
		return f.d.Pass(ls)
	}
	pass(0, l)
	l.Tokens = 200 // progress
	if res := pass(20*time.Minute, l); len(res.Moved) != 0 {
		t.Fatalf("moving: %+v", res)
	}
	if res := pass(29*time.Minute, l); len(res.Moved) != 0 {
		t.Fatalf("29m: %+v", res)
	}
	res := pass(2*time.Minute, l)
	if strings.Join(res.Moved, ",") != "T-1 blocked" || f.state("T-1").State != task.Blocked {
		t.Fatalf("stalled 31m: %+v", res)
	}
	ms := f.inbox("orchestrator", "blocked")
	if len(ms) != 1 || !strings.Contains(ms[0].Body, "no progress for 31m") || !strings.Contains(ms[0].Body, "Implementing") ||
		!strings.Contains(ms[0].Body, "Unblocking T-1 deletes") {
		t.Fatalf("mail: %+v", ms)
	}
	if res = pass(time.Hour, l); len(res.Moved) != 0 {
		t.Fatalf("blocked again: %+v", res)
	}
	f.d.Tasks.Unblock(task.Human, "T-1")
	res = pass(time.Minute, l)
	if strings.Join(res.Dispatched, ",") != "T-1 cox-builder-1-t-1-2" || len(f.deletes()) != 1 ||
		!strings.Contains(f.deletes()[0], " delete "+coxswain.Resource+" cox-builder-1-t-1-1 ") {
		t.Fatalf("unblock: %+v, deletes %q", res, f.deletes())
	}

	// A Loop waiting on the human isn't stalled; one that moves after its task is blocked carries on.
	g := setup(t, true)
	g.d.Stall = 30 * time.Minute
	g.d.Now = func() time.Time { return g.clk }
	g.task("Add a flag", "", "cox-builder-1")
	g.d.Pass(nil)
	w := active("cox-builder-1-t-1-1", "cox-builder-1", "T-1", "AwaitingApproval")
	g.d.Pass([]coxswain.Loop{w})
	g.clk = g.clk.Add(2 * time.Hour)
	if res := g.d.Pass([]coxswain.Loop{w}); len(res.Moved) != 0 {
		t.Fatalf("awaiting approval for 2h: %+v", res)
	}
	w.Phase = "Implementing" // a new phase is progress, even with the same tokens
	if res := g.d.Pass([]coxswain.Loop{w}); len(res.Moved) != 0 {
		t.Fatalf("approved after 2h: %+v", res)
	}
	g.clk = g.clk.Add(31 * time.Minute)
	g.d.Pass([]coxswain.Loop{w})
	g.d.Tasks.Unblock(task.Human, "T-1")
	w.Tokens = 5
	g.clk = g.clk.Add(time.Minute)
	if res := g.d.Pass([]coxswain.Loop{w}); len(res.Dispatched) != 0 || len(g.deletes()) != 0 || g.state("T-1").State != task.InProgress {
		t.Fatalf("moved after blocking: %+v, deletes %q, %s", res, g.deletes(), g.state("T-1").State)
	}
}

// R1 (D128): a Loop whose delivery failed is redelivered once; failing again after that blocks
// its task.
func TestRedeliver(t *testing.T) {
	f := setup(t, true)
	f.d.Now = func() time.Time { return f.clk }
	f.task("Add a flag", "", "cox-builder-1")
	f.d.Pass(nil)
	l := active("cox-builder-1-t-1-1", "cox-builder-1", "T-1", "Succeeded")
	l.DeliveryFailed, l.DeliveryAt = true, f.clk.Add(-time.Minute)
	res := f.d.Pass([]coxswain.Loop{l})
	redeliver := func() (n int) {
		for _, a := range f.ran {
			if strings.Join(a, " ") == "kubectl-cox --context kc -n aw-cox redeliver cox-builder-1-t-1-1" {
				n++
			}
		}
		return n
	}
	if strings.Join(res.Redelivered, ",") != "T-1 cox-builder-1-t-1-1" || redeliver() != 1 || f.state("T-1").State != task.InProgress {
		t.Fatalf("redeliver: %+v, ran %q", res, f.ran)
	}
	// The same old failure on the next pass: nothing more.
	f.clk = f.clk.Add(time.Minute)
	if res = f.d.Pass([]coxswain.Loop{l}); len(res.Redelivered)+len(res.Moved) != 0 || redeliver() != 1 {
		t.Fatalf("waiting for the redeliver: %+v", res)
	}
	// It failed again: blocked, with how to retry by hand.
	l.DeliveryAt = f.clk
	f.clk = f.clk.Add(time.Minute)
	res = f.d.Pass([]coxswain.Loop{l})
	if strings.Join(res.Moved, ",") != "T-1 blocked" || redeliver() != 1 {
		t.Fatalf("failed again: %+v", res)
	}
	if ms := f.inbox("orchestrator", "blocked"); len(ms) != 1 || !strings.Contains(ms[0].Body, "delivery failed again") ||
		!strings.Contains(ms[0].Body, "Unblocking T-1 re-runs its delivery") {
		t.Fatalf("mail: %+v", ms)
	}
	// Unblocking re-runs it once more, and only once.
	f.d.Tasks.Unblock(task.Human, "T-1")
	f.clk = f.clk.Add(time.Minute)
	if res = f.d.Pass([]coxswain.Loop{l}); strings.Join(res.Redelivered, ",") != "T-1 cox-builder-1-t-1-1" || redeliver() != 2 ||
		f.state("T-1").State != task.InProgress {
		t.Fatalf("unblock: %+v (%d)", res, redeliver())
	}
	f.clk = f.clk.Add(time.Minute)
	if res = f.d.Pass([]coxswain.Loop{l}); len(res.Redelivered)+len(res.Moved) != 0 || redeliver() != 2 {
		t.Fatalf("after the unblock's redeliver: %+v (%d)", res, redeliver())
	}
}

// push makes a branch on the fixture's remote.
func (f *fx) push(branch string) {
	f.t.Helper()
	git(f.t, f.root, "push", "-q", "cox", "main:refs/heads/"+branch)
}

func (f *fx) remoteBranches() []string {
	f.t.Helper()
	out := git(f.t, f.bare, "for-each-ref", "--format=%(refname:short)", "refs/heads/")
	return strings.Fields(out)
}

// B1 (D129): the watcher deletes a remote agent's branches on git_remote once their task has
// been finished for loop_retention: its base and every round's delivery branch. It leaves open
// tasks' branches, young ones, other agents' and anything not aw's, and looks at most hourly.
func TestCleanupBranches(t *testing.T) {
	f := setup(t, true)
	f.d.Keep = 24 * time.Hour
	f.d.Now = func() time.Time { return f.clk }
	f.task("done", "", "cox-builder-1")  // T-1
	f.task("open", "", "cox-builder-1")  // T-2
	f.task("young", "", "cox-builder-1") // T-3
	f.task("local", "", "orchestrator")  // T-4
	for _, b := range []string{
		"aw/cox-builder-1/T-1-base", "aw/cox-builder-1/cox-builder-1-t-1-1-0123abcd", "aw/cox-builder-1/cox-builder-1-t-1-2-4567cdef",
		"aw/cox-builder-1/T-2-base", "aw/cox-builder-1/cox-builder-1-t-2-1-89abcdef",
		"aw/cox-builder-1/T-3-base",
		"aw/orchestrator/T-4-base", "aw/cox-builder-1/T-9-base", "aw/cox-builder-1/notes", "feature",
		"aw/cox-builder-1/T-1-wip", "aw/cox-builder-1/cox-builder-1-t-1-notes", // a finished task's, but not aw's names
	} {
		f.push(b)
	}
	f.d.Tasks.Close(task.Human, "T-1", "done")
	if _, err := f.d.Tasks.Close(task.Human, "T-4", "done"); err != nil {
		t.Fatal(err)
	}
	f.clk = f.clk.Add(25 * time.Hour)
	f.d.Tasks.Close(task.Human, "T-3", "done") // closed just now
	res := f.d.Pass(nil)
	want := "aw/cox-builder-1/T-1-base,aw/cox-builder-1/cox-builder-1-t-1-1-0123abcd,aw/cox-builder-1/cox-builder-1-t-1-2-4567cdef"
	if strings.Join(res.Branches, ",") != want || len(res.Problems) != 0 {
		t.Fatalf("deleted %q (problems %v)", res.Branches, res.Problems)
	}
	left := strings.Join(f.remoteBranches(), ",")
	for _, b := range strings.Split(want, ",") {
		if strings.Contains(left, b) {
			t.Fatalf("%s still on the remote: %s", b, left)
		}
	}
	for _, b := range []string{"aw/cox-builder-1/T-2-base", "aw/cox-builder-1/cox-builder-1-t-2-1-89abcdef", "aw/cox-builder-1/T-3-base",
		"aw/orchestrator/T-4-base", "aw/cox-builder-1/T-9-base", "aw/cox-builder-1/notes", "feature",
		"aw/cox-builder-1/T-1-wip", "aw/cox-builder-1/cox-builder-1-t-1-notes"} {
		if !strings.Contains(","+left+",", ","+b+",") {
			t.Fatalf("%s was deleted: %s", b, left)
		}
	}
	// Within the hour of that sweep, a new branch of T-1's waits; after it, it goes.
	f.push("aw/cox-builder-1/cox-builder-1-t-1-3-aaaa1111")
	f.clk = f.clk.Add(30 * time.Minute)
	if res = f.d.Pass(nil); len(res.Branches) != 0 {
		t.Fatalf("swept again after 30m: %q", res.Branches)
	}
	f.clk = f.clk.Add(31 * time.Minute)
	if res = f.d.Pass(nil); strings.Join(res.Branches, ",") != "aw/cox-builder-1/cox-builder-1-t-1-3-aaaa1111" {
		t.Fatalf("after the hour: %q", res.Branches)
	}
	// Not looked at again within the hour, even though T-2 and T-3 are now old enough.
	f.clk = f.clk.Add(30 * time.Minute)
	f.d.Tasks.Close(task.Human, "T-2", "done")
	f.clk = f.clk.Add(25 * time.Hour)
	f.d.swept = f.clk.Add(-59 * time.Minute)
	if res = f.d.Pass(nil); len(res.Branches) != 0 {
		t.Fatalf("swept within the hour: %q", res.Branches)
	}
	f.clk = f.clk.Add(2 * time.Minute)
	if res = f.d.Pass(nil); strings.Join(res.Branches, ",") != "aw/cox-builder-1/T-2-base,aw/cox-builder-1/T-3-base,aw/cox-builder-1/cox-builder-1-t-2-1-89abcdef" {
		t.Fatalf("after the hour: %q", res.Branches)
	}
}

// B2 (D129): purge deletes finished tasks' branches whatever their age; --dry-run only lists them.
func TestPurgeBranches(t *testing.T) {
	f := setup(t, true)
	f.d.Keep = 24 * time.Hour
	f.d.Now = func() time.Time { return f.clk }
	f.task("done", "", "cox-builder-1") // T-1
	f.push("aw/cox-builder-1/T-1-base")
	f.d.Tasks.Close(task.Human, "T-1", "done")
	got, err := f.d.Purge(nil, false, true)
	if err != nil || strings.Join(got.Branches, ",") != "aw/cox-builder-1/T-1-base" || len(f.remoteBranches()) != 1 {
		t.Fatalf("dry run: %+v %v %q", got, err, f.remoteBranches())
	}
	if got, err = f.d.Purge(nil, false, false); err != nil || strings.Join(got.Branches, ",") != "aw/cox-builder-1/T-1-base" ||
		len(f.remoteBranches()) != 0 {
		t.Fatalf("purge: %+v %v %q", got, err, f.remoteBranches())
	}
}

const podsArgv = "kubectl --context kc -n aw-cox get pods -l app.kubernetes.io/component=agent,coxswain.io/loop -o json"

func pods(loop string, restarts int, reason string, code int) []byte {
	return []byte(`{"items":[{"metadata":{"labels":{"coxswain.io/loop":"` + loop + `"}},"status":{"containerStatuses":[
		{"name":"agent","restartCount":` + strconv.Itoa(restarts) + `,"lastState":{"terminated":{"reason":"` + reason + `","exitCode":` + strconv.Itoa(code) + `}}}]}}]}`)
}

// K1 (D130): a Loop whose agent restarts max_restarts times is paused and its task blocked,
// with the last crash; unblocking resumes the Loop, once.
func TestCrashLoop(t *testing.T) {
	f := setup(t, true)
	f.d.MaxRestarts = 3
	f.d.Now = func() time.Time { return f.clk }
	f.out = map[string][]byte{}
	f.task("Add a flag", "", "cox-builder-1")
	f.d.Pass(nil)
	l := active("cox-builder-1-t-1-1", "cox-builder-1", "T-1", "Implementing")
	f.out[podsArgv] = pods("cox-builder-1-t-1-1", 2, "OOMKilled", 137)
	if res := f.d.Pass([]coxswain.Loop{l}); len(res.Moved) != 0 {
		t.Fatalf("2 restarts: %+v", res)
	}
	f.out[podsArgv] = pods("cox-builder-1-t-1-1", 3, "OOMKilled", 137)
	res := f.d.Pass([]coxswain.Loop{l})
	count := func(verb string) (n int) {
		for _, a := range f.ran {
			if strings.Join(a, " ") == "kubectl-cox --context kc -n aw-cox "+verb+" cox-builder-1-t-1-1" {
				n++
			}
		}
		return n
	}
	if strings.Join(res.Moved, ",") != "T-1 blocked" || f.state("T-1").State != task.Blocked || count("pause") != 1 {
		t.Fatalf("3 restarts: %+v, %s, pauses %d", res, f.state("T-1").State, count("pause"))
	}
	ms := f.inbox("orchestrator", "blocked")
	if len(ms) != 1 || !strings.Contains(ms[0].Body, "restarted 3 times") || !strings.Contains(ms[0].Body, "OOMKilled (exit 137)") ||
		!strings.Contains(ms[0].Body, "Unblocking T-1 resumes it") {
		t.Fatalf("mail: %+v", ms)
	}
	// coxswain pauses it; unblocking resumes it, once.
	l.Phase = "Paused"
	if res = f.d.Pass([]coxswain.Loop{l}); len(res.Moved)+len(res.Resumed) != 0 || count("resume") != 0 {
		t.Fatalf("paused, still blocked: %+v", res)
	}
	f.d.Tasks.Unblock(task.Human, "T-1")
	if res = f.d.Pass([]coxswain.Loop{l}); strings.Join(res.Resumed, ",") != "T-1 cox-builder-1-t-1-1" || count("resume") != 1 ||
		f.state("T-1").State != task.InProgress {
		t.Fatalf("unblock: %+v", res)
	}
	if res = f.d.Pass([]coxswain.Loop{l}); len(res.Resumed) != 0 || count("resume") != 1 {
		t.Fatalf("resumed twice: %+v", res)
	}
	// Resumed, it runs in a new pod: its restarts start again from 0.
	l.Phase = "Implementing"
	f.out[podsArgv] = pods("cox-builder-1-t-1-1", 0, "", 0)
	if res = f.d.Pass([]coxswain.Loop{l}); len(res.Moved) != 0 || count("pause") != 1 {
		t.Fatalf("after resuming: %+v", res)
	}

	// A pod list that fails is reported.
	delete(f.out, podsArgv)
	f.failPods = true
	if res = f.d.Pass([]coxswain.Loop{l}); !strings.Contains(res.Problems["restarts"], "permission denied") {
		t.Fatalf("failed list: %+v", res)
	}

	// A Loop waiting on the human isn't crash-looping, whatever its pod's count from planning.
	h := setup(t, true)
	h.d.MaxRestarts = 3
	h.out = map[string][]byte{podsArgv: []byte(`{"items":[
		{"metadata":{"labels":{"coxswain.io/loop":"cox-builder-1-t-1-1"}},"status":{"containerStatuses":[{"name":"agent","restartCount":5}]}},
		{"metadata":{"labels":{"coxswain.io/loop":"cox-builder-1-t-2-1"}},"status":{"containerStatuses":[{"name":"agent","restartCount":0}]}}]}`)}
	h.task("one", "", "cox-builder-1")
	h.task("two", "", "cox-builder-1")
	h.d.Config.Coxswain.MaxLoops = 2
	h.d.Pass(nil)
	waits := []coxswain.Loop{active("cox-builder-1-t-1-1", "cox-builder-1", "T-1", "AwaitingApproval"),
		active("cox-builder-1-t-2-1", "cox-builder-1", "T-2", "Implementing")}
	if res := h.d.Pass(waits); len(res.Moved) != 0 {
		t.Fatalf("paused a Loop awaiting approval: %+v", res)
	}

	// With no remote Loop running, the pods aren't listed.
	g := setup(t, true)
	g.d.MaxRestarts = 3
	g.task("Add a flag", "", "cox-builder-1")
	g.d.Pass(nil)
	g.d.Pass([]coxswain.Loop{active("cox-builder-1-t-1-1", "cox-builder-1", "T-1", "AwaitingApproval")})
	for _, a := range g.ran {
		if strings.Contains(strings.Join(a, " "), "get pods") {
			t.Fatalf("listed pods with nothing running: %q", a)
		}
	}
}

// C1 (D137): a task a local agent started is carried over when the agent moves to coxswain:
// its first Loop starts from the local branch, pushed as the base, and the goal says so. A task
// whose branch is missing is reported, not dispatched from main.
func TestDispatchCarriesOver(t *testing.T) {
	f := setup(t, true)
	tk := f.task("Login form", "Build it.\n", "builder")
	if _, err := f.d.Tasks.Start("builder", tk.ID, func(t *task.Task) error { t.Branch = "aw/builder/" + t.ID; return nil }); err != nil {
		t.Fatal(err)
	}
	git(t, f.root, "checkout", "-q", "-b", "aw/builder/T-1")
	os.WriteFile(filepath.Join(f.root, "form.go"), []byte("package form\n"), 0o644)
	git(t, f.root, "add", "form.go")
	git(t, f.root, "commit", "-q", "-m", "half a form")
	head := git(t, f.root, "rev-parse", "HEAD")
	git(t, f.root, "checkout", "-q", "main")
	lost := f.task("Signup", "", "builder")
	if _, err := f.d.Tasks.Start("builder", lost.ID, func(t *task.Task) error { t.Branch = "aw/builder/T-2"; return nil }); err != nil {
		t.Fatal(err)
	}

	if res := f.d.Pass(nil); len(res.Dispatched) != 0 {
		t.Fatalf("a local agent's task was dispatched: %+v", res)
	}
	b, _ := f.d.Config.Agent("builder")
	b.Runtime, b.Template = "coxswain", "builder"
	f.d.Config.Coxswain.MaxLoops = 2
	res := f.d.Pass(nil)
	if strings.Join(res.Dispatched, ",") != "T-1 builder-t-1-1" || !strings.Contains(res.Problems["T-2"], "its branch aw/builder/T-2") {
		t.Fatalf("pass: %+v", res)
	}
	if got := git(t, f.bare, "rev-parse", "refs/heads/aw/builder/T-1-base"); got != head {
		t.Fatalf("base %s, local branch %s", got, head)
	}
	m := f.manifest("builder-t-1-1")
	if dig(m, "spec", "workspace", "ref") != "aw/builder/T-1-base" ||
		!strings.Contains(dig(m, "spec", "goal").(string), "started this task on a local harness") {
		t.Fatalf("manifest: %v", m["spec"])
	}
	if st := f.state(tk.ID); st.State != task.InProgress {
		t.Fatalf("state %s", st.State)
	}
	// The next pass sees its Loop and doesn't carry it over again.
	if res := f.d.Pass([]coxswain.Loop{active("builder-t-1-1", "builder", "T-1", "Planning")}); len(res.Dispatched) != 0 {
		t.Fatalf("dispatched again: %+v", res)
	}
}

func (f *fx) count(argv string) (n int) {
	for _, a := range f.ran {
		if strings.Join(a, " ") == argv {
			n++
		}
	}
	return n
}

func lastNote(t *task.Task) string { return t.History[len(t.History)-1].Note }

// F1 (D150): a SandboxFailed Loop is retried in place once, by aw; a second failure blocks the
// task with its class; a round a person started gets its own one retry.
func TestInfraRetryInPlace(t *testing.T) {
	f := setup(t, true)
	f.d.Now = func() time.Time { return f.clk }
	f.task("Add a flag", "", "cox-builder-1")
	f.d.Pass(nil)
	const retry1 = "kubectl-cox --context kc -n aw-cox retry cox-builder-1-t-1-1"
	l := active("cox-builder-1-t-1-1", "cox-builder-1", "T-1", "Failed")
	l.FailedReason, l.FailedMessage, l.FailedAt = "SandboxFailed", "sandbox failed without a phase claim after 3 attempts", f.clk.Add(-time.Minute)
	res := f.d.Pass([]coxswain.Loop{l})
	if strings.Join(res.Retried, ",") != "T-1 cox-builder-1-t-1-1 SandboxFailed" || f.count(retry1) != 1 || len(res.Moved)+len(res.Dispatched) != 0 {
		t.Fatalf("retry: %+v, ran %q", res, f.ran)
	}
	if tk := f.state("T-1"); tk.State != task.InProgress || !strings.HasPrefix(lastNote(tk), "auto-retry") {
		t.Fatalf("task: %s %q", tk.State, lastNote(tk))
	}
	if n := len(f.inbox("orchestrator", "blocked")); n != 0 {
		t.Fatalf("blocked mails: %d", n)
	}
	// coxswain hasn't picked the retry up yet: the same old failure. Wait.
	f.clk = f.clk.Add(time.Minute)
	if res = f.d.Pass([]coxswain.Loop{l}); len(res.Retried)+len(res.Moved) != 0 || f.count(retry1) != 1 {
		t.Fatalf("waiting: %+v", res)
	}
	// An amendment meanwhile doesn't make it a new round.
	if _, err := f.d.Tasks.Amend(task.Human, "T-1", "Also do --y."); err != nil {
		t.Fatal(err)
	}
	// It failed again: blocked, saying so.
	f.clk = f.clk.Add(time.Minute)
	l.FailedAt = f.clk
	f.clk = f.clk.Add(time.Minute)
	if res = f.d.Pass([]coxswain.Loop{l}); strings.Join(res.Moved, ",") != "T-1 blocked" || len(res.Retried) != 0 || f.count(retry1) != 1 {
		t.Fatalf("failed again: %+v", res)
	}
	ms := f.inbox("orchestrator", "blocked")
	if len(ms) != 1 {
		t.Fatalf("blocked mails: %+v", ms)
	}
	for _, want := range []string{"SandboxFailed", "infra", "failed again after aw retried it once", "after 3 attempts", "Unblocking T-1 runs a new round"} {
		if !strings.Contains(ms[0].Body, want) {
			t.Errorf("mail lacks %q:\n%s", want, ms[0].Body)
		}
	}
	// The human unblocks: a new round (D122), which gets its own one retry.
	if _, err := f.d.Tasks.Unblock(task.Human, "T-1"); err != nil {
		t.Fatal(err)
	}
	f.clk = f.clk.Add(time.Minute)
	if res = f.d.Pass([]coxswain.Loop{l}); strings.Join(res.Dispatched, ",") != "T-1 cox-builder-1-t-1-2" {
		t.Fatalf("unblock: %+v", res)
	}
	l2 := active("cox-builder-1-t-1-2", "cox-builder-1", "T-1", "Failed")
	f.clk = f.clk.Add(time.Minute)
	l2.FailedReason, l2.FailedAt = "SandboxFailed", f.clk
	f.clk = f.clk.Add(time.Minute)
	if res = f.d.Pass([]coxswain.Loop{l, l2}); strings.Join(res.Retried, ",") != "T-1 cox-builder-1-t-1-2 SandboxFailed" ||
		f.count("kubectl-cox --context kc -n aw-cox retry cox-builder-1-t-1-2") != 1 {
		t.Fatalf("round 2's retry: %+v", res)
	}
}

// F2 (D150): an infra failure coxswain can't retry in place runs the next round, from a fresh
// base, within max_loops; that round failing too blocks the task.
func TestInfraRetryNewRound(t *testing.T) {
	f := setup(t, true)
	f.d.Now = func() time.Time { return f.clk }
	f.task("Add a flag", "", "cox-builder-1")
	f.d.Pass(nil)
	l1 := active("cox-builder-1-t-1-1", "cox-builder-1", "T-1", "Failed")
	l1.FailedReason, l1.FailedAt = "VerifyInfraFailed", f.clk.Add(-time.Minute)
	busy := active("cox-builder-1-t-9-1", "cox-builder-1", "T-9", "Implementing")
	if res := f.d.Pass([]coxswain.Loop{l1, busy}); len(res.Retried)+len(res.Moved)+len(res.Dispatched) != 0 || f.state("T-1").State != task.InProgress {
		t.Fatalf("a retry waits for max_loops: %+v %s", res, f.state("T-1").State)
	}
	f.clk = f.clk.Add(time.Minute)
	res := f.d.Pass([]coxswain.Loop{l1})
	if strings.Join(res.Retried, ",") != "T-1 cox-builder-1-t-1-2 VerifyInfraFailed" || len(res.Moved) != 0 {
		t.Fatalf("retry: %+v", res)
	}
	if dig(f.manifest("cox-builder-1-t-1-2"), "spec", "workspace", "ref") != "aw/cox-builder-1/T-1-base" {
		t.Fatal("round 2 doesn't start from a base")
	}
	for _, a := range f.ran {
		if len(a) > 5 && a[5] == "retry" {
			t.Fatalf("retried in place: %q", a)
		}
	}
	// Round 2 isn't listed yet: wait.
	f.clk = f.clk.Add(time.Minute)
	if res = f.d.Pass([]coxswain.Loop{l1}); len(res.Retried)+len(res.Moved)+len(res.Dispatched) != 0 {
		t.Fatalf("before round 2 is listed: %+v", res)
	}
	l2 := active("cox-builder-1-t-1-2", "cox-builder-1", "T-1", "Failed")
	l2.FailedReason, l2.FailedAt = "WorkspaceLost", f.clk
	f.clk = f.clk.Add(time.Minute)
	if res = f.d.Pass([]coxswain.Loop{l1, l2}); strings.Join(res.Moved, ",") != "T-1 blocked" || len(res.Retried)+len(res.Dispatched) != 0 {
		t.Fatalf("round 2 failed: %+v", res)
	}
	if ms := f.inbox("orchestrator", "blocked"); len(ms) != 1 || !strings.Contains(ms[0].Body, "WorkspaceLost") || !strings.Contains(ms[0].Body, "retried it once") {
		t.Fatalf("mail: %+v", ms)
	}
}

// F3 (D150): a retry coxswain never picks up blocks the task after loop_stall.
func TestInfraRetryNeverStarts(t *testing.T) {
	f := setup(t, true)
	f.d.Now = func() time.Time { return f.clk }
	f.d.Stall = 30 * time.Minute
	f.task("Add a flag", "", "cox-builder-1")
	f.d.Pass(nil)
	l := active("cox-builder-1-t-1-1", "cox-builder-1", "T-1", "Failed")
	l.FailedReason, l.FailedAt = "SandboxFailed", f.clk.Add(-time.Minute)
	f.d.Pass([]coxswain.Loop{l})
	f.clk = f.clk.Add(29 * time.Minute)
	if res := f.d.Pass([]coxswain.Loop{l}); len(res.Moved) != 0 {
		t.Fatalf("29m: %+v", res)
	}
	f.clk = f.clk.Add(2 * time.Minute)
	if res := f.d.Pass([]coxswain.Loop{l}); strings.Join(res.Moved, ",") != "T-1 blocked" {
		t.Fatalf("31m: %+v", res)
	}
	if ms := f.inbox("orchestrator", "blocked"); len(ms) != 1 || !strings.Contains(ms[0].Body, "hasn't started") {
		t.Fatalf("mail: %+v", ms)
	}
}

// F4 (D150): other classes block at once, with what to do; nothing is retried.
func TestFailedClasses(t *testing.T) {
	for reason, want := range map[string]string{"BudgetExceeded": "budget", "TamperedVerify": "integrity", "PodUnschedulable": "setup", "Weird": "Weird"} {
		f := setup(t, true)
		f.task("Add a flag", "", "cox-builder-1")
		f.d.Pass(nil)
		l := active("cox-builder-1-t-1-1", "cox-builder-1", "T-1", "Failed")
		l.FailedReason, l.FailedAt = reason, f.clk
		res := f.d.Pass([]coxswain.Loop{l})
		if strings.Join(res.Moved, ",") != "T-1 blocked" || len(res.Retried)+len(res.Dispatched) != 0 {
			t.Fatalf("%s: %+v", reason, res)
		}
		ms := f.inbox("orchestrator", "blocked")
		if len(ms) != 1 || !strings.Contains(ms[0].Body, reason) || !strings.Contains(ms[0].Body, want) {
			t.Fatalf("%s mail: %+v", reason, ms)
		}
		if c := coxswain.Classify(reason); c.Hint != "" && !strings.Contains(ms[0].Body, c.Hint) {
			t.Errorf("%s: no hint in %q", reason, ms[0].Body)
		}
	}
}

// F2b (D150): a retry run as a new round takes a max_loops slot in the same pass, so a task
// later in the pass waits for it.
func TestInfraRetryTakesASlot(t *testing.T) {
	f := setup(t, true)
	f.d.Now = func() time.Time { return f.clk }
	f.task("One", "", "cox-builder-1")
	f.d.Pass(nil)
	f.task("Two", "", "cox-builder-1")
	l1 := active("cox-builder-1-t-1-1", "cox-builder-1", "T-1", "Failed")
	l1.FailedReason, l1.FailedAt = "VerifyInfraFailed", f.clk.Add(-time.Minute)
	res := f.d.Pass([]coxswain.Loop{l1})
	if strings.Join(res.Retried, ",") != "T-1 cox-builder-1-t-1-2 VerifyInfraFailed" || len(res.Dispatched) != 0 || f.state("T-2").State != task.Assigned {
		t.Fatalf("T-2 started while T-1's retry held the slot: %+v %s", res, f.state("T-2").State)
	}
}

// D156 test helpers.
func (f *fx) goalOf(name string) string {
	f.t.Helper()
	g, _ := f.manifest(name)["spec"].(map[string]any)
	s, _ := g["goal"].(string)
	return s
}

func (f *fx) unread(box string) []mail.Entry {
	f.t.Helper()
	es, err := f.d.Mail.List(box, true)
	if err != nil {
		f.t.Fatal(err)
	}
	return es
}

func (f *fx) mailTo(from, kind, subject, body, taskID string) {
	f.t.Helper()
	if _, err := f.d.Mail.Send(&mail.Message{From: from, To: []string{"cox-builder-1"}, Kind: kind, Subject: subject,
		Task: taskID, Body: body}); err != nil {
		f.t.Fatal(err)
	}
	f.clk = f.clk.Add(time.Millisecond)
}

// D156 (acceptance 8): unread mail to a remote agent folds into its next Loop's goal after the
// task body, oldest first, excluding the kinds its work takes in, the watcher and other tasks.
// The folded messages are read once the Loop is created.
func TestFoldMail(t *testing.T) {
	f := setup(t, true)
	f.task("Add a flag", "Make --x work.\n", "cox-builder-1")
	f.mailTo("orchestrator", "", "Also cover the error path", "body T-1\n", "T-1")
	f.mailTo("orchestrator", "", "no task context", "body no task\n", "")
	f.mailTo("orchestrator", "task", "T-1 task", "task body\n", "T-1")
	f.mailTo(mail.Watcher, "status", "from watcher", "watcher body\n", "")
	res := f.d.Pass(nil)
	if strings.Join(res.Dispatched, ",") != "T-1 cox-builder-1-t-1-1" || len(res.Problems) != 0 {
		t.Fatalf("pass: %+v", res)
	}
	goal := f.goalOf("cox-builder-1-t-1-1")
	// The task body is first; the two folded messages are after it, oldest first.
	if !strings.Contains(goal, "Make --x work.") || !strings.Contains(goal, "Also cover the error path") || !strings.Contains(goal, "no task context") {
		t.Fatalf("goal lacks folded mail:\n%s", goal)
	}
	if i1, i2, i0 := strings.Index(goal, "Also cover the error path"), strings.Index(goal, "no task context"), strings.Index(goal, "Make --x work."); i0 < 0 || i1 > i2 {
		t.Fatalf("not oldest first:\n%s", goal)
	}
	// The excluded mail (a task, a watcher) is not in the goal.
	if strings.Contains(goal, "task body") || strings.Contains(goal, "watcher body") {
		t.Fatalf("excluded mail folded:\n%s", goal)
	}
	// Only the two folded messages are read; the excluded ones stay unread.
	un := f.unread("cox-builder-1")
	if len(un) != 2 {
		t.Fatalf("want the two excluded messages unread, got %+v", un)
	}
	kinds := map[string]int{}
	for _, e := range un {
		kinds[e.Message.Kind]++
	}
	if kinds["status"] != 1 || kinds["task"] != 1 || len(un) != 2 {
		t.Fatalf("wrong kinds unread: %v", kinds)
	}
	// The folded IDs are remembered for this task.
	raw, err := os.ReadFile(filepath.Join(f.d.Home, "state", "loops", "mail-T-1.json"))
	if err != nil {
		t.Fatalf("no mail-T-1.json: %v", err)
	}
	var ids []string
	if err := json.Unmarshal(raw, &ids); err != nil || len(ids) != 2 {
		t.Fatalf("mail-T-1.json: %q %v", raw, err)
	}
}

// D156 (acceptance 8): a failed create leaves the mail unread and writes no folded-ID file.
func TestFoldMailCreateFails(t *testing.T) {
	f := setup(t, true)
	f.task("Add a flag", "Make --x work.\n", "cox-builder-1")
	f.mailTo("orchestrator", "", "Also cover the error path", "body T-1\n", "T-1")
	f.failCreate = true
	res := f.d.Pass(nil)
	if len(res.Dispatched) != 0 || len(res.Problems) != 1 {
		t.Fatalf("create failed: %+v", res)
	}
	if un := f.unread("cox-builder-1"); len(un) != 1 {
		t.Fatalf("the mail stays unread after a failed create, got %+v", un)
	}
	if _, err := os.Stat(filepath.Join(f.d.Home, "state", "loops", "mail-T-1.json")); !os.IsNotExist(err) {
		t.Fatalf("no mail file written after a failed create: %v", err)
	}
	// The next try folds the mail in.
	f.failCreate = false
	if res = f.d.Pass(nil); strings.Join(res.Dispatched, ",") != "T-1 cox-builder-1-t-1-1" {
		t.Fatalf("after a failed create: %+v", res)
	}
	if un := f.unread("cox-builder-1"); len(un) != 0 {
		t.Fatalf("the mail is read once the Loop is created, got %+v", un)
	}
}

// D156 (acceptance 9): a fresh round repeats round 1's mail and adds new mail; a fork has only
// the new mail.
func TestFoldMailRounds(t *testing.T) {
	f := setup(t, true)
	f.task("Add a flag", "Make --x work.\n", "cox-builder-1")
	f.mailTo("orchestrator", "", "round one note", "r1\n", "T-1")
	f.d.Pass(nil)
	// A fresh round (a retry after a failed Loop, built from the integration branch) repeats
	// round 1's mail and adds new mail.
	f.mailTo("orchestrator", "", "new note", "r2\n", "T-1")
	l1 := active("cox-builder-1-t-1-1", "cox-builder-1", "T-1", "Failed")
	l1.FailedReason = "MaxIterationsExceeded" // not an infra failure, so a new round runs after unblocking
	f.d.Pass([]coxswain.Loop{l1})
	if _, err := f.d.Tasks.Unblock(task.Human, "T-1"); err != nil {
		t.Fatal(err)
	}
	if res := f.d.Pass([]coxswain.Loop{l1}); strings.Join(res.Dispatched, ",") != "T-1 cox-builder-1-t-1-2" {
		t.Fatalf("round 2: %+v", res)
	}
	if g := f.goalOf("cox-builder-1-t-1-2"); !strings.Contains(g, "round one note") || !strings.Contains(g, "new note") {
		t.Fatalf("a fresh round repeats round 1 and adds new:\n%s", g)
	}
	// A fork (changes requested, built on the delivered branch) has only the new mail.
	const br = "aw/cox-builder-1/cox-builder-1-t-1-2-0123abcd"
	l2 := f.deliver("cox-builder-1-t-1-2", "T-1", br)
	f.d.Pass([]coxswain.Loop{l1, l2})
	if _, err := f.d.Mail.Send(&mail.Message{From: "reviewer", To: []string{"cox-builder-1"}, Kind: "changes-requested", Task: "T-1",
		Subject: "T-1: changes", Body: "Rename the flag to --y."}); err != nil {
		t.Fatal(err)
	}
	f.mailTo("orchestrator", "", "fork note", "r3\n", "T-1")
	if res := f.d.Pass([]coxswain.Loop{l1, l2}); strings.Join(res.Dispatched, ",") != "T-1 cox-builder-1-t-1-3" {
		t.Fatalf("fork: %+v", res)
	}
	g := f.goalOf("cox-builder-1-t-1-3")
	if !strings.Contains(g, "fork note") || strings.Contains(g, "round one note") || strings.Contains(g, "new note") {
		t.Fatalf("a fork has only the new mail:\n%s", g)
	}
}

// D156 (acceptance 9): a body is cut at 2 KiB and the whole section at 8 KiB, oldest dropped first.
func TestFoldMailCaps(t *testing.T) {
	f := setup(t, true)
	f.task("Add a flag", "Make --x work.\n", "cox-builder-1")
	// Four big messages: each body is cut at 2 KiB, and with the section cap at 8 KiB only the
	// three newest fit; the oldest is dropped and named.
	for _, n := range []int{0, 1, 2, 3} {
		f.mailTo("orchestrator", "", fmt.Sprintf("big %d", n), strings.Repeat("x", 3000)+"\n", "")
	}
	res := f.d.Pass(nil)
	if strings.Join(res.Dispatched, ",") != "T-1 cox-builder-1-t-1-1" {
		t.Fatalf("pass: %+v", res)
	}
	g := f.goalOf("cox-builder-1-t-1-1")
	if !strings.Contains(g, "1 older messages left out; aw mail has them.") {
		t.Fatalf("no dropped count line:\n%s", g)
	}
	if !strings.Contains(g, "big 3") {
		t.Fatalf("the newest is kept:\n%s", g)
	}
	if strings.Contains(g, "big 0") {
		t.Fatalf("the oldest should be dropped at the section cap:\n%s", g)
	}
	// Three bodies fit at the 8 KiB cap; each is cut at 2 KiB. The task body "Make --x work." and
	// the section header "context" each have one x of their own.
	if c := strings.Count(g, "x"); c != 3*foldMailBodyMax+2 {
		t.Fatalf("want three bodies cut at 2 KiB plus the header and task x (%d), got %d", 3*foldMailBodyMax+2, c)
	}
}

// D156 (acceptance 9): a body cut at 2 KiB is cut on a rune boundary, so renderFolded keeps the
// section valid UTF-8 even when the limit lands inside a multi-byte character.
func TestFoldMailCapsUTF8(t *testing.T) {
	// "€" is 3 bytes, so pad 0, 1, 2 put the 2 KiB cut at every offset inside a character. The
	// check must be on renderFolded directly: round-tripping the section through a JSON manifest
	// would mask a split rune, because encoding/json replaces invalid UTF-8 with U+FFFD.
	mailMsg := &mail.Message{From: "orchestrator", Subject: "multi-byte", Date: time.Unix(1, 0)}
	for _, pad := range []int{0, 1, 2} {
		body := strings.Repeat("a", pad) + strings.Repeat("\u20ac", 1000)
		mailMsg.Body = body
		section, ids := renderFolded([]*mail.Message{mailMsg})
		if !utf8.ValidString(section) {
			t.Fatalf("pad %d: section is not valid UTF-8; the 2 KiB cut split a rune", pad)
		}
		if len(ids) != 1 {
			t.Fatalf("pad %d: want one folded message, got %+v", pad, ids)
		}
		// The body is the block between the "--- … ---" header line and its trailing newline.
		lines := strings.SplitAfter(section, "\n")
		start := -1
		for i, ln := range lines {
			if strings.HasPrefix(ln, "--- ") {
				start = i + 1
				break
			}
		}
		if start < 0 || start >= len(lines) {
			t.Fatalf("pad %d: no body in section:\n%s", pad, section)
		}
		kept := strings.TrimSuffix(lines[start], "\n")
		if len(kept) > foldMailBodyMax || len(kept) < foldMailBodyMax-3 {
			t.Fatalf("pad %d: body cut outside the rune boundary, want in [%d, %d] bytes, got %d",
				pad, foldMailBodyMax-3, foldMailBodyMax, len(kept))
		}
	}
}

// D156 (acceptance 10): closing a task marks its unread mail read and tells each sender once.
func TestFoldMailClosedTask(t *testing.T) {
	f := setup(t, true)
	f.task("Add a flag", "Make --x work.\n", "cox-builder-1")
	f.mailTo("orchestrator", "question", "T-1: is this right?", "q\n", "T-1")
	f.mailTo("orchestrator", "question", "T-1: more?", "q2\n", "T-1")
	f.mailTo("reviewer", "question", "T-1: review question", "q3\n", "T-1")
	// No Loop has been created, so the mail is still unread.
	if _, err := f.d.Tasks.Close(task.Human, "T-1", "done"); err != nil {
		t.Fatal(err)
	}
	res := f.d.Pass(nil)
	if len(res.Problems) != 0 {
		t.Fatalf("pass: %+v", res)
	}
	if un := f.unread("cox-builder-1"); len(un) != 0 {
		t.Fatalf("a closed task's unread mail is read, got %+v", un)
	}
	// One status per sender (the orchestrator and the reviewer), not one per message: the
	// orchestrator sent two messages and is still told only once.
	var or, rv int
	for _, m := range f.inbox("orchestrator", "status") {
		if m.From == mail.Watcher && m.Task == "T-1" {
			or++
		}
	}
	for _, m := range f.inbox("reviewer", "status") {
		if m.From == mail.Watcher && m.Task == "T-1" {
			rv++
		}
	}
	if or != 1 || rv != 1 {
		t.Fatalf("one status per sender even with two messages, got orchestrator=%d reviewer=%d", or, rv)
	}
}

// D196: mail from an agent that has since left the team (pixme's devops, set to 0) can't be
// answered. It used to fail "unknown recipient" every pass and stay unread forever; now it's read
// without the reply, and the other senders are still told.
func TestFoldMailClosedTaskSenderGone(t *testing.T) {
	f := setup(t, true)
	f.task("Add a flag", "Make --x work.\n", "cox-builder-1")
	f.mailTo("devops", "status", "T-1: deployed", "d\n", "T-1")
	f.mailTo("orchestrator", "question", "T-1: is this right?", "q\n", "T-1")
	f.mailTo(mail.Human, "question", "T-1: and this?", "h\n", "T-1") // the human is never gone
	if _, err := f.d.Tasks.Close(task.Human, "T-1", "done"); err != nil {
		t.Fatal(err)
	}
	if res := f.d.Pass(nil); len(res.Problems) != 0 {
		t.Fatalf("pass: %+v", res)
	}
	if un := f.unread("cox-builder-1"); len(un) != 0 {
		t.Fatalf("still unread: %+v", un)
	}
	if n := len(f.inbox("orchestrator", "status")); n != 1 {
		t.Fatalf("the orchestrator told %d times", n)
	}
	if n := len(f.inbox(mail.Human, "status")); n != 1 {
		t.Fatalf("the human told %d times", n)
	}
}

// D159 (auto-loops A1): max_active counts every project's running Loops in the namespaces, and a
// task that would start one more waits, with the reason, until one finishes.
func TestClusterMaxActive(t *testing.T) {
	f := setup(t, true)
	f.d.MaxActive = 1
	other := coxswain.Loop{Name: "builder-2-t-7-1", Namespace: "aw-cox", Phase: "Implementing",
		Labels: map[string]string{ProjectLabel: "pixme"}}
	all := []coxswain.Loop{other}
	var allErr error
	f.d.AllLoops = func() ([]coxswain.Loop, error) { return all, allErr }
	f.task("Add a flag", "", "cox-builder-1")
	res := f.d.Pass(nil)
	if len(res.Dispatched) != 0 || res.Waiting["T-1"] != "1/1 Loops active" || len(f.creates()) != 0 {
		t.Fatalf("another project's Loop holds the only slot: %+v", res)
	}
	if f.state("T-1").State != task.Assigned {
		t.Fatalf("a waiting task stays assigned: %s", f.state("T-1").State)
	}
	allErr = os.ErrPermission
	if res = f.d.Pass(nil); len(res.Dispatched) != 0 || res.Problems["cluster"] == "" || !strings.Contains(res.Waiting["T-1"], "unknown") {
		t.Fatalf("an unknown count starts nothing: %+v", res)
	}
	allErr = nil
	other.Phase = "Paused" // a paused Loop has no sandbox running
	all = []coxswain.Loop{other}
	if res = f.d.Pass(nil); strings.Join(res.Dispatched, ",") != "T-1 cox-builder-1-t-1-1" || len(res.Waiting) != 0 {
		t.Fatalf("a paused Loop doesn't count: %+v", res)
	}
}

// D159: a Loop started earlier in the same pass counts, and aw's own retry of an infrastructure
// failure as a new round waits for a slot like any dispatch.
func TestClusterMaxActiveRetry(t *testing.T) {
	f := setup(t, true)
	f.d.Now = func() time.Time { return f.clk }
	f.d.MaxActive = 1
	var all []coxswain.Loop
	f.d.AllLoops = func() ([]coxswain.Loop, error) { return all, nil }
	f.task("One", "", "cox-builder-1")
	f.d.Pass(nil)
	l1 := active("cox-builder-1-t-1-1", "cox-builder-1", "T-1", "Failed")
	l1.FailedReason, l1.FailedAt = "VerifyInfraFailed", f.clk.Add(-time.Minute)
	other := coxswain.Loop{Name: "builder-2-t-7-1", Namespace: "aw-cox", Phase: "Verifying"}
	all = []coxswain.Loop{l1, other}
	if res := f.d.Pass([]coxswain.Loop{l1}); len(res.Retried) != 0 || res.Waiting["T-1"] != "1/1 Loops active" {
		t.Fatalf("the retry waits for the cluster: %+v", res)
	}
	all = []coxswain.Loop{l1}
	if res := f.d.Pass([]coxswain.Loop{l1}); strings.Join(res.Retried, ",") != "T-1 cox-builder-1-t-1-2 VerifyInfraFailed" {
		t.Fatalf("retry once there's room: %+v", res)
	}
}

// D159: without max_active nothing is listed beyond the project's own Loops.
func TestClusterMaxActiveOff(t *testing.T) {
	f := setup(t, true)
	f.d.AllLoops = func() ([]coxswain.Loop, error) { t.Fatal("listed every Loop with max_active off"); return nil, nil }
	f.task("Add a flag", "", "cox-builder-1")
	if res := f.d.Pass(nil); len(res.Dispatched) != 1 {
		t.Fatalf("pass: %+v", res)
	}
}

// D159: resuming a paused Loop on unblock starts its sandbox again, so it waits for a slot too.
func TestClusterMaxActiveResume(t *testing.T) {
	f := setup(t, true)
	f.d.Now = func() time.Time { return f.clk }
	f.task("Add a flag", "", "cox-builder-1")
	f.d.Pass(nil)
	l := active("cox-builder-1-t-1-1", "cox-builder-1", "T-1", "Paused")
	f.d.Tasks.Block(task.Human, "T-1", "paused")
	f.d.Tasks.Unblock(task.Human, "T-1")
	f.d.MaxActive = 1
	other := coxswain.Loop{Name: "builder-2-t-7-1", Namespace: "aw-cox", Phase: "Planning"}
	all := []coxswain.Loop{l, other}
	f.d.AllLoops = func() ([]coxswain.Loop, error) { return all, nil }
	if res := f.d.Pass([]coxswain.Loop{l}); len(res.Resumed) != 0 || res.Waiting["T-1"] != "1/1 Loops active" {
		t.Fatalf("the resume waits for the cluster: %+v", res)
	}
	all = []coxswain.Loop{l}
	if res := f.d.Pass([]coxswain.Loop{l}); strings.Join(res.Resumed, ",") != "T-1 cox-builder-1-t-1-1" {
		t.Fatalf("resume once there's room: %+v", res)
	}
}

// D164 (auto-loops A2): a Loop starts only while the Loops' endpoint, and the hardware group it
// shares, has a free slot. Local agents (every project's, counted by Model) and every project's
// Loops on the model (Pending, Planning, Implementing) fill it; a Loop started this pass counts.
func TestModelGate(t *testing.T) {
	f := setup(t, true)
	f.d.Config.Coxswain.MaxLoops = 3
	local := 1
	f.d.ModelEndpoint = "vllm"
	f.d.Model = func() *capacity.Ledger {
		l := capacity.New(map[string]int{"vllm": 2, "vllm-pi6": 1},
			map[string]config.Group{"gpus": {Endpoints: []string{"vllm", "vllm-pi6"}, Slots: 1}})
		l.Add("vllm-pi6", local)
		return l
	}
	other := coxswain.Loop{Name: "builder-2-t-7-1", Namespace: "aw-cox", Phase: "Planning"}
	var all []coxswain.Loop
	f.d.AllLoops = func() ([]coxswain.Loop, error) { return all, nil }
	f.task("One", "", "cox-builder-1")
	f.task("Two", "", "cox-builder-1")
	if res := f.d.Pass(nil); len(res.Dispatched) != 0 || res.Waiting["T-1"] != "gpus is full (1 of 1 slots busy)" {
		t.Fatalf("a busy local agent fills the group: %+v", res)
	}
	local, all = 0, []coxswain.Loop{other}
	if res := f.d.Pass(nil); len(res.Dispatched) != 0 || res.Waiting["T-2"] != "gpus is full (1 of 1 slots busy, 1 by Loops)" {
		t.Fatalf("another project's planning Loop fills it: %+v", res)
	}
	other.Phase = "Verifying"
	all = []coxswain.Loop{other}
	res := f.d.Pass(nil)
	if strings.Join(res.Dispatched, ",") != "T-1 cox-builder-1-t-1-1" || res.Waiting["T-2"] != "gpus is full (1 of 1 slots busy, 1 by Loops)" {
		t.Fatalf("one slot, one start, and the start counts: %+v", res)
	}
}

// D164: no Model, no model gate, and nothing listed for it.
func TestModelGateOff(t *testing.T) {
	f := setup(t, true)
	f.d.ModelEndpoint = "vllm"
	f.d.AllLoops = func() ([]coxswain.Loop, error) { t.Fatal("listed with no gate on"); return nil, nil }
	f.task("One", "", "cox-builder-1")
	if res := f.d.Pass(nil); len(res.Dispatched) != 1 {
		t.Fatalf("pass: %+v", res)
	}
}

// D165 (auto-loops A2): when gates leave room for fewer Loops than tasks wait, the queue goes by
// priority, then the oldest assignment, not by task ID.
func TestQueueOrder(t *testing.T) {
	f := setup(t, true)
	f.d.MaxActive = 1
	f.d.Config.Coxswain.MaxLoops = 5
	f.d.AllLoops = func() ([]coxswain.Loop, error) { return nil, nil }
	for _, title := range []string{"Old normal", "Low", "New normal", "Urgent"} {
		if _, err := f.d.Tasks.New(task.Human, task.Task{Title: title}); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"T-3", "T-1", "T-2", "T-4"} { // T-3 assigned before T-1
		if _, err := f.d.Tasks.Assign(task.Human, id, "cox-builder-1", "reviewer"); err != nil {
			t.Fatal(err)
		}
	}
	setPri := func(id, p string) {
		if _, err := f.d.Tasks.SetPriority(task.Human, id, p); err != nil {
			t.Fatal(err)
		}
	}
	setPri("T-2", task.Low)
	setPri("T-4", task.Urgent)
	if res := f.d.Pass(nil); strings.Join(res.Dispatched, ",") != "T-4 cox-builder-1-t-4-1" {
		t.Fatalf("urgent first: %+v", res)
	}
	// AllLoops lists none, so each pass has room for one more.
	if res := f.d.Pass(nil); strings.Join(res.Dispatched, ",") != "T-3 cox-builder-1-t-3-1" {
		t.Fatalf("then the oldest assignment: %+v", res)
	}
	if res := f.d.Pass(nil); strings.Join(res.Dispatched, ",") != "T-1 cox-builder-1-t-1-1" {
		t.Fatalf("then the next oldest normal: %+v", res)
	}
	if res := f.d.Pass(nil); strings.Join(res.Dispatched, ",") != "T-2 cox-builder-1-t-2-1" {
		t.Fatalf("low last: %+v", res)
	}
}

// D166 (auto-loops A2): once today's Loop tokens reach tokens_per_day, nothing starts; the task
// waits with the count, and the problem (one stable text, so it's mailed once) says why.
func TestBudgetGate(t *testing.T) {
	f := setup(t, true)
	f.d.TokensPerDay = 50_000_000
	spent, spentErr := int64(50_100_000), error(nil)
	f.d.Spent = func([]coxswain.Loop) (int64, error) { return spent, spentErr }
	f.d.AllLoops = func() ([]coxswain.Loop, error) { return nil, nil }
	f.task("One", "", "cox-builder-1")
	res := f.d.Pass(nil)
	if len(res.Dispatched) != 0 || res.Waiting["T-1"] != "budget 50.1M/50.0M tokens today" ||
		!strings.Contains(res.Problems["budget"], "tokens_per_day") {
		t.Fatalf("over budget: %+v", res)
	}
	first := res.Problems["budget"]
	spent = 50_200_000
	if res = f.d.Pass(nil); res.Problems["budget"] != first {
		t.Fatalf("the problem text is stable while the count grows: %q", res.Problems["budget"])
	}
	spentErr = os.ErrPermission
	if res = f.d.Pass(nil); len(res.Dispatched) != 0 || !strings.Contains(res.Waiting["T-1"], "budget unknown") {
		t.Fatalf("an unknown spend starts nothing: %+v", res)
	}
	spent, spentErr = 49_000_000, nil
	if res = f.d.Pass(nil); len(res.Dispatched) != 1 || res.Problems["budget"] != "" {
		t.Fatalf("under budget: %+v", res)
	}
}

// D168 (auto-loops A2): with the shared limits on, a project that could start a Loop waits while
// another project, waiting too, started its last Loop earlier; it records its own turn each pass.
func TestFairTurns(t *testing.T) {
	f := setup(t, true)
	f.d.MaxActive = 3
	f.d.AllLoops = func() ([]coxswain.Loop, error) { return nil, nil }
	tr := &capacity.Turns{Path: filepath.Join(t.TempDir(), "turns.json"), Now: func() time.Time { return f.clk }}
	f.d.Turns = tr
	f.d.Now = func() time.Time { return f.clk }
	mine := active("cox-builder-1-t-9-1", "cox-builder-1", "T-9", "Succeeded")
	mine.Created = f.clk.Add(-time.Minute)
	tr.Record("pixme", true, f.clk.Add(-time.Hour))
	f.task("One", "", "cox-builder-1")
	if res := f.d.Pass([]coxswain.Loop{mine}); len(res.Dispatched) != 0 || res.Waiting["T-1"] != "after pixme, whose last Loop started earlier" {
		t.Fatalf("pixme waits and started earlier, so it goes first: %+v", res)
	}
	if ahead, _ := tr.Ahead("pixme", time.Time{}); len(ahead) != 0 {
		t.Fatalf("acme is behind pixme: %v", ahead)
	}
	// pixme starts a Loop (now newer than acme's): acme's turn.
	tr.Record("pixme", true, f.clk.Add(-time.Second))
	if res := f.d.Pass([]coxswain.Loop{mine}); len(res.Dispatched) != 1 {
		t.Fatalf("acme's turn: %+v", res)
	}
	if ahead, _ := tr.Ahead("acme", time.Time{}); strings.Join(ahead, ",") != "pixme" {
		t.Fatalf("acme's start this pass was recorded, so pixme is next: %v", ahead)
	}
	// Nothing left waiting: acme records that, and holds nobody back.
	f.d.Pass([]coxswain.Loop{mine})
	tr.Record("pixme", true, f.clk.Add(time.Hour))
	if ahead, _ := tr.Ahead("pixme", time.Time{}); len(ahead) != 0 {
		t.Fatalf("acme isn't waiting: %v", ahead)
	}
}

// D172 (auto-loops A6): a Loop that ran out of steps runs the next round with maxSteps doubled,
// once per task; the same failure again blocks the task to the orchestrator to split.
func TestMaxStepsBump(t *testing.T) {
	f := setup(t, true)
	f.d.Now = func() time.Time { return f.clk }
	f.task("Add a flag", "", "cox-builder-1")
	f.d.Pass(nil)
	if dig(f.manifest("cox-builder-1-t-1-1"), "spec", "loop", "maxSteps") != nil {
		t.Fatal("round 1 keeps the template's steps")
	}
	l1 := active("cox-builder-1-t-1-1", "cox-builder-1", "T-1", "Failed")
	l1.FailedReason, l1.FailedMessage, l1.FailedAt = "PhaseBlocked", "implement: maxSteps reached without a final answer (3 of 3)", f.clk
	busy := active("cox-builder-1-t-9-1", "cox-builder-1", "T-9", "Implementing")
	if res := f.d.Pass([]coxswain.Loop{l1, busy}); len(res.Retried)+len(res.Moved) != 0 {
		t.Fatalf("the bump waits for max_loops: %+v", res)
	}
	f.clk = f.clk.Add(time.Minute)
	res := f.d.Pass([]coxswain.Loop{l1})
	if strings.Join(res.Retried, ",") != "T-1 cox-builder-1-t-1-2 maxSteps 50" || len(res.Moved) != 0 {
		t.Fatalf("bump: %+v", res)
	}
	if got := dig(f.manifest("cox-builder-1-t-1-2"), "spec", "loop", "maxSteps"); got != float64(50) {
		t.Fatalf("round 2 maxSteps = %v, want 50 (the runner's 25, doubled)", got)
	}
	l2 := active("cox-builder-1-t-1-2", "cox-builder-1", "T-1", "Failed")
	l2.FailedReason, l2.FailedMessage, l2.FailedAt = "PhaseBlocked", "implement: maxSteps reached without a final answer", f.clk
	f.clk = f.clk.Add(time.Minute)
	if res = f.d.Pass([]coxswain.Loop{l1, l2}); strings.Join(res.Moved, ",") != "T-1 blocked" || len(res.Retried)+len(res.Dispatched) != 0 {
		t.Fatalf("second time: %+v", res)
	}
	if ms := f.inbox("orchestrator", "blocked"); len(ms) != 1 || !strings.Contains(ms[0].Body, "too big for one Loop") || !strings.Contains(ms[0].Body, "Split it into smaller tasks") {
		t.Fatalf("mail: %d %q", len(ms), ms[0].Body)
	}
}

// D172: another PhaseBlocked (not out of steps) isn't bumped, and the template's own maxSteps is
// what's doubled.
func TestMaxStepsBumpOnlySteps(t *testing.T) {
	f := setup(t, true)
	tpl := filepath.Join(f.d.Home, "loops", "builder.yaml")
	raw, _ := os.ReadFile(tpl)
	os.WriteFile(tpl, []byte(strings.Replace(string(raw), "spec:\n", "spec:\n  loop:\n    maxSteps: 120\n", 1)), 0o644)
	f.d.Now = func() time.Time { return f.clk }
	f.task("One", "", "cox-builder-1")
	f.d.Pass(nil)
	l1 := active("cox-builder-1-t-1-1", "cox-builder-1", "T-1", "Failed")
	l1.FailedReason, l1.FailedMessage, l1.FailedAt = "PhaseBlocked", "implement: blocked: needs a credential", f.clk
	if res := f.d.Pass([]coxswain.Loop{l1}); strings.Join(res.Moved, ",") != "T-1 blocked" {
		t.Fatalf("not a steps failure: %+v", res)
	}
	f.task("Two", "", "cox-builder-1")
	f.d.Pass(nil)
	l2 := active("cox-builder-1-t-2-1", "cox-builder-1", "T-2", "Failed")
	l2.FailedReason, l2.Blocked, l2.FailedAt = "PhaseBlocked", "maxSteps reached without a final answer", f.clk
	f.d.Pass([]coxswain.Loop{l1, l2})
	if got := dig(f.manifest("cox-builder-1-t-2-2"), "spec", "loop", "maxSteps"); got != float64(240) {
		t.Fatalf("doubled from the template: %v", got)
	}
}

// D173 (auto-loops A4): merging by rules, a delivered task with no reviewer goes to the project's
// reviewer; without auto mode it's a problem, as before.
func TestDeliveredDefaultReviewer(t *testing.T) {
	for _, auto := range []bool{false, true} {
		f := setup(t, true)
		if auto {
			f.d.Config.Auto.Merge = "rules"
		}
		k, _ := f.d.Tasks.New(task.Human, task.Task{Title: "Add a flag"})
		if _, err := f.d.Tasks.Assign(task.Human, k.ID, "cox-builder-1", ""); err != nil {
			t.Fatal(err)
		}
		f.d.Pass(nil)
		l := f.deliver("cox-builder-1-t-1-1", "T-1", "aw/cox-builder-1/cox-builder-1-t-1-1-0123abcd")
		res := f.d.Pass([]coxswain.Loop{l})
		if !auto {
			if !strings.Contains(res.Problems["T-1"], "no reviewer") {
				t.Fatalf("without auto mode: %+v", res)
			}
			continue
		}
		if strings.Join(res.Moved, ",") != "T-1 review-request" || len(f.inbox("reviewer", "review-request")) != 1 {
			t.Fatalf("to the project's reviewer: %+v", res)
		}
	}
}

// D174 (auto-loops A5): merging by rules, an approved remote task whose current Loop delivered
// the approved branch is merged through Merge; one whose Loop didn't deliver that branch isn't.
// Merge's answers become a move, a wait or a problem.
func TestAutoMergeDispatch(t *testing.T) {
	f := setup(t, true)
	f.d.Config.Auto.Merge = "rules"
	var asked []string
	answer := MergeResult{Merged: "abc123"}
	f.d.Merge = func(t *task.Task) MergeResult { asked = append(asked, t.ID); return answer }
	f.task("Add a flag", "", "cox-builder-1")
	f.d.Pass(nil)
	const br = "aw/cox-builder-1/cox-builder-1-t-1-1-0123abcd"
	l := f.deliver("cox-builder-1-t-1-1", "T-1", br)
	f.d.Pass([]coxswain.Loop{l})
	if err := f.d.Tasks.OnMail("reviewer", "T-1", "approved", "", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	stale := l
	stale.Branch = "aw/cox-builder-1/an-earlier-round"
	if res := f.d.Pass([]coxswain.Loop{stale}); len(asked) != 0 || len(res.Moved) != 0 {
		t.Fatalf("a Loop that didn't deliver the approved branch isn't merged: %v %+v", asked, res)
	}
	res := f.d.Pass([]coxswain.Loop{l})
	if strings.Join(asked, ",") != "T-1" || strings.Join(res.Moved, ",") != "T-1 merged abc123" {
		t.Fatalf("merged: %v %+v", asked, res)
	}
	answer = MergeResult{Wait: "the main checkout has uncommitted changes"}
	if res = f.d.Pass([]coxswain.Loop{l}); res.Waiting["T-1"] != "the main checkout has uncommitted changes" {
		t.Fatalf("wait: %+v", res)
	}
	answer = MergeResult{Refused: "it touches .github/workflows/ci.yml (protected: .github/**)"}
	if res = f.d.Pass([]coxswain.Loop{l}); !strings.Contains(res.Problems["merge T-1"], ".github") {
		t.Fatalf("refused: %+v", res)
	}
	answer = MergeResult{Reverted: "T-2"} // D175
	if res = f.d.Pass([]coxswain.Loop{l}); strings.Join(res.Moved, ",") != "T-1 reverted, T-2 filed" {
		t.Fatalf("reverted: %+v", res)
	}
	f.d.Config.Auto.Merge = "human"
	asked = nil
	if f.d.Pass([]coxswain.Loop{l}); len(asked) != 0 {
		t.Fatal("merge = human: the dispatcher doesn't merge")
	}
}

// D178: a Paused Loop whose task is over or gone, or that a later round replaced, is deleted
// once it's loop_retention old, like a finished one (pixme's builder-2-t-11-1 sat Paused 46h
// after T-11 closed). An open task's latest paused round stays: it may be resumed.
func TestCleanupPausedLoops(t *testing.T) {
	f := setup(t, true)
	f.d.Keep = 24 * time.Hour
	f.d.Now = func() time.Time { return f.clk }
	f.task("open", "", "cox-builder-1")   // T-1
	f.task("closed", "", "cox-builder-1") // T-2
	if _, err := f.d.Tasks.Close(task.Human, "T-2", "done with"); err != nil {
		t.Fatal(err)
	}
	day := 25 * time.Hour
	loops := []coxswain.Loop{
		f.mine("cox-builder-1-t-1-1", "T-1", "Paused", day),         // replaced by round 2: goes
		f.mine("cox-builder-1-t-1-2", "T-1", "Paused", day),         // T-1's latest round: kept
		f.mine("cox-builder-1-t-2-1", "T-2", "Paused", day),         // T-2 is closed: goes
		f.mine("cox-builder-1-t-9-1", "T-9", "Paused", 2*time.Hour), // young: kept
	}
	res := f.d.Pass(loops)
	if want := "cox-builder-1-t-1-1,cox-builder-1-t-2-1"; strings.Join(res.Deleted, ",") != want {
		t.Fatalf("deleted %q, want %q (problems %v)", res.Deleted, want, res.Problems)
	}
	// aw loop purge --all takes open tasks' latest finished rounds, but not a paused one.
	got, err := f.d.Purge([]coxswain.Loop{f.mine("cox-builder-1-t-1-3", "T-1", "Paused", day)}, true, true)
	if err != nil || len(got.Loops) != 0 {
		t.Fatalf("purge --all: %+v %v", got, err)
	}
}

// reviewTeam has no local reviewer: cox-reviewer reviews in Loops (D179).
const reviewTeam = "[settings]\nproject = \"acme\"\n[team]\norchestrator = 1\n" +
	"[[agent]]\nname = \"cox-builder-1\"\npersona = \"builder\"\nruntime = \"coxswain\"\n" +
	"[[agent]]\nname = \"cox-reviewer\"\npersona = \"reviewer\"\nruntime = \"coxswain\"\n" +
	"[coxswain]\ncontext = \"kc\"\nnamespaces = [\"aw-cox\"]\nrepo = \"https://github.com/o/r.git\"\ngit_remote = \"cox\"\ngit_secret = \"git-cred\"\nreview_loops = true\n"

func reviewFx(t *testing.T, reviewer ...string) *fx {
	f := setupWith(t, reviewTeam, true)
	os.WriteFile(filepath.Join(f.d.Home, "loops", "reviewer.yaml"),
		[]byte(strings.NewReplacer("mode: Auto", "mode: Manual", "mode: None", "mode: PullRequest").Replace(template)), 0o644)
	if _, err := f.d.Tasks.New(task.Human, task.Task{Title: "Add a flag", Body: "Make --x work.\n\n```checks\ngo test ./...\n```\n"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.d.Tasks.Assign(task.Human, "T-1", "cox-builder-1", strings.Join(reviewer, "")); err != nil {
		t.Fatal(err)
	}
	return f
}

func verdict(l coxswain.Loop, out string) coxswain.Loop {
	l.Phase, l.CheckOutputs = "Succeeded", []string{out}
	return l
}

// D179: with review_loops, a delivered task is reviewed by a read-only Loop of the remote
// reviewer on the delivered branch. Its verdict, printed by its one check, becomes the
// reviewer's approved or changes-requested; changes-requested forks the build's next round with
// the findings; a new round's branch gets a new review.
func TestReviewLoop(t *testing.T) {
	f := reviewFx(t)
	f.d.Pass(nil)
	const br = "aw/cox-builder-1/cox-builder-1-t-1-1-0123abcd"
	b1 := f.deliver("cox-builder-1-t-1-1", "T-1", br)
	if res := f.d.Pass([]coxswain.Loop{b1}); strings.Join(res.Moved, ",") != "T-1 review-request" {
		t.Fatalf("delivered: %+v", res)
	}
	res := f.d.Pass([]coxswain.Loop{b1})
	if strings.Join(res.Dispatched, ",") != "T-1 cox-reviewer-t-1-1 review" || len(res.Problems) != 0 {
		t.Fatalf("review Loop: %+v", res)
	}
	m := f.manifest("cox-reviewer-t-1-1")
	goal, _ := dig(m, "spec", "goal").(string)
	checks, _ := json.Marshal(dig(m, "spec", "verify", "acceptanceChecks"))
	if dig(m, "spec", "delivery", "mode") != "None" || dig(m, "spec", "approval", "mode") != "Auto" || dig(m, "spec", "workspace", "ref") != br ||
		dig(m, "metadata", "labels", coxswain.AgentLabel) != "cox-reviewer" || !strings.HasPrefix(string(checks), `["cat .aw-verdict.json \u0026\u0026 echo \u0026\u0026 grep`) ||
		!strings.Contains(goal, "Make --x work.") || !strings.Contains(goal, "git diff origin/main...HEAD") || !strings.Contains(goal, "to the file .aw-verdict.json in") {
		t.Fatalf("manifest: %s\n%s", checks, goal)
	}
	r1 := active("cox-reviewer-t-1-1", "cox-reviewer", "T-1", "Implementing")
	r1.Ref = br
	f.d.Config.Coxswain.MaxLoops = 2 // so only the running review keeps a second one from starting
	if res := f.d.Pass([]coxswain.Loop{b1, r1}); len(res.Dispatched)+len(res.Moved) != 0 {
		t.Fatalf("while it reviews: %+v", res)
	}
	f.d.Config.Coxswain.MaxLoops = 1
	r1 = verdict(r1, `{"verdict":"changes-requested","summary":"One bug.","findings":[{"severity":"P1","file":"a.go","line":3,"text":"nil deref"}]}`+"\n")
	if res := f.d.Pass([]coxswain.Loop{b1, r1}); strings.Join(res.Moved, ",") != "T-1 changes-requested" {
		t.Fatalf("verdict: %+v", res)
	}
	if ms := f.inbox("cox-builder-1", "changes-requested"); len(ms) != 1 || ms[0].From != "cox-reviewer" || !strings.Contains(ms[0].Body, "P1 a.go:3 nil deref") {
		t.Fatalf("mail: %+v", ms)
	}
	if res := f.d.Pass([]coxswain.Loop{b1, r1}); strings.Join(res.Dispatched, ",") != "T-1 cox-builder-1-t-1-2" {
		t.Fatalf("next build round: %+v", res)
	}
	if goal, _ := dig(f.manifest("cox-builder-1-t-1-2"), "spec", "goal").(string); !strings.Contains(goal, "nil deref") {
		t.Fatalf("the findings reach the build: %s", goal)
	}
	const br2 = "aw/cox-builder-1/cox-builder-1-t-1-2-4567cdef"
	b2 := f.deliver("cox-builder-1-t-1-2", "T-1", br2)
	f.d.Pass([]coxswain.Loop{b2, r1})
	if res := f.d.Pass([]coxswain.Loop{b2, r1}); strings.Join(res.Dispatched, ",") != "T-1 cox-reviewer-t-1-2 review" {
		t.Fatalf("a new branch, a new review: %+v", res)
	}
	r2 := active("cox-reviewer-t-1-2", "cox-reviewer", "T-1", "Succeeded")
	r2.Ref = br2
	r2 = verdict(r2, "notes...\n{\"verdict\": \"approved\", \"summary\": \"Good.\"}\n")
	if res := f.d.Pass([]coxswain.Loop{b2, r1, r2}); strings.Join(res.Moved, ",") != "T-1 approved" || f.state("T-1").State != task.Approved {
		t.Fatalf("approved: %+v %s", res, f.state("T-1").State)
	}
	if n := len(f.unread("cox-reviewer")); n != 0 {
		t.Fatalf("the reviewer's review-requests are read once reviewed: %d unread", n)
	}
}

// D179: a review Loop that fails, or ends with no verdict, is re-run once for the branch; a
// second one blocks the task to the managers.
func TestReviewLoopNoVerdict(t *testing.T) {
	f := reviewFx(t)
	f.d.Pass(nil)
	const br = "aw/cox-builder-1/cox-builder-1-t-1-1-0123abcd"
	b1 := f.deliver("cox-builder-1-t-1-1", "T-1", br)
	f.d.Pass([]coxswain.Loop{b1})
	f.d.Pass([]coxswain.Loop{b1})
	r1 := active("cox-reviewer-t-1-1", "cox-reviewer", "T-1", "Failed")
	r1.Ref, r1.FailedReason = br, "PhaseBlocked"
	if res := f.d.Pass([]coxswain.Loop{b1, r1}); strings.Join(res.Dispatched, ",") != "T-1 cox-reviewer-t-1-2 review" {
		t.Fatalf("re-run: %+v", res)
	}
	r2 := verdict(active("cox-reviewer-t-1-2", "cox-reviewer", "T-1", ""), "I looked and it seems fine\n")
	r2.Ref = br
	res := f.d.Pass([]coxswain.Loop{b1, r1, r2})
	if strings.Join(res.Moved, ",") != "T-1 blocked" || f.state("T-1").State != task.Blocked {
		t.Fatalf("blocked: %+v", res)
	}
	if ms := f.inbox("orchestrator", "blocked"); len(ms) != 1 || !strings.Contains(ms[0].Body, "no verdict") {
		t.Fatalf("mail: %+v", ms)
	}
	// D186: unblocking reviews it again, as the mail says: Loops before the unblock don't count.
	if _, err := f.d.Tasks.Unblock("human", "T-1"); err != nil {
		t.Fatal(err)
	}
	h := f.state("T-1").History
	at := h[len(h)-1].At // the unblock
	r1.Created, r2.Created = at.Add(-time.Hour), at.Add(-time.Minute)
	if res := f.d.Pass([]coxswain.Loop{b1, r1, r2}); strings.Join(res.Dispatched, ",") != "T-1 cox-reviewer-t-1-3 review" {
		t.Fatalf("after unblock: %+v %s", res, f.state("T-1").State)
	}
	r3 := verdict(active("cox-reviewer-t-1-3", "cox-reviewer", "T-1", ""), "{\"verdict\": \"approved\"}\n")
	r3.Ref, r3.Created = br, at.Add(time.Second)
	if f.d.Pass([]coxswain.Loop{b1, r1, r2, r3}); f.state("T-1").State != task.Approved {
		t.Fatalf("approved after unblock: %s", f.state("T-1").State)
	}
}

// D209 (lesson L-3): a review Loop that fails exactly as the reviewer's last one did, on any task,
// isn't re-run: the task is blocked at once, to the managers and the human.
func TestReviewLoopSameFailure(t *testing.T) {
	const br = "aw/cox-builder-1/cox-builder-1-t-1-1-0123abcd"
	at := time.Date(2020, 1, 1, 14, 0, 0, 0, time.UTC) // before the fixture's clock
	failed := func(name, id, ref string, created time.Time, hash string) coxswain.Loop {
		l := active(name, "cox-reviewer", id, "Failed")
		l.Ref, l.Created, l.FailedReason, l.FailedMessage = ref, created, "Stalled", "3 consecutive identical verify failures"
		l.LastFailure = coxswain.CheckFailure{Check: "check-0", Hash: hash, Iteration: 3, Job: name + "-verify-3"}
		return l
	}
	start := func(t *testing.T) (*fx, coxswain.Loop) {
		f := reviewFx(t)
		f.d.Pass(nil)
		b1 := f.deliver("cox-builder-1-t-1-1", "T-1", br)
		f.d.Pass([]coxswain.Loop{b1})
		f.d.Pass([]coxswain.Loop{b1})
		return f, b1
	}
	r1 := failed("cox-reviewer-t-1-1", "T-1", br, at, "d915")
	other := failed("cox-reviewer-t-9-1", "T-9", "aw/x", at.Add(-time.Hour), "d915")

	t.Run("as another task's", func(t *testing.T) {
		f, b1 := start(t)
		res := f.d.Pass([]coxswain.Loop{b1, r1, other})
		if strings.Join(res.Moved, ",") != "T-1 blocked" || len(res.Dispatched) != 0 || f.state("T-1").State != task.Blocked {
			t.Fatalf("%+v %s", res, f.state("T-1").State)
		}
		for _, who := range []string{"orchestrator", mail.Human} {
			ms := f.inbox(who, "blocked")
			if len(ms) != 1 {
				t.Fatalf("%s: %+v", who, ms)
			}
			for _, want := range []string{"cox-reviewer-t-1-1", "cox-reviewer-t-9-1", "check-0", "Stalled", "logs job/cox-reviewer-t-1-1-verify-3 --all-containers --ignore-errors"} {
				if !strings.Contains(ms[0].Body, want) {
					t.Errorf("%s's mail lacks %q:\n%s", who, want, ms[0].Body)
				}
			}
		}
		// Unblocked (say it's fixed), it's reviewed again; failing the same way again blocks at once.
		if _, err := f.d.Tasks.Unblock("human", "T-1"); err != nil {
			t.Fatal(err)
		}
		h := f.state("T-1").History
		r2 := failed("cox-reviewer-t-1-2", "T-1", br, h[len(h)-1].At.Add(time.Second), "d915")
		if res := f.d.Pass([]coxswain.Loop{b1, r1, other}); strings.Join(res.Dispatched, ",") != "T-1 cox-reviewer-t-1-2 review" {
			t.Fatalf("after unblock: %+v", res)
		}
		if res := f.d.Pass([]coxswain.Loop{b1, r1, other, r2}); strings.Join(res.Moved, ",") != "T-1 blocked" {
			t.Fatalf("the same again: %+v", res)
		}
	})
	t.Run("twice on one task tells the human", func(t *testing.T) {
		f, b1 := start(t)
		if res := f.d.Pass([]coxswain.Loop{b1, r1}); strings.Join(res.Dispatched, ",") != "T-1 cox-reviewer-t-1-2 review" {
			t.Fatalf("a first failure is re-run: %+v", res)
		}
		r2 := failed("cox-reviewer-t-1-2", "T-1", br, at.Add(time.Hour), "d915")
		if res := f.d.Pass([]coxswain.Loop{b1, r1, r2}); strings.Join(res.Moved, ",") != "T-1 blocked" || len(f.inbox(mail.Human, "blocked")) != 1 {
			t.Fatalf("%+v", res)
		}
	})
	good := verdict(active("cox-reviewer-t-8-1", "cox-reviewer", "T-8", ""), "{\"verdict\": \"approved\"}\n")
	good.Created = at.Add(-time.Minute)
	mine := active("cox-builder-1-t-9-1", "cox-builder-1", "T-9", "Failed")
	mine.Created, mine.FailedReason, mine.LastFailure = other.Created, other.FailedReason, other.LastFailure
	reason, check, iter, later := other, other, other, other
	reason.FailedReason = "MaxIterationsExceeded"
	check.LastFailure.Check = "check-1"
	iter.LastFailure.Iteration = 2
	later.Created = at.Add(time.Minute)
	for name, prev := range map[string][]coxswain.Loop{
		"another output":            {failed("cox-reviewer-t-9-1", "T-9", "aw/x", at.Add(-time.Hour), "ffff")},
		"another check":             {check},
		"another iteration":         {iter},
		"another reason":            {reason},
		"one that worked between":   {other, good},
		"another agent's":           {mine},
		"one that started after it": {later},
	} {
		t.Run(name, func(t *testing.T) {
			f, b1 := start(t)
			if res := f.d.Pass(append([]coxswain.Loop{b1, r1}, prev...)); strings.Join(res.Dispatched, ",") != "T-1 cox-reviewer-t-1-2 review" {
				t.Fatalf("not re-run: %+v", res)
			}
		})
	}
	t.Run("nothing recorded", func(t *testing.T) {
		f, b1 := start(t)
		a, b := r1, other
		a.LastFailure, b.LastFailure = coxswain.CheckFailure{}, coxswain.CheckFailure{}
		if res := f.d.Pass([]coxswain.Loop{b1, a, b}); strings.Join(res.Dispatched, ",") != "T-1 cox-reviewer-t-1-2 review" {
			t.Fatalf("not re-run: %+v", res)
		}
	})
}

// D179: a review Loop waits for the cluster's limits like any Loop, and none starts without
// review_loops.
func TestReviewLoopGated(t *testing.T) {
	f := reviewFx(t, "cox-reviewer")
	f.d.Pass(nil)
	b1 := f.deliver("cox-builder-1-t-1-1", "T-1", "aw/cox-builder-1/cox-builder-1-t-1-1-0123abcd")
	f.d.Pass([]coxswain.Loop{b1})
	f.d.MaxActive = 1
	other := active("theirs", "x", "T-9", "Implementing")
	f.d.AllLoops = func() ([]coxswain.Loop, error) { return []coxswain.Loop{b1, other}, nil }
	if res := f.d.Pass([]coxswain.Loop{b1}); len(res.Dispatched) != 0 || res.Waiting["T-1"] != "1/1 Loops active" {
		t.Fatalf("max_active: %+v", res)
	}
	f.d.MaxActive, f.d.AllLoops = 0, nil
	f.d.Config.Coxswain.ReviewLoops = false
	if res := f.d.Pass([]coxswain.Loop{b1}); len(res.Dispatched) != 0 {
		t.Fatalf("without review_loops: %+v", res)
	}
}

// D179: the verdict is the last JSON object with a known verdict; other JSON isn't one.
func TestParseVerdict(t *testing.T) {
	if _, ok := parseVerdict([]string{`{"findings": []}`, `{"verdict": "maybe"}`}); ok {
		t.Fatal("no known verdict")
	}
	v, ok := parseVerdict([]string{"text {\"verdict\": \"Approved\", \"findings\": [{\"severity\": \"P3\"}]} more\nAW-VERDICT changes-requested\n"})
	if !ok || v.Verdict != "approved" || len(v.Findings) != 1 {
		t.Fatalf("the whole JSON wins: %+v %v", v, ok)
	}
	// D185: coxswain kept only the tail, so the JSON lost its "verdict"; the last line has it.
	cut := "# TRUNCATED:60 showing the last 60 bytes of output\nly.\", \"findings\": [{\"severity\": \"P1\", \"text\": \"nil map\"}]}\n\nAW-VERDICT changes-requested\n"
	v, ok = parseVerdict([]string{cut})
	if !ok || v.Verdict != "changes-requested" || !strings.Contains(v.Summary, "nil map") || !strings.Contains(v.Summary, "cut short") ||
		strings.Contains(v.Summary, "TRUNCATED") || strings.Contains(v.Summary, "AW-VERDICT") {
		t.Fatalf("cut short: %+v %v", v, ok)
	}
	if _, ok := parseVerdict([]string{"…}\nAW-VERDICT maybe\n"}); ok {
		t.Fatal("an unknown verdict on the last line")
	}
}

// D185: the review check really prints the verdict last, and fails with no verdict file.
func TestVerdictCheck(t *testing.T) {
	dir := t.TempDir()
	run := func() (string, error) {
		c := exec.Command("sh", "-c", verdictCheck)
		c.Dir = dir
		out, err := c.CombinedOutput()
		return string(out), err
	}
	if _, err := run(); err == nil {
		t.Fatal("passed with no verdict file")
	}
	os.WriteFile(filepath.Join(dir, verdictFile), []byte(`{"verdict" : "changes-requested", "summary": "x", "findings": [{"text": "x", "verdict": "approved"}]}`), 0o644)
	out, err := run()
	if err != nil || !strings.HasSuffix(out, "\nAW-VERDICT changes-requested\n") {
		t.Fatalf("%v: %q", err, out)
	}
}

// D180: a Loop waits behind an urgent waiter, a local agent with merged, review or QA mail.
func TestLoopWaitsForUrgent(t *testing.T) {
	f := setup(t, true)
	f.task("Add a flag", "", "cox-builder-1")
	f.d.ModelEndpoint = "vllm"
	reserve := 1
	f.d.Model = func() *capacity.Ledger {
		l := capacity.New(nil, map[string]config.Group{"gpus": {Endpoints: []string{"vllm"}, Slots: 2}})
		l.Add("vllm", 1)
		l.Reserve("vllm", reserve)
		return l
	}
	if res := f.d.Pass(nil); len(res.Dispatched) != 0 || !strings.Contains(res.Waiting["T-1"], "gpus is full") {
		t.Fatalf("waits: %+v", res)
	}
	reserve = 0
	if res := f.d.Pass(nil); len(res.Dispatched) != 1 {
		t.Fatalf("starts: %+v", res)
	}
}
