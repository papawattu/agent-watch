# Spec: watch and drive coxswain Loops from aw

**Status:** decided (the human, 2026-12-06), see Decisions. Phase B is specified in [coxswain-remote-agents.md](coxswain-remote-agents.md). Author: Claude, 2026-12-05.

## Problem

The human runs two agent systems. **aw** runs a team of interactive agents in local tmux sessions. **coxswain** (`~/projects/coxswain`) is a Kubernetes operator that runs one-shot **Loops**: plan → implement → verify in a sandbox pod, ending Succeeded (with a draft PR), Failed or Paused. Today they don't know about each other:

- To see what Loops are doing, the human leaves `aw tui` and runs `kubectl get loops` and `kubectl cox describe/history/logs` by hand.
- A Loop waiting at `AwaitingApproval`, or one that has `Failed` or `Paused`, waits until the human happens to look. Nothing tells them, unlike aw agents, which mail `human`.
- The aw team can't use coxswain at all. The orchestrator can't hand a task to a Loop, and a Loop's PR doesn't come back into aw's review → merge → QA flow.

`PLAN.md` lists "Remote or multi-host agents" as a non-goal. This spec keeps that: **aw does not run agents remotely**. It *watches and drives* Loops that coxswain runs, through the same interfaces coxswain already gives a human.

## How the two differ (what shapes the design)

| | aw agent | coxswain Loop |
|---|---|---|
| Lives in | a tmux session on this machine | a `Loop` resource (`loops.coxswain.wattu.com/v1alpha1`) and its sandbox pod |
| Lifetime | long-running, many tasks | one goal. A new goal is a new Loop (or `fork`) |
| State | `.aw/` files, hook status | `status.phase` (Pending, Planning, AwaitingApproval, Implementing, Verifying, Succeeded, Failed, Paused, CleaningUp), `status.iteration`, `conditions`, `status.history[]`, Kubernetes events |
| Steering | type into the pane, mail | none mid-phase. The operator is a fixed state machine. The human acts at approval points and with `kubectl-cox` |
| Control surface | `aw` | `kubectl-cox`: `describe`, `history`, `logs --component agent\|proxy\|verify\|deliver`, `plan`, `diff`, `approve`, `reject --reason`, `pause`, `resume`, `retry`, `redeliver`, `fork --loop --iteration` (all take `--context`, `-n`) |

So a Loop isn't a tmux session, and aw must not pretend it is. No attach, no prompt and no mail *to* a Loop.

## Users

- **The human:** sees aw agents and coxswain Loops in one TUI, approves or rejects plans there, and is told when a Loop needs them.
- **The orchestrator** (phase B only): hands a well-specified task to a Loop instead of a local builder, and gets the result back as a normal review request.
- **The reviewer, devops and qa** (phase B only): treat a Loop's PR branch like a builder's branch.

## Principles

1. **Use coxswain's own interfaces only.** Read with `kubectl get loops -o json`. Act with `kubectl-cox`. No client-go in aw (it stays one small static binary), no coxswain HTTP API (coxswain has none, by design: CONTEXT "kubectl-cox"), and no writes to `spec` or annotations except through `kubectl-cox`.
2. **coxswain's human gate stays human.** `approve` and `reject` are human-only in aw (Q3). aw never approves a plan by itself, and phase A gives agents no write access to Loops.
3. **Unreachable is a state, not a crash.** No kubeconfig context, a cluster that's down, or a missing CRD all show as a status in the view. The watcher logs it once and carries on.

## Scope: phase A (watch and drive; this cycle)

### A1. Configuration

```toml
[coxswain]
context    = "kind-coxswain-dev"   # kubeconfig context; required (no ambient default, so aw never reads the wrong cluster)
namespaces = ["samples"]           # [] = all namespaces (needs cluster-wide list rights)
selector   = ""                    # optional label selector, e.g. "team=aw"
poll       = "15s"                 # how often the watcher and the TUI list Loops (the TUI in the background, D228)
poll_timeout = "10s"               # how long one kubectl read may take before :loops says "loops unavailable" (D213)
kubectl    = "kubectl"             # program names, resolved on PATH like the harness programs (D28)
cox        = "kubectl-cox"
alert      = ["approval", "failed", "paused", "delivered", "suspicious"]   # Q2
```

