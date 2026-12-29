# Tasks

Tasks live in `$AW_HOME/tasks/T-<n>.md`. Their state moves when the right person sends the right mail kind.

## Looking
- `aw task mine`: your open tasks.
- `aw task show T-n`: description, acceptance criteria, owner, reviewer, branch and history.
- `aw task list [--state in-review] [--owner builder-1] [--changed]`: `--changed` is what others changed since you last asked.

## Doing a task assigned to you
1. `aw task start T-n` when you begin, and again after `changes-requested`. In a worktree it puts you on the task's branch `aw/{{.Agent}}/T-n`, made from the integration branch. Commit there.
2. Work on one task at a time.
3. When it's done, the owner asks for review:
   ```sh
   aw mail send reviewer -s "T-n ready for review" --kind review-request --task T-n -m "Branch aw/{{.Agent}}/T-n. What changed, how to run the tests."
   ```
4. On `changes-requested`: `aw task start T-n`, fix the points, and send `review-request` again. If you disagree, reply with your reasons.
5. You get no mail when it's approved, merged or accepted: `aw task mine` shows where it is.

## States
`new` → `assigned` → `in-progress` → `in-review` → `approved` → `in-qa` → `qa-passed` → `accepted`, with `changes-requested`, `qa-failed`, `rejected`, `blocked` and `closed` on the way. The watcher reminds whoever's move it is (⏰) when a task sits idle.
