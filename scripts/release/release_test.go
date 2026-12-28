package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/testenv"
)

// repo is a throwaway aw: the real Makefile, version package and release command around a tiny
// main, with a bare repo as origin and a stub gh. Nothing here knows the real remote.
type repo struct {
	t                *testing.T
	dir, origin, bin string
}

// tinyMain is as much of aw as a release needs: its version, and a board from bin/board.json.
const tinyMain = `package main

import (
	"fmt"
	"os"

	"agent-watch/internal/version"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "task" {
		b, err := os.ReadFile("bin/board.json")
		if err != nil {
			fmt.Fprintln(os.Stderr, "no board here")
			os.Exit(1)
		}
		fmt.Println(string(b))
		return
	}
	fmt.Println(version.Get())
}
`

// The stub gh logs its arguments and remembers each tag's release. Files beside it make it fail.
const stubGh = `#!/bin/sh
here=$(dirname "$0")
echo "$*" >>"$here/gh.log"
view="$here/view-$3"
case "$1 $2" in
"auth status")
	[ ! -e "$here/fail-auth" ] ;;
"release view")
	if [ -e "$here/fail-view" ]; then echo "error connecting to api.github.com" >&2; exit 1; fi
	if [ ! -e "$view" ]; then echo "release not found" >&2; exit 1; fi
	cat "$view" ;;
"release upload")
	;;
"release create"|"release edit")
	if [ -e "$here/leave-draft" ]; then echo '{"isDraft":true}' >"$view"; fi
	if [ -e "$here/fail-release" ]; then echo "HTTP 502" >&2; exit 1; fi
	echo '{"isDraft":false}' >"$view"
	while [ $# -gt 0 ]; do
		if [ "$1" = --notes-file ]; then cp "$2" "$here/notes.md"; fi
		shift
	done ;;
*)
	echo "the stub doesn't know $*" >&2; exit 1 ;;
esac
`

// The stub git is git, but a push may report an error after it reached origin, or take origin away.
const stubGit = `#!/bin/sh
here=$(dirname "$0")
if [ "$1" = push ] && [ -e "$here/fail-push" ]; then
	REALGIT "$@"
	. "$here/fail-push"
	exit 1
fi
exec REALGIT "$@"
`

func newRepo(t *testing.T) *repo {
	t.Helper()
	if testing.Short() {
		t.Skip("runs make and go in a throwaway repo")
	}
	t.Parallel()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	top := t.TempDir()
	r := &repo{t, filepath.Join(top, "work"), filepath.Join(top, "origin.git"), filepath.Join(top, "bin")}
	for _, f := range []string{"Makefile", "internal/version/version.go", "scripts/release/main.go", "scripts/release/notes.go", "scripts/release/version.go"} {
		b, err := os.ReadFile(filepath.Join("../..", f))
		if err != nil {
			t.Fatal(err)
		}
		r.write(f, string(b))
	}
	r.write("go.mod", "module agent-watch\n\ngo 1.24.0\n")
	r.write("cmd/aw/main.go", tinyMain)
	r.write(".gitignore", "bin/\n")
	r.stub("gh", stubGh)
	r.stub("git", strings.ReplaceAll(stubGit, "REALGIT", real))
	r.git("init", "-q", "-b", "main")
	r.git("init", "-q", "--bare", "-b", "main", r.origin)
	r.git("remote", "add", "origin", r.origin)
	r.commit("first")
	r.push()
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

// stub puts a file beside the stub gh: a command, or one that tells it to fail.
func (r *repo) stub(name, text string) {
	r.t.Helper()
	r.write("../bin/"+name, text)
	if err := os.Chmod(filepath.Join(r.bin, name), 0o755); err != nil {
		r.t.Fatal(err)
	}
}

func (r *repo) unstub(name string) {
	r.t.Helper()
	if err := os.Remove(filepath.Join(r.bin, name)); err != nil {
		r.t.Fatal(err)
	}
}

// command has the stubs first on PATH, and nothing of the agent or the make that runs this test.
func (r *repo) command(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.Dir = r.dir
	for _, kv := range os.Environ() {
		switch k, _, _ := strings.Cut(kv, "="); k {
		case "PATH", "MAKEFLAGS", "MFLAGS", "MAKELEVEL", "MAKEOVERRIDES", "AW_AGENT", "AW_HOME", "VERSION", "BUMP", "NOTES", "DRY_RUN", "YES":
		default:
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "PATH="+r.bin+":"+os.Getenv("PATH"))
	return cmd
}

func (r *repo) git(args ...string) string {
	r.t.Helper()
	out, err := r.command("git", args...).CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r *repo) commit(subject string) {
	r.t.Helper()
	r.git("add", "-A")
	r.git("commit", "-q", "--allow-empty", "-m", subject)
}

func (r *repo) push() { r.t.Helper(); r.git("push", "-q", "origin", "main") }

// merge puts a task on main, as aw merge does.
func (r *repo) merge(id, title string) {
	r.t.Helper()
	r.git("switch", "-q", "-c", "aw/b/"+id)
	r.write(id+".txt", title)
	r.commit(id + ": work on it")
	r.git("switch", "-q", "main")
	r.git("merge", "-q", "--no-ff", "-m", "Merge "+id+": "+title+" (aw/b/"+id+")", "aw/b/"+id)
}

// tag publishes a release by hand.
func (r *repo) tag(names ...string) {
	r.t.Helper()
	for _, n := range names {
		r.git("tag", "-a", n, "-m", "aw "+n)
		r.git("push", "-q", "origin", n)
	}
}

func (r *repo) release(args ...string) (string, error) {
	r.t.Helper()
	out, err := r.command("make", append([]string{"release"}, args...)...).CombinedOutput()
	return string(out), err
}

func (r *repo) released(args ...string) string {
	r.t.Helper()
	out, err := r.release(args...)
	if err != nil {
		r.t.Fatalf("make release %v: %v\n%s", args, err, out)
	}
	return out
}

func (r *repo) refused(says string, args ...string) string {
	r.t.Helper()
	out, err := r.release(args...)
	if err == nil || !strings.Contains(out, "release: ") || !strings.Contains(out, says) {
		r.t.Errorf("make release %v: want a refusal with %q, got %v\n%s", args, says, err, out)
	}
	return out
}

func (r *repo) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(r.bin, name))
	return string(b)
}

