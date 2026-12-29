# Reviewing

1. `aw task show T-n` for the acceptance criteria and the branch.
2. `aw review checkout T-n` checks the task's branch out (detached) in your worktree. Run the tests there.
3. For a bug, check its regression test: see below.
4. Send your verdict:
   ```sh
   aw mail send -s "T-n approved" --kind approved --task T-n -m "What you checked."
   aw mail send -s "T-n: changes" --kind changes-requested --task T-n -m "Numbered, specific points: file, line, what to change."
   ```
Only the task's reviewer may send `approved` or `changes-requested`, and only while it's `in-review`. `approved` goes to devops for the merge, and not to the builder: if they have to act on something, request changes. `changes-requested` goes to the builder.

## A bug needs a regression test
A task with `Type: bug` leaves a test behind that fails without the fix and passes with it. The review-request names it. For a remote builder, a line in the task's `checks` block that does the same counts too.

- See it fail in a scratch worktree, where the fix is taken out and the test stays. Not in your own: the watcher reports edits there.
  ```sh
  d=$(mktemp -d) && git worktree add --detach "$d" HEAD && cd "$d"
  git restore --source "$(git merge-base <integration branch> HEAD)" -- <files the fix changed or added>
  # run the test: it has to fail
  cd - && git worktree remove --force "$d"
  ```
  A file that the fix added is deleted by this, as the old commit doesn't have it. The test has to fail because of the bug: one that only doesn't build any more shows nothing.
- No such test, or one that passes without the fix: `changes-requested`.
- The one exception is a bug that truly can't be tested. Your approval says why in one line.

A line `[aw] T-n is a bug, and its branch changes no file that looks like a test` in the review-request is a hint, not a verdict. aw goes by the paths of the added and changed files:
- a directory `test`, `tests`, `__tests__`, `testdata` or `e2e`;
- `test` or `tests` as a word of the name: `x_test.go`, `test_x.py`, `x.test.ts`, `test-x.sh`;
- `x_spec.rb`, `x.spec.ts`, `x.cy.ts`, `x.bats`, `x.feature`;
- `XTest`, `XTests`, `XTestCase`, `XSpec`, `XIT` or `TestX` in Java, Kotlin, Groovy, Scala, C#, F#, VB, Swift, PHP, C, C++ and Objective-C.

Markdown never counts. A test inside a source file, as in Rust, isn't seen: look yourself.
