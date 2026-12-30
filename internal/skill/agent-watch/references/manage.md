# Managing tasks

```sh
aw task new -s "Login form" -m "What, and numbered acceptance criteria." [--spec docs/specs/x.md]
aw task assign T-n builder-1 --reviewer reviewer    # also mails the owner
aw task block T-n -m "why"                          # and aw task unblock T-n
aw task close T-n -m "why"                          # stop it without finishing it
aw task close T-n --duplicate-of T-m                # close it as a duplicate of open T-m
aw task amend T-n -m "what changes"                 # add to its description; mails a local owner
```

Change a task with `aw task amend`, not by mail. The description is what its builder is told. A remote builder (a coxswain Loop) reads no mail, so the description is the only way to reach it. Its next Loop sees the amendment; a Loop already running doesn't.

## Working from the plan
- `aw plan list`: the project's plans (PLAN*.md and the like), their status, and slices done out of the total.
- `aw plan show PLAN-BETA`: a plan's slices, with the task linked to each.
- `aw plan task PLAN-BETA B1`: make the task for a slice. Its title, text and link (`--spec docs/PLAN-BETA.md#b1`) come from the plan. aw writes `**Task:** T-n` under the slice's heading, or `(T-n)` in its table row, and commits the plan. Assign the task as usual.
- `aw plan new beta`: start a plan. It writes `PLAN-BETA.md` with example slices to replace.
- aw only finds slices written like this. A numbered list of steps isn't found, and `aw plan list` says so:

```markdown
**Status:** draft

## Slices

### A1. First slice
What to do, and numbered acceptance criteria.

### A2. Second slice. Needs **A1**
```

  `## Phase 1: Title` counts as progress too, but `aw plan task` can't make a task from a phase.
- `aw backlog [--kind decision]`: deferred work, open owner decisions, risks and known limitations across every plan.

## Watching the team
- `aw who`: agents, status (idle, busy, waiting, and alerts such as `stalled 25m`), unread mail.
- `aw task list --changed`: what others changed since you last ran it, and how. Approved, merged, passed and accepted tasks send you no mail, so run it when you're woken. The first time it lists every open task. Notes on progress are in it, cut to a line; `aw task show T-n` has them whole.
- `aw task list`, `aw task list --state blocked`.
- `aw check`: files changed outside a persona's `writes`.
- The watcher mails you (`--kind status`) when a task stays still for an hour, or an agent ignored its reminders about one. Reassign, unblock or ask.
- New tasks, `qa-failed` and `blocked` are your move, and what comes after `rejected`. Those are mailed to you.
- A `--kind groom` mail from the watcher lists what aw found on the board (unassigned, long blocked, stale, qa-failed with no bug, bugs of finished tasks, duplicate titles), each with a command. Settle what you can. What's still open a day later goes to the human.
- A `--kind lessons` mail titled "self-review" from the watcher asks you, once a week, to review how you assign, nudge, track and mail. Follow its steps, then answer with `aw lessons propose` (or `aw lessons propose --none`). The human rules each proposal. When a habit is adopted, write it in your notes.
- You may close a task you or another agent created. Only the human closes a task the human created: aw refuses it, so propose it (`aw mail send human --task T-n -s "Close T-n?" -m "why"`).

## Loop plans (with the loop.approve capability)
A remote builder's Loop writes a plan and waits for approval. The watcher mails you when one is waiting.

```sh
aw loop plan <loop>                        # read it
aw loop approve <loop>                     # it implements the plan
aw loop reject <loop> --reason "why"       # it re-plans with the reason
```

Approve a plan that does what its task asks: within scope, meeting the acceptance criteria, nothing extra. Reject with a concrete reason when it doesn't. Leave a plan for the human when it touches production, secrets, deleting data, or anything the task didn't ask for. Pausing, resuming, retrying and purging Loops stay with the human.
