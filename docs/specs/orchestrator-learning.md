# Spec: orchestrator learning — periodic review of the mail and the process, with proposed improvements

**Status:** decided (the human, 2026-12-28: Q1–Q6 ruled, see Decisions). Design only — not built. Author: pi (requested by the human: "orchestrator learning, periodically reviews the mails and its process and suggests improvements, plan this out and give me options").

## Problem

The orchestrator's process — how it assigns, nudges, tracks, and mails the human — improves only when the human notices something wrong and fixes the persona or config by hand. Nothing reviews the flow of work and proposes better. The evidence exists, scattered:

- **Mail** carries the process: kinds, routes, hops, threads that died, status mail the human never asked for, review-requests waiting days for a verdict.
- **The wake log** (`state/typed.jsonl`) and `usage.Attribute` know which wake produced turns and which produced nothing — the difference between a nudge that worked and one that was ignored.
- **Task history** knows the lags: assigned→started, in-review→verdict, stalled-on-whom.
- **The lessons digest** (D203) already computes much of this "without an LLM, for the coach to read and turn into lessons" — tokens, mail, checks, reverts, repeated hand-fixes — but nothing points it at the orchestrator's own process, and no loop turns findings into proposed changes.

## Decisions (human, 2026-12-28)
- **Q1:** option 3 — staged: Cycle R1 = the deterministic process sections in the lessons digest; Cycle R2 = the orchestrator self-review job riding R1's evidence.
- **Q2:** the orchestrator itself runs the agent pass. A coach, if one is ever added, audits the audit later.
- **Q3:** fixed plain-text proposal lines — `FINDING <evidence: counts, ids> | PROPOSAL <one line> | WHERE persona|config|habit|notes | RISK low|med|high` — verdicts `adopt | reject | defer`, the reason recorded on a reject.
- **Q4:** weekly + on-demand (quiet hours, deduplicated like groom; an on-demand force like `aw lessons review`; `[review] enabled = false` silences it). The R1 digest stays daily.
- **Q5:** adoption via the three existing paths: persona/config through accepted lesson patches (the `.aw/`-only rule already enforces it), the agent's own habits and observations in its notes (D212, ungated), structural changes to the backlog. Nothing writes outside `.aw/`.
- **Q6:** the review mail goes to the human **and the orchestrator** — the orchestrator's copy makes its inbox the tracking point for pending rulings (the watcher's mail nudges reach it like any other mail).

## What already exists (the feature should ride these, not replace them)

- **Built-in scheduled jobs** (D192-D203, [scheduled-jobs](scheduled-jobs.md)): `cleanup`, `groom`, `lessons`, `health`, `summary` — "the deterministic part is aw's own code and needs no LLM". The governing rule from auto mode: *"aw does what's deterministic and safe by itself, agents give judgment, and the human decides anything irreversible or outside aw's own files. Every job ends in the human's summary as a line or a decision."*
- **The lessons digest job** (D203): daily, mails one `--kind lessons` digest to the `coach` (else the task.manage holders — i.e. the orchestrator on a lean team) outside quiet hours. Inputs already include attributed turns, wakes, every message once, tasks, reapplied merges, decisions, and gates (D210).
- **The lessons store** (`aw lesson`): file → list → decide. **Only the human accepts**; accepted lessons may carry a patch (`L-<n>.diff`) applied under `.aw/` only — which covers `.aw/personas/orchestrator.md` and `.aw/aw.toml`; rejected lessons keep the human's reason; `--target aw` files to agent-watch's own backlog.
- **Groom** (D202): the precedent for mailing an agent findings (one `--kind groom` mail per run, deduplicated, quiet hours, escalate-to-summary after 24h).
- **D212**: a read-only agent may edit its own notes file — the orchestrator's notebook is agent-writable without a human gate.
- **The summary job** (D198): everything ends as a line or decision in the human's 08:00 summary.

## Options

### Option 1 — Deterministic process sections in the lessons digest (no LLM)

Add an **Orchestrator process** section set to the existing daily lessons digest, computed in Go from data already loaded:

- **Mail flow:** volume by kind and route; status mail to the human (count, trend vs last review); mail with no reply; average hops; threads the human never answered.
- **Wake productivity:** per wake label, turns produced vs none (attribution exists); nudges ignored (a wake with no turn in its agent within `idle_after`); repeated hand-fixes (already in the digest — keep).
- **Orchestration:** assigned→started lag per builder; tasks stalled on a named agent (from task history); assignments to a busy builder (one-at-a-time violations); reassignments.
- **Review loop:** review-request→verdict lag; re-reviews of the same task.

The digest goes to the task.manage holder as today. Whoever reads it (the orchestrator, or the human) files lessons with `aw lesson`; accepted lessons patch persona/config under `.aw/` with human approval — the existing path.

- **Pros:** deterministic, free, testable; rides the digest job (no new job, no new channel); follows the "aw does the deterministic" rule exactly; the evidence base Options 2-3 need.
- **Cons:** findings, not proposals — the "learning" step (finding → suggested change) stays a human/agent act; capped at what the sections can express.

### Option 2 — Orchestrator self-review job (agent judgment pass)

