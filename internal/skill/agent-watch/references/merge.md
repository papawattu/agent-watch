# Merging

- `aw task list --state approved`: what's waiting for you.
- `aw merge T-n` merges the task's branch into the integration branch and mails `merged` to qa, and to nobody else. The task moves to `in-qa`.
- **When it says "not pushed"** (`[settings] merged_after_push`): the merge is recorded and qa isn't told yet. Check the build, run the `git push` it prints, then stop. aw notices the push and sends `merged` itself, once per task; don't send it by hand. Until then the task shows as `merged, not pushed`, and another `aw merge` only says so. A merge you drop before the push is never announced.
- **When the build breaks before the push,** drop the merge, don't revert it:
  1. Send the task back: `--kind changes-requested --task T-n`, with the failure.
  2. `git reset --keep <merge>^1`, with the commit `aw merge` printed (or find it with `git log --merges`). It keeps uncommitted changes, or refuses. Only for a merge that isn't pushed.
  3. Everything after that merge is dropped too. Those tasks are `approved` again: run `aw merge` for each, in the same order. Leave out one whose branch has the dropped work in it, until the first task is approved again. Commits of your own from after the merge: `git cherry-pick` them back.

  A revert would work too, but the broken merge and its revert would then be pushed for good, and a branch that takes the integration branch in loses the work until the next `aw merge`.
- **After a revert** (a pushed merge, or a failed check after merging), `aw merge T-n` puts the reverted work back and merges the fix with it, as one commit. You revert nothing by hand.
- **A conflict stops the merge:** nothing is merged, and the task goes back to its owner as `changes-requested` with the conflicting files. You don't resolve it yourself.
- `aw check` lists files worktree agents changed outside their persona's `writes`. Tell the orchestrator about anything surprising.