// state is what a refused or a dry release must leave alone: tags, branches, origin, the checkout.
func (r *repo) state() string {
	r.t.Helper()
	return r.git("for-each-ref") + "\n" + r.git("ls-remote", r.origin) + "\n" + r.git("status", "--porcelain")
}

// wrote says whether gh was asked to change something.
func (r *repo) wrote() bool {
	log := r.read("gh.log")
	return strings.Contains(log, "release create") || strings.Contains(log, "release edit") || strings.Contains(log, "release upload")
}

func (r *repo) contains(what, text string, wants ...string) {
	r.t.Helper()
	for _, w := range wants {
		if !strings.Contains(text, w) {
			r.t.Errorf("%s lacks %q:\n%s", what, w, text)
		}
	}
}

func (r *repo) binary(want string) {
	r.t.Helper()
	assets, _ := filepath.Glob(filepath.Join(r.dir, "bin/aw-*"))
	if len(assets) != 1 {
		r.t.Fatalf("the binaries to attach: %v", assets)
	}
	out, err := exec.Command(assets[0]).Output()
	if got := string(out); err != nil || got != "aw "+want+" (commit "+r.git("rev-parse", "HEAD")+")\n" {
		r.t.Errorf("the attached binary says %q, %v", got, err)
	}
}

// The first release: no tag yet, a dry run that changes nothing, then the real one.
func TestFirstRelease(t *testing.T) {
	r := newRepo(t)
	r.merge("T-1", "One")
	r.push()
	r.write("bin/board.json", `[{"id":"T-1","state":"accepted"}]`)
	text := filepath.Join(r.bin, "text.md")
	r.stub("text.md", "It's the first.\n")
	r.refused("give VERSION", "BUMP=minor")

	before := r.state()
	out := r.released("VERSION=v0.2.0", "DRY_RUN=1", "NOTES="+text)
	r.contains("the dry run", out, "v0.2.0: release\n", "the first one", "It's the first.", "- T-1: One",
		"+ make test", "+ git tag -a v0.2.0", "+ make build", "+ git push origin refs/tags/v0.2.0", "+ gh release create v0.2.0", "nothing was changed")
	if r.state() != before || r.wrote() {
		t.Fatalf("the dry run changed something:\n%s\n%s", r.state(), r.read("gh.log"))
	}
	if files, _ := os.ReadDir(filepath.Join(r.dir, "bin")); len(files) != 1 {
		t.Errorf("the dry run wrote to bin: %v", files)
	}
	if strings.Contains(out, "WARNING") {
		t.Errorf("T-1 is accepted:\n%s", out)
	}

	r.released("VERSION=v0.2.0", "DRY_RUN=0", "YES=1", "NOTES="+text)
	if got, head := r.git("ls-remote", r.origin, "refs/tags/v0.2.0^{}"), r.git("rev-parse", "HEAD"); !strings.HasPrefix(got, head) {
		t.Errorf("the tag at origin: %q, want %s", got, head)
	}
	r.contains("gh's arguments", r.read("gh.log"), "release create v0.2.0 --repo "+r.origin+" --title v0.2.0 --notes-file ", "--verify-tag bin/aw-")
	if strings.Contains(r.read("gh.log"), "--prerelease") {
		t.Errorf("a final release as a prerelease:\n%s", r.read("gh.log"))
	}
	want := "It's the first.\n\n## Tasks\n\n- T-1: One\n\n## Other commits\n\n- first (" + r.git("rev-parse", "--short=7", "HEAD~1") + ")\n"
	if got := r.read("notes.md"); got != want {
		t.Errorf("the notes: %q, want %q", got, want)
	}
	r.binary("v0.2.0")
	if s := r.git("status", "--porcelain"); s != "" {
		t.Errorf("the release left %s", s)
	}
	r.refused("already released", "VERSION=v0.2.0", "YES=1")
	r.refused("nothing is new since v0.2.0", "BUMP=patch", "YES=1")
}

