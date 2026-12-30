# agent-watch (`aw`)

Runs a team of coding agents (product-owner, orchestrator, architect, builders, reviewer, qa, devops), each in its own tmux session, talking to each other by Maildir-style mail.

```sh
make build            # bin/aw (needs Go 1.24+; the Makefile uses /usr/local/go/bin)
make install          # build and put aw in ~/.local/bin (BINDIR=... to change)
cd your-project
aw init               # .aw/aw.toml + .aw/personas/*.md
                      #   --dark: a team that runs with nobody watching, every agent a coxswain Loop;
                      #   --dark --local: the same with agents on this machine
aw up                 # start the team + watcher (builder/reviewer/qa need a git repo with a commit)
aw tui                # k9s-style UI: :agents :tasks :mail :inbox :threads :log (tab completes), / filter, enter pane (a remote agent's: its Loop),
                      #   ! (or :terminal, :sh) your shell in the project's root, in place of the TUI: ctrl-q comes back and
                      #   leaves it running, exit or ctrl-d ends it; aw down closes it unless something runs in it,
                      #   a attach, s start, p prompt, r restart, h harness, ctrl-d kill, d describe, ? help, :q quit,
                      #   m compose (ctrl-s send), R reply, tasks: a assign, b block (on a blocked task: why, and what
                      #   to do: unblock, answer, give away, wait, close; also on its own page), D diff,
                      #   mail: t thread, u read/unread, F flag, ctrl-d delete (to trash/), o lists older mail:
                      #   :mail, :threads and :log hold the newest [settings] mail_list_cap (2000; 0 = all) of
                      #   each mailbox and say how many are older,
                      #   shift-letter sorts (see ?), ctrl-r refresh, text views: / search, n/N next/prev, w wrap
                      # views: :agents :tasks :personas :team :groups :nudges :mail :inbox :threads :log
                      #   :plans :backlog :usage (":" lists them all; arrows, tab, enter); space marks agents for bulk r/ctrl-d/m
                      #   :projects lists every aw project on this machine; enter switches the TUI to one
                      #   0-9 scope :mail/:agents/:tasks (1 human, 2-9 [ui] favorites); e edits
                      #   skin: .aw/skin.yaml or ~/.config/aw/skin.yaml (status.busy: "#00ff00", ...);
                      #   themes: [ui] theme = dark (the default), light (for a light background) or high-contrast in
                      #   aw.toml; the skin file's keys go over it, and extends: <theme> in that file wins over it;
                      #   read when aw tui starts;
                      #   the ACTIVITY meters: meter.low/.mid/.high/.burn (timeline.*, slice.* and loop.* keys of
                      #   the timeline there was before still load, and do nothing)
                      #   colours: [ui] color_profile = auto (from NO_COLOR, COLORTERM and TERM), truecolor,
                      #   256, 16 or ascii; try truecolor if ssh drops COLORTERM and the colours look coarse
aw loop list          # coxswain Loops ([coxswain] context/namespaces in aw.toml); show/history/plan/diff/logs <loop>
aw progress           # the tasks under way with their stage (plan, build, checks, deliver, review, merge),
                      # and a bar of the tasks merged; `watch aw progress` keeps it on screen
aw loop approve <loop> # human only, as are reject --reason, pause, resume, retry, redeliver
aw loop purge         # human only: delete finished Loops aw no longer needs, and finished tasks'
                      # branches on git_remote, now (--dry-run, --all); the watcher does it itself
                      # after [coxswain] loop_retention (24h)
aw loop template      # a starter .aw/loops/<persona>.yaml for remote agents (runtime = "coxswain"):
                      # the watcher turns their assigned tasks into Loops (```checks block = acceptance checks)
aw who                # agents, state, hook status, runtime/model/MCP/tools, unread mail
aw harness builder-1 claude-code claude-opus-5-5
                      # switch an agent's runtime/model on the fly: it restarts on it and picks up from
                      # its notes, worktree, tasks and mail; kept until --clear (human only; h in the TUI)
                      # --handoff: the watcher first asks it for a hand-off in its notes, then switches it
                      # (in the TUI, h on a running agent asks: y hand off first, n switch now)
aw harness builder-1 coxswain
                      # make it a remote team member: its session stops, uncommitted work on its task
                      # branch is committed, and its open tasks carry over as Loops from their branches;
                      # --clear brings it back once no Loop of its is in progress (needs [coxswain])
aw harness builder-1 --save
                      # keep the switch: write it into aw.toml as the agent's own [[agent]] runtime and
                      # model (comments kept), drop the switch, restart the watcher (H in the TUI)
