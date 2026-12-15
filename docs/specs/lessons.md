# Spec: lessons — the team learns from its own mail, tools and token use

**Status:** decided (the human, 2026-12-13: "use your defaults"), see Decisions. §2 is built as `aw usage` (4c). **§3 is built (D203, Cycle 103, scheduled-jobs step 6):** the built-in job `lessons` (daily, on in auto mode, `[schedule.lessons]`) mails one `--kind lessons` digest to the agent named `coach` (a built-in persona no team has by default; `coach = 1` in `[team]`), else the task.manage holders; `aw lessons digest|review|read`; `aw lesson new|list|show|accept|reject` with lessons in `.aw/lessons/L-<n>.md`, patches confined to `.aw/`, target `aw` filed in `[lessons] aw_backlog`; proposed lessons in the summary's decisions; `:lessons`. Not built from §2/§3: refused sends aren't logged (`log/refusals.jsonl`), so the digest has no refusals. §4 is a separate change. Author: Claude, 2026-12-05. **Builds on [token-observability](token-observability.md)** (phase 4c): §1 (attribution) and the token half of §2 now live there. **§4 built** (D204, Cycle 104): `nudge_skip`, the exact command in the 📬 and `nudge_delay`; its "plumbing without a model" automations (`auto_assign`) are not.

## Problem