// Both bumps, a candidate, and the final on the candidate's commit.
func TestReleaseInTurn(t *testing.T) {
	r := newRepo(t)
	r.tag("v0.2.0")
	r.merge("T-1", "One")
	r.push()
	r.contains("a patch", r.released("BUMP=patch", "YES=1"), "Released v0.2.1.", "since v0.2.0")

	r.merge("T-2", "Two")
	r.commit("fix a typo")
	r.merge("T-3", "Three")
	r.git("revert", "-m1", "--no-edit", "HEAD")
	r.push()
	r.released("VERSION=v0.3.0-rc.1", "YES=1")
	r.contains("gh's arguments for a candidate", r.read("gh.log"), "release create v0.3.0-rc.1 ", "--prerelease")
	r.contains("the candidate's notes", r.read("notes.md"), "- T-2: Two", "- fix a typo (")
	if n := r.read("notes.md"); strings.Contains(n, "T-1") || strings.Contains(n, "T-3") {
		t.Errorf("released before, or reverted:\n%s", n)
	}
	r.binary("v0.3.0-rc.1")

	r.contains("the final", r.released("BUMP=minor", "YES=1"), "Released v0.3.0.", "since v0.2.1")
	r.contains("the final's notes", r.read("notes.md"), "- T-2: Two", "- fix a typo (")
	r.binary("v0.3.0")
}

