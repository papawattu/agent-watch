Bug: a planning run hitting the runner's 25-step limit exits 1 and the kubelet restarts it forever

Seen on Loop aw-coxswain/cox-builder-1-t-20-1 (homelab, operator v0.3.9, reference runner, qwen3.8-27b), planning T-20.

1. The runner explored internal/controller/loop_verify_job.go (2,600+ lines) and logged 'runner: verification: maxSteps reached without a final answer', status=blocked, exit 1 after ~40s.
2. The sandbox pod's restartPolicy is Always, so the kubelet restarted the agent, which planned again from scratch. 2 restarts in 2 minutes, 615k tokens, no plan written. The Loop stayed in Planning with planAttempt 0 and no condition saying why.
3. It was stopped by pausing the Loop.

Problems:
- defaultMaxSteps = 25 (runner/runner.go:67) can't be set from the Loop or the operator. A planning run over a large package needs more.
- A run that ends without an answer isn't counted as a plan attempt and has no cap, so it repeats forever.

Expected: the step limit is configurable (an operator flag or a Loop field), and a runner that exits without a plan fails the attempt (bounded by the plan-attempt limit), surfaced as a condition, instead of restarting indefinitely.
