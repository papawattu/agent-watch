# Spec: remote team members on coxswain (phase B)

**Status:** decided (the human, 2026-12-06): remote team members, fork on review feedback, human-only approval, phase A then phase B. Builds on [coxswain-loops.md](coxswain-loops.md) phase A. Author: Claude.

## Problem

The human wants a team that is partly local and partly remote. Some builders run in tmux here; others run as coxswain Loops in Kubernetes sandboxes. The orchestrator should be able to give work to either kind the same way, and the result should come back through the same review, merge and QA steps.

## The model: a remote agent is a team member whose runtime is coxswain

```toml
[[agent]]
name    = "cox-builder-1"
persona = "builder"
runtime = "coxswain"        # no tmux session; each task becomes a Loop
template = "builder"        # .aw/loops/builder.yaml (optional; defaults below)
```

- **D-B1 Identity:** a coxswain agent is listed in `aw who`, `:agents`, the roster, `[team]` counts and groups like any agent.
  - Its STATE is computed: `idle` (no active Loop), `busy` (a Loop is Planning, Implementing or Verifying), `waiting` (AwaitingApproval or Paused), or `error` (its last Loop Failed).
  - It has no pane. Attach, prompt and the kickoff don't apply, and say so.
  - Its mailbox exists, but nobody reads it. Mail to it is handled by the dispatcher (D-B3), not typed anywhere.
- **D-B2 One Loop per task:** the orchestrator assigns a task to `cox-builder-1` with `aw task assign` as usual. The watcher's dispatcher then creates a Loop for it. The Loop is the agent's work on that task.
  - A coxswain agent has at most `max_loops` active Loops (default 1). Extra tasks wait in `assigned`.
- **D-B3 Dispatch** (the watcher, every coxswain poll):
  - **Trigger:** a task in state `assigned` owned by a coxswain agent, with no active Loop.
  - **Git out:** aw pushes the integration branch's head to the Loop's repo as `aw/<agent>/<task>-base` (`git push <remote> <sha>:refs/heads/aw/<agent>/T-n-base`), so the Loop starts from exactly what's merged here.
  - **The Loop:** created with `kubectl apply` of the rendered template:
    - goal: the task title and body; acceptance checks: from a fenced `checks` block in the body, else the template's;
    - `workspace.ref` = the base branch;
    - `delivery.mode = PullRequest`, `baseBranch` = the integration branch, `branchPrefix` = `aw/<agent>/`;
    - `approval.mode = Manual` (the human approves every plan; Q3);
    - labels `agent-watch/project`, `agent-watch/task` and `agent-watch/agent`;
    - name `<agent>-<task>-<n>` (lower case, DNS-1035).
  - **The task:** moves to `in-progress` (`From: watcher`, as if the agent started it), and `task.Branch` is set to the delivery branch.
- **D-B4 Loop events become task moves, sent as the agent:**
  - **AwaitingApproval:** the human gets the phase A approval mail. The task stays `in-progress`.
  - **Delivered=True:**
    - aw fetches the delivery branch into the local repo (`git fetch <remote> <branch>:<branch>`);
    - it sends `review-request` to the task's reviewer, with the PR URL and the judge summary;
    - the reviewer's `aw review checkout` works on that branch as on any builder's.
  - **Failed (terminal):** the task goes to `blocked` with the reason, mailed to the orchestrator. A retryable failure (`SandboxFailed`) names `aw loop retry` for the human.
  - *Amended by D150 (cycle 51):* the failure is classified first (infra, budget, integrity, setup, unknown). An infra failure is retried once by aw (in place for `SandboxFailed`, otherwise as the next round); only a second failure blocks the task. The blocked mail names the class and what to do.
  - **Paused:** the human gets the phase A mail. The task stays `in-progress`.
  - **Stuck (D127):** a Loop in Pending, Planning or Implementing whose phase and token count haven't changed for `loop_stall` blocks its task. Unblocking deletes that Loop and runs a new round. If the Loop moves again first, unblocking leaves it running.
  - **Gone (D127):** an in-progress task whose Loop is missing from two polls in a row is blocked. Unblocking runs a new round.
  - **Crash-looping (D130):** when a running Loop's agent container has restarted `max_restarts` times (from its sandbox pod, labelled `coxswain.io/loop`), aw pauses the Loop to stop the token burn and blocks the task with the last crash (e.g. OOMKilled, exit 137). Unblocking resumes the paused Loop, in a new sandbox pod with its restart count back at 0; the agent's workspace is kept. A Loop waiting on the human (AwaitingApproval) is never paused for restarts. A failed pod list is mailed to the human once. Needs the user's kubeconfig to `list pods` in the Loop namespaces.
  - **Delivery failed (D128):** aw re-runs the delivery once by itself (`kubectl-cox redeliver`). If the re-run fails too, the task is blocked, and unblocking re-runs the delivery again.
- **D-B5 Review feedback forks** (Q5): `changes-requested` on a task owned by a coxswain agent creates a **new Loop** from the delivered branch:
  - `workspace.ref` = the delivery branch;
  - goal = the original goal, then "Review feedback to address:" and the mail's body.

  Each round's work then builds on the last. This is a git-level fork; `kubectl-cox fork` needs a ready VolumeSnapshot checkpoint, which `checkpoints: BestEffort` doesn't promise.

  After `max_rounds` (default 2) forks, the task goes `blocked` to the orchestrator instead.