// Every refusal leaves the tags, origin and GitHub as they were.
func TestReleaseRefuses(t *testing.T) {
	more := func(r *repo) { r.commit("more"); r.push() }
	for name, c := range map[string]struct {
		args, says string // args beside YES=1
		setup      func(r *repo)
	}{
		"nothing asked":    {"", "BUMP=minor", nil},
		"bad version":      {"VERSION=v0.2", "want vX.Y.Z", nil},
		"too low":          {"VERSION=v0.1.9", "not higher than the newest tag, v0.2.0", func(r *repo) { r.tag("v0.2.0"); more(r) }},
		"tag elsewhere":    {"VERSION=v0.2.0", "never moved", func(r *repo) { r.tag("v0.2.0"); more(r) }},
		"tag only here":    {"VERSION=v0.2.0", "only here", func(r *repo) { r.git("tag", "v0.2.0") }},
		"tag only there":   {"VERSION=v0.3.0", "only at origin", func(r *repo) { r.tag("v0.2.0"); r.git("tag", "-d", "v0.2.0"); more(r) }},
		"tags differ":      {"VERSION=v0.3.0", "not the same", func(r *repo) { r.tag("v0.2.0"); r.git("tag", "-f", "v0.2.0"); more(r) }},
		"another branch":   {"VERSION=v0.2.0", "not on main", func(r *repo) { r.git("switch", "-q", "-c", "topic") }},
		"detached":         {"VERSION=v0.2.0", "not on main", func(r *repo) { r.git("switch", "-q", "--detach") }},
		"changed file":     {"VERSION=v0.2.0", "not clean", func(r *repo) { r.write("go.mod", "module agent-watch\n\ngo 1.24\n") }},
		"untracked file":   {"VERSION=v0.2.0", "not clean", func(r *repo) { r.write("left.txt", "x") }},
		"ahead of origin":  {"VERSION=v0.2.0", "origin/main", func(r *repo) { r.commit("not pushed") }},
		"behind origin":    {"VERSION=v0.2.0", "origin/main", func(r *repo) { more(r); r.git("reset", "-q", "--hard", "HEAD~1") }},
		"no origin":        {"VERSION=v0.2.0", "can't read origin", func(r *repo) { r.git("remote", "set-url", "origin", r.origin+"-gone") }},
		"gh not signed in": {"VERSION=v0.2.0", "gh auth", func(r *repo) { r.stub("fail-auth", "") }},
		"GitHub is away":   {"VERSION=v0.2.0", "can't ask GitHub", func(r *repo) { r.stub("fail-view", "") }},
		"someone's draft":  {"VERSION=v0.2.0", "delete the draft", func(r *repo) { r.stub("view-v0.2.0", `{"isDraft":true}`) }},
		"no such notes":    {"VERSION=v0.2.0 NOTES=gone.md", "NOTES", nil},
		"unclear dry run":  {"VERSION=v0.2.0 DRY_RUN=maybe", "want 1 or 0", nil},
		"failing test": {"VERSION=v0.2.0", "make test", func(r *repo) {
			r.write("cmd/aw/main_test.go", "package main\n\nimport \"testing\"\n\nfunc TestNo(t *testing.T) { t.Fatal(\"no\") }\n")
			more(r)
		}},
		"tests leave a file": {"VERSION=v0.2.0", "after the tests: the checkout is not clean", func(r *repo) {
			r.write("cmd/aw/main_test.go", "package main\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestLeaves(t *testing.T) { os.WriteFile(\"left.txt\", nil, 0o644) }\n")
			more(r)
		}},
		"a build that says something else": {"VERSION=v0.2.0", "the build says", func(r *repo) {
			r.write("cmd/aw/main.go", "package main\n\nfunc main() { println(\"aw\") }\n")
			more(r)
		}},
		"origin refuses the tag": {"VERSION=v0.2.0", "the local tag v0.2.0 is deleted", func(r *repo) {
			r.write("../origin.git/hooks/pre-receive", "#!/bin/sh\nexit 1\n")
			if err := os.Chmod(filepath.Join(r.origin, "hooks/pre-receive"), 0o755); err != nil {
				r.t.Fatal(err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t)
			if c.setup != nil {
				c.setup(r)
			}
			tags := func() string { return r.git("for-each-ref") + "\n" + r.git("ls-remote", r.origin) }
			before := tags()
			r.refused(c.says, append(strings.Fields(c.args), "YES=1")...)
			if after := tags(); after != before {
				t.Errorf("tags or origin changed:\n%s\nwas\n%s", after, before)
			}
			if r.wrote() {
				t.Errorf("gh was asked to change something:\n%s", r.read("gh.log"))
			}
		})
	}
}

// Releasing is the human's: an agent can't, not even with YES=1 or in a dry run.
func TestReleaseNotForAgents(t *testing.T) {
	r := newRepo(t)
	for _, arg := range []string{"YES=1", "DRY_RUN=1"} {
		cmd := r.command("make", "release", "VERSION=v0.2.0", arg)
		cmd.Env = append(cmd.Env, "AW_AGENT=builder-1")
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "for the human") || r.read("gh.log") != "" {
			t.Errorf("%s: %v\n%s", arg, err, out)
		}
	}
}

// Tasks that aren't checked are named, and don't stop the release.
func TestUncheckedTasks(t *testing.T) {
	r := newRepo(t)
	for _, id := range []string{"T-1", "T-2", "T-3", "T-4"} {
		r.merge(id, "Title of "+id)
	}
	r.push()
	r.write("bin/board.json", `[{"id":"T-1","state":"accepted"},{"id":"T-2","state":"in-qa"},{"id":"T-3","state":"qa-passed"},{"id":"T-9","state":"new"}]`)
	out := r.released("VERSION=v0.2.0", "DRY_RUN=1")
	r.contains("the warning", out, "WARNING: not checked yet, neither qa-passed nor accepted (2 of 4 tasks):\n  T-2 (in-qa): Title of T-2\n  T-4 (not on the board): Title of T-4\n\n")
	if err := os.Remove(filepath.Join(r.dir, "bin/board.json")); err != nil {
		t.Fatal(err)
	}
	r.contains("without a board", r.released("VERSION=v0.2.0", "YES=1"), "WARNING: the board can't be read", "no board here", "Released v0.2.0.")
}

