# Spec: scheduled jobs — cleanup, grooming, lessons and a summary for the human

**Status:** decided (2026-12-15, see Open questions). Step 1 of the Order, the scheduler, is built (D192, Cycle 92): `[schedule]` command jobs, `schedule.json`/`schedule.jsonl`, `aw schedule` and `aw schedule run`, and the digest as the built-in job `digest`. Step 2, the summary, is built (D198, Cycle 98): the daily summary at 08:00 replaces the digest, mailed to the human only, with "Needs you" decisions (push, refused merges, stopped plans, PRs to close) deduplicated with their ages, `aw decisions` and `:decisions`. Step 3, cleanup, is built (D200, Cycle 100): `aw cleanup [--dry-run] [--approve [kind...]]` and the built-in job `cleanup` (daily at 03:00) for worktrees, local `aw/*` branches, aw's pruned worktree entries, mail, state logs and `aw run` records, each kind a dry run in the summary until the human arms it; scratchpads are reported only. Task archiving and remote `aw/run/*` branches come later. Step 4, health, is built (D201, Cycle 101): `aw health [--json]` and the built-in job `health` (hourly) checking aw doctor's findings, the endpoints the team's agents use, the cluster and git remote, disk free and a large unpushed backlog, with results in `.aw/state/health.json`, the summary's "Health:" line, and a mail to the human only when a failure blocks the team, once when it starts and once when it recovers. Step 5, groom, is built (D202, Cycle 102): `aw groom [--json]` and the built-in job `groom` (every 6h) finding unassigned, long-blocked and stale tasks, qa-failed tasks with no open bug, open bugs of finished tasks and near-duplicate titles, with thresholds in `[groom]`; one `--kind groom` mail per run to the orchestrator with the findings it hasn't been sent (outside quiet hours), deduplicated in `.aw/state/groom.json`; what it hasn't settled within `[groom] escalate` (24h) goes to the summary's decisions; and `aw task close T-x --duplicate-of T-y`, with the close rule of Open question 5 in the task store: only the human closes a task the human created. Deferred backlog items older than 30 days are left out: `aw backlog` items carry no date. Step 6, lessons, is built (D203, Cycle 103): the built-in job `lessons` (daily) mails one `--kind lessons` digest to the `coach` (else the task.manage holders) outside quiet hours, with `aw usage`'s numbers and S3's evidence: reverts by the check after merging and whether they were judged false, changes sent back by before_merge_check, retries (D172, D150, and D185 review Loops that failed twice), repeated hand-fixes (typed lines, now logged with their text, and the human's repeated mail) and the last review's cost; `aw lesson` files, lists and decides lessons (only the human accepts, patches only under `.aw/`, `--target aw` goes to agent-watch's backlog). Flaky tests and starvation are left out: aw keeps no check output that shows a rerun, and records no time held behind a full endpoint. Author: Claude, 2026-12-14, after the first day of pixme in auto mode. **Builds on** [auto-loops](auto-loops.md) (the daily digest D177, Loop cleanup D178, the background check D183) and [lessons](lessons.md) (4d, decided, not built yet).

## Problem

aw does a lot of clean-up and reporting, but only as a side effect of something else, or when someone remembers to run it. After one day of auto mode, the pixme machine held:

- **Disk:** 253 MB of agent worktrees under `.aw/worktrees`, including those of builder-1 and builder-2, which now run remotely and will never use them again. 43 git worktrees and 229 local `aw/*` branches. 11 GB in 904 scratchpad folders under `/tmp/claude-1000/s`. 43 MB of mail and 26 MB of state, with the jsonl logs only growing.
- **GitHub:** 3 open PRs from coxswain Loops whose branches aw has already merged locally. Nothing closes them.
- **The board:** 225 task files. Bugs sit in `new` with nobody assigned (T-223 for 20 minutes, while the orchestrator waited for its endpoint). Tasks stay blocked with no one deciding (T-217 and T-220 after false reverts). Some tasks are already done by other tasks.
- **Knowledge:** the same kinds of mistakes came back several times in one day, and nobody wrote them down where the next run would see them:
  - a review verdict cut to its last 1,310 bytes (D185);
  - a test server missing UAT's feature flag, so two good merges were reverted;
  - a skip list that is out of date as soon as a flag changes;
  - a single-slot endpoint shared by three agents.