- **D-B6 Merge and QA are unchanged:** devops merges the fetched branch locally with `aw merge`, and qa's worktree follows main. The PR that coxswain opened stays open. Closing it is the human's job on the forge, outside aw (as in phase A, out of scope).

- **D137 Switching an agent to and from coxswain** (2026-12-12): `aw harness <agent> coxswain` (or `h` in the TUI) makes a local agent remote while the team runs, without editing aw.toml.
  - Its session stops. Uncommitted work on its task branch (`aw/<agent>/T-n`) is committed. Its open tasks carry over: assigned ones are dispatched as usual. An in-progress or changes-requested task with a local branch gets its first Loop from that branch, pushed as `aw/<agent>/T-n-base`, with a goal that says to continue from it.
  - `--handoff` first has the watcher ask the agent to commit its work and note what's next (D136).
  - Back from coxswain (`--clear`, or a local runtime) is refused while any of its tasks is in progress there. Otherwise its session starts.
  - The switch is applied to the config every part of aw reads, by every process, on every load and watcher pass.
- **D138 A remote agent's pane** (2026-12-12): Enter on a remote agent in the TUI shows its Loop instead of a tmux error. The pane shows its current Loop (newest unfinished, else newest): phase, iteration, waiting or blocked, tokens, cost, judge, rejection, PR. It lists the agent's open tasks and follows the tail of the live component's logs; once the Loop has finished or its pod is gone, it shows the history instead. The `:loops` keys (a x v D z d h l T Y o) act on that Loop. With no Loop, the pane says why.

## Configuration

```toml
[coxswain]
context    = "kind-coxswain"
namespaces = ["aw-coxswain"]       # aw creates its Loops in the first one
repo       = "https://github.com/papawattu/coxswain.git"   # what Loops clone and deliver to
git_remote = "origin"              # the local remote for the same repo (push base, fetch delivery)
git_secret = "coxswain-git-cred"   # workspace.gitCredentialSecret in the namespace
max_loops  = 1                     # per coxswain agent
max_rounds = 2
loop_retention = "24h"             # how long a finished Loop aw no longer needs is kept (D126)
loop_stall = "30m"                 # how long a Loop may make no progress before its task is blocked (D127)
max_restarts = 3                   # agent restarts before aw pauses the Loop and blocks its task (D130); 0 = off
```

The template `.aw/loops/<name>.yaml` is a Loop manifest with `{{.Goal}}`, `{{.Ref}}`, `{{.Name}}` and the like. `aw init` writes a default one for agent, verify and policy settings. aw sets the fields in D-B3 and checks they survive rendering.

## Safety

- **Pushing:** aw pushes only `aw/<agent>/T-n-base` refs, and only for dispatched tasks. It never pushes the integration branch or any branch it didn't create. The push goes to the remote the human named in `[coxswain] git_remote`.
- **Deleting branches (D129):** once a task is closed, accepted or rejected, aw deletes its branches on `git_remote`. It waits `loop_retention` after the task's last change, looks at most once an hour, and acts only on a remote agent's names: `aw/<agent>/T-n-base` and the delivery branches `aw/<agent>/<agent>-t-n-<round>-<uid>`.
  - Branches of open tasks, local agents' branches, and other names under `aw/<agent>/` are left alone.
  - Deleting a branch closes any PR still open from it.
  - Local copies fetched for review are kept.
  - `aw loop purge` deletes these branches too, without waiting.
- **Creating and approving:** aw creates Loops but never approves them (phase A, Principle 2).
- **Deleting (D126):** aw deletes only its own Loops: ones labelled with this project and a remote agent. It deletes them only once they're finished, and only if a later round replaced them or their task is closed or gone.
  - The watcher waits `loop_retention` after a Loop's last activity, so its logs can still be read.
  - `aw loop purge` (human only) deletes the same Loops at once. With `--all`, it also deletes open tasks' finished latest rounds.
  - Rounds are counted from aw's own manifests in `.aw/state/loops`, so a deleted round still counts toward the next round's name and `max_rounds`.
- **Untrusted content:** Loop goals, reasons and judge summaries are cluster content. They're rendered into mail through `oneLine` or as body text, never as commands.

## Acceptance criteria

1. With `cox-builder-1` (runtime coxswain) in the team, `aw who` lists it with no pane, and `aw prompt cox-builder-1` says it can't be prompted.
2. Assigning T-1 to it: one watcher pass pushes `aw/cox-builder-1/T-1-base` at main's head and applies one Loop with the D-B3 fields. T-1 is `in-progress`. A second pass applies nothing.
3. A second task assigned while the first Loop is active waits (max_loops).
4. A fake cluster reporting the Loop `Delivered=True` on branch `aw/cox-builder-1/<loop>`: aw fetches it, the reviewer gets a `review-request` for T-1 naming the branch, and `aw review checkout T-1` works.
5. `changes-requested` from the reviewer: the next pass applies a Loop whose ref is the delivered branch and whose goal contains the review points. Round 3 blocks the task instead.
6. A Loop `Failed`: T-1 is `blocked` and the orchestrator is mailed the reason.
7. An opt-in E2E (`AW_E2E_COX=1`) against kind-coxswain dispatches a task to the in-cluster gitea sample repo. Approving it in `:loops` leads to a review request.
