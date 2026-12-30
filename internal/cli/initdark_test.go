package cli

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"agent-watch/internal/mail"
	"agent-watch/internal/task"
)

// darkRepo is a git checkout with an origin and no .aw, and a kubectl with a current context.
func darkRepo(t *testing.T, origin string) *env {
	t.Helper()
	e := newEnv(t)
	e.git(e.root, "init", "-q", "-b", "trunk")
	if origin != "" {
		e.git(e.root, "remote", "add", "origin", origin)
	}
	e.cluster = map[string][]byte{"kubectl config current-context": []byte("homelab\n")}
	return e
}

// D264: aw init --dark writes a team of Loops that aw up accepts as it is, with what it found out.
func TestInitDark(t *testing.T) {
	t.Parallel()
	e := darkRepo(t, "git@github.com:me/thing.git")
	const check = `go vet ./... && go test -run "A|B" ./...`
	out := e.run("", "init", "--dark", "--check", check, "--git-secret", "tok")
	p := e.project()
	if why := p.Config.AutoProblem(); why != "" || !p.Config.Auto.Dark || p.Config.Auto.BeforeMergeCheck != check {
		t.Fatalf("%q %+v", why, p.Config.Auto)
	}
	for _, a := range p.Config.Agents {
		if !a.Remote() {
			t.Errorf("%s is local", a.Name)
		}
		if _, err := os.Stat(filepath.Join(e.root, ".aw", "loops", a.Template+".yaml")); err != nil {
			t.Error(err)
		}
	}
	x := p.Config.Coxswain
	if x.Context != "homelab" || x.Repo != "https://github.com/me/thing.git" || x.GitSecret != "tok" || !x.ReviewLoops || p.Config.Settings.IntegrationBranch != "trunk" {
		t.Errorf("%+v %+v", x, p.Config.Settings)
	}
	if slices.Contains(p.Config.Auto.Protect, "go.mod") {
		t.Error("a Go project without go.mod can't be started")
	}
	if !strings.Contains(out, "pushes trunk") || !strings.Contains(out, "no daily limit") || strings.Contains(out, "first:") {
		t.Errorf("said:\n%s", out)
	}
}

// D264: with --local every agent runs here; an existing go.mod stays protected.
func TestInitDarkLocal(t *testing.T) {
	t.Parallel()
	e := darkRepo(t, "/srv/git/thing.git")
	if err := os.WriteFile(filepath.Join(e.root, "go.mod"), []byte("module thing\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e.run("", "init", "--dark", "--local")
	p := e.project()
	if why := p.Config.AutoProblem(); why != "" || !p.Config.Auto.Dark || p.Config.Coxswain != nil || p.Config.Auto.BeforeMergeCheck != "go vet ./... && go test ./..." {
		t.Fatalf("%q %+v", why, p.Config.Auto)
	}
	if !slices.Contains(p.Config.Auto.Protect, "go.mod") {
		t.Error("go.mod isn't protected")
	}
	if len(e.ran) != 0 {
		t.Errorf("asked the cluster: %v", e.ran)
	}
	if len(p.builders()) != 2 {
		t.Errorf("builders: %+v", p.builders())
	}
}

// D264: what aw init can't find out it says, and writes nothing.
func TestInitDarkRefuses(t *testing.T) {
	t.Parallel()
	const hub = "https://user:pass@github.com/me/thing.git"
	for _, tc := range []struct {
		origin, want string
		args         []string
		down         bool
	}{
		{hub, "how to test", []string{"--dark"}, false},
		{"", "named origin", []string{"--dark", "--check", "true"}, false},
		{"/srv/thing.git", "can't clone it", []string{"--dark", "--check", "true"}, false},
		{hub, "no current context", []string{"--dark", "--check", "true"}, true},
		{hub, "for --dark", []string{"--check", "true"}, false},
		{hub, "not for --local", []string{"--dark", "--local", "--check", "true", "--git-secret", "x"}, false},
	} {
		e := darkRepo(t, tc.origin)
		if tc.down {
			e.clusterErr = errors.New("no kubectl")
		}
		e.fails("", tc.want, append([]string{"init"}, tc.args...)...)
		if _, err := os.Stat(filepath.Join(e.root, ".aw", "aw.toml")); err == nil {
			t.Errorf("%v wrote aw.toml", tc.args)
		}
	}
	for in, want := range map[string]string{hub: "https://github.com/me/thing.git", "ssh://git@github.com:22/me/thing.git": "https://github.com/me/thing.git", "github.com:me/thing": "https://github.com/me/thing"} {
		if got, err := httpsRepo(in); got != want || err != nil {
			t.Errorf("%s: %q %v", in, got, err)
		}
	}
}

// D264: in dark mode an agent's aw merge runs before_merge_check on a trial merge first. A failure
// merges nothing and sends the task back; the human's own merge isn't checked.
func TestDarkLocalMergeIsChecked(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ by, check, want string }{
		{"devops", "test -f f.go", task.InQA},
		{"devops", "echo broken; false", task.ChangesRequested},
		{"", "false", task.InQA},
	} {
		e, _ := pushProject(t, "", "")
		e.team("[team]\norchestrator = 1\nbuilder = 2\nreviewer = 1\nqa = 1\ndevops = 1\n[auto]\ndark = true\nbefore_merge_check = \"" + tc.check + "\"\n")
		e.approvedTask("T-1", "builder-1", "f.go")
		before := e.git(e.root, "rev-parse", "main")
		out, err := e.runIn(tc.by, "", "merge", "T-1")
		if k := e.onFile("T-1"); k.State != tc.want {
			t.Errorf("%+v: %s, %v\n%s", tc, k.State, err, out)
		}
		if moved := e.git(e.root, "rev-parse", "main") != before; moved != (tc.want == task.InQA) || (err == nil) != moved {
			t.Errorf("%+v: merged %v, %v", tc, moved, err)
		}
		if tc.want == task.ChangesRequested {
			if es, err := e.project().Store.List("builder-1", true); err != nil || !slices.ContainsFunc(es, func(x mail.Entry) bool { return strings.Contains(x.Message.Body, "broken") }) {
				t.Errorf("the builder isn't told why: %v %v", es, err)
			}
		}
	}
}
