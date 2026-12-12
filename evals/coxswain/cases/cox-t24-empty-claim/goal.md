Bug: an agent that exits 0 with an empty claim leaves its Loop in Implementing forever (claim read requeues without end)

Seen on the homelab cluster, Loop aw-coxswain/cox-builder-1-t-22-1 (operator v0.3.9, reference runner).

1. The agent container was OOMKilled (exit 137, 512Mi limit) while running go test ./internal/controller/.
2. The kubelet restarted it. The restart ran ~2m and exited 0 with no termination message.
3. The pod ended Succeeded. From 13:54:53Z the operator logged, every few seconds: 'phase claim read failed; requeueing ... agent container terminated with a malformed claim: claim is empty'.
4. The Loop stayed phase Implementing with no condition saying why. kubectl cox describe showed nothing wrong, and kubectl cox retry doesn't apply because it isn't SandboxFailed.

Expected: a terminated agent with an absent or malformed claim fails closed (ADR-0005), e.g. SandboxFailed with the reason, so retry works. At least a condition should surface it.

Also worth a look: a restart after an OOMKill re-runs the agent from a state it doesn't expect. The reference runner should probably not exit 0 without writing its claim.

## Scope for cox-builder-1 (added 2026-12-06, Phase 9 A0.2)
Expected behaviour: when the agent container has terminated and its claim is absent or malformed, the Loop fails closed instead of requeueing forever (ADR-0005). Set phase Failed with the Failed condition reason SandboxFailed, and a message naming the claim error ("claim is empty" etc.), so `kubectl cox retry` applies. Keep the F6 claim-wins rule: a valid claim still wins over an eviction. Find the requeue in internal/controller/loop_s4_phase.go (log line 'phase claim read failed; requeueing'); it should requeue only while the container is still running or the read itself failed transiently.

Tests: a controller unit test where the agent container terminated with exit 0 and an empty termination message ends in Failed/SandboxFailed, and that a valid claim still advances.

You can't compile the controller package in this sandbox (512Mi of memory). Keep the change small, run `gofmt -l` on the files you touch, and leave compiling to CI on the PR.

```checks
sh -c 'test -z "$(gofmt -l internal cmd api)"'
```

## Where to look (read these; don't search the whole package)
The runner allows 25 steps per run, so plan from these locations:
- `internal/controller/loop_s4_phase.go:848-856`: `resolvePhaseClaim` fails, the controller logs "phase claim read failed; requeueing" and sets `claimReadPending`. That's the endless requeue.
- `hasValidSandboxClaim` and `sandboxFailureStep` in the same file (around lines 1240-1270) show how a failed sandbox becomes SandboxFailed; reuse that path for a terminated container with a malformed claim.
