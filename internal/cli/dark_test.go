package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agent-watch/internal/capacity"
	"agent-watch/internal/coxswain"
	"agent-watch/internal/remote"
	"agent-watch/internal/task"
)

// D262: approve = rules reaches the watcher. It approves with cox, and only the plan of a Loop that
// belongs to this project's task under way, whatever the plan says.
func TestWatcherApprovesByRules(t *testing.T) {
	t.Parallel()
	e := coxEnv(t)
	cfg := filepath.Join(e.root, ".aw", "aw.toml")
	orig, _ := os.ReadFile(cfg)
	if err := os.WriteFile(cfg, append([]byte("[auto]\napprove = \"rules\"\n"), orig...), 0o644); err != nil {
		t.Fatal(err)
	}
	plan := "kubectl-cox --context kc -n samples plan awaiting"
	e.cluster[plan] = []byte("edit a.go\n")
	d := e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "")
	p, err := d.load()
	if err != nil {
		t.Fatal(err)
	}
	k, err := p.Tasks.New(task.Human, task.Task{Title: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Tasks.Assign(task.Human, k.ID, "builder-1", ""); err != nil {
		t.Fatal(err)
	}
	loop := func(project, id, owner string) coxswain.Loop {
		return coxswain.Loop{Namespace: "samples", Name: "awaiting", Labels: map[string]string{remote.ProjectLabel: project, coxswain.TaskLabel: id, coxswain.AgentLabel: owner}}
	}
	mine := p.Config.Settings.Project
	w := p.watcher(d)
	check := func(l coxswain.Loop) string {
		t.Helper()
		why, _, err := w.CheckPlan(l)
		if err != nil {
			t.Fatal(err)
		}
		return why
	}
	if why := check(loop(mine, k.ID, "builder-1")); !strings.Contains(why, "is assigned") {
		t.Errorf("a task not under way: %q", why)
	}
	if _, err := p.Tasks.Start("builder-1", k.ID, nil); err != nil {
		t.Fatal(err)
	}
	for want, l := range map[string]coxswain.Loop{
		"labelled for project": loop("other", k.ID, "builder-1"),
		"isn't on the board":   loop(mine, "T-99", "builder-1"),
		"owned by builder-1":   loop(mine, k.ID, "builder-2"),
	} {
		if why := check(l); !strings.Contains(why, want) {
			t.Errorf("want %q, got %q", want, why)
		}
	}
	if why := check(coxswain.Loop{Namespace: "samples", Name: "awaiting"}); why == "" {
		t.Error("a Loop without labels passed")
	}
	if why := check(loop(mine, k.ID, "builder-1")); why != "" {
		t.Errorf("ours: %q", why)
	}
	e.cluster[plan] = []byte("edit go.sum\n")
	if why := check(loop(mine, k.ID, "builder-1")); !strings.Contains(why, "go.sum") {
		t.Errorf("a protected path: %q", why)
	}
	if err := w.ApproveLoop(loop(mine, k.ID, "builder-1")); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(e.ran[len(e.ran)-1], " "); got != "kubectl-cox --context kc -n samples approve awaiting" {
		t.Fatal(got)
	}
}

// D262: the watcher pushes the integration branch when it is ahead, not while a check after a merge may
// still revert it, and never by force. A failure waits before the next try.
func TestPushByRules(t *testing.T) {
	t.Parallel()
	e, origin := pushProject(t, "", "")
	d := e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "")
	p := e.project()
	if p.watcher(d).Push != nil {
		t.Fatal("on by default")
	}
	p.Config.Auto.Push = "rules"
	if p.watcher(d).Push == nil {
		t.Fatal("off with push = rules")
	}
	now := time.Now()
	push := p.pusher(func() time.Time { return now })
	same := func() bool { return e.git(e.root, "rev-parse", "main") == e.git(origin, "rev-parse", "main") }
	if did, _, err := push(); did != "" || err != nil {
		t.Fatalf("nothing to push: %q %v", did, err)
	}
	e.commit(e.root, "one.go", "package one\n", "one")
	if err := os.MkdirAll(filepath.Dir(p.checkFile("T-1")), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.checkFile("T-1"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if did, _, err := push(); did != "" || err != nil || same() {
		t.Fatalf("pushed while a check runs: %q %v", did, err)
	}
	os.Remove(p.checkFile("T-1"))
	if did, _, err := push(); !strings.Contains(did, "to origin/main") || err != nil || !same() {
		t.Fatalf("%q %v", did, err)
	}

	// somebody else's commit is on the remote
	other := filepath.Join(t.TempDir(), "other")
	e.git(e.root, "clone", "-q", origin, other)
	e.commit(other, "theirs.go", "package theirs\n", "theirs")
	e.git(other, "push", "-q", "origin", "main")
	theirs := e.git(origin, "rev-parse", "main")
	e.commit(e.root, "two.go", "package two\n", "two")
	if _, told, err := push(); err == nil || told {
		t.Fatalf("a diverged branch: told %v, %v", told, err)
	}
	if e.git(origin, "rev-parse", "main") != theirs {
		t.Fatal("their commit was overwritten")
	}
	if _, _, err := push(); err != nil {
		t.Fatalf("tried again at once: %v", err)
	}
	now = now.Add(pushRetry)
	if _, told, err := push(); err == nil || !told {
		t.Fatalf("the same failure again: told %v, %v", told, err)
	}
	e.git(e.root, "pull", "-q", "--no-rebase", "--no-edit", "origin", "main")
	now = now.Add(pushRetry)
	if did, _, err := push(); did == "" || err != nil || !same() {
		t.Fatalf("after merging theirs: %q %v", did, err)
	}
}

// D262: dark = true takes tasks from new to accepted and pushed with nobody at the keyboard: a fake
// coxswain plans, waits for approval, delivers a branch and reviews it (T-1's first round is sent back).
// T-2 comes after T-1. T-3's plan changes a protected path, so it is left for the human.
func TestDarkFactory(t *testing.T) {
	t.Parallel()
	e, origin := pushProject(t, "", "")
	e.team("[settings]\nproject = \"demo\"\nmerged_after_push = true\n[team]\n" +
		"[[agent]]\nname = \"b\"\npersona = \"builder\"\nruntime = \"coxswain\"\ntemplate = \"t\"\n" +
		"[[agent]]\nname = \"r\"\npersona = \"reviewer\"\nruntime = \"coxswain\"\ntemplate = \"t\"\n" +
		"[coxswain]\ncontext = \"kc\"\nnamespaces = [\"aw\"]\nrepo = \"https://example.com/demo.git\"\ngit_remote = \"origin\"\nreview_loops = true\nmax_loops = 1\n" +
		"[auto]\ndark = true\nbefore_merge_check = \"test -f T-1-2.go\"\n")
	if err := os.MkdirAll(filepath.Join(e.root, ".aw", "loops"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.root, ".aw", "loops", "t.yaml"), []byte("spec: {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.run("", "task", "new", "-s", "One")
	e.run("", "task", "new", "-s", "Two", "--after", "T-1")
	e.run("", "task", "new", "-s", "Three", "--after", "T-2")

	forge := filepath.Join(t.TempDir(), "forge")
	e.git(e.root, "clone", "-q", origin, forge)
	type obj = map[string]any
	var loops []obj
	var approved []string
	var mu sync.Mutex // the health job lists the Loops beside the watcher's pass
	cluster := func(argv []string) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		line := strings.Join(argv, " ")
		find := func(name string) obj {
			for _, l := range loops {
				if l["metadata"].(obj)["name"] == name {
					return l
				}
			}
			t.Errorf("no Loop %s: %s", name, line)
			return obj{}
		}
		last := argv[len(argv)-1]
		switch {
		case strings.Contains(line, " get loops"):
			return json.Marshal(obj{"items": loops})
		case strings.Contains(line, " create -f "):
			raw, err := os.ReadFile(last)
			if err != nil {
				return nil, err
			}
			var l obj
			if err := json.Unmarshal(raw, &l); err != nil {
				return nil, err
			}
			meta, spec := l["metadata"].(obj), l["spec"].(obj)
			meta["creationTimestamp"] = time.Now().Format(time.RFC3339)
			l["status"] = obj{"phase": "AwaitingApproval", "planAttempt": 1}
			if spec["approval"].(obj)["mode"] == "Auto" { // a review
				verdict := "approved"
				if meta["name"] == "r-t-1-1" {
					verdict = "changes-requested"
				}
				l["status"] = obj{"phase": "Succeeded", "verify": obj{"checkOutputs": []obj{{"output": `{"verdict": "` + verdict + `", "summary": "s"}`}}}}
			}
			loops = append(loops, l)
			return nil, nil
		case strings.Contains(line, " plan "):
			if strings.HasPrefix(last, "b-t-3") {
				return []byte("Edit .github/workflows/ci.yml.\n"), nil
			}
			return []byte("Add a file.\n"), nil
		case strings.Contains(line, " approve "):
			l := find(last)
			approved = append(approved, last)
			ref := l["spec"].(obj)["workspace"].(obj)["ref"].(string)
			branch := "aw/b/" + last
			e.git(forge, "fetch", "-q", "origin")
			e.git(forge, "checkout", "-q", "-b", branch, "origin/"+ref)
			e.commit(forge, strings.ToUpper(strings.TrimPrefix(last, "b-"))+".go", "package demo\n", last)
			e.git(forge, "push", "-q", "origin", branch)
			l["status"] = obj{"phase": "Succeeded", "planAttempt": 1, "delivery": obj{"branch": branch},
				"conditions": []obj{{"type": "Delivered", "status": "True", "lastTransitionTime": time.Now().Format(time.RFC3339)}}}
			return nil, nil
		}
		return []byte(`{"items": []}`), nil
	}

	var out bytes.Buffer
	d := e.deps("", &out, &out, "")
	d.Run = cluster
	p, err := d.load()
	if err != nil {
		t.Fatal(err)
	}
	if why := p.Config.AutoProblem(); why != "" {
		t.Fatal(why)
	}
	p.checkGrace = time.Minute
	w := p.watcher(d)
	defer w.Schedule.Wait() // its jobs write in the project
	for range 40 {
		r, err := w.Tick()
		printReport(&out, r)
		if err != nil {
			t.Fatalf("%v\n%s", err, out.String())
		}
		e.clkMu.Lock()
		e.clk = e.clk.Add(2 * time.Minute)
		e.clkMu.Unlock()
	}
	for id, want := range map[string]string{"T-1": task.Accepted, "T-2": task.Accepted, "T-3": task.InProgress} {
		if k := e.onFile(id); k.State != want {
			t.Errorf("%s is %s, want %s", id, k.State, want)
		}
	}
	if got := strings.Join(approved, " "); got != "b-t-1-1 b-t-1-2 b-t-2-1" {
		t.Errorf("approved %s", got)
	}
	if files := e.git(origin, "ls-tree", "--name-only", "main"); !strings.Contains(files, "T-1-2.go") || !strings.Contains(files, "T-2-1.go") {
		t.Errorf("pushed main has:\n%s", files)
	}
	if n := strings.Count(out.String(), "approved the plan of"); n != 3 {
		t.Errorf("%d approvals reported", n)
	}
	if t.Failed() {
		t.Log(out.String())
	}
}

// D262: a day's spent budget is no matter for a person: the plan waits, and is approved the next day.
func TestRulesWaitForBudget(t *testing.T) {
	t.Parallel()
	e := coxEnv(t)
	cfg := filepath.Join(e.root, ".aw", "aw.toml")
	orig, _ := os.ReadFile(cfg)
	if err := os.WriteFile(cfg, append([]byte("[auto]\napprove = \"rules\"\n"), orig...), 0o644); err != nil {
		t.Fatal(err)
	}
	e.cluster["kubectl-cox --context kc -n samples plan awaiting"] = []byte("edit a.go\n")
	d := e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "")
	p, err := d.load()
	if err != nil {
		t.Fatal(err)
	}
	k, err := p.Tasks.New(task.Human, task.Task{Title: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Tasks.Assign(task.Human, k.ID, "builder-1", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Tasks.Start("builder-1", k.ID, nil); err != nil {
		t.Fatal(err)
	}
	p.stateDir, p.Cluster.Loops.TokensPerDay = t.TempDir(), 100
	l := coxswain.Loop{Namespace: "samples", Name: "awaiting", Tokens: 500, Created: time.Now(), Labels: map[string]string{
		remote.ProjectLabel: p.Config.Settings.Project, coxswain.TaskLabel: k.ID, coxswain.AgentLabel: "builder-1"}}
	if _, err := capacity.Spend(filepath.Join(p.stateDir, "loop-tokens.json"), []coxswain.Loop{l}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if stop, _, err := p.watcher(d).CheckPlan(l); stop != "" || err == nil || !strings.Contains(err.Error(), "budget is spent") {
		t.Fatalf("stop %q, err %v", stop, err)
	}
	p.Cluster.Loops.TokensPerDay = 1000
	if stop, _, err := p.watcher(d).CheckPlan(l); stop != "" || err != nil {
		t.Fatalf("within the budget: %q %v", stop, err)
	}
}