The team repeats its mistakes and spends model calls on work that needs no model:
- **The same friction recurs:** refused sends (`allow_from`, a wrong `--kind` for the task's state), "ok, thanks" mail, ping-pong threads, an agent asking the orchestrator what its persona already says. Nobody looks across the mail for these, so the personas never get better.
- **Tool use isn't reviewed:** failing commands that are retried, `aw` called the wrong way, long tool loops in one turn.
- **Token use is invisible.** Every wake-up is a full LLM call: a 📬 nudge, a ⏰ reminder, a cc'd `merged` notice. A coxswain reviewer turn on 2026-12-05 read **13,379 tokens to write 40**. aw doesn't count any of this. The harnesses do (pi: `usage` per message in its session files; Claude Code: `usage` per message in `~/.claude/projects/<cwd>/*.jsonl`), but they file them by working directory. Four coxswain agents share the main checkout, so their turns can't be told apart today.

## Goal

1. **Measure:** aw computes, without any LLM, where the team's mail, tool calls and tokens go.
2. **Learn:** the orchestrator reads that digest and the mail, and proposes **lessons**: concrete changes to personas, tool use and watcher settings. The human decides.
3. **Spend less:** the deterministic fixes for the most common waste, so fewer wake-ups need a model at all.

## Scope (proposed)

### 1. Attributing turns to agents
- **claude-code:** aw passes `--session-id <uuid>`. The session id `Spawn` writes (D46) becomes a UUIDv4, so the transcript is `~/.claude/projects/<cwd>/<uuid>.jsonl`, one file per agent session.
- **pi:** aw passes `--session-dir <state>/<agent>.sessions`, so each agent's sessions are its own, under `.aw/`.
- `state/<agent>.session.json` records where its transcript is. Older sessions keep their record, so usage adds up across restarts.

### 2. `aw usage`: counting, no LLM
- **Per agent, per period** (`--since 24h`, default since the team started): turns, input, output and cache-read tokens, cost where the harness reports it, and tool calls by name with their failures.
- **Per wake reason:** each turn is matched to what typed into the pane just before it, using the watcher's log of lines sent (new: `state/typed.jsonl`, the agent, time, kind (kickoff, restart, mail, work, prompt) and mail kinds). So "📬 for a cc'd `merged`: 14 turns, 190k tokens" is a row.
- **Per task:** tokens spent by every agent between a task's `assigned` and `accepted`, using the task history's times.
- **Mail statistics:** messages per sender→recipient pair and per kind, refused sends by reason (new: the store logs refusals to `log/refusals.jsonl`), replies under 15 words with no `--task` ("thanks/ok" candidates), and threads longer than 6 messages.
- `--json` for the orchestrator, plus a `:usage` TUI view (agents × the columns above, `enter` for the wake-reason and tool breakdown).

### 3. The lessons review (the orchestrator, an LLM, on a schedule)
- Every `lessons_every` (default 24h, and on demand with `aw lessons review`), the watcher mails the orchestrator one `--kind lessons` digest. The digest is the `aw usage` summary since the last review, plus the IDs of the threads and refusals worth reading. Building it costs no LLM call.
- The orchestrator reads the digest and the mail it points to, and files lessons:
  ```sh
  aw lesson new --target persona:builder -s "Builders re-ask the architect for the API shape" \
     -m "Evidence: threads m12, m40, m77. Change: add 'Read docs/API.md before asking' to builder.md under ## Your job." \
     [--patch file.diff]
  ```
  Targets: `persona:<name>`, `protocol`, `skill`, `settings` (watcher timings, nudge kinds) and `tools` (MCP or tool lists).
- **Lessons live in `.aw/lessons/L-<n>.md`**, with state `proposed`, then `accepted`, `rejected` or `applied`, the evidence, and an optional patch to a file under `.aw/`. They're mailed to the human (`--kind lesson`).
- **The human decides:**
  - `aw lesson accept L-3` applies the patch, if there is one and it applies cleanly; otherwise it only marks the lesson. The persona takes effect on the agent's next restart.
  - `aw lesson reject L-3 -m why`.
  - A `:lessons` TUI view lists and acts on them.
- The orchestrator stays read-only: it proposes, and never edits personas itself.
- The review's own cost is reported in the next digest, so it has to pay for itself.

### 4. Fewer LLM calls: deterministic fixes aw makes itself
Each one is on by default where it's plainly safe, and each is measured by §2 so a lesson can tune it:
- **Don't wake an agent for information-only mail.** The kinds in `nudge_skip` (default: `status`, `done`, and any message where the agent is only on cc) don't trigger a 📬. They wait for the agent's next wake, when they're read with the rest.
- **Wake with the work, not the pointer.** The 📬 line already says `aw mail inbox`. It names the exact command instead (`aw mail read <id>`, or `aw task show T-n` when the mail moved a task), so the agent spends one tool call, not two or three.
- **Batch:** mail that arrives while the agent is busy goes out as one 📬 when it goes idle (this happens already). Add a short `nudge_delay` (default 20s) so a burst of messages doesn't make two wake-ups.
- **Plumbing without a model:** the digest lists turns in which an agent only ran `aw` commands and sent a templated mail. Those are candidates for the watcher to do directly. The first two:
  - forwarding `merged` to qa (already done by `aw merge`);
  - opt-in `auto_assign`: an orchestrator rule such as "bug tasks go to the builder who owned the parent".

  Each new automation is a lesson (target `settings`) the human accepts, never a silent change.

## Out of scope
- Changing models automatically, or rewriting personas without the human.
- Reading the agents' private reasoning beyond what the harness transcript records.
- Cost for local models (vLLM reports 0). Tokens are still counted.

## Acceptance criteria (draft)
1. A claude-code agent started by aw writes its transcript to `<uuid>.jsonl`, with the uuid from `session.json`. A pi agent writes under `.aw/state/<agent>.sessions/`. Two agents in one checkout get separate token totals.
2. `aw usage --json` against fixture transcripts (one pi, one claude) gives the exact token sums, tool counts and failures. A turn after a 📬 for a cc'd `merged` is counted under that wake reason.
3. A refused send is logged with its reason, and `aw usage` counts it per reason.
4. With `lessons_every = "24h"`, the watcher mails the orchestrator exactly one `lessons` digest per period, built without a model call.
5. `aw lesson new` with a patch, then `aw lesson accept L-1`, changes the persona file, marks the lesson applied, and the agent's next start uses it. A patch that doesn't apply leaves the file unchanged and says why.
6. The orchestrator (no `edit`) can file lessons but not accept them. Only the human can.
7. A `status` mail, or a cc-only copy, sends no 📬. The agent sees it at its next wake.
8. Three messages within `nudge_delay` give one wake-up.

## Decisions (human, 2026-12-13: Claude's defaults)
- **Q1:** a separate `coach` persona on a cheaper model reviews the digest, so the orchestrator's context stays on the work (the orchestrators already handle Loop approvals and amendments). Where this spec says the orchestrator turns the digest into lessons, read the coach.
- **Q2:** daily.
- **Q3:** the human accepts each lesson; nothing is applied automatically.
- **Q4:** `status`, `done` and cc-only mail wake nobody.
- **Q5:** settled by events: the plan and backlog views and the coxswain work are built, so this can come next.
- **Q6:** settled by token observability (4c): aw reads the harness transcripts read-only, only for sessions it started.

## The questions as asked
- **Q1. Who reviews:** the orchestrator (as you said), or a separate `coach` persona on a cheaper model, so the orchestrator's context stays on the work?
- **Q2. How often:** daily (proposed), after every accepted task, or only on demand?
- **Q3. Applying lessons:** the human accepts each one (proposed), or auto-apply low-risk targets (`settings`)?
- **Q4. Information-only mail:** is `status`, `done` and cc-only the right default for not waking agents?
- **Q5. Where it sits in the plan:** before or after the plan/backlog views and the coxswain integration?
- **Q6. Transcripts:** may aw read the harness transcripts under `~/.claude/projects` and `~/.pi` (read-only, only the sessions aw started), or should usage come only from what aw itself sees?
