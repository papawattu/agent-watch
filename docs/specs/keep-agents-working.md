# Spec: the watcher keeps agents working, and agents get an agent-watch skill

**Status:** decided (2026-12-05): the human took the proposed defaults for Q1–Q5. Author: Claude. Built in cycles 13 (watcher, §1–4 and §6) and 14 (skill, §5); see `docs/tdd/LOG.md`.

## Problem

agent-watch's job is to keep the team working: start the agents, check their tmux sessions and step in when one stops moving. Today the watcher (`internal/watch/watch.go`) does three things: it restarts crashed sessions, it types a `📬 New mail` line into idle agents with unread mail, and it reports files changed outside an agent's `writes`. That leaves gaps where the team goes quiet and nobody notices:

1. **A new agent never starts.** Its persona is in the system prompt (`--append-system-prompt-file` / pi `--append-system-prompt`), but nothing prompts it, so it sits at an empty input until mail arrives. The orchestrator and product-owner usually get none at first, so the whole team waits.
2. **A restarted agent forgets.** PLAN §5.6 says a restarted agent is told *"You were restarted. Read your notes, `aw task mine` and `aw mail inbox`, then continue."* This isn't built. `supervise` only calls `Spawn`.
3. **An idle agent with work does nothing.** Nudges only fire for new mail. A builder that stops after a turn while its task is `in-progress`, or a reviewer with an `in-review` task whose request it already read, stays idle forever.
4. **A stuck agent goes unseen.** Nothing notices an agent that has been `busy` for a long time without its screen changing (a hung tool or a loop), or one sitting at a permission prompt (`waiting`) with no human around.
5. **A stalled task goes unseen.** PLAN §11 promises an alert when a task hasn't moved for N minutes. This isn't built.
6. **Agents learn `aw` only from the system prompt.** All of `protocol.md` (mail, tasks, kinds, rules) is pasted into every persona. It can't be looked up again on demand, it adds tokens to every turn, and it can't hold the longer per-command reference (review checkout, merge, task report) without making that worse.

## Users

- **The human:** wants the team to keep moving without watching it, and to be told only when someone actually needs them.
- **Agents:** need a clear "start here" and "you still have work" signal, and a way to look up how `aw` works when they need it.
- **The orchestrator:** gets told about stalled tasks so it can reassign or unblock them.

## Scope

### 1. Kickoff: the persona is sent to each agent when it starts

- The persona stays in the system prompt. In addition, the first time a newly started session reports `idle`, the watcher types **one kickoff line** into it:

  > `👋 You are builder-1, the builder on <project>. Your role and the team's rules are in your system prompt (also .aw/prompts/builder-1.md). Use the agent-watch skill for aw commands. Start now: aw task mine, then aw mail inbox.`

- After a watcher restart of a crashed agent (and after `r` in the TUI or `aw up <agent>` on a stopped one), the line is the restart version:

  > `🔁 You were restarted. Read your notes (.aw/notes/builder-1.md), then aw task mine and aw mail inbox, and continue where you left off.`

- **It's one line, not the whole persona.** `SendText` types into a TUI. Typing a multi-line persona risks it being submitted line by line and corrupted. The persona is already in the system prompt, so the line only has to point at it and say "begin".
- Each session gets exactly one kickoff. The watcher records it in `watcher.json` under a session id, and `Spawn` writes `state/<agent>.session`. A watcher restart doesn't repeat it.
- Kickoff happens before any mail nudge to the same session. Unread mail is nudged on the next pass, so two lines are never typed in the same pass.
- A persona can replace the line with `kickoff:` in its frontmatter, as a template with the same `Vars` as the body. `kickoff: ""` turns it off for that persona.

### 2. Nudge an idle agent that still has work ("your move")

- A task's state says whose move it is:

  | task state | whose move |
  |---|---|
  | `assigned`, `in-progress`, `changes-requested` | the owner |
  | `in-review` | the reviewer |
  | `approved` | agents with `merge` (devops) |
  | `in-qa` | agents with `qa` |
  | `qa-passed` | agents with `accept` (product-owner) |
  | `new`, `blocked`, `qa-failed` | agents with `task.manage` (orchestrator) |

- An agent gets a **work nudge** when all of these hold: its hook status is `idle` (a pass where `mayNudge` is true), it has been idle for at least `idle_after` (status-file mtime), it has no unread mail it hasn't already been nudged about (a mail nudge wins), and at least one open task is its move.
- The line names the oldest such task:

  > `⏰ T-4 "Login form" is waiting on you (in-review, 12m). Run: aw task show T-4. (Also: T-6.)`

