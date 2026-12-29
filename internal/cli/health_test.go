package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agent-watch/internal/health"
)

// D201 (scheduled-jobs S5): aw health runs the checks now and prints them; the built-in job
// "health" runs them hourly, keeps them in health.json, mails the human once when a failure
// blocks the team and once when it recovers, and the summary gets its one line.
func TestHealthCommand(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("integration test (-short)")
	}
	pi := "harnesses:\n  - runtime: pi\n    model: vllm-pi6/m\n"
	e := harnessProject(t, map[string]string{"lp": pi, "lq": pi})
	up := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !up || r.URL.Path != "/v1/models" {
			http.Error(w, "no", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprint(w, `{"data":[]}`)
	}))
	defer srv.Close()
	dir := filepath.Join(e.root, "pi")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "models.json"), []byte(`{"providers":{"vllm-pi6":{"baseUrl":"`+srv.URL+`/v1"}}}`), 0o644)
	e.vars["PI_CODING_AGENT_DIR"] = dir
	e.path = []string{"pi", "claude"}

	// A git project whose main is 3 commits ahead of a local bare origin.
	bare := filepath.Join(t.TempDir(), "origin.git")
	e.git(e.root, "init", "-q", "-b", "main")
	e.commit(e.root, "README.md", "hello\n", "init")
	e.git(e.root, "init", "-q", "--bare", bare)
	e.git(e.root, "remote", "add", "origin", bare)
	e.git(e.root, "push", "-q", "-u", "origin", "main")
	for i := 1; i <= 3; i++ {
		e.commit(e.root, "README.md", fmt.Sprintf("v%d\n", i), fmt.Sprintf("v%d", i))
	}
	// disk_min is next to nothing: how full this machine is mustn't matter (T-42).
	e.appendConfig("[health]\ndisk_min = \"1B\"\nunpushed = 2\n\n[coxswain]\ncontext = \"kc\"\nnamespaces = [\"samples\"]\nrepo = \"http://gitea/x.git\"\ngit_remote = \"origin\"\n")
	e.respond = func(argv []string) ([]byte, error) {
		if e.clusterErr != nil {
			return nil, e.clusterErr
		}
		return []byte(`{"items":[]}`), nil
	}

	out := e.run("", "health")
	for _, want := range []string{"ok    doctor: no problems\n", "ok    endpoints: vllm-pi6 up\n",
		"ok    coxswain: cluster reachable, git remote origin reachable\n", "ok    disk: ", "free on " + e.root,
		"free on " + filepath.Join(e.vars["CLAUDE_CODE_TMPDIR"], fmt.Sprintf("claude-%d", os.Getuid()), "s"),
		"warn  unpushed: main is 3 commits ahead of origin/main (over 2)\n"} {
		if !strings.Contains(out, want) {
			t.Fatalf("aw health lacks %q:\n%s", want, out)
		}
	}
	var rs []health.Result
	if err := json.Unmarshal([]byte(e.run("", "health", "--json")), &rs); err != nil || len(rs) != 5 || rs[4].Status != health.Warn {
		t.Fatalf("json: %v %+v", err, rs)
	}
	if _, err := os.Stat(filepath.Join(e.root, ".aw", "state", "health.json")); err == nil {
		t.Fatal("aw health wrote the job's state")
	}

	// The cluster down: a failure, not blocking without remote work.
	e.clusterErr = fmt.Errorf("connection refused")
	out, err := e.runIn("", "", "health")
	if err == nil || !strings.Contains(out, "FAIL  coxswain: cluster unreachable: ") {
		t.Fatalf("cluster down: %v\n%s", err, out)
	}
	// With a remote agent's task open, the cluster down blocks the team.
	e.appendConfig("[[agent]]\nname = \"cox-builder-1\"\npersona = \"builder\"\nruntime = \"coxswain\"\n")
	e.run("", "task", "new", "-s", "Remote work")
	e.run("", "task", "assign", "T-1", "cox-builder-1")
	if out, _ := e.runIn("", "", "health"); !strings.Contains(out, "FAIL  coxswain: cluster unreachable with 1 open remote task: ") {
		t.Fatalf("cluster down with remote work:\n%s", out)
	}
	e.clusterErr = nil

	// The job: off outside auto mode until [schedule.health], then listed and run.
	if out := e.run("", "schedule"); strings.Contains(out, "health") {
		t.Fatalf("health listed while off:\n%s", out)
	}
	e.appendConfig("[schedule.health]\n\n[schedule.summary]\n")
	if out := e.run("", "schedule"); !strings.Contains(out, "health   built-in  every 1h") {
		t.Fatalf("health not listed:\n%s", out)
	}
	mails := unreadIn(e, "human")
	if out := e.run("", "schedule", "run", "health"); !strings.Contains(out, "warn  unpushed") || !strings.Contains(out, "health: ok") {
		t.Fatalf("schedule run health:\n%s", out)
	}
	if unreadIn(e, "human") != mails {
		t.Fatal("a warning mailed the human")
	}
	// Every agent's endpoint down blocks the team: one mail, not one per run; one when it's back.
	up = false
	e.run("", "schedule", "run", "health")
	e.run("", "schedule", "run", "health")
	if unreadIn(e, "human") != mails+1 {
		t.Fatalf("mails for the blocking failure: %d", unreadIn(e, "human")-mails)
	}
	if m := e.latest(""); !strings.Contains(m, "health: endpoints failing") || !strings.Contains(m, "vllm-pi6 down (lp, lq)") {
		t.Fatalf("the failure mail:\n%s", m)
	}
	e.run("", "schedule", "run", "summary")
	if m := e.latest(""); !strings.Contains(m, "Health: ok, except endpoints: vllm-pi6 down (lp, lq)") || !strings.Contains(m, "unpushed: main is 3 commits ahead") {
		t.Fatalf("the summary:\n%s", m)
	}
	up = true
	e.run("", "schedule", "run", "health")
	if m := e.latest(""); !strings.Contains(m, "health: endpoints recovered") {
		t.Fatalf("the recovery mail:\n%s", m)
	}
}

// D201: on by default in auto mode, like the summary and cleanup; off = true turns it off there too.
func TestHealthOnInAutoMode(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	p := e.project()
	if p.healthOn() {
		t.Fatal("on outside auto mode")
	}
	p.Config.Auto.Approve = "orchestrator"
	if !p.healthOn() {
		t.Fatal("off in auto mode")
	}
	p.Config.Schedule.HealthOff = true
	if p.healthOn() {
		t.Fatal("off = true ignored")
	}
}
