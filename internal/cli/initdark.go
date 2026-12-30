package cli

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"agent-watch/internal/config"
	"agent-watch/internal/coxswain"
	"agent-watch/internal/workspace"
)

// darkInit is aw init's --dark and what goes with it (D264).
type darkInit struct {
	on, local     bool
	check, secret string
}

const darkHead = `# agent-watch team configuration: a dark factory (docs/specs/auto-loops.md, A2b).
# %s
[settings]
project = %q
poll_ms = 500
nudge = "idle"
max_hops = 10
integration_branch = %q

`

const darkLoops = `[team]
# Every agent is listed below; none come from persona counts.

# Each task runs as a Loop, from .aw/loops/builder.yaml.
[[agent]]
name    = "cox-builder-1"
persona = "builder"
runtime = "coxswain"

# Reviews each delivered branch in a Loop, from .aw/loops/reviewer.yaml.
[[agent]]
name    = "reviewer"
persona = "reviewer"
runtime = "coxswain"

[coxswain]
context      = %q
namespaces   = [%q]
selector     = %q
repo         = %q
git_remote   = "origin"
git_secret   = %q
%smax_loops    = 1     # tasks a builder works on at once
max_rounds   = 3
review_loops = true

`

const darkTeam = `# aw assigns tasks, so the orchestrator is there for blocked ones.
[team]
product-owner = 1
orchestrator  = 1
builder       = 2
reviewer      = 1
qa            = 1
devops        = 1

`

const darkAuto = `# Sets assign, approve, merge and push to "rules". Set one to "human" to take it back.
[auto]
dark = true
before_merge_check = %q   # on this machine, on a trial merge
max_blocked = 3           # with this many tasks blocked, no more are handed out
%s`

const darkLoopTemplate = `# aw fills in metadata, goal, workspace, delivery and approval%s
spec:
  loop:
    maxSteps: %d
%s  agent:
    model: qwen4-35b-a3b-pool
    modelEndpoint: vllm-qwen36-27b.vllm.svc.cluster.local:8000   # the in-cluster Service, not its LB IP
    endpointSecretRef: aw-model
    tmpSizeLimit: 4Gi
  verify:
    tmpSizeLimit: 8Gi
    preset: none
`

const loopNamespace = "aw-coxswain"

