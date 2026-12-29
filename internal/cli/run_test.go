package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeJob is a cluster that runs one aw run Job: the manifest it was given, how often it was
// polled, and what it answers.
type fakeJob struct {
	manifest map[string]any
	name     string
	polls    int
	doneAt   int    // the poll that sees it finished; 0 = never
	failed   bool   // finished as Failed
	exit     string // the run container's exit code, as JSON; "" = it never ran
	deleted  bool
	// Live output (D155): the pod poll at which the run container starts, how often the pod
	// and the log were read, and whether a read while it ran saw only part of the log.
	startAt   int
	podPolls  int
	logsRead  int
	liveReads int
	partial   bool
	logErrs   int // the first logErrs log reads fail
}

// logLines is the run container's log: one more line each Job poll while it runs.
var logLines = []string{"tick 1\n", "tick 2\n", "ok  \tpkg\t1.2s\n"}

const fullLog = "tick 1\ntick 2\nok  \tpkg\t1.2s\n"

func (f *fakeJob) running() bool { return f.doneAt == 0 || f.polls < f.doneAt }

func (f *fakeJob) respond(e *env) func(argv []string) ([]byte, error) {
	return func(argv []string) ([]byte, error) {
		cmd := strings.Join(argv, " ")
		switch {
		case strings.Contains(cmd, " create -f "):
			raw, err := os.ReadFile(argv[len(argv)-1])
			if err != nil {
				return nil, err
			}
			if err := json.Unmarshal(raw, &f.manifest); err != nil {
				return nil, err
			}
			f.name = f.manifest["metadata"].(map[string]any)["name"].(string)
			return []byte("job.batch/" + f.name + " created"), nil
		case strings.Contains(cmd, " get job "+f.name+" "):
			f.polls++
			if f.doneAt == 0 || f.polls < f.doneAt {
				return []byte(`{"status":{"active":1}}`), nil
			}
			c := "Complete"
			if f.failed {
				c = "Failed"
			}
			return []byte(`{"status":{"conditions":[{"type":"` + c + `","status":"True"}]}}`), nil
		case strings.Contains(cmd, " get pods -l job-name="+f.name+" "):
			f.podPolls++
			if f.exit != "" && f.podPolls < f.startAt && f.running() {
				return []byte(`{"items":[{"spec":{"nodeName":"cox2"},"status":{"containerStatuses":[{"name":"run","state":{"waiting":{"reason":"PodInitializing"}}}]}}]}`), nil
			}
			if f.exit != "" && f.running() {
				return []byte(`{"items":[{"spec":{"nodeName":"cox2"},"status":{"containerStatuses":[{"name":"run","state":{"running":{}}}]}}]}`), nil
			}
			if f.exit == "" {
				return []byte(`{"items":[{"spec":{"nodeName":"cox2"},"status":{"initContainerStatuses":[{"name":"clone","state":{"terminated":{"exitCode":128}}}]}}]}`), nil
			}
			return []byte(`{"items":[{"spec":{"nodeName":"cox2"},"status":{"containerStatuses":[{"name":"run","state":{"terminated":{"exitCode":` + f.exit + `}}}]}}]}`), nil
		case strings.Contains(cmd, " logs job/"+f.name+" -c run"):
			f.logsRead++
			if f.logsRead <= f.logErrs {
				return nil, errors.New("the server is busy")
			}
			if !f.running() {
				return []byte(fullLog), nil
			}
			f.liveReads++
			n := min(f.polls, len(logLines))
			f.partial = f.partial || n < len(logLines)
			return []byte(strings.Join(logLines[:n], "")), nil
		case strings.Contains(cmd, " logs job/"+f.name+" -c clone"):
			return []byte("fatal: couldn't find remote ref\n"), nil
		case strings.Contains(cmd, " delete job "+f.name+" "):
			f.deleted = true
			return nil, nil
		}
		return nil, errors.New("unexpected: " + cmd)
	}
}

