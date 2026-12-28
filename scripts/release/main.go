// Command release makes a release of aw, for the human: make release BUMP=minor|patch, or
// VERSION=vX.Y.Z[-rc.N]. The strategy it keeps to is in docs/RELEASING.md (D231).
//
// It takes make's variables from the environment. Only the standard library, so that its tests can
// run it in a throwaway repo.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
)

const (
	newBin    = "bin/aw"
	notesFile = "bin/release-notes.md" // for gh; bin/ is ignored, so it doesn't make the checkout dirty
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "release:", err)
		os.Exit(1)
	}
}

// own are the variables of this make, which the makes and tests it starts must not see.
var own = []string{"VERSION", "BUMP", "NOTES", "DRY_RUN", "YES", "MAKEFLAGS", "MFLAGS", "MAKELEVEL", "MAKEOVERRIDES", "AW_HOME"}

func command(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); !slices.Contains(own, k) {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	return cmd
}

// output runs a command that only reads.
func output(name string, args ...string) (string, error) {
	out, err := command(name, args...).Output()
	var x *exec.ExitError
	if errors.As(err, &x) {
		err = fmt.Errorf("%s %s: %s", name, args[0], strings.TrimSpace(string(x.Stderr)))
	}
	return strings.TrimSpace(string(out)), err
}

// step says a command and, unless this is a dry run, runs it.
func (r *release) step(name string, args ...string) error {
	fmt.Println("+ " + line(name, args...))
	if r.dry {
		return nil
	}
	cmd := command(name, args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", line(name, args...), err)
	}
	return nil
}

func line(name string, args ...string) string {
	words := []string{name}
	for _, a := range args {
		if strings.Contains(a, " ") {
			a = "'" + a + "'"
		}
		words = append(words, a)
	}
	return strings.Join(words, " ")
}

// flag reads an on/off variable: DRY_RUN=0 is off.
func flag(name string) (bool, error) {
	switch v := strings.ToLower(os.Getenv(name)); v {
	case "", "0", "no", "false":
		return false, nil
	case "1", "yes", "true":
		return true, nil
	default:
		return false, fmt.Errorf("%s=%s: want 1 or 0", name, v)
	}
}

type release struct {
	dry, yes bool
	version  version
	head     string // the commit released
	repo     string // origin's URL
	tagged   bool   // the tag is at origin already: this finishes a release
	draft    bool   // GitHub has a draft that an earlier try left
}

func run() error {
	if a := os.Getenv("AW_AGENT"); a != "" {
		return fmt.Errorf("AW_AGENT=%s: releasing is for the human", a)
	}
	r := &release{}
	var err error
	if r.dry, err = flag("DRY_RUN"); err != nil {
		return err
	}
	if r.yes, err = flag("YES"); err != nil {
		return err
	}
	var text []byte
	if f := os.Getenv("NOTES"); f != "" {
		if text, err = os.ReadFile(f); err != nil {
			return fmt.Errorf("NOTES: %w", err)
		}
	}
	if r.head, err = checkout(); err != nil {
		return err
	}
	tags, err := r.origin()
	if err != nil {
		return err
	}
	if r.version, err = choose(os.Getenv("VERSION"), os.Getenv("BUMP"), tags); err != nil {
		return err
	}
	if r.tagged = slices.Contains(tags, r.version); r.tagged {
		at, err := output("git", "rev-parse", r.version.String()+"^{commit}")
		if err != nil {
			return err
		}
		if at != r.head {
			return fmt.Errorf("tag %s already exists, on %.7s and not on %.7s. A published tag is never moved: take a higher version", r.version, at, r.head)
		}
	}
	last, hasLast := previous(r.version, tags)
	commits, err := since(last, hasLast)
	if err != nil {
		return err
	}
	if len(commits) == 0 && !r.tagged {
		return fmt.Errorf("nothing is new since %s. If its GitHub release is missing, finish it with make release VERSION=%s", last, last)
	}
	if err := r.askGitHub(); err != nil {
		return err
	}

	n := gather(commits)
	body := n.markdown(string(text))
	kind, after := "release", "the first one: everything on main so far"
	if r.version.rc > 0 {
		kind = "release candidate, a prerelease on GitHub"
	}
	if hasLast {
		after = "since " + last.String()
	}
	fmt.Printf("%s: %s\non %.7s, %s\n\n%s\n", r.version, kind, r.head, after, body)
	if r.tagged {
		fmt.Printf("The tag is at origin already: this finishes its GitHub release.\n\n")
	}
	warnUnchecked(n.tasks)
	if !r.dry {
		if err := r.confirm(); err != nil {
			return err
		}
	}
	return r.publish(body)
}

