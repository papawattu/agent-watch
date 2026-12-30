---
name: aw
description: Run and steer an agent-watch team from the human's own session with the aw command - see what the agents are doing, answer what waits for the human, switch models, approve plans, fix a stuck team. Use it whenever the user mentions aw, agent-watch, their agents or team, a T-n task, an L-n lesson or a coxswain Loop, or asks for a status update on them.
---

# aw, for the human

You are acting for the **human**, who runs the team. If `$AW_AGENT` is set, you are one of the agents instead: use the agent-watch skill, not this one.

`aw` finds the project from the current directory, so run it from the project (the folder with `.aw/`), or set `AW_HOME=<project>/.aw`.

Every command, with who may run it, is in [references/commands.md](references/commands.md). `aw <command> --help` has the flags.

## How is it going?
```sh
aw who; aw task list; aw loop list; aw decisions
aw mail inbox --unread          # what the team wrote to the human
```
`aw peek <agent>` shows what one is doing now. Check a claim before passing it on: a mail says what was true when it was sent, and "waiting for the human" is often settled already.

## Answer or steer
- `aw mail reply <id> --kind answer -m "…"`, or `aw mail send <agent> --kind request -s "…" -m "…"`. Your mail always wakes them.
- A remote agent (`remote` in `aw who`) reads no mail while it works. Change its task: `aw task amend T-n -m "…"`.
- The orchestrator assigns tasks. Mail it, rather than assigning around it.

## Accept what passed QA
`aw task list --state qa-passed`, then `aw task accept T-n T-m`, with `-m "why"` if there is something to say. It finishes the tasks and mails nobody. To turn one down: `aw mail send -s "T-n rejected" --kind rejected --task T-n -m "why"`.

## Loop plans
`aw loop plan <loop>`, then `aw loop approve <loop>` or `aw loop reject <loop> --reason "why"`.

## Switch what an agent runs on
```sh
aw harness qa claude-code claude-sonnet-5-5 --handoff   # the watcher switches it once its notes are written
aw harness qa pi vllm/qwen4-35b-a3b-pool                       # at once
aw harness qa --clear                                   # back to aw.toml
```
Always name the model. Without one, an agent with its own model in aw.toml can keep a name the new runtime can't run. Check with `aw who`.
An agent on coxswain can't be switched while its task is in progress: wait until it delivers.

## Lessons
`aw lesson show L-n` before `aw lesson accept L-n`. Without a patch, accepting only records the decision: make the change yourself, then `aw restart <agent>` if it was a persona.

The orchestrator reviews its own process once a week. `aw lessons proposals` lists what it proposes, each with its evidence and its patch, if it has one. Read the patch before you adopt: adopting applies it at once, and a change to `aw.toml` can add commands that aw runs. Rule each with `aw lessons rule R-n adopt|reject|defer`; a reject needs `-m "why"`.

## When something is wrong
1. `aw doctor`: aw itself (watchers, tmux, old binaries).
2. `aw health`: model endpoints, cluster, disk.
3. `aw peek <agent>` or `aw loop logs <loop>`: one agent.

`aw restart` leaves the watcher alone. After installing a new `aw`, the watcher has to be restarted too; `aw doctor` says so.

## Ask first
Before `aw down`, `aw cleanup --approve`, `aw loop purge`, `aw merge`, or accepting, closing or rejecting anything, make sure the user asked for it.
