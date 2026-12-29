package cli

import (
	"errors"
	"fmt"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"strings"

	"agent-watch/internal/mail"
	"agent-watch/internal/remote"
)

// A bug's fix leaves a test behind that fails without it (D236). Whether it does is the reviewer's to
// judge. aw only says when a branch changes no file that looks like a test.

// testDirs are the directories whose files all count as tests, whatever their case.
var testDirs = []string{"test", "tests", "__tests__", "testdata", "e2e"}

// testNames are the file names that count as tests. Those that go by a capital letter count for
// languages that name their classes so.
var testNames = []*regexp.Regexp{
	regexp.MustCompile(`(^|[._-])tests?[._-]`),          // x_test.go, test_x.py, x.test.ts, test-x.sh, tests.py
	regexp.MustCompile(`[._-]spec\.(rb|[cm]?[jt]sx?)$`), // x_spec.rb, x.spec.ts
	regexp.MustCompile(`\.cy\.[cm]?[jt]sx?$`),           // Cypress
	regexp.MustCompile(`\.(bats|feature)$`),             // shell, Gherkin
	regexp.MustCompile(`(^Test[A-Z0-9]\w*|[a-z0-9](Tests?|TestCase|Spec|IT))\.(java|kts?|groovy|scala|cs|fs|vb|swift|php|mm?|cc|cpp|cxx|h)$`),
}

// testFile reports whether file, a path in the repository, looks like a test.
func testFile(file string) bool {
	dir, name := path.Split(file)
	if strings.HasSuffix(strings.ToLower(name), ".md") {
		return false // about tests
	}
	for _, d := range strings.Split(strings.ToLower(dir), "/") {
		if slices.Contains(testDirs, d) {
			return true
		}
	}
	return slices.ContainsFunc(testNames, func(re *regexp.Regexp) bool { return re.MatchString(name) })
}

// flagNoTest adds a line to m if it asks for the review of a bug whose branch changes no test file. A
// remote builder's checks block counts too: its Loop ran it. What can't be read isn't flagged, and
// nothing here stops the send.
func (p *project) flagNoTest(m *mail.Message) {
	if m.Kind != "review-request" || m.Task == "" {
		return
	}
	t, err := p.Tasks.Get(m.Task)
	if err != nil || t.Type != "bug" || t.Branch == "" {
		return
	}
	if a, ok := p.Config.Agent(t.Owner); ok && a.Remote() && remote.HasChecks(t.Body) {
		return
	}
	integ := p.Config.Settings.IntegrationBranch
	out, err := exec.Command("git", "-C", p.Root, "diff", "--name-only", "-z", "--diff-filter=d", integ+"...refs/heads/"+t.Branch, "--").Output()
	if err != nil || slices.ContainsFunc(strings.Split(string(out), "\x00"), testFile) {
		return
	}
	// D239: work that was merged and reverted isn't in the diff, but comes back with the merge.
	reverts, err := p.takenOut(t, "refs/heads/"+integ)
	if err != nil {
		return
	}
	if back, err := p.putBackFiles(reverts); err != nil || slices.ContainsFunc(back, testFile) {
		return
	}
	m.Body = strings.TrimRight(m.Body, "\n") + fmt.Sprintf("\n\n[aw] %s is a bug, and its branch changes no file that looks like a test, compared with %s.\n", t.ID, integ)
}

// withChecks adds the commands that show a bug to its text. They are text: aw doesn't run them, and
// they aren't a checks block, which would take the place of a remote builder's own checks.
func withChecks(body string, checks []string) (string, error) {
	if len(checks) == 0 {
		return body, nil
	}
	if body = strings.TrimRight(body, "\n"); body != "" {
		body += "\n\n"
	}
	body += "Check, which fails now and has to pass with the fix:\n"
	for _, c := range checks {
		if c = strings.TrimSpace(c); c == "" {
			return "", errors.New("--check is empty: give the command that shows the bug")
		}
		body += "\n    " + strings.ReplaceAll(c, "\n", "\n    ") + "\n"
	}
	return body, nil
}