aw attach builder-1   # watch or steer an agent (C-q to come back)
aw peek builder-1     # print the last lines of its screen
aw prompt builder-1 "run the tests"   # type a line into its session; fails if it stays unsent in the input
aw mail send orchestrator -s "New feature" -m "..."   # you are 'human'
aw mail inbox
aw mail purge         # mark stale unread mail read (nothing deleted): older than --older-than (72h; 7d;
                      #   0 = off) or about a closed/accepted/rejected task (--keep-finished keeps those);
                      #   your words to an agent go by age only; nothing under 1h. Yours by default;
                      #   name agents (aw mail purge qa builder-2) or --all; --dry-run lists them
aw task new -s "Login form" -m "Acceptance: ..."   # tasks live in .aw/tasks/T-<n>.md
aw task assign T-1 builder-1 --reviewer reviewer   # also mails builder-1
aw task new -s "Tests" --after T-1   # aw won't assign it by itself until T-1 is merged (amend: --after T-1,T-2 or none)
aw task next          # which new tasks are ready, who would get each, and why the others are held.
                      #   [auto] assign = "rules" in aw.toml makes the watcher assign the ready ones: by priority,
                      #   then the oldest, to builders with room (one task each; [coxswain] max_loops for a remote
                      #   one). Ready: all it comes after is merged, both --after and the slices its plan says it
                      #   needs (### S2. Title. Needs **S1**). The default is "human": nothing by itself
                      #   [auto] dark = true runs a Loops project with nobody watching: the watcher also approves plans
                      #   that pass aw's rules, merges and pushes. See docs/specs/auto-loops.md, A2b
aw task list         # or: aw task show T-1, aw task mine (as an agent)
                     #   --changed: what others changed since you last asked, and how
aw task note T-1 -m "half done"   # progress on a task: no mail, no wake, and the task doesn't move. Whole in
                     #   aw task show, cut to a line in --changed and the TUI's :tasks. For its owner and
                     #   reviewer, those who manage, merge, test or accept tasks, and you
aw task accept T-1 T-2 -m "does what we asked"   # accept tasks that passed QA (you, or an agent with accept).
                     #   -m is optional, and nobody is mailed. One that can't be accepted is named with
                     #   the reason, the others still are, and the command fails
                     # agents move tasks by mail: aw mail send reviewer --kind review-request --task T-1
                     # builder: aw task start T-1 (branch aw/builder-1/T-1); reviewer: aw review checkout T-1
aw plan list         # plans found in the project (PLAN*.md and anything with slices, phases or a
                     #   backlog), status and slices done; aw plan show PLAN-BETA; TUI :plans, :backlog
aw plan new beta     # a new plan, PLAN-BETA.md, in the layout aw reads: ### A1. Title under ## Slices.
                     #   aw plan list names the plans it finds no slices in
aw plan task PLAN-BETA B1   # a task from a slice, linked by --spec docs/PLAN-BETA.md#b1 (task.manage);
                     #   the plan names it too (**Task:** T-5), in a commit of its own
aw backlog --kind decision  # deferred, decision, risk, limitation items across every plan
                     #   (skip files with [settings] plans_exclude = ["docs/REVIEW-*"])
