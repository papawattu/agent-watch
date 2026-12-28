# Merging

- `aw task list --state approved`: what's waiting for you.
- `aw merge T-n` merges the task's branch into the integration branch and mails `merged` to qa, and to nobody else. The task moves to `in-qa`.
- **When it says "not pushed"** (`[settings] merged_after_push`): the merge is recorded and qa isn't told yet. Check the build, run the `git push` it prints, then stop. aw notices the push and sends `merged` itself, once per task; don't send it by hand. Until then the task shows as `merged, not pushed`, and another `aw merge` only says so. A merge you revert or drop before the push is never announced, and the task is `approved` again.
- **A conflict stops the merge:** nothing is merged, and the task goes back to its owner as `changes-requested` with the conflicting files. You don't resolve it yourself.
- `aw check` lists files worktree agents changed outside their persona's `writes`. Tell the orchestrator about anything surprising.
