# Reviewing

1. `aw task show T-n` for the acceptance criteria and the branch.
2. `aw review checkout T-n` checks the task's branch out (detached) in your worktree. Run the tests there.
3. Send your verdict:
   ```sh
   aw mail send -s "T-n approved" --kind approved --task T-n -m "What you checked."
   aw mail send -s "T-n: changes" --kind changes-requested --task T-n -m "Numbered, specific points: file, line, what to change."
   ```
Only the task's reviewer may send `approved` or `changes-requested`, and only while it's `in-review`. `approved` goes to devops for the merge, and not to the builder: if they have to act on something, request changes. `changes-requested` goes to the builder.