aw usage             # tokens, cost, tool calls and errors per agent (--by model|wake|task, --since
                     #   today|hour|7d|24h, --json), read from the transcripts of the sessions aw started;
                     #   wake = what aw typed before the turn (kickoff, mail kinds, work nudge, your prompt).
                     #   A second table shows each agent's prompt cache: CACHE is how long it lives without use, as the
                     #   transcript or cache_life in aw.toml says (else unknown), COLD the cold starts, turns that came later than that and
                     #   wrote the context again, and REWRITTEN the tokens they wrote again. OTHER REBUILDS have another
                     #   cause: compaction, a switched model, or unknown. A new session is none of these. "-": the
                     #   lifetime isn't known, so cold starts can't be told. --json has it with every --by
                     #   TUI: TOKENS/COST on :agents (T sorts; "burning" past burn_alert), TOKENS on :tasks
                     #   (… until the transcripts are read),
                     #   ACTIVITY on :agents from about 100 columns: tokens/min over [ui] activity_window (15m, 1h, 6h,
                     #   24h), red from burn_alert; a full bar is the team's peak, or burn_alert with
                     #   activity_scale = "burn"; B sorts by the rate now. From 120 columns a panel on the right has it
                     #   instead: tokens/min over 10 minutes, and how full each context is, with ! from context_handoff
                     #   (a remote agent: its Loop's phase and tokens). [ui] activity = auto|column|panel|off
                     #   (panel shows nothing below 120 columns; only auto falls back to the column).
                     #   Where :agents is too narrow for RUNTIME, STATUS says (fallback) or (switched).
                     #   Under :agents is a list of the open tasks: ● active, ✗ stuck (blocked, changes requested, QA
                     #   failed), ○ waiting (new, or for what it says), with who has the next move and the time in this
                     #   state. Stuck ones and yours come first, then active, then waiting, the oldest first in each.
                     #   ◆ in QA are only counted, in the last line, which counts every open task. It shows as many
                     #   tasks as fit under the table, and has no keys: :tasks opens one. [ui] task_list = auto|off
                     #   (timeline = "off" still works; timeline_window does nothing);
                     #   today's total on the bottom line, :usage (1-4 period, m by model, w by wake, enter
                      #   for turns). What it has read is kept in .aw/state/usage-offsets.json, so the next
                      #   aw tui reads only what is new (a cache: safe to delete). Claude cost needs [prices."<model>"] input/output/cache_write/cache_read
                     #   (USD per million tokens) in aw.toml; aw ships none, so unpriced shows -.
                     #   [settings] daily_budget (USD) and burn_alert (tokens/min, for burn_for) make the
                     #   watcher mail you; nothing is ever paused
                     #   context hand-off: at [settings] context_handoff % (default 80, 0 = off) of its
                     #   context window, an idle local agent is asked to write a hand-off in its notes and
                     #   stop; then it's restarted fresh and told to read it. Windows: pi's models.json,
                     #   claude-code 1M for a [1m] model and those Claude Code runs at 1M by itself (Opus 4.7
                     #   and later, Sonnet 5 and later, Fable 5 and later, Haiku 5.5), else 200k, or
                     #   [context_windows] "<model>" = tokens, which wins. Claude Code compacts such a 1M
                     #   model near 400k by default, before 80% of 1M: "claude-opus-5-6" = 400000 there
                     #   asks for the hand-off first, at 320k.
                     #   A hand-off it wrote up to 5 minutes before counts, once it has answered.
                     #   No hand-off within handoff_wait (15m) mails you.
                     #   Last line: "Wakes saved: n (... mail not woken for: cc 1, status 2; ... by batching)"
aw merge T-1         # devops: merge an approved task (conflicts go back to the builder)
                     #   [settings] merged_after_push = true (off by default): qa is told, and the task
                     #   moves to in-qa, only once the integration branch's remote-tracking ref has the
                     #   merge. Until then it shows as "merged, not pushed". The watcher, or the next aw
                     #   task, mail, merge, queue or review, notices the push; restart the watcher
                     #   after changing it. A merge reverted or dropped before the push is never told
aw check             # files agents changed outside their persona's writes
aw watch --once       # one watcher pass: restart crashed agents, start new sessions with a kickoff line,
                      #   nudge idle agents about mail and about tasks waiting on them, mail you when one
                      #   is stuck (busy with a still screen, or at a prompt) or a task stalls
                      #   (timings in [settings]: idle_after, remind_after, max_reminders, busy_stall,
                      #   stall_check, waiting_alert, task_stale; spec: docs/specs/keep-agents-working.md)
                      #   The 📬 names the command: aw mail read <id> for one message (and aw task show
                      #   T-n when it moved a task), else aw mail inbox and the IDs. Fewer wake-ups:
                      #   [settings] nudge_skip = ["status", "done"] (the default): mail of these kinds,
                      #   and mail you're only cc'd on, sends no 📬; it stays unread and the next 📬 or
                      #   ⏰ counts it. Urgent mail, the human's and an assignment always wake; a kind
                      #   that moves a task is refused. nudge_delay = "20s" (the default): mail to an
                      #   idle agent waits until the newest is that old (at most 3x that for the
                      #   oldest), so a burst is one 📬; urgent mail doesn't wait. Both are logged to
                      #   .aw/state/typed.jsonl and counted by aw usage
                      #   A line whose Enter got lost stays in the agent's input: the watcher presses Enter
                      #   again, up to 3 times, 10s apart, when nothing else stands there, then mails the
                      #   manager once. It types nothing more to that agent while the line is there
                      #   Reminders: a newer one about a task replaces the unread older one. Tasks that
                      #   haven't moved for task_stale are one mail per recipient, a line for each; a
                      #   newer one takes over what still holds from the unread one before it. Nobody is
                      #   reminded of new tasks while every running builder has one; when a builder
                      #   frees up, whoever assigns is told at once, with the new tasks; also when every
                      #   T-n that aw task wait --until names is approved (or merged, when the text
                      #   says so), and when a review has no reviewer for task_stale. Tasks nobody on
                      #   the team can move (in QA with no qa agent) are a line in your summary, or one
                      #   mail to you with the summary off
                      #   Cache warmer (off by default): a heartbeat keeps an idle agent's prompt
                      #   cache from running out; see "Cache warmer" below
