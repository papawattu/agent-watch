# Spec: sub-agents and parallel work, within what the models can take

**Status:** decided (the human, 2026-12-13: "use your defaults"), see Decisions. Author: Claude, 2026-12-05. §1 (endpoints, slots, pools, held nudges) is built in cycle 52 (D151), and the `:endpoints` view in cycle 53 (D152); §2, §3 and §4's SUBAGENTS column are not yet.

## Problem

Work that could run in parallel runs one piece at a time:
- inside one agent (read five files, check three call sites, run two test suites);
- across the team (four ready tasks and one builder).

Both harnesses can fan out:
- **Claude Code** has a built-in agent tool that runs subagents in their own context.
- **pi** ships an example subagent extension (`examples/extensions/subagent`). It runs each subagent as a separate `pi --mode json -p --no-session` process, at most 4 at a time and 8 per call, with a model per subagent definition.

aw can also add teammates: PLAN §5 plans `aw team scale` and `aw team request scale`, and the orchestrator holds `team.scale`, but neither is built.

**The catch is local models.** A vLLM server on one GPU serves a few requests well. With more, every request slows down and the KV cache thrashes, so fan-out makes the whole team slower, not faster. The human's machine has **three vLLM endpoints serving the same model** (`vllm` 192.168.1.20, `vllm-pi6` .36 and `vllm-pi8` .37, all `qwen4-35b-a3b-pool`). So capacity belongs to an *endpoint*, not to a model. Hosted models (Anthropic, or pi with a hosted provider) take parallel requests at a cost, not at the expense of the rest of the team.

## The idea: one capacity model, two kinds of fan-out

### 1. Capacity: endpoints and slots (the part that protects local models)
- `[endpoints]` in `aw.toml` names each serving endpoint and how many requests it handles well:
  ```toml
  [endpoints.vllm]      # pi provider name, or "anthropic"
  slots = 2             # concurrent requests before it slows down
  [endpoints.vllm-pi6]
  slots = 2
  [endpoints.vllm-pi8]
  slots = 2
  ```
- **Local or hosted:** an endpoint whose pi `baseUrl` is a loopback, private or `.local` address is *local*. Without an entry, a local endpoint gets `slots = 1` and a hosted one is unlimited (`slots = 0`).
- **Load:** an endpoint's load is the number of aw agents on it whose hook status is `busy`, plus the sub-agents they're running (§2).
- **Pools:** a harness entry may name a pool instead of one provider (`model: pool:qwen`, with `[pools] qwen = ["vllm/qwen4-35b-a3b-pool", "vllm-pi6/qwen4-35b-a3b-pi6", "vllm-pi8/qwen4-35b-a3b-pi8"]`). At every start aw picks the pool member with the fewest agents assigned, so a team of eight spreads 3/3/2 instead of 8/0/0. This is the cheapest win for local models, and it needs no sub-agents at all.
- **The watcher respects capacity:** it doesn't wake an idle agent (📬 or ⏰) while that agent's endpoint is full. The nudge waits, and goes out when a slot frees (it's recorded, so it isn't lost). Mail from the human is the exception: it always goes out.