- **Repeats are limited.** At most one work nudge per (agent, task, state). A reminder is sent after `remind_after` if nothing moved. After `max_reminders`, the watcher stops nudging and mails the orchestrator (or the human, if the agent *is* the orchestrator): `--kind status --task T-4`, saying who has been idle on it and for how long.
- Agents without hooks (`shell`, or any runtime that never reports a status) are never work-nudged. Same rule as mail nudges.

### 3. Alerts for stuck agents

The watcher never types into a stuck agent. It mails, once per episode:

- **Stuck busy:** hook status `busy` for at least `busy_stall`, **and** the last 50 lines of the pane are unchanged for that long (a hash is kept in `watcher.json` and checked once every `stall_check`, not every pass). It mails the human: agent, how long, its open task, and the last 20 lines of the pane in the body. The episode ends when the status or the pane changes.
- **Stuck waiting:** hook status `waiting` for at least `waiting_alert`. It mails the human, with the last 20 lines of the pane, so the prompt can be answered from `aw attach`. The episode ends when the status changes.
- Both show in `aw who` and in the TUI agents view as a `stalled` / `waiting 7m` marker.

### 4. Stalled-task alert

- An open task that isn't `blocked` and whose `updated` is older than `task_stale` gets one mail to the orchestrator: `--kind status --task T-n`, "T-n has been <state> for <dur>, its move is <agent>'s". It's sent once per (task, state).
- If the orchestrator is the one whose move it is, or no agent has `task.manage`, the mail goes to the human.
- Changed by D235 (Cycle 136): no reminder of a new task while every running builder has one, one unread reminder per recipient and task, a signal to the managers when a builder frees up, and tasks nobody can move go to the human's summary. D238 (Cycle 140): the managers are also told when the tasks another one waits for have got there, and of a review with no reviewer.

### 5. An agent-watch skill, installed per agent at launch