A new built-in job, `review` (weekly, quiet hours, deduplicated like groom): wakes the **orchestrator** with a fixed prompt — read the digest's process sections, sample the mail it references, read its own assignment history and its notes — and write **0–N proposals in a fixed, machine-checkable format**:

```
FINDING <evidence: counts, task/mail ids> | PROPOSAL <one line> | WHERE persona|config|habit|notes | RISK low|med|high
```

Stored in `.aw/state/reviews/<date>.md` and mailed `--kind lessons` to the human and the orchestrator (Q6). Every proposal carries its evidence (his evidence-first rule); nothing auto-applies. The human rules each item **adopt | reject | defer** (fixed vocabulary, `aw lesson decide`-style). Adopted items land via the paths below.

- **Pros:** real proposals, not just numbers; fixed format = checkable; evidence-first by construction; weekly opus cost is bounded (the digest is bounded by design — "a section is there only when it has something").
- **Cons:** new machinery (format, storage, dedup, adoption tracking); proposal quality varies by model; a self-audit can be blind to its own patterns — an outside reviewer (coach) would catch more, but a lean team has none.

### Option 3 — Both, staged (recommended)

**Cycle R1 = Option 1** (deterministic sections; immediate value, free, the evidence base).
**Cycle R2 = Option 2** (the agent pass reads R1's sections; proposals in the fixed format; adoption via the existing lessons machinery).

Each cycle is a reviewable slice with its own gate, per the standing sequencing rule. If R1's sections prove noisy or unused, R2 is cheap to cancel.

### Option 4 (deferred) — a `:review` TUI view

The digest + proposals + adoption status as a TUI view instead of (or beside) mail. Cosmetic compared to the loop itself; defer until mail volume proves the channel inadequate. Not recommended for v1: mail is the established channel and the summary already carries the one-line outcomes.

## Where adopted improvements land (the adoption paths)

| Improvement kind | Path | Gate |
|---|---|---|
| Orchestrator process text (persona) | accepted lesson patch on `.aw/personas/orchestrator.md` | human accepts the lesson (existing rule: only the human accepts, patches under `.aw/` only) |
| Process config (nudges, timings, purge ages) | accepted lesson patch on `.aw/aw.toml`, or the human edits it | human |
| The agent's own habits/observations | its notes file | none — D212 already allows a read-only agent to edit its own notes |
| Structural changes (new job, new agent, tooling) | backlog task (`--target aw` precedent, or groom-style finding) | human assigns |
| Anything decided | recorded as a decision (D-number), like every cycle | human |

## Cadence and cost

- Digest (R1): rides the existing daily `lessons` job — no new cost.
- Self-review (R2): weekly, outside quiet hours, one mail; on-demand always available (`aw review now`-style, mirroring `aw lessons review`'s force). Token cost: one bounded opus pass per week per project — the human can set it to off in `[review]` config.
- Every run ends as a line in the human's summary (the standing rule).

## Interactions and dependencies

- **#12/#13 (perf):** the digest reads turns and mail; at pixme scale (18.6k mail) the staged snapshot and incremental readers are prerequisites for a digest that stays cheap. R1 should reuse the digest's existing inputs, not add new scans.
- **#17 (mail budget):** the mail-flow section counts what List returns; the per-box cap must not skew counts (count from the store, note the cap).
- **#23 (mail growth):** the review window is time-bounded ("since the last review", like the digest) so growth does not inflate it; archiving (if built) keeps old-window reads cheap.
- **Groom (D202):** dedup proposals against groom findings (both mail the same agent); a proposal that is really a task goes to the board, not the review file.
- **Quiet hours, dedup, escalation-to-summary:** all reuse the groom/lessons job patterns verbatim.

## Questions (ruled 2026-12-28 — see Decisions)

- **Q1: Which option?** **→ 3** (staged R1 → R2).
- **Q2: Who runs the agent pass?** **→ the orchestrator itself**; a coach, if one is ever added, audits the audit later.
- **Q3: Proposal format?** **→ the fixed plain-text line**, verdicts `adopt | reject | defer`, evidence on every FINDING.
- **Q4: Cadence?** **→ weekly + on-demand**; the digest stays daily; `[review] enabled = false` silences it.
- **Q5: Adoption defaults?** **→ the three existing paths** (lesson patches for persona/config, notes ungated via D212, backlog for structural); nothing outside `.aw/`.
- **Q6: Who receives the review mail?** **→ the human and the orchestrator** (its copy makes its inbox the tracking point for pending rulings).

## Suggested build order (if Option 3)

1. **Cycle R1:** process sections in the digest + a `[review]` config block (sections on/off, window) + tests against fixture mail/wake/task data. Measurable: the daily digest grows an "Orchestrator process" section set with counts and ids, no new scans.
2. **Cycle R2:** the `review` built-in job + fixed proposal format + state file + summary line + adoption wiring to `aw lesson`. Measurable: a weekly review mails ≤ N proposals, each with evidence and a WHERE; adopting one patches the persona under human acceptance.

Each cycle keeps the D-decision and TDD-log conventions. Q1–Q6 were ruled on 2026-12-28 (Decisions above); Cycles R1–R2 are ready to be tasked — nothing is built yet.