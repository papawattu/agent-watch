# Tasks

Tasks live in `$AW_HOME/tasks/T-<n>.md`. Their state moves when the right person sends the right mail kind.

## Looking
- `aw task mine`: your open tasks.
- `aw task show T-n`: description, acceptance criteria, owner, reviewer, branch, history and notes.
- `aw task list [--state in-review] [--owner builder-1] [--changed]`: `--changed` is what others changed since you last asked.

## Doing a task assigned to you
1. `aw task start T-n` when you begin, and again after `changes-requested`. In a worktree it puts you on the task's branch `aw/{{.Agent}}/T-n`, made from the integration branch. Commit there.
2. Work on one task at a time.
3. When it's done, the owner asks for review:
   ```sh
   aw mail send reviewer -s "T-n ready for review" --kind review-request --task T-n -m "Branch aw/{{.Agent}}/T-n. What changed, how to run the tests."
   ```
   **A bug** (`Type: bug` in `aw task show`) leaves a regression test behind: one that fails without the fix and passes with it. See it fail first, starting from the check in the bug's text if it has one, and name it in the review-request. For a remote builder, a line in the task's `checks` block that does the same counts too. If the bug truly can't be tested, say why. Otherwise the reviewer sends it back.
4. On `changes-requested`: `aw task start T-n`, fix the points, and send `review-request` again. If you disagree, reply with your reasons.
5. You get no mail when it's approved, merged or accepted: `aw task show T-n` says where it is.

## Progress: a note, not mail
```sh
aw task note T-n -m "Parser done, the CLI is left. Chose X over Y because Z."
```
- It goes on the task: whole in `aw task show T-n`, cut to a line in `aw task list --changed` and the TUI. Nobody gets mail or is woken.
- The task's owner and reviewer may write one, those who manage, merge, test or accept tasks, and the human.
- It doesn't move the task. One that stays still is still reported, however many notes it has.
- Someone has to answer or do something? That is mail: a `question`, a `request` or `blocked`. So is anything the human should know.

## States
`new` → `assigned` → `in-progress` → `in-review` → `approved` → `in-qa` → `qa-passed` → `accepted`, with `changes-requested`, `qa-failed`, `rejected`, `blocked` and `closed` on the way. The watcher reminds whoever's move it is (⏰) when a task sits idle.