// runProject is a git project with a bare remote "up" and [run] on context kc, namespace ns.
func runProject(t *testing.T, extra string) (*env, string) {
	e := gitProject(t)
	bare := t.TempDir()
	e.git(bare, "init", "-q", "--bare")
	e.git(e.root, "remote", "add", "up", bare)
	cfg := filepath.Join(e.root, ".aw", "aw.toml")
	orig, _ := os.ReadFile(cfg)
	os.WriteFile(cfg, append(orig, []byte("\n[run]\nimage = \"golang:1.26\"\ncontext = \"kc\"\nnamespace = \"ns\"\n"+
		"repo = \"https://github.com/o/r.git\"\ngit_remote = \"up\"\ngit_secret = \"git-cred\"\ncpu = \"4\"\nmemory = \"8Gi\"\n"+extra)...), 0o644)
	return e, bare
}

func at(m map[string]any, path ...any) any {
	var v any = m
	for _, k := range path {
		switch k := k.(type) {
		case string:
			v = v.(map[string]any)[k]
		case int:
			v = v.([]any)[k]
		}
	}
	return v
}

// R2 (D154): aw run snapshots the worktree, uncommitted and untracked files included, pushes it,
// runs the command in a Job on a sandbox node, prints its output, and cleans up after itself.
func TestRunJob(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	e.fails("builder-1", "[run]", "run", "--", "go", "test")
	if len(e.ran) != 0 {
		t.Fatal("no [run]: no kubectl")
	}

	e, bare := runProject(t, "")
	os.WriteFile(filepath.Join(e.root, ".gitignore"), []byte("*.gen\n"), 0o644)
	os.WriteFile(filepath.Join(e.root, "kept.gen"), []byte("tracked though ignored\n"), 0o644)
	e.git(e.root, "add", "-f", ".gitignore", "kept.gen")
	e.git(e.root, "commit", "-q", "-m", "a tracked file .gitignore matches")
	os.WriteFile(filepath.Join(e.root, "README.md"), []byte("changed\n"), 0o644)
	os.WriteFile(filepath.Join(e.root, "new.go"), []byte("package x\n"), 0o644)
	head := e.git(e.root, "rev-parse", "HEAD")
	f := &fakeJob{startAt: 2, doneAt: 3, exit: "0"}
	var refAtRun string
	e.respond = func(argv []string) ([]byte, error) {
		if strings.Contains(strings.Join(argv, " "), " create -f ") {
			refAtRun = e.git(bare, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads/aw/run/")
		}
		return f.respond(e)(argv)
	}
	e.fails("builder-1", "command", "run")
	out := e.run("builder-1", "run", "--", "go", "test", "./...", "-run", "it's")
	if out != fullLog {
		t.Fatalf("output: %q", out)
	}
	if f.polls != 3 {
		t.Fatalf("polled %d times, want 3 (until done)", f.polls)
	}
	// R6 (D155): the log is read while the command runs, from when its container starts.
	if f.liveReads == 0 || !f.partial {
		t.Fatalf("no live output: %d reads while it ran, partial %v", f.liveReads, f.partial)
	}

	// The snapshot: on the remote while the Job ran, with the changes, and the worktree untouched.
	ref, sha, ok := strings.Cut(refAtRun, " ")
	if !ok || ref != "refs/heads/aw/run/"+f.name {
		t.Fatalf("pushed ref %q, want aw/run/%s", refAtRun, f.name)
	}
	if got := e.git(bare, "show", sha+":README.md"); got != "changed" {
		t.Fatalf("snapshot README: %q", got)
	}
	if got := e.git(bare, "show", sha+":new.go"); got != "package x" {
		t.Fatalf("snapshot lacks the untracked file: %q", got)
	}
	if got := e.git(bare, "show", sha+":kept.gen"); got != "tracked though ignored" {
		t.Fatalf("snapshot dropped a tracked file .gitignore matches: %q", got)
	}
	if got := e.git(bare, "rev-parse", sha+"^"); got != head {
		t.Fatalf("snapshot parent %s, want HEAD %s", got, head)
	}
	if e.git(e.root, "rev-parse", "HEAD") != head || !strings.Contains(e.git(e.root, "status", "--porcelain"), "?? new.go") ||
		!strings.Contains(e.git(e.root, "status", "--porcelain"), "M README.md") {
		t.Fatal("the worktree, index or HEAD changed")
	}
	if left := e.git(bare, "for-each-ref", "refs/heads/aw/run/"); left != "" {
		t.Fatalf("the snapshot ref is left: %s", left)
	}

	// The Job.
	if !strings.HasPrefix(f.name, "run-builder-1-") || len(f.name) > 63 {
		t.Fatalf("job name %q", f.name)
	}
	m := f.manifest
	for path, want := range map[string]any{
		"kind": "Job", "metadata.namespace": "ns",
		"metadata.labels.agent-watch/agent": "builder-1", "metadata.labels.agent-watch/run": "true",
		"spec.backoffLimit": 0.0, "spec.activeDeadlineSeconds": 1800.0,
		"spec.template.spec.restartPolicy":                          "Never",
		"spec.template.spec.nodeSelector.coxswain.io/sandbox":       "true",
		"spec.template.spec.containers.0.image":                     "golang:1.26",
		"spec.template.spec.containers.0.workingDir":                "/work",
		"spec.template.spec.containers.0.resources.requests.cpu":    "4",
		"spec.template.spec.containers.0.resources.requests.memory": "8Gi",
		"spec.template.spec.initContainers.0.image":                 "alpine/git",
	} {
		var p []any
		for _, k := range strings.Split(strings.Replace(path, "coxswain.io/sandbox", "\x00", 1), ".") {
			k = strings.Replace(k, "\x00", "coxswain.io/sandbox", 1)
			if k == "0" {
				p = append(p, 0)
			} else {
				p = append(p, k)
			}
		}
		if got := at(m, p...); got != want {
			t.Fatalf("%s = %v, want %v", path, got, want)
		}
	}
	tol, _ := json.Marshal(at(m, "spec", "template", "spec", "tolerations"))
	if !strings.Contains(string(tol), `"key":"coxswain.io/sandbox"`) || !strings.Contains(string(tol), `"effect":"NoSchedule"`) {
		t.Fatalf("tolerations: %s", tol)
	}
	cmd := at(m, "spec", "template", "spec", "containers", 0, "command").([]any)
	if len(cmd) != 3 || cmd[0] != "sh" || cmd[1] != "-c" || cmd[2] != `go test ./... -run 'it'\''s'` {
		t.Fatalf("command %q: the words must reach sh quoted", cmd)
	}
	clone, _ := json.Marshal(at(m, "spec", "template", "spec", "initContainers", 0))
	for _, want := range []string{"https://github.com/o/r.git", "refs/heads/aw/run/" + f.name, `"name":"git-cred"`, "FETCH_HEAD"} {
		if !strings.Contains(string(clone), want) {
			t.Fatalf("clone step lacks %q: %s", want, clone)
		}
	}
	if !f.deleted {
		t.Fatal("a finished Job is kept by its TTL, but aw deletes it once it has the logs")
	}
	if got := strings.Join(e.ran[0], " "); !strings.HasPrefix(got, "kubectl --context kc -n ns ") {
		t.Fatalf("kubectl argv: %s", got)
	}

	// One argument is already a shell line.
	f2 := &fakeJob{doneAt: 1, exit: "0"}
	e.respond = f2.respond(e)
	e.run("", "run", "--", "make test-e2e && echo done")
	if c := at(f2.manifest, "spec", "template", "spec", "containers", 0, "command").([]any); c[2] != "make test-e2e && echo done" {
		t.Fatalf("shell line: %q", c[2])
	}
	if !strings.HasPrefix(f2.name, "run-human-") {
		t.Fatalf("the human's job: %s", f2.name)
	}
}

// R3 (D154): the command's exit code is aw run's; a failed clone shows the clone's output.
func TestRunFails(t *testing.T) {
	t.Parallel()
	e, bare := runProject(t, "")
	f := &fakeJob{doneAt: 1, failed: true, exit: "3"}
	e.respond = f.respond(e)
	out, err := e.runIn("builder-1", "", "run", "--", "go", "test")
	var x *ExitError
	if !errors.As(err, &x) || x.Code != 3 {
		t.Fatalf("want exit code 3, got %v", err)
	}
	if out != fullLog {
		t.Fatalf("a failing command's output is still shown: %q", out)
	}
	if left := e.git(bare, "for-each-ref", "refs/heads/aw/run/"); left != "" || !f.deleted {
		t.Fatalf("cleanup after a failure: ref %q, deleted %v", left, f.deleted)
	}

	f = &fakeJob{doneAt: 1, failed: true}
	e.respond = f.respond(e)
	out, err = e.runIn("builder-1", "", "run", "--", "go", "test")
	if err == nil || !strings.Contains(err.Error(), "clone") || !strings.Contains(out, "couldn't find remote ref") {
		t.Fatalf("clone failure: %v\n%s", err, out)
	}
	if errors.As(err, &x) {
		t.Fatal("a failed clone isn't the command's exit code")
	}
}

// R4 (D154): a Job that doesn't finish within the timeout is deleted, and aw run says so.
func TestRunTimeout(t *testing.T) {
	t.Parallel()
	e, bare := runProject(t, "timeout = \"1m\"\n")
	f := &fakeJob{}
	e.respond = f.respond(e)
	_, err := e.runIn("builder-1", "", "run", "--", "sleep", "999")
	if err == nil || !strings.Contains(err.Error(), "timed out after 1m") {
		t.Fatalf("want a timeout, got %v", err)
	}
	if !f.deleted || f.polls == 0 || f.polls > 61 {
		t.Fatalf("deleted %v after %d polls", f.deleted, f.polls)
	}
	if left := e.git(bare, "for-each-ref", "refs/heads/aw/run/"); left != "" {
		t.Fatalf("ref left: %s", left)
	}
	f = &fakeJob{doneAt: 1, exit: "0"}
	e.respond = f.respond(e)
	e.run("", "run", "--timeout", "2h", "--image", "node:24", "--", "true")
	if at(f.manifest, "spec", "activeDeadlineSeconds") != 7200.0 || at(f.manifest, "spec", "template", "spec", "containers", 0, "image") != "node:24" {
		t.Fatal("--timeout and --image override [run]")
	}
}

// R6 (D155): the output appears as the command runs, each byte once: nothing is read before its
// container starts, a log that grows is printed as it grows, a failed read is retried on the next
// poll, and a command that ends before aw sees it start is printed whole.
func TestRunLive(t *testing.T) {
	t.Parallel()
	e, _ := runProject(t, "")
	f := &fakeJob{startAt: 2, doneAt: 5, exit: "0"}
	e.respond = f.respond(e)
	if o := e.run("builder-1", "run", "--", "go", "test"); o != fullLog || !f.partial || f.liveReads < 2 {
		t.Fatalf("live: output %q, partial %v, %d live reads", o, f.partial, f.liveReads)
	}
	if f.logsRead > f.polls+1 || f.podPolls > f.startAt+1 {
		t.Fatalf("read the log %d times and the pod %d times in %d polls (the pod: until it starts, then once for the exit code)",
			f.logsRead, f.podPolls, f.polls)
	}

	f = &fakeJob{doneAt: 4, exit: "0", logErrs: 2}
	e.respond = f.respond(e)
	if o := e.run("builder-1", "run", "--", "go", "test"); o != fullLog {
		t.Fatalf("after failed reads: %q", o)
	}

	f = &fakeJob{doneAt: 1, exit: "0", startAt: 99}
	e.respond = f.respond(e)
	if o := e.run("builder-1", "run", "--", "true"); o != fullLog || f.liveReads != 0 {
		t.Fatalf("finished before it was seen to start: %q, %d live reads", o, f.liveReads)
	}

	// Before the container starts, no log is read.
	f = &fakeJob{startAt: 3, doneAt: 6, exit: "0"}
	e.respond = f.respond(e)
	var first int
	inner := f.respond(e)
	e.respond = func(argv []string) ([]byte, error) {
		if first == 0 && strings.Contains(strings.Join(argv, " "), " logs job/") {
			first = f.podPolls
		}
		return inner(argv)
	}
	e.run("builder-1", "run", "--", "true")
	if first < 3 {
		t.Fatalf("read the log at pod poll %d, before the container started (poll 3)", first)
	}
}
