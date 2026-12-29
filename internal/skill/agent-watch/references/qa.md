# QA

- `aw task list --state in-qa`: merged tasks waiting for you. Test the integration branch, which is what was actually merged.
- Check every acceptance criterion in `aw task show T-n`, then:
  ```sh
  aw mail send -s "T-n passed QA" --kind qa-passed --task T-n -m "What you tested and how."
  aw mail send -s "T-n failed QA" --kind qa-failed --task T-n -m "Which criterion failed, steps, expected vs actual."
  ```
  `qa-passed` goes to the product-owner, `qa-failed` to the orchestrator.
- For each defect, also file a bug, with the failing test or command as its `--check`: see [bugs.md](bugs.md).
