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
# Cache warmer: a provider forgets a prompt some time after its last use, and an idle agent's next
# turn then pays for its whole context again. With this on, the watcher types a line shortly before
# that into an idle agent with open work, which answers "ok". Every heartbeat costs a cache read of
# the whole context, a little input and a few tokens of output, whether or not the agent works again.
# Worth it for large contexts, 5-minute lifetimes and gaps a little longer than the lifetime; see
# "Cache warmer" in the README, and aw usage for the cold starts you have now. The same table under
# an endpoint ([endpoints.anthropic.cache_warmer]) or an [[agent]] overrides it there.
# [cache_warmer]
# on          = true
# max_beats   = 3       # in a row, without work in between; default 3 on 1h or more, 10 on less
# min_context = 50000   # tokens; leave smaller contexts alone
# max_context = 200000  # 0 = no limit; default: where the harness compacts an idle conversation itself
# margin      = "5m"    # before the lifetime ends; default a twelfth of it, 1m to 5m
# [endpoints.anthropic]
# cache_life = "1h"     # only to override what the transcript says
# [endpoints.openai]    # a provider used through pi: by its own documentation
# cache_life = "30m"    # GPT-5.6 and later (developers.openai.com, prompt caching, read 2026-12-29)
# [endpoints.my-llama]  # a local server: only when it forgets by time, as llama.cpp does with
# cache_life = "15m"    #   --sleep-idle-seconds; most drop a prompt only when they need the room
#
# A pool spreads agents over interchangeable models: a persona harness with model "pool:qwen"
# starts on the member with the fewest agents.
# [pools]
# qwen = ["vllm/qwen4-35b-a3b-pool", "vllm-pi6/qwen4-35b-a3b-pi6"]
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
	var dark darkInit
	c := &cobra.Command{
		Use:   "init",
		Short: "Create .aw/ with a default team and editable persona files",
		Long: "Creates .aw/ with a team of local agents and editable persona files.\n\n" +
			"--dark sets up a team that runs with nobody watching: aw assigns ready tasks, approves plans that pass its\n" +
			"rules, merges after a check, and pushes the integration branch. Every agent is a coxswain Loop on the\n" +
			"cluster of the current kubectl context; with --local they are agents on this machine instead.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cwd, err := d.Getwd()
			if err != nil {
				return err
			}
			home := filepath.Join(cwd, homeDir)
			if _, err := os.Stat(filepath.Join(home, configFile)); err == nil {
				return fmt.Errorf("already initialised: %s exists", filepath.Join(home, configFile))
			}
			conf, next := fmt.Sprintf(defaultConfig, filepath.Base(cwd)), ""
			loops := map[string]string{}
			if dark.on {
				if conf, loops, next, err = d.darkConfig(cwd, dark); err != nil {
					return fmt.Errorf("aw init --dark: %w", err)
				}
			} else if dark.check != "" || dark.secret != "" {
				return fmt.Errorf("--check and --git-secret are for --dark")
			}
			files := map[string][]byte{
				configFile:   []byte(conf),
				".gitignore": []byte(homeGitignore),
			}
			for n, y := range loops {
				files[filepath.Join("loops", n+".yaml")] = []byte(y)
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
			fmt.Fprint(cmd.OutOrStdout(), next)
			return nil
		},
	}
	c.Flags().BoolVar(&dark.on, "dark", false, "run with nobody watching, every agent a coxswain Loop")
	c.Flags().BoolVar(&dark.local, "local", false, "agents on this machine (the default without --dark)")
	c.Flags().StringVar(&dark.check, "check", "", "with --dark: the command each merge must pass (default: by the project's files)")
	c.Flags().StringVar(&dark.secret, "git-secret", "", "with --dark: the cluster's secret with the repo's git token (default git-cred-<project>)")
	return c
}
