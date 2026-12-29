# Spec: token and cost observability in aw tui

**Status:** decided (the human, 2026-12-05: "use your defaults"), see Decisions. Author: Claude. Cycle 16 builds attribution, reading, cost, `aw usage`, the header, the `:agents` columns and `:usage`. Cycle 17 builds wake reasons, task tokens and budgets. It comes before [lessons](lessons.md), which builds on its numbers (lessons §1–2 move here).

## Problem

aw shows what every agent is doing, but not what it costs. The human can't see:
- which agent is burning tokens, and on what;
- how much a task cost from assignment to acceptance;
- whether the team is idling cheaply or looping expensively.

The data exists, but outside aw:
- **Claude Code** writes `usage` per message (input, output, cache creation and cache read tokens, and the model) to `~/.claude/projects/<cwd>/<session>.jsonl`. It doesn't record cost.
- **pi** writes `usage` per message, with `cost`, to `~/.pi/agent/sessions/<cwd>/*.jsonl`. Cost is 0 for local vLLM models.
- **Both are filed by working directory.** The four coxswain agents in the main checkout share one, so their tokens can't be told apart today.

## Scope (proposed)

### 1. One transcript per agent session
- **claude-code:** aw passes `--session-id <uuid>`. The id `Spawn` writes in `session.json` (D46) becomes a UUIDv4, so the transcript is `<uuid>.jsonl`.
- **pi:** aw passes `--session-dir <state>/<agent>.sessions`.
- **`state/<agent>.sessions.json`** lists every session the agent has had (id, runtime, model, transcript path, start), so totals survive restarts.

### 2. Reading usage (`internal/usage`)
- It reads only the transcripts aw started (Q4), from where it left off (byte offset per file), so a refresh costs little. It never writes them.
- **Per message:** time, agent, model, input, output, cache-write and cache-read tokens, cost, and the tool calls made.
- **Cost:**
  - pi: the cost pi reports.
  - Claude Code: tokens × the `[prices]` table in `aw.toml` (per model, per million tokens: input, output, cache write, cache read).
  - A model with no price shows `-`, never a guess.
- **Wake reason:** the line the watcher or the human last typed into the pane before the turn (kickoff, restart, 📬 mail and its kinds, ⏰ work, or a prompt). The watcher logs what it types to `state/typed.jsonl`.

### 3. What the TUI shows
- **Header:** `Tokens: 1.24M today · $3.41 · 18/min`. The rate covers the last 10 minutes.
- **`:agents`:** new TOKENS (today) and COST (today) columns, and a sort key `T`. A row burning faster than `burn_alert` per minute is shown in the warning colour.
- **`:usage`** (new, alias `:us`):
  - One row per agent: TURNS, IN, OUT, CACHE, COST, TOK/TURN and LAST TURN, for a period chosen with `1`–`4` (hour, today, 7 days, all).
  - `enter` gives that agent's turns: TIME, WAKE, IN, OUT, COST, TOOLS. `enter` on a turn shows its tool calls.
  - `w` switches to rows by wake reason ("📬 status mail: 14 turns, 190k tokens"), and `m` to rows by model.
- **`:tasks`:** a new TOKENS column, the tokens spent by all agents on the task between `assigned` and its end. A turn counts for a task when the agent was its owner or mover at the time (from the task history).
- **Describe** (`d`) on an agent or task adds a usage section.

### 4. CLI
`aw usage [--since 24h] [--by agent|wake|model|task] [--json]` gives the same numbers, for scripts, the lessons digest and the orchestrator.

By agent it also shows the prompt cache (D245): its lifetime, as `cache_life` in aw.toml or else the transcript says (D252), the cold starts (turns after it had expired), the tokens they wrote again, and the rebuilds with another cause.

### 5. Budgets (optional)
- `[settings] daily_budget = 20.0` (USD) and `burn_alert = 50000` (tokens per minute).
- The watcher mails the human once when the day's cost passes the budget, and once per episode when an agent burns faster than `burn_alert` for 5 minutes. It never stops an agent itself (Q3).

## Out of scope
- Provider billing APIs (the cost is computed, not billed).
- Transcripts of sessions aw didn't start.
- Making changes based on the numbers. That's [lessons](lessons.md).