// darkConfig is aw.toml and the Loop templates for aw init --dark, and what to say after it. What it
// can't find out it asks for, rather than write a team that aw up refuses.
func (d Deps) darkConfig(root string, o darkInit) (conf string, loops map[string]string, next string, err error) {
	project := filepath.Base(root)
	check := o.check
	if check == "" {
		if check = mergeCheckFor(root); check == "" {
			return "", nil, "", errors.New("nothing here says how to test the project: give the command each merge must pass, e.g. --check \"go vet ./... && go test ./...\"")
		}
	}
	if strings.ContainsAny(check, "\n\r") {
		return "", nil, "", errors.New("--check must be one line")
	}
	branch, err := workspace.Branch(root)
	if err != nil || branch == "" {
		return "", nil, "", errors.New("it needs a git checkout with a branch checked out: that is what aw merges into and pushes")
	}
	out, err := exec.Command("git", "-C", root, "remote", "get-url", "origin").Output()
	if err != nil {
		return "", nil, "", errors.New("it needs a git remote named origin, to push to")
	}
	isGo := regexp.MustCompile(`(^|[^\w])go (test|vet|build)\b`).MatchString(check)
	unprotect := "# unprotect = [\"go.mod\", \"go.sum\"]   # paths aw protects by itself that tasks may change\n"
	if _, err := os.Stat(filepath.Join(root, "go.mod")); isGo && err != nil {
		unprotect = "unprotect = [\"go.mod\", \"go.sum\"]   # the project has none yet, so a task has to create them\n"
	}
	auto := fmt.Sprintf(darkAuto, check, unprotect)
	if o.local {
		if o.secret != "" {
			return "", nil, "", errors.New("--git-secret is for Loops, not for --local")
		}
		return fmt.Sprintf(darkHead, "Every agent runs on this machine, and nobody has to watch.", project, branch) + darkTeam + auto, nil,
			"  dark mode: from aw up on, aw assigns tasks, merges and pushes " + branch + " by itself\n", nil
	}

	repo, err := httpsRepo(strings.TrimSpace(string(out)))
	if err != nil {
		return "", nil, "", err
	}
	var run coxswain.Runner = execRunner{timeout: 20 * time.Second}
	if d.Run != nil {
		run = runFunc(d.Run)
	}
	raw, err := run.Run([]string{"kubectl", "config", "current-context"})
	ctx := strings.TrimSpace(string(raw))
	if err != nil || ctx == "" {
		return "", nil, "", errors.New("kubectl has no current context, so there is no cluster for the Loops (kubectl config use-context ...), or use --local")
	}
	secret := o.secret
	if secret == "" {
		secret = "git-cred-" + project
	}
	cox := ""
	if path, err := exec.LookPath("kubectl-cox"); err == nil && filepath.IsAbs(path) {
		cox = fmt.Sprintf("cox          = %q   # full path, so it works however aw is started\n", path)
	}
	policy := ""
	if isGo {
		policy = "  policyRefs: [go-toolchain]   # Go module downloads\n"
	}
	loops = map[string]string{
		"builder": fmt.Sprintf(darkLoopTemplate, ".\n# A task body's ```checks block (one command a line) replaces verify.acceptanceChecks.", 120, policy) +
			fmt.Sprintf("    acceptanceChecks:\n      - %q\n", check),
		"reviewer": fmt.Sprintf(darkLoopTemplate, ", and the check that prints the verdict.", 60, policy),
	}
	next = fmt.Sprintf("  dark mode: from aw up on, aw runs Loops on %s, merges, and pushes %s to %s by itself\n", ctx, branch, repo)
	if _, err := run.Run([]string{"kubectl", "--context", ctx, "-n", loopNamespace, "get", "secret", secret, "-o", "name"}); err != nil {
		next += fmt.Sprintf("  first: the Loops need a git token for the repo in the secret %s (namespace %s), and it couldn't be read there\n", secret, loopNamespace)
	}
	if cl, err := config.LoadCluster(config.ClusterPath(d.Getenv)); err == nil && cl.Loops.TokensPerDay == 0 {
		next += "  no daily limit: set tokens_per_day under [loops] in ~/.config/aw/cluster.toml\n"
	}
	return fmt.Sprintf(darkHead, "Every agent is a coxswain Loop on the cluster, and nothing runs in tmux here.", project, branch) +
		fmt.Sprintf(darkLoops, ctx, loopNamespace, "agent-watch/project="+project, repo, secret, cox) + auto, loops, next, nil
}

// mergeCheckFor is the usual test command for what is in root, or "".
func mergeCheckFor(root string) string {
	has := func(n string) bool { _, err := os.Stat(filepath.Join(root, n)); return err == nil }
	switch {
	case has("go.mod"):
		return "go vet ./... && go test ./..."
	case has("Cargo.toml"):
		return "cargo test"
	case has("package.json"):
		return "npm ci && npm test"
	}
	return ""
}

var scpRepo = regexp.MustCompile(`^(?:[^@/]+@)?([^:/]+):([^/].*)$`)

// httpsRepo is a remote's https URL, which the Loops clone with a token; a login in it is left out.
func httpsRepo(s string) (string, error) {
	if u, err := url.Parse(s); err == nil && u.Host != "" {
		switch u.Scheme {
		case "https":
			return "https://" + u.Host + u.Path, nil
		case "ssh":
			return "https://" + u.Hostname() + u.Path, nil
		}
	} else if m := scpRepo.FindStringSubmatch(s); m != nil {
		return "https://" + m[1] + "/" + m[2], nil
	}
	return "", errors.New("origin isn't an https or ssh address, so Loops on the cluster can't clone it")
}