- **The human** gets the daily digest (Dispatched, Merged, Reverted, blocked tasks). It doesn't say what only they can decide: pushes waiting, refused merges, plans stopped by a rule, cleanup that needs a yes, lessons to accept, what the budget and disk look like.

## The idea

One mechanism, **scheduled jobs**, which the watcher runs on a timer the way it already runs the digest. A job is either:

- **built in:** `cleanup`, `groom`, `lessons`, `baseline`, `health`, `summary`. The deterministic part is aw's own code and needs no LLM.
- **a command:** any shell line, including `aw run -- …` to run it on the cluster.

The rule from auto mode holds: **aw does what's deterministic and safe by itself, agents give judgment, and the human decides anything irreversible or outside aw's own files.** Every job ends in the human's summary as a line or a decision. Nothing runs that the summary doesn't mention.

## Jobs

### S1. `cleanup` (deterministic, daily)

What aw creates, aw removes once it's no longer used. Each kind has a safe rule and a rule for what goes to the human:

| What | Removed by aw | Asked of the human |
|---|---|---|
| Agent worktrees `.aw/worktrees/<agent>` | an agent no longer in the team, or now remote, with a clean worktree and no unpushed commits | the same, but with changes or unpushed commits: listed with `git status` |
| Local `aw/*` branches | merged into the integration branch, or the task closed, accepted or rejected more than `keep` ago (extends D133's branch cleanup to every branch aw made) | unmerged branches of finished tasks |
| `git worktree` entries | ones whose folder is gone (`git worktree prune`) | linked worktrees aw didn't make: never touched |
| coxswain Loops | already D178: kept, run on schedule as well as on events | — |
| Remote run branches `aw/run/*` | left behind by an `aw run` that died (its Job is gone) | — |
| Open PRs from Loops | — | a PR whose branch is merged into main: "close PR #605? (merged locally as 9dad852)". aw never acts on GitHub by itself |
| Mail | `aw mail purge` rules (read and older than `mail_keep`, or the task is finished), run daily | — |
| State logs | jsonl logs over `log_max` (typed, sessions, wake, refusals) rotated into `.aw/state/old/` and gzipped; older than `log_keep` removed | — |
| Task files | finished tasks older than `task_keep` moved to `.aw/tasks/archive/`. `aw task` still finds them, and `:tasks` hides them | — |
| `aw run` records `.aw/state/runs/*.json` | older than `keep` | — |
| Scratchpads `/tmp/<user>/s/*` | **not by default.** They belong to Claude Code sessions, not aw | a total and a count older than 7 days, with the command to remove them; opt in with `scratch = "7d"` |

- **Dry run first.** `aw cleanup --dry-run` prints exactly what the job would do, and the first scheduled run of each kind is always a dry run that goes to the human: "cleanup would remove 2 worktrees (180 MB), 211 branches, rotate 3 logs: ok?" A yes (`aw cleanup --approve`) arms that kind. After that it runs alone and reports only totals.
- **Never:** anything outside the project and aw's state dir unless opted in; a worktree with uncommitted or unpushed changes; a branch that isn't merged and whose task is still open; anything on GitHub.

### S2. `groom`: the backlog (deterministic findings, then the orchestrator)

aw finds the candidates without an LLM. The orchestrator judges them, and the human decides what the orchestrator can't.

- **Found by aw:**
  - unassigned tasks older than `groom.unassigned` (default 2h in auto mode);
  - tasks blocked longer than `groom.blocked` (24h), with the block note;
  - qa-failed tasks with no open bug;
  - bugs whose parent is closed;
  - tasks with no history entry for `groom.stale` (7d);
  - near-duplicate titles (same words, ignoring order and case);
  - deferred backlog items (`aw backlog`) older than 30 days.
- **The orchestrator** gets one `--kind groom` mail with the list, then assigns, closes with a reason, merges duplicates (`aw task close T-x --duplicate-of T-y`, new) or unblocks. aw re-checks its actions as it does plan approvals. Closing needs `task.manage`, and a task the human created can only be proposed for closing.
- **The human** sees what the orchestrator wouldn't or couldn't settle, in the summary's decisions.

### S3. `lessons`: what the team learned (4d, run on a schedule)

The lessons spec is already decided: a daily `lessons` digest from `aw usage`'s numbers and the mail, which the orchestrator turns into proposed persona, tool and settings changes (`aw lesson`), and the human accepts or rejects. This spec runs it as a scheduled job and adds **operational evidence** to the digest, which the first day of auto mode showed is where the costly lessons are:

- **Reverts** by the check after merging, with each one's output and whether it was later judged false (the bug closed as "not a bug", the task merged again unchanged). A false revert is a lesson about the check, not the code.
- **Retries:** review Loops re-run for no verdict (D185), Loops bumped for maxSteps (D172), and infrastructure retries (D150).
- **Flaky tests:** tests that failed, then passed on the rerun in `e2e-remote.sh`, counted per test over the period.
- **Starvation:** time agents spent held by a full endpoint, per endpoint and agent. pixme's orchestrator waited behind a single 5060 slot.
- **Repeated hand-fixes:** commands the human typed into agents (`state/typed.jsonl`) and mail the human sent repeatedly with the same correction.

Lessons are **for the project or for aw.** A lesson can target the project (a persona, the skip list, a flag the test server is missing) or aw itself (`--target aw`, which files a backlog item in agent-watch rather than changing the project). Accepted lessons are kept in `.aw/lessons/` and named in the persona or protocol they changed, so a new session sees them.

### S4. `baseline`: keep the checks honest (weekly, on the cluster)

The check after merging is only as good as its skip list and its environment. Weekly, the full browser suite runs on clean main (`E2E_ALL=1 aw run -- bash scripts/e2e-remote.sh`, about 22 minutes) and aw compares the result with the skip list:

- a test on the skip list that now passes: "remove it from the skip list?" (a decision, or a lesson);
- a test that fails on clean main and isn't on the skip list: an environment gap or a real regression on main. It's filed as an urgent bug, since every merge's check would now fail on it.

The job is a command (`run = …`); aw only compares the failing test names with the skip file named in `[schedule.baseline] skip_file`. A project without browser tests doesn't configure it.

### S5. `health` (hourly, deterministic)

What has gone quietly wrong, before an agent trips on it:

- `aw doctor`'s findings: stale binaries in long-running processes (D184), orphaned servers, duplicate watchers;
- endpoints down or slow: each model endpoint answers `/v1/models`, and with metrics configured, waiting requests and KV use (D180);
- coxswain reachable, its controller Ready, the git remote reachable;
- disk free on the project's filesystem and the scratch dir, below `health.disk_min`;
- the integration branch ahead of its upstream by more than `health.unpushed` commits (pushing stays with the human).

Health only reports, in the summary, and mails the human at once only when something blocks the team (an endpoint every agent uses is down, the disk is nearly full).

### S6. `summary`: one message for the human (daily, replaces the digest)

The digest (D177) becomes the summary. Its first section is **decisions only the human can make**, each with the exact command:

```
Needs you (5):
  push      main is 7 commits ahead of origin (T-217, T-220 merged)      git push
  merge     T-230 not merged by rules: touches go.mod                    aw merge T-230
  plan      builder-1-t-231-1 stopped: mentions .github/workflows/ci.yml aw loop approve … | reject …
  cleanup   first run: remove 2 worktrees (180 MB), 211 branches         aw cleanup --approve
  PR        close #605, #607 (merged locally)                            gh pr close 605 607
  lesson    L-12 add DEDUP_ENABLED to e2e-remote.sh (from 2 false reverts) aw lesson accept L-12

Blocked (2): T-221 waiting on T-223; T-226 for 26h, no one has decided
Done today: 4 merged, 1 reverted (T-217, false: script lacked a flag), 6 accepted
Spend: Loop tokens 12.4M of 40M; local GPUs busy 61% (pi6), 74% (pi8), 5060 held agents 2h10m
Disk: worktrees 253 MB → 70 MB after cleanup; scratch 11 GB (not managed)
Health: ok, except the aw tui (pid 1770824) runs an old binary
```

- Decisions are deduplicated across days: an open decision stays on the list with its age, rather than coming back as a new mail.
- A decision also shows in the TUI (`:decisions`, new) and in `aw decisions`, so the human can act without the mail.
- `summary_at` sets when it's sent (default 08:00 local), and `summary_to` who gets it (default the human; in auto mode the managers get a copy without the decisions section).

### S7. Other regular jobs this enables

Configured as command jobs, nothing new in aw:

- **Dependency and security checks,** weekly: `govulncheck ./...`, `npm audit --omit=dev` in `acceptance/`. A finding files a task through `aw task new`.
- **coxswain evals,** nightly, for the coxswain project.
- **A spend report** weekly, from `aw usage --since 7d --json`.

### S8. `trim`: cut what every turn re-reads (daily, deterministic findings, then the orchestrator)

**Evidence (pixme, 24 hours to 2026-12-14 22:40, `aw usage --since 24h`):** six local agents used about 830M tokens, about 95% of them cache reads. The orchestrator took 2,032 turns at about 92k tokens of context each. The personas are small (1 to 2 KB built in, 16.7 KB in all for pixme's custom ones). The weight is elsewhere:
- **Notes files** an agent reads at every session start: the reviewer's is 133 KB, product-owner's 58 KB, qa's 29 KB. `.aw/notes/` holds 670 KB, much of it logs (`devops-*.log`) that nobody needs in context.
- **Long sessions:** a context grows until the hand-off at 80% (D131). Every turn re-reads all of it.
- **Wake-ups:** every nudge, reminder and cc'd notice is a full turn (lessons.md's waste list).

The job:
- **Measures, with no LLM:** per agent, the bytes it loads at a session's start (persona, protocol, skill, notes), its average context per turn, and turns per task. It shows each against the team's median and against the previous week.
- **Flags:** a notes file over `trim.notes_max` (default 16 KB); log files under `.aw/notes/` (moved to `.aw/notes/old/` with the cleanup job's arming); a persona over `trim.persona_max` (4 KB); a section of a persona or the protocol that no transcript ever quoted or acted on in 30 days.
- **Asks the agent itself** to compact its own notes file (one `--kind trim` mail at Normal priority, outside quiet hours): keep decisions, open items and standing facts, drop history already in the task board and the git log. The agent is the one who knows what matters. The job compares the size before and after, and a notes file that grew back within a week is a lesson.
- **Proposes persona trims as lessons** (`--target persona:<name>`), with the evidence, for the human to accept. The persona files in pixme are the human's, so nothing changes without a yes.
- **Lowers `handoff_at`** per agent as a proposal when its turns cost far more than the team's: a fresh session with a hand-off note is cheaper than a 90k-token context re-read 2,000 times.

### S9. `tune`: settings from the metrics (daily, proposals)

aw already collects what it needs: turns and tokens per wake reason (`typed.jsonl`), time held per endpoint (D151, D180), the load gate's readings from vLLM (`num_requests_waiting`, `kv_cache_usage_perc`), Loop steps and tokens per task (D126), and rounds, retries and reverts. `tune` turns these into **proposed settings**, each with the numbers behind it, as decisions in the summary:

| Signal | Proposal |
|---|---|
| A wake reason whose turns mostly end with no tool call or mail (an idle "ok") | add that kind to `nudge_skip`, or a longer `nudge_delay` (lessons 4d) |
| An endpoint full more than 30% of the day while its GPUs show room (waiting 0, KV under 50%) | raise its `slots` |
| An endpoint whose vLLM queue waits (waiting over 0) more than 10% of the day | lower its `slots`, or move an agent to another endpoint |
| An agent held more than an hour a day behind one slot (the 5060 on 2026-12-14) | move it to a pool with room, naming the model change |
| Loops that end Implementing near maxSteps, or are bumped (D172), for one kind of task | raise that template's `maxSteps`, or split such tasks |
| Loops that finish in a fraction of maxSteps | lower it, which stops a runaway sooner |
| Review Loops re-run for no verdict, or long verdicts (D185) | a shorter verdict format in the review goal |
| `max_active` reached most of the day with Loops waiting, while the GPUs have room | raise `max_active` |
| A merge check whose browser run takes over 15 minutes | narrow the spec selection, or a prebuilt image (the `pixme-e2e` idea) |

`tune` never changes a setting itself. An accepted proposal is applied with the existing commands (`aw harness --save`, editing `aw.toml`), and the next week's numbers show whether it helped. That before-and-after goes in the lessons digest.

### S10. `scale`: agents up and down with the work (every 15 minutes, deterministic)

**Problem:** a local agent with nothing to do still costs: its session holds context, the watcher nudges it, and it holds an endpoint slot while busy with nothing. pixme kept qa, devops and product-owner running all day for a few tasks each. A remote agent costs nothing when idle, since Loops start per task. So scaling is about **local** agents. This is the "team scaling" half of 4e, which PLAN.md lists as next.

- **Down:** a local agent with no open task in its states (for qa: tasks in in-qa; for the reviewer: in-review with a local reviewer; for a builder: assigned or in progress), no unread mail it acts on, and idle for `scale.idle` (default 30 minutes) is stopped. It gets a hand-off first, as for a harness switch (D136), so the next session starts from its notes. Its mail keeps arriving; it isn't removed from the team.
- **Up:** a stopped agent starts when work arrives for it: a task enters a state it handles, or mail of a kind it acts on comes in. Urgent kinds (D180) start it at once; others wait for the next 15-minute pass, so a burst of mail costs one start, not many.
- **Within limits:** `[team]` counts become maxima, and `scale.min` keeps some always on (the orchestrator, by default). A start waits for endpoint capacity like any turn (D151, D180).
- **Builders by queue length:** with `builder = 3` and one assigned task, one builder runs. A second starts when the queue reaches `scale.per_builder` (default 2) tasks per running builder. This is the existing `team.scale` capability for the orchestrator, made automatic. The orchestrator can still pin a count.
- **The summary** shows agent-hours used against the maximum, and the agents stopped and started.

### S11. Mail: clean up and redeliver (hourly, deterministic)

**Clean up:** `aw mail purge` runs daily under the cleanup job (S1): read mail older than `mail_keep`, and unread mail whose task is finished. It stays a dry run until armed.

**Redeliver** mail that can't reach anyone who will act on it. Today it waits forever:
- **To an agent no longer in the team, scaled down for good, or switched to remote** (as builder-1 and builder-2 were): mail of a kind another agent handles goes to the agent that now holds the capability (a review request to the current reviewer, a merged notice to qa or the managers). The rest goes to the managers with "was for builder-2, now remote". Mail to a remote agent that its Loop answers (D140) is left alone.
- **Unread past `redeliver_after`** (default 2h) by an agent that has been running and idle all that time (not one held by a full endpoint, which is a capacity problem the summary reports): one reminder through the normal nudge, then a copy to the managers, then a decision for the human. This extends the watcher's work nudges and reminders ([keep-agents-working](keep-agents-working.md)) with a last step that's visible.
- **Refused sends** (the store's `log/refusals.jsonl`, lessons 4d): a send refused for a wrong `--kind` for the task's state is shown to the sender with the kinds that would be allowed, rather than lost.
- **Never:** human mail to an agent is never redelivered to another agent. It stays with its recipient, and only its age shows in the summary.

## Configuration

```toml
[schedule]                     # absent = no scheduled jobs (today's behaviour, plus the digest)
quiet = "22:00-07:00"          # jobs that use an LLM wait outside these hours; deterministic jobs don't

[schedule.cleanup]
every = "24h"                  # or at = "03:00"
keep = "7d"                    # branches, run records and Loops of finished tasks
mail_keep = "14d"
task_keep = "30d"
log_max = "20MB"
log_keep = "90d"
scratch = ""                   # "7d" opts in to scratchpad cleanup

[schedule.groom]
every = "6h"
unassigned = "2h"
blocked = "24h"
stale = "7d"

[schedule.lessons]
every = "24h"                  # 4d's lessons_every

[schedule.baseline]
every = "7d"
run = "E2E_ALL=1 aw run --timeout 45m -- bash scripts/e2e-remote.sh"
skip_file = "scripts/e2e-remote.skip"

[schedule.health]
every = "1h"
disk_min = "5GB"
unpushed = 5

[schedule.summary]
at = "08:00"

[schedule.trim]
every = "24h"
notes_max = "16KB"
persona_max = "4KB"

[schedule.tune]
every = "24h"

[schedule.scale]
every = "15m"
idle = "30m"
min = ["orchestrator"]
per_builder = 2

[schedule.mail]
every = "1h"
redeliver_after = "2h"

[schedule.vulncheck]           # a command job: any other name
every = "7d"
run = "govulncheck ./... && (cd acceptance && npm audit --omit=dev)"
on_fail = "task"               # "task" files one with the output; "mail" tells the human; default "summary"
```

- Jobs that belong to the machine rather than a project (scratch, per-user state, the health of shared endpoints) go in `~/.config/aw/cluster.toml` under `[schedule]`. The watcher holding the per-user lock runs them, so three projects don't run them three times.
- `aw schedule` lists jobs with their last run, result and next run. `aw schedule run <job>` runs one now. `:schedule` is the TUI view.

## How it runs

- The watcher ticks every 2 seconds. A job is due when `every` has passed since its last start (recorded in `.aw/state/schedule.json`), or at its `at` time. A missed run (the watcher was down) runs once at the next tick, not once per missed period.
- Jobs run in the background with D183's machinery: a goroutine, a record on disk so a restart doesn't run a job twice, and a timeout (`timeout`, default 30 minutes). One job of a kind at a time.
- LLM work (groom, lessons) is a mail to the orchestrator at **Normal priority**, so it waits behind task-moving mail and Loops (D180). Outside quiet hours only.
- Each run appends a line to `.aw/state/schedule.jsonl` (job, start, end, result, counts), which the summary and `aw schedule` read.

## Safety

- Every destructive kind is a dry run until the human arms it, and is limited to what aw created (`aw/*` branches, `.aw/` files, its Loops, its run branches).
- A worktree or branch with work that exists nowhere else is never removed: uncommitted changes, unpushed commits, or a branch not merged whose task is open.
- Nothing on GitHub or the git remote's main branch, ever. PRs and pushes are always the human's, as decisions.
- LLM jobs can propose but not make irreversible changes. Closing a task the human created, editing a persona, or changing the skip list is a proposal the human accepts.
- A failing job is reported, not retried in a loop: the next run is at its next time.

## Order (one cycle each)

1. **The scheduler:** `[schedule]`, `schedule.json`, due and missed runs, background runs, `aw schedule` and `aw schedule run`. Command jobs only. The existing digest becomes the first built-in job, unchanged.
2. **`summary`:** decisions with their commands, deduplicated with ages, `aw decisions`, `:decisions`. It replaces the digest.
3. **`cleanup`,** dry run and arming, the kinds in S1 except scratchpads. Its dry run is asked through the summary.
4. **`health`.**
5. **`groom`:** aw's findings, the orchestrator's mail, `--duplicate-of`.
6. **`lessons`:** 4d itself (needs 4c), plus the operational evidence in S3.
7. **`baseline`:** comparing with the skip file.
8. **Mail redelivery (S11),** since remote switches already strand mail.
9. **`scale` (S10):** local agents down when idle, up on work. The biggest saving after trimming notes.
10. **`trim` (S8):** measuring what each session loads, notes compaction by the agents, persona proposals.
11. **`tune` (S9):** proposals from the metrics.
12. Machine-wide jobs in cluster.toml under the per-user lock, and scratchpad cleanup (opt in).

**Quick wins before any of it:** the notes compaction in S8 needs no code. One mail to the reviewer, product-owner and qa asking them to cut their notes to under 16 KB would remove about 200 KB from every session start, and moving the `devops-*.log` files out of `.aw/notes/` is a file move.

## Acceptance criteria

1. A `[schedule.x] every = "1h" run = "…"` job runs once an hour across watcher restarts. A watcher down for 5 hours runs it once on start, and `aw schedule` shows its last result.
2. With pixme's state as on 2026-12-14, the first `cleanup` run removes nothing and mails a dry run naming builder-1's and builder-2's worktrees and the merged branches. After `aw cleanup --approve`, the next run removes them and the summary shows the totals. A worktree with a modified file is never removed.
3. The summary lists unpushed commits on main, a refused merge, a plan stopped by a rule, PRs to close and a cleanup to approve, each with its command, once per decision with its age.
4. `groom` names T-223 (unassigned over 2h) and T-217 (blocked over 24h) to the orchestrator in one mail, and what the orchestrator doesn't settle appears in the summary.
5. A test that failed then passed on a rerun three times in a week appears in the lessons digest as flaky. A revert later closed as not a bug appears as a false revert.
6. `baseline` with a skip-listed test that now passes proposes removing it. A new failure on clean main files an urgent bug.
7. With three projects, machine-wide jobs run once.
8. `trim` reports the reviewer's 133 KB notes file and mails the reviewer to compact it; the next day's report shows the new size and the change in tokens per turn.
9. `tune` proposes moving an agent held over an hour behind a single-slot endpoint, with the hours held and the model it would change to.
10. With `scale` on and no task in qa, qa is stopped after 30 idle minutes with a hand-off. A `merged` mail starts it again within one pass, and it picks up from its notes.
11. A review request sent to builder-2 after it went remote is redelivered to the agent holding the review capability, and the managers are told.

## Lessons from the first day of auto mode (2026-12-14)

The evidence S3 is meant to collect. These were found by hand, by Claude watching pixme, and fixed in aw D181 to D189 and in pixme's scripts:

1. **Rules that match words, not paths, stop every plan.** `PLAN.md` was protected, but coxswain's planner writes PLAN.md, and "credentials" in prose matched `**/*credential*` (D181, D182). Rules need tests against real plans, not only made-up ones.
2. **Output is cut, and the important part may be the cut part.** The kubelet keeps 4 KiB of a check's output. A review verdict lost its `"verdict"` (D185), and the check's failure lost its test names behind the server log. Put what matters last, and repeat the key fact on the last line.
3. **A test environment must match the real one's flags.** The browser check started pixme without `DEDUP_ENABLED`, which UAT sets, so every duplicates test failed and two good merges were reverted. A check that can revert must be checked itself, which is what `baseline` is for.
4. **Long work can't run inside a loop that supervises.** The check after merging ran inside the watcher's tick, so a slow check froze the whole team (D183). The same goes for every job in this spec.
5. **What happens after a restart needs a design.** A check cut off by a restart must run again (D183). A block whose recovery path never fires leaves the task stuck (D186, D188).
6. **A shared single slot starves whoever has the least urgent mail.** product-owner and pixme's orchestrator waited behind the 5060's one slot for 20 minutes or more. That's starvation evidence for `lessons` and a decision for the human.
7. **Show every wait.** `aw queue` hid review and merge waits (D187), so a waiting task looked like a stuck one.
8. **Builders without a browser write browser tests that don't run.** T-221's Loop changed a spec it couldn't run, and qa or the check caught it after the merge. A lesson for the builder persona: say in the hand-off which checks didn't run.
9. **Undoing has to be undoable.** After a false revert, merging T-217 again was a no-op in git, since its commits were already in main's history. aw announced a merge that didn't happen, and qa was sent to test code that wasn't there (D190). Every automatic undo needs a tested redo, and a "success" should be checked against what actually changed.

## Open questions (for the human)

1. **Arming cleanup:** a dry run, then a yes for each kind (proposed), or on from the start for aw's own files? **Decided (human, 2026-12-15): a dry run, then a yes for each kind.**
2. **Scratchpads:** 11 GB under `/tmp/claude-1000/s` belong to Claude Code sessions, including other projects'. Leave them out (proposed: report only), or opt in at 7 days? **Decided (human, 2026-12-15): report only.**
3. **PRs from Loops:** keep it a decision for you (proposed), or let aw close a PR once its branch is merged into main? **Decided (human, 2026-12-15): the human's call; the summary gives the `gh pr close` line.**
4. **The summary:** daily at 08:00 replacing the digest (proposed), or as well as the digest? Should the managers get a copy? **Decided (human, 2026-12-15): daily at 08:00, replacing the digest; no copy to the managers.**
5. **Groom's power:** may the orchestrator close tasks it created, and merge duplicates, without asking (proposed), or only propose? **Decided (human, 2026-12-15): yes for tasks the orchestrator created and for duplicates; tasks the human created are only proposed for closing.**
6. **Order:** the scheduler and cleanup first (proposed), or the summary first, since it's what you see? **Decided (human, 2026-12-15): the summary next (the scheduler is built), then cleanup, whose dry run is asked through the summary.**
7. **Scaling down:** stop idle local agents automatically after 30 minutes (proposed), or only propose it in the summary at first? **Decided (human, 2026-12-15): automatic, both ways.** Scaling down doesn't take an agent out of the work: when work arrives for it, it's scaled up again (S10's Up rule).
8. **Notes compaction:** may the job ask agents to compact their own notes without asking you (proposed: it only removes history already in the board and git), and shall I send the one-off compaction mail to pixme's reviewer, product-owner and qa now? **Decided (human, 2026-12-15): yes, and the one-off mail went out on 2026-12-15 (to the reviewer only: product-owner and qa were under 16 KB).**
9. **Tune's reach:** proposals only (proposed), or may it apply slot changes within a range you set? **Decided (human, 2026-12-15): proposals only.**