// checkout is main's commit, if main is checked out and clean.
func checkout() (string, error) {
	if b, _ := output("git", "symbolic-ref", "-q", "--short", "HEAD"); b != "main" {
		return "", errors.New("not on main")
	}
	dirty, err := output("git", "status", "--porcelain")
	if err != nil {
		return "", err
	}
	if dirty != "" {
		return "", errors.New("the checkout is not clean:\n" + dirty)
	}
	return output("git", "rev-parse", "HEAD")
}

// refs maps ref names to objects, from lines with the object first.
func refs(out string) map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) == 2 {
			m[f[1]] = f[0]
		}
	}
	return m
}

// origin checks main and the release tags against origin itself, since a tracking ref may be old
// and a dry run shouldn't fetch. It returns the release tags.
func (r *release) origin() ([]version, error) {
	var err error
	if r.repo, err = output("git", "remote", "get-url", "origin"); err != nil {
		return nil, err
	}
	out, err := output("git", "ls-remote", "origin", "refs/heads/main", "refs/tags/v*")
	if err != nil {
		return nil, fmt.Errorf("can't read origin: %w", err)
	}
	there := refs(out)
	if there["refs/heads/main"] != r.head {
		return nil, errors.New("main is not equal to origin/main: pull or push first")
	}
	if out, err = output("git", "for-each-ref", "--format=%(objectname) %(refname)", "refs/tags"); err != nil {
		return nil, err
	}
	here := refs(out)
	var tags []version
	for ref, obj := range there {
		name := strings.TrimPrefix(ref, "refs/tags/")
		v, ok := parse(name)
		if !ok {
			continue
		}
		switch here[ref] {
		case obj:
			tags = append(tags, v)
		case "":
			return nil, fmt.Errorf("tag %s is only at origin: git fetch --tags origin", name)
		default:
			return nil, fmt.Errorf("tag %s is not the same here and at origin", name)
		}
	}
	for ref := range here {
		name := strings.TrimPrefix(ref, "refs/tags/")
		if _, ok := parse(name); ok && there[ref] == "" {
			return nil, fmt.Errorf("tag %s is only here, so it was never published: git tag -d %s, then run this again", name, name)
		}
	}
	return tags, nil
}

// since is the commits after last, oldest first; all of them when there is no last.
func since(last version, has bool) ([]commit, error) {
	span := "HEAD"
	if has {
		span = last.String() + "..HEAD"
	}
	main, err := output("git", "rev-list", "--first-parent", span)
	if err != nil {
		return nil, err
	}
	onMain := map[string]bool{}
	for _, sha := range strings.Fields(main) {
		onMain[sha] = true
	}
	out, err := output("git", "log", "--topo-order", "--reverse", "--format=%H %s", span)
	if err != nil || out == "" {
		return nil, err
	}
	var cs []commit
	for _, l := range strings.Split(out, "\n") {
		sha, subject, _ := strings.Cut(l, " ")
		cs = append(cs, commit{sha, subject, onMain[sha]})
	}
	return cs, nil
}

// askGitHub checks gh and that this version has no release yet.
func (r *release) askGitHub() error {
	if _, err := output("gh", "auth", "status"); err != nil {
		return fmt.Errorf("gh can't sign in to GitHub, see gh auth status: %w", err)
	}
	out, err := output("gh", "release", "view", r.version.String(), "--repo", r.repo, "--json", "isDraft")
	if err != nil {
		if strings.Contains(err.Error(), "release not found") {
			return nil
		}
		return fmt.Errorf("can't ask GitHub for a release %s: %w", r.version, err)
	}
	var rel struct{ IsDraft bool }
	if err := json.Unmarshal([]byte(out), &rel); err != nil {
		return fmt.Errorf("gh release view: %w", err)
	}
	if !rel.IsDraft {
		return fmt.Errorf("%s is already released", r.version)
	}
	if !r.tagged {
		return fmt.Errorf("GitHub has a draft for %s, which has no tag yet: delete the draft first", r.version)
	}
	r.draft = true
	return nil
}

// warnUnchecked names the tasks that qa hasn't passed. It is a warning: the human decides.
func warnUnchecked(tasks []task) {
	if len(tasks) == 0 {
		return
	}
	state := map[string]string{}
	var board []struct{ ID, State string }
	out, err := output("go", "run", "./cmd/aw", "task", "list", "--json")
	if err == nil {
		err = json.Unmarshal([]byte(out), &board)
	}
	if err != nil {
		fmt.Printf("WARNING: the board can't be read, so whether these tasks are checked isn't known: %v\n\n", err)
		return
	}
	for _, t := range board {
		state[t.ID] = t.State
	}
	var lines []string
	for _, t := range tasks {
		switch s := state[t.id]; s {
		case "qa-passed", "accepted":
		case "":
			lines = append(lines, "  "+t.id+" (not on the board): "+t.title)
		default:
			lines = append(lines, "  "+t.id+" ("+s+"): "+t.title)
		}
	}
	if len(lines) > 0 {
		fmt.Printf("WARNING: not checked yet, neither qa-passed nor accepted (%d of %d tasks):\n%s\n\n", len(lines), len(tasks), strings.Join(lines, "\n"))
	}
}

