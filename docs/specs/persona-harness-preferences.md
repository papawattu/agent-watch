# Spec: personas state their preferred harnesses, models, MCP servers and tools

**Status:** decided by the human (2026-12-05). Author: product-owner (coxswain team).

## Problem

A persona's frontmatter can name one `runtime` and one `model`, and only two runtimes exist (`claude-code`, `shell`). The human wants builders and QA on **pi with qwen on vLLM**, and other personas on Claude. They also want each persona to say which MCP servers and tools it gets. Today:

- `runtime`/`model` is a single pair. Model IDs differ across harnesses (`claude-sonnet-5-5` vs `vllm/qwen4-35b-a3b-pool`), so one `model` cannot serve a fallback harness.
- There is no `pi` runtime (`internal/runtime/runtime.go:34-41`).
- MCP servers are whatever the harness's user config loads. A builder gets every MCP server the human has, including ones it should not use.
- Tool limits exist only as `readonly` → `--disallowedTools Edit,Write,NotebookEdit`, and only for claude-code.
- The parser rejects unknown frontmatter keys (`KnownFields(true)`), so a persona cannot state any of this yet.

## Users

- **The human:** sets per persona which agent CLI, model, MCP servers and tools to use, in one file they can read.
- **The watcher (`aw up`):** turns that into the launch command for each agent.
- **Agents:** get only the tools and MCP servers their role needs.

## Scope

### 1. An ordered harness list

```yaml
harnesses:                      # in order of preference
  - runtime: pi
    model: vllm/qwen4-35b-a3b-pool
  - runtime: claude-code
    model: claude-sonnet-5-5
```

- The first entry whose runtime is known **and** whose program is on `PATH` (after the `aw` PATH prefix) is used.
- A fallback (any entry but the first) is **never silent**: `aw who` and the TUI show it, and the watcher mails `human` once per agent start, naming the agent, the skipped entry and why.
- The legacy `runtime:` + `model:` pair still works, as a one-entry list. A persona that sets both forms is an error.
- An `aw.toml` `[[agent]]` `model`/`cmd` override applies to the chosen entry (as today).

### 2. A `pi` runtime

- Launch: `pi [--model M] --append-system-prompt <prompt file> --name <agent> --approve -e <state>/<agent>.pi-status.ts`, plus the tool and MCP flags below.
- Status comes from a generated pi extension that runs `aw status`:

  | pi event | `aw status` |
  |---|---|
  | `session_start` | `idle` |
  | `agent_start` | `busy` |
  | `agent_settled` (not `agent_end`, which can be followed by a retry) | `idle` |
  | `ui_prompt_start` | `waiting` |
  | `ui_prompt_end` | `busy` |

- `--approve` is needed because pi otherwise stops at a project-trust prompt inside tmux.

### 3. MCP servers

```yaml
mcp: [honcho]          # only these; [] = none; key absent = the harness's own default
```

- Server definitions live in one project file, `.aw/mcp.json` (name → the server config), so a persona names servers and doesn't define them.
- claude-code: a per-agent `--mcp-config <state>/<agent>.mcp.json --strict-mcp-config` holding only the listed servers.
- pi: each agent gets its own config dir (`--agent-dir <state>/<agent>.pi/`), written at launch, holding only the listed servers plus the models config so the vllm provider resolves (D2). `--no-mcp` for `[]`.
- Naming a server that isn't in `.aw/mcp.json` stops that agent's start with an error naming the server.

### 4. Tools

```yaml
tools:
  allow: [read, bash, edit, write]   # optional; absent = the harness default set
  deny:  [web]                       # optional
```

- The names are harness-neutral: `read`, `edit`, `write`, `bash`, `web`, `notebook`. Each adapter maps them to its own names (claude-code: `--allowedTools`/`--disallowedTools` with `Read`, `Edit`, `Write`, `Bash`, `WebFetch,WebSearch`, `NotebookEdit`; pi: `--tools`/`--exclude-tools`).
- `readonly: true` stays as shorthand for `deny: [edit, write, notebook]`, merged with any `deny`.
- A name the chosen adapter can't express stops that agent's start with an error. It is never dropped silently.

### 5. Showing it

- `aw who` and the TUI persona/agent views show the **effective** runtime, model, MCP list and tool limits for each agent.

## Out of scope

- Choosing a harness by live model health (for example, falling back when vLLM is down). The fallback is only "program not installed".
- Switching harness mid-session, or per task.
- `codex` and `aider` adapters.
- Defining MCP servers inside persona files.

