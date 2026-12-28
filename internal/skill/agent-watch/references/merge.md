# Merging

- `aw task list --state approved`: what's waiting for you.
- `aw merge T-n` merges the task's branch into the integration branch and mails `merged` to qa, and to nobody else. The task moves to `in-qa`.
- **A conflict stops the merge:** nothing is merged, and the task goes back to its owner as `changes-requested` with the conflicting files. You don't resolve it yourself.
- `aw check` lists files worktree agents changed outside their persona's `writes`. Tell the orchestrator about anything surprising.
