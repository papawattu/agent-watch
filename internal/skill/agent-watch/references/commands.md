# Every aw command

One line each. `aw <command> --help` has the flags and the detail; most lists take `--json`. **Human** means only the human may run it; a name in brackets is the capability an agent needs.

## The team
- `aw who`: agents, their runtime and model, status, unread mail.
- `aw peek <agent> [-n 100]`: the last lines of an agent's session.
- `aw attach <agent>`: attach your terminal to it (C-q comes back).
- `aw prompt <agent> <text>`: type a line into its session. It fails if the line stays unsent in the agent's input. Prefer mail: a prompt interrupts, and leaves no record in the thread.
- `aw up [agent...]`: start the team, or the named agents, and the watcher.
- `aw down`: stop every agent session, and the watcher. The human's own terminal (`!` in `aw tui`) stays open while something runs in it.
- `aw restart [agent...]`: stop and start agents; the watcher is left alone. A persona edit takes effect here. **Human.**
- `aw harness <agent> [<runtime> [model]]`: show an agent's runtime and model, or switch it (claude-code, pi, shell, coxswain). `--handoff` waits for its notes first, `--clear` undoes the switch, `--save` writes it to aw.toml. An agent on coxswain can't come back while one of its tasks is in progress. **Human** for a switch.
- `aw tui`: the full-screen view of all of this.
- `aw init`: create `.aw/` in a project. `--dark`: a team that runs with nobody watching, as coxswain Loops, or with `--local` as agents on this machine.

## Mail
- `aw mail inbox [--unread]`, `aw mail read <id|latest>`, `aw mail thread <id>`.
- `aw mail send [<to>] -s "…" --kind <kind> [--task T-n] [--cc a,b] -m "…"`: the body comes from stdin without `-m`. A kind that moves a task needs no `<to>`: it goes to whoever acts next.
- `aw mail reply <id|latest> --kind <kind> -m "…"`.
- `aw mail purge [--dry-run]`: mark stale unread mail read. Nothing is deleted.

## Tasks
- `aw task list [--state s] [--owner a] [--changed]`, `aw task mine`, `aw task show T-n`.
- `aw task start T-n`: begin your assigned task, on its branch.
- `aw task note T-n -m "…"`: progress on a task, without mail (its owner and reviewer; task.manage, merge, qa, accept).
- `aw task new -s "…" -m "…"`, `aw task assign T-n <agent> [--reviewer r]`, `aw task amend T-n -m "…"` [task.manage]. `--after T-1,T-2` on new or amend: what must be merged before aw assigns it by itself. `aw task next`: which new tasks are ready, and why the others are held. With `[auto] dark = true` the watcher assigns, approves plans that pass aw's rules, merges and pushes by itself.
- `aw task block T-n -m "why"`, `aw task unblock T-n`, `aw task close T-n -m "why"` [task.manage].
- `aw task accept T-n... [-m "why"]`: accept tasks that passed QA. Nobody is mailed [accept].
- `aw task wait T-n --until "what"`: stop the nudges while it waits for something outside the team. Start the text with "human" when it's the human's to do [task.manage].
- `aw task report --for T-n -s "…" -m "…" [--check "command"]`: file a bug, with the command that shows it [task.report].
- `aw review checkout T-n`: the task's branch in your worktree [review].
- `aw merge T-n`: merge an approved task [merge].
- `aw check`: files changed outside a persona's `writes`.
- `aw queue`: tasks queued for remote agents, and why each waits.
- `aw progress`: the stage of each task under way, and how many tasks are merged.

## Plans
- `aw plan list`, `aw plan show <name>`: plans and their slices.
- `aw plan new <name>`: write a new plan, `PLAN-<NAME>.md`, in the layout aw reads (`docs/<name>` puts it in `docs/`).
- `aw plan task <plan> <slice>`: make a task from a slice; the plan then names it [task.manage].
- `aw backlog [--kind decision]`: deferred work, open decisions, risks and limitations.

## coxswain Loops (remote agents)
- `aw loop list`, `aw loop show <loop>`, `aw loop logs <loop> [--component verify]`, `aw loop history <loop>`.
- `aw loop plan <loop>`, `aw loop diff <loop>`: its plan, and what changed since the last approved one.
- `aw loop approve <loop>`, `aw loop reject <loop> --reason "why"` [loop.approve].
- `aw loop pause <loop>`, `aw loop resume <loop>`: hold a Loop, and let it go on. **Human.**
- `aw loop retry <loop>`: again, after it failed in its sandbox. `aw loop redeliver <loop>`: again, after a failed delivery. **Human.**
- `aw loop purge [--dry-run]`: delete finished Loops nothing needs. **Human.**
- `aw loop template`: a starter Loop template for `.aw/loops/<persona>.yaml`.

## What needs deciding, and what went wrong
- `aw decisions`: what only the human can decide, each with its command.
- `aw groom`: what on the task board needs settling. Changes nothing.
- `aw doctor [--fix]`: orphaned tmux servers, duplicate watchers, stale binaries, a damaged watcher state. Start here when aw itself misbehaves.
- `aw health`: doctor, model endpoints, cluster, disk, unpushed commits.
- `aw usage [--by agent|model|wake|task] [--since 24h]`: tokens, cost and tool calls.
- `aw cleanup --dry-run`, then `aw cleanup --approve <kind>`: remove what aw made and no longer uses. **Human.**

## Lessons
- `aw lessons digest`: what tokens, mail and checks did since the last review; `aw lessons read <id>` prints a message it names.
- `aw lessons review`: mail that digest now. **Human.**
- `aw lessons self-review`: ask the orchestrator to review its own process now. **Human.**
- `aw lessons propose [-m "…"] [--patch 1=file.diff]`, or `aw lessons propose --none`: answer a self-review, one proposal a line [task.manage].
- `aw lessons proposals [--all]`: a self-review's proposals, each with its patch.
- `aw lessons rule R-n adopt|reject|defer [-m "why"]`: rule one. **Human.**
- `aw lesson new --target <t> -s "…" -m "Evidence: … Change: …" [--patch file.diff]`: propose a change.
- `aw lesson list`, `aw lesson show L-n`.
- `aw lesson accept L-n`, `aw lesson reject L-n -m "why"`: one with no patch is only recorded, and the change is yours to make. **Human.**

## Jobs and the rest
- `aw run -- <command>`: a heavy command on the cluster instead of this machine.
- `aw schedule`: the scheduled jobs, their last and next runs. `aw schedule run <job>` runs one now. **Human** for a run.
- `aw guide [topic]`: a how-to from this skill.
- `aw skill install`: put the human's `aw` skill in `~/.claude/skills`. **Human.**
- `aw watch`, `aw status <state>`, `aw edit-guard <file>`: run by `aw up` and the runtimes' hooks. Not for you to run.
