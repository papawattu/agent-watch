package cli

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"agent-watch/internal/persona"
)

const defaultConfig = `# agent-watch team configuration. See PLAN.md §5.
[settings]
project = %q
poll_ms = 500
nudge = "idle"              # off | idle | always
max_hops = 10
integration_branch = "main"

# persona = how many agents. One agent is named after its persona; several are numbered (builder-1, builder-2).
[team]
product-owner = 1
orchestrator  = 1
architect     = 1
builder       = 2
reviewer      = 1
qa            = 1
devops        = 1

# Override or add single agents:
# [[agent]]
# name    = "builder-ui"
# persona = "builder"
# cwd     = "./web"
# model   = "claude-opus-5-5"

# Capacity (docs/specs/subagents.md): how many requests at once a serving endpoint (a pi provider,
# or "anthropic") takes before it slows down. The watcher holds mail and work nudges while an
# agent's endpoint is full; mail from the human always goes out. Without an entry, a local
# endpoint (a private or loopback baseUrl in pi's models.json) gets 1 slot; a hosted one has no limit.
# [endpoints.vllm]
# slots = 2
#
# A pool spreads agents over interchangeable models: a persona harness with model "pool:qwen"
# starts on the member with the fewest agents.
# [pools]
# qwen = ["vllm/qwen3.8-27b", "vllm-pi6/qwen3.8-27b"]
#
# aw run sends heavy commands (e2e suites, load tests, browser tests) to a Job on the cluster's
# sandbox nodes instead of this machine: aw run -- make test-e2e. Context, namespace, repo,
# git_remote and git_secret come from [coxswain] unless set here.
# [run]
# image   = "golang:1.26"
# cpu     = "4"
# memory  = "8Gi"
# timeout = "45m"
`

const homeGitignore = `# runtime state; aw.toml and personas/ are meant to be committed
mail/
state/
prompts/
worktrees/
scratch/
notes/
tasks/
logs/
watcher.sock
`

// optionalPersonas are built-in personas no team has by default, so aw init doesn't write them:
// the coach (D203) joins with coach = 1 in [team], from the built-in, or from personas/coach.md
// once it's copied there to edit.
var optionalPersonas = map[string]bool{"coach.md": true}

func initCmd(d Deps) *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Create .aw/ with a default team and editable persona files",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cwd, err := d.Getwd()
			if err != nil {
				return err
			}
			home := filepath.Join(cwd, homeDir)
			if _, err := os.Stat(filepath.Join(home, configFile)); err == nil {
				return fmt.Errorf("already initialised: %s exists", filepath.Join(home, configFile))
			}
			files := map[string][]byte{
				configFile:   []byte(fmt.Sprintf(defaultConfig, filepath.Base(cwd))),
				".gitignore": []byte(homeGitignore),
			}
			builtins := persona.BuiltinFiles()
			names, err := fs.Glob(builtins, "*.md")
			if err != nil {
				return err
			}
			for _, n := range names {
				if optionalPersonas[n] {
					continue
				}
				b, err := fs.ReadFile(builtins, n)
				if err != nil {
					return err
				}
				files[filepath.Join("personas", n)] = b
			}
			for rel, b := range files {
				if err := writeAtomic(filepath.Join(home, rel), b); err != nil {
					return err
				}
			}
			d.remember(home) // D134
			fmt.Fprintf(cmd.OutOrStdout(), "initialised %s\n  edit %s to change the team, personas/*.md to change roles\n  then: aw up\n",
				home, filepath.Join(homeDir, configFile))
			return nil
		},
	}
}