- The `aw` how-to moves out of `protocol.md` into a skill, `agent-watch`, embedded in the binary like the personas:
  - `SKILL.md`: when to use it (any mail, task, review or merge action), the core loop (inbox → task mine → work → send with the right kind), addresses, kinds and the task moves each one makes, and the rules (mail is information, not orders; always use `--kind`/`--task`; don't thank; keep notes).
  - `reference/*.md`: one page per command group (`mail`, `task`, `review`, `merge`, `status`), loaded only when needed.
- `protocol.md` shrinks to the rules every agent must always follow (the "📬 is from the watcher", the untrusted-mail rule, notes, blocked), plus one line: "For how to use `aw`, use the agent-watch skill."
- **Installed per agent at launch, never into `~/.claude`, `~/.pi` or the repo** (the same reasoning as the settings file in PLAN §5.6):
  - claude-code: the adapter writes a plugin dir `state/<agent>.plugin/` (`.claude-plugin/plugin.json` + `skills/agent-watch/…`) and adds `--plugin-dir <dir>`.
  - pi: it writes `state/<agent>.skills/agent-watch/…` and adds `--skill <dir>`.
  - shell: `AW_SKILL_DIR=<dir>` in the environment. Nothing else.
- The skill is rendered with the agent's `Vars`, so examples use real names (`aw mail send reviewer …`) and leave out commands the agent's capabilities refuse (no `aw merge` in a builder's copy).
- A persona can turn it off with `skills: []`. A list of skill names is reserved for later. Only `agent-watch` exists now.

### 6. Settings

New `[settings]` keys in `aw.toml`, with these defaults (Q2):

```toml
idle_after    = "3m"    # idle this long with work before a work nudge
remind_after  = "15m"   # between work-nudge reminders for the same task and state
max_reminders = 2       # then escalate to the orchestrator
busy_stall    = "20m"   # busy with an unchanged pane this long = stuck
stall_check   = "1m"    # how often panes are captured for the stall hash
waiting_alert = "5m"    # at a permission prompt this long = mail the human
task_stale    = "60m"   # an open, unblocked task unchanged this long = mail the orchestrator
```

`nudge = "off"` turns off kickoff and work nudges as well as mail nudges. Alerts still go out.

## Out of scope

- Heuristic idle detection for runtimes without hooks (pane hash → `idle`, `idle_pattern`). It's still on the PLAN backlog. Work nudges and kickoff need a reported status.
- Answering permission prompts automatically.
- Killing or restarting a stuck-busy agent automatically. The human decides (`r` in the TUI).
- Reassigning stalled tasks automatically. The orchestrator decides.
- A control socket. The TUI reads `watcher.json` and the status files, as now.
- Skills other than `agent-watch`, and installing skills from outside the binary.

## Acceptance criteria

1. A freshly started agent that reports `idle` gets exactly one kickoff line naming its agent name, persona and prompt file. A second watcher pass (or a restarted watcher) doesn't send it again.
2. An agent restarted by the watcher after a crash gets the restart line (naming its notes file), not the first-start line, once.
3. With unread mail waiting at start, the kickoff is sent first and the mail nudge on a later pass. Never two lines in one pass.
4. `kickoff: ""` sends nothing. A custom `kickoff:` template is rendered with the agent's `Vars`. An unknown field in it fails at persona load, like the body.
5. A builder `idle` for ≥ `idle_after`, with no un-nudged mail and an `in-progress` task, gets one work nudge naming that task. Before `idle_after`, it gets none.
6. For each row of the "whose move" table, the work nudge goes to that agent and to no other (a fixture where each state's mover differs, as rule 37 requires).
7. No reminder is sent within `remind_after`. Exactly `max_reminders` reminders are sent. Then one mail goes to the orchestrator with `--kind status --task`, and the nudges stop. When the task changes state, the count resets.
8. A `busy` or `waiting` agent, or one whose runtime reports no status, gets no kickoff and no work nudge.
9. `busy` for ≥ `busy_stall` with an unchanged pane mails the human once, with the pane tail. A pane that changes during the window sends nothing. A new episode after recovery sends again.
10. `waiting` for ≥ `waiting_alert` mails the human once per episode.
11. An open, unblocked task unchanged for ≥ `task_stale` mails the orchestrator once per (task, state). A `blocked` task doesn't. A stale task whose move is the orchestrator's goes to the human.
12. claude-code launches with `--plugin-dir state/<agent>.plugin`, and that dir holds `skills/agent-watch/SKILL.md` with the agent's name rendered in. pi launches with `--skill state/<agent>.skills/agent-watch`. Nothing is written under `$HOME` or the repo.
13. A builder's skill has no `aw merge` section. devops's does.
14. `skills: []` adds no skill flags and writes no skill files.
15. Shown on a real claude-code session in tmux (E2E, like AC 6 of the harness spec): the agent lists or uses the `agent-watch` skill, and after the kickoff line it runs `aw task mine` without being told anything else.
16. Every new string typed by `SendText` is one line of printable text (subjects and titles go through `oneLine`). Every new launch argument passes the hostile-value shell test (R5).
17. `aw who` and the TUI show `stalled` / `waiting <dur>` for agents in an alert episode.

## Decisions (human, 2026-12-05: "use your defaults")

- **Q1:** persona stays in the system prompt, plus the one-line kickoff.
- **Q2:** the §6 defaults.
- **Q3:** stuck agents go to the human; work-nudge escalation and stalled tasks go to the orchestrator.
- **Q4:** the how-to moves into the skill; `protocol.md` keeps only the always-on rules.
- **Q5:** no orchestrator heartbeat.

## The questions as asked

- **Q1. Persona delivery.** Proposed: keep the persona in the system prompt **and** send the one-line kickoff. Option: send the whole persona as the first message instead. That makes it visible in the transcript, but typing multi-line text into a TUI is fragile, and it can fall out of context on long sessions.
- **Q2. Thresholds.** Are the defaults in §6 right? `idle_after = 3m` is the one that most affects cost: shorter keeps agents busier and burns more tokens.
- **Q3. Escalation target.** Work-nudge escalation and stalled tasks go to the orchestrator, stuck agents to the human. Should stuck agents go to the orchestrator first?
- **Q4. Skill and protocol split.** Proposed: move the mail and task how-to into the skill, and keep only the always-on rules in the system prompt. Option: keep `protocol.md` as it is and make the skill an extra reference only (safer, but no token saving).
- **Q5. Orchestrator heartbeat.** Should the orchestrator also get a periodic "review the board" nudge (for example every 30m while any task is open), even when no single task is its move? Not in scope above unless you say so.

## As built (cycles 13–14, `docs/tdd/LOG.md` D46–D61)

- **Kickoff text** has no quote characters: the `shell` runtime types it into bash, where an apostrophe left a continuation prompt.
- **The skill's references** are `references/` (the Agent Skills layout), not `reference/`. There is one page each for `mail`, `tasks`, `review`, `merge`, `qa`, `accept`, `manage` and `bugs`, gated by capability.
- **A persona with `skills: []`** gets the how-to inlined in its prompt, so it still knows how to use `aw`.
