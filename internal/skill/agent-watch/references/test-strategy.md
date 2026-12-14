# Test strategy: run what a change affects, measure, improve

Read this when you work on the suite itself, not for every QA task. The goal: every check finishes fast and still catches real breaks, and every change to how tests run is backed by numbers.

## 1. The test impact map: `qa/test-map.json`

One entry per test unit (a spec file, a Go package, a script guard, an e2e group):

```json
{
  "version": 1,
  "big_change": {
    "paths": ["go.mod", "go.sum", "api/**", "cmd/app/static/css/**", "internal/auth/**"],
    "max_files": 25,
    "max_lines": 800
  },
  "units": [
    {"name": "admin-wrapping", "kind": "spec",
     "paths": ["cmd/app/static/components/pxme-admin.js", "cmd/app/static/css/admin.css"],
     "tags": ["needs-env:DEDUP_ENABLED"], "seconds": 41, "flaky_rate": 0.0}
  ],
  "smoke": ["page-load", "navigation"]
}
```

- **paths:** what a unit depends on, as globs. A change selects every unit whose paths match a changed file, plus the smoke set. Get them from facts: imports and the dependency graph (`go list -deps -test ./...`), the components a spec loads, the API routes it calls. Don't guess from names.
- **tags:** `smoke`, `slow`, `flaky`, `needs-data` (can't pass on a fresh server), `needs-env:<VAR>` (a flag or service the test server must have), `needs-kind`, `needs-docker`.
- **seconds and flaky_rate:** measured (section 3), updated when you measure again.
- **big_change:** any changed file matching these paths, or a change over `max_files` or `max_lines`, runs **everything**. Choose by risk: what many units depend on (shared styles, auth, routing, the API layer, generated code, dependency bumps, build files).

Explain the map, the big-change rule and your reasons in `qa/test-map.md`.

## 2. Selection, in order

1. A big change: run everything.
2. Otherwise: the smoke set, plus every unit whose paths match a changed file.
3. A changed test file runs itself.
4. Skip units tagged `needs-data` where that data isn't available, and say so in the output; they run where it is (UAT, a nightly job).
5. Rerun failures once. A test that passes on the rerun is **flaky**: record it, don't count it as a pass forever.

## 3. Measure: facts, not guesses

- **Browser specs (Playwright):** `--reporter=json` gives each test's duration and result:
  `E2E_ALL=1 aw run --timeout 45m -- bash scripts/e2e-remote.sh` (or `E2E_SPECS="a b"` for some).
- **Go:** `aw run --timeout 45m -- 'go test -json ./... > /tmp/t.json; cat /tmp/t.json'` gives each test's and package's time and result.
- Run heavy suites on the cluster with `aw run`, never on this machine.
- **Flaky rate:** reruns that passed ÷ runs, per test, over a week.
- **Escape check:** for each bug in the last month (`aw task list` of type bug), would the selection have run a test that catches it? A miss means a path is missing from the map, or a test is.

Keep a small table in `qa/test-map.md`: date, full-suite time, a typical targeted run's time, flaky tests, escapes.

## 4. Improve: one change at a time

Each week (between QA tasks), pick the biggest gain:
- **The slowest units:** split a long spec, share setup, use fixtures instead of real waits, raise parallel workers if the runner has the cores.
- **The flakiest:** find the race (waits on time instead of state, shared data between tests) and fix it. Don't keep rerunning it.
- **The escapes:** add the missing paths to the map, or the missing test.

Make one change, measure again, and keep it only if time or risk improved. Write what you changed and the before and after in `qa/test-map.md`.

## 5. The skip list

A test that can't pass where the check runs (no UAT data, an outside service) goes on the project's skip list, with one line saying why. When the environment can run it (a flag added, data seeded), take it off. Check the list against a full run on clean main at least weekly: a skipped test that now passes comes off.

## 6. Changes outside your writes

Runner scripts, CI and the check after merging aren't yours to edit. File a task:

```sh
aw task report -s "Test selection: read qa/test-map.json" -m "Behaviour: <exact rules>. Why: <numbers>. Done when: <a check you can run>."
```

Give the exact behaviour, the numbers behind it, and how to verify it, so a builder can do it without asking.
