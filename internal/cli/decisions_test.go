package cli

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/decisions"
)

// D198 (scheduled-jobs S6): aw decisions works out what only the human can decide, each with its
// command: commits on the integration branch its upstream lacks, a merge aw refused by its rules,
// an open PR whose branch is merged. gh is asked only for a GitHub remote; aw never acts on
// GitHub itself. A decision keeps its age across runs and goes once settled.
func TestDecisions(t *testing.T) {
	t.Parallel()
	e := gitProject(t)
	bare := filepath.Join(t.TempDir(), "github.com", "acme", "app.git")
	e.git(e.root, "init", "-q", "--bare", "-b", "main", bare)
	e.git(e.root, "remote", "add", "origin", bare)
	e.git(e.root, "push", "-q", "-u", "origin", "main")
	gh := "[]"
	var ghErr error
	e.respond = func(argv []string) ([]byte, error) {
		if argv[0] == "gh" {
			return []byte(gh), ghErr
		}
		return nil, nil
	}
	if out := e.run("", "decisions"); !strings.Contains(out, "Needs you: nothing.") {
		t.Fatalf("none:\n%s", out)
	}

	e.toReview()
	e.run("reviewer", "mail", "reply", "latest", "--kind", "approved", "-m", "LGTM")
	e.commit(e.worktree("builder-1"), ".github/workflows/ci.yml", "on: push\n", "ci")
	p := e.project()
	tk, _ := p.Tasks.Get("T-1")
	if m := p.autoMerge(tk); m.Refused == "" {
		t.Fatalf("not refused: %+v", m)
	}
	e.commit(e.root, "a.txt", "a\n", "one")
	merged := e.git(e.root, "rev-parse", "HEAD")
	e.commit(e.root, "b.txt", "b\n", "two")
	gh = `[{"number":605,"headRefName":"aw/x","headRefOid":"` + merged + `"},{"number":606,"headRefName":"aw/t-1","headRefOid":"` +
		e.git(e.worktree("builder-1"), "rev-parse", "HEAD") + `"}]`
	out := e.run("", "decisions")
	for _, want := range []string{"Needs you (3):", "main is 2 commits ahead of origin/main", "git push origin main",
		"T-1 not merged by rules", ".github/workflows/ci.yml", "aw merge T-1", "close #605", "gh pr close 605"} {
		if !strings.Contains(out, want) {
			t.Fatalf("decisions lack %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "606") {
		t.Fatalf("an unmerged PR is no decision:\n%s", out)
	}
	var l decisions.List
	if err := json.Unmarshal([]byte(e.run("", "decisions", "--json")), &l); err != nil || len(l.Decisions) != 3 ||
		l.Decisions[1].Key != "merge:T-1" || l.Decisions[2].Key != "pr:605" || l.Decisions[0].Since.IsZero() {
		t.Fatalf("json: %v %+v", err, l)
	}
	e.clk = e.clk.Add(26 * time.Hour)
	if out := e.run("", "decisions"); strings.Count(out, "26h") != 3 {
		t.Fatalf("a day later, the same decisions with their age:\n%s", out)
	}
	// :decisions shows the last list worked out, without running git or gh itself.
	e.ran = nil
	if s := load(t, e.backend("")); len(s.Decisions) != 3 || s.Decisions[1].Command != "aw merge T-1" || !strings.HasPrefix(s.Decisions[0].Age, "26h") {
		t.Fatalf("TUI decisions: %+v", s.Decisions)
	}
	for _, argv := range e.ran {
		if argv[0] == "gh" {
			t.Fatal("the TUI asked gh")
		}
	}

	// Pushed, and gh fails: the push goes, the PR isn't checked (said once), the merge stays.
	e.git(e.root, "push", "-q")
	ghErr = errors.New("gh: not logged in")
	out = e.run("", "decisions")
	if !strings.Contains(out, "Needs you (1):") || !strings.Contains(out, "aw merge T-1") || strings.Count(out, "PRs not checked") != 1 {
		t.Fatalf("after the push, gh down:\n%s", out)
	}
	// Not on GitHub: gh isn't asked at all.
	e.git(e.root, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "elsewhere.git"))
	e.ran = nil
	out = e.run("", "decisions")
	for _, argv := range e.ran {
		if argv[0] == "gh" {
			t.Fatalf("gh asked about a remote that isn't GitHub: %v", argv)
		}
	}
	if strings.Contains(out, "PRs not checked") {
		t.Fatalf("no note without GitHub:\n%s", out)
	}
}