// It asks before it does anything; without a terminal it stops.
func TestReleaseAsks(t *testing.T) {
	r := newRepo(t)
	before := r.state()
	r.refused("no terminal", "VERSION=v0.2.0")
	piped := r.command("make", "release", "VERSION=v0.2.0") // a y that nobody typed
	piped.Stdin = strings.NewReader("y\n")
	if out, err := piped.CombinedOutput(); err == nil || !strings.Contains(string(out), "no terminal") || r.state() != before || r.wrote() {
		t.Fatalf("a piped y: %v\n%s", err, out)
	}
	ask := func(answer string) string {
		cmd := r.command("make", "release", "VERSION=v0.2.0")
		tty, err := testenv.StartPTY(cmd)
		if err != nil {
			t.Fatal(err)
		}
		defer tty.Close()
		stop := time.AfterFunc(3*time.Minute, func() { cmd.Process.Kill() })
		defer stop.Stop()
		if _, err := io.WriteString(tty, answer+"\n"); err != nil {
			t.Fatal(err)
		}
		out, _ := io.ReadAll(tty) // ends with EIO
		cmd.Wait()
		return strings.ReplaceAll(string(out), "\r\n", "\n")
	}
	for _, no := range []string{"n", "", "yes please"} {
		out := ask(no)
		r.contains("the answer "+no, out, "Release v0.2.0? [y/N]", "stopped, nothing was changed")
		if strings.Contains(out, "+ make test") || r.state() != before || r.wrote() {
			t.Fatalf("%q didn't stop it:\n%s", no, out)
		}
	}
	r.contains("the answer y", ask("y"), "Release v0.2.0? [y/N]", "Released v0.2.0.")
}

// GitHub fails after the tag is out: the same version again finishes the release, on that commit only.
func TestFinishRelease(t *testing.T) {
	for name, draft := range map[string]bool{"nothing there": false, "a draft there": true} {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t)
			r.tag("v0.1.0")
			r.merge("T-1", "One")
			r.push()
			r.stub("fail-release", "")
			if draft {
				r.stub("leave-draft", "")
			}
			r.refused("Missing: the GitHub release", "BUMP=minor", "YES=1")
			tag := r.git("ls-remote", r.origin, "refs/tags/v0.2.0")
			if tag == "" {
				t.Fatal("the tag isn't at origin")
			}
			r.unstub("fail-release")
			if draft {
				r.unstub("leave-draft")
			}
			r.refused("finish it with make release VERSION=v0.2.0", "BUMP=minor", "YES=1") // no v0.3.0 for the same commit

			out := r.released("VERSION=v0.2.0", "YES=1")
			r.contains("finishing", out, "The tag is at origin already", "since v0.1.0", "Released v0.2.0.")
			if strings.Contains(out, "+ git tag") || strings.Contains(out, "+ git push") || r.git("ls-remote", r.origin, "refs/tags/v0.2.0") != tag {
				t.Errorf("it touched the published tag:\n%s", out)
			}
			if draft {
				r.contains("gh's arguments", r.read("gh.log"), "release upload v0.2.0 bin/aw-", "release edit v0.2.0", "--draft=false")
			}
			r.contains("the notes", r.read("notes.md"), "- T-1: One")
			r.binary("v0.2.0")
			r.refused("already released", "VERSION=v0.2.0", "YES=1")
		})
	}
}

// A push can reach origin and still report an error.
func TestReleasePushUnclear(t *testing.T) {
	r := newRepo(t)
	r.stub("fail-push", "")
	r.contains("the release", r.released("VERSION=v0.2.0", "YES=1"), "the tag is at origin: going on", "Released v0.2.0.")

	r.commit("more")
	r.unstub("fail-push")
	r.push()
	r.stub("fail-push", "mv "+r.origin+" "+r.origin+"-gone\n") // and then origin is gone
	r.refused("origin can't be asked", "VERSION=v0.3.0", "YES=1")
	r.git("rev-parse", "v0.3.0") // kept: it may be at origin, and here it is
	r.unstub("fail-push")
	if err := os.Rename(r.origin+"-gone", r.origin); err != nil {
		t.Fatal(err)
	}
	r.contains("the second try", r.released("VERSION=v0.3.0", "YES=1"), "The tag is at origin already", "Released v0.3.0.")
}