aw schedule           # scheduled jobs: name, kind, every/at, last run, result, next (--json). The
                      #   watcher starts due jobs in the background each pass (one run per job at a
                      #   time, sh -c in the project root, its process group killed at timeout) and keeps
                      #   .aw/state/schedule.json (last run, result, output tail) and schedule.jsonl (a
                      #   line per run). A missed run (watcher down) runs once; a run cut off by a
                      #   restart is "interrupted" and runs again when due. In aw.toml:
                      #     [schedule]
                      #     quiet = "22:00-07:00"       # groom's, lessons' and review's mail wait outside these;
                      #                                 #   local; command jobs ignore them
                      #     [schedule.vulncheck]        # any other name: a command job
                      #     every = "168h"              # or at = "03:00" (local, daily); exactly one
                      #     run = "govulncheck ./..."
                      #     timeout = "30m"             # the default
                      #     on_fail = "mail"            # summary (default: recorded only), mail (you),
                      #                                 #   or task (filed with the output)
                      #     [schedule.summary]          # the daily summary; on in auto mode, and with
                      #     at = "08:00"                #   this table outside it ([schedule.digest]
                      #                                 #   is its old name); at: local, default 08:00
                      #   The summary (the built-in job "summary", which replaced the digest) mails
                      #   you, and only you: "Needs you (n)", each decision with its age and command
                      #   (see aw decisions), then the blocked tasks, the Loop work since the last
                      #   summary (dispatched, to review, merged, reverted, failed), yesterday's
                      #   Loop tokens and the health job's line (see aw health). A missed 08:00 (watcher down) sends one summary when it's back.
                      #   spec: docs/specs/scheduled-jobs.md
aw schedule run vulncheck   # run a job now in the foreground, recorded the same way (refused while
                      #   it runs elsewhere); aw schedule run summary mails the summary so far
aw decisions          # what only you can decide, each with its command and how long it's been open
                      #   (--json): push (the integration branch ahead of its upstream: git push),
                      #   merge (refused by [auto] protect: aw merge T-n), plan (stopped by a rule and
                      #   still waiting: aw loop approve|reject), PR (open on GitHub, its head already
                      #   merged: gh pr close n; gh is only read, and only for a github.com origin).
                      #   Worked out afresh each time; .aw/state/decisions.json keeps first-seen times,
                      #   so an open decision shows its age, and drops what's settled. TUI: :decisions
                      #   (the last list worked out). cleanup: a dry run to approve, and what only you
                      #   may remove (see aw cleanup). lesson: a lesson waiting for you (see aw lesson)
aw cleanup            # remove what aw made and no longer uses (human only; --dry-run, --json):
                      #   worktrees  .aw/worktrees/<agent> of an agent gone from the team or now remote,
                      #              clean and with no commits outside main and the remote branches
                      #   branches   local aw/* merged into main, with no task or one finished > keep;
                      #              never one checked out anywhere (git branch -d)
                      #   prune      git's entries for aw's worktrees whose folder is gone, never others'
                      #   mail       aw mail purge's rules on every mailbox, older than mail_keep
                      #   logs       .aw/state/*.jsonl over log_max rotated into state/old/ (gzipped);
                      #              old/ files older than log_keep removed
                      #   runs       .aw/state/runs/*.json older than keep
                      #   What needs you instead (a worktree with changes or unpushed commits, an
                      #   unmerged branch of a finished task, scratchpads in /tmp/claude-<uid>/s older
                      #   than 7 days, which aw never removes) is listed with its command, and in aw
                      #   decisions and the summary. Each kind does nothing until you arm it: a run of
                      #   a kind not armed is a dry run, asked in the summary ("first run: remove 2
                      #   worktrees (180 MB), delete 211 branches ..."); then
