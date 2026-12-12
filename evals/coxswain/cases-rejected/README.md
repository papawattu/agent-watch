Cases extracted but not gradable: their hidden tests already pass at the base commit, so they
can't tell a fix from no fix (`eval.py validate`, 2026-12-12).

- cox-agentfailed-wording: a wording-only change; the test renames an It and checks status/reason, never the message.
- cox-t33-plan-wording: a wording-only change; the runner test passes at base.
- pix-picker-detached-ctx: both hidden tests pass at base.

They could come back if their tests gain an assertion the base fails.