No `[coxswain]` section means the feature is off: no `:loops` view and no polling.

### A2. Reading Loops

- `internal/coxswain` runs `kubectl --context C get loops.coxswain.wattu.com -n NS -o json` (or `-A`) through a `Runner` interface (the same seam as `internal/tmux`), and decodes the fields it needs into its own small struct. It doesn't import coxswain's Go types.
- **Fields used:** `metadata.name`, `.namespace`, `.creationTimestamp`, `spec.goal`, `spec.workspace.repo`, `spec.suspend`, `spec.approval.mode`; `status.phase`, `.iteration`, `.pausedFrom`, `.pausedReason`, `.judgeSummary`, `.progress.lastActivityTime`, `.progress.blockedReason`, `.approval.lastRejectionReason`, `.delivery.prURL`, `.delivery.branch`, `.budget` (tokens, costUsd), and `conditions` (`Failed`/`Ready` reasons, `Delivered`, `VerifySuspicious`, `PolicyBlocked`).
- Unknown or missing fields are empty, never an error, because the CRD is `v1alpha1` and changes. A decode test runs against a fixture copied from a real `kubectl get -o json` of the coxswain sample Loops (rule 37: it holds a field that only the real output has).

### A3. `:loops` in `aw tui`

- **Columns:** NAME, NS, PHASE (with `←Implementing` for a pause, from `pausedFrom`), ITER, WAITING (`approval`, `blocked: <reason>` or empty), JUDGE, COST, PR, ACTIVE (`lastActivityTime`), AGE. Sort keys and the `/` filter as in the other views.
- **No view waits for `kubectl`** (D228): the last Loops listed stay on screen while a new list runs, and before the first one the views say that the Loops are loading.
- **Row colours** follow the agent view: running phases green, `AwaitingApproval` and `Paused` yellow, `Failed` red, `Succeeded` dim.
- **Keys** (each runs `kubectl-cox --context C -n NS <cmd> <loop>` and shows its output in a text view with search and wrap):

  | key | action | asks first |
  |---|---|---|
  | `enter` / `d` | `describe` | |
  | `h` | `history` | |
  | `l` | `logs --component agent --tail 500`. In the log view, `1`–`4` switch component (agent, proxy, verify, deliver) | |
  | `v` | `plan` | |
  | `D` | `diff` (plan vs. last approved) | |
  | `a` | `approve` (only when `AwaitingApproval`) | yes, showing the plan's first lines |
  | `x` | `reject --reason <prompt>` (reason required) | the prompt is the confirmation |
  | `z` | `pause` / `resume` (toggle by phase) | yes |
  | `T` | `retry` (only when `Failed` with reason `SandboxFailed`, as `cox retry` requires) | yes |
  | `Y` | `redeliver` (only when `Delivered=False`) | yes |
  | `o` | print the PR URL, and open it with `$BROWSER` if set | |

- A key whose action doesn't apply to the row's phase is shown dimmed in the hints and does nothing, with a status-line message saying why.
- A `kubectl-cox` failure shows its stderr in the status line. Nothing is retried automatically.
- The header gains `Loops: 3 (1 awaiting)`. When coxswain is unreachable it shows `coxswain: <short error>` instead.

### A4. `aw loop` CLI

The same actions from the shell, for the human and for scripts: `aw loop list [--all]`, `aw loop show|history|logs|plan|diff <loop>`, and `aw loop approve|reject|pause|resume|retry|redeliver <loop>`. Each is a thin wrapper that adds `--context`/`-n` from `aw.toml`. Mutating subcommands refuse to run when `$AW_AGENT` is set, so an agent's shell can't use them (Principle 2). Read-only ones are allowed (Q4).

