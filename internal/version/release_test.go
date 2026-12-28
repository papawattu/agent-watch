package version

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// repo is a throwaway aw: the real Makefile, release script and version package around a tiny main,
// with a bare repo as origin and a stub gh. Nothing here knows the real remote.
type repo struct {
	t                *testing.T
	dir, origin, bin string
}

const tinyMain = `package main

import (
	"fmt"

	"agent-watch/internal/version"
)

func main() { fmt.Println(version.Get()) }
`

// The stub gh logs its arguments. It fails for `gh auth` or `gh release` when a file says so.
const stubGh = `#!/bin/sh
here=$(dirname "$0")
echo "$*" >>"$here/gh.log"
[ ! -e "$here/fail-$1" ]
`

func newRepo(t *testing.T) *repo {
	t.Helper()
	if testing.Short() {
		t.Skip("runs make and go in a throwaway repo")
	}
	top := t.TempDir()
	r := &repo{t, filepath.Join(top, "work"), filepath.Join(top, "origin.git"), filepath.Join(top, "bin")}
	for _, f := range []string{"Makefile", "scripts/release.sh", "internal/version/version.go"} {
		b, err := os.ReadFile(filepath.Join("../..", f))
		if err != nil {
			t.Fatal(err)
		}
		r.write(f, string(b))
	}
	if err := os.Chmod(filepath.Join(r.dir, "scripts/release.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	r.write("go.mod", "module agent-watch\n\ngo 1.24.0\n")
	r.write("cmd/aw/main.go", tinyMain)
	r.write(".gitignore", "bin/\n")
	r.write("../bin/gh", stubGh)
	if err := os.Chmod(filepath.Join(r.bin, "gh"), 0o755); err != nil {
		t.Fatal(err)
	}
	r.git("init", "-q", "-b", "main")
	r.git("init", "-q", "--bare", "-b", "main", r.origin)
	r.git("remote", "add", "origin", r.origin)
	r.commit("first")
	r.git("push", "-q", "origin", "main")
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

// try runs a command in the repo with the stub gh first, and nothing of a make that runs this test.
func (r *repo) try(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = r.dir
	for _, kv := range os.Environ() {
		switch k, _, _ := strings.Cut(kv, "="); k {
		case "PATH", "MAKEFLAGS", "MFLAGS", "MAKELEVEL", "MAKEOVERRIDES", "VERSION", "DRY_RUN":
		default:
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "PATH="+r.bin+":"+os.Getenv("PATH"))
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

// state is everything a refused or dry release must leave alone.
func (r *repo) state() string {
	r.t.Helper()
	return r.git("for-each-ref") + "\n" + r.git("ls-remote", r.origin) + "\n" + r.git("status", "--porcelain")
}

func (r *repo) gh() string {
	b, _ := os.ReadFile(filepath.Join(r.bin, "gh.log"))
	return string(b)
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

func TestRelease(t *testing.T) {
	r := newRepo(t)
	before := r.state()
	out := r.do("make", "release", "VERSION=v0.2.0", "DRY_RUN=1")
	for _, step := range []string{"make test", "git tag -a v0.2.0", "make build", "git push origin refs/tags/v0.2.0", "gh release create v0.2.0"} {
		if !strings.Contains(out, step) {
			t.Errorf("the dry run doesn't name %q:\n%s", step, out)
		}
	}
	if r.state() != before || strings.Contains(r.gh(), "release") {
		t.Fatalf("the dry run changed something:\n%s\n%s", r.state(), r.gh())
	}
	if _, err := os.Stat(filepath.Join(r.dir, "bin")); err == nil {
		t.Fatal("the dry run built")
	}

	r.do("make", "release", "VERSION=v0.2.0")
	head := r.git("rev-parse", "HEAD")
	if got := r.git("ls-remote", r.origin, "refs/tags/v0.2.0^{}"); !strings.HasPrefix(got, head) {
		t.Errorf("the tag at origin: %q, want %s", got, head)
	}
	if got := r.do("bin/aw"); got != "aw v0.2.0 (commit "+head+")" {
		t.Errorf("the released binary: %q", got)
	}
	log := r.gh()
	for _, want := range []string{"release create v0.2.0 ", "--generate-notes", "--verify-tag", "--repo " + r.origin, "bin/aw-"} {
		if !strings.Contains(log, want) {
			t.Errorf("gh wasn't given %q:\n%s", want, log)
		}
	}
	asset, _ := filepath.Glob(filepath.Join(r.dir, "bin/aw-*"))
	if len(asset) != 1 {
		t.Fatalf("the attached binary: %v", asset)
	}
	if got := r.do(asset[0]); !strings.HasPrefix(got, "aw v0.2.0 ") {
		t.Errorf("the attached binary: %q", got)
	}
}

// Every refusal leaves tags, origin and GitHub as they were.
func TestReleaseRefuses(t *testing.T) {
	for name, c := range map[string]struct {
		version, says string
		setup         func(r *repo)
	}{
		"no version":      {"", "vX.Y.Z", nil},
		"no v":            {"0.2.0", "vX.Y.Z", nil},
		"two numbers":     {"v0.2", "vX.Y.Z", nil},
		"leading zero":    {"v0.02.0", "vX.Y.Z", nil},
		"suffix":          {"v0.2.0-3-gabc1234", "vX.Y.Z", nil},
		"tag here":        {"v0.2.0", "already", func(r *repo) { r.git("tag", "v0.2.0") }},
		"tag at origin":   {"v0.2.0", "already exists at origin", func(r *repo) { r.git("push", "-q", "origin", "HEAD:refs/tags/v0.2.0") }},
		"other branch":    {"v0.2.0", "not on main", func(r *repo) { r.git("checkout", "-q", "-b", "topic") }},
		"detached":        {"v0.2.0", "not on main", func(r *repo) { r.git("checkout", "-q", "--detach") }},
		"changed file":    {"v0.2.0", "not clean", func(r *repo) { r.write("go.mod", "module agent-watch\n\ngo 1.24\n") }},
		"untracked file":  {"v0.2.0", "not clean", func(r *repo) { r.write("left.txt", "x") }},
		"ahead of origin": {"v0.2.0", "origin/main", func(r *repo) { r.commit("not pushed") }},
		"behind origin": {"v0.2.0", "origin/main", func(r *repo) {
			r.commit("x")
			r.git("push", "-q", "origin", "main")
			r.git("reset", "-q", "--hard", "HEAD~1")
		}},
		"no origin":        {"v0.2.0", "origin", func(r *repo) { r.git("remote", "set-url", "origin", r.origin+"-gone") }},
		"gh not signed in": {"v0.2.0", "gh auth", func(r *repo) { r.write("../bin/fail-auth", "") }},
		"failing test": {"v0.2.0", "make test", func(r *repo) {
			r.write("cmd/aw/main_test.go", "package main\n\nimport \"testing\"\n\nfunc TestNo(t *testing.T) { t.Fatal(\"no\") }\n")
			r.commit("broken")
			r.git("push", "-q", "origin", "main")
		}},
		"tests leave a file": {"v0.2.0", "not clean", func(r *repo) {
			r.write("cmd/aw/main_test.go", "package main\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestLeaves(t *testing.T) { os.WriteFile(\"left.txt\", nil, 0o644) }\n")
			r.commit("messy")
			r.git("push", "-q", "origin", "main")
		}},
		"origin refuses the tag": {"v0.2.0", "push", func(r *repo) {
			r.write("../origin.git/hooks/pre-receive", "#!/bin/sh\nexit 1\n")
			if err := os.Chmod(filepath.Join(r.origin, "hooks/pre-receive"), 0o755); err != nil {
				r.t.Fatal(err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			if c.setup != nil {
				c.setup(r)
			}
			refs := func() string { return r.git("for-each-ref") + r.git("ls-remote", r.origin) }
			before := refs()
			out, err := r.try("make", "release", "VERSION="+c.version)
			if err == nil || !strings.Contains(out, "release: ") || !strings.Contains(out, c.says) {
				t.Errorf("want a refusal with %q, got %v:\n%s", c.says, err, out)
			}
			if after := refs(); after != before {
				t.Errorf("tags or origin changed:\n%s\nwas\n%s", after, before)
			}
			if strings.Contains(r.gh(), "release") {
				t.Errorf("gh was asked for a release:\n%s", r.gh())
			}
		})
	}
}

// When only GitHub's part fails, the tag is out: say how to finish, since a second run is refused.
func TestReleaseGhFails(t *testing.T) {
	r := newRepo(t)
	r.write("../bin/fail-release", "")
	out, err := r.try("make", "release", "VERSION=v0.2.0")
	if err == nil || !strings.Contains(out, "is pushed") || strings.Count(out, "gh release create v0.2.0") < 2 {
		t.Errorf("want the command to finish with, got %v:\n%s", err, out)
	}
}