aw cleanup --approve [kind...]  # arms the kinds (none: every kind in the dry run) and removes what
                      #   the dry run listed, each checked again first. Armed kinds then run alone in
                      #   the built-in job "cleanup" (daily at 03:00; on in auto mode, and with
                      #   [schedule.cleanup] outside it; off = true turns it off), and the summary shows
                      #   the totals ("Cleanup: 2 worktrees (180 MB), 14 branches, 1 log rotated").
                      #   .aw/state/cleanup.json keeps the armed kinds and the last dry run. In aw.toml:
                      #     [cleanup]
                      #     keep = "7d"                 # finished tasks' merged branches, aw run records
                      #     mail_keep = "72h"           # aw mail purge's --older-than
                      #     log_max = "10MB"            # rotate a jsonl log over this
                      #     log_keep = "30d"            # remove rotated logs older than this
                      #     [schedule.cleanup]
                      #     at = "03:00"                # or off = true
aw health             # what has gone quietly wrong, checked now (--json; exits 1 when a check fails;
                      #   changes nothing, mails nobody), each ok, warn or FAIL with one line:
                      #   doctor     aw doctor's findings (stale binaries, orphaned servers, duplicate
                      #              watchers)
                      #   endpoints  each model endpoint the team's local agents use (pi's models.json
                      #              baseUrl) answers GET <base>/v1/models in 5s; with cluster.toml
                      #              [groups] metrics, its vLLM waiting requests and KV use
                      #   coxswain   with [coxswain]: the cluster answers aw's Loop list, and git
                      #              ls-remote --heads reaches git_remote
                      #   disk       free on the project's filesystem and the scratch dir: under
                      #              disk_min warns, under a fifth of it fails
                      #   unpushed   main more than [health] unpushed commits ahead of its upstream
                      #              warns (any unpushed commit is already the summary's push decision)
                      #   The built-in job "health" (every 1h; on in auto mode, and with
                      #   [schedule.health] outside it; off = true turns it off) keeps the results in
                      #   .aw/state/health.json and gives the summary its line ("Health: ok", or
                      #   "Health: ok, except ..."). It never acts. It mails you at once only when a
                      #   failure blocks the team (every agent's endpoint down, the disk under a fifth
                      #   of disk_min, the cluster unreachable while remote agents have open tasks):
                      #   once when it starts, once when it recovers. In aw.toml:
                      #     [health]
                      #     disk_min = "5GB"            # the default
                      #     unpushed = 10               # the default
                      #     [schedule.health]
                      #     every = "1h"                # or off = true
aw groom              # what on the task board needs deciding, found now (--json; changes nothing,
                      #   mails nobody), each with the command that might settle it:
                      #   unassigned  new with no owner for over [groom] unassigned (2h)
                      #   blocked     blocked over [groom] blocked (24h), with the block note
                      #   qa-failed   failed QA with no open bug
                      #   bug         an open bug whose task is closed, accepted or rejected
                      #   stale       open with no history entry for over [groom] stale (7d)
                      #   duplicate   open tasks whose titles have the same set of words (order, case,
                      #               punctuation and a leading "P1:".."P4:" or "T12 follow-up:" ignored);
                      #               the oldest the human created is kept, else the oldest
                      #   A task waiting (aw task wait) isn't unassigned or blocked here. The built-in
                      #   job "groom" (every 6h; on in auto mode, and with [schedule.groom] outside it;
                      #   off = true turns it off) mails the orchestrator (task.manage holders) one
                      #   --kind groom mail per run, at Normal priority and outside [schedule] quiet,
                      #   with the findings not mailed before; .aw/state/groom.json keeps them with
                      #   first-seen and mailed times. One still open [groom] escalate after its mail
                      #   is your decision (aw decisions, the summary); with no task.manage holder,
                      #   every finding is. In aw.toml:
                      #     [groom]
                      #     unassigned = "2h"           # the defaults; Go durations or days ("7d")
                      #     blocked = "24h"
                      #     stale = "7d"
                      #     escalate = "24h"
                      #     [schedule.groom]
                      #     every = "6h"                # or off = true
