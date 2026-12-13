# All-Loop workflow: aw as the only orchestrator (draft)

Status: **parked** (2026-12-12) until the coxswain eval results are in (`evals/coxswain`, first baseline run 2026-12-12 overnight). The remote Loops have rarely succeeded so far: earlier on 2026-12-12, 17 coxswain Loops used about 41M tokens and merged one PR. Building more Loop machinery only makes sense if the evals show Loops can do the work. Two pieces are useful whatever the results, so they're done outside this spec: `aw task amend` (Cycle 47), and classifying failures with automatic retry of infrastructure failures (Cycle 51, D150: rule 5a, plus a class and a hint in the blocked mail for the others; 5d already existed as D128). Nothing else here is built.

## The idea

Today a project runs a team of persistent LLM agents in tmux: product-owner, orchestrator, architect, builders, reviewer, qa and devops. They coordinate by mail. Some builders are remote: each task runs as a coxswain Loop.

The proposal is to make every unit of LLM work a one-shot coxswain Loop, and to make aw the only orchestrator. aw would be a deterministic state machine over the task store and Loop status. Judgment stays with LLMs: splitting a spec into tasks, writing code, reviewing. Routing, sequencing, retries and escalation become code.

## Why: what today showed

- **Mail doesn't reach Loops.** Remote builders can't read mail (D144). The coxswain orchestrator sent cox-builder-1 6 questions that waited hours. pixme's orchestrator sent builder-2 three scope addenda for T-21 that it would never have seen. An LLM orchestrator keeps assuming a conversation that isn't there.
- **Coordination costs more than it delivers.** The orchestrators spent turns on status checks ("T-64 #633: still waiting… 2h quiet"), re-cuts, and spotting superseded drafts.
- **Retries are blind.** T-66 and T-64 each ran 3 rounds. T-66's two reviews named the same three P1s both times, and nothing changed the approach between rounds: same model, same budget. aw only ran another round because a task was unblocked.
- **Failures are cleared by hand.** "maxSteps reached" (pixme T-5, T-6), "claim is empty" (coxswain T-66), and egress "Forbidden" (coxswain T-57, T-59) each needed a human or an LLM orchestrator to notice them and decide what to do. Each has an obvious rule.

## The pieces

### 1. Task graph (new: dependencies and touched paths)

Tasks gain `depends_on: [T-n…]` and `paths: [glob…]`. A task is **ready** when everything it depends on has merged. Two tasks with overlapping `paths` never run at the same time. Today, an LLM orchestrator does both of these from memory ("avoid giving two builders tasks that touch the same files").

`aw task amend T-n -m "…"` appends to a task's text, with history. This is the only way to change what a Loop will be told, and it was missing today (see T-21).

### 2. Decomposition Loop (spec → task list)

When a spec lands (a human merges `intent/<x>/spec.md`), aw starts a **planner Loop**:
- read-only, `delivery: None`, `approval: Manual`;
- its output is a `tasks.yaml`: each task's title, body, acceptance checks, `depends_on` and `paths`.

coxswain's plan approval is the human gate: you approve or reject the task list in `:loops` (D140's badge). Once approved, aw creates the tasks. This replaces the orchestrator's main job, and the architect's when a design is needed. A spec can instead name a design-first step, which is a Loop that delivers an ADR PR.

### 3. Build Loops (exists, with rules added)

These are the builder Loops aw runs today (D110). The goal is the task text, the acceptance checks come from its `checks` block, and delivery is a PR. aw dispatches the next ready task whenever a remote builder has a free slot.

### 4. Review Loops (new)

When a build Loop delivers a PR and CI is green, aw starts a **review Loop** on the PR branch:
- read-only, `delivery: None`;
- the reviewer persona's prompt;
- output is a structured verdict: `{verdict: OK|CHANGES, findings: [{severity, file, line, text}]}`.

aw then acts on the verdict:
- **OK:** apply the merge policy. Today that's a human "merge N"; docs-only changes could merge automatically.
- **CHANGES:** start the next build round, with the findings in its goal. That's today's feedback path (D110), now fed by structured findings instead of a mail body.

Red CI never reaches a review. It goes straight back as feedback, and that costs no tokens.

### 5. Failure rules (new: deterministic escalation)

aw classifies every failed or stalled Loop and applies a rule, instead of mailing someone to decide:

| Class | Seen as | Rule |
|---|---|---|
| infra | SandboxFailed with an empty claim, OOMKilled, image pull, egress Forbidden | retry the same round once; then tell the human, with the classification |
| budget | maxSteps reached, repeated verify failures | re-plan: a planner Loop splits the task in two (needs human approval) |
| no progress | the same P1 findings in two consecutive reviews | escalate the model profile (below); then hand to the human |
| delivery | push or PR create failed | redeliver (exists, `aw loop redeliver`) |

Each task has a round budget (say 4). When it runs out, the task goes to the human with the history.

### 6. Model profiles (new: route by evidence)

A Loop's model comes from a profile:
- `small`: local qwen on vLLM;
- `strong`: Claude or Copilot through an endpoint Secret, which needs that egress allowed in the AgentPolicy.

Tasks start on the profile their size suggests, and escalate on "no progress". The eval set (`evals/coxswain`) measures each profile's pass rate per tier, so the routing rule comes from data. For example, if `small` passes S tasks but not M, M tasks start on `strong`.

### 7. QA (merged into verify, or a post-merge Loop)

Most of qa's job is acceptance checks that a Loop's verify step can run before delivery. What's left, the end-to-end check on the integration branch, is a post-merge Loop per spec, not per task. Its failures become bug tasks that depend on nothing and go to the front of the queue.

### 8. The human's view

There's no mail between agents. The human gets:
- the TUI: tasks, Loops, the approval badge;
- one digest mail when something needs them: approvals, a merge, an escalation;
- the PRs themselves.

Product decisions (writing and approving specs) stay with the human, or with a product-owner agent the human talks to. That's the one conversational role worth keeping.

## What's lost

- **Conversation.** An agent can't ask a question mid-task. A Loop has to stop and fail with a question instead (the claim carries it), and the human answers by amending the task.
- **Shared context across tasks.** Each Loop starts cold. Today's local agents carry context between tasks, which helps with related tasks. coxswain's memory (lessons) partly covers this.
- **Latency per step.** Every Loop pays for sandbox start, clone and workspace volume. That's minutes per step, so a review round trip takes longer than a local reviewer would.
- **Cluster load.** Every review and plan becomes a Loop. T-71 (finished Loops keep their pods and are reconciled every 3s) has to be fixed first, and vLLM capacity is already the bottleneck.

## Order

0. **Prerequisites:** T-71 in coxswain; `aw task amend`; failure classification (rules 5a, 5d need no new Loop kinds).
1. **Review Loops** for remote builders' PRs, replacing the review-request mail to a local reviewer.
2. **aw dispatch rules:** dependencies, paths, round budget, failure rules. The LLM orchestrator stays, but only for decomposition.
3. **Planner Loops with plan approval.** Retire the orchestrator.
4. **Model profiles and escalation,** tuned by eval runs.
5. **Retire the tmux team** for a project, once its eval pass rate and merged-PR rate beat today's.

## Open questions

- Who answers "is this ready to merge" for code changes: always the human, or a policy (CI green + review OK + tier S)?
- Can Loops reach external model endpoints within the AgentPolicy model, or does `strong` mean running Claude locally (D137's reverse switch)?
- Should the product-owner stay as a local conversational agent, or should spec writing be human-only?
