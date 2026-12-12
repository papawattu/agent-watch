# Eval set for aw's remote (coxswain) agents

Measures how well a remote agent — a coxswain Loop dispatched from a repo's `.aw/loops/builder.yaml` —
does real work on coxswain and pixme, so a change to the model, harness, step limit, sandbox limits or
template can be compared on the same tasks instead of on whatever tasks happen to run.

## Cases

Each case is a past change that was merged, frozen at the commit before it:

| file | what |
|---|---|
| `cases/<id>/case.yaml` | repo, base commit, source PR/task, tier (S < 100 changed lines, M < 300, L), grade command |
| `cases/<id>/goal.md` | what the agent is told: the problem and any names the tests rely on, never the fix |
| `cases/<id>/tests.patch` | the change's own tests. **Hidden**: the Loop never sees them; they're applied only to grade |
| `cases/<id>/ref.patch` | the change that was merged, to prove the case can pass |

A case is only kept if `validate` shows its hidden tests **fail at the base commit and pass with
`ref.patch`**. coxswain cases with an aw task (`T-n`) use that task's text as the goal, since it is what
the agent was really given; the rest are written from the PR's problem statement and the tests.

## Running

```bash
./eval.py validate                       # every case gradable (runs the hidden tests twice, locally)
./eval.py run --profile baseline         # one Loop per case, 2 at a time, Auto approval, no delivery
./eval.py grade <run>                    # read each Loop's commit from its workspace PVC, apply tests.patch, run grade
./eval.py report <run>                   # pass rate, tokens per pass, failure reasons
```

- **Profiles** (`profiles/*.yaml`) are merged over the repo's Loop template. Change one thing per profile
  (`steps-120.yaml` only raises `maxSteps`) so two runs differ in one way.
- **No PRs, no pushes.** Loops run with `delivery: None`; the grader reads the committed work through a
  read-only peek pod on the workspace PVC (as `kubectl cox plan` does), then applies it, and the hidden
  tests, to a local worktree of the base commit. The agent's own edits to the hidden test files are dropped.
- **Graded:** the hidden tests pass. A Loop that failed can still be graded on its uncommitted changes
  (`uncommitted: true` in `graded.jsonl`); it isn't counted as a pass unless the tests pass.
- **Cost:** each case is a full Loop on the in-cluster model (≈0.2–7M tokens, minutes to an hour), and
  coxswain grade commands run envtest locally. Runs go in `runs/` (not committed).
- Loops are labelled `aw.eval/run` and `aw.eval/case`; delete a run's Loops with
  `kubectl -n aw-coxswain delete loop -l aw.eval/run=<run>` when done.

## Adding a case

```bash
./eval.py extract coxswain 605 --id cox-t33-plan-wording --task T-33   # goal from the aw task
./eval.py extract pixme 275 --id pix-phash-high-bit                    # goal from the PR body: rewrite it
./eval.py validate pix-phash-high-bit
```

Good cases change both code and tests, are small to medium, and have a clear problem. Rewrite
`goal.md` so it states the problem and any interface the tests need (function names, condition reasons,
flag syntax) without describing the implementation.