aw lessons digest     # what the team's tokens, mail and checks did since the last review (--json; mails
                      #   nobody), built without a model, each section only when it has something:
                      #   tokens by agent and by what woke them (top 5), failed tool calls, replies
                      #   under 15 words with no task, threads over 6 messages (with IDs), merges the
                      #   check after merging reverted (with the bug, and "judged false" once the bug
                      #   is closed or rejected, or the task merged again unchanged), tasks the check
                      #   before merging sent back, aw's retries (maxSteps doubled, infrastructure
                      #   retries, review Loops that failed twice), lines you typed (aw prompt, the
                      #   TUI) or mail you sent more than once, the last review's own tokens (turns
                      #   woken by the lessons mail), and lessons waiting for you or rejected since.
                      #   Then the orchestrator's process, with counts and IDs:
                      #     mail           volume by kind and route, average hops, status mail to you (and
                      #                    how much in the same time before), questions, requests and
                      #                    threads to you that nobody answered.
                      #                    Those get [settings] task_stale to be answered in, and are
                      #                    listed once: in the digest for the period that ends in. So
                      #                    an empty list doesn't mean nothing is outstanding
                      #     wakes          turns per wake label, wakes with none, and nudges ignored (no
                      #                    turn within [settings] idle_after); a wake is judged once that
                      #                    has passed, so one just before a digest is in the next
                      #     orchestration  assigned to started per builder, tasks stalled over [settings]
                      #                    task_stale and on whom, assignments to a builder with a task
                      #                    in hand, reassignments
                      #     reviews        review-request to verdict, tasks reviewed again
                      #     [review]
                      #     sections = ["mail", "wakes", "orchestration", "reviews"]   # default; [] = none
                      #   Not in it yet: refused sends (aw doesn't log them), flaky tests (aw keeps no
                      #   check output that reruns), time held behind a full endpoint (not recorded)
aw lessons read [--thread] <id>   # a message the digest names, from any mailbox (for the coach)
aw lessons review     # mail the digest now (human only). The built-in job "lessons" (every 24h; on
                      #   in auto mode, and with [schedule.lessons] outside it; off = true turns it
                      #   off) looks hourly and, a period after the last digest and outside
                      #   [schedule] quiet, mails one --kind lessons digest at Normal priority to the
                      #   agent named coach, else the task.manage holders; an empty one isn't mailed.
                      #   .aw/state/lessons.json keeps when it last went out
aw lessons self-review   # ask the orchestrator to review its own process now (human only). The built-in
                      #   job "review" (weekly; on in auto mode, or with enabled) looks hourly and, a
                      #   week after the last and outside [schedule] quiet, mails the task.manage
                      #   holders the process sections of that week and how to answer; with nothing in
                      #   them it asks nobody. .aw/state/review.json keeps when it last asked
                      #     [review]
                      #     enabled = false             # off, also in auto mode; true: on outside it
aw lessons propose    # the orchestrator's answer (task.manage): 0 to 5 proposals, one a line, on stdin
                      #   or with -m; --none when nothing is worth it:
                      #     FINDING <evidence: counts, ids> | PROPOSAL <one line> | WHERE persona|config|habit|notes | RISK low|med|high
                      #   --patch 1=file.diff adds the first one's change, to one persona file or
                      #   aw.toml. One that repeats an earlier proposal not adopted, or what aw groom
                      #   found, is dropped. Kept in .aw/state/reviews/<date>.md, and mailed (--kind
                      #   lessons) to you and the orchestrator
aw lessons proposals  # those you haven't settled, each with its patch (--all, --json). They are one
                      #   decision (aw decisions, the summary); with none waiting the summary has a line for the review instead
aw lessons rule R-3 adopt|reject|defer   # (human only) adopt: its patch is filed as a lesson and applied,
                      #   as aw lesson accept does (read it first; one that has changed since it was
                      #   proposed is refused); without a patch the orchestrator is mailed to file one
                      #   (persona, config) or to write it in its notes (habit, notes). reject needs
                      #   -m "why", which its next review shows it. A deferred one can be ruled later.
                      #   spec: docs/specs/orchestrator-learning.md
aw lesson new --target persona:builder -s "Builders re-ask the architect" -m "Evidence: m12, m40. Change: ..." [--patch f.diff]
                      #   file a lesson (any agent); you're mailed (--kind lesson). Targets:
                      #   persona:<name>, protocol, skill, settings, tools, aw (agent-watch itself).
                      #   Kept as .aw/lessons/L-<n>.md (front matter: id, state, target, created_by,
                      #   created, decided, outcome) with the patch beside it as L-<n>.diff; a patch
                      #   may change only files under .aw/ (personas, aw.toml), not aw's own state
aw lesson list|show L-3   # the lessons (--json), or one with its evidence and patch. TUI: :lessons
aw lesson accept L-3  # (human only) apply the patch with git apply: one touching anything outside
                      #   .aw/ is refused and the lesson stays proposed; one that doesn't apply
                      #   changes nothing and says why (the lesson is accepted, for you to do by hand);
                      #   applied, the agent takes it at its next restart. A lesson about aw is added to
                      #   the backlog section of agent-watch's plan, [lessons] aw_backlog = "<path to
                      #   agent-watch's PLAN.md>", or kept in .aw/lessons only without it