func (r *release) confirm() error {
	if r.yes {
		return nil
	}
	noOne := errors.New("no terminal to ask on, nothing was changed: YES=1 releases without asking")
	if st, err := os.Stdin.Stat(); err != nil || st.Mode()&os.ModeCharDevice == 0 {
		return noOne
	}
	fmt.Printf("Release %s? [y/N] ", r.version)
	answer, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if errors.Is(err, io.EOF) && answer == "" { // /dev/null is a character device too
		fmt.Println()
		return noOne
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return nil
	}
	return errors.New("stopped, nothing was changed")
}

// publish does the steps, or in a dry run says them.
func (r *release) publish(body string) error {
	v := r.version.String()
	if err := r.step("make", "test"); err != nil {
		return err
	}
	if !r.dry { // the tests may have left something, or someone committed meanwhile
		if now, err := checkout(); err != nil {
			return fmt.Errorf("after the tests: %w", err)
		} else if now != r.head {
			return errors.New("main moved while the tests ran")
		}
	}
	if !r.tagged {
		if err := r.step("git", "tag", "-a", v, "-m", "aw "+v, r.head); err != nil {
			return err
		}
	}
	asset, err := r.build() // after the tag, so that the build says it
	if err == nil && !r.tagged {
		err = r.push()
	}
	var unsure errUnsure
	if err != nil && !r.tagged && !errors.As(err, &unsure) {
		if _, e := output("git", "tag", "-d", v); e != nil {
			return fmt.Errorf("%w\nand the local tag %s is still there: %v", err, v, e)
		}
		return fmt.Errorf("%w\nNothing was published, and the local tag %s is deleted", err, v)
	}
	if err != nil {
		return err
	}

	if !r.dry {
		if err := os.WriteFile(notesFile, []byte(body), 0o644); err != nil {
			return err
		}
	}
	about := []string{v, "--repo", r.repo, "--title", v, "--notes-file", notesFile}
	if r.version.rc > 0 {
		about = append(about, "--prerelease")
	}
	steps := [][]string{append(append([]string{"release", "create"}, about...), "--verify-tag", asset)}
	if r.draft {
		steps = [][]string{
			{"release", "upload", v, asset, "--clobber", "--repo", r.repo},
			append(append([]string{"release", "edit"}, about...), "--draft=false"),
		}
	}
	for _, s := range steps {
		if err := r.step("gh", s...); err != nil {
			return fmt.Errorf("%w\nDone: the tests, the build, and tag %s, which is at origin on %.7s. Missing: the GitHub release.\n"+
				"To finish, run make release VERSION=%s again while main is at that commit", err, v, r.head, v)
		}
	}
	if r.dry {
		fmt.Println("Dry run: nothing was changed.")
	} else {
		fmt.Printf("Released %s.\n", v)
	}
	return nil
}

// build makes the binary to attach and checks that it says it is this release.
func (r *release) build() (string, error) {
	asset := newBin + "-" + runtime.GOOS + "-" + runtime.GOARCH
	if err := r.step("make", "build"); err != nil {
		return "", err
	}
	if !r.dry {
		says, err := output(newBin, "--version")
		if err != nil {
			return "", err
		}
		if want := fmt.Sprintf("aw %s (commit %s)", r.version, r.head); says != want {
			return "", fmt.Errorf("the build says %q, not %q", says, want)
		}
	}
	return asset, r.step("cp", newBin, asset)
}

// errUnsure: the tag may or may not be at origin, so it is kept here.
type errUnsure struct{ error }

// push publishes the tag. A push can reach origin and still report an error, so origin is asked.
func (r *release) push() error {
	ref := "refs/tags/" + r.version.String()
	err := r.step("git", "push", "origin", ref)
	if err == nil {
		return nil
	}
	mine, e := output("git", "rev-parse", ref)
	if e != nil {
		return e
	}
	out, e := output("git", "ls-remote", "origin", ref)
	if e != nil {
		return errUnsure{fmt.Errorf("%w\nand origin can't be asked whether it has the tag: %v\nRun this again with VERSION=%s when origin answers", err, e, r.version)}
	}
	if refs(out)[ref] != mine {
		return err
	}
	fmt.Println("The push reported an error, but the tag is at origin: going on.")
	return nil
}
