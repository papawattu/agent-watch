# Spec: auto mode — aw schedules, approves and merges remote Loops

**Status:** decided (the human, 2026-12-14): merge included; Loops run whenever capacity allows (no time windows); the orchestrator approves inside aw's rules; the Loop budget and capacity are shared across projects. Builds on [coxswain-remote-agents.md](coxswain-remote-agents.md) (D-B1–D-B6, D156–D158), [subagents.md](subagents.md) §1 (endpoints and slots, D151) and D146 (orchestrator Loop approval). Takes pieces of the parked [all-loop-workflow.md](all-loop-workflow.md) (§4 review, §5 failure rules) without un-parking it. Author: Claude.

## Problem

A remote task needs a person at every step. Building D156–D158 on coxswain (2026-12-14) took, per Loop:
- a plan approval (five, two of them made by another project's orchestrator before D158);
- a review, sent by hand as changes-requested;
- approved, `aw merge`, qa-passed and accepted, all sent by hand;
- `make install` and a restart of every team.

Things also went wrong along the way:
- **Out of steps:** T-1's first round ran out of `maxSteps` twice before it finished.
- **Approve failed:** `aw loop approve` failed while coxswain's plan-reading pod was Pending.
- **No reviewer:** delivery stalled because the task had none.

And nothing schedules the work:
- The dispatcher gives a named agent its assigned tasks in ID order, up to `max_loops`.
- Loops use the in-cluster `vllm-qwen36-27b` Service (192.168.1.20, the balancer in front of pi6 and pi8), which serves the **same GPUs** as the local pi agents. aw counts neither the Loops' load nor other projects' load on those GPUs.
- Three projects (coxswain, pixme, agent-watch) share the sandbox nodes cox1–3 and the GPUs, and each schedules as if it were alone.

## The idea

`[auto]` turns a project's remote work into a pipeline that aw runs: queue → dispatch (when capacity allows) → plan approval (rules, then the orchestrator) → Loop → review → merge (rules) → check after merging → done. The human hears about it only when a rule says so, in one digest.

Judgment stays with LLMs: the orchestrator's approval, the reviewer's verdict and the builder's work. Ordering, capacity, budgets, retries, merging and escalation are aw's code.

## Decisions

### A1. Cluster-wide limits (`~/.config/aw/cluster.toml`)

Capacity and budget are shared, so they live in one file that every project's aw reads, not in each `aw.toml`:

```toml
[loops]
max_active      = 3          # Loops running at once across all projects (one per sandbox node)
tokens_per_day  = 50_000_000 # all projects' Loops together; 0 = no limit
endpoint        = "vllm"     # the [endpoints] name the Loops' model counts against

[endpoints.vllm]             # shared slot counts: these override the projects' own entries
slots = 2
[endpoints.vllm-pi6]
slots = 1
[endpoints.vllm-pi8]
slots = 1

[groups.qwen-gpus]           # endpoints that share hardware: load on one counts on all of them
endpoints = ["vllm", "vllm-pi6", "vllm-pi8"]
slots     = 2                # the hardware's real capacity: pi6 + pi8
```

- **Missing file:** each project keeps today's behaviour (its own `[endpoints]`, no Loop limits).
- **Counting Loops:** every aw-labelled Loop (`agent-watch/project` set) in `[coxswain] namespaces` that's active counts, whatever its project. The dispatcher lists them without the project selector, read-only, for counting only. D158 still limits *acting* to the project's own Loops.
- **Counting local agents:** each local agent counts on its endpoint, across every project in the projects list (D134). aw reads each project's state the way the TUI's project switcher does.
- **Hardware groups:** a group's load is the sum over its members, and it's full when it reaches the group's own `slots`, the hardware's real capacity (here pi6 + pi8 = 2). Members' own slot counts still apply to each member, so `vllm-pi6` alone can't take both slots. This is what lets `vllm` (the balancer) be counted without counting the GPUs twice, the reason it was kept out of the `qwen` pool. (Amended 2026-12-14 while building: the first draft listed only the members, which left the group's capacity unknown.)

### A2. The queue

- **What's queued:** a task is queued for remote work when it's assigned to `@remote` (any agent with `runtime = "coxswain"` in the project) or to a named remote agent. `aw task assign T-n @remote` is new. A named owner still pins the task to that agent. (Built 2026-12-14: `@remote` resolves at assign time to the remote agent with the fewest open tasks, so mail and history name a real agent.)
- **Order:** priority (`urgent`, `normal`, `low`; a new `--priority` on `aw task new` and `amend`), then the oldest assignment first.
- **When it runs:** whenever capacity allows. Each pass, the dispatcher takes queued tasks in order while every gate is open:
  1. **cluster:** active Loops < `max_active`;
  2. **model:** the Loops' endpoint group has a free slot;
  3. **budget:** today's Loop tokens (UTC day, summed from all aw Loops' `status.budget`, including finished ones from today) < `tokens_per_day`;
  4. **agent:** that remote agent has fewer than `max_loops` active Loops;
  5. **rounds:** the task is within `max_rounds`.
- **Waiting is visible:** a task that waits records why ("vllm group full (2/2)", "3/3 Loops active", "budget 50.1M/50M"). `aw queue` and a `:queue` view list the queued tasks, in order, with their reasons.
- **Fairness:** when several projects wait on the same gate, the project whose Loop started least recently goes first. Each watcher reads the others' newest Loop start time from the cluster.
- **Budget spent:** the queue holds, and the human gets one mail per day per project. Running Loops aren't stopped.

### A2a. Handing out tasks (D261, the human's request, 2026-12-30)

`[auto] assign = "human" | "rules"` (default `human`: the human or an agent with task.manage assigns, as before).

With `rules`, each pass of the watcher gives ready tasks to builders with room, as `aw task assign` does, and names the project's reviewer when the task has none.
- **Ready:** the task is new, has no owner and waits for nothing (`aw task wait`), and everything it comes after is merged: the tasks in its `after` list (`--after`), and those of the slices its plan says it needs (`Needs **S1**`). A need that aw can't follow, such as a decision, holds the task for a person.
- **Merged:** in QA, passed or accepted, or closed after that. Merged but not pushed (D233) isn't enough. Closed or rejected without a merge holds what depends on it.
- **Room:** one task under way for a local builder, `max_loops` for a remote one. A task counts until it is merged (D267), as the next one would start without its work. A blocked one doesn't.
- **Order:** priority, then the oldest. The builder with the most room gets it.
- While any task moves, nobody is asked to assign one (D266). When nothing moves and new tasks are still held, the managers are told, or the human without any.
- It works without an orchestrator, for local and remote builders, and doesn't turn on auto mode (its jobs, summary and refill).
- `aw task next` shows the same answer at any time and changes nothing.

### A2b. Dark mode: nobody watching (D262, the human's request, 2026-12-30)

`[auto] dark = true` runs a project's Loops from a new task to a pushed merge without a person or an orchestrator. It sets `assign`, `approve`, `merge` and `push` to `rules`; one that is set in aw.toml keeps its value.

- **`aw init --dark`** (D264) sets a project up for it: every agent a coxswain Loop, with the Loop templates. With `--local` the agents run on this machine. `--check` is the command each merge must pass, `--git-secret` the cluster's secret for the repo. The model, its endpoint and the namespace are this cluster's: edit them for another.
- **It needs** a builder, a reviewer (a remote one with `review_loops`), and `before_merge_check` or `after_merge_check`. `aw up` and `aw doctor` refuse it otherwise.
- **With local builders** (D264) somebody with `merge` merges (devops), and `before_merge_check` is required: an agent's `aw merge` runs it on a trial merge first, and a failure sends the task back. `protect` isn't enforced for their work; `after_merge_check` isn't run.
- **`approve = "rules"`:** the watcher approves each plan that passes A3's rules. It does so only for a Loop with this project's label, whose task is in progress and belongs to the Loop's agent. A stopped plan waits for the human, who is mailed once. With today's budget spent, a plan waits for the next day. A failed read or approval is tried again.
- **`push = "rules"`:** the watcher pushes the integration branch when its remote lacks its commits, whoever made them. It never forces, and waits while a check after a merge may still revert it. When a push fails, the human is mailed once and aw tries again every 10 minutes.
- **`max_blocked`** (3): with this many tasks blocked, `assign` hands out no more. Work under way goes on.
- **`unprotect`** takes paths out of the default `protect` list, for example `["go.mod", "go.sum"]` in a new project. `.aw/**` can't be taken out.
- **What still waits for the human:** stopped plans, protected paths in a diff, blocked tasks, and tasks held by a decision. The daily summary has them.
- **What bounds the cost:** `max_rounds`, and cluster.toml's `max_active` and `tokens_per_day`. Without `tokens_per_day` nothing limits a day's tokens.

### A3. Plan approval: the rules, then the orchestrator

`[auto] approve = "human" | "orchestrator" | "rules"` (default `human`, today's behaviour; `rules` is A2b's).

With `orchestrator`, when a Loop reaches AwaitingApproval, aw first checks the rules:
- **Protected paths:** the plan doesn't say it will change any path matching `[auto] protect`. Since D197 a plan that only mentions one (plans and backlogs name `.github/workflows/ci.yml` as context) isn't stopped: a protected path counts as changed when a change word (edit, update, add, replace, delete, touch, …) comes before it in its sentence and no negation (not, don't, never, leave, keep, …) does. The orchestrator's mail lists every protected path the plan mentions, and the merge still refuses a diff that touches one. The default is `[".github/**", "go.mod", "go.sum", "**/*secret*", "**/*credential*", ".aw/**"]`, and the project can add to it. PLAN.md was in it until D181: coxswain's planner writes its plan as PLAN.md, so every plan names it; a repo whose own PLAN.md matters adds it. A plain match on the plan text would have caught T-2's first plan, which said it would replace PLAN.md.
- **Size:** the plan is at most `[auto] max_plan_bytes` (8 KiB).
- **Budget:** the task is within its rounds and today's budget.

Then:
- **A rule fails:** the plan waits for the human. The approval mail names the rule.
- **All rules pass:** the orchestrator gets the approval mail (D146) and decides with `aw loop approve` or `reject`.
- **No answer:** if the orchestrator hasn't decided within `[auto] approve_wait` (30m), the plan goes to the human.
- **The orchestrator can't override a rule.** `aw loop approve` re-checks the rules when an agent runs it, and refuses with the rule's reason.

aw also retries `approve` and `reject` while coxswain's plan-reading pod is Pending (3 tries, 15s apart), instead of failing at once.

### A4. Review

Auto mode needs a real reviewer:
- **Who reviews:** the task's reviewer is the project's reviewer persona (`@reviewer`) unless the task names one. Delivery sends `review-request` as today.
- **Required:** a project in auto mode with no reviewer agent is refused by `aw doctor` and by `aw up`. agent-watch's placeholder `reviewer` doesn't count, and it stays out of auto mode until a review Loop exists (all-loop §4, not in this spec).
- **The verdict drives the next step:** `changes-requested` forks the next round (D-B5). `approved` goes to A5.

### A5. Merge by rules

`[auto] merge = "human" | "rules"` (default `human`).

With `rules`, an `approved` task is merged by the watcher, sent as `devops` or as the watcher, when:
- the Loop's verify passed (`Delivered=True`, after `Verifying`);
- the reviewer approved this round's branch, not an earlier one;
- the diff against the integration branch touches no `protect` path;
- if the task has `paths`, the diff stays inside them;
- `aw merge` finds no conflicts. A conflict sends `changes-requested` as today (D12). A Loop can't merge, so its next round starts from the task's branch with the integration branch merged in and the conflict markers left for it (D267); a check fails while one is there. Rounds for conflicts come on top of `max_rounds`, at most as many again.

**The check before merging (D199):** `[auto] before_merge_check`, if set, runs before anything merges. The watcher makes a trial merge of the approved branch into the integration branch in a worktree of its own (`.aw/state/pre-merge/<task>.tree`, removed afterwards) and runs the check there, with `AW_TASK`, `AW_MERGE_HEAD` (the trial merge) and `AW_HOME` (the project's `.aw`, so `aw run` works from the trial worktree). A check written for `after_merge_check` runs unchanged.
- **It fails:** nothing is merged. The task goes back to its owner as `changes-requested` with the check's output, and the managers get a copy. A remote builder's next round starts from that mail.
- **It passes:** the merge goes ahead. If the real merge's tree is the tree the check passed on, `after_merge_check` is skipped. If the integration branch moved meanwhile, it runs as usual.
- It runs in the background like the check after merging, one at a time, and holds other merges while it runs. A file in `.aw/state/pre-merge/` records it, so a restart runs it again, and a pass on the same branch tip isn't repeated. A new round (a new tip) is checked afresh. A trial merge that conflicts runs no check: the real merge reports the conflict.

Why: pixme's T-226 and T-229 merged with tests that a run on the cluster had already shown failing, because the reviewer approved before that warning reached the orchestrator. Each cost a revert and a follow-up task.

**The check after merging:** `[auto] after_merge_check` runs once the merge is done, for example `aw run -- go test ./...` (D154, on the cluster).
- **It passes:** the task goes to qa as today. With no qa agent, the watcher sends `qa-passed` and `accepted`.
- **It fails:** aw reverts the merge commit (`git revert -m 1`). It files a `bug` task, with the check's output, that depends on nothing and goes to the front of the queue. The task goes to `blocked`, and the human is told.
- **It runs in the background (D183).** The watcher's tick waits 2 seconds for it, then carries on, and a later tick settles the result. Nobody hears of the merge until then. While it runs, the task shows as waiting in `aw queue`, and no other task merges, so each check judges one merge. A file in `.aw/state/merge-checks/` records it, so a restarted watcher runs it again, provided the merge commit is still on the integration branch. A slow check, such as browser tests in an `aw run` Job, no longer freezes the watcher. The check gets `AW_TASK` and `AW_MERGE_HEAD` (D189), so it can diff the merge even if HEAD has moved on since: `git diff --name-only "$AW_MERGE_HEAD^1" "$AW_MERGE_HEAD"`.

**Hook:** `[auto] after_accept` runs a command after acceptance, such as `make install`. It's off by default. aw never restarts teams from a hook while a Loop of the same project is running.

**Waiting for the push (D233):** with `[settings] merged_after_push`, a merge by rules is recorded once its check passed, and `aw queue` shows it as `merged as …, not pushed`. The `merged` mail, and with no qa agent `qa-passed` and `accepted`, follow once the push is seen. A merge that somebody reverts or drops before the push blocks the task and tells the human, or the rules would merge it straight back.

**After a revert (D190, D239):** git counts the commits of a reverted merge as merged, so merging the branch again would bring in only what is new on it. aw puts the reverted work back first. With new commits on the branch, all of it is one merge commit, and its message names the revert it undoes. With none it is a commit `Reapply T-n: …`. The check before merging, `protect` and the check after merging judge all of it. A conflict leaves the integration branch as it was, and the owner gets the commands that put the work back on their branch.

**Not automatic:** pushing the integration branch (unless `push = "rules"`, A2b), and closing PRs on the forge, stay outside aw as today. GitHub marks the PRs merged when the branch is pushed.

### A6. Failures with no one watching

- **`maxSteps reached` (PhaseBlocked, ends `Failed:PhaseBlocked`):** the next round runs with `spec.loop.maxSteps` doubled, once per task, as an override per round. If that round fails the same way, the task is blocked with "too big for one Loop: split it" to the orchestrator, which owns splitting (`task.manage`).
- **Infrastructure:** D150's single automatic retry stays as it is.
- **Gone or stuck Loops:** D127 stays as it is. In auto mode, unblocking is the orchestrator's job, not only the human's.
- **Out of rounds:** the task goes to the human with its history.

### A7. What the human sees

- **One digest per project per day,** plus one at once for anything waiting on the human. The digest says: what ran, what was delivered, merged and reverted, the tokens used against the shared budget, and what needs the human (plans stopped by a rule, blocked tasks, failed checks).
- **Views:** `:queue` and `:loops`. Mail about individual Loop events goes to the orchestrator, not the human, in auto mode.

## Configuration

```toml
[auto]
dark = false                        # true: assign, approve, merge and push are "rules" unless set (A2b)
approve = "orchestrator"            # human | orchestrator | rules
merge   = "rules"                   # human | rules
protect = ["internal/cli/init.go"]  # added to the defaults
approve_wait = "30m"
max_plan_bytes = 8192
before_merge_check = ""                   # e.g. the same line as after_merge_check (D199)
after_merge_check = "aw run -- go test ./..."
after_accept = ""                   # e.g. "make install"
```

## Safety

- The rules come before any LLM decision, and an agent can't approve past them (A3).
- Merging needs a green verify, a real reviewer's approval of the latest round, and a diff clear of protected paths. A failed check after merging is reverted automatically (A5).
- aw counts other projects' Loops but acts only on its own (D158).
- Pushing stays with the human, unless `push = "rules"` (A2b).
- `[auto]` is off unless set, per project. The cluster file only adds limits.

## Order (one cycle each)

1. **A1:** cluster.toml, counting Loops against `max_active` and the endpoint group, hardware groups, and counting local agents across projects. Useful even without auto mode: it stops Loops and local agents overloading pi6 and pi8 together.
2. **A2:** `@remote`, priority, the queue order, `aw queue` / `:queue` with reasons, and the daily shared budget.
3. **A3:** the approval rules, the orchestrator step, `approve_wait`, the rule check on agents' `aw loop approve`, and the approve retry.
4. **A6:** the automatic `maxSteps` bump and split hand-off, and orchestrator unblocking.
5. **A4 and A5:** the reviewer requirement, merging by rules, the check after merging with revert and bug task, and `after_accept`.
6. **A7:** the digest, and moving Loop event mail to the orchestrator.

## Acceptance criteria

1. With cluster.toml `max_active = 1` and a pixme Loop running, an agent-watch task assigned to `@remote` waits, with the reason "1/1 Loops active". It's dispatched on the first pass after the pixme Loop ends.
2. With the `qwen-gpus` group full from two local pi agents on pi6 and pi8, a queued task waits with "qwen-gpus full (2/2)".
3. Two `@remote` tasks, one urgent and one normal (older), dispatch urgent first.
4. Today's Loop tokens over `tokens_per_day`: nothing dispatches, and the human gets one mail that day.
5. A plan that changes a protected path (for example `update .github/workflows/ci.yml`) waits for the human, and the mail names the rule. A clean plan goes to the orchestrator, and the orchestrator's approve of the first plan is refused. With no decision after `approve_wait`, the human is mailed.
6. `approve` retries while the plan-reading pod is Pending and succeeds once it runs.
7. A Loop failing with PhaseBlocked "maxSteps reached": the next round's manifest has `maxSteps` doubled. A second such failure blocks the task to the orchestrator with the split hint.
8. An approved task whose diff touches only allowed paths is merged by the watcher. The check after merging fails, the merge is reverted, a bug task is filed and the task is blocked. A diff touching `.github/` isn't merged automatically.
9. Without `[auto]`, every existing test and behaviour is unchanged.

## Open questions

- The fairness rule (A2) prefers the project that has waited longest. Should one project be able to have a larger share, for example `share = 2`?
- Review Loops (all-loop §4) would let remote-only projects like agent-watch use auto mode. Should they come next, or wait until the coxswain evals are in (as the all-Loop spec is parked)?