aw lesson reject L-3 -m "why"   # (human only). Proposed lessons are decisions (aw decisions, the summary)
                      #   The coach: a built-in persona (model claude-sonnet-5-5, no capabilities, writes
                      #   nothing) that reads the digest and files lessons. No team has it by default
                      #   and aw init doesn't write it: add coach = 1 to [team] (copy the built-in to
                      #   .aw/personas/coach.md to edit it). spec: docs/specs/lessons.md
aw task close T-4 --duplicate-of T-3   # close a task as a duplicate of an open one (task.manage).
                      #   An agent may close a task it or another agent created; only you close a
                      #   task you created: an agent is refused and told to propose it to you
aw down               # stop the team and the watcher, and close the TUI's terminal if nothing runs in it
aw restart [agent...] # stop and start the team or named agents; the watcher (and a TUI in its session) keeps running
```

**Versions.** The git tag is the only source of aw's version. `make build` (so `make install` too) stamps in
what `git describe` says of the newest `v*` tag. `aw --version` prints it with the full commit. The TUI's
header, under the logo, names the release and never the commit:

| `aw --version` | Header | The build |
|---|---|---|
| `v0.2.0` | `v0.2.0` | on that tag |
| `v0.2.0-3-gabc1234` | `v0.2.0+3` | 3 commits after it, at abc1234 |
| `abc1234` | `dev` | no `v*` tag yet, or a plain `go build`, which only knows the commit |
| `...-dirty` | `...*` | with changed files |
| `dev` | `dev` | nothing is known (`go run`, or built outside git) |

Releases are the human's, with `make release`: [docs/RELEASING.md](docs/RELEASING.md) has when, which number, and how.

Each agent gets an **agent-watch skill** (how to use `aw`: mail, tasks, hand-offs, with only the
references its capabilities need), installed per agent at launch: claude-code `--plugin-dir`,
pi `--skill`. For them, nothing is written to `~/.claude`, `~/.pi` or the repo. `skills: []` in a persona
turns it off and puts the how-to in its prompt instead.

Your own Claude sessions get the **aw skill**: how to run and steer the team, and every command.
`make install` puts it in `~/.claude/skills/aw`, or run `aw skill install`. A test fails when a
command is missing from the skills, or they name one that doesn't exist.

A persona can list harnesses in order of preference, and the MCP servers and tools it gets
([spec](docs/specs/persona-harness-preferences.md)):

```yaml
harnesses:                 # the first whose program is on PATH starts; a fallback mails you
  - runtime: pi            # claude-code | pi | shell
    model: vllm/qwen4-35b-a3b-pool
  - runtime: claude-code
    model: claude-sonnet-5-5
mcp: [honcho]              # names from .aw/mcp.json {"mcpServers": {...}}; [] = none; absent = harness default
tools:                     # read, edit, write, bash, web, notebook
  allow: [read, bash]      # absent = the harness default set
  deny: [web]              # readonly: true adds edit, write, notebook
edit_notes: true           # claude-code: a readonly agent may still edit its own notes file, and only that
```

### Cache warmer

A provider keeps an agent's prompt in its cache for a while after the last use, and each use starts that
time again. When it has run out, the agent's next turn pays for its whole context again. With the cache
warmer on, the watcher types a line shortly before that ("💓 Heartbeat from the aw watcher …"), which the
agent answers with "ok". It is off by default:

```toml
[cache_warmer]
on = true
max_beats   = 3         # in a row, until the agent works again; default 3 on 1h or more, 10 on less
min_context = 50000     # tokens (the default): a smaller context isn't worth it
max_context = 200000    # 0 = no limit; default: see below
margin      = "5m"      # how long before the end; default a twelfth of the lifetime, but 1m to 5m, and
                        #   at most half of it

[endpoints.anthropic]
cache_life = "1h"       # only to override the transcript, which says it for Claude Code

[endpoints.anthropic.cache_warmer]   # these win for agents on this endpoint, and
margin = "7m"

