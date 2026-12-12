Operator: --runner-limits memory=,cpu= for the reference runner's agent (today a fixed 512Mi/500m)

The reference runner's agent container (spec.agent.harness unset) has a fixed 512Mi memory and 500m CPU limit (internal/controller/loop_controller.go, agentLimits). The operator can raise limits only per named harness (--agent-harness name=image,memory=Q,cpu=Q; D147, AgentHarnessLimits). So the reference runner can't compile the controller package: T-22's agent was OOMKilled running `go test ./internal/controller/`.

Change: add a repeatable-free operator flag `--runner-limits memory=<quantity>[,cpu=<quantity>]` (cmd/main.go, parsed like the memory=/cpu= part of --agent-harness in cmd/agent_harness_flag.go; reuse that parsing). Pass it to the LoopReconciler as `RunnerLimits corev1.ResourceList`. When harness is unset (the reference runner), apply its memory and CPU to agentLimits, as AgentHarnessLimits does for a named harness. Unset keeps today's 512Mi/500m. No CRD change.

Tests: a cmd test for the flag parsing (valid, invalid quantity, unknown key), and a controller unit test that the reference runner's agent container gets the configured memory limit. Add the flag to the operator flag docs (grep docs/ for "agent-harness").

You can't compile the controller package in this sandbox: it has 512Mi of memory. Keep the change small and follow the --agent-harness code closely. Run `gofmt -l` on the files you touch, and `go test ./cmd/...` only if it fits. CI on the PR compiles and tests it.

```checks
sh -c 'test -z "$(gofmt -l internal cmd api)"'
grep -q 'runner-limits' cmd/main.go
grep -q 'RunnerLimits' internal/controller/loop_controller.go
```

## Where to look (read these; don't search the whole package)
- `internal/controller/loop_controller.go:2409-2423`: `agentLimits` and the per-harness override loop (2419). Add the reference-runner case there (harness unset).
- `cmd/agent_harness_flag.go`: `newAgentHarnessFlag` (30) and `Set` (58) parse `memory=`/`cpu=`; reuse that parsing.
- Wiring: `cmd/main.go:253-254,550`, `cmd/loop_reconciler.go:66-68,126`, `internal/controller/loop_controller.go:568-571`.