## Acceptance criteria

1. A persona with a two-entry `harnesses:` list, where the first runtime's program is on `PATH`, launches with the first entry's runtime and model.
2. With the first program **not** on `PATH`, the same persona launches with the second entry, `aw who` shows the fallback, and `human` gets exactly one mail per start naming the agent and the skipped runtime.
3. With no entry usable, the agent does not start, and the error names every entry and why it was skipped.
4. A persona using only the legacy `runtime:`/`model:` produces exactly the same launch command as before (the existing R1/R2 tests pass unchanged). A persona with both forms fails to parse with an error naming both keys.
5. `runtime: pi` with model `vllm/qwen4-35b-a3b-pool` launches `pi --model vllm/qwen4-35b-a3b-pool --append-system-prompt <prompt> --name <agent> --approve -e <ext>`, and the extension file is written before the session starts.
6. A pi agent started under `aw up` reports `idle` after start, `busy` while running a prompt, and `idle` once settled, as seen in `aw who` (shown on a real pi session in tmux, not only a unit test).
7. An `AwBin` path containing quotes, `;` or newlines produces a valid extension in which the path is a string literal (a test loads the generated file with node/jiti and confirms it does not run the injected code).
8. `mcp: [honcho]` on claude-code launches with `--strict-mcp-config` and a config holding only `honcho`. `mcp: []` holds no servers. With the key absent, no MCP flags are added.
9. `mcp: [nope]`, with `nope` not in `.aw/mcp.json`, stops that agent with an error naming `nope`, and the other agents still start.
10. `tools.deny: [web]` on claude-code adds `WebFetch,WebSearch` to `--disallowedTools`. On pi it adds the mapped names to `--exclude-tools`.
11. `readonly: true` plus `tools.deny: [bash]` denies edit, write, notebook and bash on both adapters.
12. A tool name an adapter can't map stops that agent with an error naming the tool and the runtime.
13. `aw who` (and the TUI agent view) shows, for every agent, the effective runtime, model, MCP list (or "default") and tool limits (or "default").
14. Every new launch argument built from persona or `aw.toml` values passes the existing hostile-value shell test pattern (R5).

## The coxswain team's values once this lands

| Persona | harnesses | mcp | tools |
|---|---|---|---|
| builder | pi `vllm/qwen4-35b-a3b-pool` → claude-code `claude-sonnet-5-5` | `[]` | default |
| qa | pi `vllm/qwen4-35b-a3b-pool` → claude-code `claude-sonnet-5-5` | `[]` | default |
| reviewer, architect, orchestrator, product-owner, devops | claude-code (current models) | `[honcho]` (D3) | as now (`readonly` where set) |

## Decisions (human, 2026-12-05)

- **D1.** Builders and QA fall back to claude-code (`claude-sonnet-5-5`) when pi is unavailable, and the human is mailed each time (AC 2).
- **D2.** pi gets the persona's MCP servers through its own per-agent config dir (`--agent-dir <state>/<agent>.pi/`), written at launch. The dir also holds the models config, so the vllm provider resolves.
- **D3.** Every claude-code persona keeps `mcp: [honcho]` only.

## As built (cycle 10, `docs/tdd/LOG.md` D28–D34)

- **Tools on claude-code:** `allow` uses `--tools`, not `--allowedTools`. `--allowedTools` only skips permission prompts, so it would not limit anything. `read` covers `Read,Glob,Grep` (pi: `read,grep,find,ls`).
- **AC 10 on pi:** pi has no web or notebook tool, so `deny: [web]` adds no flag there (denying a missing tool is already true). *Allowing* one is an error (AC 12).
- **`aw.toml` overrides:** `[[agent]]` `model` or `cmd` is refused for a persona with more than one harness entry, because a model or program for one harness is wrong for the others.
- **pi with servers (D2):** the per-agent agent dir links (not copies) the user's `models.json`, because it holds API keys. In that mode pi does not load the user's `settings.json`, so its pi packages and default model don't apply. Set `model` in the entry.
- **The fallback mail** comes from `watcher` with kind `status`, sent by whatever started the agent (`aw up`, the TUI restart, or the watcher's crash restart).
- **Before restarting the coxswain team** with `mcp: [honcho]`, define `honcho` in `.aw/mcp.json`. `--strict-mcp-config` ignores every other MCP source, plugin servers included.