### A5. The watcher alerts on Loops

- On each `poll`, `aw watch` lists Loops and mails `human` (`--kind status`) once per **event**:

  | event | key it's deduplicated on |
  |---|---|
  | `approval`: entered `AwaitingApproval` (plan summary in the body; a re-plan after a PLAN.md change is a new event) | loop, iteration, planAttempt |
  | `failed`: entered `Failed` (reason, and the next step: `retry` for `SandboxFailed`, `redeliver` for a failed delivery) | loop, reason |
  | `paused`: entered `Paused` (`pausedReason`, `pausedFrom`) | loop, pausedReason, iteration |
  | `delivered`: `Delivered=True` (PR URL, draft or not, judge summary) | loop |
  | `suspicious`: `VerifySuspicious=True` | loop, iteration |

- Dedup state lives in `watcher.json` under `loops`, so a watcher restart doesn't mail again. A Loop that has gone (deleted) is forgotten.
- On first enable, Loops already in a state are **not** mailed, only later changes. Otherwise turning the feature on would flood the inbox with old Failed Loops.
- The subject is one line, built from Loop fields through `oneLine` (goal and reasons come from the cluster and are untrusted, like mail content).
- An unreachable cluster mails nothing. The watcher prints it once per outage, and `aw who` shows it.

### A6. `aw who`

One extra line after the agents: `coxswain (kind-coxswain-dev): 4 loops — 1 awaiting approval, 1 failed, 2 running`, or `coxswain: unreachable (<reason>)`.

## Phase B: Loops as remote builders (next cycle, if Q1 is yes)

Sketched here so phase A doesn't block it. It gets its own spec before it's built.

- `aw task dispatch T-n --loop [--template name]` (orchestrator capability `task.manage` plus a new `loop.dispatch`) creates a Loop from `.aw/loops/<template>.yaml`. The goal is the task title and body, the acceptance checks come from a fenced `checks` block in the task body, and the labels are `agent-watch/task=T-n` and `agent-watch/project=<project>`. Creating it is a `kubectl apply` of the rendered template. That is the one place aw writes a Loop, and it creates one, never edits.
- The task's owner becomes the pseudo-agent `loop:<name>`. aw maps Loop events to task moves, as the watcher (`From: watcher`):
  - `Planning`/`Implementing` → `in-progress`
  - `Delivered=True` → `review-request` to the task's reviewer, naming the PR branch (`status.delivery.branch`). `aw review checkout` already works on any branch
  - `Failed` (terminal) → `blocked`, mailed to the orchestrator
  - `AwaitingApproval` → stays `in-progress`, and the human gets the A5 mail
- `changes-requested` on a Loop-owned task can't steer the Loop. The orchestrator either forks it (`fork --goal "<original> + <review points>"`) or reassigns the task to a local builder (Q5).
- devops merges the PR branch as it would a builder's. qa tests the integration branch as now.

## Out of scope

- Running aw agents on Kubernetes, or coxswain Loops in tmux.
- Attaching to, prompting or mailing a Loop's sandbox. `kubectl exec` stays the human's business.
- The activity audit stream (Loki/Alloy). aw shows decisions (`history`), not agent activity.
- `memory`, `policy suggest` and `fork` in phase A. They stay `kubectl-cox`-only.
- Several clusters (one `context` per project).
- Merging coxswain's PRs on GitHub from aw.

## Acceptance criteria (phase A)