## Acceptance criteria (draft)
1. Two claude-code agents in one checkout write separate transcripts, and their TOKENS columns differ.
2. Against fixture transcripts (one claude, one pi), `aw usage --json` gives the exact sums. Claude cost equals tokens × the `[prices]` row. A model without a price gives `-`.
3. Reading is incremental: a second refresh with no new lines reads 0 bytes. A transcript that shrank (rotated) is read again from the start.
4. A turn after a 📬 for a `status` mail is counted under that wake reason.
5. The header, the `:agents` columns and `:usage` show the fixture's numbers. Sorting by `T` orders by tokens.
6. A task's TOKENS counts only turns of its owner or mover inside its active window (rule 37: a fixture turn by the same agent on another task must not count).
7. `daily_budget` passed → exactly one mail per day. Burning above `burn_alert` for 5 minutes → one mail per episode.

## Decisions (human, 2026-12-05: the proposed defaults)
- **Q1:** aw ships no prices. You fill in `[prices]`, and a claude model without a price shows `-`.
- **Q2:** TOKENS and COST columns on `:agents`, plus the `:usage` view.
- **Q3:** budgets only alert; they never pause an agent.
- **Q4:** aw reads the harness transcripts, read-only, and only those of sessions it started.
- **Q5:** this comes before lessons.

## The questions as asked
- **Q1. Prices:** do you fill in `[prices]` yourself (proposed: aw ships no prices, since they change), or should `aw init` write a starter table you check?
- **Q2. Views:** are the `:agents` columns plus `:usage` right, or do you want token use on the agents view only?
- **Q3. Budgets:** alert only (proposed), or also pause the agent (stop nudging it) when the daily budget is exceeded?
- **Q4. Transcripts:** may aw read the harness transcripts, read-only and only for sessions it started? Without that, aw can count only wake-ups, not tokens.
- **Q5. Order:** build this before the lessons feature (proposed), and before or after the coxswain Loops view?

## Context hand-off (D131)

When a local agent's context passes `context_handoff` percent of its model's window, the watcher hands its work to a fresh session.

- **Measuring:** the context in use is the token total of the agent's latest turn in its current session (input, cache reads and writes, and output). Turns from before the session's first line was sent don't count.
- **The window** comes from `[context_windows]` in aw.toml (model → tokens) if set. Otherwise pi models use the `contextWindow` in pi's `models.json` (model `provider/id`), and claude-code models use 1,000,000 tokens for a model ending in `[1m]` and for the models Claude Code runs at 1M without it (D225: Opus 4.7 and later, Sonnet 5 and later, Fable 5 and later, Haiku 5.5, by full model ID), and 200,000 for any other. A model that isn't in aw's table, such as a newer one or an alias like `opus`, counts as 200,000 until it is added or set in `[context_windows]`. With no known window, nothing happens.
- **Claude Code's own compaction:** by default it compacts a 1M model near 400,000 tokens (at about 367,000; code.claude.com/docs/en/model-config, read 2026-12-28), so `context_handoff = 80` of 1M is usually not reached, and the context is compacted instead of handed off. For a hand-off first, set the model to 400000 in `[context_windows]` (80% is 320,000), or raise Claude Code's auto-compact window. Set 200000 when Claude Code runs with `CLAUDE_CODE_DISABLE_1M_CONTEXT=1`, which aw doesn't read.
- **A heartbeat of the cache warmer** (D249) is never typed while a hand-off is asked for, and doesn't stand for the idle report that ends one.
- **Asking:** the watcher asks once per session, only when the agent is idle and allowed a nudge. It types one line asking for a hand-off in the agent's notes (`$AW_HOME/notes/<agent>.md`, which the protocol already has agents keep): the task and its state, what's done, what's next, decisions and open questions. If the hand-off is already there, the agent checks that it is current and adds a line with the time. Then the agent stops. The line is logged as a `handoff` wake.
- **Restarting:** once the notes have changed since the request, and the agent has reported idle after that change, the watcher restarts it. Notes that this session wrote at most 5 minutes before the request count too (D250), once the agent has finished a turn after the request. The new session gets the persona as its system prompt, as on any start. Its first line, instead of the usual restart line, says the context was full and points at the hand-off in the notes, then `aw task mine` and `aw mail inbox`.
- **While waiting:** no mail or work nudges are typed, so the hand-off isn't interrupted. After `handoff_wait` (default 15m) the human is mailed once, and nudges go on. The restart still happens when the hand-off comes. A session restarted some other way drops the request.
- **Settings:** `[settings] context_handoff = 80` (1–99, 0 = off) and `handoff_wait = "15m"`.