[[agent]]                            # these for one agent; it can have a cache_life too
name = "qa"
[agent.cache_warmer]
on = false
```

- **Who gets one:** an agent that is idle and will work again: it owns an open task, reviews one, has to
  move one, or manages the tasks. A task that waits for something outside the team doesn't count.
- **When not:** while someone has its session open or text stands in its input line, during a hand-off, while
  its endpoint is full, in `[schedule] quiet` hours, with `nudge = "off"`, and once the lifetime is over. Mail
  and reminders that are due go first.
- **It isn't work:** `idle_after`, reminders and hand-offs go on as if it hadn't happened, and it doesn't
  count for `burn_alert` or the TUI's ACTIVITY meter. It does count for `daily_budget`. `aw usage --by wake` shows what heartbeats cost, as `heartbeat`.
- **Is it worth it?** Each heartbeat reads the whole context from the cache, whether or not the agent works
  again. By Claude's list prices (read 2026-12-29) a read costs 0.1x the input price or less, and writing
  1.25x for 5 minutes and 2x for 1 hour. Measured with a context of 19.6k tokens on 5 minutes: with one
  heartbeat (19,576 read, 36 written, 4 out) the turn after 8 minutes wrote 26 tokens; without, 16,789.
  It pays for large contexts, for a 5-minute lifetime, and for gaps a little longer than the lifetime.
  Look at COLD in `aw usage` first: a team that is seldom idle that long has nothing to gain. (The one that
  builds aw had 5 cold starts in about 12,750 turns.) What a subscription counts for a cache read isn't
  documented, so this says nothing about its limits.
- **Other providers, through pi:** its transcript says a lifetime only for 1-hour writes, so set
  `cache_life` for the provider, by the name pi gives it and with the lifetime in its own documentation:

  ```toml
  [endpoints.openai]
  cache_life = "30m"    # GPT-5.6 and later, unless prompt_cache_options.ttl says 12h; earlier models keep
                        #   5 to 10 minutes (developers.openai.com/api/docs/guides/prompt-caching, read 2026-12-29)
  [endpoints.openai.cache_warmer]
  max_beats = 2
  ```

  Some providers promise nothing a heartbeat could rely on: DeepSeek clears a cache "usually within a few
  hours to a few days" (api-docs.deepseek.com/guides/kv_cache, read 2026-12-29).
- **pi has a cache warmer of its own** (`cacheWarming` in its settings, `"idle"` by default; pi 1.12.0). It
  works for models whose lifetime pi knows, for up to 30 minutes of idling. aw counts the lifetime from pi's
  last request, so the two don't pay for the same stretch. aw goes on where pi stops.
- **Local servers** get no heartbeats unless you set a `cache_life`, and most need none. vLLM has no time
  limit: it drops the prompts used longest ago when it needs the room
  (docs.vllm.ai/en/latest/design/prefix_caching, read 2026-12-29). llama.cpp's server keeps idle prompts in
  a RAM cache of limited size, and forgets by time only with `--sleep-idle-seconds`
  (tools/server/README.md in its repository, read 2026-12-29). For that one, or a proxy that unloads idle
  models:

  ```toml
  [endpoints.my-llama]
  cache_life = "15m"    # below the server's --sleep-idle-seconds
  ```

  A heartbeat waits while all of the endpoint's `slots` are taken, and a local one has 1 unless you set more.
- **Cold starts** in `aw usage` go by a set `cache_life` too, also with the warmer off, and for turns from
  before you set it. Where a provider reports only what was read from its cache, a turn that suddenly reads
  little of it counts as a rebuild. A server that reports neither (vLLM without
  `--enable-prompt-tokens-details`) shows none.
- **Claude Code compacts idle conversations itself** on the 1-hour lifetime, after about an hour, from
  200,000 tokens of context. A heartbeat would prevent that and keep the large context, so without
  `max_context` aw leaves those agents alone. aw doesn't read Claude Code's settings: with
  `idleCompaction = false` there, set `max_context = 0`; with `CLAUDE_CODE_IDLE_COMPACT_MIN_TOKENS`, set
  `max_context` to the same number.
- **Where it can't work,** you get one mail that says why: no lifetime is known, the margin is as long as the
  lifetime, or the harness can't take a heartbeat (`shell`). claude-code and pi can.

Run the real pi check with `AW_E2E_PI=1 go test -run TestE2EPiStatus ./e2e` (needs pi and a reachable model).

Design: [PLAN.md](PLAN.md). How it was built (TDD cycles and retros): [docs/tdd/LOG.md](docs/tdd/LOG.md).

Tests: `make test-short` (unit), `make test` (everything incl. real tmux/git and e2e, `-race`), `make e2e`. A package whose tests take over 20 minutes is stopped as hung: `make test TEST_TIMEOUT=40m` for a slower machine.
Mutation spot-check: `scripts/mutate.sh <file> <old> <new> [label]`.
