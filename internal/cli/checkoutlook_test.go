package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// steppedCheckout is a git checkout that stops before it writes each .go file.
type steppedCheckout struct {
	t     *testing.T
	cmd   *exec.Cmd
	ready *os.File // a byte for each file it has come to
	next  *os.File // a line lets it write that file
}

// stepCheckout starts a checkout of ref in dir. A smudge filter, known to this checkout alone, stops it.
func (e *env) stepCheckout(dir, ref string) *steppedCheckout {
	e.t.Helper()
	ready, readyW, err := os.Pipe()
	if err != nil {
		e.t.Fatal(err)
	}
	nextR, next, err := os.Pipe()
	if err != nil {
		e.t.Fatal(err)
	}
	c := &steppedCheckout{t: e.t, ready: ready, next: next}
	c.cmd = exec.Command("git", "-C", dir, "-c", "filter.step.smudge=printf x >&3; read -r _ <&4; cat", "checkout", "-q", "--detach", ref)
	c.cmd.ExtraFiles = []*os.File{readyW, nextR} // 3 and 4
	if err := c.cmd.Start(); err != nil {
		e.t.Fatal(err)
	}
	readyW.Close()
	nextR.Close()
	e.t.Cleanup(func() { next.Close(); c.cmd.Wait(); ready.Close() }) // without next, it runs to its end
	return c
}

// reached waits until the checkout has come to its next file, with those before it written.
func (c *steppedCheckout) reached() {
	c.t.Helper()
	if _, err := c.ready.Read(make([]byte, 1)); err != nil {
		c.t.Fatalf("the checkout ended early: %v", err)
	}
}

func (c *steppedCheckout) write() {
	c.t.Helper()
	if _, err := c.next.WriteString("\n"); err != nil {
		c.t.Fatal(err)
	}
}

// D240 (T-33): the watcher looked while a reviewer's checkout ran, and reported the files that git had
// written so far. A checkout isn't an edit, also when several passes see it get on: here two files
// further each time. (One that gets no further than a file from one pass to the next does look like
// an edit.) An edit of the agent's own
// is still reported, whether it was there before the checkout or is made right after, and alone.
func TestCheckoutIsNoWrite(t *testing.T) {
	t.Parallel()
	for _, edit := range []string{"none", "before", "after"} {
		t.Run(edit, func(t *testing.T) {
			e := gitProject(t)
			files := []string{"a.go", "b.go", "c.go", "d.go", "e.go", "f.go"}
			for _, f := range files {
				e.commit(e.root, f, "package old\n", f)
			}
			if err := os.WriteFile(filepath.Join(e.root, ".git", "info", "attributes"), []byte("*.go filter=step\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			e.run("", "up", "--no-watch", "reviewer")
			e.git(e.root, "switch", "-q", "-c", "feature")
			for _, f := range files {
				e.commit(e.root, f, "package changed\n", f)
			}
			e.git(e.root, "switch", "-q", "main")
			dir := e.worktree("reviewer")
			mine := func() {
				if err := os.WriteFile(filepath.Join(dir, "mine.txt"), []byte("an edit\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			reports := func() (out []string) {
				fs, _ := filepath.Glob(filepath.Join(e.root, ".aw", "mail", "orchestrator", "new", "*"))
				for _, f := range fs {
					if raw, _ := os.ReadFile(f); strings.Contains(string(raw), "outside its writes") {
						out = append(out, string(raw))
					}
				}
				return out
			}
			pass := func(when string) {
				t.Helper()
				e.run("", "watch", "--once")
				for _, m := range reports() {
					if strings.Contains(m, ".go") {
						t.Fatalf("%s, the checkout was reported:\n%s", when, m)
					}
				}
			}

			if edit == "before" {
				mine()
			}
			c := e.stepCheckout(dir, "feature")
			for i := range files {
				c.reached()
				if i%2 == 1 {
					if !strings.Contains(e.git(dir, "status", "--porcelain"), "a.go") {
						t.Fatal("git status doesn't show the checkout: the test proves nothing")
					}
					pass("while it runs")
				}
				c.write()
			}
			if err := c.cmd.Wait(); err != nil {
				t.Fatal(err)
			}
			if edit == "after" {
				mine()
			}
			for range 3 {
				pass("after it")
			}
			got := reports()
			if edit == "none" {
				if len(got) != 0 {
					t.Fatalf("reported: %q", got)
				}
				return
			}
			if len(got) != 1 || !strings.Contains(got[0], "\n  mine.txt\nAsk") {
				t.Fatalf("the edit: %d reports: %q", len(got), got)
			}
		})
	}
}
