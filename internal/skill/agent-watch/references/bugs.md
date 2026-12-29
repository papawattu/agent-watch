# Filing bugs

```sh
aw task report --for T-n -s "Login accepts an empty password" -m "Steps to reproduce, expected vs actual." --check "go test ./login -run TestEmptyPassword"
```
This creates a bug task linked to T-n and tells the orchestrator, who assigns it. One bug per defect.

- `--check` is the failing test or command, if it can run unattended. It goes into the bug's text as what has to pass once it is fixed. aw doesn't run it. Repeat it for more than one. What needs a person goes in the steps.
- The fix leaves a regression test behind, one that fails without it. The reviewer sends it back otherwise, unless the bug truly can't be tested.
- For a remote builder, whoever manages the task may put the check in a fenced `checks` block with `aw task amend`. Its Loop then runs that block instead of the project's own checks, so list those too.
