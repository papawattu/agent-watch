package version

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// repo is a throwaway aw: the real Makefile and version package around a tiny main. It has no
// remote.
type repo struct {
	t   *testing.T
	dir string
}

const tinyMain = `package main

import (
	"fmt"

	"agent-watch/internal/version"
)

func main() { fmt.Println(version.Get()) }
`

func newRepo(t *testing.T) *repo {
	t.Helper()
	if testing.Short() {
		t.Skip("runs make and go in a throwaway repo")
	}
	r := &repo{t, t.TempDir()}
	for _, f := range []string{"Makefile", "internal/version/version.go"} {
		b, err := os.ReadFile(filepath.Join("../..", f))
		if err != nil {
			t.Fatal(err)
		}
		r.write(f, string(b))
	}
	r.write("go.mod", "module agent-watch\n\ngo 1.24.0\n")
	r.write("cmd/aw/main.go", tinyMain)
	r.write(".gitignore", "bin/\n")
	r.git("init", "-q", "-b", "main")
	r.commit("first")
	return r
}

func (r *repo) write(name, text string) {
	r.t.Helper()
	p := filepath.Join(r.dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

// try runs a command in the repo, with nothing of a make that runs this test.
func (r *repo) try(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = r.dir
	for _, kv := range os.Environ() {
		switch k, _, _ := strings.Cut(kv, "="); k {
		case "MAKEFLAGS", "MFLAGS", "MAKELEVEL", "MAKEOVERRIDES", "VERSION":
		default:
			cmd.Env = append(cmd.Env, kv)
		}
	}
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (r *repo) do(name string, args ...string) string {
	r.t.Helper()
	out, err := r.try(name, args...)
	if err != nil {
		r.t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return out
}

func (r *repo) git(args ...string) string { r.t.Helper(); return r.do("git", args...) }

func (r *repo) commit(msg string) {
	r.t.Helper()
	r.git("add", "-A")
	r.git("commit", "-q", "--allow-empty", "-m", msg)
}

// D230: what make build stamps, and what a plain go build says.
func TestBuildVersion(t *testing.T) {
	r := newRepo(t)
	check := func(what, want string) {
		t.Helper()
		if want != "dev" {
			want += " (commit " + r.git("rev-parse", "HEAD") + ")"
		}
		if got := r.do("bin/aw"); got != "aw "+want {
			t.Errorf("%s: %q, want %q", what, got, "aw "+want)
		}
	}
	short := func() string { return r.git("rev-parse", "--short=7", "HEAD") }

	r.git("tag", "nightly") // not a version
	r.do("make", "build")
	check("no tag yet", short())
	r.git("tag", "v0.2.0")
	r.do("make", "build", "VERSION=v7.7.7")
	check("on the tag", "v0.2.0")
	r.git("tag", "v0.2.0-rc.1") // the final's name wins, whichever tag is newer
	r.git("tag", "-a", "v0.2.0-rc.2", "-m", "rc")
	r.do("make", "build")
	check("on the final and its candidates", "v0.2.0")
	r.git("tag", "-d", "v0.2.0-rc.1", "v0.2.0-rc.2")
	r.write("new.txt", "x")
	r.commit("second")
	r.do("make", "build")
	check("after the tag", "v0.2.0-1-g"+short())
	r.write("new.txt", "y")
	r.do("make", "build")
	check("dirty", "v0.2.0-1-g"+short()+"-dirty")

	r.do("go", "build", "-o", "bin/aw", "./cmd/aw")
	check("go build, dirty", short()+"-dirty")
	r.git("checkout", "-q", "new.txt")
	r.do("go", "build", "-o", "bin/aw", "./cmd/aw")
	check("go build", short())
	r.do("go", "build", "-buildvcs=false", "-o", "bin/aw", "./cmd/aw")
	check("go build without vcs", "dev")
}