### 2. In-harness sub-agents (short, inside one turn)
- **A persona opts in** with `subagents: {max: 3}`. The default is off for every persona except the orchestrator and the architect, which get `max: 2`.
- **The effective limit** is `min(max, free slots of the endpoint)` when the agent starts. It's 0 (off) on a local endpoint with no spare slots, so a local-model agent gets no sub-agent tool unless the human gave its endpoint slots to spare.
- **claude-code:** when off, the agent tool goes on the deny list (`agent`, a new neutral tool name for Claude's `Agent`/`Task`). When on, the prompt and the agent-watch skill say when to use it ("independent reads or checks; at most N at once; never for the change itself unless the task says so"). Claude has no hard cap flag, so the cap is guidance plus measurement (§4).
- **pi:**
  - When on, aw installs a copy of the subagent extension per agent (`-e <state>/<agent>.subagent/index.ts`, nothing in `~/.pi`). It sets `MAX_CONCURRENCY` to the effective limit, and generates `scout` and `worker` definitions pinned to the agent's own model, or to a *different* pool member with free slots.
  - When off, it installs nothing.
  - The extension runs sub-agents with `--no-session`, so aw also passes `--session-dir` to them. Their tokens then show up in `aw usage` under the parent agent (part of the D69 work).
- **Hosted models** (claude-code, or pi on a hosted provider) get the persona's `max` as is, which is what the human asked for.

### 3. Team-level scaling (long-lived teammates)
- Build PLAN §5's `aw team scale <persona> <n>` (human only) and `aw team request scale <persona> <n>` (`team.scale`). A request mails the human, who approves with `aw team approve R-n` or `y` in the TUI. New agents start with `aw up`; removed ones are stopped only when they own no open task.
- **The watcher suggests, never scales.** When ready tasks (new or assigned, not started) outnumber idle agents of the persona that takes them for longer than `scale_after` (default 30m), it mails the orchestrator once: "4 ready tasks, 1 builder, all busy. Consider `aw team request scale builder 2`."
- **Capacity check:** a scale request (or approval) that would put more agents on a local endpoint or pool than its slots allow is refused, with the reason given. Hosted harnesses aren't limited.

### 4. Measuring it (with token observability)
- `aw usage` and `:usage` add SUBAGENTS (sub-agent runs and their tokens) per agent. Claude's sidechain turns already carry `isSidechain`; for pi it's the sub-agent session dir.
- A `:endpoints` view lists each endpoint with its slots, load, the agents on it and its wait queue. That shows when local capacity is the bottleneck.

## Out of scope
- aw scaling the team on its own.
- Sub-agents that edit in the same worktree as another sub-agent. Edits stay with the agent; sub-agents read and check.
- Starting or stopping vLLM servers.

## Acceptance criteria (draft)
1. With three pool members and six builders, `aw up` spreads them 2/2/2 (`aw who` shows each one's provider). A restart keeps the spread.
2. On a local endpoint with `slots = 1` and one busy agent, the watcher doesn't send a ⏰ or 📬 to another agent on that endpoint. It sends it within one tick after the first goes idle. A human mail goes out anyway.
3. A pi persona with `subagents: {max: 3}` on a local endpoint with no free slots starts **without** the subagent extension. With hosted models, or `slots = 4`, it starts with the extension and `MAX_CONCURRENCY = 3`.
4. A claude-code persona without `subagents` has `Agent` in `--disallowedTools`. With `subagents`, it doesn't, and its prompt names the limit.
5. `aw team request scale builder 3` from the orchestrator mails the human. Approval starts `builder-3`. A request beyond local capacity is refused with the endpoint named.
6. The watcher's scale suggestion is mailed once per episode, not every tick.
7. Sub-agent tokens show under their parent in `aw usage`.

## Decisions (human, 2026-12-13: Claude's defaults)
- **Q1:** 1 slot per local endpoint by default, set per endpoint in config. Raise it once you know a vLLM server batches without slowing down.
- **Q2:** aw spreads agents across `vllm`, `vllm-pi6` and `vllm-pi8` automatically.
- **Q3:** only the orchestrator and architect get sub-agents by default; other personas opt in.
- **Q4:** aw holds nudges while an agent's endpoint is full.
- **Q5:** every scale-up needs the human's approval.
- **Q6:** capacity and pools (§1) are built first, on their own, since they help the local models today; then sub-agents and scaling. Token observability part 2 (the old prerequisite) is done.

## The questions as asked
- **Q1. Slots:** is a default of 1 per local endpoint right, or does your vLLM setup (batching) take 2–4 without slowing down? You know the GPUs; aw can't.
- **Q2. Pools:** spread agents across `vllm`, `vllm-pi6` and `vllm-pi8` automatically (proposed), or keep each persona pinned to the provider it names?
- **Q3. Who gets sub-agents** by default: the orchestrator and architect only (proposed), every persona on a hosted model, or opt-in only?
- **Q4. Holding nudges** while an endpoint is full: yes (proposed), or only report the queue?
- **Q5. Team scaling:** human approval for every scale-up (proposed), or auto-approve within capacity on hosted harnesses?
- **Q6. Order:** after token observability part 2 (cycle 17) and before lessons (proposed)? Capacity and pools (§1) could come first on their own, since they help local models today without any sub-agents.
