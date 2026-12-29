package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/procs"
	"agent-watch/internal/ui"
)

// projectIn initialises a project in its own directory, sharing state with e.
func projectIn(t *testing.T, e *env, name string) string {
	t.Helper()
	o := newEnv(t)
	o.vars = e.vars
	o.root = filepath.Join(t.TempDir(), name)
	os.MkdirAll(o.root, 0o755)
	o.run("", "init")
	return filepath.Join(o.root, homeDir)
}

func rowNamed(rows []ui.ProjectRow, name string) (ui.ProjectRow, bool) {
	for _, r := range rows {
		if r.Name == name {
			return r, true
		}
	}
	return ui.ProjectRow{}, false
}

// D134: init and up remember a project; one with aw processes running is found from AW_HOME;
// a remembered one whose aw.toml is gone isn't offered.
func TestProjectsKnown(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.vars["XDG_STATE_HOME"] = t.TempDir()
	e.run("", "init")
	os.Remove(filepath.Join(e.vars["XDG_STATE_HOME"], "agent-watch", "projects")) // so up must remember it
	e.run("", "up", "--no-watch", "orchestrator")
	projectIn(t, e, "other")
	running := projectIn(t, &env{t: t, vars: map[string]string{}}, "running") // not remembered
	gone := projectIn(t, e, "gone")
	os.Remove(filepath.Join(gone, configFile))
	e.procs = []procs.Proc{{PID: 9, Env: map[string]string{"AW_HOME": running}}}

	reg, err := os.ReadFile(filepath.Join(e.vars["XDG_STATE_HOME"], "agent-watch", "projects"))
	if err != nil || strings.Count(string(reg), filepath.Join(e.root, homeDir)+"\n") != 1 {
		t.Fatalf("registry: %q %v", reg, err)
	}
	b, err := newTUIBackend(e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, ""))
	if err != nil {
		t.Fatal(err)
	}
	s, err := b.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Projects) != 3 {
		t.Fatalf("projects = %+v", s.Projects)
	}
	cur, _ := rowNamed(s.Projects, filepath.Base(e.root))
	if !cur.Current || cur.Agents == 0 || cur.Running != 1 || cur.Home != filepath.Join(e.root, homeDir) {
		t.Fatalf("current = %+v", cur)
	}
	for _, n := range []string{"other", "running"} {
		if r, ok := rowNamed(s.Projects, n); !ok || r.Current || r.Err != "" {
			t.Fatalf("%s = %+v (ok %v)", n, r, ok)
		}
	}
}

// D134: Switch shows the other project from then on, and an edit to its aw.toml reloads it,
// not the project in the current directory.
func TestProjectsSwitchBackend(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.vars["XDG_STATE_HOME"] = t.TempDir()
	e.run("", "init")
	other := projectIn(t, e, "other")
	b, err := newTUIBackend(e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, ""))
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Switch(other); err != nil {
		t.Fatal(err)
	}
	s, err := b.Load()
	if err != nil || s.Project != "other" {
		t.Fatalf("project = %q, %v", s.Project, err)
	}
	if r, _ := rowNamed(s.Projects, "other"); !r.Current {
		t.Fatalf("projects = %+v", s.Projects)
	}
	cfg := filepath.Join(other, configFile)
	later := time.Now().Add(time.Minute)
	os.Chtimes(cfg, later, later)
	if s, _ = b.Load(); s.Project != "other" {
		t.Fatalf("after a reload, project = %q", s.Project)
	}
	if err := b.Switch(filepath.Join(t.TempDir(), homeDir)); err == nil {
		t.Fatal("switched to a directory with no project")
	}
	if s, _ = b.Load(); s.Project != "other" {
		t.Fatalf("a failed switch changed the project to %q", s.Project)
	}
}

// D162: every other project's running, busy local agents are counted on their endpoints, for the
// watcher's shared capacity; this project's own agents and idle ones aren't.
func TestOtherProjectsBusy(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.vars["XDG_STATE_HOME"] = t.TempDir()
	e.run("", "init")
	e.run("", "up", "--no-watch", "orchestrator", "architect")
	e.run("orchestrator", "status", "busy")
	e.run("architect", "status", "idle")
	other := projectIn(t, e, "other")
	d := e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "")
	if got := d.otherBusy(other)(); got["anthropic"] != 1 || len(got) != 1 {
		t.Fatalf("from the other project: %+v", got)
	}
	if got := d.otherBusy(filepath.Join(e.root, homeDir))(); len(got) != 0 {
		t.Fatalf("its own agents aren't others': %+v", got)
	}
	// D164: the dispatcher's model ledger counts the project's own busy agents and the others'.
	cluster := filepath.Join(t.TempDir(), "cluster.toml")
	os.WriteFile(cluster, []byte("[loops]\nendpoint = \"vllm\"\n"), 0o644)
	e.vars["AW_CLUSTER_CONFIG"] = cluster
	d = e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "")
	for _, h := range []string{filepath.Join(e.root, homeDir), other} {
		p, err := d.loadHome(h)
		if err != nil {
			t.Fatal(err)
		}
		if n := p.modelLedger()().Busy("anthropic"); n != 1 {
			t.Fatalf("%s: model ledger counts %d busy on anthropic", h, n)
		}
	}
}