1. Without a `[coxswain]` section, aw runs no `kubectl`, and `:loops` says "coxswain is not configured (add [coxswain] to .aw/aw.toml)".
2. With it, `kubectl` is called with exactly `--context <ctx> get loops.coxswain.wattu.com -n <ns> -o json`, once per namespace (or `-A` for `[]`), and never without `--context`.
3. The fixture of real sample Loops decodes into the table rows, with every column filled where the fixture has the field. A Loop missing `status` shows `Pending`, iteration 0, and no error.
4. `context` names a context that doesn't exist, or the cluster refuses the connection: `:loops` shows the error line, the TUI keeps working, `aw who` shows `unreachable`, and the watcher prints it once per outage and mails nothing.
5. Each TUI key runs exactly the `kubectl-cox` argv in the table, with `--context` and `-n` from the row's namespace. A hostile Loop name or reject reason (quotes, `;`, newlines, a leading `-`) reaches `kubectl-cox` as one argv element (no shell). The name is also checked against coxswain's DNS-1035 rule first.
6. `a` on a Loop that isn't `AwaitingApproval` runs nothing and says why. `a` then `n` at the confirmation runs nothing. `x` with an empty reason runs nothing.
7. `aw loop approve` with `$AW_AGENT` set fails with "loop approval is for the human" and runs nothing. `aw loop list` works for an agent.
8. The watcher mails exactly once for each A5 event across two passes and a watcher restart. A re-plan (same iteration, new planAttempt) mails again. A Loop already Failed when the feature is first enabled isn't mailed.
9. Alert subjects built from a goal or reason with control characters or 200 characters are one printable line of at most 60 characters.
10. `alert = ["approval"]` mails only approval events.
11. Shown against a real cluster (opt-in E2E, `AW_E2E_COX=1`, needs kind-coxswain-dev with the sample Loops): `:loops` lists them, `d` shows `describe`, and an `AwaitingApproval` sample Loop approved with `a` moves on to `Implementing`.

## Open decisions (for the human)

- **Q1. Phase B at all?** Should aw dispatch tasks to Loops (remote builders), or only watch Loops the human starts? Proposed: phase A now, phase B as its own spec after you've used A.
- **Q2. Which Loop events mail you?** Proposed default: approval, failed, paused, delivered, suspicious. Should `delivered` go to the orchestrator or reviewer instead, once phase B exists?
- **Q3. Who may approve plans?** Proposed: the human only, enforced in `aw loop` and only offered in the TUI. Alternative: let the architect approve through aw. That would weaken coxswain's "human runs `cox approve`" gate, so it isn't recommended.
- **Q4. Agent read access.** Should agents see Loops (`aw loop list/show`) in phase A? Proposed yes, read-only, so the orchestrator can report on them. That needs the agent's environment to reach the kubeconfig.
- **Q5. Review feedback on a Loop's PR** (phase B): fork a new Loop with the review points, or hand the task to a local builder?
- **Q6. Namespaces and selector.** Is one `samples`-style namespace per aw project the right default, or do you label Loops (`team=aw`) and use `-A` with a selector?

## Decisions (the human, 2026-12-06)

- **Q1:** yes. The human wants "some agents running locally and some remote via coxswain". Phase A is built first, then phase B straight on, as **remote team members**. See the phase B spec.
- **Q2 (defaults taken):** approval, failed, paused and suspicious mail the human. `delivered` on an aw-owned Loop becomes a review request (phase B), and on any other Loop it mails the human.
- **Q3:** the human only.
- **Q4 (default taken):** agents may read Loops, but not act on them.
- **Q5:** fork with the review points (phase B spec, D-B4).
- **Q6 (default taken):** one namespace per aw project (`[coxswain] namespaces`), plus labels on every Loop aw creates.
- **Survey, 2026-12-06:** the `kind-coxswain` context exists. Its cluster has 8 Loops (`samples`, `f48b-mount`, `i284a-kind`), so acceptance criterion 11 can run.

## Notes from the survey (2026-12-05)

- `kubectl-cox` is installed at `~/.local/bin/kubectl-cox`. It takes `--context`, `--kubeconfig` and `-n` as persistent flags, so aw needn't set `KUBECONFIG`.
- This machine has no current kubeconfig context (`kubectl config current-context`: not set), so `context` has to be explicit (A1). That also makes AC 4 the everyday case until the kind cluster is up.
- coxswain's own `docs/PLAN.md` says the operator "does not watch the PR's fate". Phase B's review → merge loop would be the thing that does.
