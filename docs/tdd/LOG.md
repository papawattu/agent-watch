# TDD log

Each cycle: **Plan → Red → Green → Refactor → Retro**. The retro of each cycle feeds the test plan of the next one. Standing rules live in PLAN.md §10.

---

## Cycle 1: `internal/mail` (message format, maildir store, addressing)

### Plan
Format / parse
- M1 given a full message, when formatted then parsed, then every field round-trips (multi-line body with blank lines, To/Cc lists, References, Hops, Kind, Task).
- M2 given a header value containing `\n`, when formatted, then error (header injection).
- M3 given raw bytes missing From or Message-ID, when parsed, then error.
- M4 given a header with unknown `X-` field, when parsed, then it is ignored without error.

Store
- S1 given a new store, when Send to `bob`, then exactly one file in `bob/new/`, nothing left in `bob/tmp/`, and a copy in `alice/sent/`.
- S2 when Send, then the store assigns ID, Date (from injected clock) and `Hops` default 0; caller-supplied ID is rejected (store owns IDs).
- S3 given 100 concurrent Sends, then 100 distinct, parseable files exist.
- S4 List returns messages oldest→newest with Seen=false; `unreadOnly` filters.
- S5 Read moves the file `new/`→`cur/` with `:2,S` and returns it; second Read still works (from `cur/`).
- S6 Get accepts a unique ID prefix; ambiguous prefix → error; unknown → ErrNotFound.
- S7 Reply sets `In-Reply-To`, appends to `References`, prefixes `Re: ` once (not `Re: Re:`), sends to the original sender, increments Hops, sets the `R` flag on the original.
- S8 Reply when Hops would exceed MaxHops → delivered to `human` instead, with a note.
- S9 Thread returns every message (inbox and sent) sharing the root, in date order.
- S10 `latest` resolves to the newest message in the inbox.

Addressing (Directory)
- A1 agent name resolves to itself; `human` always valid.
- A2 `@builder` (persona group) → all agents with that persona; `@team` → everyone except the sender (human excluded).
- A3 persona name with one instance (`reviewer`) aliases that agent; with several (`builder`) → error suggesting `@builder`.
- A4 unknown name → error naming it; duplicates removed; result order is stable.

### Red
- First run failed **to compile** (no types yet). That's not a useful red: it says nothing about behaviour.
- Added compiling stubs (zero values / `errTODO`) and re-ran: **16/16 tests failed on their assertions**.

### Green
- `message.go` (Format/Parse), `directory.go` (Resolve), `store.go` (Send/List/Get/Read/Reply/Thread). All 16 passed on the first full run, with `-race`.

### Refactor
- Reviewing `pick()` turned up a case the plan didn't cover: a message an agent sends **to itself** is in both its inbox and `sent/`, so `Thread` called the ID ambiguous. Wrote **S11** (red: `id "05fa…" is ambiguous (2 matches)`), then fixed it by counting matches with the same ID as one.
- Coverage 86%. The untested branch was mailbox-name validation, which matters for security (path traversal). Added **S12** *after* the code (recorded as test-after, not TDD).
- `go vet`, `gofmt` clean.

### Retro
Went well
- The injected clock (`Now`) made ordering tests deterministic with no sleeps.
- Writing the hops and reply rules as test cases first made "who gets a rerouted reply" an explicit decision, not an accident.
- The concurrency test with `-race` gave confidence in the tmp→new rename.

Didn't go well
- Red-by-compile-error wasted a step and proved nothing.
- The plan had no "same item reachable two ways" case (S11), and no hostile-input case (S12). Both turned up only during refactor or coverage review.
- Toolchain trap: `/usr/bin/go` is 1.19, so the Makefile now puts `/usr/local/go/bin` first on PATH.

### Changes for the next cycles
1. **Stub first:** write compiling stubs before Red, so red means failed *assertions*.
2. Every test plan has four rows: **happy path / edge (empty, duplicate, boundary) / hostile input (paths, newlines, names like `human`) / concurrency or shared state (if any).**
3. Coverage below 80% for a function → write a test or say in the log why not.
4. For anything that looks things up: plan a case where the same item can be reached two ways.

---

## Cycle 2: `internal/persona` + `internal/config` (personas, team expansion)

### Plan
Persona: happy path
- P1 Parse frontmatter + body: name, description, runtime, model, workspace, writes, readonly, mail.allow_from, mail.default_to, capabilities; body is the rest.
- P3 `Builtins()` returns exactly the 7 personas; each parses; each body uses `{{.MailProtocol}}` and `{{.Roster}}`.
- P4 Built-in policy is as §5.1 says: reviewer/orchestrator/product-owner readonly; qa writes only its test/qa paths; only devops has `merge`; only orchestrator has `task.manage`; qa + product-owner have `task.report`; builder/reviewer/qa use worktrees.
- P5 Render fills Agent/Persona/Project/Roster/MailProtocol/Workspace/Branch.
- P7 `Load(dir)`: a file in `.aw/personas/` overrides the built-in with the same name; a new file adds a persona.

Persona: edge and hostile input
- P2 Missing frontmatter or name → error; workspace not main|worktree|none → error; empty runtime → default `claude-code`.
- P6 Persona name with `/`, starting with `.`, or equal to `human` → error.
- P8 Render with an unknown template field (`{{.Nope}}`) → error, not a silent "<no value>".
- P9 Malformed file in dir → error that names the file.

Config: happy path
- C1 Load `aw.toml`; settings defaults (poll_ms 500, nudge idle, max_hops 10) when absent.
- C2 `[team]`: count 1 → name = persona; count 2 → `persona-1`, `persona-2`; count 0 → none; agents sorted by name.
- C3 `[[agent]]` with an expanded name overrides fields (cwd, model) and keeps the persona; a new name adds an agent.
- C6 Effective model = agent.model, else persona.model.
- C7 `Directory()` → `mail.Directory` (bridges to cycle 1).

Config: edge and hostile input
- C3b `[[agent]]` with a new name and no persona → error.
- C4 Unknown persona in `[team]` or `[[agent]]` → error naming it.
- C5 Duplicate `[[agent]]` names → error. Agent names that are invalid (`a/b`, `.x`, `human`, `@team`) → error.
- C8 Unknown key in aw.toml (typo like `[teams]`) → error naming the key.
- C9 Same agent reachable two ways: `[team] builder = 2` plus `[[agent]] name="builder-1"`, so builder-1 is overridden, not duplicated (from cycle 1 retro rule 4).

### Red
- Stubs first (retro rule 1): everything compiled, and **15 tests failed on their assertions**.
- **False green:** `TestParseRejectsBadNames` and `TestRenderUnknownFieldFails` *passed* against the stubs, because the stubs return errors and the tests only checked `err != nil`.

### Green
- `names` (one shared naming rule), `persona` (frontmatter parse, `missingkey=error` templates, embedded built-ins + overrides from a directory), `config` (TOML with unknown-key detection, `[team]` expansion, `[[agent]]` overrides).
- Wrote the 7 built-in persona prompts and the shared `protocol.md`.
- All tests green on the first full run.

### Refactor
- Tightened the two false-green tests to assert on the error *content* ("invalid name", "Nope"). They now fail against the stubs.
- `mail.validBox` now uses `names.Valid` (plus `human`), so there's one naming rule instead of two.
- Added a test for "`[[agent]]` persona conflicts with `[team]`" (test-after; found in coverage review).
- Coverage: config 95%, names 100%, persona 86%, mail 87%. Functions below 80%:
  - mail `Send`/`deliver`/`Reply`/`Read`: only their filesystem-error branches are untested. Faking the FS would cost more than it gains. **Accepted.**
  - persona `MailProtocol`/`BuiltinFiles`: used by spawn and `aw init` in cycle 3, and covered there.

### Retro
Went well
- Stub-first gave a real red, so retro rule 1 worked.
- The four-row plan (happy / edge / hostile / two-ways) found the naming rules (`human`, `@team`, `a/b`) and the C9 override case *before* coding, not after.
- Unknown-key detection in TOML comes almost free and catches typos like `[teams]`.

Didn't go well
- Tests that only check `err != nil` gave a false green against error-returning stubs.
- `mail.allow_from` uses persona names, agent names and `*`, but nothing defines or tests that. It turned up while writing the persona files. → planned for the watcher/policy cycle.
- Cycle 1's hostile-input check was copied into `mail` instead of shared. Fixed now; the lesson is to look for an existing rule before writing a new one.

### Changes for the next cycles
5. **Error tests assert on what went wrong** (substring or `errors.Is`), never just `err != nil`.
6. Anything that builds a **shell command or argv** gets a hostile-input test that runs it through a real `sh` and checks the arguments arrive unchanged.
7. Code that shells out (`tmux`, `git`) takes a `Runner` interface. Unit tests use a recording fake; integration tests use the real binary in a temp dir or on a temp socket, are skipped with `-short`, and are `t.Parallel()`.

---

## Cycle 3a: `internal/tmux` + `internal/runtime`

### Plan
tmux: happy path (fake runner)
- T1 Every command starts with `-L <socket>`. `NewSession` passes `-d -s aw-<name> -c <dir>`, then `-e K=V` for each env var in sorted order, then the command string last.
- T3 `ListSessions` parses the tab-separated `-F` output into {Name, Dead, ExitStatus, Activity, PID}.

tmux: edge and hostile input
- T2 `SendText` uses `send-keys -l -- <text>` as a single argv element, then a separate `send-keys Enter`. Text such as `C-c`, `;` or `-t x` is sent literally.
- T3b "no server running" / "error connecting" → empty list, not an error.
- T7 Session names are checked with `names.Valid` before tmux is called.

tmux: integration (real tmux, temp socket, parallel)
- T4 Spawn `bash` with env, `SendText "echo $AW_AGENT"` → `Capture` shows the value.
- T5 `sh -c 'exit 3'` with remain-on-exit → Dead=true, ExitStatus=3.
- T6 `Kill` → `HasSession` false.

runtime
- R1 claude-code: `claude --model M --append-system-prompt-file P --settings S`. Readonly personas add `--disallowedTools Edit,Write,NotebookEdit`. `agent.cmd` replaces `claude`, and the flags are still added.
- R2 The settings JSON is valid and has hooks: UserPromptSubmit → `aw status busy`, Stop → `aw status idle`, Notification → `aw status waiting`.
- R3 shell adapter: runs `bash`, with `AW_PERSONA_PROMPT=<path>` in the env.
- R4 Unknown runtime → error naming it.
- R5 (rule 6) Model `x; touch pwned` and a prompt path containing spaces and quotes: the command string, when run by `sh`, gives exactly the original argv.

## Cycle 3b: `internal/agent` (spawn, up/down, status) + worktrees

### Plan
- G1 Spawn writes `.aw/prompts/<agent>.md`, rendered with the roster (every agent + persona) and the mail protocol, with no `{{` left.
- G2 Spawn calls tmux NewSession `aw-<name>` with `AW_AGENT`, `AW_PERSONA`, `AW_HOME`, and cwd = the workspace.
- W3 A `main` workspace → `<root>/<agent.cwd>`.
- W1 A `worktree` workspace in a git repo → `git worktree add -B aw/<agent>/base .aw/worktrees/<agent>`. A second spawn reuses it.
- W2 A worktree persona when the root isn't a git repo → error mentioning git.
- G3 Spawn when the session is already running → `ErrRunning`.
- G4 `Up` starts only the missing agents (running ones untouched); `Down` kills only `aw-*` sessions on our socket.
- G5 `Status` merges config with tmux: running / exited(code) / stopped; an orphan session that isn't in the config is reported as such.
- G6 (integration) shell-runtime agent end to end: Up → env visible in the pane → Down.

### Cycle 3a results
- **Red:** 11 assertion failures. The integration tests **panicked**, because the stub `New()` returned nil, and the panic hid the other tests' results.
- **Green:** `tmux` (private socket, `remain-on-exit` set in the same command queue as `new-session`, literal `send-keys -l --`, "no server" treated as empty) and `runtime` (claude-code: `--model`, `--append-system-prompt-file`, `--settings` with status hooks, `--disallowedTools` for readonly personas; shell). All green on the first run. Checked with `-v` that the 3 real-tmux tests run, and that they skip under `-short`.
- **Refactor:** the runner's error message read `args[2]` (would crash on short args) → now joins all the args. `readonlyDenied` → const.
- **Retro:**
  - ✅ The R5 real-`sh` test (rule 6) gives real confidence that shell quoting is safe. It's much better than comparing strings.
  - ✅ Using `--settings` for hooks means we don't write into the user's `.claude/` directory. Changed from the plan after checking `claude --help`, *before* writing the tests.
  - ⚠️ T1 asserts the exact argv, so it's brittle. Accepted, because the argv *is* the contract with tmux, but there's only one such test.
  - ❌ A stub returning nil turned red into a crash. **Rule 8: stubs return usable zero values (non-nil structs, empty slices), never nil pointers.**

---

## Cycle 3b: `internal/agent`, plan as above (G1–G6, W1–W3), plus
- G3b Spawn when the session exists but is **dead** → the dead session is replaced (restart), not `ErrRunning`.
- G7 Hostile input: an agent name that isn't in the config → error naming it; tmux is not called.

### Cycle 3b results
- **Red:** 9 failures, plus a panic. This time the panic came from the **test**: `TestStatus` ignored the error from its setup `Spawn` and then dereferenced a session that was never created. Fixed the test so setup steps are checked with `t.Fatalf`. After that, 9 clean assertion failures.
- **Green:** `agent.Manager`: Spawn (render prompt with roster + protocol, runtime adapter, write files, AW_* env, replace dead sessions), Workspace (main/cwd, git worktree on `aw/<agent>/base` with reuse, `none` scratch), Up/Down (only `aw-*` sessions), Status (running / exited / stopped / orphan). All green on the first run, including real git worktrees and an end-to-end shell agent on real tmux.
- **Refactor:** extracted `prepare()` from `Spawn`. Added **W4** (missing `cwd` → clear error; `none` workspace) after the code, because coverage showed `Workspace` at 62%.
- **Retro:**
  - ✅ The in-memory fake tmux made Up/Down/Status tests trivial and fast. The one real-tmux test (G6) checks that the parts actually fit together.
  - ✅ Asserting on the *rendered prompt text* ("orchestrator (orchestrator, you)") caught nothing new but documents the prompt contract.
  - ❌ Setup steps whose errors were ignored → a panic instead of a clear failure. **Rule 9: every setup call in a test checks its error.**
  - ⚠️ The fake tmux lives in a `_test.go` file, so the CLI cycle can't reuse it. → move it to `internal/tmux/tmuxtest`.

---

## Cycle 4: `cmd/aw` + `internal/cli` (usable CLI)

### Plan
Run in-process with a deps struct (stdout/stdin/env/cwd, fake tmux), with `AW_HOME` and the working directory in a temp dir.

Happy path
- I1 `aw init` creates `.aw/aw.toml` (default 8-agent team) and `.aw/personas/*.md` (7 files). Then `aw who` lists 8 agents, all `stopped`.
- H1 Finding home: `$AW_HOME` wins; otherwise walk up from cwd to find `.aw/aw.toml`.
- U1 `aw up` starts every agent and prints them; `aw up qa` starts one; `aw down` stops them all.
- E1 `aw mail send builder-1 -s S --kind task --task T-1 -m body` as `AW_AGENT=orchestrator` → `aw mail inbox` as builder-1 lists it; `read latest` prints headers + body; `reply` goes back; `thread` shows both.
- E2 The body can come from stdin when `-m` is missing.
- E3 `--json` on `inbox` and `who` gives valid JSON with the fields id, from, subject, kind, task, seen.
- ST1 `aw status busy` (with AW_AGENT set) writes `.aw/state/<agent>.status`.

Edge and hostile input
- I2 `aw init` a second time → error "already initialised", and the edited files are untouched.
- H2 No `.aw` found → error telling you to run `aw init`.
- E4 With no `AW_AGENT`, mail is from `human`. There's **no `--from` flag**, so agents can't spoof the sender.
- E5 Unknown recipient → non-zero exit with the name in the error.
- ST2 `aw status dancing` → error listing the valid states. `aw status` without AW_AGENT → error.
- U2 `aw up ghost` → error naming ghost.

### Cycle 4 results
- **Red:** the first run was a setup failure (cobra wasn't in go.mod). After `go get`, **10 clean assertion failures**.
- **Green:** `aw init / up / down / who / attach / status / mail send|inbox|read|reply|thread`, each project on its own tmux socket (`aw-<dir>-<hash>`), and `cmd/aw/main.go`. `Store.Reply` now takes a message template (body, kind, priority), because `reply --kind` needed it. All green on the first run.
- **Refactor:** moved the fake tmux to `internal/tmux/tmuxtest`. Fixed `TestThread`, which still ignored setup errors (rule 9 applied to old code).
- **Manual smoke test** with the real binary and a 2-agent shell team found **2 bugs the 66 tests missed:**
  1. **Stale hook status:** `who` still showed `idle` after `down`. → G9 (lifecycle test: fresh → set → spawn clears → down clears). Status handling moved into `agent.Manager`.
  2. **`aw` not on PATH inside sessions**, but every persona prompt says "run `aw mail …`". The first fix (`-e PATH=…`) passed its unit test **and still failed in real tmux**: tmux replaces a new process's PATH with the client's. → The integration test now runs plain `aw` *inside the session* and checks the output. It reproduced the bug (red). The fix is `export PATH=…;` in the launch command, and it's green in the test and in the re-run smoke test.

---

# Retrospective across cycles 1–4 (history review)

| Cycle | Planned cases | Red quality | Green on first run? | Found after green | Where it was found |
|---|---|---|---|---|---|
| 1 mail | 14 | compile error → re-done with stubs | yes | self-mail ambiguity, path safety untested | refactor review, coverage |
| 2 persona/config | 18 | 2 **false greens** (error-only asserts) | yes | conflicting persona override untested | stub run, coverage |
| 3a tmux/runtime | 11 | panic from nil stub | yes | none | – |
| 3b agent | 11 | panic from unchecked test setup | yes | missing-cwd / `none` workspace untested | coverage |
| 4 CLI | 12 | missing dependency, then clean | yes | **stale status, aw not on PATH** | **manual smoke run** |

**What went well**
- **Plan → stubs → red → green worked.** Every cycle was green on its first implementation run, refactors stayed safe, and 68 tests run in about 1.5s (`-race`, parallel real-tmux tests).
- **The four-row plan** (happy / edge / hostile / two-ways) paid off most. The naming rules, header injection, `--from` spoofing and shell quoting were all designed in up front, not bolted on.
- **Injected time, randomness and tmux** made the fast tests deterministic. The **real-`sh` and real-tmux tests** caught what fakes can't.
- Retro rules carried forward and stopped problems recurring: compile-red (rule 1), false greens (rule 5), nil-stub panics (rule 8).

**What didn't**
- **Every bug that reached a real run was at a boundary with an outside system (tmux's PATH handling) or in a lifecycle (status across spawn/down).** Unit tests checked *what we asked tmux to do*, not *what the agent experienced*. The manual smoke test was the only thing that caught them.
- **"Green on the first run" every time** is a warning sign as well as good news. It may mean the tests were written with the implementation already in mind. Nothing checked that the tests would catch a regression.
- Coverage review found a missing test in 3 of 5 cycles, so the four-row plan still misses some error branches.
- The red step was "noisy" in 4 of 5 cycles (compile error, false green, two panics, missing dependency), each in a different way.

**Rule changes from this review** (also in PLAN.md §10)
10. **Observe from inside.** Any behaviour that crosses into tmux, git or a shell has an integration test that checks the result *as the agent sees it* (inside the pane or worktree), not just the arguments we passed.
11. **Lifecycle row.** Every piece of state gets a lifecycle case in the plan: create → change → stop → restart → stale leftovers.
12. **Automate the smoke test.** The manual smoke run becomes `TestE2E*` (real binary, real tmux, shell personas) and is part of every phase's "done".
13. **Mutation spot-check.** Each refactor step breaks 2–3 key lines on purpose (flip a condition, drop a call) and confirms a test fails. If none fails, that's a missing test.
14. **Red checklist:** `go build ./...` and `go vet` pass with stubs, dependencies are in go.mod, stubs return usable zero values, and every failing test fails on an *assertion*. Only then record red.

---

# Re-planned tests for the next phases (refined using the history above)

## Cycle 5: automated end-to-end smoke test (rule 12), done before new features

### Plan (refined at the start of the cycle)
While planning X1, it turned out the tests would have to work out the tmux socket name themselves to type into a pane. That duplicates internal logic, and a human needs the same thing anyway (the TUI's `p` key). So two small commands come first, driven by unit tests:
- P1 `aw prompt <agent> <text...>` types the text literally into a running agent's pane, then presses Enter. Unknown agent → error naming it. Agent not running → error saying "not running" (tmux is not called).
- P2 `aw peek <agent> [-n lines]` prints the last lines of the pane. Unknown or stopped agent → error.

End-to-end tests (`e2e/`, real `aw` binary built in TestMain, real tmux, shell personas; skipped with `-short`, parallel):
- X1 Full flow, **observed from inside** (rule 10): `init` → `up` → inside the orchestrator pane, `aw mail send architect …` → `who --json` shows architect unread=1 and orchestrator status set by `aw status` inside its pane → architect pane: `aw mail reply latest` → orchestrator `mail thread latest` has 2 messages → `down` → every agent stopped with status cleared.
- X2 Two projects at once with the same agent names: their sockets differ, and `down` in A leaves B running.
- X3 Lifecycle (rule 11): `aw prompt architect 'exit 7'` → `who` shows `exited` with exit_status 7 → `aw up` replaces it → inside the new pane, plain `aw who` works (PATH) and `$AW_AGENT` is correct.
- X4 Hostile input: `aw prompt architect 'echo "$(printf x)"; C-c'` arrives literally (the shell runs it, and `C-c` is typed as text, not sent as an interrupt).

Mutation targets (rule 13): the PATH export in prepare(), clearHookStatus in Down, the Dead check in Spawn.

### Red
- Stubs: added a `cli.Tmux` interface (the agent subset plus SendText and Capture) and `prompt`/`peek` commands returning TODO. Build and vet clean (rule 14).
- First run: **the E2E helper panicked.** `newProject` called `t.Parallel()`, and X2 creates two projects. The panic aborted the package and hid the other 3 results. Fixed by moving skip + parallel into an `e2e(t)` helper that each test calls once.
- Then a clean red: all 4 E2E tests and P1/P2 fail on assertions ("got TODO", `aw prompt … exit status 1`).
- Added a hostile case to P1 before going green: prompt text like `ls -la --help` must not be parsed as flags.

### Green
- `aw prompt <agent> <text...>` (flag parsing stops after the agent name, sends literally, refuses agents that aren't running) and `aw peek <agent> [-n]`. All unit and **all 4 E2E tests green on the first run** (about 2.7s, parallel, each project on its own real tmux server).
- The E2E tests watch panes with shell arithmetic markers (`echo SENT-$((40+2))` waits for `SENT-42`), so the echo of the typed command line can never count as a match.

### Refactor and mutation check (rule 13)
| Mutation | Caught by |
|---|---|
| M1 drop the PATH export | 4 tests incl. 2 E2E |
| M2 keep status on `down` | E2E X1, G9 |
| M3 never replace a dead session | E2E X3, G3b |
| M4 non-literal send-keys | T2 |
| M5 off-by-one max hops | S8 |
| M6 mail sender ignores AW_AGENT | E2E X1, E1, E3 |
| **M7 prompt into an *exited* agent** | **nothing → added a test (it now catches M7)** |
| M8 readonly personas get edit tools | R1, R5, G1 |
| M9 prompt text parsed as flags | P1 |
| M10 prompt words joined without spaces | P1 |

The mutation check had bugs of its own:
1. Mutants that **didn't compile** were reported as "not caught" (grep only counted `--- FAIL`).
2. It restored files with `git checkout`, which **can't restore an untracked file** (`pane.go`), so a mutant stayed in the tree until I noticed and restored it by hand.

Both are fixed in `scripts/mutate.sh`, which restores from a copy using a trap and reports non-compiling mutants as INVALID. It's committed so later cycles don't rebuild it.

### Retro
Went well
- **The E2E tests found no new product bugs**, so the cycle 4 fixes hold. Writing them turned up a **missing feature** (`prompt`/`peek`) that both humans and the TUI need. Testing drove the design.
- Mutation testing paid off at once: 10 mutants, 1 real gap (M7).
- The whole suite, including real tmux, git and E2E, still runs in about 3s.

Didn't go well
- **The third panic during red in five cycles** (nil stub → unchecked setup → helper calling `t.Parallel` twice). Each one hid other results. The cause was different each time; the effect was the same.
- Hand-written test tools (the mutation loop) need the same care as product code. Mine broke twice in one cycle.

### Changes for the next cycles
15. **A panic during red is a test bug.** Fix it before recording red. Test helpers never call `t.Parallel()`, `t.Skip` or `os.Exit`; only the test's own first line does (through `e2e(t)` and similar).
16. Mutation checks always use `scripts/mutate.sh`. Each plan lists its mutation targets up front, and a cycle isn't done until every target is caught or marked INVALID with a reason.
17. When writing a test shows that a user-facing command is missing, add it as a planned unit-tested feature (P-cases) in the same cycle, not as a test-only hack.

### Addendum: test hygiene (found after committing cycle 5)
- A check after the commit found **6 live tmux servers and 226 dead socket files** in the shared `/tmp/tmux-1000`. The live ones came from the two red runs that **panicked** (a panic skips `t.Cleanup`), confirming rule 15. The socket files came from *every* run: tmux doesn't remove a socket when its server exits.
- Fix, with the detector first: `internal/testenv.RunIsolated` (used by TestMain in tmux, agent and e2e) gives each test binary its own `TMUX_TMPDIR`. After the run it **fails if any tmux server is still alive**, then removes the directory. A deliberately leaking test was caught ("1 tmux server(s) still running … [aw-leak-check]"), and then the leaking test was removed.
- Result: a full `go test ./...` now leaves **0 files** in `/tmp/tmux-<uid>`. The litter from earlier runs was cleaned up; only the user's `default` socket remains.
- The E2E env filter also dropped `TMUX_TMPDIR` (prefix `TMUX`), so it now drops only `TMUX=` and `TMUX_PANE=`.

18. **Tests isolate shared machine state** (tmux sockets, and later git config or `$HOME` files) in a temp location, and **fail on leaks** instead of relying on cleanup that a panic can skip.

---

## Cycle 6: watcher (`aw watch`): supervision, nudges, policy

### Decisions made while planning (before any tests)
- **A fresh Claude Code agent is never "idle".** Its status is cleared at spawn, and `Stop` only fires after a prompt, so the watcher would never nudge it and a new team would deadlock. → The adapter adds a `SessionStart` hook that runs `aw status idle`.
- **Idle means the hook reported `idle`.** `waiting` (a permission prompt) is *not* idle, because typing there would answer the prompt. An empty status (shell agents, no hooks) is not idle either. Heuristic idle detection for agents without hooks is deferred.
- **`allow_from` is enforced at send time, not by bouncing.** The sender gets an immediate error naming the recipients that refuse. An entry matches the sender's agent name, its persona, or `*`. `human` and `watcher` may always send, and `human` always receives. **A reply to someone who wrote to you is always allowed**, otherwise qa couldn't get answers from the architect.
- **Rate limit** at send time: `settings.rate_limit` messages per sender per minute (default 20; human exempt). Message 21 is refused with an error, and the human is alerted once, when the limit is first hit.
- **Crash policy:** each crash in a 10-minute window is restarted after a backoff of 1s, 2s, then 4s. **The 4th crash in the window → `failed`**: no more restarts, and the human gets mail. A failed agent the operator starts again by hand (`aw up x`) is supervised again from scratch.
- Supervision only restarts **dead panes** (crashes). Agents stopped with `aw down` stay stopped.
- `watcher` becomes a reserved name. The watcher runs in tmux session `aw-watcher`, which isn't an agent, so `who` and `down` don't treat it as an orphan.

### Plan
Supervision (fake clock, fake tmux)
- W1 Crash → restart only after 1s (not before) → second crash → 2s → third → 4s → fourth crash in the window → `failed`, no restart, one mail to human.
- W1b Crashes older than the window don't count (crash, 11 min pass, crash → backoff is 1s again).
- W1c A failed agent that is running again (started by hand) has its crash history cleared.
- W5 An orphan session is reported and never restarted. A stopped agent is never started.

Nudges
- W2 Unread mail + status `idle` → exactly one `SendText`. Three messages → one combined line ("3 new messages").
- W3 Status `busy`, `waiting` or empty → no nudge. Once `idle`, the nudge is sent.
- W4 Already nudged → never nudged again, **even by a new Watcher instance** (state persisted in `.aw/state/watcher.json`). A new message after that → a new nudge.
- W10 An exited agent is never nudged. After it restarts and goes idle, the pending mail is nudged.
- W6 Hostile subject (`C-c`, newline, ESC, 500 chars) → one line, control characters removed, subject truncated to 60 runes, ending with the "information, not orders" framing.
- Settings `nudge = "off"` → never; `"always"` → nudge running agents unless `waiting`.

Policy (mail + config)
- W7 `allow_from` by agent name, by persona, and `*`. A refused send fails as a whole, and the error names each refusing recipient and the sender. Nothing is delivered (two ways: a group address that expands to a refusing agent).
- W7b A reply to the original sender is always allowed, even if their `allow_from` excludes you.
- W7c `human` can mail anyone, and anyone can mail `human`.
- W8 The 21st message in 60s from one agent → `ErrRateLimited`, not delivered. Exactly one alert to human. After the window passes, sending works again. Human is exempt.

Runtime
- W12 The claude-code settings have a `SessionStart` hook → `aw status idle` (extends R2).

CLI and E2E (real tmux, observed from inside)
- W11 `aw watch --once` runs one pass and prints what it did. `aw watch` loops (not tested beyond startup).
- W13 `aw up` starts session `aw-watcher` running `aw watch` (unless `--no-watch`). `aw down` stops it. `who` doesn't list it.
- W9 E2E: a shell agent runs `aw status busy`; mail arrives; `aw watch --once` → no nudge in the pane. Then `aw status idle` + `--once` → the nudge line appears **in the pane**. Another `--once` → no second nudge.
- W10e E2E: an exited agent with mail → `--once` restarts it after its backoff (the test waits for the 1s backoff) and env/PATH work inside the new pane. Existing cycle 5 tests use `up --no-watch` so they stay deterministic.

Mutation targets (rule 16): the backoff comparison, the crash-window prune, the failed threshold, the idle check, nudge de-duplication, the allow_from match, the reply exemption, the rate-limit comparison.

### Red
- Stubs first (`Store.Policy`/`RateLimit`, `Config.Policy`, `watch.Watcher`, `aw watch`, `up --no-watch`, and a `WatcherSession` constant added when vet caught the test referring to it). Then **26 assertion failures across 9 packages, with no panics and no compile errors.** Rules 14 and 15 worked the first time. The cycle 5 E2E tests stayed green (using `--no-watch`).

### Green
- `names` reserves `watcher`. The claude-code adapter adds a `SessionStart → idle` hook. tmux allows the `aw-watcher` session but doesn't treat it as an agent.
- `config.Policy` (allow_from by name, persona or `*`; human and watcher exempt). `mail.Store` enforces policy for the whole message, exempts replies, and applies the rate limit (counted from `sent/` file times, one alert per window).
- `watch.Watcher.Tick`: crash backoff 1/2/4s, a 10-minute window, failure on the 4th crash with mail to human, no restart of orphans or stopped agents, a manual restart clears the failure. Nudges: only when idle (`always` mode skips permission prompts), combined, sanitized, de-duplicated across watcher restarts through `.aw/state/watcher.json`, never into exited panes.
- CLI: `aw watch [--once] [--interval]`. `aw up` starts the `aw-watcher` session, `aw down` stops it. Mail sends use the policy and rate limit.
- **A real bug found by a green-phase failure:** messages sent in the same second were ordered by their *random ID*, because the `Date` header has one-second precision. `aw mail read latest` and the nudge's "latest from …" could pick the wrong message. Found because the watcher fixture's clock stood still. Fixed test-first (**S13** reproduced it: "position 0 has message 5"): entries now sort by the nanosecond time in the file name. The watcher fixture's clock now also moves between sends, as a real clock does.
- E2E: W9 (a nudge appears in the pane only when idle, exactly once) and W10e (the watcher restarts a crashed agent after the real 1s backoff, with env and PATH working inside). **Ran 3 times in a row, all green.**

### Refactor and mutation check
| Mutation | Caught by |
|---|---|
| T1 ignore backoff | W1 |
| T2 crash window never prunes | W1b |
| T3 failed threshold off by one | W1 |
| T4 empty status counts as idle | W3 |
| T5 no nudge de-duplication | W4, E2E W9 |
| T6 allow_from ignores persona | W7 |
| T7 replies not exempt | W7b |
| T8 rate limit off by one | W8 |
| T9 SessionStart reports busy | W12 |
| **T10 nudges not reset after a restart** | **nothing → W10b added** |
| T11 same-second order by ID | S13, W2, S9 |
| T12 always-mode types into a permission prompt | nudge modes |
| T13 `--no-watch` inverted | U1, W13 |
| T14 dead watcher never replaced | W13b (added after coverage review) |

- T10 was a behaviour **I added during green without a planned test** ("the new session has no memory, so nudge again"). The mutation check found it.
- Coverage review: the watcher **session's** own lifecycle (crash → `aw up` replaces it) wasn't tested (rule 11 missed it in planning). Added W13b. A corrupt `watcher.json` is now a clear error naming the file (it isn't silently reset, because it holds `failed` flags).
- Docs: the agents' mail protocol explains refusals, the reply exemption, the rate limit, and that "📬 New mail" comes from the watcher. PLAN §5.6, §6.4 and §6.5 now describe what was built.

### Retro
Went well
- **The planning step had its best cycle.** Four design problems were found before any code: the Claude Code "never idle" deadlock, replies blocked by allow_from, bounce-vs-refuse, and `aw up` auto-start breaking a cycle 5 test. Each one would have been a bug later.
- A clean red on the first try, for the first time.
- Mutation testing again found a real gap (T10). 98 tests, about 3s, and E2E stable over 3 runs.

Didn't go well
- **A test fake that was too fake** (a frozen clock) produced ties that real time never gives. Here it happened to *expose* a real bug, but the same fake could just as easily *hide* one.
- **Behaviour slipped in during green** (T10) without a test. The plan → red → green order was skipped for one decision.
- Lifecycle planning (rule 11) covered agents but not the watcher's own session.

### Changes for the next cycles
19. **Green adds no unplanned behaviour.** If a new rule is needed while implementing, stop, add it to the plan with an ID, write its failing test, then continue.
20. **Fakes move like the real thing:** clocks advance between operations, and IDs and file names keep their real format. A frozen clock is only used in a test about a frozen clock.
21. Lifecycle planning (rule 11) lists **every long-lived thing**, including our own processes (watcher session, state files), not just agents.

### Known limitations (backlog)
- A **manual** restart (`aw up x` after a crash) doesn't reset the nudge memory, because the watcher can't tell sessions apart. Fix: record the session's pane PID or creation time in watcher state.
- Agents without hooks (shell, codex, aider) are never idle, so they're never nudged. That needs heuristic idle detection (pane unchanged for N seconds plus a prompt pattern).
- The real `claude` CLI is not exercised in tests (cost). → an opt-in E2E test (`AW_E2E_CLAUDE=1`) that starts one cheap-model agent and checks the SessionStart hook sets `idle`.

---

## Cycle 7: tasks + mail kinds (`aw task`, state machine)
*Plan refined after cycle 6:* task state changes happen **at send time in `aw mail send/reply --kind --task`** (same reasoning as policy: synchronous and visible to the sender), not in the watcher. Rule 21's lifecycle list for this cycle: task files, the `.aw/tasks` counter, and a task whose owner agent is removed from the config.

### Decisions made while planning (before any tests)
- **D1 No resting `merged` state.** Nothing would move a task from `merged` to `in-qa`, so it would stall. The `merged` kind moves `approved → in-qa` directly; the history records the merge.
- **D2 `aw task start <id>`** (owner only) moves `assigned|changes-requested → in-progress`. Without it, `in-progress` could never be reached.
- **D3 `aw task close`** moves any open task to a new terminal state `closed` (won't do / duplicate). Terminal states: `accepted`, `rejected`, `closed`; they refuse every transition.
- **D4 `block`/`unblock`.** `blocked` remembers the state it came from; `unblock` (or `aw task unblock`) restores it.
- **D5 `--task` must name an existing task**, even for kinds that don't move it (question, answer, status, done, ...). A typo'd ID is refused instead of silently starting a thread about nothing. This changes three existing tests (E1, the policy test, X1), which now create the task first.
- **D6 Unknown kinds are refused** (`--kind reviw-request` would otherwise silently fail to move the task). The kind list lives in `mail`.
- **D7 The check runs inside the mail store** through a `Store.Guard` hook, so `aw mail reply` (whose task comes from the original message) goes through the same check as `send`. The guard holds the task lock across "check → deliver → save", so a refused send delivers nothing and a failed delivery changes nothing.
- **D8 `aw task assign` mails the new owner** (`--kind task`, from the assigner) with the title and description, so the orchestrator can't forget to tell the builder. If the assignment works but the mail is refused, the command still fails and says the task was assigned.
- **D9 One `flock`ed lock file** (`.aw/tasks/.lock`) serialises every task write, including the ID counter. A stale lock *file* is harmless because `flock` is released when the process dies.
- **D10 Bugs.** `aw task report --for T-7` creates a `type: bug` task with `parent: T-7` and adds it to T-7's `bugs`. Whenever a bug changes state, its parent is checked: a parent in `qa-failed` whose bugs are all *resolved* (merged or later, or closed/rejected) goes back to `in-qa`.

Transition table (kind → allowed from → to):

| kind | from | to |
|---|---|---|
| review-request | assigned, in-progress, changes-requested | in-review |
| changes-requested | in-review | changes-requested |
| approved | in-review | approved |
| merged | approved | in-qa |
| qa-passed | in-qa | qa-passed |
| qa-failed | in-qa | qa-failed |
| accepted | qa-passed | accepted |
| rejected | qa-passed | rejected |
| blocked | any open state except blocked | blocked |
| every other kind | any state | (no change) |

### Plan
- K0 (rule 20) The ID counter is unique under concurrent `New` (20 goroutines → T-1…T-20, no duplicates, no gaps).
- K1 Table test over every (state × transition kind): allowed pairs give the table's state; disallowed ones are refused with an error naming the kind, the current state and the states it is allowed from (rule 5). Terminal states refuse everything.
- K2 Capabilities: `new/assign/block/unblock/close` need `task.manage`; `report` needs `task.report`; `start` needs to be the owner. Others get an error naming the capability (or the owner). The human may do everything.
- K3 Lifecycle: T-1 in-qa → report bug T-2 for T-1 → `qa-failed` → T-2 assigned → … → `merged` → T-1 returns to `in-qa` → `qa-passed` → `accepted`. With two bugs, T-1 only returns when the second is resolved; closing a bug counts as resolving it.
- K4 Concurrency: 20 goroutines alternately sending `review-request`/`changes-requested` mail and running `Assign` on the same task → the file always parses, the history has one entry per successful change, and the final state is one of the two (`-race`).
- K5 Hostile: task ids `t-1`, `T-0`, `T-01`, `T-1/../x`, `../T-1`, empty → refused naming the id; titles that are empty, have newlines or are over 120 runes → refused.
- K6 Mail moves tasks: `--task T-1 --kind review-request` moves T-1 to `in-review`; `reply --kind approved` to that message moves it to `approved` (the task comes from the original). A disallowed kind → the send is refused with the reason and **no file appears** in either the recipient's inbox or the sender's `sent/`. A missing task (D5) and an unknown kind (D6) are refused the same way.
- K7 An owner removed from the config → `aw task list` shows `(gone)`; the orchestrator can reassign to an existing agent; assigning to a name that isn't an agent is refused.
- K8 `assign` mails the owner (D8): the owner's inbox has kind `task`, task T-n, the title as subject; the task is `assigned` with the history entry.
- K9 Lifecycle leftovers (rule 21): a leftover `T-3.md.tmp` and a stale `.lock` file don't break `list` or `new`; a corrupt task file → error naming the file; the counter survives deleting the newest task file (IDs are never reused).
- K10 CLI views: `aw task list` (table and `--json`, `--state`, `--owner`), `aw task mine` (only the caller's open tasks), `aw task show` (frontmatter fields, description, history).
- X7 (E2E, rule 10) Real binary, real tmux: human creates and assigns T-1 to builder; inside builder's pane `aw task start T-1 && aw mail send reviewer --kind review-request --task T-1`; inside reviewer's pane `aw mail reply latest --kind approved`; `aw task show T-1` run *inside the reviewer's pane* shows `approved`.
- Mutation targets (rule 16): each `from` list in the table, the terminal-state guard, the capability check, the owner check in `start`, the counter lock, the "refused send delivers nothing" ordering, the parent-return check, and the existence check (D5).

### Red
Stubs first (`internal/task` with the full API returning zero values, `mail.Kinds`/`ValidKind`, `Store.Guard`, `aw task` subcommands returning "todo"). `go build` and `go vet` clean. **23 tests failed, all on assertions, no panics:** 11 in `task`, 2 in `mail`, 7 in `cli` (including E1 and E3, now changed by D5), and 2 E2E (X1 by D5, and the new X7).

### Green
- `task.Board`: one `flock` per operation; `update(id, change, after)` reads, applies the change, calls `after` (delivery), and only then saves. That one function gives D7's ordering for every operation.
- `Store.Guard` wraps delivery; the CLI wires it to `Board.OnMail`. `reply` was correct without extra work because it already goes through `send`.
- Three failures during green, **all test or fixture mistakes, not code**:
  1. `TestGoneOwner` assumed `[team] builder = 1` makes `builder-1`; it makes `builder`. I guessed the fixture instead of checking the expansion code.
  2. X7 needed a git repo, because builder and reviewer get worktrees. That constraint is in the README, but it wasn't in the plan. I added a `gitRepo()` helper that passes the identity with `-c` and sets `GIT_CONFIG_GLOBAL=/dev/null` (rule 18).
  3. The "not found" error didn't quote the ID, which K6 asked for. Fixed in the code.
- **Rule 19 slip, caught before commit:** while writing `aw task mine`, I also listed tasks waiting for the caller's review. That wasn't planned, so I removed it and put it on the backlog.

### Refactor and mutation check
- `update` now saves only when the history grew, so kinds that don't move tasks (question, answer, ...) no longer rewrite the file.
- Coverage (rule 3): `cli.taskBlockCmd`/`taskUnblockCmd` were at 20–50%. D4 was only tested at board level. I added `TestBlockCLI` (an agent blocks by `--kind blocked` mail; the orchestrator unblocks and blocks by command) and the malformed-file cases for `parse`. **These passed straight away: they were written after green, so they are coverage tests, not red-first tests.** The remaining functions under 80% (`lock`, `writeAtomic`, `now`) are I/O-error and default-clock branches; I'm leaving them, as rule 3 allows when the reason is written down.
- Mutation (rule 16), all through `scripts/mutate.sh`: **18 of 18 caught**, the first cycle with no gap.

| # | mutant | caught by |
|---|---|---|
| M1 | review-request no longer allowed from changes-requested | TestTransitionTable |
| M2 | approved allowed from assigned | TestTransitionTable, TestOnMailOrdering, TestMailMovesTasks |
| M3 | merged → qa-passed instead of in-qa | TestTransitionTable, TestBugLifecycle, TestBugResolvedBeforeParentFails, TestBugFlowCLI |
| M4 | blocked not allowed from qa-failed | TestTransitionTable |
| M5 | terminal-state guard removed | TestTransitionTable |
| M6 | capability check always passes | TestTaskCapabilities |
| M7 | `start` owner check removed | TestTaskCapabilities, TestAssignStartBlockClose |
| M8 | counter lock released before the ID is taken | TestConcurrentNewGivesUniqueIDs (5 of 5 runs) |
| M9 | deliver before the transition check | TestOnMailOrdering, TestMailMovesTasks, TestE2ETaskMovesByMail |
| M10 | save even when delivery failed | TestOnMailOrdering |
| M11 | parent returns when any bug is resolved | TestBugLifecycle |
| M12 | parent never returns | TestBugLifecycle, TestBugFlowCLI |
| M13 | `--task` existence not checked (D5) | TestMailMovesTasks, TestBugFlowCLI, TestE2ETaskMovesByMail |
| M14 | kind validation removed (D6) | TestUnknownKindRefused, TestMailMovesTasks |
| M15 | unblock goes to new instead of the old state | TestAssignStartBlockClose |
| M16 | counter ignores existing files | TestLeftovers |
| M17 | bug not linked to its parent | TestBugLifecycle |
| M18 | guard not called | TestGuard, TestMailMovesTasks, TestBugFlowCLI, TestE2ETaskMovesByMail |

Totals: 118 tests pass (`-race`), E2E stable over 3 runs, no tmux servers leaked. Coverage: task 88%, cli 86%, mail 88%.

### Retro
**Went well**
- **The planning decisions paid off again.** Three things would have been bugs in use: D1 (a `merged` state nothing leaves), D2 (`in-progress` unreachable) and D5 (a typo'd `--task` silently doing nothing). All were found on paper, before any code.
- **Listing mutation targets in the plan (rule 16) worked.** Every target already had a test aimed at it, so 18/18 were caught on the first run. In cycles 5 and 6 the mutation step found gaps; this time it confirmed the plan.
- **One choke point.** Putting check → deliver → save inside `Board.update` and calling it from a single mail hook gave the ordering guarantee to send, reply and every command at once. M9, M10 and M18 show the tests pin it down.
- D5 changed existing behaviour. I grepped for affected tests *while planning* and named them in the plan, so the red run held no surprises.

**Went badly**
- **Fixture guesses.** Two of the three green failures came from fixtures that didn't match reality (agent naming, git requirement). Both facts were in the code or README, but I didn't look.
- **A command level was missing from the plan.** D4 was planned only at board level, so the `block`/`unblock` commands had no test until coverage showed it.
- **Rule 19 needed vigilance.** The unplanned `mine` addition was caught only because I reread the diff before running tests. There's no mechanical check for it.

**Found while reviewing (not caught by any test, because it is a design gap):** kinds are not limited by *who* sends them. devops accepts mail from anyone, so a builder can send `--kind approved --task T-1` to devops and skip review. `allow_from` says who may *talk* to whom, not who may *approve*. This goes first in cycle 8 (R0).

### Changes for the next cycles
22. **Plan each user-facing command where the user calls it.** Every planned behaviour that has a CLI command gets at least one CLI-level case, not only a package-level one.
23. **Check fixtures against the code while planning.** For each test, write down what its fixture relies on (agent names from team expansion, a git repo for worktree personas, default allow_from) and check it in the code or docs before red.
24. **Re-read your own diff for unplanned behaviour before the green run** (rule 19's check), and write down anything you removed so it reaches the backlog.

### Known limitations (backlog)
- **Kind permissions** (who may send approved/merged/accepted...): planned as R0 in cycle 8.
- `aw task mine` doesn't list tasks waiting for *my* review (removed under rule 19); plan it with the reviewer workflow in cycle 8.
- No alert when a task hasn't moved for N minutes (PLAN §11). That belongs to the watcher.
- Tasks have no `branch` yet. Cycle 8 needs one for `aw review checkout`.

## Cycle 8: worktree workflow (kind permissions, task branches, review checkout, merge, writes check)

### Decisions made while planning (before any tests)
- **D11 Kind permissions use capabilities, not persona names**, so a custom persona can take a role. New capabilities: `review` (reviewer), `qa` (qa), `accept` (product-owner); `merge` (devops) already exists. Rules: `review-request` only from the task's owner; `approved`/`changes-requested` need `review`, and if the task has a reviewer, only that reviewer; `merged` needs `merge`; `qa-passed`/`qa-failed` need `qa`; `accepted`/`rejected` need `accept`. `blocked` and kinds that don't move tasks: anyone. The human: everything. *Migration:* projects initialised before this have persona copies without the new capabilities. The refusal names the missing capability, so the fix is obvious.
- **D12 A merge conflict sends the task back.** `changes-requested` is also allowed from `approved`, but only by a `merge` holder (that's what `aw merge` sends on a conflict).
- **D13 Review checkouts are detached.** A branch can be checked out in only one worktree, and the builder's worktree has it. `aw review checkout T-n` runs `git switch --detach <branch>` in the reviewer's worktree.
- **D14 `aw task start` creates the branch inside the task lock.** It records `branch: aw/<owner>/T-n` and creates it in the owner's worktree from the integration branch. If git fails, the task doesn't start. A second start, after changes are requested, switches back to the existing branch. Owners without a worktree get no branch.
- **D15 What the writes check counts.** It checks only worktree agents, because agents in the main checkout share one tree and changes there can't be attributed. Uncommitted and untracked files always count. Committed changes since the integration branch count only while HEAD is the agent's *own* branch (`aw/<agent>/...`); otherwise a reviewer sitting on a builder's commits would be flagged for them.
- **D16 `aw merge T-n`** (needs `merge`) requires:
  - the task to be `approved` and to have a branch;
  - the main checkout to be on the integration branch and clean.

  It then runs `git merge --no-ff`.
  - **Conflict:** `git merge --abort`. Main ends up exactly as before. The task goes to `changes-requested`, and the owner is mailed the list of conflicting files.
  - **Success:** the task moves to `in-qa`, and a `merged` mail goes to the task.manage holders and the qa holders, cc'd to the owner.
- *D16 refined while checking fixtures (rule 23):* `aw init` leaves `.aw/aw.toml` and `personas/` untracked until the user commits them. So "clean" means **no changes to tracked files**; untracked files don't block a merge (git itself refuses if a merge would overwrite one).
- **D19 Builders accept mail from devops.** The devops prompt already says to send `changes-requested` back to the builder on a conflict, but the builder's `allow_from` didn't include devops, so that send would have been refused. Found while planning R3.
- **D17 Tests isolate git config (rule 18).** `testenv` points `GIT_CONFIG_GLOBAL` at a temp file with a test identity and sets `GIT_CONFIG_NOSYSTEM=1`. Our own git commands (merge) then need no `-c user.*` in tests, and in real use they run as the user.
- **D18 The watcher reports each violating file once** to the orchestrator. When a violation goes away it is forgotten, so it is reported again if it comes back (rule 21).

### Plan
- R0 Table test over (sender × kind) for `task.Allowed`, including owner/reviewer matching and the human. CLI: the cycle 7 bypass (a builder sends `approved` to devops) is refused naming `review`, and nothing is delivered.
- R0a D12: `changes-requested` from `approved` works for a `merge` holder and is refused for a reviewer.
- R0b D14: `Board.Start` records the branch and runs the hook under the lock; a failing hook leaves the task `assigned`. Integration (real git): after `aw task start T-1`, `git branch --show-current` *in the builder's worktree* is `aw/builder-1/T-1`. Second start after changes-requested → same branch, and commits made on it are kept.
- R0c `aw task mine` for the reviewer lists `in-review` tasks where they are the reviewer, and not others.
- R1 `aw review checkout T-1`: reviewer worktree HEAD = the builder's branch tip, detached. Refused: no `review` capability; task without a branch (names the task); dirty reviewer worktree (git's message, HEAD unchanged).
- R2a `workspace.Match`: table test covering `**`, `**/` in the middle, `*` not crossing `/`, `Dockerfile*`, `**/*.lock`, exact names, and hostile paths (`../x`, absolute paths never match).
- R2b `Changed` (D15): qa commits `src/x.go` on its own branch → reported; qa adds `tests/e2e/a_test.go` → not reported; reviewer has an untracked file → reported; reviewer detached on the builder's commits → nothing; builder (`**`) → nothing.
- R2c `aw check` prints violations per agent and exits non-zero if there are any. The watcher mails the orchestrator once per violating file; after the file is fixed and then reappears, it mails again (D18).
- R3 `aw merge` (D16): a clean merge puts the commit on main, moves the task to `in-qa`, and sends the mails. A conflict leaves main unchanged (same HEAD, no `MERGE_HEAD`, clean status), moves the task to `changes-requested`, and mails the owner the file list. Refused without changing anything: not approved, dirty main, main on another branch, no `merge` capability.
- X8 (E2E, rule 10) The full loop in real tmux, with every agent step typed into its pane:
  1. builder: `aw task start`, then `git branch --show-current` shows the task branch; commit; send review-request.
  2. reviewer: `aw review checkout`, then `git log -1` shows the builder's commit; reply approved.
  3. devops: `aw merge T-1`.
  4. Then T-1 is `in-qa` and the file is on main.
- Fixture notes (rule 23): worktree personas need `gitRepo()`; the git identity comes from D17; `[team] x = 1` names the agent `x`; devops's workspace is the main checkout.
- Mutation targets: each row of `Allowed`; the reviewer-identity check; D12's merge-only path; the start hook ordering; detached vs attached checkout; the "own branch" condition in `Changed`; `*` vs `**` in `Match`; merge abort on conflict; the clean/branch preconditions; the watcher's forget-on-fix.

### Red
Stubs first: `task.Allowed`/`Board.Can`/`Start(…, hook)`/`Task.Branch`, a `workspace` package with every function returning zero values, the watcher's `Violations`/`ReportTo` fields, and `aw review checkout`/`merge`/`check` returning "todo". `testenv` now isolates git as well (D17); I treated that as test infrastructure and wrote it before red. `go build` and `go vet` clean. **19 tests failed, all on assertions, no panics.**

### Green
- `task.Allowed` is one switch over kinds. `Board.apply` calls it only for kinds that move the task, after `Next`, so a wrong-state refusal comes first and says why.
- `workspace`: segment-wise glob matching (no `filepath.Match`, so brackets are literal and `**` works). The git operations shell out to real git, tested in temp repos.
- `aw merge` reuses the cycle 7 mail path: the `merged` or `changes-requested` mail *is* the transition. So the permission, state check and delivery stay in one place, and the merge needs no second lock.
- **Failures while getting to green:**
  1. Two cycle 7 tests (`TestTaskCapabilities`, `TestBlockCLI`) run `aw task start` in a project without git. D14 correctly makes that fail now. My rule 23 fixture notes covered *new* tests only; I didn't grep the existing tests for `task start`.
  2. `TestPolicy` asserted devops→builder is refused, which D19 deliberately changes. Same root cause as 1.
  3. A test-order bug in `TestBuilderCannotApproveOwnWork`: the owner check ran on a task already in review, so the state check answered first.
- Rule 24 diff reread: the only addition outside the plan is the "no worktree" refusal in `aw review checkout`, for the human or a main-checkout agent. It's an error path that can't be avoided; noted here.

### Refactor and mutation check
- The watcher's writes check iterated a map, so the order of its mails could change between runs. It now sorts agent names (rule 20).
- Persona prompts now describe `aw merge`, `aw check`, task branches, detached review checkouts and the kind permissions.
- Mutation (rule 16):

| # | mutant | result |
|---|---|---|
| N1 | review-request from anyone | caught (TestAllowed, TestBuilderCannotApproveOwnWork) |
| N2 | approved without `review` | **not caught at first.** Every test task had a reviewer set, so the identity check refused instead, and its message also contains "review". Fixed: assertions now say "review capability", and tasks without a reviewer are covered. |
| N3–N8 | reviewer identity, D12 merge-only path, merge, qa, accept, human exemption | caught (TestAllowed) |
| N9 | permissions not wired into the board | caught |
| N10 | start-hook failure ignored | caught (TestStartHook, TestStartFailsCleanly) |
| N11 | review checkout attached instead of detached | caught (incl. E2E) |
| N12 | "own branch" condition | **found a design hole.** Committing on a branch you named yourself (`git switch -c scratch`) hid the commits from the writes check. D15 refined (planned, red, then green): commits count on any named branch except another agent's `aw/` branch. Each part of the condition is now caught (N12a–c). |
| N13 | whole-segment `*` matches like `**` | **not caught at first** (no `src/*` vs `src/a/b.go` case). Added; caught. N13a (letting `*` cross `/` inside a segment) is equivalent, because segments never contain `/`. |
| N14 | no `merge --abort` on conflict | caught |
| N15, N16 | clean / branch preconditions | caught |
| N17 | "approved" precondition removed | **not caught at first, and a real danger.** `aw merge` on an in-review task merged into main and only then failed, when the `merged` mail was refused. The test passed because that late error also mentions "approved". The test now checks that main didn't move. |
| N18 | fixed violations never forgotten | caught |
| N19 | writes globs inverted | caught |
| N20 | reviewer's `mine` lists tasks in any state | **not caught at first.** Added "drops the task once it leaves review". |

Totals: 137 tests pass (`-race`); E2E stable over 3 runs (now including X8, the full branch → review → merge loop in real tmux); no tmux servers leaked. New code at 75–100% coverage per function: the rest is git error branches. `WriteViolations` shows 0% in its own package because it's exercised from the CLI tests, and N19 is caught there.

### Retro
**Went well**
- **Planning caught three real problems before any code:** the devops→builder mail that would have been refused (D19), the "clean main" check that would have blocked every merge in a fresh project (D16 refinement), and the self-approval bypass carried over from cycle 7 (R0).
- **Isolating git config (D17)** let real-git tests run in parallel with no identity flags, and keeps the tests from depending on the user's `~/.gitconfig`.
- **Reusing the mail transition for merges** kept every task state change on one path. The mutation table shows that path is well covered.

**Went badly**
- **Weak error assertions came back.** N2 and N17 both survived because a *different* refusal happened to contain the asserted word. Rule 5 says "assert on what went wrong", but a short word like "review" or "approved" matches too many messages.
- **N17 was the dangerous kind of gap:** a test that passes while the code does the harmful thing (a merge into main), because the error arrives *after* the side effect.
- **Fixture changes reach old tests.** Rule 23 was applied to new tests only. D14 and D19 changed what three existing tests relied on.
- **Mutation found a design hole (N12), not just a missing test.** I had reasoned about the reviewer's detached checkout and forgotten an agent making its own branch.

### Changes for the next cycles
25. **Refusal tests also check "nothing happened".** Every test that expects a command to refuse also checks the side effect it guards (main's HEAD, the inbox, the task state). The error text alone can come from a later failure.
26. **Assert the distinguishing phrase**, not a single word that several refusals share ("review capability", not "review").
27. **Rule 23 covers existing tests too:** when a decision changes what a command needs (git, a capability, an allow_from), grep the existing tests for that command during planning and list the ones that change.

### Known limitations (backlog)
- qa's worktree isn't fast-forwarded to the integration branch after a merge (PLAN §5.4); qa has to pull it.
- Builds/tests after a merge are devops's job, by hand. `aw merge` doesn't run CI.
- `scripts/demo.sh` (the whole §5.7 workflow with scripted shell personas) isn't written yet. X8 covers the review/merge half.
- Persona copies made by `aw init` before this cycle lack the `review`/`qa`/`accept` capabilities. The refusal names the missing capability, but there is no `aw personas upgrade`.
- Carried over: heuristic idle detection, a watcher alert for tasks that stop moving, an opt-in real-`claude` E2E test.

## Cycle 9: TUI v1 (k9s style)

Scope is PLAN Phase 3, cut to what can be watched and driven with the code that exists. The TUI reads agents, tasks and mail, and drives agents (pane, prompt, attach, restart, kill).
**Moved to cycle 10:** compose and reply, task actions (`a` assign, `b` block), sort keys, number-key scopes, marking, skins, and the `:threads`/`:log`/`:groups`/`:nudges` views.

### Decisions made while planning (before any tests)
- **D20 Test the model, not the program.** `teatest` is in `x/exp` (pre-release) and not in the module cache. A Bubble Tea model is just `Update(msg)` and `View()`, so tests send key messages to the model and compare `View()` with golden files (`-update` rewrites them). The real program loop and terminal are covered by an E2E test in real tmux (rule 10). Goldens are rendered without colour, so colour is tested through each row's *style name* instead.
- **D21 Views never touch tmux, git or `.aw/` directly.** Everything goes through a `ui.Backend` interface: `Load` returns a snapshot, and there are actions for capture, prompt, kill, restart, attach, describe and open-message. The CLI provides the real backend on top of `project`; tests use a fake that records every call (rules 20 and 25).
- **D22 Attach always suspends the TUI** (`tea.ExecProcess`) and runs the same command as `aw attach`, including the nested `env -u TMUX` form inside tmux. The `display-popup` option is deferred: it needs an attached tmux client, which a headless test can't provide. `aw attach` and the TUI share one function that builds the argv, so they can't drift.
- **D23 Restart is kill then spawn**, because `Spawn` refuses a live session. Restart and kill both ask first in a centred dialog. **No** is the default, so `enter`, `n` and `esc` all cancel. Rule 25: the cancel tests check the fake recorded no call.
- **D24 Refresh on a tick** (`refresh_ms`, default 1000). The load runs as a `tea.Cmd`, off the UI goroutine. A load error is shown as a red flash, and the last good data stays on screen. Flash messages fade after 5s on the model's injected clock.
- **D25 The cursor follows the row, not its index.** Rows have a key (agent name, task ID, mailbox/message ID). After a refresh, or after a filter changes, the cursor goes back to the same key if it is still there. An agent that crashes and moves in the table keeps its selection.
- **D26 Reading mail in the TUI marks it read only in the human's own mailbox.** Opening a message in an agent's mailbox uses `Get`, not `Read`, so the human looking around doesn't change what the agent will see as unread.
- **D27 `:` commands replace the whole view stack** (k9s: a command opens a new top-level view). `enter` pushes, `esc` pops, and the root is never popped. `esc` with an active filter clears the filter first.

### Plan
Package `internal/ui`: the app (view stack, header, hints, crumbs, flash, command/filter/prompt input, confirm dialog, help) and one generic table view, configured per resource (agents, tasks, mail), plus a text view (pane, describe, message).
- **V1 Frame (golden):** the agents view at 100×20 with three agents. Header: project, `Team: 3 (1 busy)`, `Tasks: 2 (1 in review)`, human unread, `watcher: ok`; the agents view's key hints; box title `Agents(all)[3]`; crumbs `<agents>`. Same golden at watcher down (`watcher: down`).
- **V2 Row styles:** busy → `busy`, idle → `idle`, waiting → `waiting`, exited or hook error → `error`, stopped → `stopped`; unread > 0 adds bold. Tasks: changes-requested/qa-failed/blocked → `error`, in-review/in-qa → `waiting`, done states → `stopped`.
- **V3 Navigation:** `j`/`k`/arrows, `g`/`G`, clamped at both ends. D25: after a refresh that inserts a row above the cursor, the same agent is still selected. If the row is gone, the cursor clamps.
- **V4 Filter:** `/build` then enter shows only matching rows, with title `Agents(/build)[2]`. Matching is case-insensitive, and `!build` excludes. An invalid regex (`/[`) flashes an error naming the pattern and leaves the rows unchanged (rule 25). `esc` clears the filter; `esc` at the root with no filter does nothing.
- **V5 Commands:**
  - `:tasks`/`:t`, `:mail`/`:m`, `:m orchestrator` (title `Mail(orchestrator)[n]`), `:inbox`/`:i` (`Mail(human)`), `:agents build` (opens with the filter set).
  - `:nope` flashes `unknown command "nope"` and keeps the view (rule 26 phrase). `esc` cancels the prompt with no change. `:q` quits.
- **V6 Stack:** `enter` on an agent opens its pane, with crumbs `<agents> > <builder-1>`. `esc` goes back with the cursor still on builder-1. A `:` command from a pushed view resets the stack (D27).
- **V7 Pane view:** shows `Capture(agent, height)` and replaces it on each refresh. `f` stops following: refreshes then make no Capture calls (fake counts them), and the title shows it. The pane of a stopped agent shows the error text instead of crashing.
- **V8 Describe `d`:** agent → persona, model, workspace, capabilities, hook status, mail counts, tasks owned. Task → the same text as `aw task show`. Message → headers plus file path.
- **V9 Mail:** columns MAILBOX, FROM, SUBJECT, KIND, TASK, FLAGS, AGE; unread rows bold. `enter` opens the message. D26: in `human`, Open marks it read; in `orchestrator`, it doesn't (checked in the CLI backend test with the real store).
- **V10 Tasks:** columns ID, TITLE, STATE, OWNER, REVIEWER, BRANCH, AGE. `enter` describes the task; `o` opens the owner's pane (a task with no owner flashes an error and pushes nothing). On the agents view, `t` opens tasks filtered to that agent.
- **V11 Prompt `p`:** an input titled `prompt builder-1>`; `enter` calls `Prompt("builder-1", text)` and flashes `sent to builder-1`. `esc` or an empty line sends nothing (rule 25). A backend error flashes red with its message.
- **V12 Kill/restart (D23):** `ctrl-d` asks `Kill builder-1?`; `n`, `esc` and `enter` (default No) make no call; `y` calls Kill once and flashes. `r` does the same with Restart.
- **V13 Attach `s`:** asks the backend for builder-1's attach command and returns a non-nil command; the attach-finished message triggers a reload. A backend error (agent stopped) flashes the error and execs nothing.
- **V14 Refresh (D24):** the tick returns a load command; a load error flashes and keeps the old rows; a flash is gone 5s later.
- **V15 Size:** for every view at 60×12 and 100×20, no rendered line is wider than the terminal and the output never has more lines than the height. With 30 agents at height 12, the cursor row stays visible while moving down.
- **V16 Help `?`:** lists the current view's keys plus the global keys; `esc` closes it.
- **C1 CLI backend `Load`** (real store, board and config with a fake tmux): agent rows carry hook status, unread count, model and current task (the owner's open task). Mail is listed across all mailboxes. `WatcherUp` reflects the `aw-watcher` session.
- **C2 Backend actions:**
  - `Prompt` to a stopped agent is refused naming "not running".
  - `Kill` kills the session.
  - `Restart` kills and starts a new session, and also starts a stopped agent.
  - `Attach` argv equals what `aw attach` execs.
  - `Open` marks read only in `human`, per D26.
- **C3 `aw tui`** runs the model through `Deps.RunTUI` (a fake in tests). Outside a project it fails with the `aw init` hint and doesn't start the UI.
- **X9 (E2E, rule 10):** `aw tui` in a pane of a *separate* tmux server, against a project with two shell agents.
  1. The agents table appears.
  2. `:tasks` then enter shows the task view.
  3. `p` sends a line that shows up in the agent's real pane.
  4. `s` attaches: the TUI's pane shows the agent's shell. `C-b d` detaches back to the TUI, which redraws the table.
  5. `ctrl-d` then `n` leaves the agent running; `ctrl-d` then `y` kills it, and `aw who` shows it stopped.
- **Fixture notes (rule 23):**
  - Golden tests need a fixed clock and size.
  - lipgloss must render without colour (set explicitly, not left to TTY detection).
  - The C-tests' `Restart` of a worktree persona needs git, so they use `devops` (main checkout).
  - The default team names agents builder-1 and builder-2.
  - The E2E's second tmux server must be killed in cleanup, or the leak check fails.
- **Existing tests touched (rule 27):** `TestAttach` keeps passing through the shared argv function. Adding `Deps.RunTUI` doesn't change any existing Deps construction (nil field).
- **Mutation targets:**
  - the D25 key-following;
  - `!` exclusion;
  - the invalid-regex guard;
  - the confirm default;
  - the `y` key;
  - D26's human-only read;
  - follow-off skipping Capture;
  - the never-pop-root rule;
  - line truncation;
  - load-error keeping rows;
  - flash expiry;
  - status → style mapping.


### Red
- Stubs first:
  - the `ui` package with `Backend`, `Snapshot` and the row types;
  - an `App` whose `Update`/`View` do nothing;
  - zero-valued style functions;
  - the CLI `tuiBackend` with zero-valued methods;
  - `aw tui` returning "todo";
  - `Deps.RunTUI`.
- Bubble Tea v1.3.11 and Lip Gloss v1.1.0 added (PLAN §2).
- The CLI test `env` now builds its `Deps` in one helper (`e.deps`), so the backend tests can construct a backend the same way `aw` does.
- `go vet` clean. **20 tests failed:**
  - 15 UI tests, 4 CLI tests and X9.
- One CLI test **panicked** at first: it indexed an empty mail list. I added a `one(...)` helper that fails with a message instead.

### Green
- **The UI.**
  - One generic `tableView`: filter, cursor that follows the row key (D25), scrolling, column shrinking. It is configured by three declarative resources (agents, tasks, mail), each a column list, a row builder and key bindings.
  - One `textView` for pane, describe, message and help.
  - The App holds the stack, a single-line input with three modes (command, filter, prompt), the confirm dialog, and the flash.
  - Every backend call except `Attach` runs as a `tea.Cmd` (D24). `Attach` has to be synchronous, because `tea.ExecProcess` needs the `*exec.Cmd`.
- **The backend.**
  - `Load` assembles the snapshot from `Manager.Status`, hook status files, `Board.List` and `Store.List` for every mailbox.
  - `Kill`/`Restart` use a new `Manager.Stop`, which kills the session and clears the hook status, as `aw down` does.
  - `aw task show`'s printing moved to `showTask` so describe reuses it.
  - `aw attach`'s argv moved to `attachArgv` (D22).
- **Failures while getting to green:**
  1. `TestTasksView` appended T-3 to the fake *after* the snapshot was loaded, so the view never saw it. The fake behaves like the real thing (rule 20); the test forgot the refresh.
  2. `TestTUIBackendLoad` expected 1 unread mail for builder-1, but assigning two tasks mails the owner twice (K8, cycle 7). This is the same class as cycle 7's fixture guesses: a side effect of a setup command that I wrote myself.
  3. `TestStackAndPane` expected one capture after resuming follow plus one refresh. Resuming fetches at once, which is the right behaviour, so the test was corrected. The plan only fixed "paused ⇒ no captures".
- X9 passed on its first green run.
- **Rule 24 diff reread** found unplanned additions.
  - Removed: the `:q!` and `:a` aliases, and the `home`/`end` keys.
  - Kept, with tests added:
    - j/k/g/G scrolling in text views (they're in the hints);
    - `?` inside help doesn't stack another help;
    - opening a message reloads, so D26's read flag shows up at once.
  - Also unplanned: a stale-hook-status rule in `Load`. It was removed to keep `aw who` and the TUI consistent.

### Refactor and mutation check
- Renamed the views' key handler, dropped an unused describe parameter and an unused style.
- Coverage left two gaps worth closing. One was the ANSI reset on truncated coloured pane lines, now tested (`TestPaneColoursAreClosed`). The other was the nested-attach argv (M20 below).
- Mutation (rule 16), 25 mutants run by script:

| # | mutant | result |
|---|---|---|
| M1 | cursor follows index, not key (D25) | caught |
| M2 | `!` doesn't exclude | caught |
| M3 | invalid regex accepted | caught |
| M4, M5 | `enter` confirms / `y` ignored | caught |
| M6, M6b | D26 always / never marks read | caught |
| M7 | paused pane still captures | caught |
| M8 | `esc` pops the root | caught |
| M9 | box lines not padded | **survived the targeted run** (`TestSizes` only checks max width). The golden test catches it; it was a test-selection slip in the mutation script, not a gap. |
| M10 | load error replaces the rows | caught |
| M11 | flash never fades | caught |
| M12 | orphan not shown as error | caught |
| M13 | empty prompt sent | caught |
| M14 | attach error still does something | caught |
| M15 | `:` pushes instead of resetting (D27) | caught |
| M16 | restart without stop | caught |
| M17 | stop keeps hook status | caught |
| M18 | a closed task counts as current | caught |
| M19 | mail oldest first | caught |
| M20 | no `env -u TMUX` inside tmux | **survived, including the E2E.** tmux only refuses a nested attach when the client's terminal is a pane of the *same* server, and X9 runs the TUI on its own server, so X9 can't see this branch. Added a unit assertion that `aw attach` and the backend both use the nested argv when `TMUX` is set. |
| M21–M24 | watcher flag, `t` filter, per-agent unread, no-owner check | caught |

Totals: 158 top-level tests pass (`-race`). X9 included, the E2E tests are stable over 3 runs, and no tmux servers leaked. `internal/ui` has no function under 60% coverage; the gaps are the real-program paths (the auto-refresh tick, the default `tea.Program`) that only X9 exercises.

### Retro
**Went well**
- **Testing the model directly (D20)** made the 16 UI tests run in about 30ms with no terminal. The golden file doubles as a design review: I read it before accepting it, and it looks like the PLAN §7.1 mock.
- **The backend boundary (D21)** kept the UI free of tmux, git and files. The CLI tests drive the backend against the real store and board with a fake tmux. X9 passed the first time it ran against real tmux.
- **Rule 25 fit the TUI naturally.** Every cancel path (three cancel keys × two dialogs, `esc` on prompt, empty prompt, invalid filter, attach error) checks the fake's call log, and mutants M4, M5, M13 and M14 were all caught.

**Went badly**
- **Fixture side effects again.** Two of the three green failures came from setup actions whose effects I didn't think through: a fake changed without the refresh the real thing needs, and assign mails I wrote myself in cycle 7. Rule 23 lists *names and requirements*, but not *what the setup commands do*.
- **An E2E test can be blind to environment-dependent branches (M20).** I assumed X9 covered the nested attach because the TUI runs inside tmux. It doesn't, because the check depends on *which* server the terminal belongs to.
- **A red test panicked.** It indexed a slice instead of asserting its length.

### Changes for the next cycles
28. **Fixture notes include what setup commands do**, not just what they need: mails sent, timestamps bumped, states moved. When a test changes a fake's data, it triggers the refresh the real system would need.
29. **List each environment-dependent branch** (env vars such as `TMUX`, TTY or no TTY, which server or user) **with the test that covers it.** An E2E test running in a different environment doesn't count.
30. **Red-phase helpers assert before indexing** (`one(...)`, not `xs[0]`), so every red failure is an assertion with a message, never a panic.

### Known limitations (backlog)
- **Cycle 10 (TUI v1 completion):**
  - compose (`m`) and reply (`R`) as a modal form;
  - task actions (`a` assign, `b` block/unblock, `D` branch diff);
  - `:` completion (tab);
  - pane search and wrap.
- **TUI v2 (PLAN 3b):**
  - sort keys, number-key scopes, marking (`space`), skins and `[ui]` config (`refresh_ms`, favourites);
  - the `:threads`/`:log`/`:groups`/`:nudges`/`:personas`/`:team` views;
  - flashing rows that changed;
  - RESTARTS/AGE columns from the watcher state;
  - writes violations in the header.
- `display-popup` attach inside tmux (D22).
- Carried over:
  - qa worktree fast-forward after merges;
  - CI after merge;
  - `scripts/demo.sh`;
  - `aw personas upgrade`;
  - heuristic idle detection;
  - a watcher alert for tasks that stop moving;
  - an opt-in real-`claude` E2E test;
  - a control socket.

## Cycle 10: persona harness preferences (harness list, pi, MCP servers, tools)

Scope is `docs/specs/persona-harness-preferences.md` (product-owner, decided by the human as D1–D3), acceptance criteria 1–14. The pi adapter and R6–R8 landed first, in `cda10e4`.
**Moved to cycle 11:** the TUI completion work planned at the end of cycle 9 (compose/reply, task actions, `:` completion, pane search).

### Decisions made while planning (before any tests)
- **D28 Harnesses are resolved at start time, by the agent manager.** An entry is usable when its runtime is known *and* its program is found on the PATH the session will get (aw's own directory first, then `$PATH`). The program is the adapter's default (`claude`, `pi`, `bash`). The lookup is a `Manager.LookPath` field so unit tests don't depend on what this machine has installed; the default is tested on a real temp dir (rule 29).
- **D29 `aw.toml` `model`/`cmd` only apply to a single-entry persona.** A model ID or program for one harness is wrong for the others, so an `[[agent]]` `model` or `cmd` on a persona with more than one harness is refused at load, naming the agent and the key. With `cmd` set, the program check is skipped: `cmd` is a shell string the human owns (G6 uses `bash --norc --noprofile`).
- **D30 The fallback mail is sent by whoever starts the agent.** `aw up`, the TUI restart and the watcher's crash restart all go through `Spawn`, which calls `Manager.Notify` once after a session started on a fallback entry, and never when the start fails. The CLI wires `Notify` to a `status` mail from `watcher` to `human`, the same as the crash-loop mail.
- **D31 `aw who` and the TUI show what was actually started.** `Spawn` records the effective harness (runtime, model, fallback and the skipped entries, MCP and tools) in `state/<agent>.harness.json`. A running or exited agent shows that record. A stopped agent shows what would start now.
- **D32 Tools.** The names are `read`, `edit`, `write`, `bash`, `web` and `notebook`. `read` means every read-only file tool (claude-code `Read,Glob,Grep`; pi `read,grep,find,ls`).
  - claude-code `allow` uses `--tools`, **not** `--allowedTools` as the spec says. `--allowedTools` only skips permission prompts and doesn't remove anything; `--tools` limits the built-in tools.
  - `deny` uses `--disallowedTools` (claude-code) and `--exclude-tools` (pi).
  - An unknown name is an error. So is *allowing* a tool the harness doesn't have (pi has no `web` or `notebook`). *Denying* a tool the harness doesn't have is already true, so it adds nothing. This is how `readonly` (deny edit, write, notebook) keeps working on pi. It changes the spec's AC 10 for pi, where `deny: [web]` adds no flag.
- **D33 MCP.** `.aw/mcp.json` has the shape `{"mcpServers": {...}}`, the same as Claude Code's and pi's own files, so an entry can be pasted across.
  - claude-code: `--mcp-config <state>/<agent>.mcp.json --strict-mcp-config`, for `[]` too.
  - pi: `--no-mcp` for `[]`. For a non-empty list it uses `--agent-dir <state>/<agent>.pi/` (D2), holding `mcp.json` plus a **symlink** to the user's pi `models.json` (`$PI_CODING_AGENT_DIR`, else `~/.pi/agent`). A link, not a copy, because that file holds provider API keys.
  - `shell` accepts only `[]` or no key.
- **D34 `aw up` keeps going.** One agent failing to start doesn't stop the rest. `Up` returns every error joined together, and `aw up` prints what started and then fails (AC 9).

### Plan
- **H1 Persona parse:**
  - `harnesses:` parses in order.
  - The legacy `runtime`/`model` pair becomes a one-entry list (runtime defaults to claude-code), so `Runtime`/`Model` are still the first entry.
  - `harnesses` with `runtime` or `model` fails naming both keys.
  - An empty list, or an entry without a runtime, fails.
- **H2 Persona parse:** `mcp` absent vs `[]` vs `[honcho]` stay distinct. `tools.allow`/`tools.deny` parse.
- **H3 Config (D29):** `[[agent]] model` or `cmd` on a two-entry persona fails naming the agent and the key. The existing single-entry override tests pass unchanged.
- **H4 (AC 1):** with both programs on PATH, the first entry's runtime and model start.
- **H5 (AC 2, D30, D31):**
  - With pi missing, claude-code `claude-sonnet-5-5` starts. The record shows fallback with `pi: "pi" not found on PATH`.
  - `Notify` is called exactly once per start: once more after a dead-session restart, and never without a fallback.
- **H6 (AC 3):** with nothing usable (`gpt-cli` unknown, `pi` missing), no session is created. The error names both entries and their reasons, and `Notify` isn't called (rule 25).
- **H7 (D29):** with `cmd` set, the program check is skipped.
- **H8 (rule 29):** the default `LookPath` finds a program in aw's directory that isn't on `$PATH`, and fails on a name found nowhere.
- **S1 (AC 8):**
  - claude-code `[honcho]` gives `--mcp-config <state>/<agent>.mcp.json --strict-mcp-config`, and the file holds only honcho.
  - `[]` writes an empty `mcpServers` and still passes strict.
  - With the key absent there are no MCP flags and no file.
- **S2 (AC 9):**
  - `[nope]` stops the agent with an error naming `nope` and creates no session.
  - `Up` still starts the others and returns the error.
  - With no `.aw/mcp.json`, the error names the server and the file.
- **S3 (D33):**
  - pi `[]` gives `--no-mcp`.
  - pi `[honcho]` gives `--agent-dir <state>/<agent>.pi`, with an `mcp.json` holding only honcho and `models.json` as a symlink to the pi home's file.
  - Absent gives neither.
- **S4:** shell with a non-empty `mcp` fails naming the runtime.
- **T1 (AC 10):** claude-code `deny: [web]` adds `WebFetch,WebSearch` to `--disallowedTools`. pi `deny: [bash]` gives `--exclude-tools bash`; `deny: [web]` adds nothing (D32).
- **T2 (AC 11):** `readonly` plus `deny: [bash]` denies Edit, Write, NotebookEdit and Bash on claude-code, and edit, write and bash on pi.
- **T3:** `allow: [read, bash]` gives claude-code `--tools Read,Glob,Grep,Bash` and pi `--tools read,grep,find,ls,bash`.
- **T4 (AC 12):**
  - `telnet` fails on both adapters naming the tool and the runtime.
  - `allow: [web]` on pi fails naming web and pi.
  - Through `Spawn`, no session is created.
- **T5 (AC 14, R5 pattern):** through a real `sh`, hostile model, prompt path and state paths come out unchanged as arguments, for pi (including `--agent-dir`) and for claude-code with the MCP and tool flags.
- **R9 (AC 7, needs node; skips without it, rule 29):**
  - node loads the generated extension with a fake `pi` and registers all five events.
  - Firing `agent_start` runs the aw binary with `status busy` (a recording script).
  - With a hostile aw path, the injected code doesn't run.
- **D1 `aw who` (AC 13):**
  - New columns RUNTIME, MODEL, MCP, TOOLS. A fallback shows as `claude-code (fallback)`. MCP shows `default`, `none` or the list; TOOLS shows `default`, or `allow …`/`deny …`.
  - JSON adds `runtime`, `model`, `fallback`, `skipped`, `mcp` and `tools`.
  - A running agent shows its record. A stopped agent shows what would start.
- **D2 TUI (AC 13):** the agents table gains RUNTIME (golden updated), and describe shows Runtime (with fallback and skipped), Model, MCP and Tools.
- **C4 `aw up` (D34):** with one broken agent, `started:` lists the others and the command fails naming the agent and the server.
- **C5 Notify wiring (D30):** `aw up` of a falling-back agent leaves exactly one `status` mail from watcher in the human's inbox, naming the agent and `pi`.
- **C6 (rule 29):** the pi home is `$PI_CODING_AGENT_DIR` when set, else `$HOME/.pi/agent`.
- **X10 (AC 6, opt-in `AW_E2E_PI=1`, needs pi and a reachable model):** a pi agent under `aw up` in real tmux shows `idle` in `aw who`. `aw prompt` makes it `busy`, then `idle` once it settles.
- **Fixture notes (rules 23 and 28):**
  - The built-in personas use the legacy form, so the H/S/T tests write their own persona files.
  - `Spawn` of a `main` workspace needs only the root dir; `devops`-style personas avoid git.
  - `Notify` is nil in the existing tests, which must keep working.
  - `aw up` in C5 starts the watcher unless `--no-watch` is passed, so the test passes it.
  - The fake LookPath has to cover `bash` for shell agents.
- **Existing tests touched (rule 27):**
  - `TestFrameGolden` (new column).
  - `aw who` tests that count words (`running` ×3 still holds).
  - `TestUpAndDown` (Up's error contract changes, not its success path).
  - `TestCommandSurvivesShell` stays unchanged (AC 4).
  - The cycle 9 R6 readonly assertion (`--exclude-tools edit,write`) must survive the move to D32.
- **Environment-dependent branches (rule 29):**
  - LookPath default → H8.
  - `PI_CODING_AGENT_DIR` set or unset → C6.
  - node installed → R9 (it skips without node, and that is said in the test).
  - A real pi and model → X10 (opt-in).
- **Mutation targets:**
  - order of entries;
  - Notify only on fallback, and only after success;
  - the both-forms error;
  - `--strict-mcp-config`;
  - `[]` vs absent;
  - an unknown server stops the agent;
  - `Up` continues;
  - the readonly merge;
  - deny-missing is a no-op and allow-missing errors;
  - the extension's string quoting;
  - symlink vs copy;
  - a running agent reads its record;
  - the D29 refusal.

### Red
- **Stubs first:**
  - persona `Harness`/`Tools` types and fields;
  - `runtime.Spec` MCP/Allow/Deny/PiHome, `Launch.Links`, `Adapter.Program()` returning "", and an `EffectiveDeny` returning nil;
  - `agent.Skip`/`Effective` with `Resolve`/`Effective`/`lookPath` returning zero values;
  - `Manager.LookPath`/`Notify`/`PiHome`, `Deps.LookPath`, `ui.AgentRow.Runtime`.
- `go vet` clean. **25 tests failed:** 7 runtime, 11 agent, 1 persona, 1 config, 5 CLI/TUI, plus the golden test. **No panics** (rule 30).
- **Two new tests passed at red, both understood:**
  - H2: yaml already keeps an absent `mcp` and `mcp: []` apart through the `*[]string` field.
  - R9: the extension shipped with the pi adapter in `cda10e4`. Mutant M12 proves R9 can fail.
- X10 skips unless `AW_E2E_PI=1`.

### Green
- **persona:** `harnesses()` turns the legacy pair into a one-entry list, so `Runtime`/`Model` always name the first entry. Both forms, an empty list, or an entry with no runtime are errors.
- **config:** the D29 refusal.
- **runtime:**
  - one `toolFlags` maps the neutral names through each adapter's table. Unknown names and allowing a missing tool are errors; denying a missing tool is a no-op.
  - `EffectiveDeny` merges `readonly`.
  - claude-code writes `<agent>.mcp.json` with `--strict-mcp-config`.
  - pi gets `--no-mcp`, or `--agent-dir` holding `mcp.json` plus a `models.json` link.
  - shell refuses MCP servers and `allow`.
- **agent:**
  - `resolve` walks the list in order, with the D29 cmd rule. `mcpServers` picks from `.aw/mcp.json`.
  - `prepare` writes the files, makes the links (replacing an old one on restart) and the D31 record.
  - `Spawn` calls `Notify` only after the session started on a fallback.
  - `Up` collects errors (D34). The default `lookPath` searches aw's dir, then `$PATH`.
- **cli:**
  - `load` wires `LookPath`, `PiHome` and a `Notify` that sends the watcher's `status` mail.
  - `aw who` gains RUNTIME, MODEL, MCP and TOOLS columns plus JSON fields.
  - The TUI agents table gains RUNTIME, and describe shows the whole harness.
- **Failures while getting to green:**
  1. **G6 (cycle 5) set `persona.Runtime = "shell"` on the parsed struct.** `Harnesses` is now what starts, so it launched claude-code with `cmd = bash`. This is a rule 27 miss: I grepped the tests for *commands* whose needs changed, not for fixtures that *write a field* whose meaning changed. Fixed the fixture to set `Harnesses`.
  2. **Four of my own new tests had wrong expectations.** I wrote each from my memory of a helper's output, not from the helper itself:
     - S1 compared raw JSON bytes that `MarshalIndent` re-indents;
     - T5 split `printf` output on newlines while the hostile paths contained newlines (now NUL-separated);
     - H7 expected an unquoted `PATH=/bin` where `ShellQuote` always quotes;
     - D2 ran plain `aw up` in a project that, by D34, now fails because it includes a broken agent.
  3. **X10 passed, then failed when I tightened it.** The final check had used a bare `"39"`, so I made it `"\n39"`, but pi indents its output. It now matches a line that holds only 39. I confirmed it in the logged pane: the model's whole 1–40 answer, then idle.
- **X10 on real pi and vLLM** (`qwen3.8-27b`) reported idle → busy → idle on two runs in a row, taking about 3s each.
- **Rule 24 diff reread found six unplanned behaviours.** Five are kept, each with a new assertion:
  - `aw who` shows RUNTIME `none` for an agent with no usable harness;
  - TUI describe shows `Runtime: none (<reasons>)`;
  - a failed fallback notice is an error but the session stays up (`TestNotifyFailure`);
  - shell refuses `allow`;
  - a running agent without a record (started by an older aw) is resolved fresh.
  
  Backlog: orphan rows show MCP/TOOLS as `default`.

### Refactor and mutation check
- Removed the `readonlyDenied`/`piReadonlyExcluded` constants: `readonly` goes through `EffectiveDeny` like any deny.
- Mutation (rule 16), 19 mutants. Three were first written as `if false`, which left a variable unused, so they didn't compile. They were rewritten as changed comparisons.

| # | mutant | result |
|---|---|---|
| M1 | fallback never flagged | caught |
| M2 | notify without a fallback | caught (and the empty `Skipped[0]` would panic) |
| M3 | notify even when the session fails to start | **not caught.** The plan named this target ("only after success") but no case for a failing start. Added `TestNoNoticeWhenStartFails` (a tmux whose `NewSession` fails); now caught. |
| M4 | both forms accepted | caught |
| M5 | no `--strict-mcp-config` | caught |
| M6 | pi `[]` same as absent | caught |
| M7 | unknown server ignored | caught |
| M8 | `Up` stops at the first error | caught |
| M9 | readonly not merged | caught |
| M10 | denying a missing tool errors | caught |
| M11 | allowing a missing tool accepted | caught |
| M12 | extension path unquoted | caught by R8 and R9 (node) |
| M13 | models.json copied, not linked | caught |
| M14 | a running agent ignores its record | caught |
| M15 | D29 refusal removed | caught |
| M16 | entries tried in reverse | caught |
| M17 | aw's dir not searched | caught |
| M18 | `PI_CODING_AGENT_DIR` ignored | caught |
| M19 | fallback hidden in who/TUI | caught |

- **Totals:** 189 top-level tests pass (`-race`), plus X10, which is opt-in and passed twice on real pi.
- The E2E tests were stable over 3 runs, and no tmux servers leaked.
- **Environment-dependent branches (rule 29):** each is covered as planned (H8, C6, R9, X10). R9 runs here because node 22 is installed.

### Retro
**Went well**
- **Checking the real tools while planning paid off.** Reading `claude --help` and pi's docs before writing tests found that the spec's `--allowedTools` wouldn't restrict anything, and that pi has no web or notebook tool. Both became decisions (D32) instead of green-phase surprises.
- **The real pi test was cheap to add and passed on its first honest run.** The generated extension's event names are right on pi 1.7.0, which a unit test alone couldn't show.
- **The mutation table found the one planned target without a case (M3)** before it could ship.

**Went badly**
- **Rule 27 again, from a new direction (G6).** The change didn't alter what a command needs; it made `persona.Runtime` a derived field. The one test that wrote it went unnoticed until green.
- **Four expectation bugs in my own new tests.** All four came from guessing what a helper outputs (`MarshalIndent`, `ShellQuote`, printf separators) or forgetting a decision made in the same cycle (D34).
- **A mutation target without a named case (M3)**, and three mutants that didn't compile.

### Changes for the next cycles
31. **When a field's meaning changes** (it becomes derived, defaulted or ignored), grep the tests for *writes* to it during planning and list them under rule 27.
32. **Expectations of exact output come from the code that makes it.** Read the helper (quoting, JSON encoding, separators) before writing the string. Hostile test data that contains newlines is never split on newlines.
33. **Every mutation target names the test case that kills it**, in the plan. Mutants change a comparison or a value, never `if false`, so they keep compiling.

### Known limitations (backlog)
- **Cycle 11:** the TUI completion work moved from cycle 10 (compose/reply, task actions, `:` completion, pane search).
- **Harnesses:**
  - Orphan rows in `aw who` show MCP/TOOLS as `default`.
  - pi in `--agent-dir` mode doesn't load the user's `settings.json`, packages or `auth.json`. Only `models.json` is linked, which is enough for vLLM.
  - pi with `--approve` also trusts a project's `.pi/mcp.json`, which can add servers beyond the persona's list.
  - Fallback is only "program not installed", not model health (out of scope in the spec).
  - `aw who` re-resolves stopped agents on every call, which means a PATH lookup per entry.
- **Coxswain team:** update `builder.md`/`qa.md` to `harnesses`, define `honcho` in `.aw/mcp.json` before giving every Claude persona `mcp: [honcho]` (D3), then `aw down` and `aw up`.
- Carried over from cycle 9: TUI v2, `display-popup` attach, the qa fast-forward, CI after merge, `scripts/demo.sh`, `aw personas upgrade`, heuristic idle detection, the stuck-task alert, and a control socket.

## Cycle 11: TUI v1 completion (compose, reply, task actions, completion, pane search)

Scope is the cycle 9 backlog that cycle 10 moved here.
**Not in scope:** TUI v2 (sort keys, number-key scopes, marking, skins, the `:threads`/`:log` views), and highlighting search matches.

### Decisions made while planning (before any tests)
- **D35 Compose is a form in the TUI, not `$EDITOR`.** A form can be driven and checked in the model like everything else (D20), and an editor would need a temp file plus `ExecProcess` round trip for a one-paragraph message.
  - Fields: To, Subject, Kind, Task, and a multi-line Body.
  - `tab`/`shift+tab` move between fields. `enter` moves on, except in Body, where it starts a new line.
  - `ctrl+s` sends. `esc` discards.
  - A send runs as a command (D24). On an error, the form **stays open with its contents** and the error flashes. Only a successful send closes it.
  - Addressing, kinds and policy are the store's, exactly as for `aw mail send`: the UI checks nothing but an empty To.
- **D36 Reply (`R`) only from the human's own mailbox.** The store sends a reply *from the mailbox that holds the message*, so replying in an agent's mailbox would send as that agent. Elsewhere `R` flashes `reply only from your own mailbox (human)` and calls nothing. The CLI backend refuses it too (defence in depth). The reply form shows To and Subject fixed, and edits Kind and Body.
- **D37 Task actions go through the same code as the CLI, as `human`:**
  - `a` assign: a one-line prompt `assign T-1 to>` taking `owner [reviewer]`. It shares one function with `aw task assign`, so the owner is mailed.
  - `b`: on a blocked task it unblocks at once (the action reverses itself, so it needs no confirmation). Otherwise it prompts `block T-1 because>`; enter blocks, even with an empty reason, and `esc` cancels.
  - `D` opens the branch diff (`git diff <integration>...<branch>`, branch passed as `refs/heads/…`) in a text view. A task with no branch shows the error in the view.
  - `m` composes: on agents, To is the agent; on tasks, To is the owner and Task is the ID; on mail, the form is blank.
- **D38 Tab completion in `:`.**
  - Command names complete from `agents`, `tasks`, `mail`, `inbox` and `quit`. After `mail `, mailbox names complete (human plus the agents).
  - One match completes it. Several complete to their longest common prefix and flash the candidates. None does nothing.
- **D39 Search and wrap in text views.**
  - `/` searches the text view (a literal, case-insensitive match on the text with ANSI codes stripped). It jumps to the first matching line from the top of the screen down; `n`/`N` go to the next and previous with wrap-around.
  - Searching pauses a following pane, or the next capture would scroll it away.
  - No match flashes `no match for "x"` and doesn't move.
  - `w` toggles wrapping long lines. Search and scrolling work on the lines as displayed.
- **D40 One generic one-line prompt.** The agent prompt (`p`), assign and block share one prompt with a label, a run function and an "empty allowed" flag. This replaces the cycle 9 `promptTo` field.

### Plan
- **F1 Compose (D35):**
  - On the agents view, `m` opens the form with `To: builder-1`. Typing a subject, `tab` to Body, and two lines with `enter` between them, then `ctrl+s`, makes one `Send` with exactly those fields. The form closes and `sent to builder-1` flashes.
  - On the tasks view, `m` prefills `To` with the owner and `Task` with the ID.
- **F2 Compose cancel and errors (rule 25):**
  - `esc` after typing calls nothing.
  - An empty To flashes `to: needs a recipient` and calls nothing.
  - A backend error flashes and the form stays open with what was typed. A second `ctrl+s` sends again.
  - `tab`/`shift+tab` wrap around the fields.
- **F3 Reply (D36):**
  - `R` on a human mail row opens a form showing `To: reviewer` and `Re: Question about T-1`. `ctrl+s` calls `Reply("human", "m2", kind, body)`.
  - `R` on a mail row in another mailbox flashes the D36 phrase and calls nothing.
  - `R` in an open human message works too.
- **F4 Assign (D37):**
  - `a` on T-1 then `builder-2 reviewer` and enter calls `Assign("T-1", "builder-2", "reviewer")` and flashes.
  - `esc` or empty calls nothing.
  - A backend error flashes red.
- **F5 Block (D37):**
  - `b` on an in-progress task then `waiting on API` and enter calls `Block("T-1", "waiting on API")`. An empty reason still blocks; `esc` calls nothing.
  - `b` on a blocked task calls `Unblock` with no prompt.
- **F6 Diff (D37):** `D` pushes `Diff(T-1)` with the text from `Diff`. The crumb is `diff`, and the view scrolls like describe.
- **F7 Completion (D38):**
  - `:ma` + tab gives `mail`.
  - `:mail rev` + tab gives `mail reviewer`.
  - `:mail b` + tab gives `mail builder-`, and both builders flash.
  - `:zz` + tab changes nothing.
  - Tab in filter mode inserts nothing.
- **F8 Search (D39):**
  - In describe, `/` + `needle` + enter moves the view so the matching line is the top line.
  - `n` goes to the next match, wrapping to the first. `N` goes back.
  - No match flashes `no match for "zzz"` and keeps the offset.
  - In a following pane, a search pauses it, and the title shows `paused`.
  - The match ignores ANSI codes and case.
- **F9 Wrap (D39):** `w` wraps a 150-cell line in an 80-wide view onto several body lines, with no line wider than the view. `w` again clips it back. `G` reaches the last wrapped line.
- **F10 Prompt refactor (D40):** the cycle 9 `TestPrompt` passes unchanged, and the prompt label still reads `prompt builder-1>`.
- **F11 Help** lists the new keys per view (`m`, `R`, `a`, `b`, `D`, `/`, `n`, `w`).
- **C7 CLI backend, with the real store and board:**
  - `Send` as human delivers to builder-1 with the subject, kind and task. An unknown recipient is an error naming it.
  - `Reply` from human threads to the original sender. `Reply` in another mailbox is refused naming `human`, with nothing sent (rule 25).
- **C8 CLI backend:**
  - `Assign` sets the owner and mails them, the same as `aw task assign` (it's one shared function).
  - `Block` with a note, then `Unblock`, returns the task to where it was.
  - With git (`gitProject`), `Diff` of a task branch shows the builder's file. A task with no branch is an error naming the task.
- **X11 (E2E in real tmux, rule 10):** in `aw tui`, `m` on an agent, type a subject, `tab`, type a body, `ctrl+s`. Then `aw mail inbox` as that agent shows the subject. This checks that `tab` and `ctrl+s` really reach the program through a terminal; flow control could otherwise swallow `ctrl+s`.
- **Fixture notes (rules 23 and 28):**
  - The fixture's human mail is `m2` from reviewer; `m1` is in reviewer's mailbox.
  - T-1 is in-progress with owner builder-1; T-2 is in-review.
  - The CLI `Assign` mails the owner (one unread more).
  - `Block` records `BlockedFrom`.
  - The diff test needs `toReview` (from workflow_test), which commits `feature.go` on the task branch.
  - The harness sends a space as a rune, which `typing` accepts.
- **Existing tests touched (rules 27 and 31):**
  - `TestFrameGolden`: agents gains an `m` hint, so the golden changes. It gets reviewed.
  - `TestPrompt` (D40).
  - `TestFilter`: `/` on a text view did nothing before and now searches. Checked: no existing test presses `/` on a text view.
  - `TestHelp` lists keys.
- **Environment-dependent branches (rule 29):** only `ctrl+s`/`tab` through a real terminal (X11).
- **Mutation targets, each with the test that kills it (rule 33):**

  | mutant | killed by |
  |---|---|
  | error closes the form | F2 |
  | `esc` sends | F2 |
  | empty To sent | F2 |
  | `enter` in Body moves the field | F1 |
  | reply allowed in another mailbox (UI) | F3 |
  | reply allowed in another mailbox (backend) | C7 |
  | `b` on blocked prompts instead of unblocking | F5 |
  | block with an empty reason refused | F5 |
  | assign with an empty line calls the backend | F4 |
  | completion with several matches picks the first | F7 |
  | search doesn't pause the pane | F8 |
  | `n` doesn't wrap | F8 |
  | no-match moves the view | F8 |
  | wrap produces over-wide lines | F9 |
  | Diff without `refs/heads/` | C8 (a branch named like an option) |

### Red
- **Stubs first:** seven new `Backend` methods (`Send`, `Reply`, `Assign`, `Block`, `Unblock`, `Diff`) and `ui.Outgoing`, with zero-valued CLI backend methods and recording fake methods.
- **13 tests failed:**
  - 10 UI tests (F1–F9, F11);
  - 3 CLI backend tests (C7, C8, and the C8 diff with git);
  - X11, whose TUI never showed the form.
- No panics. The CLI tests got their own `onlyMsg` helper, which asserts before indexing (rule 30).
- **Plan change before green:** C8's "branch named like an option" case was dropped. The diff argument is `<base>...<branch>`, so it starts with the base and can't be read as an option whatever the branch is called. `refs/heads/` stays, so a tag or SHA can't stand in for a branch.
- **Added during red:** F4 also checks `a b c` (more than owner and reviewer), which flashes `usage: <owner> [reviewer]` and calls nothing.

### Green
- **`form.go`:** one form type with fixed and multi-line fields, the compose and reply builders, and the D36 `reply` check. A send runs as a command, and only a successful `formMsg` closes the form.
- **`app.go`:**
  - two new modes, `searching` and `composing`;
  - the D40 `prompt` (label, empty allowed, run) replaces `promptTo`;
  - `act` wraps an action as a command;
  - tab completion (D38);
  - `overlay` is shared by the confirm dialog and the form.
- **`table.go`:** `m` on agents, tasks and mail; `a`, `b` and `D` on tasks; `R` on mail. `p` moved onto the generic prompt, and `TestPrompt` passed unchanged (F10).
- **`text.go`:** search, `n`/`N` with wrap-around, `w` wrapping (`ansi.Hardwrap`). Scrolling and search work on the lines as displayed. Also the diff view, and `R` in an open message.
- **CLI:**
  - `assignTask` was extracted from `aw task assign` and is shared with the TUI.
  - `Send`/`Reply` go to the store as `human`, and `Reply` refuses other mailboxes.
  - `Block`/`Unblock` go to the board. `Diff` uses a new `workspace.Diff`.
- **Failures while getting to green:**
  1. **Reply focus.** The form focused the first empty field (Kind), but replying means typing a body. Forms now have a `start` field, and reply starts on Body.
  2. **`TestWrap` counted every `x` on the screen**, and the new `Next match` hint has one. That's rule 32 again: an exact count over output whose other parts I hadn't read. It now counts `#`, which only the message uses.
  3. **The golden test failed as expected** (`<m> Mail` in the agents hints). I reviewed the new golden before accepting it.
- **X11 passed first time.** `tab` and `ctrl+s` reach the program through a real tmux pane, because bubbletea's raw mode turns off flow control.
- **Rule 24 diff reread:**
  - Kept, with assertions added: completion after the `:m` alias; `R` in an open message whose mail is gone flashes `message human/m2 is gone`.
  - Kept, with no assertion possible: keys are ignored while a send runs, so a second `ctrl+s` can't double-send. The test harness runs commands synchronously, so that state is never visible to a model test; this is listed as untested. There's also an unreachable `nil`-form guard on `formMsg`.
  - A display choice: a long body in the form shows its last lines, where the typing is.

### Refactor and mutation check
- **`overlay`:** the confirm dialog's centring moved into `overlay`, which the form uses too.
- **Mutation (rule 16):** every planned target had a named test (rule 33). 16 mutants; three first runs were invalid:
  - M1: unreachable code, which `go vet` rejects;
  - M7 and M8: their patterns no longer matched after gofmt reindented the bindings;
  - M7 again: replacing `task.Blocked` left the import unused.
  
  All three were rewritten as changed comparisons or values.

| # | mutant | killed by |
|---|---|---|
| M1 | a send error closes the form | F2 |
| M2 | `esc` sends | F2 |
| M3 | empty To sent | F2 |
| M4 | `enter` in Body moves the field | F1, X11 |
| M5 | reply in another mailbox (UI) | F3 |
| M6 | reply in another mailbox (backend) | C7 |
| M7 | `b` on a blocked task prompts | F5 |
| M8 | block with an empty reason refused | F5 |
| M9 | an empty prompt runs | F4 |
| M10 | completion picks the first of several | F7 |
| M11 | search doesn't pause the pane | F8 |
| M12 | `n` doesn't wrap | F8 |
| M13 | no match moves the view | F8 |
| M14 | wrap wider than the view | F9 |
| M15 | assign doesn't mail the owner | C8 (and four older tests) |
| M16 | diff ignores the branch | C8 |

- **Totals:** 203 top-level tests pass (`-race`), and X10 is still opt-in.
- The E2E tests were stable over 3 runs, and no tmux servers leaked.

### Retro
**Went well**
- **Rule 33 worked.** Every mutation target named its test in the plan, and every planned mutant was killed by the test the plan named. There was no repeat of cycle 10's M3.
- **Rules 31 and 27 found nothing to fix, because planning looked:** `/` on a text view was checked before it was taken over, and the `TestPrompt` refactor was listed.
- **One shared function per action:** `assignTask`, like `attachArgv` in cycle 9, keeps the TUI and the CLI from drifting. Mutant M15 was caught by the CLI's old tests as well as the new one.

**Went badly**
- **Rule 32 slipped once (`TestWrap`).** I counted a character across the whole screen without checking what else the screen shows. The rule covers helpers' output, and the header is output too.
- **A planned case was wrong (C8's hostile branch).** I wrote it from a general worry about option injection without working out how the argument is actually built. Red caught it before any code was written for it.
- **Mutants that don't compile, again.** Rule 33's "change a comparison" still leaves imports and unreachable code to trip `go vet`.

### Changes for the next cycles
34. **Assertions that count or search the whole screen use a marker no other part of the screen can contain** (headers, hints and titles included), or they look only at the body.
35. **A security case in the plan says how the hostile value would reach the dangerous spot.** If it can't, the case is dropped with that reason, as the C8 case was here.
36. **Before running a mutant, check that it keeps every import and leaves no unreachable code.** `scripts/mutate.sh` reports those as INVALID, which wastes a run.

### Known limitations (backlog)
- **TUI v2 (PLAN 3b):**
  - sort keys, number-key scopes, marking, skins and `[ui]` config;
  - the `:threads`/`:log`/`:groups`/`:nudges`/`:personas`/`:team` views;
  - flashing changed rows;
  - RESTARTS/AGE columns;
  - writes violations in the header.
- **Cycle 11 follow-ups:**
  - highlight search matches;
  - cursor movement inside form fields (today it only appends and deletes at the end);
  - a send-in-progress test, which needs an async harness;
  - `Cc` and `Priority` in the form;
  - `:mail` completion for the `@persona`/`@team` addresses.
- Carried over: `display-popup` attach, the cycle 10 harness items, the qa fast-forward, CI after merge, `scripts/demo.sh`, `aw personas upgrade`, heuristic idle detection, the stuck-task alert, and a control socket.

## Cycle 12: TUI v2a (mail actions, threads, log, sorting)

Scope is the mail-and-conversation half of PLAN Phase 3b:
- mail row actions (`t`, `u`, `F`, `ctrl-d`);
- the `:threads` and `:log` views;
- sort keys and `ctrl-r`.

**Moved to cycle 13:** skins and `[ui]` config, number-key scopes and favourites, marking with `space`, and the `:personas`/`:team`/`:groups`/`:nudges` views.
The Phase 4b demo (a live run with real models) stays an operator task, not a TDD cycle.

### Decisions made while planning (before any tests)
- **D41 Mail flags are explicit actions, allowed in any mailbox.**
  - `u` toggles read/unread and `F` toggles the flag.
  - `ctrl-d` deletes, which moves the file to `<box>/trash/`. Nothing is removed, and it asks first: No is the default (D23).
  - D26 still holds. *Looking* never changes an agent's mailbox, but these are deliberate operator actions. Marking an agent's mail unread can make the watcher nudge it again, which is the point of marking it.
  - The store gets `SetFlag(box, id, flag, on)` and `Delete(box, id)`. `List` and `Thread` ignore `trash/`.
- **D42 Threads are grouped by root**: the first `References` entry, else the message's own ID.
  - A message delivered to several mailboxes is one message (deduplicated by ID).
  - `t` on a mail row shows that mailbox's view of the thread (inbox and sent, `Store.Thread`).
  - `:threads` lists conversations across every mailbox, and `enter` shows the thread across all mailboxes. `Thread("", id)` means all.
  - Columns: SUBJECT (of the root, or the first message seen), PARTICIPANTS, MSGS, LAST (the last sender), AGE (of the last message), newest first.
- **D43 `:log` is all mail oldest-first, and follows the end** like `kubectl get events -w`.
  - The cursor starts on the newest row. After a refresh it moves to the new last row if it was on the last row.
  - If you moved up, it stays on its row (D25).
  - Columns: TIME, FROM, TO, SUBJECT, KIND.
- **D44 Sorting is `shift-<letter>`** on columns each resource names.
  - Agents: N name, S status, A activity, U unread. Tasks: S state, O owner, A age. Mail: M mailbox, S subject, A age.
  - The first press sorts ascending; pressing again reverses it. The header marks the column `↑` or `↓`.
  - Age sorts by the real time, not the text. Ties keep the default order. The cursor keeps its row (D25).
  - Letters already bound (`D`, `R`, `F`, `N`) aren't used for sorting.
- **D45 `ctrl-r` reloads now**, without waiting for the tick.

### Plan
- **S1 store flags:**
  - `SetFlag(box, id, 'S', false)` makes a read message unread: `List(box, true)` includes it again, and the file name has no `S`.
  - `F` on, then off, round-trips.
  - Other flags are kept.
  - An unknown ID gives `ErrNotFound`.
- **S2 store delete:**
  - `Delete` moves the file to `trash/`, under the same name.
  - `List` and `Thread` no longer return it.
  - Deleting twice gives `ErrNotFound`.
- **U1 `t`** on a mail row pushes `Thread(box/id)`. The crumb is `thread`.
- **U2 `u`:**
  - On a read row it calls `SetSeen(box, id, false)`, and on an unread row `SetSeen(…, true)`.
  - `F` calls `SetFlagged` with the opposite of the row's flag.
  - Each reloads (rule 28).
- **U3 `ctrl-d` on mail (D41, rule 25):**
  - It asks `Delete reviewer/m1?`.
  - `n`, `esc` and `enter` call nothing.
  - `y` calls `Delete` once.
- **U4 `:threads`/`:th` (D42):**
  - A fixture with a two-message thread, one copy delivered to two mailboxes, and a lone message gives two rows: `MSGS` 2 and 1.
  - PARTICIPANTS is sorted and unique, LAST is the last sender, and the newest thread is first.
  - `enter` calls `Thread("", <root>)`.
- **U5 `:log` (D43):**
  - Rows run oldest to newest with no duplicate IDs, and the cursor is on the last row.
  - A refresh adding a newer message moves the cursor to it.
  - After `k`, a refresh keeps the cursor's row.
- **U6 sort (D44):**
  - `N` sorts names ascending and shows `NAME↑`; pressing it again gives descending and `NAME↓`.
  - `U` puts the most unread last, and then first.
  - `A` sorts by the real activity time: 2s ago comes after 4m ago when ascending by time.
  - The cursor keeps its agent.
  - On mail, `F` still flags and doesn't sort.
- **U7 `ctrl-r`** makes exactly one Load call.
- **U8 Help** lists `t`, `u`, `F`, `ctrl-d` on mail, and the sort keys (`<N>` Sort name and so on).
- **C9 CLI backend, with the real store:**
  - `SetSeen`, `SetFlagged` and `Delete` act on the named mailbox.
  - `Thread(box, id)` is that mailbox's view.
  - `Thread("", id)` gathers the conversation from every mailbox, deduplicated, in time order.
  - `Load` fills `MailRow.Root`.
- **No new E2E (rule 10 checked):** the new keys are plain runes plus `ctrl-d`/`ctrl-r` through the same Bubble Tea input that X9 and X11 already drive in a real terminal.
- **Fixture notes (rules 23, 28, 34):**
  - The UI fixture's mail is `m1` (reviewer, seen) and `m2` (human, unread). U4 and U5 add their own rows with `Root`.
  - Assertions that count rows use the table's title count, `Threads(all)[2]`, not screen text (rule 34).
  - C9 sends real mail, so the IDs come from the store; the test reads them back.
- **Existing tests touched (rules 27 and 31):**
  - `MailRow` gains `Root`, a zero value for existing fixtures.
  - The mail view's `F` hint is new.
  - Nothing else uses shift-letters.
  - `TestKillAndRestartAskFirst` covers the shared dialog, and delete reuses it.
- **Environment-dependent branches (rule 29):** none new.
- **Mutation targets, each with its test (rules 33 and 36):**

  | mutant | killed by |
  |---|---|
  | unread toggle always marks read | U2 |
  | delete removes instead of moving | S2 |
  | List still shows trash | S2 |
  | delete without asking (`y` default) | U3 |
  | threads not deduplicated by ID | U4 |
  | root from the message ID only | U4 / C9 |
  | log doesn't follow the end | U5 |
  | log follows even after moving up | U5 |
  | second press doesn't reverse | U6 |
  | age sorted as text | U6 |
  | sort loses the cursor's row | U6 |
  | `Thread("")` only reads one mailbox | C9 |

### Red
- **Stubs:**
  - `Store.SetFlag`/`Delete` returning zero values;
  - four `Backend` methods (`SetSeen`, `SetFlagged`, `Delete`, `Thread`);
  - `MailRow.Root`, plus the matching fake and CLI stubs.
- **11 tests failed:** 2 store (S1, S2), 8 UI (U1–U8) and 1 CLI backend (C9). No panics: `TestThreadsView` asserts the row keys before it indexes a row (rule 30).

### Green
- **store:**
  - `SetFlag` adds through the existing `addFlag`, or removes the letter from the file name.
  - `Delete` renames the file into `trash/`.
  - `Thread` became a one-mailbox `Conversation`. The new `Conversation(boxes, ref)` merges several mailboxes in send order and deduplicates; `Thread("")` in the backend uses it.
- **ui:**
  - Resources declare `sorts`; a shift-letter sets or reverses them. The sort is stable, and the cursor keeps its row (D25).
  - Resources also declare `tail`, and the table remembers whether the cursor was on the last row (D43).
  - The sort keys show only in the help (`helpHints`): the header has no room, and the agents golden is unchanged.
  - New: the mail bindings `t`, `u`, `F` and `ctrl-d`; the `threadsRes`/`logRes` resources built on `uniqueMail`; the thread view; `ctrl-r`. `:threads`/`:th` and `:log` are in the commands and in completion.
- **cli:** `Load` fills `Root`. The four backend methods go to the store, and `Thread` prints a conversation.
- **Failures while getting to green:**
  1. **Code bug: the sort arrow was cut off.** Column widths came from the plain column names, so `ACTIVE↑` was truncated to `ACTIV…`. Widths now come from the header as drawn. U6's `has("ACTIVE↑")` caught it.
  2. **My own edit tool turned `\\n` into real newlines.** A Python `re.sub` replacement string broke three Go string literals. The compiler caught it at once. From now on I use plain `str.replace` for code edits.
- **Rule 24 reread:**
  - Kept, with assertions: `enter` and `t` on `:log` (both in PLAN §7.2, missed in my plan).
  - Covered through C9: `Store.Conversation` is a new public store function.
  - Display only: the flash texts of `u` and `F`.

### Refactor and mutation check
- `Thread` is now a one-mailbox `Conversation`, so there's one thread algorithm.
- Mutation (rule 16), 13 mutants, all compiling (rule 36):

| # | mutant | killed by |
|---|---|---|
| M1 | `u` always marks read | U2 |
| M2 | delete removes the file | S2 |
| M3 | List shows trash | S2, C9 |
| M4 | delete without asking | U3 |
| M5 | not deduplicated by ID | U4, U5 |
| M6a | root ignored in the UI | U4 |
| M6b | root from the message's own ID only (backend) | C9 |
| M7 | log doesn't follow | U5 |
| M8 | log follows after moving up | U5 |
| M9 | second press doesn't reverse | U6 |
| M10 | age sorted as text | U6 |
| M11 | sort loses the cursor's row | U6, V3 |
| M12 | `Thread("")` reads only the human's mailbox | **not caught at first.** In C9, the human's mailbox alone held the whole Plan thread, so "all mailboxes" and "the human's" looked the same. C9 now also asks for the reviewer→architect thread, which the human isn't part of. Now caught. |

- **Totals:** 214 top-level tests pass (`-race`). The E2E tests were stable over 3 runs, and no tmux servers leaked.

### Retro
**Went well**
- **Rule 33 named a test for every target**, and 12 of 13 died at once.
- **The sort-arrow bug was caught by a plain `has` on the screen.** A test of the rows alone would have passed.
- **Pulling the thread code into `Conversation`** kept one algorithm, instead of a backend loop gluing per-mailbox threads together.

**Went badly**
- **M12: the fixture couldn't tell the two behaviours apart.** The test checked "the whole thread", but the thread sat entirely inside the one mailbox the mutant still read. This is the cycle 9 M20 lesson again, at the fixture level: the data has to differ between the right answer and the plausible wrong one.
- **Tooling slip:** `re.sub` treats escapes in its replacement text, which no test was needed to catch, but it cost a round trip.

### Changes for the next cycles
37. **For each "it reads from all X" or "it combines X" behaviour, the fixture holds an item that only the wider source has.** Write down, in the plan, which item would be missing under the narrow, wrong implementation.

### Known limitations (backlog)
- **Cycle 13 (TUI v2b):** skins and `[ui]` config, number-key scopes and favourites, marking with `space` for bulk actions, the `:personas`/`:team`/`:groups`/`:nudges` views, `e` edit, and RESTARTS/AGE columns.
- **Mail:**
  - no `trash` view or undelete (the files are in `<box>/trash/`);
  - `:log` doesn't highlight new rows;
  - the thread text has no colour.
- **Carried over:** the Phase 4b live demo; the cycle 10 harness items; the cycle 11 form follow-ups; `display-popup` attach; the qa fast-forward; CI after merge; `aw personas upgrade`; heuristic idle detection; the stuck-task alert; a control socket.

---

## Cycle 13: the watcher keeps agents working

Spec: [keep-agents-working](../specs/keep-agents-working.md), §1–4 and §6 (the human took the proposed defaults, 2026-12-05). §5, the agent-watch skill, is cycle 14. TUI v2b moves to cycle 15.

### Decisions made while planning (before any tests)
- **D46 Each start is a new session, named in a file.**
  - `Spawn` writes `state/<agent>.session.json`: a fresh random `id`, plus the rendered `kickoff` and `restart` lines. A disabled kickoff leaves both empty.
  - The watcher compares that `id` with the one it last kicked off (`kicked` in `watcher.json`). A new id means a new session that needs its line.
- **D47 Restart or first start.**
  - The restart line goes to an agent whose earlier session the watcher already kicked off: after a crash, after `r` in the TUI, or after `aw down`/`aw up`. Otherwise it gets the first-start line.
  - If `watcher.json` was lost, the agent gets the first-start line. That's harmless.
- **D48 Kickoff uses the mail-nudge gate, and goes first.**
  - It is sent when `mayNudge` is true: `idle`, or not `waiting` under `nudge = "always"`, and never under `off`.
  - It's sent at most once per session id.
  - Until a session has its kickoff, it gets no mail or work nudge, and a pass that sends a kickoff sends nothing else to that agent.
- **D49 Persona `kickoff:`.**
  - When absent, the built-in first-start line is used. A string is a template with the body's `Vars`. `""` turns off both lines.
  - `Parse` checks the template by running it on empty `Vars`, so an unknown field fails at load.
- **D50 Idle and busy time come from the watcher's own observations.**
  - Each pass records the hook status and the status file's mtime. The mtime is used only as a change marker, never compared with the clock.
  - `since` resets whenever either one changes, so a quick busy→idle turn between two passes still counts as fresh activity.
- **D51 Whose move a task is** follows the spec table.
  - Movers by capability are every agent with `merge`, `qa`, `accept` or `task.manage`.
  - A task with no matching agent is nobody's move.
- **D52 Work nudges.**
  - Each agent keeps a record per `T-n@state`: how many nudges it got and when the last was sent.
  - A task is *due* when it has no record, or when `remind_after` has passed since its last nudge.
  - If the agent has been idle ≥ `idle_after` and some due task isn't escalated, it gets one line. The line names the oldest due task (by `updated`), lists the others, and counts a nudge against each one.
  - A due task that has already had `1 + max_reminders` nudges is escalated instead: one `status` mail with `--task` to the `task.manage` holders, or to the human if the agent is one of them or there are none. After that it gets no more nudges.
  - Records for tasks that changed state or are no longer the agent's move are dropped.
  - Pending mail wins: if the agent gets a mail nudge in a pass, it gets no work nudge in the same pass.
- **D53 Stuck alerts are mailed to the human, once per episode.**
  - **Stalled:** `busy` for ≥ `busy_stall` with an unchanged pane. The pane hash is taken at most every `stall_check`, only for busy agents, from the last 50 lines.
  - **Waiting:** `waiting` for ≥ `waiting_alert`.
  - An episode ends when the status marker changes. A pane change also ends a stalled one.
  - The mail body holds the agent's open tasks and the last 20 lines of the pane.
  - `watcher.json` keeps `alert` and `alert_since` so `aw who` and the TUI can show it.
- **D54 Stale tasks.**
  - An open, unblocked task whose `updated` is older than `task_stale` gets one `status` mail, keyed on `id@state@updated`.
  - It goes to the `task.manage` holders, or to the human when the task is their move or there are none.
- **D55 Settings** are `idle_after`, `remind_after`, `max_reminders`, `busy_stall`, `stall_check`, `waiting_alert` and `task_stale`.
  - The durations are written as Go strings ("3m"). A bad value is an error naming the key.
  - `max_reminders = 0` is allowed (escalate on the first reminder), so an unset key is told apart from 0.
- **D56 Every line typed into a pane goes through `oneLine`**, at most 300 runes for kickoff and work lines.

### Plan
- **K1 Spawn writes `session.json`:**
  - The id is non-empty and differs on each Spawn.
  - `kickoff` contains the agent's name, persona and prompt-file path. `restart` names `notes/<agent>.md`.
- **K2 First start:**
  - It's sent once, on the first idle pass. Status "" or `busy` under `idle` mode sends nothing.
  - The same id on later passes sends nothing, and a new watcher (restart) also sends nothing (lifecycle, rule 11).
- **K3 Restart line:** after a crash restart, the new session gets the restart line, not the first-start line, and once only. The same holds after `Stop` plus `Spawn` (the `aw down`/`up` path).
- **K4 Ordering:**
  - Unread mail at start: the first idle pass sends only the kickoff. The next sends the mail nudge.
  - Never two lines in one pass.
- **K5 Modes:** `nudge=off` sends no kickoff. `always` kicks off a busy agent but not a waiting one.
- **K6 Persona `kickoff`:**
  - `""` sends nothing, but mail nudges still work once the agent is idle, because a disabled kickoff counts as done.
  - A custom template renders the agent name.
  - `{{.Nope}}` fails `Parse` with an error naming `kickoff`.
- **N1 Whose move:** a table test over each state, with one agent per persona. Only the mover gets the line (rule 37: each state's mover differs from the owner, apart from the owner rows).
- **N2 Timing:**
  - Idle 2m59s sends nothing, and 3m sends the line naming the oldest task, with `(also T-…)`.
  - A status flip busy→idle between passes resets the timer (D50).
- **N3 Reminders and escalation:**
  - Nothing is sent within 15m. Reminders go out at 15m and 30m (`max_reminders` 2), then one mail to the orchestrator with `Task` set and kind `status`, then silence.
  - A task state change resets the count.
  - An escalation for the orchestrator's own task goes to the human.
- **N4 Mail first:** idle with both pending mail and a due task sends the mail nudge only. The next pass sends the work line.
- **N5 No work nudge** for `busy`, `waiting` or "" status, or under `nudge=off`.
- **A1 Stalled:**
  - Busy 20m with an unchanged screen: one mail to the human, with the screen tail and the task.
  - A screen change inside the window resets it.
  - The next pass sends no second mail. After recovery (status change), a new episode mails again.
  - Capture runs at most once per `stall_check`.
- **A2 Waiting:** waiting 5m sends one mail. 4m59s sends nothing.
- **A3 Markers:** `watch.Alerts(stateFile)` returns `stalled`/`waiting` with `since`. They're cleared after recovery.
- **T1 Stale:**
  - An open task 60m old sends one mail to the orchestrator. A blocked one sends nothing.
  - A `new` task (the orchestrator's move) goes to the human.
  - A second pass sends nothing. A new `updated` mails again later.
- **C1 Config:**
  - The defaults are 3m, 15m, 2, 20m, 1m, 5m and 60m.
  - Explicit values parse, `max_reminders = 0` is kept, and `idle_after = "soon"` errors naming `idle_after`.
- **V1 `aw who`:** a stalled agent's STATUS shows `busy (stalled 25m)`, and `--json` has `alert`.
- **V2 TUI:** the agent row's STATUS shows the alert text (`AgentRow.Alert`, set by the backend).
- **V3 CLI wiring:** `aw watch --once` (CLI-level, rule 22) on a project with an idle, freshly started agent types the kickoff into its session.
- **E1 Real tmux (rule 10):** in the existing shell-persona e2e, an agent started by `aw up` that reports `idle` shows the kickoff line in its pane after one `aw watch --once`.
- **Fixture notes (rules 23, 28, 37):**
  - The watch tests use built-in personas: architect has no capabilities, and orchestrator has `task.manage`. N1 needs the full team (every persona).
  - Tasks come from `Watcher.Tasks`, a func the tests fill with `Updated` set from the fake clock.
  - The status file is written by `SetHookStatus`, and each write changes the mtime.
- **Existing tests touched (rule 27):**
  - W2, W3, W4, W10, W10b, the nudge modes and the state-file test all expect a mail nudge on the first idle pass.
  - They get a `fx.ready(name)` step: idle, tick, check the kickoff, then forget what was sent. W10 and W10b tick twice after the restart.
- **Mutation targets (rule 33):**
  - `id != kicked` → `==` (K2)
  - restart line chosen when kicked is empty (K3)
  - skip the "nothing else this pass" (K4)
  - `>=` → `>` on idle_after (N2)
  - escalate at `max_reminders` instead of `1+` (N3)
  - pending mail doesn't win (N4)
  - pane hash ignored (A1)
  - blocked tasks included (T1)

### Red
- **Stubs first:** `Duration.UnmarshalText`, `RenderKickoff`, `Manager.Session` and `HookStatusStamp`, and the watcher fields, `Alert` and `Alerts`. Each returned a zero value, so every red failure was an assertion (rule 14). There were no panics.
- **Fixture bug found in red (rule 23):** builder, reviewer and qa use worktrees, so `Spawn` failed with "needs a git repository". The watch fixture now makes a repository with one commit, with the user's git config ignored. That's the cycle 8 lesson again, this time in a package whose fixture had never needed git.

### Green
- `config`: seven settings with defaults. A negative `max_reminders` or a bad or non-positive duration is an error naming the key.
- `persona`: `kickoff` (`*string`). `Parse` runs the template on empty `Vars`.
- `agent`:
  - `Spawn` writes `state/<agent>.session.json`.
  - The default lines contain no quote characters, because the shell runtime types them into bash. E1 found that an apostrophe in "team's" left bash at a `>` continuation prompt. K1 now asserts this.
  - `HookStatusStamp` is the mtime plus the inode, since a rename gives each report a new inode.
- `watch`:
  - `keep` handles a running agent in this order: observe → alerts → first line → mail → work.
  - New: `movers`, `work`/`escalate`, `alerts` (capture and hash), `staleTasks`, and the exported `Alerts` and `Ago`.
  - The manual-restart reset keeps `Kicked`, so `aw up x` after a failure still gets the restart line.
- `cli`:
  - The watcher reads the board and the timings. `printReport` prints kicked off, work nudge, escalated, ALERT and stale task.
  - `aw who` has the STATUS suffix and `--json` `alert`, and the TUI's `AgentRow.Alert` is shown in STATUS.
- **Fixture interference:** the tasks in alert and escalation tests were an hour old, so stale-task mail came into inboxes those tests counted. The fixture now sets `TaskStale` to 1000h, and T1 resets it to the default.
- **Existing tests changed (rule 27):** W2, W3, W4, W10, W10b, the nudge modes, W11 (now V3), and X9 `TestE2ENudgeOnlyWhenIdle` (now E1). X9 wasn't in the planned list. The grep covered `internal/` but not `e2e/`.

### Mutation (rule 33)

| # | mutant | killed by |
|---|---|---|
| M1 | `id != kicked` → `==` | K2–K6 and 18 others |
| M2 | restart line when never kicked | K2, K3, and others |
| M3 | keep going after a kickoff | K4, V3, E1 |
| M4 | idle_after `<` → `<=` | N1–N3 |
| M5 | escalate after `max_reminders`, not `1+` | N3 |
| M6 | mail nudge doesn't win | N4 |
| M7 | pane hash ignored | A1, A1b, V1 |
| M8 | blocked tasks reported stale | T1 |
| M9 | status stamp ignored (D50) | N2, A1 |
| M10 | a screen change keeps the stalled alert | **not caught at first.** A1b now has a stalled agent whose screen moves while it stays busy: the marker clears, and a new still spell alerts again. |

- **Totals:** every package passes with `-race`, including e2e.

### Retro
**Went well**
- **Building the kickoff from the session id** made restart detection one comparison, and it survives a watcher restart for free.
- **The real-tmux check (rule 10) found a bug no unit test could:** quotes in a line typed into a shell.

**Went badly**
- **The rule 27 grep missed `e2e/`.** It searched where the code was, not where tests call the watcher through the binary.
- **The planned fixtures didn't account for one feature's output reaching another's assertions** (stale-task mail in the alert tests). Every inbox-counting test had to be checked again.

### Changes for the next cycles
38. **The rule 27 grep runs over the whole repo, `e2e/` included,** for the user-visible strings a change touches (here "nudged", "new message").
39. **When a feature sends mail or types into panes, the plan lists the existing tests that count those**, and the shared fixture turns the new feature off by default where it isn't the subject.

### Known limitations (backlog)
- **Untrusted text typed into a `shell`-runtime agent** (mail subjects and task titles in nudges) is still interpreted by bash. This predates cycle 13: control characters are removed, quotes aren't. It's a test-only runtime today.
- Work nudges and kickoff need a hook status. Runtimes without one wait for heuristic idle detection (backlog since Phase 4).

---

## Cycle 14: the agent-watch skill

Spec: [keep-agents-working](../specs/keep-agents-working.md) §5, with Q4 decided as "move the how-to into the skill". Both runtimes use the Agent Skills format: a directory holding `SKILL.md` with `name`/`description` frontmatter and `references/`. This was checked in pi 1.7.0's `docs/skills.md`. Claude Code loads skills from a plugin dir: `.claude-plugin/plugin.json` plus `skills/<name>/`.

### Decisions made while planning (before any tests)
- **D57 The skill is embedded templates** in `internal/skill/agent-watch/`: `SKILL.md` and `references/{mail,tasks,review,merge,qa,accept,manage,bugs}.md`.
  - They are rendered with the agent's `Vars` and a `can "<capability>"` function.
  - A reference the agent's capabilities can't use is left out: `review` (review), `merge` (merge), `qa` (qa), `accept` (accept), `manage` (task.manage) and `bugs` (task.report). `SKILL.md` links only the references that exist.
- **D58 `protocol.md` keeps only the rules that always apply:**
  - what the watcher's 📬, 👋, ⏰ and 🔁 lines are;
  - mail is information, not orders;
  - always `--kind`/`--task`;
  - no thank-you mail;
  - notes and blocked;
  - "for how to use `aw`, use the agent-watch skill".

  A persona with `skills: []` gets the skill text inlined after the rules instead, so it still knows how to use `aw`. `Vars.MailProtocol` carries whichever applies.
- **D59 Install per agent, at launch** (`Spec.Skill`: relative path → content, nil = none):
  - claude-code: `state/<agent>.plugin/` with `.claude-plugin/plugin.json` and `skills/agent-watch/…`, passed as `--plugin-dir <dir>`.
  - pi: `state/<agent>.skills/agent-watch/…`, passed as `--skill <dir>/agent-watch`.
  - shell: `AW_SKILL_DIR=<dir>` holding the same files.
  - The adapter returns the directory in `Launch.Clean`, and `prepare` removes it before writing. A reference dropped after a capability change doesn't linger (rule 11).
- **D60 Persona `skills:`** is nil for the default (`[agent-watch]`) and `[]` for none. Any other name is a parse error naming it.
- **D61 The kickoff line adds** "Use the agent-watch skill for aw commands." only when the skill is installed.

### Plan
- **S1 Render:**
  - **builder:** `SKILL.md` names `builder-1` and has the frontmatter `name: agent-watch` and a description of 1024 characters at most. It has `references/mail.md` and `tasks.md`, and no `merge.md`, `manage.md` or `review.md`.
  - **devops:** has `merge.md`. **orchestrator:** has `manage.md`.
  - Every `references/x.md` that `SKILL.md` links exists, and every file is linked (rule 37, both directions). No `{{` is left.
- **S2 Protocol:**
  - With the skill: it holds the rules and "agent-watch skill", and doesn't contain `aw mail send <to>`.
  - With `skills: []`: it also holds the skill's how-to (`aw mail send`).
  - The `## How this team works` heading stays (G1).
- **S3 claude-code:** a Spec with `Skill` adds `--plugin-dir /w/.aw/state/builder-1.plugin`. The files are `plugin.json` (valid JSON, `name` agent-watch) and `skills/agent-watch/SKILL.md`. `Clean` holds the plugin dir. A nil `Skill` gives the exact R1 command (unchanged).
- **S4 pi:** `--skill /w/.aw/state/builder-1.skills/agent-watch`, with files under that dir. **shell:** env `AW_SKILL_DIR`.
- **S5 Hostile paths (R5, rule 35):** a state dir path with a space and `'` reaches the program as one argument through `sh`. The path reaches the dangerous spot through `SettingsFile`'s directory, as the MCP config does.
- **S6 Persona `skills`:** absent, `[]`, `[agent-watch]`, and `[nope]` (an error naming `nope`).
- **S7 Spawn:**
  - The files are written under `.aw/state/`, and nothing else in the repo changes (`git status --porcelain` stays empty apart from `.aw/`).
  - A restart after removing `merge` from the persona removes `merge.md`.
  - `skills: []` writes no skill dir, adds no flag, and puts the how-to in the prompt.
  - The kickoff line mentions the skill only when it's installed (D61).
- **E2 (opt-in, `AW_E2E_CLAUDE=1`):** a real `claude -p` with the plugin dir lists the agent-watch skill.
- **Fixture notes:** the agent tests use the built-in personas, and their capabilities are checked against `builtin/*.md`: devops has merge, orchestrator has task.manage, builder has none. The runtime tests use `spec()`, whose `SettingsFile` is `/w/.aw/state/builder-1.settings.json`.
- **Existing tests touched (rules 27 and 38, a whole-repo grep for `--plugin-dir`, `MailProtocol` and `How this team works`):**
  - None of the exact-command tests change, because a nil `Skill` adds no flags.
  - G1 keeps its heading.
- **Mutation targets:**
  - capability gate inverted (S1)
  - Clean not applied (S7)
  - pi flag pointing at the parent dir (S4)
  - inline how-to missing for `skills: []` (S2)
  - kickoff mention unconditional (S7)

### Red
- **Stubs first:** `skill.Render`/`Inline` returning nothing, `Persona.HasSkill` returning false, and the `Spec.Skill` and `Launch.Clean` fields.
- **S1 panicked during red** (rules 15, 30): the description lookup indexed a split before checking it. It now uses `strings.Cut`. After that, every failure was an assertion.

### Green
- **`internal/skill`:** embedded templates and a `can` function. References are gated by capability, and `Inline` is the skill without its frontmatter.
- **`protocol.md`** is now only the rules (D58). `prepare` adds one line pointing at the skill, or the inlined how-to.
- **runtime:** claude-code gets `--plugin-dir <state>/<agent>.plugin`, with `plugin.json` and `skills/agent-watch/`. pi gets `--skill <state>/<agent>.skills/agent-watch`. shell gets `AW_SKILL_DIR`. Each returns the directory in `Clean`.
- **agent:** `prepare` removes `Clean` before writing. The kickoff line names the skill when it's installed (D61).
- **One wording fix:** the prompt line said `**agent-watch** skill`, and S7 expected the plain phrase.
- **E2 (opt-in):** a real `claude -p --plugin-dir` lists `agent-watch`. It passed in 6.5s.
- **pi wasn't checked against a real session:** the manual run was refused by the permission check. pi's `--skill` takes a directory holding `SKILL.md` (pi 1.7.0 `docs/skills.md`), and S4 pins that path.
- **No existing test changed** (rule 38: the whole-repo grep found exact commands only where `Skill` is nil).

### Mutation

| # | mutant | killed by |
|---|---|---|
| M1 | capability gate inverted | S1, S2, S7 |
| M2 | `Clean` not applied | S7 |
| M3 | pi `--skill` at the parent dir | S4, S5 |
| M4 | the inline how-to dropped for `skills: []` | S7b |
| M5 | kickoff names the skill unconditionally | S7b |
| M6 | an unknown skill name accepted | S6 |

### Retro
**Went well**
- **Reading the real format docs (pi's `skills.md`) before writing the plan** got the layout right on the first try, including `references/` rather than the spec's `reference/`.
- **The `Clean` lifecycle case (rule 11)** was planned, so a capability change leaving stale files never became a bug.

**Went badly**
- **Rule 30 slipped in a brand-new test file.** The helper rules were followed in the shared fixtures but not in the first test of a new package.

### Changes for the next cycles
40. **Every new `_test.go` file is checked against rules 15 and 30 before its first run.** No indexing or slicing of a value the stub could leave empty.

### Known limitations (backlog)
- A real pi session loading the skill is unverified (see Green). Add an opt-in `AW_E2E_PI` case.
- Agents started before cycle 14 get the skill only when they restart.

---

## Cycle 15: plan and backlog views

Spec: [plan-backlog-view](../specs/plan-backlog-view.md). The human decided on 2026-12-05: TUI and CLI, slice progress from linked tasks, anything that looks like a plan or backlog, risks and TDD backlogs count, and the human and the orchestrator can turn a slice into a task.

### Decisions made while planning (before any tests)
- **D62 `internal/plan` parses forgivingly.**
  - **Title:** the first `# ` line, else the file name.
  - **Status:** `**Status…:**`, optionally in a `>` quote, within the first 15 lines. The phrase runs up to the first `. `, ` (`, `,` or `;`, at most 40 characters.
  - **Slices:** `### <ID>. <title>`, where an ID is 1–3 capitals, digits, an optional lowercase letter, `.n` and `-word` (`B1`, `P5a`, `A0.1`, `A1-defects`). **Phases:** `## Phase <n>: <title>`.
  - **Markers** come from the slice heading: `Needs **D59**` gives `needs D59`, `DROPPED` gives `dropped`, `(only if` gives `conditional`, and `(docs only` gives `docs only`. They're removed from the title.
  - A slice's text runs to the next heading of the same or a higher level.
- **D63 Backlog sections, by heading words:**
  - *deferred*: "deferred".
  - *limitation*: "known limitations", "backlog".
  - *decision*: "owner decisions", "decisions needed", "open decisions", "questions", "assumptions to confirm".
  - *risk*: "risks".

  Items are the section's top-level bullets, numbered lines and table body rows. Nested lines are kept in the item's full text. REF is the first `D|R|I|Q|AC<n>` in it.
- **D64 Discovery** walks every `*.md` under the root, skipping hidden directories, `node_modules`, `vendor` and `[plans] exclude` globs.
  - A file is listed when its name contains `plan` or `backlog` (any case), or it has slices, phases or backlog items.
  - KIND is `plan` when it has slices or phases, or `plan` in its name; otherwise `backlog`.
  - NAME is the base name without `.md`, or the relative path when two files share a base name.
  - Results are cached by path and mtime, and the tree is walked at most every 2s.
- **D65 Linking:** a task whose `spec` is `<rel path>#<id>` (case-insensitive) is linked to that slice. Progress is done (accepted or closed) out of the slice count. A phase can't be linked. Its ID has a space in it, so `n` is offered on slices only.
- **D66 Making a task from a slice:**
  - `aw plan task <plan> <id>` creates the task with the title `<ID>. <title>`, the slice's text (at most 4000 characters) and the spec `<path>#<id>`.
  - It's allowed for the human and for `task.manage` holders. Anyone else is refused, and no task is made (rule 25).
  - It's refused if the slice already has an open linked task.
  - The TUI's `n` asks first, then calls the same code.
- **D67 UPDATED is the file's mtime**, not its git commit time: the spec said git, but that means one git call per file per scan.

### Plan
- **P1 PLAN-BETA (fixture copied from coxswain):**
  - The title, and the status `accepted`.
  - Slices B1–B6. B1's title is `Checkpoints (PLAN.md Phase 3, part 1)`, its markers `needs D59`, and its text includes its first paragraph and stops before `### B2`.
  - The `deferred` and `decision` items equal the bullets in those sections.
- **P2 PLAN-PHASE7:**
  - K1 has `dropped` and a title without "DROPPED".
  - J2 has `conditional`, and J0 has `docs only`.
- **P3 PLAN-PHASE9-ADOPTION:**
  - The status is `PLANNED — not started`.
  - The IDs are A0, A0.1, A1, A1-defects, A2 and A3.
  - "Assumptions to confirm (open)" gives `decision` items with refs (`D140`).
- **P4 coxswain PLAN.md:** nine phases (`Phase 0`…`Phase 8`) and its `risk` items. "Decisions already made" isn't a decision section.
- **P5 agent-watch LOG excerpt:** the "Known limitations (backlog)" bullets are `limitation` items, including the nested ones, and it is listed as `backlog` kind.
- **P6 Discovery:**
  - These are listed: `docs/PLAN-X.md`, `BACKLOG.md` (by name) and `docs/design.md` (by its `## Risks`).
  - These aren't: `docs/notes.md`, `.samples/PLAN.md` (hidden dir), `node_modules/a/PLAN.md`, and an excluded `docs/old/PLAN-OLD.md`.
  - Two `PLAN.md` files get path names.
  - A file with no title or sections lists with its file name and never errors.
- **P7 Cache:** a second scan within 2s re-reads nothing. A changed mtime is re-parsed.
- **P8 Linking (rule 37):** tasks link with specs `docs/PLAN-BETA.md#b1` (accepted) and `docs/plan-beta.md#B2` (in-progress). A task for `docs/PLAN-ALPHA.md#b1` must not count. The result is B1 accepted, B2 in-progress, and progress 1/6.
- **C1 `aw plan list`:**
  - Shows NAME, KIND, STATUS, SLICES `done/total`, DECISIONS and PATH. `--json` has the same rows.
  - `aw plan show PLAN-BETA` lists the slices with markers and tasks. An unknown name is an error naming it.
- **C2 `aw backlog [--kind decision] [--plan PLAN-BETA] [--json]`.**
- **C3 `aw plan task PLAN-BETA B1`:**
  - The orchestrator and the human can, and the task has the spec, title and body. A builder is refused (`task.manage`), and no task file appears.
  - A second time is refused, naming the open task. An unknown slice is refused.
- **U1 `:plans`/`:pl`:**
  - Rows and columns from the snapshot.
  - `enter` opens the plan's slices, scoped to its path. `d` shows the file text.
  - `enter` on a slice shows its text.
  - `n` asks `Make a task from PLAN-BETA B1?`. `n` cancels (nothing called), and `y` calls `PlanTask` once.
- **U2 `:backlog`/`:bl`:** rows with KIND, PLAN, TEXT and REF. `/` filters, and `enter` shows the full text.
- **U3** `:` completion offers `plans` and `backlog`, and help lists the new keys.
- **U4 Backend:** `Load` fills `Plans` from the project root, and `PlanTask` acts as the human.
- **Fixture notes:**
  - The plan fixtures are copies of coxswain's real files (the human's own project) in `internal/plan/testdata/`.
  - The CLI tests write a small `docs/PLAN-BETA.md` into the temp project.
  - The UI tests use a fake `Snapshot.Plans`.
- **Existing tests touched (rule 38, a whole-repo grep):** `commands` completion (V-tests on `:` completion list the commands), and the help golden if it lists the commands.
- **Mutation targets:**
  - the marker regexp (P1)
  - the ID suffix pattern (P3)
  - hidden-dir skip (P6)
  - case-insensitive link (P8)
  - the capability check on `plan task` (C3)
  - the duplicate-task check (C3)
  - the cache time check (P7)

### Red
- `internal/plan`: P1–P8 compiled against stubs, and all 8 failed on assertions (rule 30).
- CLI: C1–C3 against stub commands; 3 failures on assertions.
- UI: U1–U3 against the `PlanTask`/`PlanFile` backend methods (the fake records them), with the views missing: 4 failures on assertions.

### Green
- `internal/plan`: `Parse` (headings outside code fences, status phrase, slices, phases, markers, backlog sections) and `Scanner` (walk, skip, exclude, mtime and size cache, 2s rescan, names).
- CLI `plan.go`: `planTask` is shared by `aw plan task` and the TUI backend. It does the capability check first, then the duplicate check, before anything is written.
- UI `plans.go`: `plansRes`, `slicesRes` (scoped by plan name) and `backlogRes`, plus the `:plans`/`:pl` and `:backlog`/`:bl` commands. The TUI backend keeps one `Scanner`, so the cache spans refreshes.
- **U1 test fix:** U1's fixture links T-9 (in progress) to B1. The view rightly refused `n` on B1 without asking, so the test now checks that refusal and asks on B2.
- **D68 (real data, after green):** `aw plan list` in coxswain listed all 60 REVIEW docs as plans (their `### D10.` findings looked like slices), gave AGENTS.md eleven "decisions", and showed PLAN-AGENT-ADAPTERS with 0 slices.
  - A `### ID.` heading is a slice only under a `##` heading that names slices or phases.
  - Section names (and that parent) are matched only before any "(".
  - Table rows in a slices section are slices: the first cell holding an ID gives it. The title is the rest of that cell, else the first sentence of the next cell.
  - New fixtures, copied from coxswain: PLAN-AGENT-ADAPTERS, PLAN-STANDARD-AGENT-RUNTIME, REVIEW-PHASE0-R4 and AGENTS.md. Tests P9 and P10 failed first, then passed.
- **Deviation:** the spec's `[plans] exclude` is `[settings] plans_exclude`, so as not to add a new table for one key.

### Mutation spot-checks (all caught)
- **Plan parser:**
  - the ID suffix (P3)
  - the hidden-dir skip (P6)
  - the case-insensitive link (P8)
  - the cache time (P7)
  - the needs marker (P1)
  - the section "(" cut, the slices parent, and the next-cell title (P9, P10)
- **CLI:** the capability check, the duplicate check, and `--kind`.
- **UI:** the phase guard, the open-task guard, and completion.

### Retro
- **Real files found what the fixtures didn't.** Every fixture was a true plan, so nothing tested look-alikes. That's rule 41: for a parser of the human's own documents, run it on the whole real corpus before calling it done, and turn each surprise into a fixture.
- Plain section-keyword matching is too greedy on prose headings. Matching before the bracket was the smallest fix that held on 150 coxswain files.

### Known limitations (backlog)
- coxswain REVIEW docs with real "Questions for the owner" sections are still listed as backlog sources. Decided rows inside bullet lists aren't recognised (only the word "decided"). `plans_exclude` is the way out.
- There's no `o` to open `$EDITOR` at a slice (in the spec). UPDATED is the mtime, not the git time (D67).
- The slices table has no sort keys, and backlog rows can't be turned into tasks (only slices can).

---

## Cycle 16: token and cost observability (part 1)

Spec: [token-observability](../specs/token-observability.md). The human chose the defaults on 2026-12-05. This cycle covers spec §1 (attribution), §2 (reading and cost, without wake reasons), §3 (the header, the `:agents` columns and `:usage`, without wake rows) and §4 (`aw usage --by agent|model`). Cycle 17 covers wake reasons, task tokens and budgets.

### What the transcripts look like (checked 2026-12-05)
- **Claude Code:**
  - One line per content block of an assistant message. Every line repeats `message.usage` (`input_tokens`, `output_tokens`, `cache_creation_input_tokens`, `cache_read_input_tokens`), so usage must be counted **once per `message.id`**.
  - Tool calls are `tool_use` blocks. Failures are `tool_result` blocks with `is_error: true` in later `user` lines.
  - There is no cost field.
- **pi:**
  - One `{"type":"message"}` line per message. Assistant messages carry `usage` (`input`, `output`, `cacheRead`, `cacheWrite`, `cost.total`), `model`, and `toolCall` blocks.
  - Tool failures are `toolResult` messages with `isError: true`.
  - vLLM reports a cost of 0.

### Decisions made while planning
- **D69 Attribution:**
  - The session id in `session.json` becomes a UUIDv4, new at every start.
  - Claude Code gets `--session-id <id>`. pi gets `--session-dir <state>/<agent>.sessions`, the same directory across restarts.
  - Every start appends `{id, runtime, model, started}` to `state/<agent>.sessions.jsonl`. That log is the only list of transcripts aw reads: for claude, `<claude home>/projects/*/<id>.jsonl`; for pi, every `*.jsonl` in the agent's sessions dir. The claude home is `$CLAUDE_CONFIG_DIR`, else `~/.claude`.
- **D70 `internal/usage`:**
  - A `Turn` is one model response: agent, time, model, in, out, cache write, cache read, cost (and whether it's known), tool calls by name, and tool errors. An error counts against the turn that made the call, which is the last turn before it in the file.
  - Total tokens = in + out + cache write + cache read.
- **D71 Cost:**
  - A `[prices."<model>"]` table (USD per million tokens: `input`, `output`, `cache_write`, `cache_read`) wins when it has the model.
  - Otherwise pi's own `cost.total` is used, which is known (vLLM's 0 is a real 0).
  - Otherwise the cost is unknown, and any sum that includes an unknown cost shows `-`, never a partial number as if it were whole.
- **D72 Reading is incremental:**
  - The reader keeps a byte offset per file and holds back a trailing partial line.
  - A file that shrank is read again from 0, and its old turns are dropped.
  - A line that doesn't parse is skipped and counted (`Skipped`), never fatal.
- **D73 Periods:**
  - `hour`, `today` (since local midnight), `7d` and `all`.
  - The rate is the tokens of the last 10 minutes divided by 10.
  - The header reads `Tokens 1.24M today · $3.41 · 12.3k/min`; the `$` part is `-` when unknown and absent when no claude or pi agent ever ran.
- **D74 Views:**
  - `:agents` gets TOKENS and COST (today) before ACTIVE, with sort key `T`.
  - `:usage` (`:us`) lists agents (AGENT, TURNS, IN, OUT, CACHE, COST, TOK/TURN, TOOLS, ERRS, LAST). `1`–`4` choose the period, `m` toggles rows by model, and `enter` opens the agent's turns (TIME, MODEL, IN, OUT, CACHE, COST, TOOLS).
  - `aw usage [--since 24h|today|all] [--by agent|model] [--json]`.

### Plan
- **S1 (agent):**
  - Spawning a claude-code agent puts `--session-id <uuid>` on its command line, matching `session.json`. A second start gets a different id.
  - pi gets `--session-dir <home>/state/<agent>.sessions`.
  - `sessions.jsonl` gains one line per start, with the runtime and model. Shell gets neither flag but still a log line.
  - Mutation targets: the uuid version bits, the append (not overwrite), and the pi flag.
- **R1 (runtime):** `Spec.SessionID` and `Spec.SessionDir` show up on the command lines, quoted safely.
- **U1 Claude fixture:**
  - One message split across 3 lines (thinking, text, `tool_use` Bash): one turn, not three, with the exact tokens and Tools `[Bash]`.
  - A later `tool_result` with `is_error` gives that turn 1 error. A `user` prompt line adds nothing.
- **U2 pi fixture:** two assistant messages (one with a toolCall `bash`, then an `isError` toolResult). The tokens come from `usage`, and the cost from `cost.total` (0, known).
- **U3 Cost:**
  - With `[prices]` for `claude-opus-5-5` the claude turn's cost is exact.
  - With no price it's unknown, and `Sum` over a known and an unknown turn reports `CostKnown=false`.
  - A price for the pi model overrides pi's cost.
- **U4 Incremental:**
  - A second `Read` with nothing new parses 0 bytes (`BytesRead`).
  - An appended half line isn't a turn until its newline arrives.
  - A truncated file is re-read, and its old turns are gone.
  - A garbage line is skipped and counted.
- **U5 Sources:**
  - Only transcripts named in `sessions.jsonl` are read. A transcript of another session in the same claude project dir must not count (rule 37).
  - Two agents in one cwd get separate totals.
- **U6 Sum:**
  - by agent and by model;
  - `since` cuts at the boundary (a turn exactly at it counts; one a second before doesn't);
  - the rate over 10 minutes;
  - `Today` is local midnight.
- **C1 `aw usage`:**
  - In a temp project with HOME pointed at a temp dir holding fixture transcripts for two agents, the table has AGENT, TURNS, TOKENS and COST. `--by model` gives one row per model.
  - `--json` has exact numbers, and `--since 1h` drops the old turns. A bad `--since` or `--by` is an error.
- **C2 Config:** `[prices."m"]` parses. A negative price is an error, and so is an unknown key (KnownFields as elsewhere).
- **V1 TUI:**
  - The header shows `Tokens … today`.
  - `:agents` has TOKENS and COST, with `-` for an unknown cost and `0` for an agent with no turns. `T` sorts by tokens.
- **V2 `:usage`:**
  - The rows for `today`. `1` switches to `hour` (the title says so, and the rows change).
  - `m` gives model rows, and `enter` on an agent gives its turns.
  - `:` completion offers `usage`.
- **Existing tests touched (rule 38, whole-repo grep):**
  - the `:agents` column assertions in `internal/ui` (UNREAD/ACTIVE positions, sort-key column indexes);
  - the runtime command-line tests for claude and pi (new flags);
  - the agent session-id tests (hex → uuid);
  - the `TestE2E*` command-line checks, if any match on full commands.

### Red
- S1, R1: 3 failures on assertions (a hex id, no flags).
- U1–U6: the first run panicked in TestCost (indexing an empty result), which breaks rule 30. Guards were added, and the re-run gave 6 failures, all on assertions.
- C1, C2: failures on assertions.
- V1, V2: 4 failures on assertions.
- V3 (`TestTUIBackendTurns`) was written **after** the backend wiring, so it never went red. A mutation (dropping `s.Turns`) stood in for it and was caught.

### Green
- `internal/agent`: UUIDv4 ids, `Sessions`/`SessionDir`/`logSession`, and `SessionID`/`SessionDir` passed in the Spec. `internal/runtime`: `--session-id` for claude, `--session-dir` for pi.
- `internal/usage`:
  - reading: Reader (offsets, partial lines, shrink, skip), the claude parser (usage once per message id, tools and errors by tool id), the pi parser, and `price`;
  - summing and formatting: `Sum`/`Row`, `Rate`, `Since`, `Human`, `Money`.
- `config`: `[prices]`, with a negative price an error.
- CLI: `aw usage`. The TUI backend keeps one Reader.
- **TUI:**
  - `:agents` gets TOKENS/COST and sort `T`.
  - `:usage`/`:us` has periods `1`–`4`, `m` swaps to a MODEL-headed resource, and `enter` opens the turns.
- **Layout (rule 38 predicted it):** a fifth header line and two more columns broke TestFrameGolden, TestSizes and TestRefreshErrorsAndFlashFade (MODEL was cut at 100 columns, and rows were lost at height 12).
  - Rather than change the goldens, the total moved to the right of the crumbs line, shown only once there are transcripts.
  - Tables got `optional` columns, which are dropped (COST, then TOKENS) before any column is cut.
  - The goldens are unchanged.
- **Test fix:** `Human` writes one decimal above 10k (`115.3k`); the test had two.
- **Checked against the installed harnesses:** `claude --help` lists `--session-id <uuid>`, and `pi --help` lists `--session-dir <dir>`.

### Mutation spot-checks
- **Caught:**
  - UUID version bits
  - append vs truncate of the sessions log
  - the pi flag
  - per-message dedup
  - shrink re-read
  - partial lines
  - price
  - known-cost propagation
  - sources by id (rule 37)
  - inclusive since
  - negative price
  - backend turns
  - optional columns
  - by-model swap
- **Equivalent:** the early return when a file hasn't grown only saves an open; it reads 0 bytes either way.
- **Missed at first, now caught:** the turns view's agent filter and the agents view's unknown cost. Both were missing assertions (a `lacks` and a COST cell check).

### Retro
- A test that only checks a string is "in the view" can't tell rows apart: "$0.00" was on screen from another row. Rule 42: when a value is per row, assert the row's cell, not the screen.
- Layout changes go through the existing goldens. Here that steered the design (the crumbs line, optional columns) instead of re-blessing the goldens.

### Known limitations (backlog)
- **Wake reasons, task tokens, and budget and burn alerts** are cycle 17.
- **Only new sessions are counted.** Agents started before this build have no `sessions.jsonl` entry, so their turns aren't read until they restart.
- **Subagent (sidechain) turns** in Claude transcripts count toward the agent; they aren't split out.
- **Claude's `<cwd>` directory** under `projects/` isn't computed. aw globs `projects/*/<id>.jsonl`, which is safe because ids are unique.

---

## Cycle 17: token observability (part 2): wake reasons, task tokens, budgets

Spec: [token-observability](../specs/token-observability.md) §2 (wake reason), §3 (`w` in `:usage`, WAKE in turns, TOKENS on `:tasks`, burning rows) and §5 (budgets), with the decided defaults (alert only).

### Decisions made while planning
- **D75 The wake log** is `state/typed.jsonl`, one line per line aw types into a pane: `{at, agent, kind, detail, task}`.
  - **Kinds:**
    - `kickoff` and `restart` (the watcher's 👋/🔁);
    - `mail`, where detail is the pending mail kinds (sorted, unique, comma-joined, `-` for none) and task is the one task they name, if exactly one;
    - `work`, where detail is the first due task's state and task is its id;
    - `prompt`, from `aw prompt` and the TUI.
  - Written after the send succeeds. A failed write never fails the send; it's reported once in the watcher's output.
- **D76 Attribution:**
  - A turn's wake is the agent's last wake at or before the turn, labelled `kickoff`, `restart`, `mail: <kinds>`, `work: <state>` or `prompt`. Turns with no wake before them get `-`.
  - A turn's task is its wake's task, if it has one. Otherwise it's the one task the agent owns whose window holds the turn: from the first event that took it out of `new`, to its terminal event (or now). With none or several, there's no task.
  - Another agent's wakes never touch a turn (rule 37).
- **D77 Budgets:**
  - The settings are `daily_budget` (USD, 0 = off), `burn_alert` (tokens per minute per agent, 0 = off) and `burn_for` (default 5m).
  - The watcher gets `Usage func() ([]usage.Turn, error)`. It mails the human (`--kind status`) once per local day when today's known cost passes the budget (unknown costs are left out and said so). It mails once per episode when an agent's rate stays above `burn_alert` for `burn_for`, and the episode ends when the rate drops below.
  - The state lives in `watcher.json`. Nothing is ever paused.
- **D78 Views:**
  - `:usage` `w` toggles rows by wake (WAKE heading).
  - The turns view adds WAKE and TASK (optional columns).
  - `:tasks` adds TOKENS (optional).
  - An agent whose rate is above `burn_alert` shows `burning` in STATUS's parentheses. The snapshot carries `BurnAlert`.
  - `aw usage --by wake|task`.

### Plan
- **W1 `usage.Attribute`:**
  - Wakes for agent a (kickoff 9:00, mail review-request T-2 9:10, work in-review T-3 9:20, prompt 9:30) and one for b at 9:05.
  - Turns of a at 8:59, 9:01, 9:11, 9:12, 9:21 and 9:31 get the wakes `-`, kickoff, `mail: review-request` (×2), `work: in-review` and prompt, with the tasks `-`, T-1 (window), T-2, T-2, T-3 and T-1.
  - At 9:31 T-1 is the only open window: T-4 (9:25–9:28) has closed.
  - b's wake changes none of a's turns.
- **W2 the log:** it appends, skips junk lines, and reads back in order.
- **W3 the watcher logs** a kickoff, a mail nudge (kinds and task) and a work nudge (state and task) to the log it's given. A nudge that isn't sent logs nothing.
- **W4** `aw prompt builder-1 hi` logs `prompt`.
- **B1 the budget:**
  - Turns costing $25 today, with `DailyBudget` 20, mail the human once. A second tick sends nothing.
  - The next day, with new turns over budget, mails again.
  - Unknown-cost turns are left out, and the mail says how many.
- **B2 burning:**
  - The rate above the threshold sends no mail on the first tick. At `burn_for` later it mails once, and doesn't mail again.
  - It drops below, then stays above for `burn_for` again: a second mail.
  - Another agent's burn is separate.
- **C1** `aw usage --by wake` and `--by task`, from the fixture plus a typed log.
- **V1:**
  - `:usage` `w` gives WAKE rows.
  - The turns view shows WAKE.
  - `:tasks` shows TOKENS at 160 columns, and the golden at 100 is unchanged (optional).
  - A burning agent shows `(burning)`.
- **Existing tests touched (rule 38):** the TUI goldens (optional columns keep them); watcher tests that count files in `state/` (grep); `TestWatchOnce`'s output.

### Red
- W1, W2: against stubs, 2 failures on assertions.
- W3, B1, B2: against the new Watcher fields, 3 failures on assertions.
- C1 (`--by wake|task`) and W4: 2 failures on assertions.
- V1: 1 failure on an assertion.
- **Written after their code (no red, so mutations stand in):**
  - `TestWatchBudgetFromConfig` and `TestBudgetSettings` (the settings wiring): the `cfg-budget` and `budget-once` mutants are caught.
- Two tests failed for the test's own reasons, not the code's:
  - W3 reset the idle clock right before the tick, so no work nudge was due yet. The fix was tick, wait, tick.

### Green
- `usage`: `Wake` (`Label`), `LogWake`/`ReadWakes`, `Window`, `Attribute` (binary search per agent, wake task first, else the single window), and `ByWake`/`ByTask`.
- **Watcher:**
  - `logWake` after each successful send: kickoff/restart, mail (sorted kinds, the one task), work (state and task).
  - `spend`: the daily budget is mailed once per local day; unknown costs are left out and counted in the mail. Burning is tracked per agent episode in `watcher.json`.
  - `Report.Budget`, `Burning` and `WakeLogErr` are printed by `aw watch`.
- **CLI:**
  - `p.turns` (read, wakes, task windows from history: first `new` → x, until the terminal event) is shared by `aw usage`, the TUI backend and the watcher's `usageFeed`. The feed is nil unless a budget or `burn_alert` is set, so the watcher reads no transcripts otherwise.
  - `aw prompt` and the TUI prompt log `prompt`. A log failure only warns (stderr), or is silent in the TUI.
- **Config:** `daily_budget`, `burn_alert` and `burn_for`; negatives are errors.
- **TUI:**
  - `:usage` has `w` (a WAKE-headed resource) and `m`; both toggle back to agents.
  - Turns get WAKE and TASK (optional, with MODEL).
  - `:tasks` gets TOKENS (optional).
  - Agents' STATUS notes are combined: `busy (stalled 25m, burning)`.

### Mutation spot-checks
- **Caught (14 targets):**
  - attribution: window agent, ambiguous windows, the inclusive wake time, `Attribute` in the CLI;
  - the watcher: budget once a day, unknown cost left out, the burn episode reset, `burn_for`, the work wake, the single task;
  - wiring and views: the config wiring, the prompt wake, burning in the TUI, task tokens.
- **Missed at first:** the wake time boundary (no turn at the exact wake instant) and "one task only" (no mail naming two tasks). Both tests were added, and both mutants are now caught.

### Retro
- Two mutants were INVALID at first (removing a line left variables unused). Rule 43: when a mutant doesn't compile, rewrite it to keep the types (`_ = x`, `>= 0` for `> limit`) rather than drop it, or the target goes unchecked.
- Writing a test after the wiring happened twice in this phase. Both times a named mutation caught what the missing red would have, but planning the wiring test up front (rule 38's grep found where) is cheaper.

### Known limitations (backlog)
- **Task windows use the current owner,** so a reassigned task's earlier turns count for the new owner's window. Wakes that name the task are still exact.
- **Burning uses the 10-minute rate,** so a single huge turn can trigger it if it lasts past `burn_for`.
- **The watcher's usage feed re-reads the wake log and tasks every tick** (transcripts are incremental).
- **Sub-agent tokens:** pi's subagent extension runs `--no-session`, so its sub-agents are invisible to aw. Spec 4e covers this.

---

## Cycle 18: TUI v2b (part 1): personas, team, groups, nudges, restarts, marking

PLAN §7.2–7.3. Skins, `[ui]`, number-key scopes and `e` are cycle 19.

### Decisions made while planning
- **D79 `:personas`/`:pe`:**
  - One row per persona the team uses, plus the built-ins. Columns: PERSONA, RUNTIME, MODEL (its first harness), WORKSPACE, INSTANCES (agents with it), CAPS.
  - `enter` opens `:agents` filtered to that persona's agents (an anchored name regex).
- **D80 `:team`:** PERSONA, WANT (agents configured), RUNNING, EXITED, STOPPED. Scale requests wait for spec 4e (Q5); `+`/`-` aren't offered yet.
- **D81 `:groups`:** `@team` and one `@<persona>` per persona the team uses, as mail addressing resolves them. Columns: GROUP, MEMBERS. `enter` opens the members on `:agents`, and `m` composes to the group.
- **D82 `:nudges`:**
  - AGENT, STATUS, UNREAD, QUEUED (unread the watcher hasn't told it about), TOLD (unread it has), LAST WAKE (label) and AGO.
  - The data comes from `watcher.json` (`watch.Nudged`) and the wake log.
- **D83 RESTARTS and AGE on `:agents`** (optional columns):
  - RESTARTS is the starts in `sessions.jsonl` minus one.
  - AGE is the time since the last start.
  - Agents started before cycle 16 have no log, so they show `-`.
- **D84 Marking:**
  - `space` marks or unmarks the row and moves down. Marked rows show `✓ ` before their first cell. Marks are kept by key across refreshes and dropped when the view is left.
  - On `:agents`, `r`, `ctrl-d` and `m` act on the marked rows when any are marked: `Restart 2 agents (builder-1, reviewer)?`, then one call each, and the marks clear. `m` opens compose to all of them.

### Plan
- **U1 `:personas`:** builder shows INSTANCES 2 and its caps. `enter` shows builder-1 and builder-2, not reviewer.
- **U2 `:team`:** builder WANT 2, RUNNING 1, EXITED 1; reviewer 1/1/0.
- **U3 `:groups`:** `@team` has 3 members and `@builder` 2. `enter` on `@builder` shows only builders. `m` opens compose To `@builder`.
- **U4 `:nudges`:** the rows from `Snapshot.Nudges`.
- **U5:** RESTARTS and AGE appear at 160 columns, and the agents golden at 100 is unchanged.
- **U6 marking:**
  - mark two rows;
  - `r` asks about both, `n` calls nothing, and `y` restarts both;
  - the marks are gone afterwards;
  - `ctrl-d` the same;
  - `m` composes to both;
  - with nothing marked, `r` acts on the cursor row as before.
- **U7 completion:** `personas`, `team`, `groups` and `nudges`.
- **C1 backend `Load`:**
  - `Personas` (the built-ins), `Nudges` (QUEUED/TOLD from a watcher state file and unread mail), and agents' `Restarts`/`Started` from `sessions.jsonl`.
  - Rule 37: one agent's sessions don't count for another.

### Red
- U1–U7: 7 failures, all on assertions.
- C1: on its assertion, after a fixture fix. The first run failed in `aw up` because builders need a git repo, so the test now uses the main-only team (rule 23: check the fixture).

### Green
- **UI:**
  - `team.go`: `:personas`/`:pe`, `:team`, `:groups` and `:nudges`, plus `agentsOf` (an anchored regex, which tolerates a `✓ ` mark).
  - Marking in `tableView`: `marked`, `space`, `targets`, and `askBulk` with `App.onYes`. Marks clear on the UI goroutine when you answer yes, not in the async action (`make test` runs `-race`).
  - RESTARTS and AGE are optional columns on `:agents`.
- **Backend:**
  - `project.Personas` holds what `persona.Load` returned.
  - `personaRows` uses the first harness.
  - `watch.Nudged` reads the state file.
  - `nudgeRows` splits unread mail into queued and told.
  - Agents get `Restarts`/`Started` from `sessions.jsonl`.
- **Golden:** `agents.golden` was re-blessed for one change only: the hints gained `<space> Mark`, which moved two hints. The table body is unchanged.

### Mutation spot-checks
- **Caught:** clearing marks on yes, the persona filter, the team's EXITED count, the last start (not the first), the unmark toggle, and queued/told.
- **Missed at first:**
  - unmark: no test pressed space twice on one row;
  - queued/told: the fixture had 1 of each, so swapping them changed nothing (rule 37 again: asymmetric data).

  Both fixtures were fixed, and both mutants are now caught.

### Retro
- Symmetric fixtures hide swapped fields. Two of the last three cycles found one (cost per row, queued/told). Rule 44: give every pair of counters in a fixture different values.

### Known limitations (backlog)
- **`:team` can't request a scale-up yet** (spec 4e, Q5).
- **Groups are `@team` and the persona groups.** aw.toml has no custom groups yet.
- **Marking is only on `:agents`.** Bulk mail actions (mark read, delete) on `:mail` would use the same `targets`.

---

## Cycle 19: TUI v2b (part 2): skins, [ui], number-key scopes, `e` edit

PLAN §7.3 and §7.4.

### Decisions made while planning
- **D85 Skins:**
  - A flat YAML map from k9s-like keys to colours (0–255 or `#rrggbb`). The keys:
    - `body`, `frame.border`, `frame.title`, `frame.crumbs`, `views.table.header`;
    - `key`, `label`, `logo`, `dialog`, `flash.ok`, `flash.error`;
    - `status.idle|busy|waiting|error|stopped`.
  - `.aw/skin.yaml` wins over `$XDG_CONFIG_HOME/aw/skin.yaml` (or `~/.config/aw/skin.yaml`). A partial skin overrides only its keys.
  - An unknown key or a bad colour stops `aw tui` with the file and key named.
  - `ui.ApplySkin` sets the package styles and returns a restore function (for tests).
- **D86 `[ui]` in aw.toml:**
  - `refresh_ms` (default 1000, minimum 100)
  - `default_view` (a `:` command; an unknown one stops `aw tui`)
  - `favorites` (agent names; unknown ones are an error)
  - `headless`, `logoless`, `crumbsless`
- **D87 Number keys** on `:mail`, `:agents` and `:tasks`:
  - `0` clears the scope;
  - `1` is the human (`:mail` scope `human`; elsewhere it says so);
  - `2`–`9` are the favourites in order: `:mail` scope that mailbox, `:agents` filter to that agent, `:tasks` filter to rows naming it.
  - A key a view binds itself (`:usage` 1–4) wins. A number with no favourite says so.
- **D88 `e` edits:**
  - On `:personas`, the persona's file. A built-in is first copied, unchanged, to `.aw/personas/<name>.md`; an existing file is never overwritten.
  - On `:agents`, `aw.toml`.
  - The editor is `$VISUAL`, then `$EDITOR`, then `vi`. It runs as attach does (the TUI suspends).
  - Afterwards the flash says to restart the affected agents.

### Plan
- **K1:**
  - `ParseSkin` reads the keys.
  - An unknown key, or a colour of `300` or `#12`, is an error naming it.
  - `ApplySkin` changes `styles["busy"]` and `crumbStyle`, and restore puts them back.
- **K2 `LoadSkin(projectHome, userConfig)`:** the project's wins over the user's, neither gives the defaults, and a broken file is an error naming its path.
- **K3 Options:**
  - `Headless` drops the header (no `Project:`), `Logoless` drops the logo, and `Crumbsless` drops the crumbs line (no `<agents>`). The body grows by the lines saved.
  - `DefaultView: "tasks"` opens on Tasks.
  - `ValidView`.
- **K4 Numbers (favourites reviewer and builder-2):**
  - `:mail` with `1` gives `Mail(human)`, `2` gives `Mail(reviewer)`, `0` gives `Mail(all)`.
  - `:agents` with `3` shows only builder-2, and `0` shows all.
  - `9` flashes `no favourite 9`.
  - `:usage` with `1` still picks the hour.
- **K5 `e`:**
  - On `:personas` it calls `Edit("persona", "builder")` and execs. After it returns, a reload and a flash naming the restart.
  - On `:agents` it calls `Edit("config", "")`.
  - An Edit error flashes and execs nothing.
- **C1 `[ui]` parse and validation:** refresh_ms below 100 and an unknown favourite are errors.
- **C2 backend `Edit`:**
  - The persona built-in is copied byte for byte and the argv is `[$EDITOR, path]`.
  - A second edit doesn't overwrite a changed file.
  - The config edit opens `.aw/aw.toml`.
  - `VISUAL` wins over `EDITOR`, which wins over `vi`.
- **C3 `aw tui`:**
  - A bad `.aw/skin.yaml` is an error naming it.
  - `[ui] default_view = "nope"` is an error.
  - `[ui] default_view = "tasks"` gives a model whose first view is Tasks.
- **Existing tests touched (rule 38):** `ui.New` callers (Options grows, fields are optional), `TestFrameGolden` (the default options must render the same), and the CLI tui tests that capture the model.

### Red
- **K1–K5:** 5 failures, all on assertions (the stubs returned nothing).
- **C1:** red on its assertion.
- **C2 and C3** were written in the same step as `Edit` and the `aw tui` wiring. Mutations stand in for their red (below).
- **C2's first failure was the test's own mistake:** it set `EDITOR` after the backend had copied the environment.

### Green
- **Skins:**
  - `skin.go`: `ParseSkin` (rejects unknown keys and colours that aren't 0–255 or `#rrggbb`).
  - `LoadSkin`: the project's skin wins over the user's.
  - `ApplySkin` returns a restore function.
  - `ValidView`, and `App.Current`.
- **Options:**
  - Options gain DefaultView, Favorites, Headless, Logoless and Crumbsless.
  - When crumbsless, the bottom line appears only while a flash is showing.
- **Number keys:**
  - `resource.scope` handles the number keys: `:mail` sets the mailbox scope, `:agents` filters by anchored name, `:tasks` by a word match.
  - `numberScope` flashes when a favourite is missing or the view has no human rows.
- **`e` edits:** `e` on `:agents` edits aw.toml and on `:personas` edits the persona. `editedMsg` reloads and reminds you to restart.
- **Found by K4:** `:usage` ignored `1`–`4`, `m` and `w` when it had no rows, because every binding needed a cursor row. Fixed with `resource.noRow`, a set of binding keys that work on an empty table. A `binding` field would have broken every positional literal.
- **Config:** `[ui]` in config (refresh_ms ≥ 100, default 1000; favourites must be agents).
- **`aw tui`:** checks `default_view`, loads and applies the skin, and passes the `[ui]` options.
- **Backend `Edit`:**
  - The editor is `$VISUAL`, then `$EDITOR`, then `vi`. It's split into fields, so `code -w` works.
  - `personaFile` finds the file that defines the persona, else copies the built-in.
  - It refuses to overwrite a same-named file that defines another persona.
- **Golden:** `agents.golden` was re-blessed for one new hint, `<e> Edit aw.toml`.

### Mutation spot-checks
- **Caught:** editor fallback, favourites validation, the crumbs height, the colour range, the overwrite guard, and the favourite bound.
- **The overwrite guard and the favourite bound were missed at first:**
  - no test had a persona file named for another persona;
  - the test pressed `9` with 2 favourites, which an off-by-one also rejects. The test now presses `4`, the first number past the list.
- **Not caught: the skin being applied in `aw tui`.** The restore runs on return, and test renders have no colour profile. This is a known gap, covered by K1 for the mechanism.

### Retro
- When testing a bound, use the first value past it, not a far one (`4`, not `9`): the far one passes off-by-one mutants. This is rule 45.
- Adding a field to a struct that has positional literals spreads changes across files. Prefer a side map keyed by the existing identity.

---

## Cycle 20: qa's worktree follows the integration branch

PLAN §5: "The watcher fast-forwards it to the integration branch after each merge, so qa always tests what was actually merged."

The qa persona says to `git pull`, but `aw/qa/base` has no upstream, so that command fails today.

### Decisions made while planning
- **D89 Sync:**
  - For every agent whose persona has `qa` and a worktree that exists, aw fast-forwards the worktree to the integration branch's head.
  - Only when:
    - it's on its own `aw/<name>/base` branch;
    - it has no uncommitted changes to tracked files;
    - the move is a fast-forward.
  - Otherwise it leaves the worktree alone and gives the reason. qa might be mid-check, have its own commits, or be on another branch; aw never resets someone's work.
  - A worktree already at or ahead of the head is "up to date" and isn't reported.
- **D90 When:**
  - `aw merge` syncs right after a merge. Its output and the merged mail say "your worktree is now at X" or why it isn't.
  - The watcher also syncs on every tick, which catches merges done outside aw. It reports the moves, and reports a skip reason only when that reason changes (the reason is in its state, so a dirty worktree isn't reported every tick). Nothing is mailed from the watcher.
- **D91 The qa persona's text** changes from "Run `git pull`" to "aw fast-forwards it after each merge; if it can't (uncommitted changes or commits of your own), the merged mail says why".

### Plan
- **Q1:** `aw merge` with a clean qa worktree on base moves it to main's head. The output names qa, and qa's merged mail says the worktree was updated.
- **Q2:**
  - A dirty qa worktree is not moved; the merge still succeeds, and the output and mail say "uncommitted".
  - A qa worktree on another branch is not moved, and the reason names the branch.
  - A qa base with a commit of its own is not moved: "commits of its own".
- **Q3 (rule 37):** the builder's worktree is never moved by the sync.
- **Q4:** `aw watch --once` after a plain `git merge` on main moves qa and prints `synced qa`. A second tick prints nothing new.
- **W1:** the watcher reports the skip reason once, until it changes (fake SyncQA).

### Red
- Q1, Q2 (×3), Q4 and W1 all failed on assertions against the stubs. That includes the output check on all three Q2 subtests.
- W1 first failed to compile (a missing import in the test). That was fixed before the real red run.

### Green
- **`workspace.FastForward(dir, branch, ref)`** checks, in order:
  - it's on the branch, else "it's on X";
  - it's already up to date or ahead;
  - it has no commits of its own;
  - it's clean;
  - then it runs `merge --ff-only`.
- **`agent.Manager.SyncQA`** runs over existing worktrees of personas with `qa`.
- **`aw merge`:**
  - `syncNotes` runs after a merge;
  - the notes go into the merged mail's body and the command's output;
  - a sync error is reported there, and doesn't fail the merge.
- **Watcher:**
  - The watcher's `SyncQA` hook runs on every tick, before the agent loop.
  - `agentState.SyncSkip` makes a skip reason print once until it changes. A move, or an up-to-date result, clears it.
  - `aw watch` prints `synced qa's worktree to X` or `not syncing ...`.
- **The qa persona text no longer says `git pull`** (D91).

### Mutation spot-checks
- **Caught:** the clean check, the branch check, the qa-only filter, once-per-reason, and reset-on-move.
- **qa-only was missed at first.** The only non-qa worktree in Q1 was the builder's, on its task branch, so the branch check protected it anyway. Q1 now has builder-2's worktree clean on its base and behind main. That is rule 37 again: the "other data" has to be data the code would otherwise act on.

### Known limitations
- **A project whose `.aw/personas/qa.md` was copied by `aw init` keeps the old `git pull` line** until it's edited (`e` on `:personas`).
- **Watcher sync output goes only to `aw watch`'s pane.** Nothing is mailed, because a skip there means qa is busy, and the next merge's mail says it anyway.

---

## `aw restart` (asked for, 2026-12-06)

The human restarted coxswain by killing each agent's tmux session. `aw down` would have killed the `aw-watcher` session, and the TUI in its window 1 with it.

- **D92:**
  - `aw restart [agent...]` stops and starts the named agents, or every configured agent. Stopped agents are started too.
  - The watcher's session is never touched.
  - Every name is checked before anything is stopped.
  - One failure doesn't stop the others (D34).
  - Only the human can run it: an agent's `aw restart` with no names would kill its own turn.
  - `Manager.Restart` now holds the stop-then-spawn logic that the TUI's `r` used, so both share it.
- **Red:** `unknown command "restart"`, an assertion in the test.
- **Mutations:** all three caught: the name pre-check, the human check (rewritten to compile, rule 43), and stop-first.

---

## `:` suggestions (asked for, 2026-12-06: "its not obvious what commands are available")

- **D93:** typing `:` opens a dropdown under the command line listing every command, its alias and what it shows (`cmdList`). It narrows as you type.
  - After `mail `, it lists mailboxes, each with its persona.
  - `↑`/`↓` (or `ctrl-p`/`ctrl-n`) highlight an entry, and typing resets the highlight to the first match.
  - `tab` completes the common prefix, or takes the highlighted entry when there's nothing common to add or one was chosen. The old flash listing the matches is gone, because the list replaces it.
  - `enter` runs the highlighted entry, which is the first match unless you chose another. An argument or unknown name runs as typed. An empty line runs nothing unless you chose an entry.
  - The list scrolls to keep the highlighted entry in view on short screens.
  - `commands`, `cmdHelp` and `cmdKnown` are all derived from `cmdList`.
- **Red:** both tests failed on assertions.
- **Bugs found while making it green:**
  - `chosen` read the input after Enter had cleared it.
  - A typed alias beat a choice made with the arrows (`:t`, then `↓` to team, still ran tasks). The arrow choice now wins, and the typed-command check is gone.
- **Mutation checks:**
  - Caught: empty-enter, scroll, reset-on-typing (after a test was added) and the old typed-wins behaviour.
  - typed-wins first survived because no test chose with the arrows and then pressed enter on an alias. That gap hid the bug above.

---

## Cycle 21: coxswain phase A, part 1: config, reading Loops, `aw loop`, `aw who`

Specs: `docs/specs/coxswain-loops.md` §A1, A2, A4 and A6 (decided 2026-12-06), and phase B in `coxswain-remote-agents.md`.

### Decisions made while planning
- **D94 `internal/coxswain`:**
  - **`Runner`:** runs an argv (no shell) and returns stdout, or an error that carries stderr.
  - **`Client{Context, Namespaces, Selector, Kubectl, Cox, Run}`:**
    - `List()` runs `kubectl --context C get loops.coxswain.wattu.com -n NS -o json` once per namespace (`-A` when there are none), plus `-l` when a selector is set.
    - `Cox(ns, args...)` runs `kubectl-cox --context C -n NS args...`.
  - **`Loop`:** decoded into aw's own struct; a missing or unknown field is empty, never an error. Tokens come from `budget.promptTokens` + `budget.completionTokens`, and the cost from `budget.costUsd` (a string), empty when absent.
  - **`ValidName`:** DNS-1035, checked before any name reaches an argv.
- **D95 `[coxswain]` config:**
  - `context` is required, with no ambient default.
  - `namespaces`, `selector`, `poll` (default 15s), `kubectl`, `cox`.
  - `alert` (default `approval`, `failed`, `paused`, `suspicious`). The phase B keys are parsed now, used later.
  - No section means the feature is off.
- **D96 `aw loop`:**
  - `list [--json]`; `show`, `history`, `logs [--component]`, `plan` and `diff`, which pass through `kubectl-cox`.
  - `approve`, `reject --reason`, `pause`, `resume`, `retry` and `redeliver` are human-only (`$AW_AGENT` set: "loop approval is for the human", or "... for the human" for the others).
  - A loop is named `ns/name` or `name`. A bare name must be unique across the listed namespaces.
- **D97 `aw who`:** one line after the agents:
  - `coxswain (ctx): N loops — 1 awaiting approval, 1 failed, 2 running`;
  - or `coxswain: unreachable (<first line of the error>)`.

### Plan
- **X1 Decode:**
  - The real fixture (8 Loops from kind-coxswain) decodes with names, namespaces, phases and goals.
  - i284a-clone has 24403 tokens and `lastActivityTime` 2026-11-30T22:38:46Z. f48b-mount is Failed with reason SandboxFailed.
  - The synthetic fixture covers the other states: AwaitingApproval with planAttempt 2, Paused (from Implementing, with a reason), Delivered (branch, PR, cost, judge), VerifySuspicious, and an item with no status (phase "Pending").
- **X2 List argv:**
  - Exactly one `kubectl` argv per namespace, with `--context` always present.
  - `-A` when there are no namespaces; `-l sel` when a selector is set.
  - A runner error gives an error naming the context.
- **X3 `ValidName`:** refuses `-rf`, `a;b`, `A` and the empty name; accepts `f70-fork`.
- **C1 config:** the section is parsed with its defaults. An empty `context` is an error, and no section means nil.
- **C2 `aw loop list`** prints NAME, NS, PHASE, ITER, WAITING and AGE from a fake runner. `aw loop list` with no `[coxswain]` says it's not configured.
- **C3 `aw loop approve x`** as an agent fails and runs nothing. As the human it runs the exact argv: `kubectl-cox --context C -n NS approve x`. `reject` without `--reason` fails. A hostile name runs nothing.
- **C4 `aw who`:** the summary line, the unreachable line, and nothing when the feature is off.

### Red
- **X1–X3:** red on assertions against stubs. The first compile failed because a field and a method were both named `Cox`; the fields are now `KubectlBin` and `CoxBin`.
- **C2–C4:** red on assertions (`aw loop` existed but did nothing).
- **C1 (config):** written in the same step as the code; the mutation check stood in for red.

### Green
- `internal/coxswain`: `Decode`, `Client.List`/`Cox`, `ValidName`, `Loop.Waiting`/`PhaseLabel`.
- `Deps.Run` is the seam for kubectl and kubectl-cox. Tests run a fake cluster keyed by argv (`env.cluster`, `env.ran`).
- `aw loop`: `list`; `show`, `history`, `plan`, `diff` and `logs`; and the human-only `approve`, `reject --reason`, `pause`, `resume`, `retry` and `redeliver`.
- `aw who` ends with the coxswain line.
- **One finding while making it green:** cobra rejects `-rf` as an unknown flag before `ValidName` sees it. That is also safe; the test passes it after `--` so the name check itself is tested.
- **Smoke test against kind-coxswain:** `aw loop list` showed the 6 `samples` Loops, `aw loop history f70-fork` passed through, and `aw who` printed "6 loops — 1 failed, 5 done".

### Mutation spot-checks
- **Caught:** conditions count only when `True`, the human check, the reason check, the context requirement, and the 63-character limit.
- **`pending` was missed at first:** no fixture had a status present with an empty phase, which is what a freshly created Loop looks like. Now caught.

---

## Cycle 22: coxswain phase A, part 2: `:loops` in the TUI

Spec §A3.

### Decisions made while planning
- **D98 Snapshot:** gains `Coxswain` (the context, "" = off), `Loops` and `LoopsErr`.
  - The backend lists Loops at most once per `poll`, and caches them between TUI refreshes.
  - An unreachable cluster sets `LoopsErr`. It never fails `Load`, so the rest of the TUI keeps working.
- **D99 `:loops` (alias `:lo`):**
  - Columns: NAME, NS, PHASE, ITER, WAITING, TOKENS, COST, PR, ACTIVE, AGE.
  - Rows are coloured by phase: running phases busy, AwaitingApproval and Paused waiting, Failed error, Succeeded stopped.
  - Read keys (anyone): `enter`/`d` describe, `h` history, `l` agent logs, `v` plan and `D` diff open text views over `kubectl-cox`.
  - Action keys:
    - `a`: approve, only when AwaitingApproval; asks first.
    - `x`: reject; the reason prompt is the confirmation, and an empty reason runs nothing.
    - `z`: pause or resume, by phase; asks first.
    - `T`: retry, only when Failed with SandboxFailed; asks first.
    - `Y`: redeliver, only when Succeeded and not delivered; asks first.
    - `o`: flashes the PR URL.
  - A key that doesn't apply says why and runs nothing.
  - With no `[coxswain]`, `:loops` flashes "coxswain is not configured (add [coxswain] to .aw/aw.toml)" and doesn't open.
- **D100 Footer:** to the left of the token figures it shows `Loops: 3 (1 awaiting)`, or `coxswain: unreachable` when the cluster can't be reached. Nothing is shown when the feature is off.
- **Backend `Loop(ns, name, args...)`:** runs `kubectl-cox` and returns its output.
- **Not now: switching log components with `1`–`4` inside the log view.** `l` shows the agent component, and the other components are available with `aw loop logs --component`. This is a known limitation.

### Plan
- **L1:** `:loops` shows the five synthetic Loops with PHASE, WAITING, COST and PR cells. Row styles are checked by name, and `:lo` is the alias.
- **L2 keys:**
  - `a` on `awaiting` asks, and `y` runs `approve`. On `paused`, `a` runs nothing and says why.
  - `x` with an empty reason runs nothing; `x` with "no" runs `reject --reason no`.
  - `z` on `paused` asks to resume.
  - `T` on a Loop that isn't failed says why.
  - `d` opens describe through `Loop`.
- **L3:** off (flash, nothing opens). The footer shows `Loops: 5 (1 awaiting)`, and `coxswain: unreachable` when `LoopsErr` is set.
- **C1 backend:**
  - Load lists once within a poll interval, and again after it.
  - The cluster error is in `LoopsErr`, and `Load` still succeeds.
  - `Loop` runs `kubectl-cox --context kc -n samples history paused`.

### Red
- **L1–L3:** red on assertions.
- **C1:** red on its assertion; `Load` left the coxswain fields empty.

### Green
- **UI:** `loops.go` adds `loopsRes`, `newLoopText`, `loopRead`, `loopAct` (eligibility, then ask) and `loopLine`.
- **Commands:** `:loops`/`:lo` is in `cmdList` and refuses to open when coxswain is off.
- **Footer:** the coxswain part comes before the token figures.
- **Backend:** `loadLoops` keeps a cache with `loopsAt` and `loopsErr`. Stale rows stay visible while the error shows. `Loop` checks both names before running.
- **Found by L1: `:lo` ran `:log`.** D93 runs the highlighted suggestion, and `log` sorts before `loops`. Exact name or alias matches now sort first. Rule 38: the D93 tests still pass.
- **Wrong test expectation:** the tokens cell is `1.20k` (`usage.Human`), not `1.2k`.
- **Found by the real-tmux smoke test:**
  - The problem: `tmux send-keys ':loops'` arrives as one KeyRunes message of six runes, so `:` never opened command mode. A fast terminal or ssh can do the same.
  - The fix: in normal mode, a multi-rune burst that isn't a bracketed paste is replayed one rune at a time.
  - TestKeyBurst was red, then green. Real tmux then opened `:loops` from a burst.
- **Smoke test against kind-coxswain:** the 6 `samples` Loops were listed with tokens and ages, `h` showed the history, and the footer read `Loops: 6`.

### Mutation spot-checks
- **Caught:** the poll cache, the approve gate, exact-first.
- **`retry-reason` was missed at first:** no fixture had a Failed Loop with a reason other than SandboxFailed. The test now has one of each, and it's caught.

### Known limitations
- The log view can't switch components (`1`–`4`). Use `aw loop logs --component`.

---

## Cycle 23: coxswain phase A, part 3: the watcher mails Loop events

Spec §A5.

### Decisions made while planning
- **D101 Watcher fields:**
  - `Loops func() ([]coxswain.Loop, error)`, which is nil when coxswain is off;
  - `LoopAlerts` (the configured alert kinds);
  - `LoopPoll`, so the watcher lists at most once per poll.
- **D102 Events, each keyed by Loop (`ns/name`):**
  - `approval:<iteration>:<planAttempt>`
  - `failed:<reason>`
  - `paused:<reason>:<iteration>`
  - `delivered`
  - `suspicious:<iteration>`
- **D103 What gets mailed:**
  - Each new event that's in `LoopAlerts` mails `human` (kind `status`) once. Events not in the list are still recorded, so turning a kind on later doesn't mail its old events.
  - The first pass after the feature is enabled records every current event without mailing (`loops_init` in `watcher.json`).
  - A Loop that's gone is forgotten.
  - A list error prints once per outage (`Report.LoopsDown`) and mails nothing. The next successful list ends the outage.
- **D104 The mail:**
  - The subject is `loop <name>: <event>`, made one printable line of at most 60 characters.
  - The body gives the goal (as text), the event's details, and the command to act on it, e.g. `aw loop approve samples/x` or `:loops`.

### Plan
- **W1:**
  - The first pass with 5 Loops in various states mails nothing.
  - Loop `awaiting` re-plans (planAttempt 3): one mail, whose subject contains `awaiting approval` and whose body names `aw loop approve samples/awaiting`.
  - The next pass mails nothing. A watcher restart (new Watcher, same state file) mails nothing.
- **W2:** a new Loop that goes Failed/SandboxFailed mails `retry`. Paused mails. With `LoopAlerts = [approval]`, a newly Failed Loop is recorded but not mailed.
- **W3:** a list error is reported once across two passes, then cleared when listing works again. Nothing is mailed.
- **W4:** a goal with control characters and 200 characters gives a one-line subject of at most 60 characters.
- **W5:** listing only happens once per `LoopPoll`.
- **C1:** `aw watch --once` with `[coxswain]` wires `Loops` and mails human about a Loop event from the fake cluster.

### Red
- **W1–W5:** red on assertions.
- **C1:** red on its assertion (no output). Its first green run failed on the test's own helper: `e.latest("human")` reads as an agent, so the test now reads as the human.

### Green
- **Watcher:**
  - `watchLoops` runs once per `LoopPoll`.
  - `loopEvents` builds the events of D102. Each body names the next command.
  - `subjectLine` strips control characters (C0 and C1), squeezes spaces and cuts at 60 runes.
  - State: `loops`, `loops_init`, `loops_down` and `loops_at` in `watcher.json`.
- **`aw watch`:** wires `cx.List`, `Alert` and `Poll` when `[coxswain]` is set. It prints `mailed human: ns/name kind` and `coxswain unreachable: ...`.

### Mutation spot-checks
- **Caught:** the first-pass silence, outage-once, and recording before the kind filter.
- **`forget` was missed at first:** no test deleted a Loop. W2 now deletes one, then recreates it under the same name, and the recreated Loop alerts again.

---

## Cycle 24: coxswain phase B, part 1: remote team members exist

Spec: `docs/specs/coxswain-remote-agents.md` D-B1. Dispatch (D-B3) and events (D-B4, D-B5) come in the next cycles.

### Decisions made while planning
- **D105 Config:**
  - `[[agent]]` gains `runtime = "coxswain"` (the only agent-level runtime for now) and `template`, which defaults to the persona's name.
  - A coxswain agent needs `[coxswain]` with `repo` and `git_remote`. Any other runtime value is an error.
  - `config.Agent.Remote()`.
- **D106 The manager and the watcher:**
  - `Up` skips coxswain agents. `Spawn` on one returns `ErrRemote` ("runs on coxswain: it has no session").
  - `Status` gives `State: remote`.
  - The watcher skips `remote` agents entirely: no kickoff, nudges, supervision or work nudges.
  - `aw restart` with no names skips them. Naming one is an error.
- **D107 No pane:** `aw prompt`, `aw peek`, `aw attach` and the TUI's pane, prompt and attach refuse a coxswain agent with "<name> runs on coxswain: it has no pane (its work is a Loop: aw loop list)".
- **D108 Status from Loops:** `coxswain.AgentStatus(loops, agent)` uses the Loops labelled `agent-watch/agent=<agent>`:
  - `busy`: any Loop in Pending, Planning, Implementing, Verifying or CleaningUp;
  - else `waiting`: any in AwaitingApproval or Paused;
  - else `error`: the newest one Failed;
  - else `idle`.

  `aw who` and `:agents` show it, with RUNTIME `coxswain`. An unreachable cluster shows `?`.

### Plan
- **R1 config:**
  - `runtime = "coxswain"` parses, with Remote and the default template.
  - Without `[coxswain]` it's an error naming `[coxswain]`; with `[coxswain]` but no repo, an error naming `repo`.
  - `runtime = "codex"` is an error.
- **R2 manager:** `Up` creates no session for `cox-builder-1`, and `Spawn` returns ErrRemote. `Status` shows `remote`, and the local agents are unaffected (rule 37).
- **R3 `AgentStatus`:** each case, including that only Loops labelled for this agent count (rule 37).
- **R4 CLI:**
  - `aw who` shows `cox-builder-1  builder  remote  busy  coxswain`.
  - prompt, peek and attach refuse with "runs on coxswain".
  - `aw restart` with no names restarts the local agents and not the remote one; `aw restart cox-builder-1` fails.
- **R5 watcher:** with unread mail for `cox-builder-1`, a tick nudges nothing and kicks off nothing.

### Red
- **R1 and R3:** red on assertions (R1 on "unknown keys: agent.runtime").
- **R2:** red on its assertion: `Up` tried to start the remote builder.
- **R4:** its first run failed in the fixture, because the default team needs git (rule 23). With a main-only team it was red on `aw up` starting the remote agent.
- **R4b (the TUI backend):** red on its assertion.
- **R5 was green from the start:** a remote agent counted as stopped, and the watcher ignores stopped agents. It stays as a guard.

### Green
- **Config:** `config.Agent.Runtime`/`Template`/`Remote()` and the validation.
- **Manager:** `Spawn`, `Restart` and `Up` skip or refuse remote agents (ErrRemote). `Status` reports them as `remote`.
- **Watcher:** skips `remote`.
- **CLI:**
  - `hasPane` is shared by prompt, peek, attach and the TUI's pane and prompt.
  - `aw restart` with no names skips remote agents.
  - `aw who` uses `remoteStatuses`, which lists once per command.
  - The TUI backend sets remote rows' status from the cached Loops, or `?` when the cluster can't be reached. That fix-up has to run after the agent rows are built: its first placement ran before them and changed nothing.
- **`coxswain.AgentStatus`** and `AgentLabel`.

### Mutation spot-checks
- **Caught:** up-skip, the label filter, newest-first, and restart-skip.
- **`watch-skip` survives, and the mutant is equivalent:** without the skip, a `remote` agent matches no watcher state case, so nothing is done to it. The skip stays as an explicit guard for when the watcher gains new per-agent work.

---

## Cycle 25: coxswain phase B, part 2: dispatching tasks to remote agents

Spec D-B3. Target: the homelab cluster (context `default`, namespace `aw-coxswain`, secrets `aw-model` and `git-cred`, repo papawattu/coxswain), set up 2026-12-06.

### Decisions made while planning
- **D109 `internal/remote.Dispatcher`:** `Pass(loops)` runs on each watcher Loop poll, given the Loops just listed.
  - **Which tasks:** for each remote agent, its tasks in `assigned` are dispatched in ID order, while it has fewer than `max_loops` active Loops (labelled for it, not Succeeded or Failed).
- **D110 Dispatching a task** is `Board.Start(agent, id, hook)`; the hook does the work, so if any step fails the task stays `assigned`:
  1. The base is the integration branch's head in the main checkout. aw force-pushes it to `refs/heads/aw/<agent>/<T-n>-base` on `git_remote`. aw owns that ref.
  2. The manifest is the template `.aw/loops/<template>.yaml` (a partial Loop: agent, verify, loop and policy settings), with aw's fields set on top. A template can't override them:
     - `metadata`: name `<agent>-<t-n>-<round>`, the namespace (the first of `namespaces`), and labels `agent-watch/project`, `agent-watch/task` and `agent-watch/agent`;
     - `spec.goal`: "T-n: title", then the body with any ```` ```checks ```` block removed;
     - `spec.workspace`: repo, ref = the base branch, gitCredentialSecret = `git_secret`;
     - `spec.delivery`: mode PullRequest, baseBranch = the integration branch, branchPrefix `aw/<agent>/`;
     - `spec.approval.mode`: Manual (Q3: the human approves every plan);
     - `spec.verify.acceptanceChecks`: the lines of the ```` ```checks ```` block, if there is one.
  3. The manifest is written to `.aw/state/loops/<name>.json` and created with `kubectl --context C -n NS create -f <file>`. aw creates Loops; it never edits or deletes them.
  4. `task.Branch` is the delivery branch, `aw/<agent>/<loop-name>`.
- **D111 Problems** are keyed `<task>: <message>` (no template, a push failure, a create failure). The watcher mails the human once per key.
- **D112 Guarding the other paths:**
  - `aw loop template` prints a starter template.
  - `aw task start` on a remote agent's task refuses: "the watcher starts cox-builder-1's tasks".
  - `[coxswain] namespaces` must be set when there's a remote agent.

### Plan (real git with a bare repo as the remote; a fake cluster)
- **D1:** one Pass creates the base ref at main's head on the remote, and one Loop file with every D110 field and the template's agent settings kept. The `kubectl create` argv is exact. T-1 is in-progress, started by cox-builder-1, on branch `aw/cox-builder-1/cox-builder-1-t-1-1`.
- **D2:** a second Pass, with that Loop now listed as Planning, creates nothing. T-2, assigned too, waits while T-1's Loop is active, and is dispatched once that Loop is Succeeded.
- **D3 (rule 37):** a local builder's assigned task, and cox-builder-1's in-progress task, are left alone.
- **D4:** with no template, the problem names `.aw/loops/builder.yaml` and `aw loop template`, nothing is pushed or created, and T-1 stays assigned. A failed `kubectl create` also leaves T-1 assigned, with the problem reported.
- **D5:** a template with `approval.mode: Auto`, `delivery.mode: None` and its own goal still gets Manual, PullRequest and the task's goal.
- **C1:** `aw watch --once` dispatches through the fake cluster and prints `dispatched T-1`. `aw loop template` prints a starter. `aw task start` on a remote task is refused.

### Results
- **Red, all on assertions:** D1–D5 against a stub `Pass`; the watcher's mail-once test; and C1, where `aw task start` was accepted.
- **Two test-harness bugs fixed on the way:**
  - The fake runner looked for `create` at argv[3]; it is argv[5], after `-n ns`.
  - A side-branch commit used `git add .`, which committed `.aw` onto it, so checking main back out deleted the template.
- **Mutation checks (13).** The first run left 4 survivors and 2 runs that didn't apply. Each was fixed with a test:
  - assigned-only, round and force are now caught by TestDispatchNextRound: an in-progress task is left alone; round 2 gets `-2`; a stale base ref is overwritten.
  - remote-only: a local builder's task now has to produce no problem either, which catches it.
  - branch and refuse were rewritten so they apply; both are caught.
  - All 13 are now caught.
- **Checked against the real Loop CRD** on the homelab cluster:
  - The starter template said `engine`, which isn't a field. It is `harness`, and it's now a comment, since empty means the reference runner.
  - `modelEndpoint` is `host:port`, as coxswain's samples use.
  - A dispatcher-shaped Loop passed `kubectl create --dry-run=server` in `aw-coxswain`.
- **D113 config:** `[coxswain] namespaces` is required once there is a remote agent (D112). Three older fixtures gained `namespaces`; a config case asserts the new message.

---

## TUI fixes (user report, 2026-12-06): the empty tasks view, and remote builders missing

- **"In the task view it's empty, I have to press esc to see the tasks".** `t` on an agent row pushed the tasks view with a text filter of the agent's name.
  - On an agent with no tasks (the cursor's first row, architect), that gave an empty table titled `Tasks(/architect)[0]`, and `esc` cleared the filter.
  - The text match was also wrong: `builder-1` matched `cox-builder-1`'s tasks.
  - **D115:** `t` now scopes the view to the agent by name, showing the tasks it owns or reviews, titled `Tasks(builder-1)`.
  - Any empty table now says why: "<agent> has no tasks (esc goes back)", or "nothing matches /<f> (esc clears the filter)".
- **"I want to see all the builders, local and remote".** The TUI loaded aw.toml once at startup, so a TUI started before `cox-builder-1` was added never showed it.
  - **D114:** the backend reloads the project when aw.toml's mtime changes.
  - A config that fails to load keeps the last good one, and the footer shows "aw.toml not reloaded: <error>".
- **Tests.** TestAgentTasks went red on its first assertion, and TestTUIBackendReloadsConfig red on "after the edit". TestTasksView's old `Tasks(/builder-1)` title was updated to the new one.
- **Mutants:** reviews, scoped, empty, reload, swap and cfgerr are all caught.

---

## Cycle 26: coxswain phase B, part 3: Loop results become task moves (D-B4, D-B5)

### Decisions made while planning
- **D116 The current Loop** for a remote agent's task is the one with the highest round, among the Loops labelled for that agent and task.
  - coxswain names the delivery branch `<prefix><loop>-<uid[:8]>` (`deliverBranchName`), so aw learns the branch from `status.delivery.branch` and never guesses it.
  - Dispatch now leaves `task.Branch` alone. Round 1 has no branch until delivery; a fork keeps the branch it was forked from.
- **D117 Delivered** (the current Loop has Delivered=True and the task is in-progress):
  1. aw fetches `+<branch>:<branch>` from `git_remote`.
  2. It sets `task.Branch`.
  3. It sends `review-request` from the agent to the task's reviewer, through the mail store, so the task guard moves the task to in-review. The body names the branch, the PR, the Loop and the judge summary.
  - A task with no reviewer is a problem, and isn't moved.
- **D118 Failed** (the current Loop is Failed and the task is in-progress): the agent sends `blocked` to the task.manage holders (the orchestrator), with the reason.
  - A `SandboxFailed` reason also names `aw loop retry <loop>` for the human.
- **D119 Changes requested** (the task is in changes-requested and the current Loop has finished): if the task has had fewer than `max_rounds` forks, the next round is dispatched:
  - `workspace.ref` is the task's branch (the delivered one), and no base is pushed;
  - the goal is the task's goal, then "Review feedback to address:", then the body of the latest `changes-requested` mail in the agent's mailbox.

  Otherwise the agent sends `blocked` to the orchestrator: "changes requested after N review round(s); max_rounds is N".
- **Repeats:** the task's state does the deduplication. Each move takes the task out of the state that triggered it.

### Plan (a real bare remote; mail through a store whose guard moves tasks)
- **E1:** delivered → the branch is fetched locally at the delivered commit, T-1 is in-review with Branch set, and the reviewer has a review-request from cox-builder-1 naming the branch, PR and judge summary. A second Pass sends nothing.
- **E2:** failed with SandboxFailed → T-1 is blocked, and the orchestrator has `blocked` mail with the reason and `aw loop retry cox-builder-1-t-1-1`.
- **E3:** changes-requested ("Rename the flag") → round 2's Loop has ref = the delivered branch and the goal with the feedback; the base ref is unchanged. With max_rounds=1, a second changes-requested blocks T-1 instead.

### Results
- **Red, on assertions:**
  - The old Branch expectation in TestDispatch.
  - E1/E2: a pass did nothing.
  - E3: changes-requested was refused while in-progress, because nothing had moved the task to review.
- **Fixes on the way:**
  - The test team needed a reviewer agent ("unknown recipient").
  - `Board.update` only saves when history grows, so `SetBranch` (new) records a `branch <name>` event, keeping the state.
- **The watcher's `Remote` hook now also returns moves.** `aw watch` prints "T-n: review-request (from its coxswain Loop)".
  - C2 extends TestWatchDispatches: a delivered Loop in the fake cluster leaves T-1 in-review with Branch set.
- **Mutation checks (10):**
  - The first run left one survivor, `latest`: feedback was picked by date, but only one mail ever mattered. E3 now runs three rounds, and round 3 must carry "Add a test." and not round 1's "Rename the flag".
  - Three mutants didn't compile (unused variables). They were rewritten as `<`, `if false` and `moved[:0]`.
  - All are now caught.
- **D120 (a separate commit, 388572a):** the user hit `l` on a Verifying Loop and got a kubectl NotFound for the sandbox pod.
  - `l` now follows the phase: agent, then verify (Verifying), then deliver (Succeeded).
  - A NotFound is explained ("the agent pod is gone: the Loop is …").

---

## TUI fix (user report): killing an agent gave no feedback (D121)
- **The report.** After `y` on "Kill builder-1?", the TUI showed nothing until the kill finished. A graceful stop can take seconds, so it looked as if nothing happened.
- **D121:** answering yes shows "Killing builder-1…" on the crumbs line until the action reports. The result's flash ("killed builder-1", or the error) then replaces it.
  - Bulk questions read "Killing 2 agents (a, b)…".
  - Other questions use their own wording with "…" in place of "?".
- **The test:** TestActionInProgress went red on "Killing builder-1…". It checks the line is still there an hour later, so it isn't a timed flash, and that it's gone once the result arrives.
- **Mutants:** show, clear and set are all caught.

---

## Cycle 27: retrying a remote task whose Loop failed (D122)

The gap: when a remote task's Loop fails, D118 blocks the task. When the human unblocks it, the task returns to in-progress, and the next pass sees the same failed Loop and blocks it again. A Loop that failed for infrastructure reasons (T-18: `VerifyInfraFailed` after the verify canary step overran its Job deadline) could never be re-run from aw, and `kubectl cox retry` only takes `SandboxFailed`.

- **D122 Unblocking means "run it again".** The trigger: a remote agent's task is in-progress, its current Loop is Failed, and its last history event is `unblock`.
  - The next pass dispatches a new round, `<agent>-<task>-<n+1>`, from a fresh base at main's head. A failed round delivered nothing to build on.
  - It goes through `Board.Retry` (new): only from in-progress; it runs the hook under the lock, and records `retry`, staying in-progress.
  - max_loops applies as for any dispatch.
  - If the new round fails too, D118 blocks the task again.

### Plan
- **E4:** a failed round 1 leaves T-1 blocked. The human unblocks it, and one Pass dispatches `cox-builder-1-t-1-2`, pushing a base. A second Pass with round 2 active does nothing. Round 2 failing blocks T-1 again, and the orchestrator gets a second `blocked` mail.

### Results
- **Red:** E4 was red on its retry assertion: the pass blocked T-1 again.
- **Fix:** `Board.Retry` was added, plus a remote case ahead of D118: in-progress, current Loop Failed, last event `unblock`.
- **Mutation checks:** retry, lastevent and record were caught. maxloops survived at first, because nothing else was running. E4 now has another of the agent's Loops active on the first retry pass, and the retry has to wait; maxloops is now caught.

---

## TUI fix (user request): attach from the pane view (D123)
- **The request.** "in the tui on pane view I should be able to jump into the tmux session with same shortcut key". `s` attached only from an Agents row. In an agent's pane it did nothing.
- **D123:** `s` in a pane view attaches to that pane's agent. It uses the same `attach` as the Agents row, so a stopped or remote agent's error is flashed the same way. Detaching returns to the pane, and esc still goes back to the list. The pane's hints list `s Attach`. Other text views (describe, message, diff) ignore `s`.
- **The test:** TestAttachFromPane opens the *second* agent's pane, so attaching the first row's agent would fail. It went red on "s in builder-2's pane: cmd=false". It also checks detach returns to the pane, that esc goes back, and that `s` in a describe view attaches nothing.
- **Mutants:** attach (no command), panecheck (attach from any text view) and hint are all caught.

## TUI fix (user request): a key to come back from an attached agent (D124)
- **The request.** "esc should get me back to previous view", after jumping into an agent's session with `s`.
  - esc can't do it: Claude Code and pi use esc to interrupt the agent.
  - The user chose C-q, which no agent uses. Before this, the only way back was tmux's `C-b d`.
- **D124:** `tmux.AttachArgs` (used by `aw attach` and the TUI's `s`) adds two tmux commands ahead of `attach-session`:
  - It binds C-q, with no prefix, to detach-client on aw's private server.
  - It sets the session's status-right to "C-q: back to aw".
- **The catch.** The TUI runs in `aw-watcher` on the *same* server, and its client gets keys first. A plain binding would detach the TUI's own client.
  - So the binding is `if-shell -F '#{==:#{client_session},aw-watcher}' 'send-keys C-q' detach-client`. In the watcher session the key is passed on to the nested client, which then detaches.
  - Doing the binding as part of the attach means servers that are already running get it too, with no restart.
- **The tests:**
  - TestIntegrationDetachKey uses real tmux. An outer server stands in for the user's terminal and is attached to `aw-watcher`, which runs the nested attach. Typing C-q into the outer server must leave only the watcher's client attached.
  - TestAttachDetachKey checks that `aw attach` execs exactly these args.
- **A bug the real test caught.** My first try set the status line with `set-option -t =aw-qa`. tmux 3.5a answers "no such session" to that, so the whole attach would have failed; `=aw-qa:` is the right target. The `target` mutant restores the bug, and TestIntegrationDetachKey and TestE2ETUI catch it.
- **Mutants:** target, watchercheck (outer detaches), nodetach and hint are all caught.

## TUI (user request): tab toggles agents and Loops (D125)
- **The request.** "use tab to toggle between the agents / loops".
- **D125:** in normal mode, tab on the Agents table runs `:loops`, and tab on the Loops table runs `:agents`.
  - Going through `run` means the same checks apply. Without `[coxswain]`, tab from agents flashes "coxswain is not configured" and stays put.
  - The stack is reset, as with `:`.
  - Tab elsewhere does nothing. In command mode, it still completes.
  - The global help lists `tab Agents/Loops`.
- **The test:** TestTabTogglesAgentsLoops went red on "tab from agents: Agents". It also checks tab back, tab in tasks, and tab with no coxswain.
- **Mutants:** back, nocheck (switching without the coxswain check) and anyview are all caught.

---

## Cycle 28: cleaning up old Loops, and aw loop purge (D126)

- **The request.** "clean up old loops automatically and have a purge option". Every round of every remote task leaves a finished Loop, and its PVC and pods, on the cluster until someone deletes it by hand.
- **The trap.** The dispatcher counted a task's rounds from its Loops on the cluster, for the next round's name and for max_rounds. Deleting old rounds would have reset that count. It also needs a task's latest Loop to retry it (D122), to fork it after changes are requested (D119), and for redeliver.

### D126
- **What can go.** A Loop that is:
  - aw's own: labelled with this project and an agent;
  - finished: Succeeded or Failed;
  - and either replaced by a later round of its task, or its task is closed, accepted, rejected, or gone.

  An open task's latest round stays.
- **The watcher** deletes these once they've been finished for `[coxswain] loop_retention` (default 24h). Age counts from the Loop's last activity, falling back to its creation time.
  - It deletes with `kubectl delete --wait=false`, and remembers what it deleted so that a Loop coxswain is still cleaning up isn't deleted again.
  - The report says "deleted old Loop X".
  - A failed delete is mailed to the human once, as "couldn't delete old Loop X".
- **`aw loop purge`** (human only) deletes the same Loops now, whatever their age.
  - `--dry-run` lists them.
  - `--all` also deletes open tasks' finished latest rounds; aw then can't retry or redeliver those. A running Loop is never deleted.
- **Rounds** are now the higher of the Loops listed and aw's own manifests in `.aw/state/loops` (`<agent>-<t-n>-<round>.json`). Those are never cleaned up, so a deleted round still counts toward the next round's name and toward max_rounds.
  - A failed `kubectl create` now removes its manifest, so it isn't counted as a round.
  - A changes-requested task whose rounds were all purged still forks, as the next round.
- **D94 changes:** aw now deletes Loops as well as creating them, but only its own and only finished ones. coxswain's `Client.Delete` is the only path.

### Tests
- C1 TestCleanupOldLoops covers:
  - what goes: a replaced round, a closed task's Loop, a gone task's Loop;
  - what stays: an open task's latest round, a young replaced round (created 49h ago, active 1h ago, so only its activity time keeps it), a running Loop, another project's Loop;
  - the kubectl argv;
  - no second delete.
- C2 TestRoundsSurviveCleanup: with earlier rounds missing from the cluster, the next round is still t-1-3, and max_rounds still blocks.
- C3 TestPurge covers dry-run, purge, `--all`, a running Loop kept, and a fork with every round purged.
- TestDispatchProblems: after a failed create, the next try is still round 1.
- C4 TestLoopPurge (CLI) covers human-only, `--dry-run`, deleting, and "nothing to purge".
- C5 TestWatchCleansUpLoops (CLI): `aw watch --once` with the default retention deletes a Loop finished 25h ago, but not one finished 2h ago.
- TestRemoteDispatchReport: Deleted reaches the report, and a delete problem is mailed as such.

### Results
- **Red:** I wrote the remote tests and the code together. The tests need the new Dispatcher fields and Purge to compile, so they were never seen red on an assertion. The mutants below stand in as the evidence that each test can fail. C4 went red on its assertion ("aw loop purge" was not a command).
- **Mutants caught:** project, finished, memo, recorded, prevdone, remove, all, replaced, keep, wired, human, dryrun, report.
  - **active** survived at first: the fixture made every Loop's creation an hour before its last activity, so age-from-creation kept the young Loop too. The fixture now creates Loops 48h before their activity, and active is caught.
  - **wiredel, keepwire and default** survived until C5 was added.
  - **delmail** survived until the test checked the mail body as well as the subject.

---

## Cycle 29: stuck and missing Loops, and failed deliveries (D127, D128)

- **The gap.** Two failures on 2026-12-06 that aw didn't notice, both needing a person to step in:
  - T-22's Loop sat in Implementing forever. coxswain kept re-reading an empty claim; T-24 is filed against coxswain.
  - T-18's and T-23's deliveries failed on the deliver/egress-proxy race (T-21). A Succeeded Loop whose delivery failed left its task in-progress, with nothing saying so.

### D127: stuck and missing Loops
- **Progress.** The dispatcher notes each Loop's phase and token count, and when either last changed. The note is in memory: a watcher restart starts the clock again, which only delays detection.
- **Stuck.** A Loop in Pending, Planning or Implementing that hasn't moved for `[coxswain] loop_stall` (default 30m) blocks its task. The mail says how long, the phase and the tokens, and points at `aw loop logs`.
  - The other phases aren't checked: AwaitingApproval and Paused wait on the human, Verifying has its own Job deadline, and the rest are over.
  - Unblocking deletes the stuck Loop, then runs the next round. Deleting it first means max_loops doesn't count it against the new round.
  - If the Loop moves again before the unblock, unblocking leaves it running.
- **Gone.** An in-progress task with a dispatched round whose Loop is missing from two passes in a row is blocked. Two passes, because a Loop created in a pass isn't in that pass's list. Unblocking runs the next round.
- D122's retry case now covers all three: Failed, stuck, and gone.

### D128: failed deliveries
- `coxswain.Loop` gains DeliveryFailed (the Delivered condition is False with reason DeliveryFailed) and DeliveryAt (that condition's lastTransitionTime).
- **Retry once.** A Succeeded Loop whose delivery failed is redelivered once (`kubectl-cox redeliver`). The report says "T-n: re-ran the failed delivery of Loop X".
- **Waiting.** While the condition still shows a failure from before the redeliver, aw waits.
- **Second failure.** A failure newer than the redeliver blocks the task. Unblocking redelivers again, through `Board.Retry`. That records a `retry` event, so the unblock isn't acted on twice.

### Tests
- **S1 TestLoopGone:**
  - one missing pass is fine, the second blocks;
  - the mail names the Loop;
  - unblocking runs round 2, and its first pass doesn't count it as gone;
  - seeing the Loop again resets the count.
- **S2 TestLoopStalls:**
  - progress at 20m resets the clock, so 29m later the Loop isn't stuck but 31m later it is;
  - the mail;
  - no second block;
  - unblocking deletes the Loop and runs round 2;
  - 2h in AwaitingApproval isn't stuck, and a new phase counts as progress;
  - a Loop that moved after its task was blocked isn't replaced on unblock.
- **R1 TestRedeliver:**
  - redeliver once;
  - wait on the old failure;
  - block on a newer failure;
  - unblocking redelivers once, and only once.
- **Other packages:**
  - TestDecode covers DeliveryFailed and DeliveryAt, and that a status other than False isn't a failure;
  - TestCoxswainSettings checks the loop_stall and loop_retention defaults, and that they can be set;
  - TestDispatcherSettings checks the watcher's dispatcher gets both;
  - TestWatchDispatches checks `aw watch --once` re-runs a failed delivery;
  - TestRemoteDispatchReport checks Redelivered reaches the report.

### Results
- **Red:** with the scaffold in place (the Loop and config fields, no behaviour), S1, S2, R1 and TestDecode went red on their assertions.
- **Mutants caught:** twice, reset, tokens, phases, stall0, nodelete, busy, unblockredeliver, memo, retryevent, goneretry, wire, print, report, default.
  - **phase** survived until S2 checked the pass where the phase changes.
  - **after** didn't compile at first, and is caught once rewritten.
  - **missingreset** survived until S1 checked round 2's first pass.
  - **decode** survived until the Unknown-status case was added.
  - **stallwire** survived until TestDispatcherSettings was added.
- **Removed:** resetting the missing count on a first dispatch was redundant, since the count already resets while a task isn't in progress.

---

## Cycle 30: deleting finished tasks' branches (D129)

- **The request.** "yes add branch cleanup to aw". On 2026-12-06 the remote builder's runs left seven branches on GitHub: four `T-n-base` refs and three delivery branches. Deleting them by hand was refused by the session's permission check, so aw should own the clean-up of the branches it creates.
- **D129:** a remote agent's branches on `git_remote` are deleted once their task is no longer open (closed, accepted or rejected) and has been so for `loop_retention`. Age counts from the task's last history event.
  - **Which branches:** only the two names aw makes: `aw/<agent>/T-n-base`, and the delivery branches `aw/<agent>/<agent>-t-n-<round>-<hex uid>`. Both patterns are anchored. Anything else under the prefix, local agents' branches, and open tasks' branches are left alone.
  - **How often:** the watcher lists with `git ls-remote --heads <git_remote> 'refs/heads/aw/*'` at most hourly, since it's a network call, and deletes in one `git push --delete`.
  - **`aw loop purge`** does the same at once, whatever the age. `--dry-run` lists the branches as "would delete branch X".
  - **Reporting:** the report line is "deleted finished task's branch X". A failure is mailed to the human once, as "couldn't clean up finished tasks' branches".
  - **Not covered:** local copies (fetched for review) are kept. Deleting a branch closes any PR still open from it, which for a finished task is the clean-up wanted. The spec says so.

### Tests
- B1 TestCleanupBranches uses a real bare remote:
  - a closed task's base and two delivery branches go;
  - kept: an open task's branches, a task closed just now, a local agent's `T-n-base`, an unknown task's base, other names under the prefix (including `T-1-wip` and `<agent>-t-1-notes` of the closed task), and a non-aw branch;
  - the hourly limit: a new branch 30m after a sweep waits, and 61m after goes; a sweep 59m ago blocks the next one.
- B2 TestPurgeBranches covers the dry run, then the delete.
- CLI coverage: TestLoopPurge and TestWatchCleansUpLoops gained a bare remote and check the output lines. TestRemoteDispatchReport checks the report field and the problem mail.

### Results
- **Red:** after the scaffold (`Result.Branches`, `Purge` returning `Purged`, the report fields), B1 and B2 went red on their assertions. The CLI tests then went red with no git remote, as expected.
- **Mutants caught:** open, hourly, dryrun, result, nodelete, wire, print, report, mail.
  - **age** didn't compile at first, and is caught once rewritten.
  - **swept** survived while the test set the sweep time by hand.
  - **baseanchor** and **deliveryanchor** survived until the kept list had branches with a task ID inside other names.
  - **remoteonly** survived twice. First, the local branch wasn't a base name. Then the fixture's team had no `builder-1` at all: cox-builder-1 fills the builder slot. It's caught with the orchestrator's branch.

---

## Cycle 31: pausing crash-looping Loops (D130)

- **The request.** "yes add the restart cap to aw". On 2026-12-06 T-24's Loop OOMKilled six times in 25 minutes, using 4.5M tokens. D127 didn't fire, because each restart's tokens count as progress.
- **D130:** when a remote task's Loop is running (Pending, Planning or Implementing) and its agent container has restarted `max_restarts` times (default 3; 0 turns it off), aw:
  - pauses the Loop (`kubectl-cox pause`), which removes the sandbox pod and stops the burn but keeps the workspace;
  - blocks the task with the count and the last termination (reason and exit code), and says how to look and that unblocking resumes.
  - **Unblocking** a task whose Loop is Paused resumes it, once (`kubectl-cox resume`). The new pod starts at 0 restarts. This also covers a Loop the human paused by hand.
  - **Where the count comes from:** one `kubectl get pods -l app.kubernetes.io/component=agent,coxswain.io/loop -o json` per namespace with a running remote Loop, read from the `agent` container only. Nothing is listed when no remote Loop is running.
  - **A failed list** is reported as the "restarts" problem and mailed once ("couldn't read remote agents' restarts"), so the cap can't switch itself off silently.
  - **Why pause rather than delete:** the agent's work so far survives, and today's fix (removing a network policy) was applied to the live Loop before resuming.

### Tests
- K1 TestCrashLoop: 2 restarts do nothing; at 3, one pause, the task blocked, and the mail carries "restarted 3 times", "OOMKilled (exit 137)" and "Unblocking T-1 resumes it". Paused and still blocked does nothing. Unblocked, one resume and the task stays in progress; the next pass doesn't resume again; once running with 0 restarts, it isn't paused again. A failed pod list is a problem. A Loop in AwaitingApproval with 5 restarts isn't paused. No pods are listed when nothing is running.
- K2 TestAgentRestarts decodes counts and the last termination, from the agent container only, and returns a failed list as an error.
- CLI and wiring: TestPrintRemoteReport (the new report lines), TestWatchDispatches (a resume through `aw watch --once`), TestDispatcherSettings, TestCoxswainSettings and TestRemoteDispatchReport (the report field and the problem mail).

### Results
- **Red:** after the scaffold (`Restart`, `AgentRestarts` returning nil, the `MaxRestarts` and `Resumed` fields), K1 and K2 went red on their assertions.
- **Mutants caught:** boundary, pause, unblockonly, onlyrunning, report, lastterm, wire, print, default, watchreport, mail, resumedlist.
  - **phasecheck**, **agentonly** and **wireresumed** survived the first tests. They're caught by the AwaitingApproval case, by putting the other container after the agent one, and by the CLI resume check.
  - **retryevent** and **doubleretry** didn't compile, so they prove nothing.

---

## Cycle 32: context hand-off for local agents (D131)

- **The request.** "you need to monitor the contexts of the local sessions and when it gets to >80% then ask the agent to summerise its work, start a new session, send the persona and continue".
- **D131:** the watcher measures each local agent's context as its latest turn's tokens in the current session, over the model's window. At `context_handoff` % (default 80; 0 = off) it asks the idle agent, once, for a hand-off in its notes, then a stop. Once the notes have changed and the agent has gone idle after that, the watcher restarts it. The fresh session gets the persona as its system prompt, and a first line pointing at the hand-off.
  - **Why notes:** the protocol already tells every agent to keep `$AW_HOME/notes/<agent>.md` current for restarts, and the restart line already points there. No new command or file is needed, and read-only personas can do it too.
  - **The window:** `[context_windows]` overrides; else pi's models.json; else 200k for claude-code (1M for `[1m]`); else unknown, and no hand-off.
  - **"Done"** means the notes changed after the request, and the idle report came after that change. An idle report from before the write isn't enough, because the agent may be mid-turn (a test caught the first version of this rule).
  - **No nudges while waiting.** After `handoff_wait` (15m) the human is mailed once and nudges resume.
  - **Turns are read once per pass**, shared with the budget and burn checks.

### Tests
- H1 TestContextHandoff:
  - asks at 84% when idle, not under 80% and not when busy, with a line ≤300 chars naming the notes path; logs the `handoff` wake;
  - asks once, and holds the mail nudge;
  - no restart until the notes change; none for a notes change with no new idle report; none while busy;
  - after the restart, the hand-off line goes once, and the held mail's nudge follows;
  - the old session's turns don't ask again; a later plain restart gets the plain line; a new full session is asked again.
- H2 TestHandoffLate: one human mail after handoff_wait; restarted when the hand-off comes.
- H3 TestHandoffNot: no request on the last session's turns, with the setting off (turns still read), or with an unknown window.
- H4 TestHandoffSettings: the defaults, the range, and that windows must be positive.
- H5 TestContextWindow: overrides, pi models.json by provider and id, claude-code 200k and [1m].
- H6 TestHandoffWiring: settings reach the watcher; turns are read for the hand-off alone; nothing is wired when it's off.
- H7 TestHandoffEdges: exactly 80% asks; a request dropped by another restart lets nudges go on.
- TestPrintHandoff: the three report lines.

### Results
- **Red:** after the scaffold, H1, H2 and H4–H6 failed on their assertions. H3 is negative and was checked with mutants.
- **A wrong expectation in H1:** after the hand-off line, the held mail is nudged, which is right. The test now expects both lines.
- **Mutants caught:** busy, oldsession, unknownwindow, idle, notes, hold, lateonce, handedoffflag, clearhanded, wake, readturns, onem, override, feed, default, range, windowpos.
  - **boundary**, **off**, **since**, **othersession** and **wireoff** survived the first tests, and H7 plus the stronger H1, H3 and H6 catch them.
  - **since** led to a rule fix: the idle report must come after the notes change, not just after the request.
  - **modelid** didn't compile, so it proves nothing.

---

## Cycle 33: duplicate teams and a damaged watcher state (D132)

- **The request.** "agent watch tui is not showing the agents", then "can this be added to the tui and cli?"
- **What was found** (coxswain, 2026-12-11). `state/watcher.json` ended in an extra `\n}`. The watcher, `aw who` and the TUI all failed to parse it, so no agent was shown. The watcher could not load the file, so it never rewrote it, and it stayed broken for 30 hours. Three tmux servers were running with the same `-L` name (started Dec 5, Dec 7 and Dec 11). Only the newest owned the socket file. Each server ran a whole team and its own `aw watch`, so three watchers were saving the same state. The TUI and the oldest watcher were running an `aw` binary that had since been deleted.
- **The mechanism.** Every writer used the same temp path, `watcher.json.tmp`. Two writers each opened it with O_TRUNC and wrote from offset 0. The shorter write left the longer write's last bytes behind it, and the rename then published that mix. The extra bytes were exactly the two-byte length difference, `\n}`. W1 reproduces it.
- **D132:**
  - **(a) A private temp file per write.** `fsutil.WriteAtomic` creates its temp file in the target's directory with `os.CreateTemp`, then renames it into place. It's used by the watcher's state, the status files, task files and the CLI's writes.
  - **(b) A damaged state doesn't wedge the watcher.** Readers take the first JSON value and ignore trailing bytes. When the watcher reads a file with trailing bytes, it rewrites the file clean and reports `repaired`. A file with no readable value is moved to `watcher.json.bad-<unix>`, and the watcher starts fresh. It reports that and mails the human once.
  - **(c) One watcher per project.** `aw watch` holds an exclusive `flock` on `state/watcher.lock`, which records its pid. A second `aw watch` exits and names the holder.
  - **(d) `aw doctor`** reads /proc. It reports orphaned tmux servers: daemons running with this project's `-L` name that don't own its socket, listed with their start time and their agents (from `AW_AGENT`). It reports more than one `aw watch` for this `AW_HOME`, each with the server it runs in (from `TMUX`). It reports this project's `aw` processes whose binary was deleted. It reports a damaged state file. It exits 1 when it finds anything. `--fix` sends SIGTERM to the orphaned servers, which takes their agents and watchers down with them, and repairs the state file. Nothing is ever done to the live server.
  - **(e) `aw who`** prints the doctor's findings as `warning:` lines on stderr. A damaged state file is no longer fatal.
  - **(f) The TUI** gets `Snapshot.Problems`. The header shows `watcher: N!` when there are N problems. The footer shows the first problem in red, ahead of the loop and token lines. An unreadable state costs the alert column, not the whole agent list. The doctor runs at most every 5s.
  - **Why not reconnect the orphans** (tmux re-creates its socket on SIGUSR1)? Two servers would then still fight over one name. The human picks which team survives, and `--fix` keeps the live one.

### Tests
- W1 TestSaveConcurrent: two Watchers on one StateFile save states of different lengths 500 times each, concurrently. Every save succeeds and every read in between parses.
- W2 TestLoadTrailing: a state followed by `\n}` loads; Tick rewrites it as exactly one JSON value and reports `repaired`. Alerts and Nudged read through it.
- W3 TestLoadUnreadable: `garbage` is moved to `watcher.json.bad-<unix>`; Tick starts fresh, reports `quarantined`, and mails the human once.
- W4 TestWatchLock: a second lock on the same path fails, naming the first holder's pid. After Unlock it succeeds.
- F1 TestWriteAtomic: content and perm are right; no temp files are left behind; 2×500 concurrent writes always leave one writer's whole content.
- P1 TestProcsSelf: procs.List finds this test process, with its args, its env keys (AW_HOME, TMUX, AW_AGENT only) and ExeGone false.
- D1 TestDoctorOrphans: given the live server pid and procs, servers on the same socket other than the live one are orphans, with their agents. Servers on another socket, attached clients (with a tty) and the live server are not.
- D2 TestDoctorWatchers: two `aw watch` with this AW_HOME are one finding naming both pids and servers. One is none. Another project's isn't counted.
- D3 TestDoctorStale: aw processes of this project with ExeGone are reported. Another project's are not.
- D4 TestDoctorFix: Fix signals only the orphans (SIGTERM), never the live server, and repairs the state.
- D5 TestDoctorTmux (real tmux): start server A, remove its socket, start server B on the same name. The doctor reports A as an orphan, Fix kills it, and B is untouched.
- C1 TestDoctorCmd: `aw doctor` prints each finding and exits 1. It prints "no problems found" and exits 0 when clean. `--fix` prints what it did.
- C2 TestWhoWarns: `aw who` lists agents with a damaged state and prints the doctor's findings as `warning:` lines.
- C3 TestWatchCmdLock: `aw watch --once` fails while the lock is held, naming the pid.
- U1 TestTUIProblems: Problems turn the header's watcher field into `N!` and put the first problem on the footer ahead of the loop line. With none, the header shows `ok`.
- U2 TestTUIStateDamaged: the backend's Load with a garbage state still lists the agents, and Problems names the state file.

### Results
- **Red:** after the stubs, every new test failed on an assertion. W1 failed on the code as it was: `rename …/watcher.json.tmp …/watcher.json: no such file or directory`. That's two savers racing on the shared temp path, the same race that published the mixed file.
- **Test bugs:** F1's reader started while the file still held the first write's `hello`, so the long content is now written first. The first wording of the orphan finding didn't name each server, as in "orphaned tmux server 100 (…)", so C2 and U2 couldn't find it. Each server is now named inline.
- **A rule replaced:** TestCorruptStateFile asserted that a corrupt state is an error on every pass, so that failed flags were never silently reset. That error is what wedged the watcher for 30h. The reset still isn't silent: the file is kept as `.bad-<unix>`, the pass reports it and the human is mailed (W3). The test now asserts that.
- **Mutants caught:** sharedtmp, trailing, quarantinemail, quarantinekeep, sharedlock, lockpid, livenotorphan, transient, othersocket, otherhome, onewatcher, fixlive, notgone, allenv, notmux, nolock, whosilent, exit0, alertsfatal, footerorder, headermark, printstate.
  - **client**, the "no tty" check on servers, survived. It was redundant: a tmux client is never named in anyone's `$TMUX`, and Check only counts servers that are. The check and `Proc.TTY` were removed.
  - **othersocket** survived because D1's other-project agent was given this project's socket name. It now names its own socket. D1 checks that the other socket's agent isn't counted, and D2 has a watcher of ours inside another project's server.
  - **notmux**, which drops the "is a tmux process" check, survived. D1 now has a non-tmux process whose pid is named in a stale `$TMUX` (pid reuse). It must never be signalled.
  - **printstate** survived. TestPrintState was added.
  - **lockpid** and **allenv** didn't compile at first, so they proved nothing. Their compiling forms are caught.
- **Real run** (coxswain, 2026-12-11 10:55). `aw doctor` found the Dec 5 and Dec 7 servers as orphans, each running 8 agents. It found 3 `aw watch` processes and 4 aw processes on deleted binaries, and it didn't name the live server 2718210. `--fix` stopped both orphans. Afterwards one server, one watcher and 8 agents were left, and `aw who` listed them. The watcher was respawned on the new binary and holds `watcher.lock`, and a second `aw watch` was refused, naming its pid. `aw doctor`: "no problems found".

### Retro
- **Went well:** the bytes after the valid JSON were exactly the two-byte length difference, which pointed straight at the shared temp path, and W1 reproduced it. The real-tmux test (D5) builds the orphan for real by deleting a live server's socket.
- **Didn't:** the failure was invisible for 30h, because every reader treated damage as fatal and nothing reported it anywhere. Adding the TUI's empty list to that, the cost was a debugging session.
- **New standing rule:** a state file that one process writes and others read is written with `fsutil.WriteAtomic`, never with a fixed temp name. A reader of a damaged state degrades and says so. It never blanks a view or wedges a loop.

## Cycle 34: Claude Code's folder-trust prompt (D133)

- **The request.** "agent watch init does not kick off the agents as claude asked for folder permissions"
- **What was found** (pixme, 2026-12-12). pixme had no trust entry in `~/.claude.json`, so every claude-code agent stopped at "Do you trust the files in this folder?" inside tmux. The kick-off waited until the human answered each one by hand. pi gets `--approve` for the same prompt. Claude Code has no flag for it outside `-p`. It does trust a folder when the folder or any parent has `projects[path].hasTrustDialogAccepted`, which is why worktrees in teams under an already trusted `~/projects` never hit the prompt.
- **D133:** before `Spawn` starts a claude-code agent, `TrustClaude` reads Claude Code's global config (`$CLAUDE_CONFIG_DIR/.claude.json`, else `~/.claude.json`). If neither the workspace nor any of its parents is trusted, it sets `hasTrustDialogAccepted` on the project root, which is what answering yes does. Worktrees and scratch dirs are under the root. A `cwd` outside the root trusts just that folder. Every other key is kept as raw JSON, so no number gets rounded. The write is atomic, keeps the file's mode, and goes through a symlinked config. A missing config (Claude Code has never run) is left alone. The human gets one mail the first time, because aw changed their config. `testenv` points `CLAUDE_CONFIG_DIR` at its temp dir, so tests never touch the real file.

### Tests
- T1 TestTrustClaudeMarksRoot: an untrusted root (explicit `false`) becomes trusted; other projects, other keys, a 17-digit number and mode 0600 are kept; a second call changes nothing.
- T2 TestTrustClaudeTrustedAncestor: a trusted parent leaves the file byte-for-byte unchanged.
- T3 TestTrustClaudeNoConfig: no file, or no path, creates nothing.
- T4 TestTrustClaudeOutsideRootAndSymlink: a cwd outside the root trusts only that folder; the symlink is written through, not replaced.
- T5 TestSpawnTrustsRootForClaude: two spawns mark the root once and mail the human once.
- **Mutant caught:** noancestor (only the workspace itself is checked) fails T1 and T2.

## Cycle 35: a project switcher in the TUI (D134)

- **The request.** "how do I switch project?", then "add a project switcher to the tui". Before this, `aw tui` showed the project found from the current directory (or `$AW_HOME`), and switching meant quitting and `cd`.
- **D134:**
  - **(a) Which projects.** There are two sources. One is a list of `.aw` dirs in `$XDG_STATE_HOME/agent-watch/projects` (else `~/.local/state/agent-watch/projects`), added to by `aw init`, `aw up` and `aw tui`. The other is every `AW_HOME` of a running process, from the doctor's /proc scan, so a team started before this change is found too. A project whose `aw.toml` is gone isn't offered. The list is best effort: a lost write only means a stopped project isn't offered until it is next used.
  - **(b) `:projects` (`:pj`)** shows NAME (`*` on the current one), AGENTS running/total, WATCHER and ROOT. A project that doesn't load shows why in red. It's re-read at most every 5s, like the doctor.
  - **(c) enter switches.** `Backend.Switch(home)` loads that project and drops every cache of the old one (plans, usage, Loops, doctor findings). The new project's first snapshot is loaded before the screen changes: the first real run showed an empty `:agents` with `watcher: down` while coxswain's first load (which lists its Loops) ran. The UI then goes to `:agents` and says "switched to X". If that first load fails, the screen still moves to the new project and says why it's empty. Teams keep running; only the view changes. A failed switch leaves everything as it was.
  - **(d) No stale data.** Each switch bumps a generation number, and a load that started before the switch is dropped when it lands. The backend's aw.toml reload now reloads the project it is showing, not the one in the current directory (`Deps.loadHome`).
  - **Not changed:** the skin and `[ui]` options (favourites, default view) stay those of the project the TUI was opened in.

### Tests
- P1 TestProjectsView: `:projects` lists the projects, marks the current one with `*`, shows running/total and an unreadable project's error.
- P2 TestProjectsSwitch: enter on another project calls Switch once, returns to `:agents` with the new project's agents and flashes "switched to".
- P3 TestProjectsStaleLoadDropped: a loadedMsg from before the switch doesn't bring the old project back.
- P4 TestProjectsNoSwitch: enter on the current project or an unreadable one doesn't switch; a failed Switch flashes and stays on `:projects`.
- P5 TestProjectsSwitchLoadFails: a switch whose first load fails still shows the new project and the load error.
- C1 TestProjectsKnown: `aw up` remembers a project (the list is removed after init); a project with a running aw process is found from AW_HOME without being remembered; one whose aw.toml is gone isn't listed; the current row has the right home and running count.
- C2 TestProjectsSwitchBackend: after Switch, Load shows the other project and marks it current; an aw.toml change reloads that project, not the cwd's; a switch to a dir with no project fails and changes nothing.
- **Mutants caught:** cwdreload (reload uses the current directory again) fails C2; nogen (stale loads applied) fails P3.
- **Real run** (2026-12-12): `aw tui` in pixme listed `coxswain 8/9 up` (found from AW_HOME; it wasn't remembered) and `pixme * 8/8 up`; enter switched to coxswain.

## Cycle 36: switching an agent's harness on the fly (D135)

- **The request.** "new feature to switch agent runtimes on the fly". Before this, an agent's harness came from its persona's `harnesses` list, or from `runtime`/`model` in aw.toml. Changing it meant editing a file and restarting.
- **D135:**
  - **(a) An override per agent.** `state/<agent>.harness-override.json` holds `{runtime, model}`. While it's there, it replaces the persona's harness list, with no fallback: the human picked this harness, so silently running another would defeat the point. Without a model, the persona's model for that runtime is used, else the runtime's own default. It lasts across restarts and `aw down`/`up` until it is cleared.
  - **(b) Checked before it's saved.** An unknown runtime, or a program not on PATH, is refused. Nothing changes and the running agent stays up.
  - **(c) Switching restarts.** A running agent is restarted on the new harness at once. A stopped agent uses it at its next start. The work carries over as on any restart: the agent's notes (which the restart line points at), its worktree, its tasks and its mail. The conversation itself doesn't carry over, because two harnesses can't share one session.
  - **(d) aw.toml's `cmd`** belongs to the runtime it was set for, so a switch to another runtime runs that runtime's own program.
  - **(e) Surfaces.** `aw harness <agent>` shows the harness. `aw harness <agent> <runtime> [model]` switches it, and `--clear` puts the agent back on its persona's harnesses. Only the human can switch. The TUI's `h` on `:agents` opens a prompt prefilled with the current runtime and model; clearing the prompt resets the agent. `aw who`, `:agents` and the record show `<runtime> (switched)`.
  - **Not done:** asking the agent for a hand-off before the switch, as D131 does. A switch is something the human asks for now. A busy agent loses the turn it was in, just as with `r`.

### Tests
- O1 TestSetHarnessRestarts: a running pi agent is switched to claude-code with a model: it's restarted on claude with that model, the record has `override`, a plain restart keeps the switch, and a clear goes back to pi and its model.
- O2 TestSetHarnessPersonaModel: a switch without a model uses the persona's model for that runtime, and doesn't start a stopped agent.
- O3 TestSetHarnessRefused: a runtime whose program isn't on PATH, or that doesn't exist, is refused; no override is written; the agent isn't killed.
- O4 TestSetHarnessDropsCmd: a claude-code agent with aw.toml `cmd` switched to pi runs pi, not the wrapper.
- C1 TestHarnessCmd: show, the human-only rule, an unknown runtime, switch (restarted), `(switched)` in show and `aw who`, and `--clear`.
- C2 TestParseHarness: "", "persona", "pi", "runtime model"; too many words and unknown runtimes fail.
- U1 TestHarnessKey: `h` prefills "pi opus-5-5", enter calls SetHarness and flashes the result, and a `(fallback)` suffix isn't part of the prefill.
- The agents golden changed: the `h` hint moves the header's key grid.
- **Mutants caught:** nocheck (an override saved without checking it) fails O3; keepcmd (aw.toml cmd kept across runtimes) fails O4.

## Cycle 37: a hand-off before a harness switch (D136)

- **The request.** "add the hand-off option before switching harness". This was the gap D135 left: a switch restarts at once, so a busy agent loses the turn it was in.
- **D136:**
  - **(a) A pending switch.** `aw harness <agent> <runtime> [model] --handoff` (or `--clear --handoff`) checks the harness as D135 does, then keeps it in `state/<agent>.harness-pending.json` without restarting. A stopped agent has nothing to hand off and is switched at once. A switch without `--handoff` drops any pending one.
  - **(b) The watcher asks.** When the agent is next idle, the watcher types one line: "🔀 The human is moving you to X. Write a hand-off in your notes …, then stop." The human asked for this, so the `nudge` setting doesn't hold it back. A busy agent is never typed into.
  - **(c) Then switches.** The rest is D131's machinery. The switch happens once the notes have changed after the request and the agent has reported idle after that. The watcher calls `SetHarness`, which restarts the agent on the new harness, and the new session's first line is "🔀 aw moved you to X. Read your hand-off …". It also works with `context_handoff = 0`: a hand-off that was asked for always finishes. A switch requested during a context hand-off is applied by that hand-off's restart, with no second request.
  - **(d) When it goes wrong.** A late hand-off is mailed once, with the command to switch now without it. If the switch itself fails after the hand-off (say the runtime was uninstalled meanwhile), the pending switch is dropped and the human is mailed. The next pass restarts the agent on its current harness, still with its hand-off, so the failure isn't retried on every pass.
  - **(e) Surfaces.** `aw harness <agent>` shows "waiting for its hand-off to move it to X". `--handoff` fails while the watcher is down, because nobody would ask. In the TUI, `h` on a running agent asks "Ask X for a hand-off before switching?": `y` hands off first, `n` switches now, and esc or enter cancels. A stopped agent is switched without the question. The confirm dialog gained a choice form for this (`App.choose`).

### Tests
- S1 TestSwitchHandoff: not restarted at the request; not asked while busy; asked once when idle (🔀, the harness, the notes path); no restart before the notes change; after the notes and an idle report, switched (`switched`, Effective pi/vllm/q with `override`, pending gone); the new session's line is the switch line, not the context one.
- S2 TestSwitchHandoffLate: a missing hand-off for a switch back to the persona's harnesses is mailed once, naming `aw harness architect`.
- S3 TestSwitchDuringContextHandoff: a request during a context hand-off adds no second line, and that hand-off's restart switches to pi.
- S4 TestSwitchHandoffFails: pi disappears before the hand-off is done: the pass fails, the human gets "couldn't be switched", the pending switch is gone, and the next pass restarts it on claude-code with no override.
- O5 TestRequestHarness: an unusable harness is refused and nothing is kept; a request for a running agent is pending with no restart; a switch now drops it; a stopped agent is switched at once.
- C3 TestHarnessCmdHandoff: `--handoff` fails with the watcher down; with it up, the switch waits and `aw harness` says so; `--clear` now drops the pending switch.
- U2 TestHarnessKeyHandoff: the choice is offered for a running agent; enter and esc cancel; `y` calls SetHarness with a hand-off and flashes it; a stopped agent is switched without asking. U1 now answers `n`.
- **Mutants caught:** offgate (a hand-off only finishes with context hand-offs on) fails S1, S2 and S4; nopending (completion ignores the pending switch) fails S1, S3 and S4.

## Cycle 38: switching an agent to and from coxswain (D137)

- **The request.** "is it possible to switch to coxswain harnesses?" It wasn't: coxswain is an agent-level runtime in aw.toml (D105), not a harness. Then: "carry it over as a Loop, build it". The human chose that an agent's in-progress task moves with it as a Loop.
- **D137:**
  - **(a) One config for everyone.** Whether an agent is remote was read from aw.toml in six places (agents, watcher, workflow, pane, the remote layer, who). An override no longer changes only how an agent starts. `Manager.ApplyOverrides` sets each agent's runtime in the shared `Config`: coxswain makes it remote, a local runtime makes it local, and no override restores aw.toml's runtime, remembered on first use. It runs on every project load, every watcher pass and every TUI load, because a switch is made by another process (S6).
  - **(b) Local to coxswain.** `SetHarness` checks `[coxswain]` (repo, git_remote, namespaces) and the Loop template the dispatcher will need. It then stops the session. If the agent's worktree is on one of its task branches (`aw/<agent>/T-n`) with uncommitted changes, aw commits them as "aw: <agent>'s work in progress, carried over to coxswain", so the Loop starts from all of it. Any other branch is left alone.
  - **(c) Tasks carry over.** Assigned tasks are dispatched as before. An in-progress or changes-requested task with a branch and no Loop yet gets its first Loop from the local branch, pushed as `aw/<agent>/T-n-base`. Its goal adds "… started this task on a local harness … Continue from there; don't start over", and changes-requested adds the review feedback as for a fork. An in-progress task stays in-progress (recorded as a retry). A missing branch is a problem on that task; it is not silently dispatched from main.
  - **(d) Back to local.** This is refused while any of the agent's tasks is in progress, because the dispatcher stops following an agent that isn't remote and its Loop's delivery would be lost. Otherwise the agent's session starts: a remote agent has none to restart.
  - **(e) With a hand-off.** The watcher asks the agent to commit its work and write what's next in its notes, then stop. No session line follows the switch.
  - **(f) Surfaces.** `aw harness <agent> coxswain` says the session was stopped, what was committed, which tasks carry over, and whether the watcher needs starting. `aw harness <agent>`, `aw who` and `:agents` show `coxswain (switched)`. In the TUI, `h` works on remote agents and is prefilled with `coxswain`. coxswain takes no model, because its Loop template sets the agent.

### Tests
- A1 TestSetHarnessCoxswain (real git): refused with no Loop template; a running builder with uncommitted work on aw/builder/T-1 is stopped, the work committed, remote with its template, and can't be spawned; another Manager on the same state sees the switch; back to local starts its session.
- A2 TestSetHarnessCoxswainUnconfigured: refused without `[coxswain]`.
- R1 TestDispatchCarriesOver (real git, bare remote): a local agent's task isn't dispatched; once remote, T-1's first Loop starts from its local branch head pushed as T-1-base, with the carry-over goal, still in-progress; T-2, whose branch is missing, is a problem; a listed Loop isn't dispatched again.
- C4 TestHarnessCmdCoxswain: no template, a model, the switch message (stopped, T-1 from its branch, watcher needed), show and who `(switched)`, already remote, back refused while T-1 is in progress, and back once it's blocked.
- S5 TestSwitchHandoffToCoxswain: the hand-off line asks for a commit and notes; after them the agent is stopped and remote, and the next pass neither starts nor types into it.
- S6 TestSwitchFromAnotherProcess: a remote agent switched to claude-code by another Manager is kicked off by the watcher's next pass.
- **Mutants caught:** noapply (the watcher pass doesn't apply overrides) fails S6; mainbase (a carried task starts from main) fails R1; nocommit (uncommitted work isn't committed) fails A1.

## Cycle 39: a remote agent's pane (D138)

- **The request.** "for remote agents what can we show in the pane?", then "build the remote pane". Enter on a remote agent gave "agent … is not running": the pane reads a tmux session, and a remote agent's work happens in its Loops.
- **D138:**
  - **(a) What it shows.** The agent's current Loop: its newest unfinished one, else its newest. The header comes from the snapshot the TUI already loads (phase with pause origin, iteration, plan attempt, failure reason, waiting or blocked, tokens, cost, last activity, judge, rejection, suspicious verify, PR or failed delivery or branch). The agent's open tasks follow, then the tail of the live component's logs (agent, verify or deliver, as in `:loops` l), sized to fill the screen. A finished Loop, or one whose pod coxswain has removed between steps, shows its history instead.
  - **(b) It follows.** Like a tmux pane, it refreshes on every tick until `f` pauses it. Only the logs call runs off the UI goroutine; the header is built from the snapshot before it.
  - **(c) It steers.** The `:loops` keys (a x v D z d h l T Y o) run the same bindings on the pane's Loop, with the same guards. With no Loop, they say so.
  - **(d) No Loop, said plainly.** A task waiting for dispatch, tasks that are with others (in review, QA), or no open tasks each get their own line.
  - **(e) Where.** Enter on `:agents` and on `:team` goes through `openPane`, which picks the remote pane for a remote agent.

### Tests
- R1 TestRemotePane: Enter on a remote agent shows Remote(cox-b)[following] with the current Loop (not the older failed one), its header, its open tasks (not the closed one) and the agent logs, captures no tmux, refreshes on a tick, and fetches nothing while paused.
- R2 TestRemotePaneKeys: a approves the pane's Loop after the question; v shows its plan.
- R3 TestRemotePaneNoLoop: a Succeeded Loop shows its history and PR and fetches no logs; an agent with no Loop says why, and a says it has no Loop and calls nothing; noLoop's three cases.
- TestAgentLoop: unfinished beats newer finished; newest finished otherwise; another agent's Loop is ignored.
- **Mutants caught:** noopen (Enter opens the tmux pane) fails R1–R3; nounfinished (newest wins) fails R1 and TestAgentLoop; logsfinished (logs fetched for a finished Loop) fails R3; nokeys (keys not passed to the Loop) fails R2.

### Real run
- pixme, builder-2 (remote, T-2 in qa-passed): "No Loop: nothing needs work from builder-2 now (T-2 is qa-passed)". The first version said "has no open tasks" over a list showing T-2, which led to (d).
- coxswain, cox-builder-1: cox-builder-1-t-66-1 Implementing, 1.24M tokens, T-23/T-64/T-66, and the runner's log line; w wraps it; a says it isn't awaiting approval.

## Cycle 40: save a harness switch into aw.toml (D139)

- **The request.** "did you build the save current config feature?" It hadn't been built (the earlier "save config feature" was answered as "commit and push"). Then: "build the save feature".
- **D139:**
  - **(a) An agent's own local harness.** `[[agent]]` `runtime` was coxswain or nothing; local runtimes lived only in persona `harnesses`, shared by every agent of the persona. Now `runtime = "claude-code" | "pi" | "shell"` (with `model`, else the persona's model for that runtime) pins that one agent to that one harness. The persona is copied for the agent, so its other agents keep the persona's list. `template` is refused with a local runtime. A model with a pinned runtime is no longer a D29 error, since the agent has one harness.
  - **(b) `aw harness <agent> --save`.** Human only, and only for a switched agent with no switch waiting for a hand-off. It writes the switch into the agent's `[[agent]]` block (or appends one for a `[team]` agent): `runtime`, and for a local runtime the model it resolves to. The edit is textual, so comments and other blocks are kept; a changed value drops its trailing comment, which described the old value. The edited aw.toml must load and give the agent the harness it runs on now, or nothing is written. An aw.toml `cmd` for another runtime is refused. The switch is then dropped without a restart, and the running session's recorded harness loses its "(switched)".
  - **(c) The watcher.** It reads aw.toml only when it starts, and with the override gone it would put the agent back on aw.toml's old runtime (D137's ApplyOverrides). So `--save` restarts a running watcher; agents keep running.
  - **(d) TUI.** `H` on `:agents` asks "Save <agent>'s harness (<runtime>) to aw.toml as its own?". An agent that isn't switched is refused without a call.

### Tests
- G1 TestAgentLocalRuntime: picky-2 pinned to claude-code gets one harness with the persona's model for it; picky-1 keeps both; a model with a pinned runtime; unknown runtime and template refused.
- G2 TestSetAgentHarness: an existing block edited in place (stale comment dropped, model added at the block's end), a single-quoted name, coxswain leaves model alone, a [team] agent gets an appended block; comments and other tables kept; a local runtime with no model drops the model line.
- H1 TestHarnessSave: not switched, not the human, extra args, and a pending hand-off are refused; the save writes the block, kills and restarts only the watcher, keeps the agent's session, and `aw harness` shows no "(switched)".
- H2 TestHarnessSaveCoxswain: saved as runtime coxswain; still remote; who shows no "(switched)"; no watcher, so none restarted.
- TestSaveHarnessKey: H refused for an unswitched agent; n does nothing; y saves.
- **Mutants caught:** nodrop (the switch is kept) fails H1, H2; nowatcher (no watcher restart) fails H1; shared (the persona is changed in place) fails G1; norecord (the session's record keeps "(switched)") fails H1.

### Real run
- A dry run of the edit on pixme's and coxswain's real aw.toml (nothing written): builder-2 → coxswain appends a block and stays remote; architect → pi appends a block with its model; cox-builder-1 → pi edits its block in place and drops `# template: .aw/loops/builder.yaml`. Each edited file loads.

## Cycle 41: a Loop awaiting approval is hard to miss (D140)

- **The request.** "its not obvious in the tui when a loop needs approval". A Loop waiting for the human showed only as a dim orange `Loops: 5 (1 awaiting)` in the footer, which the token line and doctor findings could push aside, a yellow row on `:loops`, and "approval" in the remote pane's Waiting field.
- **D140:**
  - **(a) Footer badge.** While any Loop is AwaitingApproval, the footer shows black on yellow, bold: `APPROVE: <loop> (:loops, a)`, or `APPROVE: <n> Loops, oldest <loop> (:loops, a)`. It replaces the loop and token lines. A doctor finding is shown after it, not instead of it: the first real run had the badge hidden by "binary replaced" right after `make install`. Flashes and actions under way still take the line for their few seconds. It is hidden while coxswain is unreachable, since the phases are stale; the unreachable line says so instead.
  - **(b) The agent's row.** A remote agent with a Loop awaiting approval shows `(approve plan)` in STATUS and its row is bold, in every view that lists agents.
  - **(c) `:loops`.** AwaitingApproval rows are bold as well as yellow.
  - **(d) Remote pane.** Waiting reads `your approval` in the badge style, then the keys: `v reads the plan, a approves, x rejects`.

### Tests
- TestApprovalIsObvious: one awaiting Loop names it in the badge and marks its agent "(approve plan)"; two name the count and the oldest; the remote pane shows the keys; a doctor finding is shown beside the badge, not over it; an Implementing Loop shows neither badge nor note.
- TestLoopsOffAndFooter: the footer shows the badge instead of the Loop count; unreachable coxswain still says so.
- **Mutants caught:** nobadge (no footer badge) fails both; nonote (no row note) and nopanekeys (no keys in the pane) fail TestApprovalIsObvious.

## Cycle 42: page keys in lists and text views

- **The request.** "page up and down keys dont work on the lists". Tables and text views knew only j/k, the arrows and g/G.
- **Change.** `pgdown`/`pgup` move a list's cursor by the rows the last render showed (stopping at the ends), and scroll a text view by its height. `home`/`end` alias `g`/`G`. Help lists `pgup/pgdn Page`. A following pane (`f`) still pins to the bottom, as with `k`.

### Tests
- TestPageKeys: 50 tasks; pgdown moves the cursor one page, pgup twice stops at the top, end/home go to the last/first row, pgdown at the end stays; a 200-line text view pages down past line 1, back up, and end shows the last line.
- **Mutants caught:** no table pgdown, no table home, no text pgdown, a text view that doesn't record its height.

## Cycle 43: a session's first line isn't lost at start (D141)

- **The bug.** After `aw harness` restarted two coxswain builders (pi on Copilot, Claude Code), both sat idle with "🔁 You were restarted…" typed in their input box but never sent. A harness reports idle as it starts (Claude Code's SessionStart, pi's session_start), and that can come before its input box takes a submit. The watcher typed the line on that idle report, and the Enter was lost. Any restart could hit it, crash restarts included.
- **D141:**
  - **(a) Confirm the first line.** A submitted line always brings a new hook report (busy). After typing a session's first line, the watcher keeps the line and the hook report it was typed on. While no report has come since, and the line still shows in the pane (white space ignored, so a wrapped line still matches), it presses Enter again every 10s, at most 3 times. The pass that presses Enter types nothing else. A new report, a status that isn't idle, or a pane without the line ends it. The state survives a watcher restart.
  - **(b) A pause before Enter.** `tmux.SendText` waits 150ms between the text and its Enter, so a harness is less likely to read the Enter as part of a pasted burst. `SendText(name, "")` presses Enter alone.

### Tests
- TestFirstLineEnterAgain: a stuck kickoff gets no Enter before 10s, then exactly 3; a line taken (busy, then idle) gets none; a whole turn between two passes (only a newer hook report shows it) gets none; a pane without the line gets none; after a watcher restart the Enter still comes.
- **Mutants caught:** no Enter sent; no hook-report check (caught by the whole-turn case, added after this mutant first survived); no pane check; no cap; no wait; the line not recorded.

## Cycle 44: an idle Claude Code agent isn't "waiting" (D142)

- **The bug.** Claude Code's Notification hook fires for a permission prompt, and also after ~60s of plain idleness ("Claude is waiting for your input", type `idle_prompt`). aw mapped every Notification to `waiting`, so an idle Claude Code agent soon showed waiting, and the watcher, which never types into a waiting agent, stopped nudging it. pixme's product-owner sat "waiting" 2h46m with 8 unread messages; ux-designer 2h24m with 2.
- **D142:**
  - **(a) Matcher.** The Notification hook is registered with matcher `permission_prompt|elicitation_dialog`.
  - **(b) Input check.** The hook runs `aw status waiting --notification`, which reads the hook's JSON input. A `notification_type` other than those two leaves the status as it was. No type, or no input, still reports waiting (older Claude Code). Without the flag, stdin isn't read: pi's extension runs `aw status` with `execFile`, which leaves stdin open.
  - A running agent keeps its old hooks until it restarts (Claude Code reads hooks at start).

### Tests
- TestStatusNotification: idle_prompt and auth_success leave idle; permission_prompt and elicitation_dialog report waiting; no type, and no input, report waiting; without the flag stdin is ignored.
- TestClaudeCodeHooks: Notification carries the matcher and `--notification`; the other hooks have no matcher.
- **Mutants caught:** no filter; every type ignored; stdin read without the flag; an empty type ignored; no matcher; no flag.

## Cycle 45: a remote agent isn't "error" for a task it no longer has (D143)

- **The bug.** cox-builder-1 showed `error` after T-66 moved to builder-2: a remote agent's status was `error` whenever its newest Loop had failed (D108), whatever had become of that Loop's task since.
- **D143.** A failed newest Loop makes a remote agent `error` only while that Loop's task is still the agent's to do: it owns it and it's open (blocked counts as open). A task moved to another agent, closed or finished leaves it `idle`. Busy and waiting are unchanged. `aw who` and the TUI pass the task list. When `aw who` can't read the tasks, the old rule holds. The task label moves to the coxswain package (`remote.TaskLabel` is the same value).

### Tests
- TestAgentStatusFailedTaskMoved: still its task gives error; moved gives idle; a Loop awaiting approval still gives waiting. TestAgentStatus passes nil (old rule).
- TestOwns: owned and open (including blocked) is true; moved, closed, unknown or empty is false.
- **Mutants caught:** no ownership check; the agent label read in place of the task label; owner not checked; open not checked.

## Cycle 46: mail to a remote agent is answered, not lost (D144)

- **The bug.** A remote agent (a coxswain Loop) has no session, so it never reads mail. Only two things reach its work: the task's text when a Loop starts, and the newest changes-requested review of the task, added to the next round's goal (D110). Everything else sat unread, and nobody knew. cox-builder-1 had 37 unread messages, including 6 questions from the orchestrator that waited hours for answers that couldn't come. pixme's builder-2 never saw three addenda to T-21 that changed its scope.
- **D144.** On every pass, for each remote agent, the watcher reads its unread mail. task, changes-requested, approved and merged messages are left alone: its work takes them in, or they need no answer. Anything else gets one reply from the watcher in the same thread: the agent can't read mail, what reaches it, and how to change or inspect its work (the task, a review, `aw loop plan` and `aw loop logs`). The message is then marked read, so it's answered once. The watcher's own mail is never answered.
- Both orchestrator personas got a line saying remote builders don't read mail. On first install, the stale backlog was marked read by hand, and each orchestrator got one summary instead of a pile of replies. T-21's addenda were folded into its task text.
- **Gap found.** aw has no command to amend a task. A read-only orchestrator can only reach a remote builder through the task, and can't change the task once it's created.
- **Test fix.** TestFirstLineEnterAgain's whole-turn case wrote two status reports back to back. File times tick in milliseconds and the inode can be reused, so the two stamps could match, and the case failed 4 times in 30 runs. It now waits 20ms between them, as a real turn would.

### Tests
- TestRemoteMailBounced: a question and a plain message each get one threaded reply naming the agent and the task, and are marked read. task, changes-requested, approved and merged stay unread. Nothing is typed for the remote agent.
- **Mutants caught:** no bounce call; no kind filter; not marked read; reply not threaded.

## Cycle 47: aw task amend (D145)

- **The gap.** A task's description is what its builder is told, and for a remote builder it's the only thing that reaches it (D144). But a task couldn't be changed once it was created. The orchestrator is read-only, so it mailed three scope addenda for pixme T-21 to builder-2, which never saw them.
- **D145.** `aw task amend T-n -m "…"` (task.manage) appends `## Amendment (<by>, <time>)` and the text to an open task's description. The history notes `amend: <first line>`. The state doesn't move, and earlier text and the checks block are kept. Empty text and finished tasks are refused. A local owner is mailed the amendment (kind task). A remote owner isn't, since it reads no mail; the output says its next Loop is told, and a Loop already running isn't.
- The skill's manage reference, the built-in orchestrator persona, and both projects' orchestrator personas say to change a task with amend, not mail.
- The all-Loop workflow spec is marked parked until the coxswain eval results are in.

### Tests
- TestAmend: the amendment is appended and saved; the state is unchanged; the checks block is kept; a second amendment keeps the first; empty and closed are refused.
- TestTaskAmendCLI: a local owner is told and gets the mail; `task show` shows the amendment and its history note; a builder without task.manage is refused; a remote owner gets no mail, and the output says its next Loop is told.
- **Mutants caught:** no open check; body replaced instead of appended; no history note; no empty check; no remote check; owner not mailed.

## Cycle 48: an orchestrator may approve Loop plans (D146)

- **The request.** "orchestrator should be able to approve loops". A remote builder's Loop waits for plan approval, which was the human's alone (Principle 2, Q3). On 2026-12-12 plans waited 10 minutes to 3 hours for the human.
- **D146.** A new capability, `loop.approve`. An agent whose persona has it may run `aw loop approve` and `aw loop reject`. Pause, resume, retry, redeliver and purge stay human-only. The human may always approve. An agent without the capability is refused, naming the capability. The watcher mails "awaiting approval" to the human and to each local agent with the capability. Remote agents are left out (they read no mail, D144), and other Loop events still go to the human only.
- aw's built-in orchestrator does **not** get the capability, so a new project keeps the human gate. pixme's and coxswain's orchestrators were given it, with a rule: approve what does what its task asks, within scope; reject with a concrete reason; leave anything touching production, secrets, deleting data or out-of-scope work for the human. The skill's manage reference documents `aw loop plan` / `approve` / `reject`.

### Tests
- TestLoopApproveCapability: with the capability, approve and reject run with the exact argv; pause and purge are still refused; a reviewer without it is refused for both, and nothing runs.
- TestLoopActions: an orchestrator without the capability is refused, naming it.
- TestApprovalMailToPlanDeciders: approval mail reaches the human and the capable orchestrator, not the reviewer or a capable remote agent. A failure goes to the human only.
- **Mutants caught:** no capability check; reject still human-only; deciders not mailed; remote agents included; every event mailed to deciders.

## Cycle 49: harness suggestions and a Start key in the TUI (D147, D148)

- **The requests.** "when switching harness it should have auto complete based on what other agents are using as its too much work to type in the tui"; "there's a kill agent but not a start"; "change the shortcut keys to be more obvious - a attach s start".
- **D147.** `h` on an agent still prefills its own harness. It now also lists the harnesses the team's other agents run on, most used first, each with up to three of its users. The list is like `:`'s: ↑↓ move, tab fills in the highlighted one, and enter takes it if the arrows were used. Otherwise enter switches to the typed text, so a harness nobody runs yet can still be typed. The list shows every choice while the line is as prefilled or empty. Typing narrows it to choices containing the text, ignoring case. The agent's own harness isn't offered.
- **D148.** A Start action (`s`), the other half of Kill. It asks first, works on marked rows, and starts a stopped agent through `Manager.Spawn`, which refuses one that's running and a remote one. Attach moves from `s` to `a`, in the Agents view and in an agent's pane.

### Tests
- TestHarnessChoices: the list's contents, order and users; the agent's own harness left out; tab fills in; typing narrows; arrows then enter switch to the chosen one; typed text not in the list is still switched to.
- TestKillAndRestartAskFirst: Start asks, cancels three ways, and runs once on y.
- TestAttach, the e2e TUI test and the golden header now use `a` to attach.
- **Mutants caught:** no list; unsorted; own harness offered; tab ignored; arrows ignored on enter; no narrowing. The narrowing mutant first survived because an assertion matched padding the box never draws.

## Cycle 50: enter takes the highlighted harness; a spinner while an action runs (D147 fix, D149)

- **The bug.** "harness change is broken now, they are not switching". In pixme the human chose `claude-code claude-opus-5-5` for qa and reviewer, and both were switched to `pi`. The list highlighted the top choice with ▸, but enter took the prefilled line (their current harness, `pi`) unless the arrows had been used. The list also offered bare `pi`, the agent's own harness, because ux ran on it too. A separate typo (`clause-opus-5-5`) left devops stuck on a model Claude Code rejects.
- **The fix (D147).** Enter takes the highlighted choice, as the list shows, except on an empty line the arrows never touched, which is still the persona's harnesses (nothing is highlighted there, and the first ↓ takes the top one). Typed text that isn't exactly a choice is offered last, "as typed", so a harness nobody runs yet can still be chosen. The agent's current harness isn't offered.
- **D149.** "when long tasks are started there should be a spinner next to the operation in the bottom right - so when switching projects you can see its doing something". While `doing` is set (a project switch, kill, restart, start, harness switch…) a braille spinner turns before it on the crumbs line, at `Options.Spin` (100ms in aw tui; 0, none, in tests). It stops when the action reports.

### Tests
- TestHarnessChoices, rewritten around the bug: enter on the prefilled line switches to the highlighted top choice; the arrows, tab, typing, as typed, an empty line, and the first ↓ on an empty line. It checks the one harness call exactly: the prefix match `count` used before let an empty line's wrong switch pass.
- TestSpinnerWhileDoing: a spinner frame shows while a kill is under way, turns on each tick, and stops (no tick, no frame) once the kill reports.
- **Mutants caught:** enter ignoring the highlight (the bug); an empty line taking the top choice (it survived until the exact check); the current harness offered; no as-typed entry; the first ↓ skipping the top; no narrowing; unsorted; no spinner frame; no turning; a spinner that never stops (it hangs, so mutants run with `-timeout`); one that never starts.

## Cycle 51: failure classes, and aw retries infrastructure failures (D150)

- **The request.** "build failure classification with infra retry", the one piece of the parked all-Loop spec (rule 5a) worth having whatever the eval results show. Before this, every failed remote Loop blocked its task (D118), and only a person could run it again (D122), even when the cluster had failed and the agent's work hadn't.
- **D150: classes.** `coxswain.Classify` sorts the reasons coxswain puts on a Loop's Failed condition (read from coxswain's controller, 2026-12-13):
  - **infra** (retried): SandboxFailed, VerifyInfraFailed, WorkspaceLost.
  - **budget**: BudgetExceeded, MaxIterationsExceeded, Stalled, PhaseBlocked. The task may be too big or unclear: split or amend it.
  - **integrity**: TamperedVerify, SubvertedVerify, TestsRemoved, PinNotDescendant. Look at the work before running it again.
  - **setup**: PodUnschedulable, CheckpointUnavailable, VerifyToolchainMismatch. Fix the cluster or setup first; a new round fails the same way.
  - **unknown**: anything else, blocked as before.
  - PodUnschedulable isn't retried: coxswain only fails with it after the pods have waited past its bound, and its message says the node pool must be fixed.
  - OOMKilled crash loops (D130) and failed deliveries (D128, rule 5d) already have their own handling.
- **D150: infra retry, once per round a person started.** A remote task's current Loop Failed with an infra reason, and the round isn't already aw's own retry:
  - SandboxFailed is retried in place (`kubectl-cox retry`), which restarts the sandbox from its checkpoint and keeps the work.
  - The others, which `cox retry` refuses, run the next round from a fresh base, within max_loops, as D122 does.
  - Either way through `Board.RetryAs` (new), which records the note `auto-retry: infra (<reason>)`. The report says "T-n: retried after an infrastructure failure (<reason>), as Loop X". No mail: nothing needs a person yet.
  - **Is this round a retry?** The latest history event that is either an `auto-retry` note or a move. A person's unblock is a move, so the round it starts gets its own retry. An amendment isn't a move, so it doesn't reset the count.
  - **Waiting.** coxswain clears the Failed condition on a retry, so a second failure has a newer `lastTransitionTime` (now decoded as `Loop.FailedAt`, with `FailedMessage`). While the Loop shows a failure from before the retry, aw waits. After `loop_stall` with no change, the task is blocked: "the retry hasn't started".
  - **A second failure** blocks the task. The mail says it failed again after aw retried it once.
- **The blocked mail** now carries coxswain's message, the class and its hint, and "Unblocking T-n runs a new round" (D122). For SandboxFailed it still names `aw loop retry` as the way to restart from the checkpoint.
- **The human's Loop alert** (D103) for an aw agent's infra failure says aw retries it once by itself, instead of telling them to run `aw loop retry`.

### Tests
- TestClassify (coxswain): every reason coxswain sets falls in its class; only infra retries; unknown has no hint.
- TestInfraRetryInPlace (F1): one `cox retry`, the task in progress with the auto-retry note, no mail; the same old failure waits; an amendment meanwhile; the newer failure blocks, with the reason, class, coxswain's message, "failed again after aw retried it once" and the unblock line; the human's unblock runs round 2, whose own failure is retried once.
- TestInfraRetryNewRound (F2): VerifyInfraFailed waits for max_loops, then runs round 2 from a base and never `cox retry`; waits while round 2 isn't listed; round 2 failing (WorkspaceLost) blocks.
- TestInfraRetryNeverStarts (F3): 29m waits, 31m blocks with "hasn't started".
- TestInfraRetryTakesASlot (F2b): a retry run as a new round takes the max_loops slot, so a task later in the same pass waits.
- TestFailedClasses (F4): budget, integrity, setup and an unknown reason block at once with the class and hint, and nothing is retried.
- TestFailed and TestUnblockRetries now use MaxIterationsExceeded, since their infra reasons are retried first.
- TestDecode: the Failed condition's message and time, and nothing from a Failed condition that isn't True.
- TestRetryAs: the note, the in-progress-only rule, and Retry still noting "retry".
- TestRemoteDispatchReport, TestPrintRemoteReport and TestWatchDispatches (F5, through `aw watch --once`): the report field, its line, and the wiring.
- TestLoopEventsFailed: the human's alert for an aw agent's infra failure, and for a Loop of the human's own.

### Results
- **Red:** after the scaffold (`Loop.FailedAt`/`FailedMessage`, a `Classify` returning nothing, `RetryAs` still noting "retry", the `Retried` fields), every new test went red on its assertions. TestPrintRemoteReport and TestRemoteDispatchReport went red until the report was wired; TestWatchDispatches's F5 fails with the CLI wiring removed.
- **Mutants caught:** noretry, once, inplace, maxloops, wait, stall, amendskip, classretry, hint, again, message, decodeat, note, watchreport, alertagent, alerthint.
  - **activecount** (a new-round retry not taking a max_loops slot) survived until TestInfraRetryTakesASlot was added.
- **Simplified:** `autoRetried` first also stopped at a `retry` note. A person's retry always follows their unblock, which is a move, so the check could never decide anything.
- **Moved:** `Classify` began in `remote` and moved to `coxswain`, so the watcher's alert can use it without depending on the dispatcher.

## Cycle 52: endpoints, slots and pools (4e §1, D151)

- **The request.** "yes" to building 4e's capacity part first (decided 2026-12-13 with Claude's defaults: 1 slot per local endpoint, automatic spreading, held nudges). A local vLLM server serves a few requests well, and more only slow every agent on it. Before this, aw would wake every idle agent at once, and every pi persona named one provider, so a team of eight sat on one server.
- **D151: endpoints.** An agent's endpoint is its pi provider (the part of `provider/model` before the slash), or `anthropic` for Claude Code; other runtimes have none.
  - `[endpoints.<name>] slots = N` sets how many requests at once it takes well. 0 means no limit.
  - Without an entry, an endpoint is **local** when its `baseUrl` in pi's `models.json` has a loopback, private or `.local` host; a local one gets 1 slot, a hosted one (including pi's own providers, which aren't in `models.json`) no limit.
  - `Manager.Endpoints` reads each running agent's endpoint from the harness it was started with (`<agent>.harness.json`).
- **D151: pools.** `[pools] qwen = ["vllm/qwen3.8-27b", …]`, and a harness model `pool:qwen` (in a persona, an aw.toml override or `aw harness`).
  - At each start aw picks the member with the fewest running agents on it, counted from their harness records. `aw up` starts agents one at a time, so six agents on three members spread 2/2/2.
  - A tie goes to the member the agent ran on last, so a restart keeps its place (and its server's prompt cache), then to pool order.
  - The record keeps the member as `model` and the pool as `pool`; `aw who` shows "vllm-pi6/qwen3.8-27b (pool qwen)". A pool never reaches the harness's command line.
  - Pools are checked in aw.toml: members are `provider/model`, at least one, none twice. An unknown pool fails the start, naming it.
- **D151: the watcher holds nudges.** Each pass it reads the endpoints and counts the agents reporting busy on each. A mail (📬) or work (⏰) nudge to an agent whose endpoint has as many busy agents as slots is held: nothing is typed, the mail stays un-nudged and the work reminder isn't counted, so both go out on the first pass after a slot frees.
  - Mail from the human always goes out.
  - Each line typed in a pass (a first line, a mail or work nudge) counts as a request at once, so one pass can't fill an endpoint past its slots before the hooks report busy.
  - A hold is reported once, when it starts: `aw watch` prints "holding <agent>'s nudge: vllm is full (1 of 1 slots busy)". The agent's state keeps `held` while it lasts.
  - An unreadable `models.json` leaves capacity unknown, and nothing is held.
- **Not in this cycle:** the `:endpoints` view (§4), sub-agents (§2) and team scaling (§3).
- `aw init`'s sample aw.toml documents `[endpoints]` and `[pools]`, commented out.

### Tests
- TestEndpointsAndPools (config): slots, an explicit 0, an entry without slots, pools; errors for negative slots, an unknown key, an empty pool, a member that isn't provider/model, and a member listed twice.
- TestPoolSpreads (P1, AC 1): six agents spread 2/2/2 in pool order, each recording the pool; no `pool:` on a command line; with b-2 (pi6) and b-4 (vllm) stopped, b-2 restarts on pi6, not on vllm, which comes first; b-4 then goes to vllm.
- TestPoolErrors (P2): an unknown pool names itself; Resolve of a stopped agent previews a pick.
- TestPoolResolveRunning (P4): resolving a running agent doesn't count it against its own member.
- TestEndpoints (E1): a configured local endpoint, an explicit 0, local defaults (loopback name, `.local`, 10/8), hosted, a pi provider not in models.json, Claude Code, and no entry for a stopped agent.
- TestLocalURL (E2): loopback, private ranges, `.local`; public addresses, 172.32/16, empty and malformed URLs aren't local.
- TestNudgeHeldWhileEndpointFull (C1, AC 2): held while another agent on the one-slot endpoint is busy, reported once, sent on the tick after it goes idle; the human's mail goes out while full.
- TestNudgeTakesASlotInTheSameTick (C2): two idle agents with mail on one slot: one nudged, one held.
- TestWorkNudgeHeldWhileEndpointFull (C3): a ⏰ waits, then goes out once a slot frees.
- TestHostedEndpointUnlimited (C4): no [endpoints] entry, a busy neighbour, no hold.
- TestWhoShowsPool and TestPrintRemoteReport (CLI): the pool in `aw who`, and the held line in `aw watch`.

### Results
- **Red:** after the scaffold (the config types not yet copied into Config, `Endpoints` returning nothing, `LocalURL` false, no pool pick, `Report.Held` unset), every new test went red on its assertions except C4, which guards against holding nudges for a hosted endpoint and held trivially. TestWhoShowsPool first failed for a reason that didn't count (pi wasn't on the test's PATH, so the agent had no harness); fixed, and the whopool mutant shows it can fail.
- **Mutants caught** (run on the four packages touched): tieprev, tielast, countself, noprev, localdefault, explicit0, private, dotlocal, poolfield, human, mailhold, workhold, tooknudge, unlimited, countidle, reportonce, twice, whopool, printheld.
  - **countself** survived until TestPoolResolveRunning: during a start the agent's own session is already gone, so only a preview of a running agent shows the difference.
  - **tieprev**, **tielast** and **reportonce** didn't compile at first (a variable left unread), and are caught once rewritten.

## Cycle 53: the :endpoints view (4e §4, D152)

- **The request.** "build the :endpoints view". With D151 the watcher holds nudges while an endpoint is full, and nothing in the TUI showed which endpoints were full, or whose nudges were waiting.
- **D152.** `:endpoints` (alias `ep`) lists each endpoint the running agents use, sorted by name:
  - ENDPOINT; KIND (local or hosted); SLOTS (∞ for no limit); BUSY (agents reporting busy, as n/slots when limited); AGENTS on it; HELD (agents whose mail or work nudge the watcher is holding back).
  - A row is highlighted (the waiting style) when the endpoint is full or holding a nudge, and shows as busy when anyone on it is busy. Enter lists its agents.
  - The snapshot's `Endpoints` comes from `Manager.Endpoints`, the hook statuses and `watch.Held` (new), which reads `held` from the watcher's state. If any of that can't be read, a problem line says so and the other views are unaffected.
- **While building it**, the human added the RTX 5060 on pi14 (qwen4-35b-a3b, llama.cpp behind the model router at 192.168.1.17) to coxswain's qwen pool. It's a new pi provider, `qwen4-5060`, in `~/.pi/agent/models.json` (backed up first). That's config, not aw code.

### Tests
- TestHeldFromStateFile (watch, C5): a held agent and why, read from the state file; empty again once the nudge goes out.
- TestEndpointRows (CLI): two pi agents on a local endpoint (one busy, one held) and a claude-code agent, grouped and sorted; a stopped agent isn't listed.
- TestEndpointsView (UI): hosted, held-not-full, full-nothing-held and idle rows, with their cells and styles; enter lists an endpoint's agents; the `ep` alias.

### Results
- **Red:** after the scaffold (`Snapshot.Endpoints`, `EndpointRow`, a `Held` returning nothing), all three went red on their assertions.
- **Mutants caught:** heldread, busycount, heldrow, wired, kind, unlimited, fullstyle, heldstyle, busystyle, enter, alias.
  - **alias** survived twice. Typed at `:`, "ep" fuzzy-matches "endpoints" and enter takes the suggestion, so the alias only matters when the command runs directly; the test calls `run("ep")`.
  - **enter** didn't compile at first, and is caught once rewritten.
  - The view test first had one highlighted row that was both full and holding a nudge, so it couldn't tell the two causes apart. It now has a row for each.

## TUI fix (user report): the TUI was unusable (D153)

- **The report.** "performance of the tui is degraded a lot, its unusable now". The machine was at load 61–67 on 16 cores: coxswain's qa was running a load test with 8 busy-loop burners plus envtest, pixme's agents were running Playwright browsers, and the kind cluster's API server used most of a core. That load is outside aw, but a CPU profile of `aw tui` on pixme showed aw redoing work every second that it didn't need to:
  - **Profile, settled (40s after start, 20s window):** 33% of a core. 26% went to `usage.Sources` globbing `~/.claude/projects/*/<id>.jsonl` for each of 193 past sessions, 30% to `mail.Store.List` reading and parsing all 4,840 messages, 26% to parsing all 121 task files (twice per refresh), and 20% to process scans for the doctor and the project list every 5s.
  - The first 20s after a start are dominated by the one-off read of every transcript (130M+ for pixme). The reader is incremental after that (D72).
- **D153: caches for things that don't change.**
  - A Claude Code session's transcript never moves: its path is remembered once found. A session with no transcript yet is looked for again.
  - A delivered message is never rewritten (it's written once with O_EXCL, then only renamed for flags and for new/ → cur/): its parse is cached by mailbox and file name without flags. Flags still come from the current name. Each caller gets its own copy.
  - A task's parse is cached against the file's bytes: the file is still read every time, and any change parses it again. Each caller gets a deep copy (Bugs and History too), since callers change tasks.
  - The doctor's problem check and the project list in the TUI run every 30s, not every 5s.
- **After:** the settled profile has no mail or transcript globbing in it; what's left is mostly tasks and process scans, which the last two changes cut.

### Tests
- TestReadCacheIsolated (task): a change to a returned task, its Bugs or its History doesn't reach the next read; a changed file is parsed again.
- TestListCacheIsolated (mail): a change to a message from the cache doesn't reach the next List; a read still shows Seen.
- **Mutants caught:** taskstore, taskload, taskhistory, taskstale, mailload (after the test changed a message that came from the cache, not the first parse).
- **mailkeyflags** survives, as expected: keying by the full name only makes the cache miss after a flag change. That costs speed, not correctness, so no behaviour test can see it.

## Cycle 54: aw run: heavy commands go to the cluster (D154)

- **Why.** devbox runs both teams and was at load 61–68 on 16 cores. The worst of it was test load the agents started locally: coxswain's qa ran envtest 20 times beside 8 busy-loop CPU burners for T-77, pixme's agents ran Playwright browsers, and the kind clusters' API servers and KubeArmor used about 1.5 cores. The human decided: devbox keeps the agents, and test runs go to the cluster. coxswain itself only runs Loops (an agent plus verify), so aw gets its own way to run one command there.
- **D154: `aw run [--image I] [--timeout D] -- command…`.**
  - **Snapshot.** aw commits the worktree as it is, using a temporary index: it reads HEAD's tree, then `git add -A`. That way uncommitted and untracked files are included, ignored ones aren't, and a tracked file that `.gitignore` matches is kept. The commit's parent is HEAD. HEAD, the index and the files are untouched. aw pushes it (`--force`) to `refs/heads/aw/run/<job>` on `git_remote`.
  - **Job.** It's named `run-<who>-<MMDD-hhmmss>-<4 hex>`, within 63 characters. It runs in `[run]`'s context and namespace with backoffLimit 0, activeDeadlineSeconds equal to the timeout, and a TTL of 1h (in case aw dies). It's pinned to the sandbox nodes (nodeSelector plus a toleration for the `coxswain.io/sandbox` taint) and labelled with the agent-watch project, the agent, and `agent-watch/run=true`.
    - An init container (`git_image`, default `alpine/git`) fetches only the snapshot, with depth 1, into an emptyDir at /work. If there's a `git_secret`, its basic-auth pair is the credential helper's.
    - The `run` container runs `sh -c <line>` in `image`, with the requested cpu and memory.
  - **The line.** One argument is a shell line as it is. Several are single-quoted word by word.
  - **Waiting.** aw polls the Job every 3s until it's Complete or Failed. Then it reads the pod: if the run container ran, aw prints its logs and exits with its exit code (`cli.ExitError`, which `main` turns into os.Exit). If the clone failed, aw prints the clone's logs and fails, saying the command never ran.
    - At the timeout, aw deletes the Job and says so.
    - Afterwards aw deletes the Job and the branch, whatever happened.
  - **`[run]`.** `image` is required. `context`, `namespace` (default: [coxswain]'s first namespace), `repo`, `git_remote`, `git_secret` and `kubectl` come from [coxswain] if left out. `git_image` defaults to alpine/git, `timeout` to 30m, and cpu and memory to no request.
  - **Agents are told.** With [run] set, the agent-watch skill gains a "Heavy commands go to the cluster" section, with the image named. It covers what to send there (e2e suites, envtest, load tests, browser tests), that builds and quick unit tests stay local, that CPU burners and load generators never run on devbox, and that a long run should be backgrounded into a scratch file, since output only arrives at the end and agent tool calls time out. `persona.Vars.RunImage` carries the image.
  - `aw init`'s sample has a commented [run].
- **Real runs** (coxswain, homelab cluster):
  - `go version && nproc && …` took 23s end to end on a sandbox node: go1.26.12, 8 cores, the snapshot commit checked out.
  - `exit 7` came back as exit code 7. The branch on GitHub, the Job and its pod were all gone afterwards.
  - envtest: `make setup-envtest` and `hack/run-envtest.sh` ran the whole controller suite (997 specs) in 8 minutes, 9.5 minutes end to end, with nothing on devbox. 3 specs failed; the exit code 1 came back through aw run. The first attempt failed in BeforeSuite because KUBEBUILDER_ASSETS was a relative path (go test runs in the package directory). That was my command line, not aw.
- **Not done.** Output isn't streamed: it arrives when the command ends. Streaming would need a streaming runner in Deps. If aw is killed mid-run, the Job's deadline and TTL clean it up, but the branch is left.

### Tests
- TestRunSettings (config): off without [run]; defaults from [coxswain]; every field settable; works without [coxswain]; image, context, namespace, repo and git_remote are each required.
- TestRunJob (cli):
  - Without [run], aw run fails and runs no kubectl; with no command it fails.
  - The snapshot is on the remote while the Job runs, with the change, the untracked file and the tracked-but-ignored file, and HEAD as parent. The worktree is untouched and the ref is gone afterwards.
  - The Job manifest: kind, namespace, labels, backoff, deadline, restart policy, node selector, toleration, image, workdir, requests, clone image, the clone step's repo, ref, secret and FETCH_HEAD, and the quoted command (`it's`).
  - The output is printed, polling stops when the Job is done, and the Job is deleted.
  - A single argument is passed through as a shell line, and the human's Job is `run-human-…`.
- TestRunFails: exit code 3 comes back as ExitError 3, with the output and cleanup. A failed clone shows the clone's logs and isn't an ExitError.
- TestRunTimeout: at the timeout the Job is deleted, the error says "timed out after 1m", and the ref is removed. `--timeout` and `--image` override [run].
- TestRenderRun (skill) and TestSpawnSkillRun (agent): the section appears only with [run], and the installed skill names the image.
- **Mutants, all caught:** untracked, readtree (after adding the tracked-but-ignored file), parent, refcleanup, jobcleanup, exitcode, exitcmp, timeout, timeoutdelete, failedcond, oneline, quoteescape, clonelogs, timeoutflag, secret, fillsecret, deftimeout, agentrunimage, skillcond.

### Also this session (not code)
- **cox1–3, the sandbox nodes.** 105 dns, proxy and egress-proxy pods of 26 finished Loops were still running. The human approved deleting the pods of finished Loops: 63 dead and completed Job pods went, but the coxswain controller recreated the helper pods within 10s. The bug went to coxswain's orchestrator (message 2ac62615a8).
- **The kind clusters.** The human chose a new test VM for them, rather than Docker on cox3, a k3s sandbox node where Docker's iptables changes could break pod networking. They stay on devbox until the VM exists.

## Cycle 55: aw run's output appears as the command runs (D155)

- **Why.** In cycle 54 an agent saw nothing until the command ended, so a 10-minute e2e run either outlasted the agent's tool timeout or had to be backgrounded and checked blind.
- **First try: `kubectl logs -f`.** It was tested and failed on devbox. Twice it printed `tick 1` and stopped. When kubectl can't create an inotify watcher, it writes `failed to create fsnotify watcher: too many open files` into the stream and exits 0 while the command is still running. A plain `kubectl logs` (no follow) worked every time. Catching up after the follow by counting bytes didn't work either, because the warning is in the stream and the count included it.
- **D155: poll the log.** On each 3-second poll of the Job, aw reads the pod until the run container has started (running or terminated), then reads the whole log on every poll and prints the bytes after what it has printed. When the Job ends, it reads once more. Each byte is printed once. A failed read is retried on the next poll. A command that ends before aw sees it start is printed whole at the end. The pod is read only until the container starts, plus once for the exit code. The cost is a full log read every 3s, which is fine for test output.
- **Real runs** (coxswain, homelab): a loop printing `tick 1..5` 4s apart, then `exit 2`. All five lines arrived as they were printed, about 4s apart, then exit code 2. Twice.
- The skill now says the output appears as the command runs, and still tells agents to background long runs because their tool calls time out.

### Tests
- TestRunJob: the log is read while the command runs, and a read sees part of it. The output is the whole log exactly once.
- TestRunLive:
  - A growing log is printed live (two or more live reads, one partial) and exactly once. The log is read at most once per poll, and the pod only until it starts, plus once.
  - Failed reads are retried.
  - A command that finishes before it's seen to start is printed whole, with no live reads.
  - Nothing is read before the container starts.
- TestRunFails and TestRunTimeout are unchanged.
- **Mutants, all caught:** printall, nocount, nolive, noprint, startedterminated, startnocheck (after restating it, since it didn't compile), and repoll (after the test bounded pod reads). The cycle's first design (follow plus catch-up) was mutation-checked too, before the real run showed it couldn't work.

## Cycle 56: unread mail reaches a remote agent's next Loop (D156)

- **Why.** A Loop runs once with one goal, so a remote agent (a coxswain Loop) can't read mail while it runs (D144 told the sender the mail was lost). What it can do is read mail when its next Loop starts. Unread mail is now folded into the goal of the agent's next Loop.
- **Folding (dispatcher).** When the dispatcher creates a Loop for agent A on task T, it appends a mail section after the task body and any review feedback (so the goal's first line and the PR title don't change). It takes A's unread mail, excluding the kinds its work already takes in (task, changes-requested, approved, merged), mail from the watcher, and mail about a different task. Messages go oldest first, each rendered as `--- <from>, <date>: "<subject>" ---` and body. A body is cut at 2 KiB and the whole section at 8 KiB, oldest dropped first, with a line `N older messages left out; aw mail has them.`.
- **Marked read only once the Loop is created.** The folded message IDs are written to `.aw/state/loops/mail-<task>.json`. A fresh round (built from the integration branch: a new round after a failure/stall/gone Loop) re-includes the earlier IDs as well as new mail, so a restart doesn't lose what round 1 was told; a fork (changes requested, built on the delivered branch) takes only what's new. A failed create leaves everything unread and writes nothing.
- **The sender is told once (D144 amended).** With `fold_mail` on (the default) the watcher's `bounce` replies once in the thread with the "queued" wording, sets the `R` (Replied) flag, and leaves the message unread so it can fold in. The same message gets one reply over any number of passes. Closing a task (done/accepted/rejected) marks the agent's unread mail about it read and sends each sender one `status` message that the task finished before the agent's next Loop.
- **Off switch.** `[coxswain] fold_mail = false` (a `*bool`, defaulting to `true` when unset) keeps D144 exactly as it was: one reply, then the message marked read. Wired into the Dispatcher and the Watcher where the other Coxswain settings are set.

### Tests
- TestFoldMail: one about T-1 and one with no task fold in oldest first after the task body; a `task` message and a watcher message are excluded; the two folded ones are read and `mail-T-1.json` written.
- TestFoldMailCreateFails: a failed create leaves the mail unread and writes no file; the next try folds it in.
- TestFoldMailRounds: a fresh round repeats round 1's mail and adds new; a fork has only the new mail.
- TestFoldMailCaps: three 3000-char bodies fold at the 8 KiB section cap with the oldest dropped and named; each body is cut at 2 KiB.
- TestFoldMailClosedTask: closing a task reads its unread mail and sends one `status` per sender (orchestrator and reviewer), not one per message.
- TestBounceQueued (watch): one queued reply over three passes, the message left unread and flagged Replied; a new message gets its own reply. TestRemoteMailBounced now runs with `fold_mail = false` (the old D144 behaviour).
- TestCoxswainSettings: `fold_mail` defaults to true when unset, and `fold_mail = false` reads as false. TestDispatcherSettings: the dispatcher's `FoldMail` is true by default; TestDispatcherSettingsFoldMailOff: false when set.
- **Environment note:** the pre-existing tmux/session tests in `internal/agent` (17) and `TestSwitchHandoffToCoxswain` (a temp-path-length overrun) fail in this sandbox; they fail identically on the clean tree and are unrelated to this change.
- **Review fixes.** (1) The watcher's `bounce` now reads the watcher's own mail in both modes (it is never answered, queued or left unread). (2) The closed-task sweep tells the sender first and marks the message read only once the reply is sent (so a failed send is retried), collecting errors and returning them to `Pass` (`res.Problems["mail"]`). (3) The 2 KiB body cut is made on a rune boundary, so the folded goal stays valid UTF-8 (TestFoldMailCapsUTF8). (4) Cleanup: the `mailSubject` helper is removed in favour of `subjectLine`, the duplicated `dispatch` doc comment is gone, `foldMail` sorts with `sort.SliceStable`, and `dispatch` returns wrapped errors from `Mail.Read`/`rememberFolded`. Review round 3: the 2 KiB body cut backs up to the start of the split rune (`utf8.RuneStart`), and TestFoldMailCapsUTF8 is a table test on `renderFolded` with pad 0/1/2 over 3-byte "€" runes.

## Cycle 57: setting a task's branch again records nothing (D157)

- **Why.** While a delivered Loop's review-request keeps failing (e.g. the reviewer is unknown to the mail directory), the dispatcher calls `delivered()` on every watcher pass, and `delivered()` calls `SetBranch` before the send. Each call appended an identical `(branch <name>)` history line, so the task's history filled with one duplicate per pass.
- **Fix.** `Board.SetBranch` now returns `nil` immediately (no `b.record`, no write) when `t.Branch` already equals `branch`. Setting a different branch still records one event as before.
- **Tests.** `TestSetBranchSameIsNoop` (task): two `SetBranch` calls with the same branch leave exactly one `"branch …"` event; a third call with a different branch adds a second event. `TestSetBranchOnceWhenReviewRequestFails` (remote): two passes over a Delivered Loop whose reviewer is unknown to the directory record the branch once and report the send failure on each pass.

## Cycle 58: aw loop acts only on this project's Loops (D158)

- **Why.** `findLoop` checked a bare name against `c.List()` (scoped by the `[coxswain]` selector), but a namespace-qualified ref ("ns/name") returned at once unchecked, so an agent with `loop.approve` in one project could approve another project's Loop in a shared namespace (the watcher's own approval mail names Loops as "ns/name").
- **Fix.** In `findLoop` only: with a selector set, a qualified ref must name a Loop `c.List()` returns (same namespace and name), else `loop "<ns>/<name>" is not one of this project's Loops (selector <selector>)`. Without a selector, a qualified ref passes through unchecked exactly as before. A bare name keeps its current lookup; the "no loop" error names the selector when one is set.
- **Tests.** `TestLoopSelectorScopesActions` (cli): with a selector, approving an unlisted `other-ns/other-loop` fails with "not one of this project's Loops" and runs no cox verb; a listed Loop approves by bare name and by ns/name; the "no loop" error mentions the selector; without a selector a qualified ref still passes through unchecked.

## Cycle 59: max_active, shared by every project's Loops (auto-loops A1, D159)

- **Why.** Three projects (coxswain, pixme, agent-watch) run Loops on the same three sandbox nodes, and each dispatched as if it were alone. Auto mode (docs/specs/auto-loops.md) schedules Loops by itself, so it needs a limit every project shares. This is step 1 of A1; endpoint groups and cross-project agent counts come next.
- **D159 `~/.config/aw/cluster.toml`** (`$AW_CLUSTER_CONFIG`, else `$XDG_CONFIG_HOME/aw`, else `~/.config/aw`): `[loops] max_active`, `tokens_per_day`, `endpoint`, `[endpoints.*]` and `[groups]`. Only `max_active` is used so far. Unknown keys, negative limits and an endpoint in two groups are refused. A missing file is no limits; a broken one stops aw, naming its path.
- **The gate.** With max_active set, the dispatcher lists every Loop in the namespaces, without the project selector (`Dispatcher.AllLoops`, a copy of the client), and counts those running: not Succeeded, Failed or Paused (a paused Loop has no sandbox). Every path that starts or restarts a Loop checks it first: a new dispatch, a carry-over (D137), the next round on unblock (D122/D127, where a stuck Loop it deletes frees its slot), aw's infrastructure retry in place or as a new round (D150), and resuming a paused Loop (D130). A Loop started earlier in the same pass counts. If the list fails, nothing starts and the problem is mailed once ("couldn't count the cluster's Loops").
- **Waiting is visible.** `Result.Waiting` holds each task's reason ("2/3 Loops active"). The watcher prints "T-n waits for a Loop slot: …" when a wait starts or its reason changes, not every pass, and mails nobody (`watcher.json` `remote_waiting`).
- Counting is read-only: D158 still limits acting to the project's own Loops.

### Tests
- TestParseCluster, TestParseClusterRejects, TestLoadClusterMissing, TestClusterPath (config).
- TestClusterMaxActive (another project's Loop holds the slot, the task stays assigned with the reason; an unknown count starts nothing; a paused Loop doesn't count), TestClusterMaxActiveRetry (D150 new-round retry waits), TestClusterMaxActiveResume (resume waits), TestClusterMaxActiveOff (no listing without max_active) (remote).
- TestDispatcherClusterSettings (the file reaches the dispatcher; counting lists without `-l` and leaves the project's client alone; a broken file names itself), TestPrintRemoteReport (cli); TestRemoteWaitingReport (watch).
- **Mutants caught:** paused counts as running; the list error ignored; the plain dispatch ungated; the infra retry ungated; the resume ungated; listing with max_active off. The carry-over gate shares the helper but has no test of its own.

## Cycle 60: approve and reject retry while the plan-reading pod is pending (auto-loops A3, D160)

- **Why.** coxswain's approve and reject read the plan (to hash it) in a short "peek" pod before writing anything. While that pod is Pending they fail with "plan peek pod did not run (phase=Pending)", and the human had to run the command again (T-2, 2026-12-14). Auto mode approves without a person, so it has to ride this out.
- **D160.** `aw loop approve` and `reject` (only) try up to 3 times, 15s apart, when the error or output contains "plan peek pod did not run". A failed attempt changes nothing, so a retry is safe. Each retry prints one line to stderr; after 3 the error says the plan-reading pod never started. Any other error fails at once. The wait is `Deps.Sleep` (from D154).
- Built by a subagent in its own worktree, alongside cycle 59, and reviewed before the merge.

### Tests
- TestLoopApproveRetriesPendingPeek (cli): pending twice then success (3 calls, 2 sleeps of 15s, only the last output printed); pending every time (fails, says 3 tries); another error (fails at once, no sleep); reject pending once (2 calls, the reason on both).
- **Mutants caught:** never retry; retry on any error.

## Cycle 61: endpoint groups, and Loops counted on the model (auto-loops A1, D161)

- **Why.** The vllm balancer (.20) serves from the same two GPUs as vllm-pi6 and vllm-pi8, so counting each endpoint alone counts the hardware twice. That's why the balancer was kept out of the `qwen` pool. Remote Loops also call the same model, but D151 counted only local agents, so local nudges went out while Loops were filling the GPUs.
- **D161 (cluster.toml).** `[groups.<name>] endpoints = [...]`, `slots = n`: the group is full when the busy count across its members reaches `slots` (the hardware's real capacity). Each member is still full at its own slots. `[endpoints.<name>] slots` in cluster.toml overrides each project's count. `[loops] endpoint` names the endpoint the Loops' model counts against. The spec is amended: the first draft's groups were bare member lists with no capacity.
- **Counting.** New package `internal/capacity` (`Ledger`: `Add`, `AddLoop`, `Busy`, `Full`) replaces the watcher's per-endpoint map. At each Loop poll, the watcher lists every project's Loops (no selector) and counts those in Planning or Implementing as busy on the Loop endpoint; Verifying runs checks, not the model. Capacity is now worked out after the Loop poll in each tick. A full group reads "qwen-gpus is full (2 of 2 slots busy, 2 by Loops)". If listing fails, the last count stands.
- Not yet: the dispatcher's model gate (a Loop waits while its endpoint's group is full), which is in A2.

### Tests
- TestLedgerGroups, TestLedgerLoops, TestLedgerNoGroups (capacity); TestParseCluster/Rejects with group slots (config).
- TestNudgeHeldWhileGroupFull (a Loop fills a one-slot group and holds a local nudge, which goes out once the Loop is Verifying), TestNudgeClusterEndpointSlots (watch); TestWatcherClusterSettings (cli).
- **Mutants caught:** Loops not counted; cluster slots ignored; Verifying counted; the group limit ignored; an endpoint's own slots ignored.

## Cycle 62: other projects' busy agents share the capacity (auto-loops A1, D162)

- **Why.** coxswain, pixme and agent-watch run local agents on the same vllm GPUs, but each watcher counted only its own agents, so three teams could each fill the "two" slots at once.
- **D162.** When cluster.toml sets `[endpoints]` or `[groups]`, the watcher also counts every other project's running, busy local agents on their endpoints, using the D134 projects list: remembered projects plus those with aw processes running. Each project is loaded the way the TUI's switcher loads it, at most every 10s. A project that can't be read counts nothing. Without those tables, behaviour is unchanged.
- This finishes A1: Loops are limited cluster-wide (D159), and endpoints, hardware groups, Loops and every project's agents share one count (D161, D162). The dispatcher's model and budget gates come with the queue in A2.

### Tests
- TestNudgeHeldByOtherProjects (watch); TestOtherProjectsBusy (another project's busy agent counts, its idle one doesn't, and a project doesn't count its own as others'), TestWatcherClusterSettings, which now also checks OtherBusy is on only with the tables (cli).
- **Mutants caught:** others ignored; own counted; idle counted; not wired.

## Cycle 63: task priority, and @remote assignment (auto-loops A2, D163)

- **Why.** A2's queue orders queued tasks by priority, then oldest assignment, and takes tasks assigned to `@remote` as well as to a named remote agent. Tasks had no priority, and `@remote` wasn't an owner aw knew. This cycle adds both; the dispatcher's ordering comes separately and uses `task.Rank`.
- **Priority.** `task.Task` has `priority` (`urgent`, `normal`, `low`). Empty means normal, and normal is stored as empty, so it isn't written to the file. `task.ValidPriority` refuses anything else ("unknown priority \"high\" (priorities: urgent, normal, low)"). `task.Rank(priority string) int` and `(*Task).Rank()` give the sort key: urgent 0, normal or empty 1, low 2. An unknown value ranks as normal. `Board.New` checks the priority before taking an ID. `Board.SetPriority` changes an open task's priority with one history event (`priority low`) and leaves the state alone. Setting the same priority again records nothing, as with D157's branch.
- **CLI.** `aw task new --priority`, and `aw task amend --priority`, with or without `-m`. A priority change on its own mails no one, since it orders the queue and doesn't change the work. With `-m` too, the amendment is mailed as before. `aw task show` prints `Priority: urgent` when the priority isn't normal. `aw task list` marks the ID, `T-1!` for urgent and `T-3↓` for low, so it needs no new column. `--json` rows have `priority` (left out when normal).
- **D163: `@remote` resolves at assign time.** The spec left open whether the owner stays `@remote` until the dispatcher picks an agent. Instead, `aw task assign T-n @remote` (and the TUI's assign, which uses the same `assignTask`) picks the remote agent (`runtime = "coxswain"`) with the fewest open tasks. Ties go to config order, and the task being assigned isn't counted. From there it's an ordinary assignment, so the checks, the mail and the history all name a real agent, and the output says `assigned T-1 to cox-builder-1 (@remote) (assigned), and mailed them`. With no remote agents it fails with "no remote agents: add one with runtime = \"coxswain\"". The spec's A2 "What's queued" bullet is amended.

### Tests
- TestPriority (task): the Rank values for each priority, by func and by method; ValidPriority; New refuses `high` and creates nothing; urgent is saved and written; normal is saved as empty and not written.
- TestSetPriority (task): one `priority low` event and the state kept; the same priority again records nothing; normal clears it; `asap` and a closed task are refused.
- TestTaskPriorityCLI (cli): `new --priority` urgent/low/high; show and list marks, with normal unmarked; JSON; `amend --priority` alone mails no one and is in the history; amend with both; bad value, nothing to amend, and the capability are refused.
- TestAssignRemote (cli): no remote agents is an error. With two remote agents, a tie goes to config order, then fewest open tasks, closed tasks don't count, and reassigning doesn't count the task itself. The chosen agent is the owner, keeps `--reviewer`, is in the history and is mailed.
- **Mutants, all caught:** urgentrank, lowrank, methodrank, validset (anything valid), newvalid, newstored (normal written), newdropped, samenoop, setopen, setstored, tieorder (`<=`), fewest (`>`), closedcount, selfcount, remoteonly, noremoteerr, listmark, showline, jsonrow, newflag, alonereturn, via.

## Cycle 64: the model gate, a Loop waits while its GPUs are full (auto-loops A2, D164)

- **Why.** D161 and D162 hold local nudges while Loops fill the shared GPUs, but nothing stopped a new Loop from starting while local agents or other Loops already filled them. Auto mode starts Loops on its own, so it needs the second gate in A2's list: model.
- **D164.** With `[loops] endpoint` in cluster.toml, the dispatcher builds a capacity ledger before starting anything (`Dispatcher.Model`). It counts every project's busy local agents on their endpoints (this project's own plus D162's others), with the project's and cluster.toml's slot counts and cluster.toml's groups. It adds every project's Loops in Pending, Planning or Implementing on the Loop endpoint; Pending counts because a just-started Loop plans next, so it isn't counted twice on the next pass. A Loop starts only while the endpoint and its group have room, and each start takes a slot for the rest of the pass. A stuck Loop the start replaces frees its slot first. The task waits with the ledger's reason, e.g. "qwen-gpus is full (2 of 2 slots busy, 1 by Loops)". With the model gate on, every project's Loops are listed even without max_active.
- `capacity.Ledger.DropLoops` takes Loops back off, for a replaced Loop.

### Tests
- TestModelGate (a busy local agent fills the group; another project's planning Loop fills it; once it's Verifying one task starts, and that start fills the group for the second), TestModelGateOff (remote).
- TestDispatcherClusterSettings (the Loop endpoint and groups reach the dispatcher, and every project's Loops are listed), TestOtherProjectsBusy (the model ledger counts the project's own busy agents and the other projects') (cli).
- **Mutants caught:** a start not counted; Verifying counted; the model gate off; listing with no gate; own busy agents ignored; others ignored. Not tested: freeing a replaced stuck Loop's model slot (it mirrors D159's freed, which is tested).

## Cycle 65: the queue goes by priority, then the oldest assignment (auto-loops A2, D165)

- **Why.** The dispatcher took tasks in ID order, so once gates (D159, D164) left room for fewer Loops than tasks waiting, an old low-priority task beat a new urgent one.
- **D165.** Each pass, the dispatcher orders the tasks by priority (D163's `Rank`: urgent, normal, low), then by when each was last assigned (its last move to assigned), then by ID. A task never assigned goes last. Every gate then fills in that order.

### Tests
- TestQueueOrder (remote): four tasks with one slot per pass dispatch urgent first, then the earlier-assigned normal one (assigned before a lower ID), then the other normal, then low.
- **Mutants caught:** priority ignored; assignment time ignored; no ordering.

## Cycle 66: the daily Loop budget, shared by every project (auto-loops A2, D166)

- **Why.** Auto mode starts Loops whenever capacity allows, so without a cap it could spend tokens all day. The decision was one budget shared across projects.
- **D166.** With `[loops] tokens_per_day` in cluster.toml, the dispatcher sums today's Loop tokens before starting anything. `capacity.Spend` records every project's Loops created today (UTC) in `$XDG_STATE_HOME/agent-watch/loop-tokens.json`, keeping the most tokens each Loop was seen with, so a Loop deleted later in the day still counts. A new UTC day starts at zero.
  - **Over budget:** nothing starts (new dispatches, next rounds, retries, resumes). The task waits with "budget 50.1M/50.0M tokens today". The problem "budget" carries one stable text per limit, so the human gets one mail ("no Loop starts: budget") until it clears, about once a day. Running Loops go on.
  - **Unreadable record:** nothing starts, with "budget unknown: …".
- **Known gap:** two watchers writing at the same moment can lose one update. A Loop still listed is put back on the next pass; only a Loop deleted in that window could go uncounted.

### Tests
- TestSpend (capacity): today's Loops only; a Loop gone from the list still counts; growth counts once; never lower; a new day starts at zero.
- TestBudgetGate (remote): over budget waits with the count and a stable problem; an unknown spend starts nothing; under budget dispatches and clears the problem.
- TestRemoteWaitingReport (the budget mail), TestPrintRemoteReport, TestDispatcherClusterSettings (tokens_per_day reaches the dispatcher, and the record lands under the state dir) (watch, cli).
- **Mutants caught:** over budget starts; an unknown spend starts; the count lowered; yesterday's Loops counted; no day reset; the budget mail plain.

## Cycle 67: aw queue and :queue, the remote queue with its reasons (auto-loops A2, D167)

- **Why.** A2 says a task that waits records why, and that `aw queue` and a `:queue` view list the queued tasks in order with their reasons. The watcher already kept the reasons (D159, D164) in `watcher.json`, but nothing showed them, so the human couldn't see what the dispatcher would start next or what held it back.
- **D167.** A task is queued when its owner is a remote agent and it is `assigned`, or `changes-requested` (waiting for its next round). In-progress tasks aren't queued: their Loop has started. The rows are in the dispatcher's order (D165's `remote.Queue`, used as it is), and each has the watcher's last reason for it. With no reason recorded, the watcher hasn't held it back, so the first says `next` and the rest `queued`. A reason the watcher recorded for a task that isn't queued any more isn't shown.
- `watch.Waiting(stateFile)` reads `remote_waiting`, beside `watch.Held`. A missing file means no reasons, and a damaged one is an error.
- **CLI.** `aw queue` prints `#`, ID (with D163's priority mark), title, owner, state and why; `--json` rows have `position`, `id`, `priority` (left out when normal), `title`, `owner`, `state` and `why`. With nothing queued it says "nothing queued for remote agents" (`[]` in JSON).
- **TUI.** `:queue` (alias `qu`) shows the same columns, read-only. `queueRows` builds the rows once for both: aw queue prints them and the TUI backend puts them in `Snapshot.Queue`. A damaged state costs the queue (a problem line), not the snapshot. A resource can now say what its unscoped view shows when it has no rows (`none`), since `empty` only spoke for scoped views.

### Tests
- TestWaitingFromStateFile (watch): a missing file is no reasons; the reasons a tick saved are read back; cleared when the wait ends; a damaged file is an error.
- TestQueue (cli): empty, in text and JSON. A local agent's task, an in-progress one and an unassigned one are left out; urgent comes first, then the changes-requested task assigned before a lower ID, then normal, then low, with marks. Without a watcher state the first is next and the rest queued; with one, the reasons replace them and a non-queued task's reason isn't shown; JSON; the TUI backend's `Snapshot.Queue` has the same rows; a damaged state is an error.
- TestQueueView (ui): `:queue` shows the rows with marks and reasons in the given order, and the empty message.
- **Mutants, all caught:** remoteonly (local owners queued), noassigned, nochanges, anyopen (in-progress queued), noorder, noreason, nonext, allnext, position (from 0), nomark, noprio (JSON), noempty, nulljson, waiterr (a damaged state ignored), backend (Snapshot.Queue not filled), readnone (Waiting returns nothing), uinone, uimark, uiwhy.

## Cycle 68: projects take turns at the shared limits (auto-loops A2, D168)

- **Why.** With max_active, the model gate and the budget shared (D159, D164, D166), whichever watcher polled first after a slot freed took it. A project that polls more often, or simply got lucky, could keep the others waiting.
- **D168.** Watchers share `$XDG_STATE_HOME/agent-watch/loop-turns.json` (`capacity.Turns`). Each pass, each records whether it has tasks waiting on the shared limits, and when its last Loop started. That is the later of its record and its newest Loop in the cluster, set to now when it started one this pass, and never lowered. Before starting a Loop that every shared limit allows, a project waits if another project is also waiting and started its last Loop earlier (a tie goes by name): "after pixme, whose last Loop started earlier". A record older than 5 minutes counts for nothing, so a stopped watcher holds nobody back. The order is strict, so two projects can't wait on each other. It's on only with a shared limit set; a read or write failure is the problem "turns", mailed once.

### Tests
- TestTurns (capacity): waiting and older goes first; not waiting, stale or newer doesn't; ties by name; a start seen in the cluster counts but never lowers the record.
- TestFairTurns (remote): acme waits for pixme; after pixme starts, acme starts and records it, so pixme is next; with nothing left waiting acme holds nobody back. TestDispatcherClusterSettings checks the record's path (cli).
- **Mutants caught:** no yield; a start not recorded; always recorded as waiting; not wired; stale records counted; no tie-break; the record lowered.

## Cycle 69: aw mail purge marks stale mail read (D169)

- **Why.** Agents' inboxes filled with unread mail nobody would act on: pixme's qa had 45 unread (39 FYI "T-n merged into main"), coxswain's devops 24 from days ago, the remote cox-builder-1 19 about long-finished tasks, and the human inboxes 92, 74 and 20, mostly watcher status. The watcher nudged each once and the agents never read them. The counts show in `aw who` and the TUI, and D156 folds a remote agent's unread mail into its next Loop's goal, so stale mail is noise there too.
- **D169: `aw mail purge`.** Marks stale unread messages read, new/ to cur/ with the S flag, as `aw mail read` does (`Store.MarkSeen`). Nothing is deleted, so history and threads stay.
  - **Stale** (either): unread and older than `--older-than` (default `72h`; Go durations or days, `7d`, `1.5d`; `0` turns it off; negative refused), or naming a task (Task header) that is closed, accepted or rejected (not `Open()`); `--keep-finished` turns that off. A message that is both counts as finished task.
  - **Never purged:** mail from the human to an agent by the finished-task rule alone (only by age; the human's own inbox has no such exception), and anything younger than 1h (`mail.PurgeFloor`), whatever the criteria.
  - **Whose inbox:** an agent only its own (naming another agent, or `--all`, is refused). The human: the human inbox with no args, the agents it names (`aw mail purge qa builder-2`), or `--all` (every agent's, then the human's). Names and `--all` together are refused.
  - **Output:** one line per mailbox, `qa: 4 marked read (2 finished task, 2 older than 72h), 3 left unread`; a `total:` line when there's more than one. `--dry-run` says "would be marked read", lists each message under its line (id, from, age, subject, why: `finished task T-1` or `older than 72h`) and changes nothing.
  - The rule is the pure `mail.PurgeRule.Why(m, box, now)` (Keep, FinishedTask, OlderThan); the CLI looks each task up once per run.

### Tests
- TestStaleWhy (mail): fresh and open; finished; old; exactly the age isn't older; old and finished counts as finished; the 1h floor beats a finished task and a 1m age; just past the floor; human to agent kept by finished task, purged by age; human to human finished; keep-finished; older-than 0.
- TestMailPurgeCriteria (cli): both by default, `--keep-finished`, `--older-than 0`, neither, `4d` and `5d`, and the 1h floor (`--older-than 1m` leaves only the in-flight message), checking the line and new/.
- TestMailPurgeKeepsHumanAndInFlight, TestMailPurgeDryRun (the listing, and new/ unchanged), TestMailPurgeScopes (agent refused for another box and `--all`, unknown name, names with `--all`, human default, named agents with the total), TestMailPurgeAll, TestMailPurgeBadAge, TestParseAge (cli).
- **Mutants, all caught:** nofloor, humanignored, humantohuman (human's own inbox exempt too), oldfirst (age counted before finished), agege (`>=`), zeroon (`--older-than 0` not off), keepinverted, openinverted, dryMarks (dry run marks), agentother, agentall, allnohuman, totalone (total for one box), dayshours, negative, leftcount, humandefault, unknownname, bothallnamed.

## Cycle 70: plan approval, aw's rules first, then the orchestrator (auto-loops A3, D170)

- **Why.** D146 lets an orchestrator with `loop.approve` approve a remote builder's plan, but nothing stopped it approving a bad one. T-2's first plan would have replaced the repo's PLAN.md. Auto mode needs rules the orchestrator can't get past, and a way back to the human when it doesn't decide.
- **D170 `[auto]`** in aw.toml: `approve = "human" | "orchestrator"` (default human, today's behaviour), `protect` (path globs added to the defaults PLAN.md, .github/**, go.mod, go.sum, **/*secret*, **/*credential*, .aw/**), `max_plan_bytes` (8 KiB) and `approve_wait` (30m).
- **The rules** (`internal/auto`): the plan mentions no protected path, matched on whole path-like words (`**` spans directories, `*` doesn't); it isn't over `max_plan_bytes`; and today's Loop budget (D166's record, read only) isn't spent. The first broken rule is the reason.
- **With approve = orchestrator**, when a plan awaits approval the watcher reads it (`cox plan`) and checks the rules.
  - **Plan can't be read yet** (peek pod pending): nothing is mailed; it's tried again at the next poll.
  - **A rule fails:** mailed to the human only, "plan stopped by a rule", naming it.
  - **All rules pass:** mailed to the plan deciders only. If none of them has decided after `approve_wait`, the human gets "orchestrator hasn't decided", once.
  - **A re-plan** starts over.
- **`aw loop approve` run by an agent** re-checks the rules in every mode and refuses with the reason (reject is always allowed; the human is never checked). Reading the plan retries a pending peek pod as D160 does. In human mode this tightens D146: the coxswain team's orchestrator can no longer approve a plan touching PLAN.md or go.mod.

### Tests
- TestAutoApprove (config); TestCheckPlan (auto: T-2's plan, backticks, globs at any depth, whole paths only, `*` within a directory, size, budget).
- TestAutoApproveRouting (watch: unreadable plan retried; clean plan to the orchestrator only; stopped plan to the human naming the rule; handed over after approve_wait, once; a re-plan back to the orchestrator).
- TestLoopApproveRules (an agent refused, approve never run; reject allowed; the human not checked; a clean plan approved), TestWatcherAutoApprove (cli).
- **Mutants caught:** `**` without depth; `*` across directories; prefix matching; budget ignored; size ignored; a peek error mailed; the human mailed too; escalated twice; escalated early; no re-check; the reason ignored; no default protect list.

## Cycle 71: aw task wait, so deliberate waits aren't nudged or escalated (D171)

- **Why.** The watcher treats every new or blocked task as the orchestrator's move. It nudged the orchestrator about tasks it had looked at and rightly left waiting: pixme's T-217 (built on T-218, still in test), T-219 (after T-217), and coxswain's T-86 (the next release cut) and T-78 (the human's ghcr change). After 3 nudges each it mailed the human. About 31 of those "orchestrator hasn't moved T-n" mails sat unread on 2026-12-14, and the orchestrators' panes showed them correctly waiting every time.
- **D171 `aw task wait T-n --until "what"`** (task.manage): a new or blocked task is marked as waiting for something outside the team. It's a history note (`waiting: what`), and it lasts until anything else happens to the task: a move, an amendment or a priority change. A waiting task is nobody's move, so it gets no nudge and no escalation. `aw task show` prints "Waiting for: …".
- **How the orchestrator learns it:** the work nudge about a new or blocked task ends with the hint `aw task wait T-n --until "..."`, so an orchestrator with a project-local persona learns it too. The escalation mail names it, and the built-in orchestrator persona has a line about it. A truly stuck task, with nobody marking a wait, still reaches the human as before.

### Tests
- TestWait (task): new and blocked can wait, assigned can't; a reason is required; an amendment, a move or a priority change ends the wait.
- TestWorkNudgeSkipsWaiting (watch): the waiting task gets no nudge or escalation; the other blocked task's nudge carries the hint.
- TestTaskWaitCLI (cli): wait, show, task.manage only, a reason required, an amendment ends it.
- **Mutants caught:** waiting tasks nudged; no hint; any state may wait; a wait that never ends; show silent.

## Cycle 72: a Loop out of steps gets one round with twice the steps (auto-loops A6, D172)

- **Why.** When a Loop's agent uses up `maxSteps` without a final answer, coxswain holds it in PhaseBlocked and, after 3 attempts, fails it (`Failed:PhaseBlocked`, "maxSteps reached without a final answer"). aw blocked the task to a person every time, though the usual fix is simply more steps. With no one watching in auto mode, that's a stall.
- **D172.** A Loop that failed PhaseBlocked with "maxSteps reached" (in its failure message or blocked reason) runs the next round with `spec.loop.maxSteps` doubled. That's the template's value, or the runner's 25 when the template sets none, and it's an override for that round only. It happens once per task (history note `auto-steps: …`) and waits for max_loops and every cluster gate like any start. The watcher prints it with the retries ("T-1 cox-builder-1-t-1-2 maxSteps 50"). If it runs out of steps again, the task is blocked to the task managers, normally the orchestrator, which owns splitting: "too big for one Loop … Split it into smaller tasks … or amend it smaller and unblock it." Any other PhaseBlocked is blocked as before.
- The other A6 bullets need nothing new. D150's single infrastructure retry and D127's stuck-Loop handling stay, their blocked mail already goes to the orchestrator (`ReportTo`), and running out of rounds still goes to it with the history.

### Tests
- TestMaxStepsBump (remote): round 1 keeps the template's steps; out of steps → round 2 with 50, after max_loops frees; out of steps again → blocked, "too big for one Loop" to the orchestrator.
- TestMaxStepsBumpOnlySteps: another PhaseBlocked isn't bumped; the template's 120 doubles to 240; "maxSteps reached" in the blocked reason counts.
- **Mutants caught:** bumping forever; not doubled; any PhaseBlocked bumped; the template ignored; not gated.

## Cycle 73: auto merging needs a real reviewer (auto-loops A4, D173)

- **Why.** Merging by rules (A5) trusts the reviewer's approval of the latest round. A project with no real reviewer, or with agent-watch's remote placeholder, would have no review at all.
- **D173.** `[auto] merge = "human" | "rules"` (default human), with `after_merge_check` and `after_accept` (used from D174 and D175). `Config.AutoProblem` reports when merge = rules and no local agent's persona can review. A remote placeholder reviewer doesn't count until review Loops exist (all-loop §4). `aw up` refuses with that reason; `aw doctor` lists it as a problem, and so do `aw who` and the TUI.
- **Who reviews:** merging by rules, a delivered remote task with no reviewer goes to the project's first local reviewer instead of stopping with "has no reviewer". Without auto mode, nothing changes (AC 9).

### Tests
- TestAutoMergeNeedsReviewer (config: defaults, set, no reviewer, a remote reviewer doesn't count, a bad value).
- TestAutoMergeNeedsReviewerCLI (cli: up refused, doctor fails, the problem shown, up with a reviewer); TestDeliveredDefaultReviewer (remote).
- **Mutants caught:** a remote reviewer counting; up starting anyway; doctor silent; the default reviewer outside auto mode; review-request to nobody.

## Cycle 74: the watcher merges an approved remote task by aw's rules (auto-loops A5, D174)

- **Why.** In auto mode an approved task sat waiting for devops or the human to run `aw merge`.
- **D174.** With `[auto] merge = "rules"`, the dispatcher merges an approved remote task once the task's current Loop delivered (its verify passed), and only if that Loop's branch is the branch the reviewer approved. An earlier round's Loop never counts. `Dispatcher.Merge` (cli `p.autoMerge`) then checks two more things:
  - The diff against the integration branch touches no `protect` path; otherwise it's refused, naming the file and the rule, and left for `aw merge`.
  - The main checkout is clean and on the integration branch; otherwise it waits and retries on the next pass.
- **Merging:** it then merges exactly as `aw merge` does. The body moved into `mergeTask`, which both share: the merged mail goes to the managers and qa, the qa worktrees sync, and a conflict sends changes-requested to the owner (D12).
- **Who it sends as:** the first `merge` holder, or the watcher in a project with none. `task.Allowed` lets the watcher send `merged` and an approved task's conflict `changes-requested`, nothing else.
- **What people see:** a refused merge is mailed once to the human, "T-n not merged automatically", with the reason, and shown in the watch line.
- **Paths:** A5's "the diff stays inside the task's paths" isn't checked, because tasks have no `paths` field yet. The protect rules cover the safety part.

### Tests
- TestAutoMergeDispatch (remote): a stale-branch Loop isn't merged; merged, wait, refused and merge = human.
- TestAutoMerge (cli, real git): protected path refused; dirty checkout waits; main untouched; the merge moves the task to in-qa with mail from devops.
- TestWatcherMayMerge (task), plus the watch and loop report checks.
- **Mutants caught:** a stale branch merged; merge = human merging; protect ignored; a dirty checkout merged; always sending as the watcher; the watcher sending anything; a plain problem mail.

## Cycle 75: the check after merging, with revert and bug (auto-loops A5, D175)

- **Why.** A merge by rules trusts verify and review, but the integration branch can still break: two branches that each pass alone can fail together.
- **D175.** `[auto] after_merge_check` (for example `aw run -- go test ./...`) runs with sh in the main checkout right after the watcher's merge commit, before anyone is told. `mergeTask` gained a `check` argument; `aw merge` passes nil. The watcher waits for it, up to 30 minutes.
- **It fails:**
  - `git revert -m 1` the merge;
  - file an urgent bug (`Board.Report`, parent the task, the check's output's last 4000 bytes in the body);
  - block the task ("after_merge_check failed; merge reverted; T-n filed");
  - mail the human, cc the managers ("T-1 merged and reverted… (T-2 filed)").
  - qa never gets a merged mail for it. The watch line says "T-1 reverted, T-2 filed". If the revert itself fails, the problem says the integration branch is broken until someone reverts it by hand.
- **It passes:** the merged mail goes out as before. With no qa agent, the watcher sends qa-passed and then accepted to the managers. `task.Allowed` lets the watcher send these only from in-qa and qa-passed.

### Tests
- TestAutoMergeCheck (cli, real git: fails, passes, no qa); TestWatcherMayAccept (task); the dispatcher's reverted move.
- **Mutants caught:** check ignored; check skipped; no revert; the bug not urgent; the task not blocked; no-qa stuck in in-qa; qa skipped when there is a qa agent; the watcher failing QA.

## Cycle 76: after_accept, never under a running Loop (auto-loops A5, D176)

- **D176.** `[auto] after_accept` (for example `make install`) runs with sh in the project root, once per batch of newly accepted tasks. It never runs for tasks accepted before the watcher first looked (state `accepted`, `accepted_init`). It waits while any of the project's own Loops is still running, that is, not Succeeded or Failed at the last poll, so a hook that restarts things never pulls the rug from a running Loop. The watch line says what it did; a failure is mailed to the human once with the output.
- **Tests:** TestAfterAccept (watch), TestPrintReportAfterAccept. **Mutants caught:** running under a Loop; running for history; running every pass; a Succeeded Loop counting as running.

## Cycle 77: the daily digest; Loop event mail to the orchestrator (auto-loops A7, D177)

- **Why.** In auto mode the human shouldn't get a mail per Loop event, but should see the day at a glance.
- **D177.** `Config.AutoOn` is true when approve = orchestrator or merge = rules. The watcher then keeps the day's log (state `day`):
  - dispatched;
  - delivered (review-request);
  - merged;
  - reverted;
  - Loops that failed.
- **The digest:** when the local day turns, the human gets one mail, "digest YYYY-MM-DD". It has those lines (or "No Loop work."), that day's Loop tokens when a `tokens_per_day` ledger is kept, and "Needs you:" with the blocked tasks.
- **Mail that still goes to the human at once:** plans stopped by a rule (D170), orchestrator approvals overdue, "not merged automatically" (D174), reverts (D175), budget, and after_accept failures.
- **Loop event mail** (failed, paused, suspicious, delivered) goes to the task managers instead of the human in auto mode. The orchestrator owns unblocking.
- **Tests:** TestDigest (watch), TestAutoOn (config). **Mutants caught:** Loop mail to the human; a digest every pass; a blank quiet day; needs omitted; merged lost; approve-only not counting as auto. The cli wiring (Digest, LoopMailTo, DayTokens set when AutoOn) is a few plain assignments, untested.

## Cycle 78: a Paused Loop aw no longer needs is cleaned up (D178)

- **Why.** pixme's builder-2-t-11-1 sat Paused (ModelUnavailable) for 46h after T-11 closed. D126's cleanup only took finished Loops, so a paused one whose task was over stayed for ever.
- **D178.** A Paused Loop is deleted once it's loop_retention old, under the same rules as a finished one: a later round replaced it, or its task is over or gone. An open task's latest paused round is kept, even by `aw loop purge --all`, because unblocking resumes it (D130).
- **Tests:** TestCleanupPausedLoops. **Mutants caught:** paused kept; purge --all taking a resumable paused round.

## Cycle 79: review Loops (all-loop §4, D179)

- **Why.** Auto merging needs a real reviewer (D173), and that meant a local agent. A remote-only team (agent-watch's), or a team moving off local agents (pixme), had no reviewer. The all-loop spec's first step is review Loops.
- **D179.** `[coxswain] review_loops = true` makes a remote agent whose persona may review run each review as a coxswain Loop. `Config.Reviewer()` is the default reviewer: a local reviewer first, otherwise with review_loops a remote one. It counts for `[auto] merge = "rules"`, and a delivered task with no reviewer gets it.
- **The review pass** runs before builds in each dispatcher pass. For a task in review whose reviewer reviews in Loops, it starts `<reviewer>-t-n-k` from the reviewer's template (`.aw/loops/reviewer.yaml`) with these settings:
  - `workspace.ref` set to the delivered branch;
  - `delivery: None`;
  - `approval: Auto`;
  - one acceptance check, `cat .aw-review.json`.
  - The goal says it's a read-only review: diff against the integration branch, what to check, P1/P2 block and P3 doesn't, and the verdict as JSON, `{"verdict": "approved"|"changes-requested", "summary", "findings": [{severity, file, line, text}]}`.
- **How the verdict comes back.** coxswain keeps a passing verify's check output in `status.verify.checkOutputs` (coxswain T-73), and aw decodes it, along with `spec.workspace.ref`, into `coxswain.Loop`. The verdict is the last JSON object in that output with a known verdict.
- **What aw does with it:**
  - It's sent as the reviewer, to the owner, as approved or changes-requested, with the findings as lines ("- P1 a.go:3 nil deref"), and the reviewer's review-requests for the task are marked read.
  - changes-requested forks the build's next round with the findings in its goal (D119).
  - approved goes to merging by rules (D174) or to a person.
- **Rules:**
  - A review counts only for the branch it ran on, so a new round's branch gets a new review.
  - A running review isn't doubled.
  - A failed review Loop, or one with no verdict, is re-run once for that branch; a second one blocks the task to the managers.
  - Review Loops take the same gates as builds: max_loops, max_active, model group, budget and turns.
  - review-request joins the mail a remote agent takes in, so it isn't bounced (D144).
- **The refactor:** `createLoop` is the manifest code that build and review Loops share. Its template, metadata, repo and secret come from `dispatchSteps`.
- **Needs** a coxswain controller with T-73. The live one (b76e09c, 2026-12-12) predates it, so until it's redeployed a review Loop finds no output and the task is blocked after two tries.

### Tests
- TestReviewLoop: changes-requested, then the fork with findings, then a new branch's review approved.
- TestReviewLoopNoVerdict; TestReviewLoopGated (max_active, flag off); TestParseVerdict; TestDecodeRefAndCheckOutputs; config Reviewer; the bounce test.
- **Mutants caught:**
  - an old branch's review counting;
  - a double review;
  - retrying forever, or never retrying;
  - any JSON counting as a verdict;
  - the verdict having to start the output;
  - findings dropped;
  - a review delivering a PR or waiting for plan approval;
  - review Loops ungated;
  - review-requests left unread;
  - review Loops without the flag;
  - a remote reviewer counting without the flag.

## Cycle 80: a load-aware gate with priority for the GPU group (D180)

- **Why.** The slot gate (D151, D161) counted busy agents, and a busy agent held a slot for its whole turn. pixme's builder-2 spent an hour in one turn that was mostly tool calls, one model request every 30s or so. Meanwhile the gate said "vllm is full (4 of 4)" while pi6 and pi8 had nothing waiting. qa's merged mail sat unread for 20 minutes, and T-221's Loop never started.
- **D180.** A cluster.toml group can name its servers' vLLM `/metrics` URLs. While aw can read them, it judges the group on the servers' real load, and the slot counts of the group and its endpoints don't apply. The group is full when:
  - more than `max_waiting` (default 0) requests are queued in vLLM;
  - a server's KV cache is at `max_kv` (default 0.9);
  - `burst` (default 2) new turns or Loops started in the last `window` (default 30s), so one quiet reading doesn't start everything at once.
- **Reading the metrics:** they're read at most every 5s, and summed across servers, except the KV cache, where the fullest server counts. If they can't be read, aw counts slots as before.
- **Priority:**
  - An idle agent with unread mail that moves a task along (merged, review-request, approved, changes-requested, qa-passed, qa-failed, not from the human) reserves a start.
  - Loops and Normal work (work reminders, other mail) wait while starts are reserved; the urgent nudge itself goes ahead. This holds in both modes (slots too).
  - The human's mail always goes out (D151).
  - Kickoffs and Loop starts count against the burst.
- **Where it lives:** each project's watcher holds the gates (`p.gates()`), so the record of recent starts lasts across passes. The burst is per watcher process; three projects means up to three times it.
- **Waiting reasons** come from the gate: "qwen-gpus busy: 2 requests waiting in vLLM", "KV cache 93%", "2 new turns in the last 30s", "after 1 waiting with merged, review or QA work".

### Tests
- TestParseMetrics, TestGateLoad, TestGateFull, TestLedgerGate, TestStartLoopCountsBurst (capacity).
- TestClusterLoadGate (config); TestUrgentMailFirst, TestLoadGate (watch); TestLoopWaitsForUrgent (remote).
- **Mutants caught:**
  - the queue or the KV cache ignored;
  - no burst;
  - no reservation, in gate and in slot mode;
  - the last server's KV cache counted instead of the fullest;
  - no cache;
  - the gate unused;
  - the watcher reserving nothing;
  - a nudge never urgent;
  - a Loop treated as urgent;
  - a Loop start not counted.

## Cycle 81: PLAN.md out of the default protected paths (D181)

- **Why.** pixme's first auto-mode Loop (builder-1-t-221-1) had a clean plan, but aw's rules stopped it with "mentions protected path PLAN.md". The plan only said "the harness writes PLAN.md from my reply", because coxswain's planner writes its plan as PLAN.md. Every coxswain plan names it, so the orchestrator could never approve one.
- **D181.** PLAN.md is out of `config.DefaultProtect`. A repo whose own PLAN.md matters, like agent-watch with its design doc (the case the default came from), lists it in `[auto] protect`. The spec's default list and AC 5 are updated.
- **Tests:** TestDefaultsAllowPlanFile (auto). T-2's plan is still stopped as a project rule. TestAutoApprove and TestLoopApproveRules now use .github instead.

## Cycle 82: a word in a plan isn't a path (D182)

- **Why.** pixme's second auto-mode plan (builder-2-t-217-1) was stopped with "mentions protected path credentials (protected: **/*credential*)". The plan only said in prose that the sandbox has no push credentials. The globs matched any word.
- **D182.** A plan word is checked against the protected globs only if it looks like a path, with a `/` or a `.` in it, or if it's exactly a protected name (so a project's `Makefile` still matches). A directory written with a trailing slash ("secrets/") matches its glob.
- **Tests:** TestCheckPlan gained a word that isn't a path, a file, a directory and an exact name. **Mutants caught:** words counting as paths; exact names skipped; a directory not a path; the trailing slash.

## Cycle 83: the check after merging runs in the background (D183)

- **Why.** pixme's check after merging is about to gain browser tests in an `aw run` Job, taking 10 to 20 minutes. The check ran inside the watcher's tick, so the whole team would have gone unsupervised (no nudges, restarts or dispatch) for that long. Even `go test` held it for minutes.
- **D183.** `mergeTask` is split into `mergeBranch` and `announceMerge`. `aw merge` keeps its check in line. `autoMerge` merges, then runs the check in a goroutine and waits `checkGrace` (2s) for it, so a quick check settles on the same tick as before. Otherwise it returns Wait, and a later tick reverts or announces (with QA passed and accepted when there's no qa agent). `.aw/state/merge-checks/T-n.json` records the check: a restarted watcher runs it again if the merge commit is still an ancestor of HEAD, and skips the checks before a merge. While any check runs, other merges wait.
- **Tests:** TestAutoMergeCheckBackground (passing and failing checks, with a restart in the middle and a dirty checkout after it), plus the existing TestAutoMergeCheck. Race detector clean.
- **Mutants caught:** other merges not held; no re-run after a restart (caught only once the dirty checkout was added); no file; file left; a failure not reverted; the tick waiting for the whole check; pending checks ignored.

## Cycle 84: only long-running aw processes are stale (D184)

- **Why.** The user got the warning "a new version of the binary is there" for an `aw run`, a baseline browser run that was going while aw was reinstalled, and there's no way to restart an `aw run`.
- **D184.** The doctor's stale-binary finding (also shown by `aw up` and the TUI) lists only `aw watch`, `aw tui` and bare `aw`, which run until stopped. Every other command, `aw run` included, ends by itself and uses the new binary next time. The doctor's own process is still named.
- **Tests:** TestDoctorStale gained an `aw run` (not named) and a bare `aw` (named). **Mutants caught:** every command counted; the bare `aw` not counted; argument handling with no subcommand.

## Cycle 85: a review verdict survives a cut-short output (D185)

- **Why.** pixme's second review Loop (reviewer-t-217-1) approved T-217, but aw read no verdict and started the Loop again. The kubelet keeps only 4 KiB of a pod's termination log, so coxswain records only the tail of a long check output (T-73). The verdict JSON starts with "verdict", which was cut off. T-221's short verdict had fit whole.
- **D185.** The review check is now `cat .aw-review.json && echo && grep … | sed …`. It prints the first `"verdict"` value again on a last line, `AW-VERDICT <verdict>`, and still fails with no file. `parseVerdict` prefers a whole JSON verdict. If there isn't one, it takes the last line's verdict, with what's left of the output (its end, where the findings are) as the review text, without coxswain's TRUNCATED marker. The goal also asks for a verdict file under 1 KB.
- **Tests:** TestParseVerdict (the whole JSON wins; a cut-short output; an unknown verdict on the last line) and TestVerdictCheck (runs the check with sh: no file fails; the first verdict is printed last even when a finding has its own "verdict" key).
- **Mutants caught:** a missing file passing; no whole-JSON preference; any verdict on the last line; the marker kept; the last `"verdict"` taken instead of the first (caught only once the finding had its own key); the old check.

## Cycle 86: unblocking a review-blocked task reviews it again (D186)

- **Why.** T-217 was blocked after two review Loops that aw couldn't read (D185). The block mail says "unblock it to review it again", but the dispatcher counted every review Loop on the branch, so an unblocked task would be blocked again on the next tick.
- **D186.** Only review Loops created at or after the task's last unblock (from its history) count toward the two tries.
- **Tests:** TestReviewLoopNoVerdict continues past the block: unblock, a third review starts, and its verdict approves. **Mutants caught:** all Loops counted; a Loop made at the unblock time not counted; unblocks never found (caught only once the test read the unblock time from the history itself).

## Cycle 87: aw queue shows review and merge waits (D187)

- **Why.** T-217, unblocked for a third review, waited for a Loop slot (3/3 active), but `aw queue` said "nothing queued". It listed only assigned and changes-requested tasks, so neither a review Loop's wait (D179) nor a merge's, including D183's "after_merge_check running", ever showed.
- **D187.** After the queue, `aw queue` and `:queue` list, unnumbered ("-"), every in-review or approved task the watcher has a wait reason for. An in-progress task's wait still isn't shown (D167). `QueueRow.Pos()` renders the position.
- **Tests:** TestQueueWaitingOutside (an in-review and an approved task shown after the queue; in-progress and local tasks not; the TUI snapshot the same). **Mutants caught:** every wait shown; none shown; 0 instead of "-"; approved tasks left out.

## Cycle 88: unblocking a task whose bugs are fixed returns it to qa (D188)

- **Why.** pixme's orchestrator blocked T-221 after qa failed it, to wait for its bug T-223. `settleParent` only moves a parent back to in-qa while the parent is in qa-failed, so T-223 being fixed would leave T-221 blocked. Unblocking it would put it in qa-failed with nothing left to move it.
- **D188.** `Unblock` into qa-failed checks the task's bugs. If there are any and all are resolved, it goes to in-qa. The history note stays "unblock" (D186 reads it).
- **Tests:** TestUnblockAfterBugs (one bug open: qa-failed; all resolved: in-qa; no bugs: qa-failed). **Mutants caught:** never to in-qa; an open bug treated as resolved; no bugs treated as all resolved (caught only once that case was added).

## Cycle 89: the check after merging knows its merge (D189)

- **Why.** pixme's check picks browser specs from `git diff --name-only HEAD^1 HEAD`. With the check in the background (D183), HEAD can move on before that line runs, for example after a commit to fix the check itself, and the check would then test the wrong files.
- **D189.** The watcher's after_merge_check gets `AW_TASK` and `AW_MERGE_HEAD` in its environment. `runHook` and `afterMergeCheck` take extra environment entries. after_accept is unchanged.
- **Tests:** TestAutoMergeCheck's passing case checks both variables. **Mutant caught:** no environment.

## Cycle 90: a reverted merge is re-applied, not "merged" as nothing (D190)

- **Why.** After a false revert, T-217 was unblocked and merged again. Its branch's commits were already in main's history, so `git merge` did nothing. aw then ran the check on unchanged main, which passed, sent "T-217 merged" naming a commit without T-217, and moved it to qa. Claude re-applied it by hand (pixme 13fc1c3).
- **D190.** `mergeBranch` first checks whether the branch is already an ancestor of HEAD. If so and `revertOf` finds aw's revert of the task's merge (`Revert "Merge T-n: …`) that hasn't been re-applied since, it reverts that revert, as a commit named `Reapply T-n: …`, and that commit is what the check judges and the mail names. With no such revert, it refuses: "already in main: there's nothing to merge". `aw merge` gets the same behaviour.
- **Tests:** TestAutoMergeAfterRevert (a failing check reverts; after an unblock, a passing check re-applies the change as `Reapply T-1:`, and the task goes to qa; a third merge is refused). **Mutants caught:** no ancestor check; re-applies not seen; no refusal; the commit not renamed.

## Cycle 91: how-tos on demand, `aw guide` (D191)

- **Why.** The human asked for persona detail to live behind links that don't flood the context. Personas with the agent-watch skill already open references only when needed. Personas without one (`skill.Inline`) get every reference pasted into their prompt, so a long how-to would cost every session.
- **D191.** `references/test-strategy.md` (gated on `qa`) holds the detail: the test impact map's format, selection, measuring with JSON reporters and `aw run`, flaky rates, escape checks, the skip list, and handing script changes to a builder. `skill.OnDemand` marks references that `Inline` leaves out and names instead ("More, when the work calls for it: `aw guide test-strategy`"). `aw guide [topic]` prints a reference, or lists the ones the caller's capabilities allow; the human sees all. The qa persona's strategy section (here and in pixme and coxswain) is now two lines and a pointer: 2,671 bytes down to 2,052.
- **Tests:** TestOnDemand (inline names it and leaves it out; not named to an agent who can't read it; Guide for qa, refused for a builder), TestGuide (CLI), and TestRender (qa has the reference; the link pattern now allows hyphens). **Mutants caught:** inlined anyway; ungated; not named; an agent seeing every guide.

## Cycle 92: scheduled jobs, the scheduler (D192)

- **Why.** The scheduled-jobs spec's step 1. aw cleaned up and reported only as a side effect, and the digest was the one thing it did on a timer, wired straight into the tick. Every later job (cleanup, summary, health, ...) needs a timer that survives restarts, never runs inside the tick (lesson 4, D183) and never runs twice at once.
- **D192.**
  - **Config:** `[schedule]` with `quiet = "HH:MM-HH:MM"` (parsed and kept; only LLM jobs will use it), and `[schedule.<name>]` command jobs: exactly one of `every` (a Go duration) or `at` ("HH:MM" local), `run` (a shell line), `timeout` (default 30m), `on_fail` = summary (default, recorded only), mail (one mail to the human per failed run) or task (filed with the output, the task managers told). The spec's future built-in names without `run` are refused as "not built yet"; other names need `run`. Absent = no jobs.
  - **The digest** is the built-in job `digest`: what it sends and when (the local day turning) are unchanged. Its runs are recorded in schedule.json; `aw schedule` lists it when it's on, and `aw schedule run digest` mails the day so far without touching the watcher's day log. An empty `[schedule.digest]` turns it on outside auto mode; any setting in it is refused.
  - **Due:** `every` has passed since the last start, or the latest `at` time (today's, or yesterday's if today's hasn't come) is after the last start. A job that never ran is due. Counting from the last start means a watcher down for 5 periods runs it once.
  - **Running** (`internal/schedule`): the tick only collects finished runs and starts due ones in a goroutine, as D183 does. `sh -c` in the project root with `AW_JOB`, in its own process group, which is killed at the timeout. One run per job: the runner's own map, and the record's `running` with its pid. A `running` record whose process is gone (or is this process, after a restart) is marked `interrupted` and the job runs again by its normal rule; on_fail doesn't fire for it. A live other process (`aw schedule run`) holds it.
  - **State:** `.aw/state/schedule.json` (written with WriteAtomic under a flock shared with `aw schedule run`): per job the last start, end, result (ok, failed, timeout, running, interrupted), exit code and the output's last 4 KiB. `schedule.jsonl`: one line per finished run (job, start, end, result, exit, bytes). A failure mail puts the tail first and the job, result and exit code on its last line (lesson 2).
  - **CLI:** `aw schedule [--json]` (job, kind, every/at, last start, result, next due) and `aw schedule run <job>` (the human only; output to the terminal, recorded the same way, refused while a live process runs it, fails with the job). `aw watch --once` waits for the jobs its pass started and records them.
- **Tests:** TestScheduleConfig (config); TestDue (every and at, never ran, boundary, 5 periods missed, yesterday's at missed), TestEveryAcrossRestarts (AC 1: hourly across a restart, 5 hours down runs once), TestRunningAndInterrupted (not started twice, even with its record gone; interrupted on restart and run again; held by a live process; interrupted when that process dies; `aw schedule run` refused), TestTimeoutKillsGroup (a backgrounded grandchild dies too), TestOnFail, TestTailBounded, TestRunNow (schedule); TestScheduleInTick (the tick isn't held; the digest recorded) and TestDigest unchanged (watch); TestScheduleCommands (CLI). Race detector clean.
- **Mutants caught:**
  - the every boundary (`After` for `!Before`), every always due, at without yesterday's time, at never due;
  - a missed run once per period (the start moved back a period);
  - no in-process guard (caught only once the test lost the record mid-run), no recorded-running guard;
  - no interrupted on restart, a live other process interrupted, a dead one kept;
  - no process-group kill, no Setpgid, no timeout result;
  - no jsonl line from the tick or from `aw schedule run`;
  - on_fail never, no mail, no task;
  - the head kept instead of the tail;
  - the tick running the job in line (hangs);
  - `aw schedule run` ignoring a running job;
  - the digest not recorded, the tick ignoring the scheduler, the scheduler not wired, `--once` not waiting;
  - config: both every and at accepted, run not required.
- **Left for later:** `every` takes Go durations, so the spec's "7d" is "168h" for now. Quiet hours are parsed but unused until LLM jobs. Machine-wide jobs in cluster.toml (step 12), the `:schedule` TUI view and the summary job reading schedule.jsonl come with their steps.

## Cycle 93: an agent isn't held by its own reservation (D193)

- **Why.** pixme's orchestrator sat idle with 13 unread mails, held by "qwen4-5060 is full (0 of 1 slots busy)". It had been nudged about urgent mail (D180) it hadn't read yet, so each pass reserved the endpoint's one slot for it. With nothing new to nudge about, its only way back in was the work reminder at Normal priority, which counts reservations as busy. The orchestrator was waiting for a slot reserved for itself.
- **D193.** The watcher remembers which agents it reserved a start for this pass. `full` and `took` treat such an agent's turn as Urgent: it uses its own reservation and gives it back. Other agents still wait behind it as before.
- **Tests:** TestOwnReservationDoesNotHold (urgent mail nudged and left unread, then a new task: the reminder goes out; the architect's new mail still waits). **Mutants caught:** `full` without the raise (held at "0 of 1"); every agent raised to Urgent (TestUrgentMailFirst fails). Taking the turn at Normal, without giving the reservation back, survives with a one-slot endpoint: the ledger is rebuilt every pass and the turn's own busy count holds others back anyway.

## Cycle 94: a scheduled job doesn't outlive its watcher unseen (D194)

- **Why.** Reviewing D192: a job runs in its own process group, so killing the watcher (as every `make install` restart does) leaves the job running. The next watcher marked it interrupted, but the job went on, unrecorded, and could overlap the next run.
- **D194.** `execute` starts the command, then tells the runner its process group, which the record keeps as `group` while the run is the record's own (same start, this process). When a watcher marks a run interrupted, it first kills that group, and the tail says "its leftover processes were stopped". `aw schedule run` records its group the same way.
- **Tests:** TestInterruptedStopsGroup (a running job's record names a live group; a record whose process is gone and whose group lives on is marked interrupted, the group is killed, not started again before it's due). **Mutants caught:** no kill; the group never recorded; the callback never called; the group kept after the kill.

## Cycle 95: a check whose task was blocked meanwhile is still settled (D195)

- **Why.** pixme's reviewer approved T-226 and the watcher merged it and started its check. Two minutes later the orchestrator blocked T-226, because the human's cluster run showed the branch fails. `pendingCheck` settles a check only when `autoMerge` is called for that check's own task, which happens only while the task is approved. So T-226's finished check was never collected. Every other merge, including T-227 (approved and verified), waited behind "T-226's check after merging is running", which was no longer true.
- **D195.** When `pendingCheck` meets a finished check belonging to another task, `settleOther` settles it. If that task is still approved, it's settled as usual. Otherwise the check file goes. A failure is reverted and a bug filed as before, without blocking a task that's already blocked. A pass keeps the merge and tells the human and the managers that the task was moved while its check ran, announcing nothing. Then the merge that asked goes on.
- **Tests:** TestAutoMergeCheckSettledWhenBlocked (pass and fail, blocked while the check runs; another task's merge settles it; the task stays blocked; a failure is reverted with its bug filed and the human told; a pass keeps the merge and the human is told; no check file is left). **Mutants caught:** never settled; blocking an already blocked task; no mail on a pass; the check file left.

## Cycle 96: no reply to a sender who has left the team (D196)

- **Why.** pixme's watcher printed `not dispatched mail: unknown recipient "devops"` on every pass. When a remote agent's task finishes, `closedMail` (D156) tells each sender of its unread mail that the agent never saw it, and marks the mail read only once that reply is sent. devops had left pixme's team (`devops = 0`), so the reply always failed and the message was retried forever.
- **D196.** A sender that isn't the human and isn't in the team gets no reply. Its message is still marked read.
- **Tests:** TestFoldMailClosedTaskSenderGone (mail from devops, the orchestrator and the human on a closed task: no problem reported, nothing left unread, the orchestrator and the human told once each). **Mutants caught:** a missing sender still told; the human counted as gone (caught only once the human's mail was added).

## Cycle 97: a plan may mention a protected path (D197)

- **Why.** T-229's plan was stopped twice overnight because its text mentioned `.github/workflows/ci.yml` ("CI runs npm run test:js") and then `.github/**` (quoting the orchestrator's rejection). It was a test-only fix, and it cost more than an hour and two replans. The human decided that plans and docs like backlogs may mention protected files.
- **D197.** `Rules.Check` stops a plan only when it says it will change a protected path: a change word comes before the path in its sentence (a line, a `;` clause, or text ending in a full stop and a space) and no negation does. `Rules.Mentions` lists every protected path the plan names; the watcher adds that to the orchestrator's approval mail, so it can still reject a plan that changes one in words aw doesn't catch. The merge rule (D174) is unchanged: aw never merges a diff that touches a protected path. Changes are still stopped because a pushed branch with an edited workflow runs that workflow on GitHub before any merge.
- **Tests:** TestPlanProtectedPaths (changes stopped: replace PLAN.md, update go.mod, add/change/touch/edit; mentions not stopped: T-229's context sentence, "don't touch .github/**", a read, a change in another sentence, a backlog line), TestAutoApproveRouting (the orchestrator's mail names the mention), TestWatcherAutoApprove (a change stops, a mention is a note). **Mutants caught:** negations ignored; no sentence split; every mention a change; no mention a change; the note left out of the orchestrator's mail; the note dropped in `checkPlan`.

## Cycle 98: the daily summary replaces the digest (D198)

- **Why.** The scheduled-jobs spec's step 2 (S6), next by the human's choice (Open question 6). The digest said what happened, not what only the human can decide: pushes waiting, merges aw refused by its rules, plans a rule stopped, PRs from Loops already merged locally. Those sat in separate mails or nowhere, and came back as new mail rather than as one list with ages.
- **D198.**
  - **The summary** replaces the digest (decided: replacing it, no copy to the managers). It goes to the human only at `[schedule.summary] at` (default 08:00 local). It's on in auto mode, as the digest was, and outside it with `[schedule.summary]`. `[schedule.digest]` is still read as its old name (it may take `at`; both tables at once is an error). It takes only `at`. Due is the scheduler's rule: the latest 08:00 is after the last summary, so a watcher down for days sends one. The watcher keeps `summary_last` in watcher.json. A state from the digest (a day log, no `summary_last`) counts from that day's midnight, so the first summary after the upgrade isn't a day late. A watcher with no state starts counting at its first pass.
  - **Body:** "Needs you (n):", one line per decision (kind, age, what, the command), or "Needs you: nothing."; then "Blocked (n): T-x Title (age)"; then "Done since <last summary>: 1 dispatched (T-1), 1 to review (T-1), 1 merged (T-2), 1 reverted (...), 1 failed (loop)" or "no Loop work"; then yesterday's Loop tokens. Spend beyond Loop tokens, Disk and Health are left out: their data isn't at hand yet (the health and cleanup jobs).
  - **Decisions** (`internal/decisions`, deterministic, no LLM): a slice of {kind, text, command, key, since} that later jobs (cleanup, lessons) add to.
    - **push:** `git rev-list --count <branch>@{upstream}..<branch>` in the project root, with the tasks merged in those commits; the command is `git push <remote> <branch>`. No upstream: quietly nothing.
    - **merge:** `autoMerge`'s refusal (D174) is recorded in `.aw/state/pending.json` (one added line in automerge.go). It stays while the task is still approved; the command is `aw merge T-x`.
    - **plan:** the watcher records a plan stopped by a rule with its approval event. It stays while that Loop is still AwaitingApproval on the same iteration and attempt; the command is `aw loop approve ns/name | aw loop reject ns/name --reason ...`.
    - **PR:** `gh pr list --state open --json number,headRefName,headRefOid`. A PR whose head commit is in the integration branch (`git merge-base --is-ancestor`) gets `gh pr close <n>`. gh runs only for a github.com origin, through `Deps.Run` in tests, and only to read. If it fails, there's one note ("PRs not checked: ..."), and the stored PR decisions keep their ages instead of being dropped as settled.
  - **Deduplicated across days:** `.aw/state/decisions.json` keeps each key's first-seen time ("push", "merge:T-230", "plan:ns/name", "pr:605"; a recorded merge or plan counts from when it was recorded). Each open decision shows once with its age: new, minutes, hours up to 48, then days. One that no longer holds is dropped, and a settled merge or plan leaves pending.json. Both files are written under a flock shared by the watcher and `aw decisions`.
  - **`aw decisions [--json]`** works the list out afresh with the same code. **`:decisions`** in the TUI shows the last list worked out (decisions.json), so a refresh never runs git or gh.
  - **Schedule:** the built-in job is `summary` ("daily at 08:00", next from the scheduler's `Next`). A stored `digest` record is its last run until the summary runs. `aw schedule run summary` (or `digest`) mails the summary so far and leaves the watcher's log alone. `schedule.LastAt` is exported for the watcher.
- **Tests:** TestCurrent (all four sources; refused-and-merged, re-planned and gone plans forgotten; ages kept the next day; push done, task merged, Loop re-planned and gh down on day 3: one note, the PR's age kept for when gh is back; no upstream, no note; the stored list) and TestAge (decisions). TestSummary replaces TestDigest: nothing at midnight or 07:59; one summary at 08:00, decisions first; blocked with its age; the work since; yesterday's tokens; no copy to the orchestrator; one a day; a quiet day's summary showing the push at 24h; three days missed sends one. TestSummaryFromDigestState, TestAutoApproveRouting (the stopped plan becomes a decision with both commands, the clean plan doesn't), TestScheduleInTick (recorded as "summary") (watch). TestScheduleConfig (config). TestDecisions (real git with a bare github.com-path origin, a real refusal, gh faked: three decisions, JSON, ages a day later, `:decisions` without gh, pushed plus gh down, no gh for a non-GitHub origin) and TestScheduleCommands (summary listed at 07:30, the stored digest record read, run as summary and digest) (CLI). TestDecisionsView (ui).
- **Mutants caught:**
  - a refusal kept after its task left approved; a re-planned Loop keeping the old stop; first-seen times not kept; gh down dropping the PR decision; unmerged PRs proposed (decisions);
  - the summary time not advanced (a summary every pass); sent when the day turns instead of at summary_at; a copy to the managers; the stopped plan not recorded; the digest's state ignored on upgrade (watch);
  - gh asked for a non-GitHub origin; the refusal not recorded; the stored digest record not read (CLI).
- **Left for later:** the time setting is `[schedule.summary] at` (the spec's config form) rather than a separate `summary_at` key. `summary_to` isn't built (the human decided: the human only). The PR source isn't limited to Loops' PRs: any open PR whose head is merged is proposed, since deleted Loops no longer name their PRs. Cleanup and lesson decisions come with their jobs. Spend, Disk and Health come with health and cleanup.

## Cycle 99: a check before merging (D199)

- **Why.** pixme's T-226 and T-229 merged with tests that a cluster run had already shown failing: the reviewer approved before the warning reached the orchestrator, so each merge cost a revert, a bug and a follow-up task. The check after merging (D175, D183) catches a bad merge but only after it lands. The human took the recommendation to check before merging.
- **D199.** `[auto] before_merge_check` runs on a trial merge of the approved branch into the integration branch, in a detached worktree under `.aw/state/pre-merge/`, with `AW_TASK`, `AW_MERGE_HEAD` (the trial merge) and `AW_HOME`, so a line written for `after_merge_check` (pixme's runs `aw run`) works unchanged. A failure merges nothing and sends `changes-requested` to the owner, cc the managers, with the output. A pass merges; `after_merge_check` is skipped when the merge's tree is the tree checked, and runs when the integration branch moved meanwhile. The check runs in the background (checkGrace, as D183), one at a time, holding other merges. Its state file keeps a pass by branch tip across restarts; a new tip is checked again. A conflicting trial merge runs no check, and the real merge reports the conflict. A branch already in the integration branch (D190's re-apply) skips it.
- **Tests:** TestAutoMergeBeforeCheck: fails (main unmoved, task changes-requested, the owner gets the output, no after check, no worktree or state left), passes (the env: AW_TASK, AW_MERGE_HEAD, AW_HOME, the trial merge's parent is main, run outside the main checkout; merged; after check skipped), background (waits, holds another task, main moves meanwhile, then merges and the after check runs). **Mutants caught:** after check never skipped; after check skipped whatever the tree; a failure treated as a pass; other merges not held; AW_HOME missing; trial worktree not removed; the result not waited for.

## Cycle 100: cleanup, dry run first (D200)

- **Why.** The scheduled-jobs spec's step 3 (S1). After one day of auto mode pixme held 253 MB of agent worktrees (builder-1's and builder-2's, both now remote), 43 git worktrees, 229 local `aw/*` branches and jsonl logs that only grow. aw cleaned up only as a side effect (D129's remote branches, D178's Loops, `aw mail purge` by hand). The human decided: a dry run, then a yes for each kind (Open question 1); scratchpads are report only (Open question 2).
- **D200.**
  - **Kinds** (`internal/cleanup`, deterministic, no LLM), each a safe rule and what goes to the human instead:
    - **worktrees:** `.aw/worktrees/<agent>` of an agent not in the team or now remote, registered with git, with an empty `git status --porcelain` (ignored files don't count) and no commit in `git rev-list HEAD --not <integration> --remotes`. Removed with `git worktree remove` (never `--force`, so git refuses a dirty one too); its branch stays for the branches kind. Changes or such commits: a decision "worktree .aw/worktrees/x (not in the team) has changes: ?? wip.txt", command `git -C .aw/worktrees/x status`. A local agent's worktree is in use and isn't looked at.
    - **branches:** local `refs/heads/aw/*` not checked out in any worktree (the main checkout included), merged into the integration branch (`merge-base --is-ancestor`), and either naming no task (`aw/<agent>/T-<n>`) or naming one closed, accepted or rejected more than `keep` ago. A merged branch of an open task, or of one finished within keep, stays. Deleted with `git branch -d`. An unmerged branch of a task finished more than keep ago is a decision with `git branch -D`; an unmerged branch with no task is left alone, unmentioned.
    - **prune:** a prunable entry of `git worktree list --porcelain` whose path is under `.aw` and whose folder is gone is removed alone with `git worktree remove <path>`. Not `git worktree prune`: it prunes every linked worktree's entry, and the rule is never to touch those aw didn't make.
    - **mail:** `aw mail purge`'s code over every mailbox (`purgeRule`, extracted from the command, and `purgeBox`), with `mail_keep` as its `--older-than`; a dry run only counts.
    - **logs:** `.aw/state/*.jsonl` over `log_max` is renamed into `state/old/<name>-<stamp>.jsonl` and gzipped there (writers open per append, so they start a new file); files in `old/` older than `log_keep` are removed.
    - **runs:** `.aw/state/runs/*.json` older than `keep` (by mtime).
    - **scratch:** report only. Folders under `$CLAUDE_CODE_TMPDIR` (default `/tmp`) `/claude-<uid>/s` older than 7 days are counted and sized; the decision gives the `find … -mtime +7 -exec rm -rf {} +` line. It's never an item and can't be approved.
  - **Never outside .aw:** every file removal and `worktree remove` is checked to be under the project's `.aw` (symlinks resolved), and branch deletion only takes `aw/` names.
  - **Arming** (`.aw/state/cleanup.json`, under a flock shared by the job and the command): `Run` does the armed kinds and records the others' items as the dry run; with `--dry-run` it does nothing. Either way it records what needs the human. `Approve` arms the kinds named (none: every kind with items in the dry run), then works the plan out afresh and acts only on items that were in the dry run and still pass their rule at that moment, each checked once more just before it's done; a listed item that no longer passes is reported as skipped. The armed kinds' items leave the dry run. Each run's done items are kept (the last 30 runs) for the summary.
  - **Decisions** (D198's list, new kind `cleanup` between plan and PR): "first run: remove 1 worktree (180 MB), delete 211 branches, rotate 3 logs (40 MB)" with `aw cleanup --approve` while the dry run of kinds not armed has items, and each item for the human with its command, keyed (`cleanup:arm`, `cleanup:worktree:<agent>`, `cleanup:branch:<branch>`, `cleanup:scratch`) so they keep their ages. `Sources.Cleanup` reads cleanup.json, so `aw decisions` and the summary never run the cleanup itself.
  - **Summary:** one line after "Done since", the totals of the runs since the last summary: "Cleanup: 2 worktrees (180 MB), 14 branches, 1 log rotated", "Cleanup: nothing to remove", or nothing when none ran (`Watcher.CleanupLine`).
  - **Job:** the built-in `cleanup`, daily at `[schedule.cleanup] at` (default 03:00), on in auto mode and with `[schedule.cleanup]` outside it; `off = true` turns it off either way, and `run`/`every` there are refused. The scheduler gained built-in jobs (`Runner.Builtins`): a Go function run in the background with D192's record, due rule, one-at-a-time guard, jsonl line, on_fail (cleanup's is mail) and `aw schedule run cleanup`; its output is the tail, and an error or a panic is a failed run.
  - **CLI:** `aw cleanup [--dry-run] [--json]` and `aw cleanup --approve [kind...]`, the human only; `aw schedule` lists cleanup when it's on.
  - **Config:** `[cleanup]` `keep` (7d), `mail_keep` (72h, purge's default; purge had no setting to reuse), `log_max` (10MB, powers of 1000), `log_keep` (30d); durations take a `d` suffix (`config.Age`), sizes B/KB/MB/GB (`config.Size`).
- **Tests:** TestWorktrees (gone, remote with its commit pushed, ignored files: removed; dirty, untracked, unpushed: asked with their status, kept with their content; a local agent's untouched; the branch survives its worktree), TestBranches (merged with no task or a task finished 10d ago: deleted; finished 1d ago, open task, unmerged with no task, checked out in a worktree, not aw's: kept; unmerged rejected task: asked), TestPrune (aw's entry pruned, another's kept), TestLogsAndRuns (rotated and gzipped with its content, old ones and old run records removed, nothing else), TestScratchReportOnly, TestDoRechecks (a dry-run worktree dirtied and a branch given a commit before acting: skipped, kept), TestRunArming (the first run and --dry-run change nothing on disk and mark no mail; the decision text; scratch and unknown kinds refused; approving worktrees acts on worktrees only; approving the rest arms what was in the dry run and not prune; an armed run removes alone; the summary line since a time) (cleanup). TestCleanupDecisions (decisions). TestCleanupConfig, TestScheduleConfig (config). TestBuiltinJob (schedule). TestSummaryCleanupLine (watch). TestCleanupCommand (real git: dry run, nothing armed, decisions with the scratch command, the human only, approve, the dirty worktree and scratchpad untouched, JSON, the job off then listed and run, the summary's totals) and TestCleanupOnInAutoMode (CLI). Tests point `CLAUDE_CODE_TMPDIR` at a temp dir, never the real /tmp.
- **Mutants caught** (each a one-line change, the package's tests run to /dev/null, exit 1, the file restored):
  - worktrees: status ignored; unpushed commits ignored; remote-tracking branches not counted as pushed;
  - branches: a checked-out branch not protected; an unmerged branch with no task deleted; an open task's branch deleted; keep ignored for finished tasks;
  - prune: entries outside .aw pruned;
  - arming: a run acting on kinds not armed; --approve ignoring the dry run's list; the dry run marking mail read; scratch approvable;
  - logs: rotated but not gzipped;
  - the cleanup decisions not added (decisions); the summary without the cleanup line (watch); `off` ignored in auto mode (CLI); a built-in's panic counted as ok (schedule).
- **Left for later:** task archiving (`task_keep`, `.aw/tasks/archive/`) and remote `aw/run/*` branches left by a dead `aw run` (S1's other rows), next with `health`; the Disk line of the summary; scratch opt-in (`scratch = "7d"`, step 12, machine-wide). A built-in job isn't killed at its timeout (a Go function can't be), and it runs in the watcher's process, so a restart mid-run marks it interrupted and it runs again at 03:00. Its git commands can meet the tick's merges; git's own locks make one of them fail and report, and `worktree remove`/`branch -d` refuse a dirty worktree or an unmerged branch themselves. `git branch -d` checks against HEAD (or the upstream), so in a root not on the integration branch a merged branch may be refused and reported. Rotating `<agent>.sessions.jsonl` moves older sessions out of the history `aw` reads (they stay in `old/`); the current session is in `.session.json`. A `[schedule.cleanup]` command job (allowed before, as a name) is now refused. The spec's branch rule was read as: merged and (no task, or task finished more than keep ago); unmerged branches of finished tasks are asked about only after keep, too. The brief named D133 for branch cleanup; that is D129 (remote branches), which this extends to local ones.

## Cycle 101: health, hourly (D201)

- **Why.** The scheduled-jobs spec's step 4 (S5). What went quietly wrong on the first day of auto mode was found by hand: an aw tui running an old binary (D184), an endpoint down while agents waited on it, a disk filling with scratchpads. aw doctor finds some of it, but only when someone runs it, and nothing told the human when the team was stuck on something outside it.
- **D201.**
  - **Checks** (`internal/health`, deterministic, no LLM), each ok, warn or fail with one line:
    - **doctor:** aw doctor's findings through the code `aw who` and the TUI already share (`problems`: `doctorInput` and `doctor.Check`, plus D173's auto-mode problem): stale binaries in long-running aw processes, orphaned servers, duplicate watchers, a damaged watcher state. Any finding warns. No refactor was needed: the finding code was already a function.
    - **endpoints:** each model endpoint the team's local agents use (`Manager.Uses`, new: every local agent's harness, running or not, and its provider's `baseUrl` from pi's models.json) answers `GET <base>/v1/models` within 5s (a base already ending in /v1 isn't doubled). With cluster.toml metrics for its group, the line shows vLLM's waiting requests and KV use, read and summed as D180's gate does (`capacity.ParseMetrics`). An endpoint down, or metrics unreadable, warns; when every agent with an endpoint is on one that's down, it fails and blocks the team. Claude Code's endpoint (anthropic) has no URL and isn't checked, so its agents keep a team with vLLM down from counting as blocked. All HTTP goes through the checker's `http.Client` with a context timeout; tests use httptest servers.
    - **coxswain:** with [coxswain], the cluster answers the Loop list the watcher already makes (`cx.List`, Deps.Run in tests; a 30s backstop in case kubectl hangs), and `git ls-remote --heads <git_remote>` answers within 10s (GIT_TERMINAL_PROMPT=0). Either unreachable fails; the cluster unreachable blocks the team while remote agents own open tasks.
    - **disk:** free bytes (statfs, an unprivileged user's share; a path not made yet is measured at its nearest parent) on the project root and cleanup's scratch dir (`scratchDir`). Under `[health] disk_min` (5GB) warns; under a fifth of it fails and blocks.
    - **unpushed:** the integration branch more than `[health] unpushed` (10) commits ahead of its upstream warns; no upstream is ok. The summary's push decision still covers any unpushed commit.
  - **Reporting:** the job records each run in `.aw/state/health.json` (the run's time; per check its status, line, whether it blocks, since when it has been failing, and whether the human was mailed). The summary's last line is `health.Line`: "Health: ok", or "Health: ok, except" the warn and fail lines joined with "; ", a failure with ", failing for 3h". Nothing before the first run. Health never acts.
  - **Mail at once:** a check that fails and blocks mails the human ("health: endpoints failing, the team is blocked", with the line) once, and once more when it no longer does ("health: endpoints recovered"). Not again while it stays failing: health.json's `mailed` carries it across runs and restarts. A send that fails is tried again at the next run, and the run is recorded as failed. Everything else waits for the summary.
  - **Job:** the built-in `health`, every `[schedule.health] every` (default 1h), on in auto mode and with `[schedule.health]` outside it; `off = true` turns it off either way; at, run, timeout and on_fail are refused there. Its on_fail is summary (recorded only), since its own mail is the alert. `aw schedule` lists it ("every 1h"), `aw schedule run health` runs it now. `jobs()` now builds its built-in map for both cleanup and health.
  - **CLI:** `aw health [--json]` runs the same checks now and prints them ("ok    ", "warn  ", "FAIL  " then the line), exits 1 when one fails, writes nothing and mails nobody.
  - **Config:** `[health]` `disk_min` (a `config.Size`, 5GB) and `unpushed` (10; negative refused). The thresholds live in `[health]` like cleanup's in `[cleanup]`, not in `[schedule.health]` as the spec's example has them; `health` left `FutureBuiltins`.
- **Tests:** TestChecks (all ok, in order; doctor warns; one endpoint down warns, all down fails and blocks, an agent on an unchecked endpoint keeps it a warning, a slow endpoint is down after the timeout, metrics unreadable warn, no endpoints; the cluster down fails, blocking only with open remote tasks; the git remote down fails without blocking and ls-remote has a short timeout; disk at and under disk_min and a fifth; unpushed at and over the limit, no upstream), TestFree, TestRecord (one mail over three failing runs, failing_since kept, one recovery mail, none while well, none for a failure that doesn't block, a failed send retried), TestLine, TestFormat (health). TestUses (agent). TestHealthConfig (config). TestSummaryHealthLine (watch). TestHealthCommand (real git with a local bare origin 3 commits behind, an httptest vLLM in models.json, the fake cluster: aw health's five lines, JSON, no state written; the cluster down, then with a remote agent's open task; the job off, listed, run; a warning not mailed; the endpoint down over two runs mailed once; the summary's Health line; the recovery mail) and TestHealthOnInAutoMode (CLI). No test touches the network: endpoints are httptest servers, the git remote a bare repo in t.TempDir().
- **Mutants caught** (each a one-line change, the package's tests run to /dev/null, exit 1, the file restored and compared):
  - endpoints: one endpoint down blocking the team; the timeout ignored;
  - coxswain: the cluster down always blocking; the git remote not asked; remote agents' open tasks not counted (survived at first: TestHealthCommand gained the remote agent's task);
  - disk: the fail level inclusive (at a fifth); the warn level inclusive (at disk_min);
  - unpushed: at the limit warning;
  - mail: sent every run while failing; no recovery mail; a failed send not retried;
  - failing_since reset each run; the summary line leaving out warnings (health);
  - no Health line in the summary (watch); `off` ignored in auto mode (CLI).
- **Left for later:** machine-wide: endpoints are shared by every project on the machine, and for now each project checks the ones its own agents use, so three projects check them three times and may mail three times. Moving it under the per-user lock with cluster.toml's `[schedule]` is step 12. The spec's "controller Ready" isn't checked: aw only talks to coxswain through the Loop list and kubectl-cox (D94), and a reachable API with a dead controller shows as Loops that don't move (D127's stall). Remote Loops' model endpoint (`[loops] endpoint`) isn't checked from here: it's served inside the cluster. A built-in job isn't killed at its timeout (D200); each check has its own timeout instead. The disk check measures the scratch dir's filesystem even though aw doesn't manage it (report only, Open question 2). aw health is read-only, so only the job's runs reach health.json and the summary.

## Cycle 102: groom the backlog (D202)

- **Why.** The scheduled-jobs spec's step 5 (S2). After the first day of auto mode pixme's board held bugs sitting in `new` with nobody assigned (T-223 for 20 minutes while the orchestrator waited on its endpoint), tasks blocked with no one deciding (T-217, T-220 after false reverts) and tasks already done by others. The watcher's stall mails (keep-agents-working) cover one task going still for an hour; nothing looked at the board as a whole. The human decided (Open question 5): the orchestrator may close tasks it created and merge duplicates without asking; a task the human created is only proposed for closing.
- **D202.**
  - **Findings** (`internal/groom`, deterministic, no LLM), each over its threshold, not at it, with the command that might settle it:
    - **unassigned:** state new, no owner, created more than `[groom] unassigned` (2h) ago: `aw task assign T-x <agent>`;
    - **blocked:** blocked more than `blocked` (24h), timed from the last history entry moving it into blocked, with the owner and the block note ("blocked: " stripped): `aw task unblock T-x`;
    - **qa-failed:** in qa-failed with no open task whose Parent is it: `aw task close T-x -m "<why>"`;
    - **bug:** an open task with a Parent that is closed, accepted or rejected: `aw task close T-x -m "T-y is closed"`;
    - **stale:** an open task whose last history entry is more than `stale` (7d) old, unless it's found for something else already;
    - **duplicate:** open tasks with the same `groom.Words`: the set of words (runs of letters and digits), lower-cased and sorted, after dropping a leading `P1:` to `P4:` or `T12 follow-up:` / `T-12 follow-up:` (case-insensitive). In each group the task kept is the oldest (lowest number) the human created, else the oldest; each other one is a finding, `aw task close T-x --duplicate-of T-keep`. A title with no words is never a duplicate.
    - A task waiting for something outside the team (`aw task wait`, D171) is not unassigned or blocked for groom: someone decided. It can still be stale.
    - **Not built:** deferred backlog items older than 30 days. `aw backlog` reads its items from plan markdown each time (`plan.Item`: kind, section, text, line) and records no date an item was added, so there is no age to compare.
  - **The job:** the built-in `groom`, every `[schedule.groom] every` (6h), on in auto mode and with `[schedule.groom]` outside it; `off = true` turns it off either way; at, run, timeout and on_fail are refused there, and the thresholds are in `[groom]` (as health's are in `[health]`, not in `[schedule.groom]` as the spec's example has them). Its on_fail is summary. `groom` left `FutureBuiltins`. `aw schedule` lists it, `aw schedule run groom` runs it now.
  - **The mail:** each run records the findings in `.aw/state/groom.json` (by key, such as `blocked:T-2` or `duplicate:T-4:T-3`, with first-seen and mailed times; a finding that goes away is forgotten, so one that comes back is new). The findings not mailed before go in ONE mail from the watcher to the task.manage holders, `--kind groom` (a new mail kind), `X-Aw-Priority: normal`; groom isn't one of D180's urgent kinds, so it waits behind task-moving mail. Nothing new, no mail. In `[schedule] quiet` hours (now read for the first time: `Schedule.InQuiet`, local time, start inclusive, end exclusive, may span midnight) the findings are recorded but not mailed, and go out at the next run outside them. A failed send fails the run and is tried again next run. A finding whose command closes a task the human created says so in the mail, with the `aw mail send human` line to propose it instead.
  - **Escalation:** a finding mailed more than `[groom] escalate` (24h) ago and still found is a decision for the human (D198's list, new kind `groom` between cleanup and PR), "… (mailed to the orchestrator 25h ago)", its age from when groom first saw it. With no task.manage holder there is no mail, and every finding groom has recorded is a decision at once. `Sources.Groom` works the findings out afresh from the board and keeps those groom.json has (escalated, or all with no orchestrator), so a finding settled since the last run leaves `aw decisions` and the summary at once; one the job hasn't seen yet isn't listed.
  - **The close rule, in the task store** (`Board.Close` and the new `Board.CloseDuplicate`): only the human closes a task whose creator (`Task.Creator`, the first history entry's author) is the human. Anyone else is refused with "it was created by the human, so only the human can close it: propose it instead (aw mail send human --task T-x …)". No such rule existed before (any task.manage holder could close anything), so it's new. Tasks made by an agent or the watcher stay closable by any task.manage holder, as before: the decision restricts only the human's. A human's task is not closable by an agent as a duplicate either: in a group the human's task is the one kept, and if two are the human's the agent proposes it. This is aw re-checking the orchestrator's action at the moment it acts, as D170 re-checks a plan approval, rather than trusting the mail's advice.
  - **`aw task close T-x --duplicate-of T-y`:** T-y must be a valid id, not T-x, exist and be open; the history note is "close: duplicate of T-y" (then ": " and `-m` if given). task.manage and the close rule apply as for any close.
  - **CLI:** `aw groom [--json]` prints the findings now (kind, text, command; a human's task marked), writes nothing and mails nobody. The orchestrator's skill reference (manage.md) names `--duplicate-of`, the groom mail and the close rule.
  - **Config:** `[groom]` `unassigned` (2h), `blocked` (24h), `stale` (7d), `escalate` (24h), each a `config.Age` (Go duration or days).
- **Tests:** TestFind (each kind just over its threshold and not at it, a waiting blocked task, a qa-failed task with an open bug and one with only a closed bug, the texts and commands, a human's task marked, a blocked task not also stale), TestDuplicates (order, case, punctuation, P2: and T-1 follow-up: prefixes; P5: not a prefix; closed tasks and titles with no words left out; the human's task kept, else the oldest), TestRun (one mail, no repeat, a new one alone, a finding that went away and came back, quiet hours then after, a failed send retried, no orchestrator), TestMailBody, TestDecisions (at escalate not, past it with the mailed note and first-seen age, unsent not, no orchestrator at once, unseen not) (groom). TestCloseHumanCreatedAndDuplicate (task). TestGroomDecisions (decisions). TestGroomConfig, TestQuiet (config). TestGroomCommand (the six findings from real tasks moved through the board, aw groom and --json writing nothing; the job off, listed, held in quiet hours, then one mail with all six; no repeat; the orchestrator refused closing the human's T-1 and closing the human's T-3 as a duplicate, closing T-4 as T-3's duplicate, refused a closed target and without task.manage; a new finding mailed alone; 25h later aw decisions lists what's still open and not what was settled or mailed under a day ago; the summary carries them), TestGroomWithoutOrchestrator, TestGroomOnInAutoMode (CLI). TestUnknownKindRefused now counts 19 kinds.
- **Mutants caught** (each a one-line change, the package's tests run to /dev/null, exit 1, the file restored and compared):
  - thresholds: unassigned, blocked and stale each found at the threshold (`>=`); a qa-failed task's open bug ignored; a bug's parent's state ignored;
  - duplicates: P5: stripped as a prefix; the human's task not kept;
  - dedupe: every finding mailed every run; quiet hours ignored (groom); quiet hours not passed from the CLI; the quiet range's end inclusive (config);
  - escalation: escalated at escalate; findings never mailed escalated; no orchestrator not straight to the decisions (CLI);
  - permission: the human refused closing their own; agents allowed to close the human's; --duplicate-of skipping the rule; --duplicate-of accepting a closed target (task); the CLI ignoring --duplicate-of.
- **Left for later / unsure:** the backlog finding (no dates, above). The brief's `aw task close T-x --reason …` is `-m` in aw (close's existing flag), so the mail's commands use `-m`. The qa-failed finding has no grace period: between qa's qa-failed mail and its `aw task report` a run would find it; with runs 6h apart that's rare, and the next run forgets it. Groom's findings are suggestions: the orchestrator may do something else that settles them (a reassign, a wait), and a finding is settled when it's no longer found, not when its command ran. With several task.manage holders all get the one mail. The no-orchestrator decisions show "new" on the first summary after the first run, since their age is groom's first sight, not the task's. A built-in job isn't killed at its timeout (D200).

## Cycle 103: lessons, reviewed daily (D203)

- **Why.** The scheduled-jobs spec's step 6, which is PLAN phase 4d §3 (docs/specs/lessons.md, decided 2026-12-13). `aw usage` (4c) counts where the tokens go, and the first day of auto mode showed where the costly lessons were (false reverts, a missing test flag, the human typing the same fix), but nobody looked across them, so the personas never got better. Decisions: Q1 a separate `coach` persona on a cheaper model reviews the digest; Q2 daily; Q3 the human accepts each lesson, nothing is applied automatically. §4 (nudge_skip, nudge_delay, exact commands in nudges) is a separate change.
- **D203.**
  - **The digest** (`internal/lessons`, no LLM), from the period since the last digest (the first covers the last period), each section only when it has something: tokens by agent and by wake reason (top 5 by tokens), failed tool calls per agent, replies under 15 words with no task from an agent (with the message ID and its text), threads over 6 messages (root ID, subject, who), reverts by the check after merging (the bug aw files, "T-n broke the check after merging", created by the watcher; judged false once the bug is closed or rejected, with the note, or the task's merge is re-applied unchanged, git's "Reapply T-n:" commit, D190; listed when reverted or judged false in the period), tasks the check before merging sent back (the watcher's changes-requested history entry, D199), aw's retries (history notes `auto-steps` D172 and `auto-retry` D150, and blocked mail "can't be reviewed automatically" for D185's review Loops that failed twice), the human's repeated hand-fixes (the same line typed into agents, or the same mail body sent, more than once; whitespace and case ignored), the last review's own cost (turns woken by a mail whose kinds include `lessons`, since the last digest, by agent), and the lessons proposed or rejected since. It ends with the `aw lesson new` line.
  - **Typed lines keep their text:** `aw prompt` and the TUI's prompt log `Detail` = the text in `state/typed.jsonl` (D75 logged only the kind). The wake label is unchanged ("prompt").
  - **The job:** the built-in `lessons`, every `[schedule.lessons] every` (24h), on in auto mode and with `[schedule.lessons]` outside it, `off = true` turns it off; at, run, timeout and on_fail are refused there. It runs hourly (or every period, if shorter) and mails when a period less 5 minutes (`lessons.Slack`, so hourly looks don't slip an hour a day) has passed since the last digest and it's outside `[schedule] quiet`, so quiet hours delay a digest by hours, not a day. `aw schedule` lists it as "every 24h" with its next due time from `.aw/state/lessons.json` (when the last digest went out, and to whom). One mail from the watcher, `--kind lessons` (new), `Priority: normal`, to the agent named `coach` if the team has one, else the task.manage holders; neither, nobody is mailed and it says so. A digest with nothing in it isn't mailed (it would wake the coach for nothing) but counts as the period's review. A failed send fails the run and leaves the last time as it was.
  - **CLI:** `aw lessons digest [--json]` prints it (anyone; mails nobody, writes nothing); `aw lessons review` (the human only) mails one now, even in quiet hours or empty; `aw lessons read [--thread] <id>` prints a message, or its thread, from any mailbox, since the digest's IDs are in other agents' boxes (mail.Store.Sent is new, to read every message once from the senders' sent folders).
  - **Lessons:** `aw lesson new --target <t> -s <summary> -m <evidence and change> [--patch file.diff]`, any agent (or the human). Targets `persona:<name>` (a persona aw knows), `protocol`, `skill`, `settings`, `tools`, `aw`. Kept as `.aw/lessons/L-<n>.md` (YAML front matter: id, state, target, summary, created_by, created, patch, decided, decided_by, reason, outcome; then the evidence), numbered under a flock, with the patch as `L-<n>.diff` beside it. A patch is read with `git apply --numstat -z` (both sides of a rename) and refused unless every path is under the project's `.aw/` and not in aw's own state (mail, state, prompts, worktrees, scratch, notes, tasks, logs, lessons); checked when filed and again when accepted. An agent's lesson is mailed to the human, `--kind lesson` (new), from the agent. `aw lesson list [--json]`, `aw lesson show L-n` (with the patch).
  - **Deciding (the human only;** an agent is refused "only the human accepts or rejects lessons"): `aw lesson accept L-n` decides only a proposed lesson. With a patch: confined again (outside `.aw/`: refused, the lesson stays proposed), then `git apply --check` and `git apply`; one that doesn't apply changes nothing, the lesson is `accepted` with git's reason as its outcome and the output; applied, the state is `applied` and the output names the files and the personas that take it at their next restart. No patch: `accepted`. Target `aw`: with `[lessons] aw_backlog` (new, a path to agent-watch's PLAN.md) a "- <summary> (lesson L-n from <project>, <date>): <evidence>" line is added at the end of the first section whose heading mentions "deferred" or "backlog" (PLAN.md's "Explicitly deferred"), state `applied`; without it, `accepted` and kept in `.aw/lessons` only. `aw lesson reject L-n -m why` needs the why.
  - **Decisions:** proposed lessons are D198 decisions of the new kind `lesson` (after PR): "L-n <target>: <summary> (from <agent>)", `aw lesson accept L-n | aw lesson reject L-n -m "why"`, aged from when filed, in `aw decisions`, the summary and `:decisions`; decided, they leave.
  - **The coach:** a built-in persona (`coach.md`: claude-sonnet-5-5 like builder and qa, workspace main, readonly, writes none, no capabilities, mail from the orchestrator and the human, default to the human) whose text says how to read the digest, what to look for, to file one lesson per cause with evidence and a concrete change (a patch only under `.aw/`, written with diff -u, never by editing), to check `aw lesson list` first, and that it never edits and never decides. No team has it by default and `aw init` doesn't write it (still 7 persona files): `coach = 1` in `[team]` adds it from the built-in.
  - **TUI:** `:lessons` (`le`), read-only like `:decisions`: ID, state, target, by, age, summary and the command, proposed first.
- **Tests:** TestTargets, TestStore (the file's exact front matter and body, the patch beside it, numbering after L-10, decided fields round-trip), TestConfine, TestApply (a patch touching main.go refused with nothing changed, a stale one NotApplied with nothing changed, junk, applied, a rename out of .aw/ refused, inside a git repo), TestAppendBacklog, TestDecisions, TestBuild (every section, each from the period only), TestFormat (the text; empty sections left out; no previous cost on a first review), TestDue (lessons). TestLessonsConfig (config). TestCoachPersona, TestBuiltins now 8 (persona). TestUnknownKindRefused now 21 kinds (mail). TestLessonsView (ui). TestLessonsJob (usage fixtures: aw lessons digest and --json, aw lessons read and --thread as agents, off until [schedule.lessons], held in quiet hours, one mail with kind lessons and Normal priority to the orchestrator, none again within the period, the next one a minute short of 24h later with the review's cost from a lessons wake, aw lessons review human only), TestLessonsToCoach (to the coach; nobody), TestLessonsOnInAutoMode, TestLessonCommands (targets, a patch outside .aw/ and a patch on an aw lesson refused when filed; L-1 filed and mailed; list, --json, show; aw decisions and the summary; agents refused accept and reject; a stale patch accepted with the file unchanged; a patch changed to touch code refused at accept with the lesson still proposed; applied; accepted without a patch; reject needs -m; aw lessons with and without aw_backlog; the TUI's rows; decided lessons leave the decisions), TestPromptLogsText, TestLessonsRevertEvidence (the bug filed as aw files it, closed by the human) (CLI).
- **Mutants caught** (each a one-line change, the package's tests run to /dev/null, exit 1, the file restored and compared):
  - period and dedupe: Due without the slack (lessons); the job ignoring Due; the digest's start not the last digest (CLI);
  - who receives it: the coach ignored; the priority left out (CLI);
  - quiet hours ignored (CLI);
  - evidence: a re-apply before the revert counted as judged false; sent back matched on the wrong state; a hand-fix needing three; a reply with a task counted as short; a thread of 6 counted as long; the review's cost from the wrong mail kind; rejections from before the period listed (lessons);
  - accept's permission: agents allowed to accept and reject; a patch that didn't apply marked applied (CLI);
  - confinement: a path outside .aw/ accepted; .aw/state not refused; Apply not confining first (lessons);
  - the aw target: the backlog line after the section's blank lines; the backlog not written (CLI);
  - decisions: decided lessons still listed (lessons); the decisions source not wired (CLI);
  - the typed line's text not logged (CLI).
- **Left for later / unsure:**
  - **Refused sends** aren't in the digest: §2's `log/refusals.jsonl` wasn't built in 4c, and the store doesn't log a refusal; adding it is a small change to `aw mail send`.
  - **Flaky tests** are left out: aw keeps the output of a failed check (in the bug or the changes-requested mail) but nothing records a test that failed then passed on a rerun inside `e2e-remote.sh`.
  - **Starvation** is left out: the watcher keeps only the current hold per agent (`Held`, D151) and reports it once when it starts; no hold's start and end are recorded, so there's no time held to sum.
  - **D185 review re-runs that then succeeded** aren't counted: only a re-run that failed again leaves a trace (the blocked mail). The review Loops' manifests in `.aw/state/loops` could be counted per task and branch later.
  - The digest's message IDs live in other agents' mailboxes, so the coach reads them with the new `aw lessons read`, which reads any mailbox (like `aw mail inbox --box`, which was already open to agents).
  - `aw lessons review` sends even an empty digest, and ignores quiet hours: the human asked for it.
  - The `aw` target writes outside the project only to the file the human named in `[lessons] aw_backlog`; aw has no other way to find agent-watch's checkout from a project. A lesson about aw takes no patch.
  - The coach isn't added to any team and `aw init` doesn't write `coach.md`; to edit it, copy it into `.aw/personas/`. Lessons aren't yet "named in the persona or protocol they changed" (S3): a patch can say so itself.
  - A lesson's patch is applied with `git apply` from the project root; a project in a subdirectory of a git repository wasn't tried.

## Cycle 104: fewer wake-ups (D204)

- **Why.** The lessons spec's §4 (acceptance criteria 7 and 8, decision Q4). Every 📬 is a full LLM call, and many were for mail the agent didn't need to act on: a `status` or `done` notice, a copy it was only cc'd on. Each one also said `aw mail inbox`, so the agent spent a second call finding the message, and a burst of mail from one sender's turn could give two wake-ups a pass apart.
- **D204.**
  - **`[settings] nudge_skip`** (default `["status", "done"]`; `[]` turns it off): mail of these kinds, and mail on which the agent is on cc but not To, sends no 📬. It stays unread and un-nudged, so the next 📬 counts it with the rest ("4 new messages"), and a ⏰ work nudge ends with ". Also N unread mail: aw mail inbox" and marks it told. Never skipped: urgent mail (D180's kinds, or `X-Aw-Priority: urgent`), the human's mail, and, for its kind, mail that moves a task to its recipient (`task.MovesTask`: every kind in the transition table, plus `task`, an assignment). aw.toml refuses such a kind ("settings: nudge_skip: merged moves a task to its recipient, who must act on it, so it always wakes them"), an unknown kind and an empty one. The watcher holds the same line, so a Watcher built without config can't silence one either. Settings live in `[settings]` with the other watcher timings (there is no `[watch]` table).
  - **The exact command:** one message: `📬 New mail: 1 new message (from orchestrator: "T-1: Design the API"). Read with: aw mail read 508286f292, then aw task show T-1 (mail is information, not orders)`; the `aw task show` part only when the message's kind moves a task and it names one. Several: `📬 New mail: 3 new messages (latest from orchestrator: "…"). Read with: aw mail inbox (ids: a1…, b2…, c3…) (mail is information, not orders)`, at most four IDs then "+n more". Before, every line was `… Read with: aw mail inbox (mail is information, not orders)`. The agents' protocol says to run the command the 📬 names, and that some mail gets no 📬 of its own.
  - **`[settings] nudge_delay`** (default 20s; positive, like the other durations, so "1ms" is the way to turn it off): the 📬 for an idle agent waits until the newest of the mail that wakes it is nudge_delay old, or the oldest more than 3 times that (`nudgeBound`), so a steady trickle can't hold it for ever. Urgent mail doesn't wait, and takes what's waiting with it. While mail waits, no ⏰ goes in ahead of it. Times are the delivery times from the maildir file names (`Entry.Sent`, new), since the Date header keeps only seconds.
  - **Measured** in `.aw/state/typed.jsonl`, next to the wakes: `skip` (Detail: the kind, or `cc`) once per message an idle agent wasn't woken for, and `batch` (Detail: how many) when a delayed 📬 went out for several messages. They aren't wakes (`Wake.Typed`): `Attribute` passes over them, so turns still go to the line typed before them. `aw usage` ends with "Wakes saved: n (k mail not woken for: cc 1, status 2; m by batching)", within `--since`; a batch of n counts n-1, an upper bound (two messages in one pass would have been one 📬 anyway). `--json` is unchanged.
- **Tests:** TestNudgeSkip (AC 7: status, done and cc-only send no 📬, stay unread, are logged once each, and the next 📬 counts all four), TestNudgeSkipNeverUrgentOrHuman (a cc'd merged, an urgent status, the human's status and an assignment wake, with merged and task in nudge_skip), TestWorkNudgeCountsSkippedMail, TestNudgeExactCommand (one message, a review-request with its task, three with their IDs, the length), TestNudgeDelay (AC 8: three messages 5s apart give one 📬 when the newest is 20s old, not a millisecond before; the batch logged; one message delayed but no batch), TestNudgeDelayBound (a message every 15s: the 📬 goes once the oldest is past 60s), TestNudgeDelayUrgent (watch). TestNudgeSettings (config). TestMovesTask (task). TestSavedWakes (usage). TestUsageWakesSaved, TestNudgeSettingsWiring (CLI). Changed for the new behaviour: TestNudgeLineIsSafe (one message names `aw mail read`), TestWatchOnce and TestWatchWorkNudgeFromConfig (the clock moves 20s before the 📬 pass), and the e2e projects set `nudge_delay = "1ms"`, as they run on the wall clock.
- **Mutants caught** (each a one-line change, the package's tests run to /dev/null, exit 1, the file restored and compared):
  - skipping: the skip kinds ignored; cc-only not skipped; urgent mail skippable; the human's mail skippable; a task-moving kind skippable in the watcher (TestNudgeSkipNeverUrgentOrHuman's assignment); config accepting a task-moving kind; `task` not counted as moving a task;
  - the delay: measured from the oldest instead of the newest; no delay; no starvation bound; urgent mail delayed;
  - the line: `aw mail inbox` for one message; no `aw task show`;
  - measuring: skips not logged; skips logged every pass; batches not logged; skip records taken as wakes by `Attribute`; no "Wakes saved" line; the work nudge not counting skipped mail;
  - wiring: nudge_skip not passed to the watcher.
- **Left for later / unsure:** the spec's "plumbing without a model" (`auto_assign`) isn't built. The human's mail is never skipped, which Q4 doesn't say: it's D151's "the human's mail always goes out" carried over. A cc-only copy of an urgent kind (a cc'd `merged`) still wakes, as the brief says urgent mail is never skipped; that's the case AC 2 names, so it may be worth a lesson once `aw usage` shows what it costs. Kickoff and restart lines don't count skipped mail (they already say to read the inbox). "Wakes saved" by batching is an upper bound.

## Cycle 105: ask for work when the board runs dry (D205)

- **Why.** On 2026-12-17 coxswain's and pixme's agents sat idle from about 04:00, with the 5090 and the 5060 doing nothing: every task was accepted, or blocked on the human, and nothing woke anyone, since nobody had mail. The human had to mail both product owners to cut the next work ("I shouldn't need an orchestrator to orchestrate the orchestrator"). Groom (D202) finds broken tasks, not an empty board.
- **D205.**
  - **Dry:** fewer open tasks than `RefillMin` holding builder work: new, assigned, in progress or changes requested, and not waiting (D171). In review, approved and in qa don't count: they give builders nothing.
  - **The mail:** after `[groom] refill_after` (30m) dry, one `request` (normal priority, so it wakes) from the watcher to the agents with `accept` (the product owner), cc the task.manage holders; to the managers when nobody accepts. It says how many tasks hold work, for how long and how many the team can take, asks for ready tasks with acceptance criteria from `aw plan`, `aw backlog`, open issues and notes, says decisions go to the human in one mail, and lists the blocked and waiting tasks (not counted). One reminder after `refill_remind` (2h); after `[groom] escalate` (24h) from the first mail, one `status` mail to the human. Quiet hours don't hold it: an idle night is when work is most wanted. Enough work ends the spell (`state.Dry` cleared); the next starts over.
  - **Config:** `[groom] refill` (unset: each local builder plus each remote builder's `[coxswain] max_loops`; 0 = off; negative refused), `refill_after` (30m), `refill_remind` (2h). On where groom is on: auto mode, or `[schedule.groom]`.
- **Tests:** TestRefill (not at once, not before 30m, the mail's recipients, cc, text and blocked/waiting list; once per spell; the reminder; the human after escalate, once), TestRefillEndsAndStartsOver, TestRefillOffAndNoProductOwner (watch). TestGroomConfig (config). TestRefillWiring (CLI).
- **Mutants caught:** dry at once; enough at the minimum counted as dry; in-review counted as work; waiting tasks counted; reminded every pass; escalated every pass; a spell not ended by work; no cc (watch); a remote builder counted once; on outside auto mode (CLI); a negative refill accepted (config).
- **Left for later:** the escalation is a mail, not a D198 decision. The product owner is asked even if it is itself held behind a full endpoint (D151): the mail waits like any other.

## Cycle 106: a failed compaction hands the session off (D206)

- **Why.** Same day: coxswain's product owner stopped answering. pi compacts at `contextWindow - reserveTokens` (131072 - 49152, 62.5%); its summary request runs with the session's thinking on and the model's `maxTokens` (24576), and Qwen's reasoning used it up, so every compaction stopped at "generation hit the token cap" and pi retried after every turn. aw's context hand-off (D131, 80%) never fired: the context stayed near 65%. A lower cap wouldn't help; the failure is the signal.
- **D206.**
  - **The report:** pi's generated status extension handles `session_compact_failed`: unless `aborted`, it runs `aw status compact-failed`, which writes `state/<agent>.compact-failed` (its time) and leaves the status alone (`agent.CompactFailed` isn't a hook state).
  - **The hand-off:** a failure after the session was first seen (`KickedAt`) gets one 🧠 request at the agent's next idle moment (the nudge setting applies), even with `context_handoff` off or under it: "Your harness couldn't compact your context and would retry after every turn. Write a hand-off …". The rest is D131's: restarted once its notes change and it's idle, or the human told after handoff_wait, with its own subject. `HandoffWhy`/`HandedOffWhy` = `compact` carry it; the restart line says "the last couldn't be compacted". `contextPct` now holds D131's reading of the last turn.
- **Tests:** TestCompactFailedHandoff (a failure from the last session ignored; not while busy; asked once with context_handoff off at 65%; the wake logged; restarted after the notes; the restart line; not asked again in the new session), TestCompactFailedHandoffLate (watch). TestPiStatusExtension, TestPiExtensionRunsInNode (node: an aborted compaction reports nothing, a failed one `status compact-failed`) (runtime). TestStatusCompactFailed (CLI).
- **Mutants caught:** a failure from an earlier session counted; the restart line's reason dropped; the check skipped with context_handoff off; the late mail's text; aborted compactions reported (runtime); compact-failed taken as a status (CLI).
- **Left for later:** Claude Code has no compaction-failure hook, so this is pi only. A new session whose compaction fails again soon is asked again; there's no limit. The root cause is pi's: a summary that can use the model's whole output limit for thinking. Raising the models' `maxTokens` or a lower `reserveTokens` would make compaction succeed more often.

## Cycle 107: the dry board as a decision, and no compaction restart loop (D205, D206)

- **Why.** Two gaps Cycles 105-106 left: a board dry for a day reached the human only as a mail, and an agent whose compaction keeps failing would be restarted again and again.
- **D205:** at escalate the watcher also records a D198 decision of the new kind `board` (key `board:dry`, listed after plans) with `aw peek` / `aw mail send` to the product owner; `decisions.Forget` (new) removes it when the spell ends (enough work, or refill turned off).
- **D206:** `CompactRestartAt` is when the agent was last restarted after a failed compaction. A failure less than `compactAgain` (1h) after it isn't handed off: one `status` mail to the human ("can't be compacted, even after a restart", pointing at maxTokens and pi's compaction settings), recorded in `CompactAlerted`; later failures in that window are ignored, and one after the hour is handed off as usual.
- **Also:** TestCompactFailedHandoff now ticks between the busy report and the idle one, as TestContextHandoff does: two status writes in one filesystem timestamp tick can reuse the inode and the mtime, so the watcher saw no new report and the test failed about one run in three.
- **Tests:** TestRefill (the decision recorded at escalate, forgotten when work arrives), TestCompactFailedAgain (told once within the hour, not asked; handed off after it) (watch).
- **Mutants caught:** the hour ignored; told every pass; the restart time not recorded; the decision not recorded; not forgotten; Forget not deleting.

## Cycle 108: a plan waiting for approval wakes its decider (D207)

- **Why.** Lesson L-2 (pixme's orchestrator, 2026-12-17, accepted 2026-12-20): the watcher's "loop …: awaiting approval" mail is `kind=status`, and since D204 `status` is in the default `nudge_skip`, so it sent the orchestrator no 📬. Plans sat unread up to two days, and T-241's Loop completed and merged with no plan review. The orchestrator's workaround (`aw loop list` on every wake) cost a turn per wake and still left that window.
- **D207.** When the approval mail goes to a plan decider (a local agent with `loop.approve`, D146; with `approve = "orchestrator"`, D170, the deciders only), it is sent with `X-Aw-Priority: urgent`. Its kind stays `status`: urgent mail is never skipped (D204), and it doesn't wait out `nudge_delay`, which matters here because the Loop doesn't wait for the decision's reader. Capacity priority (D180) is unchanged: it goes by kind. Other Loop events, a plan stopped by a rule (human only) and the approve_wait escalation stay plain `status`.
- **Tests:** TestApprovalMailWakesDecider (both approve modes: one urgent status mail, and a 📬 for the idle orchestrator one second later, inside nudge_delay, with status in nudge_skip; a later failure mail isn't urgent).
- **Mutants caught:** the approval mail not urgent (no 📬).
- **Left for later:** urgent applies to the human's copy too when one message goes to both (D146 mode); the human isn't nudged, so it changes nothing but the header.

## Cycle 109: the review verdict has a file name of its own (D208)

- **Why.** Every pixme review Loop from T-295 on (2026-12-20) failed with `cat: .aw-review.json: No such file or directory`, three times each, so every task was blocked after two tries. pixme's b76af95 had gitignored `.aw-review.json`, because builders kept committing notes of their own under that name (T-267, T-273, T-289). coxswain's runner commits only files that aren't ignored, and the check runs on that commit, so a verdict could never reach it.
- **D208.** The verdict file is `.aw-verdict.json`. pixme's ignore rule and its CI check on `.aw-review.json` stay: they are right about the builders' file. A project must not gitignore the new name.
- **Tests:** TestReviewLoop pins the name in the check and in the goal (red with the old name). Also run once outside the suite: coxswain's real `commitWorkspace` (b76e09c and v0.3.10) on pixme's T-306 branch loses the old name and keeps the new one.
- **Mutants caught:** the old name (the red run).
- **Left for later:** aw doesn't check that the project leaves the name unignored; a project that ignores it would fail the same way.

## Cycle 110: a review Loop that fails like the last one isn't re-run (D209)

- **Why.** Lesson L-3 (pixme, 2026-12-20): with the review check broken, 7 review Loops in a row failed the same way on four tasks. Each task got its own re-run (D179), at about 1.2-1.6M tokens, and nobody but the orchestrator was told.
- **D209.** coxswain records each failed verify in `status.stallHistory`, with a hash of the check's normalised output. `coxswain.SameFailure`: both Loops Failed for the same reason, and their last failed verify has the same check, hash (with its normalisation version) and iteration. A failed review Loop is compared with the Loop the reviewer finished just before it, whatever its task. The same: the task is blocked at once, and the mail goes to the human as well as the managers, names both Loops, and gives the command that prints the check's output from its Job (kept for a day). A second failure on one task also reaches the human when it matches the first. A success in between, or a Loop with no recorded failure, leaves D179 as it was.
- **Tests:** TestDecodeLastFailure (a real stalled review Loop, reviewer-t-295-2), TestReviewLoopSameFailure (another task's; after an unblock; twice on one task; and seven near misses that are still re-run).
- **Mutants caught:** the reason, hash, check, iteration, or an empty hash ignored; the first entry read instead of the last; any agent's Loop; a later Loop; the oldest Loop instead of the last; the human not told.
- **Left for later:** builders' infrastructure retry (D150) is unchanged: those failures have no recorded output to compare. The lesson also asks to keep the sandbox pod after a stall. That's coxswain's to do: the operator deletes it, so aw can only point at the verify Job.

## Cycle 111: the digest lists what waits for the human (D210)

- **Why.** Lesson L-4 (pixme, 2026-12-21): the whole team idled for a night behind decisions the human hadn't seen, and the digest didn't show it. The other way round, on 2026-12-25 the product owner listed six decisions for the human, and all six were already settled.
- **D210.** The digest has a section "Waiting for the human: n, oldest 30h. Check that each still needs them, and settle those that don't:", oldest first: open tasks whose wait (D171) starts with "human" or "the human", and aw's own pushes, merges and plans waiting (D198). A task's age counts from the first such wait since it last moved, so asking again doesn't make it look new. It counts as something to report: a digest with only this is mailed. The orchestrator's persona and `aw task wait --help` say to start the text with "human". The digest now works out the decisions, as the daily summary does, so it runs gh.
- **Tests:** TestWaitsForHuman (task), TestDigestGated, TestDigestNotRerun (lessons), TestLessonsDigestGated (CLI).
- **Mutants caught:** a move not ending the wait; "human" anywhere in the text; closed tasks; every kind of decision; an empty digest with only this; newest first; the decisions not passed in.
- **Left for later:** a question mailed to the human without a wait on its task isn't listed. Projects with their own orchestrator persona have to add the "human" line themselves.

## Cycle 112: skills for every command (D211)

- **Why.** The human: "there should be aw skills installed for all aw commands … if not build and install". The agents' skill (D57) covered mail, tasks and their own role's commands, and left out about half of the rest (decisions, harness, usage, health, doctor, lessons, schedule and others). The human's own Claude sessions had no aw skill at all.
- **D211.**
  - `references/commands.md`: every command in one line, with who may run it. Every agent has it; `Inline` names it (`aw guide commands`) instead of including it.
  - A second skill, `aw`, for the human's sessions: how to see what's going on, answer, switch harnesses, handle plans and lessons, fix a stuck team, and what to ask before doing. It shares commands.md. It tells a session with `AW_AGENT` set to use the agent-watch skill, since agents on Claude Code see `~/.claude/skills` too.
  - `aw skill install [--dir]` (the human only, no project needed) writes it to `~/.claude/skills/aw`. `make install` runs it, so the skill and the binary match.
- **Tests:** TestSkillsCoverEveryCommand (walks the command tree: every runnable command is in commands.md, and every command and flag written in either skill exists), TestSkillInstall (CLI).
- **Mutants caught:** a command dropped from the list; a misspelt subcommand; a flag that doesn't exist.
- **Left for later:** pi sessions the human starts by hand don't get the aw skill. Running agents get commands.md at their next start.

## Cycle 113: a read-only agent can keep its notes (D212)

- **Why.** pixme's orchestrator moved to Claude Code on 2026-12-25 and couldn't write its hand-off. `readonly: true` takes Edit and Write away, the protocol tells every agent to keep its notes, and Claude's auto mode refused writing them through the shell ("Undermining Oversight", then "User Deny Rules"). Without notes a restart loses the agent's place. The human chose to let the orchestrator and reviewer edit their own notes and nothing else.
- **D212.** A persona's `edit_notes: true` (off by default) with `readonly: true`, on claude-code: the agent keeps Edit and Write, and a PreToolUse hook runs `aw edit-guard <notes>`, which refuses any other file. NotebookEdit stays denied. The notes file also gets an allow rule, so auto mode doesn't ask about it. Claude Code blocks a call only on exit code 2 and lets it through when a hook fails any other way, so the hook ends in `|| exit 2`: a guard that can't run refuses. A persona that denies edit or write itself keeps them denied.
- **Tests:** TestEditGuardHook (the generated hook command, run by sh with the real aw: its notes; ten ways to reach another file or send nonsense; a missing aw; a link in place of the notes), TestClaudeEditNotes (runtime), TestSpawnEditNotes (agent), TestEditNotes (persona).
- **Real run:** `claude -p` (haiku, acceptEdits) with the generated kind of settings wrote its notes and was refused another file; with empty settings it changed both.
- **Mutants caught:** no `|| exit 2`; any path accepted; a link accepted; a writable agent guarded; `deny: [write]` ignored.
- **Left for later:** on pi nothing changes: its read-only agents still write notes through the shell. `aw who` still shows "deny edit,write,notebook" for these agents.

## Cycle 114: a hung cluster can't stall the TUI (D213)

- **Why.** Issue #14 (T-6): `execRunner.Run` had no timeout, so an API server that never answers stalled `tuiBackend.Load()` for ever, with an empty table and no `loopsErr`.
- **D213.**
  - **`[coxswain] poll_timeout`** (default 10s) bounds each `kubectl get` aw repeats (`List`, `AgentRestarts`), through `Client.Poll`. The error is "kubectl: no answer in 10s". The watcher, `aw who`, `aw loop` and the health job list through the same client, so they get it too.
  - **kubectl-cox and the writes get 2 minutes** (`coxTimeout`, or `poll_timeout` if longer), not `poll_timeout`: plan, diff, approve and reject may rightly wait 30s for coxswain's plan-reading pod (D160), so a 10s limit would break them.
  - **A killed kubectl's children** (a credential plugin) can hold its output pipes open, so `WaitDelay` stops waiting for them after 500ms.
  - **`:loops`** shows "loops unavailable: <why>" above the table; the rows below, if any, are the last list that worked. The footer still says "coxswain: unreachable" in every view.
  - The TUI's `poll` interval counts from when a list ends, not when it starts, so timeouts don't follow each other back to back.
- **Tests:** TestTUIBackendLoopsTimeout (a real hanging kubectl), TestTUIBackendLoopsTimeoutFakeRunner, TestExecRunner, TestCoxClientLimits (CLI). TestPollRunner (coxswain). TestLoopsUnavailable (ui). TestCoxswainSettings (config).
- **Mutants caught:** no WaitDelay; the process not killed; kubectl-cox given the poll's limit; the interval counted from the start; List not going through Poll.
- **Left for later:** the limit is per kubectl call, and `List` makes one per namespace (it stops at the first that fails). `aw run`'s kubectl calls have no limit yet.

## Cycle 115: the TUI's first view doesn't wait for the transcripts (D214, T-4, tui-progress-and-colors §0 P1)

- **Why.** `aw tui` on coxswain showed nothing for 19.2s (the spec's measurement): `Load` parsed 565MB of transcripts before the first row.
- **D214.**
  - **Two stages:** `Backend.Load` returns everything but the turns (`loadedMsg`); `Backend.Turns` (new) reads the transcripts (`turnsMsg`), started when a load lands so the first view doesn't compete with it, and never twice at once. A refresh keeps the turns last read. A switch drops the old project's and reads the new one's at once.
  - **No ambiguity while waiting:** tables say `loading…` before the first load; TOKENS and COST show `…` (not 0), and the crumbs line, `:usage` and `:turns` say `reading transcripts…`, until the turns land. A failed read flashes `usage: …` and leaves the team on screen; it used to fail the whole load.
  - **The backend:** `usage.Reader` has a lock of its own (`turnReader`), so neither `Load` nor a switch waits for a parse.
  - **The rest of Load** took seconds by itself on coxswain, so its independent reads (tasks, plans, loops, doctor, projects, endpoints, status, each mailbox) run at once, and a mailbox's files are read 16 at a time.
  - **Refreshes don't queue:** a tick is skipped while a load is under way. An action's load isn't.
- **Measured** (coxswain in a private tmux, 16 cores at load 40-59, four runs each, alternating): agent rows after 27-40s before, 1.7-3.4s after. Under 1s wasn't seen at that load; not measured on an idle machine. Tokens land after 28-45s (27-40s before): refreshes now run during the parse and compete with it.
- **Tests:** TestStagedSnapshot (a fake whose Turns blocks: rows and `…` first, numbers after), TestStagedRefresh, TestStagedUsageViews, TestStagedSwitch, TestStagedTurnsFail, TestTickDuringLoad (ui). TestTUIBackendTurns (Load reads no transcript), TestTUIBackendLoadDuringTurns, TestTUIBackendTurnsPrices, TestTUIBackendConcurrentLoads with Turns (CLI, also under -race). TestListBigMailbox (mail).
- **Mutants caught:** turns lost on refresh; a second parse started; a stale project's turns shown; the stage not reset by a switch; turnsBusy never cleared; 0 instead of `…`; no `loading…`; no `reading transcripts…`; the backend lock held during the parse; prices not refreshed; a damaged message ignored; ticks not skipped; the load count never going down.
- **Left for later:** P2 (keep readers and offsets) is what makes the tokens themselves quick; P3 (kubectl timeout) still matters, since a hung API server holds up the first stage. TestUsageView and TestUsageWakesTasksBurning fail under `-count=2` or more, before this change too: they share package state.

## Cycle 116: the lessons digest looks at the orchestrator's process (D215)

- **Why.** T-14, cycle R1 of docs/specs/orchestrator-learning.md (decided 2026-12-28): how work is assigned, nudged, tracked and mailed only improves when the human notices something. The evidence was in the mail, the wake log and the task histories, and nothing put it together.
- **D215.** Four process sections in the lessons digest (`Digest.Process`, internal/lessons/process.go), computed from the inputs it already had: no new scans, no model.
  - **mail:** volume by kind and route, average hops, messages with no reply, status mail that reached the human (To or Cc) against the same length of time before the period, questions and requests nobody answered, threads the human never answered. An answer is a later message in the thread, a later one to the sender about the same task, or an action on that task, so fresh mail and `aw task unblock` count. aw's own mail is never "unanswered": it can't be replied to.
  - **wakes:** per label, wakes, turns and wakes with no turn before the next one; nudges (📬, ⏰) with no turn within `idle_after`. A wake younger than `idle_after` isn't judged, nor is an agent with no transcript. An `enter` belongs to the line it sends.
  - **orchestration:** assigned to started per owner; open tasks with no history entry for `task_stale` and whose move it is, or "nobody" when no one holds the capability; assignments to a builder with another task in hand (assigned up to in review); reassignments. Owners over time come from the history's "owner X" notes.
  - **reviews:** review-request to verdict per reviewer; tasks whose review was asked for again.
  - **`[review] sections`** picks them (default all, `[]` none). The window stays the digest's.
  - **Not a reason to mail:** volume, and how long starts and verdicts took. The last digest is itself mail in the next period, so counting volume would mean no digest was ever empty.
  - **Counts** come from the sent folders, every message once, so the mail-list cap planned in #17 can't change them; a comment on `allMail` says so. The mail shows 5 items per finding and "+n more"; `--json` has all.
- **Tests:** TestProcessMail, TestProcessWakes, TestProcessOrchestration, TestProcessReviews, TestProcessSections, TestProcessFormat (lessons). TestReviewConfig (config). TestLessonsProcess (CLI: counts survive deleted inbox copies; volume alone isn't mailed; the wiring).
- **Mutants caught:** replies from after now counted; an action on the task, or fresh mail about it, not an answer; an earlier message counted as one; aw's own requests listed; Cc to the human missed; agents with no transcript judged; wakes too new judged; skips, or enter, taken as wakes; prompts listed as ignored nudges; approved work still in hand; the same owner again a reassignment; the stall threshold ignored; an unblock taken as a review-request; volume, or lags, a finding; `sections` ignored; mail counted from the inboxes.
- **Left for later:** R2, the weekly self-review that reads these. A wake followed at once by another counts as one with no turn. "The same time before" is worked out from the mail, not from the last digest's own number, so the two can differ when the periods differ in length.

## Cycle 117: each wake and question is judged in one digest (D216)

- **Why.** T-16, from T-14's review: a wake sent less than `idle_after` before a digest was too recent for that one and before `Since` for the next, so it was never judged and ignored nudges were undercounted. A question sent minutes before a digest was already listed as unanswered, and was enough to get one mailed.
- **D216.** What needs time to be acted on is selected by when that time ends, not by when it was sent: after `Since`, up to and with `Now` (`Inputs.fellDue`). A digest starts where the last ended, so each wake or message is judged in exactly one.
  - **Wakes** fall due after `idle_after`, as before.
  - **Unanswered mail**, to agents and to the human, falls due after `task_stale` (1h): the setting for "nothing has happened for too long", and already an input. `remind_after` (15m) is shorter than many a turn, so it would list questions to agents that are merely busy.
  - **An answer after the grace but before the digest** still counts: the list is what is unanswered when the digest is made.
  - **A period nobody wrote in** still lists what fell due in it, without the volume lines.
  - Volume, status mail and replies still go by when the mail was sent.
- **Tests:** TestProcessWakesOnce and TestProcessMailGrace (two digests in a row over the same inputs), TestProcessMailQuiet (lessons). TestLessonsProcess now also checks a fresh question isn't listed (CLI).
- **Mutants caught:** due at `Since` judged again; due at `Now` left out; wakes selected by when they were sent; mail with no grace, or with `idle_after`; a quiet period dropped; an average over no messages; volume lines with no mail; aw's own mail listed.
- **Left for later:** a question is listed once, so one that stays unanswered isn't in later digests (the README says so). Changing `idle_after` or `task_stale` between two digests can skip or repeat what falls due around the change.

## Cycle 118: switching projects, or starting again, doesn't read the transcripts again (D217, T-5, tui-progress-and-colors §0 P2)

- **Why.** Switching the TUI to coxswain took 15.3s (the spec's measurement) every time, and every new `aw tui` parsed all its transcripts (830MB by now): a switch and an exit both threw the parsed turns away.
- **D217.**
  - **Caches per project:** the backend keeps one `projectCaches` per project home (plans, transcripts, Loops, doctor findings, project list) instead of dropping them on a switch. Each is still checked against its files or has the age limit it had, so switching back shows nothing older than staying would. The spec names only the readers and scanners; without the Loops, the kubectl call alone took 0.6-0.8s of each switch.
  - **`.aw/state/usage-offsets.json`** holds each transcript's offset *and its turns*: an offset alone would lose every turn before it. The ids of the last 64 turns go in too, so a message or a tool result that spans the restart isn't counted twice or lost. It is a cache: missing, damaged or from another version means a full read.
  - **When it's written:** after a read that brings the unsaved bytes to 1MB, and when the TUI ends; not on every refresh, since the file is 12MB on coxswain. A killed TUI costs the next one at most 1MB of reading again. The exit doesn't wait for a load or a read under way.
  - **Prices** apply on every read instead of once when a line is parsed, or saved turns would keep old costs. So a price edited in aw.toml now reaches the turns already shown.
  - **`Reader.Since`** skips transcripts last written before it, unopened. `aw usage --since` uses it. The TUI doesn't: its "all" period needs every turn.
- **Measured** (the backend on coxswain's data, not the TUI on screen; 52,000 turns, 16 cores at load 40-60): first read 23-34s; turns after switching back 0.4-0.9s; turns in a new process 1.1-2.3s, reading 0.4-670KB instead of 830MB. Rows after switching back within the 15s poll: 0.8-1.0s; after it, when kubectl runs again, 2.0s at load 60. A restored reader and a full read agree on turns, tokens, tools and errors.
- **Tests:** TestSaveRestore, TestRestoreDamaged, TestSaveWhen, TestReaderSince, TestPricesOnEveryRead (usage). TestTUIBackendSwitchKeepsCaches, TestTUIBackendSwitchKeepsLoops, TestTUIBackendColdResume, TestTUIUsageSaved, TestUsageSinceSkipsOld (CLI). TestTUIBackendLoadDuringTurns now switches to another project: the same one shares its reader, so its turns do wait.
- **Mutants caught:** saved on every refresh; never saved during a run; not saved at the end; unsaved bytes not reset; message or tool ids not saved; another version believed; a bad offset or id believed; dropped transcripts kept; Since applied to a transcript already read, ignored, or off by one; not restored; restored on every refresh; caches not kept; plans_exclude not updated on a switch.
- **Left for later:** a transcript rewritten in place to a longer one isn't noticed (nor was it within a run); deleting the file heals it. `aw usage`, the watcher and the digest still read everything themselves. When the poll has passed, a switch waits for kubectl; showing the old Loops meanwhile would avoid that.

## Cycle 119: the TUI stops redoing what didn't change (D218)

- **Why.** Issue #17 (T-7, tui-progress-and-colors §0 P4): each refresh read every mailbox whole, rebuilt every table on the stack and compiled its filter again, and each frame measured every cell of every row, also for a spinner's tick.
- **D218.**
  - **`[settings] mail_list_cap`** (default 2000, 0 = all) is how many of a mailbox's messages the TUI lists, the newest. `Store.Recent` picks them by the time in the file name, so older ones are counted, never read. Refreshes list the directories and take the messages from `parsedCache`.
  - **Unread counts stay whole:** seen or not is in the file name too, so UNREAD on `:agents`, the header and `:nudges` count older mail.
  - **`Store.List` with `unreadOnly`** reads the unread messages only. `:nudges` asks for that list on every load, and it used to read the whole mailbox first, which would have undone the cap. The watcher and `aw projects` gain by it. A damaged message that was already read no longer fails that list.
  - **`:mail`, `:threads` and `:log`** say how many older messages they leave out, and `o` lists as many again (of the mailbox in scope, or of each). That lasts until the TUI ends or shows another project. A filter searches what is listed.
  - **A refresh rebuilds the table on screen.** Those below are rebuilt when esc shows them again, as they already were. New turns don't rebuild the views made of mail (`noTurns`).
  - **A view keeps its compiled filter** until the filter changes, and its **column widths** until its rows are rebuilt.
- **Measured** against T-4 (df9de1c), on a machine under heavy load (load average 48), so the times are rough and the allocations are the better measure:
  - pixme's mail (10,741 messages; only the orchestrator's mailbox, 4,013, is over the cap), `BenchmarkRefresh`: a first read parses 8,727 messages instead of 10,741. A refresh allocates 11.2MB instead of 18.6MB (79k allocations instead of 130k) and takes about 0.2s instead of 0.34-0.43s.
  - `:mail` with as many made-up rows, opened over another `:mail`: a frame takes 2.0-3.0ms instead of 12-13ms (`BenchmarkMailFrame`), a refresh 69-91ms instead of 168-269ms and 8.9MB instead of 35MB (`BenchmarkMailRefresh`).
- **Tests:** TestRecent, TestListUnreadReadsUnreadOnly (mail). TestMailListCap (config). TestTUIBackendMailCap (CLI). TestRefreshRebuildsTopTable, TestTurnsRebuildOnlyTheirTables, TestFilterCompiledOnce, TestWidthsMeasuredOnce, TestOlderMail, TestOlderUnreadInHeader (ui).
- **Mutants caught:** the cap ignored; the oldest kept; new/ and cur/ not merged by time; older unread miscounted, or left out of an agent's count or the header; the unread list with read mail; `o` doing nothing, or for the wrong mailboxes, or lasting over a switch; whole mailboxes said to have older mail; hidden tables rebuilt; turns rebuilding mail, or nothing; the filter compiled each time, or never again; cells measured each frame, or never again; widths cut for a narrow window kept.
- **Left for later:** each load lists an agent's directories twice (the mail, then `:nudges`). The crumbs line still sums all of the turns on every frame (`tokenLine`), which grows with the transcripts as the widths did with the rows.

## Cycle 120: the orchestrator reviews its own process once a week (D219)

- **Why.** T-15, cycle R2 of docs/specs/orchestrator-learning.md (decided 2026-12-28): the digest's process sections (D215, D216) show what went wrong, and nothing turned that into a proposed change.
- **D219.**
  - **The job `review`** looks hourly and, a week after the last, outside quiet hours, mails the task.manage holders a fixed prompt (`--kind lessons`): the process sections of that week (the daily digest has only its own day), what to read, what was proposed before and how it was ruled, groom's findings, and how to answer. With no findings in the sections it asks nobody. On in auto mode; `[review] enabled` turns it on or off. `aw lessons self-review` asks now (`aw review` is the reviewer's tools already).
  - **`aw lessons propose`** (task.manage) takes 0 to 5 lines in the fixed format. The orchestrator writes no files, so aw checks them, numbers them R-n and keeps them in `.aw/state/reviews/<date>.md`. One bad line refuses all, with every bad line named. FINDING must hold a digit: a count or an id.
  - **Dropped, with why:** the same words for the same WHERE as an earlier proposal, unless that was adopted; and one whose only evidence is tasks groom has already found, with no mail ID. That one is about the tasks, not about how the team works.
  - **`aw lessons rule R-n adopt|reject|defer`** (the human only). A patch may come with a persona or config proposal: one persona file, or aw.toml. Adopting it files a lesson and accepts it in one step, through D203's own code, so the patch is confined to `.aw/` twice. Without a patch, the orchestrator is mailed to file one as a lesson, which the human accepts, or to write the habit in its notes (D212). A structural change isn't a proposal: the prompt sends it to the board or `--target aw`.
  - **The patch is shown before the ruling** (review round 1): the mail and `aw lessons proposals` print it under its proposal, and `--json` has it as `diff`, since the PROPOSAL line is the agent's own words and an aw.toml patch can add commands aw runs. The proposal keeps the patch's sha256; one that has changed since is not shown and can't be adopted. Adopting applies the bytes it checked, also when it is tried again after its lesson was filed, not the lesson's copy.
  - **One line in the summary:** the proposals that wait are one decision; with none waiting, a line says how the review went, or that it was asked and not answered yet.
  - `[schedule.review]` is refused: the name is the built-in job's, and its settings are in `[review]`.
- **Tests:** TestParse, TestDedup, TestStore, TestState, TestAsk (review). TestSelfReviewJob, TestSelfReviewProposals (CLI). TestReviewConfig (config), TestSummaryReviewLine (watch).
- **Mutants caught:** quiet hours, the week, `enabled` or empty sections ignored; an agent ruling; anyone proposing; a patch for the wrong file, or for two; a patch given to the wrong proposal; the human not mailed; the answer not recorded; no evidence needed; one groomed task enough to drop, or mail ignored; an adopted proposal blocking the next; a deferred one final; less than a week's evidence by hand; two summary lines; the job missing from the watcher.
- **Left for later:** no TUI view (option 4 of the spec); `:decisions` shows the line. An orchestrator that never answers is asked again a week later; until then the summary says so each day. Dedup compares words, so the same idea in other words gets through. The digest counts the turns woken by a self-review as its own review's cost, since both mails are `--kind lessons`.

## Cycle 121: RGB colours by default, and no question to the terminal at startup (D220, T-8, tui-progress-and-colors §3 A and §0 P5)

- **Why.** On a terminal that answers no queries, `aw tui` showed nothing for 5s: bubbletea asks for the background colour and termenv waits 5s for the answer. And the skin's 256-colour indices leave no room for the ramps §3 C needs.
- **D220.**
  - **`internal/noquery` tells lipgloss the background is dark before bubbletea starts.** The spec wanted the profile set before `tea.NewProgram`, but that is too late, and it is the background, not the profile, that is asked for: bubbletea asks in its package `init`, before `main`. So every `aw` command on such a terminal waited, not only the TUI. Go (since 1.21) initializes packages that are ready in the order of their import paths, so a package that needs only lipgloss, under `agent-watch/`, goes before `github.com/charmbracelet/bubbletea`. Nothing in the skin depends on the background. A test guards the order.
  - **The default colours are `#rrggbb`**, the exact values of the indices they replace, not the spec's `#00ff88` family, so nothing changes hue. On 16 colours they come out as before. On 256 the three greys (244, 252, 255) come out a small step lighter (102, 188, 231): termenv 0.16 averages the wrong numbers and never picks the grey ramp. The black on the crumbs is now true black, not the terminal's own colour 0.
  - **`[ui] color_profile`** = auto (default), truecolor, 256, 16 or ascii; the numbers may go without quotes. auto is termenv's reading of NO_COLOR, CLICOLOR, COLORTERM and TERM, but a terminal that says nothing about colours gets 16 (the spec's "else 16"), except `dumb` or none: ascii. A profile that is set wins over NO_COLOR. Like the skin, it stays that of the project the TUI was opened in.
  - **The footer** shows "Colors: 256" when it is set, before the tokens; a flash or a problem hides it, as it does them.
- **Measured** with the real binary in a pty that answers nothing, in a small new project: first frame after 5.09s before (load average 83), 49-61ms after (three runs, load average 66). Not timed on a big project; the first frame doesn't wait for its data (T-4).
- **Tests:** TestStartupAsksTerminalNothing, TestColorProfile, TestDefaultsDowngrade, TestProfilesDrawTheSameScreen (with a skin in both forms), TestColorsInFooter (ui). TestUISettings (config). TestTUIColorProfile (CLI). TestTUIFirstFrame (e2e, so not in `make test-short`). `testenv.StartPTY` gives them a terminal; it makes golang.org/x/sys a direct dependency, at the version already used.
- **Mutants caught:** noquery not imported, or setting nothing; NO_COLOR, or dumb, given 16 colours; an unknown terminal given none; a default left as an index; the profile not set, or not put back; auto shown in the footer.
- **Left for later:** the ramps, themes and the truecolor golden for `:agents` (§3 B and C, Q10).

## Cycle 122: skin themes, the colour ramp, and a selected row you can see without colours (D221, T-9, tui-progress-and-colors §3 B and C)

- **Why.** The meters and timelines need colours the skin had no keys for, and a skin could only be written key by key. And from T-8's review: the selected row was marked with reverse video alone, which ascii and NO_COLOR drop, so nothing showed which row ctrl-d would kill.
- **D221.**
  - **`extends: dark | high-contrast`** in skin.yaml starts from a built-in theme; the file's own keys win. `dark` is the defaults. `high-contrast` sets every base key at 7:1 or better on black. An unknown or empty name is an error that names the file, as a bad key is. The spec's `[ui] theme` isn't built: Q9 keeps colour in skin.yaml, and T-9 doesn't list it.
  - **17 new keys** for `meter`, `timeline`, `slice` and `loop`, each a style in `styles` under its own name. Unset, a key takes the colour of a base key, after the skin has changed that one: grey, green, yellow, red for the meter; `frame.border` (blue) for timeline.assigned; the status colours for the rest. So `status.busy` alone recolours the meters and timelines too. The themes leave the new keys out for the same reason.
  - **`ramp(level, n)`** gives one of the four meter colours, the nearest of four even steps: level 0 is always meter.low and n-1 always meter.burn. No blending between them, since a skin's colours may be palette indices. Levels out of range are clamped. It looks a style up and builds nothing.
  - **The selected row** has a `>` in the box's left margin when the profile is ascii, so no column moves. With colours nothing changes. It isn't drawn where a dialog or the command list covers the row.
- **Tests:** TestSkinExtends, TestSkinExtendsDark, TestSkinRefuses, TestThemeKeys, TestThemes (contrast), TestRamp, TestAgentsTruecolorGolden, TestSelectedRowInAscii, TestSelectedRowBelowNote, TestNoStateByColourAlone (agent and task rows: the same words never come in two colours). The ascii golden changed by its one `>`. Also seen in the real binary in tmux: high-contrast with an override, NO_COLOR, and `light` refused.
- **Mutants caught:** the ramp rounding down, not clamped at either end (the low end only after a test was added), or dividing by zero at n=1; the theme not applied, or winning over the file; an empty `extends` accepted; new keys ignored, not rebuilt, or missing without a skin; burn falling back to the wrong colour; a grey too dark for high-contrast; the `>` shown with colours, beside a box, a line off below a note, or kept from the last frame.
- **Left for later:** nothing draws with the ramp or the new keys until the meters (§1) and timelines (§2). timeline.new, .done and .waiting are the same grey by default, so those lanes need their glyphs. The `light` theme waits until someone asks (Q8).

## Cycle 123: how hard each agent is working, as a meter on :agents (D222, T-10, tui-progress-and-colors §1 A)

- **Why.** `:agents` says what an agent does, not how hard it works; telling a looping agent from a thinking one meant watching its pane.
- **D222.**
  - **ACTIVITY** is one bar per slice of `[ui] activity_window` (15m, 1h by default, 6h, 24h), in tokens per minute. The header names the window. Turns go into one-minute buckets up to 4h, and above that into the shortest whole minutes that give at most 240 (6h: 2 minutes, 24h: 6). The buckets follow the clock, so a refresh doesn't move them. They are worked out from `snap.Turns` at each recompute, and nothing is kept.
  - **20 to 40 cells** (15 for the 15m window, which has no more buckets). A cell that covers several buckets shows the highest, so a spike isn't averaged away.
  - **Height:** `activity_scale = "peak"` (default) makes a full bar the *team's* highest rate, so agents compare; `"burn"` makes it burn_alert, and more is clipped. burn without a burn_alert is peak. Any tokens at all are above the lowest bar.
  - **Colour goes by burn_alert on both scales:** burn red only at or over it, so an agent at its own peak isn't red. Without a burn_alert nothing is red.
  - **The meter and the note agree:** the note goes by usage.Rate, ten minutes, and a bar by its own minutes. So a burning agent's newest bar is always full and red. The other way round, a red bar without the note is a minute over the limit. In ascii the `(burning)` note says it, and STATUS is never dropped.
  - **Width:** the order of dropping is AGE, RESTARTS, COST, ACTIVITY, TOKENS. New for every table: a dropped column that fits after a wider one went comes back; without that, a terminal too narrow for the meter would have lost COST for nothing. With the test team the meter needs about 143 columns.
  - **`B`** sorts by usage.Rate, ascending first as every sort. `A` is now called "last active" in the help, not "activity".
  - The meter keeps its colours on the selected row, which is reversed on both sides of it. A remote agent shows `-`: its turns aren't in the snapshot.
- **Tests:** TestBucketWidth (24h, the 240 cap), TestBuckets, TestActivityDraw, TestActivityRed, TestActivityColumn, TestActivityWidths (every width from 60 to 220), TestSortByRate, TestActivityUnknown, TestActivityHoldsStill (ui). TestUISettings (config). TestUIOptionsActivity (CLI). The staged, usage and team tests follow the columns that moved by one.
- **Mutants caught:** bucket width rounded down; buckets not on the clock; future turns counted; tokens per bucket; a cell showing its first bucket; the newest bar of a burning agent left as it was; one colour for all; red only over the alert, just below it, or without one; burn scale ignored, or used without an alert; each agent on its own scale; remote agents flat; meters before the turns; dropped columns not restored; the meter never growing; TOKENS dropped before it; `B` by today's tokens; the selected row ending at the meter (after a check was added); the scale not passed on.
- **Left for later:** the panel (§1 B), the status glyph (§1 C) and `[ui] activity` (off, column, panel), which means little before the panel. The window and scale are those of the project the TUI was opened in, like the rest of [ui]; burn_alert is the shown project's.

## Cycle 124: ACTIVITY shows below 120 columns (D223, T-17, tui-progress-and-colors §1 A, Q3)

- **Why.** Q3 makes the ACTIVITY column what a terminal below 120 columns has instead of the panel. As built in T-10 it needed 130 columns with a team like ours (four agents, claude-code, claude-opus-5-6), and 138 with `(burning)` in STATUS: RUNTIME, ACTIVE and PERSONA were never dropped, so the meter went first.
- **D223.**
  - **The order of dropping on `:agents`** is AGE, RESTARTS, COST, RUNTIME, ACTIVE, PERSONA, ACTIVITY, TOKENS (the orchestrator's decision; it replaces D222's). The meter keeps its minimum of 20 cells. With that team it shows from 95 columns, 103 with a burning agent. Longer names or models need more.
  - **What narrow terminals lose:** RUNTIME, ACTIVE and PERSONA, which were always there before. With that team, 110 columns have no RUNTIME or ACTIVE, and no PERSONA either while an agent burns; 80 columns have none of the three, and no meter. In return names, models and STATUS are no longer cut at 80, and TOKENS or COST is back where it fits. **`(fallback)` and `(switched)` are in RUNTIME**, so they go with it; describe (`d`) still has them.
  - **Sorted by `B`** the meter stays longest, as any sorted column does, and outlasts TOKENS. But where 20 cells don't fit it goes too, instead of being cut to a few, and what was dropped for it comes back. The rows stay sorted by the rate; no header has the arrow then.
- **Tests:** TestActivityNarrow (the columns at 160, 110 and 80, with and without a burning agent, nothing cut; the order over every width from 220 to 60), TestActivityNarrowSorted (every width from 60 to 160). Both goldens are 100 columns wide and changed: the meter and TOKENS in, RUNTIME and ACTIVE out. TestFrameGolden checks the effective runtime (D2) at 160 now.
- **Mutants caught:** RUNTIME after ACTIVE; PERSONA after ACTIVITY, or never dropped; TOKENS before ACTIVITY; a sorted meter cut; a sorted meter gone before TOKENS (after a check was added); nothing restored.
- **Also:** README: the note on waiting for the transcripts is back behind TOKENS on :tasks.

## Cycle 125: the activity panel beside :agents (D224, T-11, tui-progress-and-colors §1 B)

- **Why.** The ACTIVITY column shows the last hour; nothing showed how full an agent's context is until the watcher asked it for a hand-off.
- **D224.**
  - **A second box, 28 columns wide,** to the right of `:agents` from 120 columns. The table is drawn in what is left and drops its own columns (Q3); nothing is covered. `[ui] activity`: `auto` (default) is the panel from 120 columns and the ACTIVITY column below; `column` and `panel` are only that one (`panel` below 120 is nothing); `off` is neither. The column is never shown beside the panel.
  - **One line per agent, on its row's line in the table.** So the panel needs no names, and it follows sorting, filtering, scrolling and the cursor without state of its own. The spec's sketch repeats the names and is about 60 columns wide; it doesn't fit 28.
  - **TOKENS/MIN** is usage.Rate, ten minutes, the number the burning note and `B` go by; a full bar is the team's highest, or burn_alert with `activity_scale = "burn"`. Red only while the row says `(burning)`. `B`'s arrow is on this header.
  - **CONTEXT** is the watcher's own number: usage.ContextPct, which watch.contextPct now calls too. **The spec says In + CacheRead, but the watcher counts every token of the turn** (output and cache writes too), and T-11 asks for the watcher's. The window and the threshold are the watcher's as well. From context_handoff on it is yellow *and* has a `!`. `-` when unknown: no window, no turn yet in this session, or not running. It isn't capped at 100%: more means the window is set too small.
  - The session starts at the start aw logged; the watcher goes by when it first saw the session, seconds later. Between the two an agent has no turns, so the numbers agree.
  - **A remote agent** shows its Loop's phase and tokens, `no Loop`, or `?` when the Loops are unknown, as its STATUS does. No cost: it doesn't fit.
  - **At 120 columns** the table has 92. With a team like ours that leaves NAME, PERSONA, STATE, STATUS, TASK, MODEL, UNREAD, TOKENS and AGE; with a burning agent PERSONA and AGE go and ACTIVE fits. `busy (burning)` is whole at every width from 120.
- **Tests:** TestPanelWhere, TestPanelTable (every width from 120 to 220), TestPanelRows, TestPanelColours, TestPanelFollows, TestPanelRemote, TestPanelPending (ui); TestContextPct (usage); TestContextHandoff, the panel's number against the one the watcher asks with (watch); TestTUIBackendContext, window and threshold against the watcher's (cli); TestUISettings, TestUIOptionsActivity. The column's own tests ask for `column` now. Also seen in the real binary with this team, at 130, 120 and 119 columns.
- **Mutants caught:** the panel from 121; `panel` or `off` keeping the column, `off` showing the panel; the column back beside the panel; the table not narrower; burn scale ignored; red without the note, or no red; the warning only above the threshold, with hand-offs off, or by colour alone; a little rate as nothing; the last session's context; a stopped agent's; the spec's formula; no scrolling; rows off by a note; stale Loops; zeroes before the turns are read; no window or threshold from the config.
- **Found on the way:** this team's agents on claude-opus-5-6 show 105% and 121%, so the 200k assumed for claude-code is too small for that model, and the watcher asks for hand-offs early. `[context_windows]` overrides it.
- **Left for later:** the status glyph (§1 C).

## Cycle 126: the context window of the claude models that have 1M (D225, T-18)

- **Why.** aw took every claude-code model without `[1m]` to have 200k. claude-opus-5-6 has 1M, so agents showed as 105% and 121% full, and were asked for a hand-off and restarted at 160k.
- **D225.** A table of full model IDs that Claude Code runs at 1M without the suffix, with the pages it's from (read 2026-12-28): Fable 5, 5.1 and 5.2, Opus 4.7, 4.8, 5, 5.5 and 5.6, Sonnet 5, 5.5 and 5.6, Haiku 5.5. `[context_windows]` still wins, `[1m]` is still 1M, and any other model keeps 200k.
  - **Opus 4.6 and Sonnet 4.6 are left out:** the API gives them 1M, but Claude Code only with `[1m]`. The window that counts is the session's.
  - **Aliases (`opus`) and Mythos are left out:** an alias moves to another model with a Claude Code release, and Claude Code's page doesn't name Mythos.
  - The watcher's hand-off and T-11's panel both call contextWindow, so they have the same number.
- **What it brings with it:** Claude Code compacts a 1M model near 400k by default, so a hand-off at 80% of 1M (800k) usually doesn't come: the context is compacted instead. The README and the spec say how to have the hand-off first (400000 in `[context_windows]`). aw's own default doesn't do it: the task asks for the real window, and what to do about compaction is the human's to decide.
- **Tests:** TestContextWindow (listed, unlisted, `[1m]`, an override of each, an alias, no model, another runtime).
- **Left for later:** `CLAUDE_CODE_DISABLE_1M_CONTEXT` and the auto-compact window aren't read. A new model needs a line in the table; until then it's handed off early, never late.

## Cycle 127: a timeline under :agents (D226, T-12, tui-progress-and-colors §2 A)

- **Why.** `:agents` says what the team does now; nothing showed what happened, how long a task has waited and on whom.
- **D226.**
  - **A strip of up to five lines** between the boxes and the crumbs line: a lane per task, Loop and plan, and an axis. From 90 columns and a body of 14 lines (21 in all with the header). It takes the lines the agents leave, at least 3 and at most 5, and no more than it has lanes for. `[ui] timeline` = `auto` (default) or `off`, `timeline_window` = 12h, 24h (default), 48h or 7d.
  - **At full width, under the panel too:** only the panel's lines have to be beside their rows, and the axis gains the cells. It has no frame, which would cost two lines.
  - **How Q5 is read** (agreed with the orchestrator): `enter` on `:agents` is the pane and stays so. `J`/`K` select a lane, marked `>`; then `enter` opens it (the task, the plan's slices, the remote agent's pane) and `d` shows a task's diff. `esc` or moving in the table lets go. `[` `]` move by a quarter of the window, not past now or the oldest task; `+` `-` zoom. It is no view of its own on the stack.
  - **States by letter.** The first cell of a state has its mark (`n a p r c q f b ✓ ■ ✗`), the rest say whether whoever the task waits on had a turn then: `█` yes, `░` no, `▒` not known (a remote agent, the human, turns not read yet). So new, done and waiting, one grey by default, differ without colours. The reviewer is who a review waits on; an approved, new or blocked task waits on nobody in particular.
  - **A gap is in timeline.waiting,** the key T-9 made for it, not in the owner's colour at 40% as the spec has it: `░` is already a quarter of its colour, and the mark says the state.
  - **A new owner** starts a new segment, from aw's own `owner X` note, and its name is written in it where it fits.
  - **Finished tasks** come after the open ones while the window holds their end, all in timeline.done, up to the final mark (Q7).
  - **The plan lane** (Q6) isn't on the axis: a cell per slice. In review, approved or in QA counts as started: the spec's sketch would show it as to do.
  - **A Loop's lane** has one colour, its phase's now: the snapshot doesn't say when the earlier phases were. Stale Loops have none.
  - **+N more** is on the axis' line, with the window and how far back it is, so it doesn't cost a lane.
  - A `:` list or a form has the strip's lines; a filter being typed doesn't make it jump.
- **Tests:** TestTaskSegments, TestDrawSpans, TestTaskLane, TestTimelineColours, TestPlanLane, TestLoopLanes, TestPickLanes, TestStripWhere, TestStripFrame (every width from 90 to 200, so with the panel and without), TestStripOrder, TestStripKeys (and no backend calls), TestStripClockMoves, TestStripOpen, TestStripDiff, TestStripKeysFree, TestStripGolden (ui); TestUISettings, TestUIOptionsTimeline.
- **Mutants caught:** 30: owner and state cuts, who is waited on, what isn't known claimed as a gap, marks alike or misplaced, the plan of equals, stale and others' Loops, sizes off by one, panning past either end, the strip over a list or a form, no reset on a project switch.
- **Found on the way:** in the real binary the now marker never showed: the clock moves between two readings in one frame, and the tests' clock stood still. TestStripClockMoves has one that moves.
- **Cost:** 0.4 ms a frame with 500 tasks; only the lanes that show are made (before that it doubled the frame).
- **Left for later:** `:timeline`, the full view, which can use timeline() with every lane.

## Cycle 128: :timeline, the full view (D227, T-13, tui-progress-and-colors §2 B)

- **Why.** The strip under `:agents` has room for four lanes. The rest of the tasks, a week, and what each agent did had no picture.
- **D227.**
  - **A table whose rows are lanes.** `:timeline` (`:tl`) is a resource like the others with its own `draw`, which is the strip's timeline(). So the cursor, `/`, paging, `esc` and `[ui] default_view` are what they are everywhere, and the marks, fills and colours are the strip's.
  - **All tasks** means every open one and every finished one that ended in the window, as on the strip (Q7) but without its cap. A task that ended before it would be an empty line; `[` and `-` bring it in. Then the Loops and the plan.
  - **`g` is by agent, so it isn't the top here.** The spec and Q4 give it that key; in every other view `g` is the top. Here only `home` is, and the help says so. `W` was free: it is wrap (`w`) in text views only. `d` is the diff, as on a lane of the strip; `enter` is describe.
  - **An agent's lane** has the task that waited on it: its owner's while assigned, in progress or sent back, the reviewer's in review. It begins with the state's letter and the task's ID where it fits. `·` begins a stretch with no task, so the end of one isn't told by colour alone, and the fill still shows work without a task (an orchestrator's). Of several at once the one that shows is the last begun, but what is only assigned gives way; the text counts the others now (`+2`).
  - **Whoever isn't on the team** (the human, an agent that is gone) has a lane after the team's while something waited on them in the window. `enter` on it says it isn't an agent of the team.
  - **The week** is the same axis over seven days, and `W` again is the window before it. This view has its own window and pan, so a week here doesn't change the strip; each `:timeline` begins at now with `timeline_window`.
  - `[ui] timeline = "off"` is the strip alone. The turns are sorted by agent whatever it says.
- **Tests:** TestTimelineOpenClose (and no backend calls), TestTimelineActions, TestTimelineScroll, TestTimelineGrouping, TestTimelineWeek, TestAgentLanes, TestAgentLaneClockMoves, TestTimelineEmpty, TestTimelineFrame (widths 20 to 200, and a lane equal to the strip's), TestTimelineKeysFree, TestTimelineGolden. T-13 says teatest; D20 stands, so they drive the model.
- **Mutants caught:** 18: which of two tasks shows, `·` over a task's mark, an agent's lane without its end, lanes of people long gone, waiting tasks counted after they ended, columns that move with scrolling, W without a way back, the strip and the view sharing a window, no fills with the strip off.
- **Found in the real binary:** an agent at work had `·` in its last cell. The clock had moved since its tasks were read, as in Cycle 127, and the tests' clock stands still; TestAgentLaneClockMoves has one that moves.
- **Found on the way:** the help showed `+ -` as `<- ->`, on the strip too: keyLabel turned every + into -. Only ctrl+ now.

## Cycle 129: the last known Loops show while kubectl runs (D228, T-19)

- **Why.** `Load` waited for `kubectl get loops` whenever the poll interval had passed. So the first view did, and a switch back to coxswain after 15s took 2.0s in the one run measured in Cycle 118.
- **D228.**
  - **Lists run in the background.** A `Load` that finds one due starts it and returns the Loops there are (`loopCache`, internal/cli/tuiloops.go). `Backend.AwaitLoops` (new) ends when the list does, and the UI then loads again. So the Loops always come from a snapshot, together with the agents' STATUS that depends on them, and a new list shows one `Load` after it answers.
  - **Before the first list answers** nothing says that there are no Loops: `:loops` and a remote agent's pane say `loading Loops…`, the footer `Loops: loading…`, a remote agent's STATUS and its line in the panel `…`, and the pane's Loop keys that they are still loading. The timeline has no Loop lanes until then, as when the cluster can't be reached.
  - **One list at a time per project.** The cache belongs to the project, so a list that answers after a switch fills its own project's. It keeps the `[coxswain]` it was listed with: another one drops the Loops, and the answer of a list from before it. The new context's list starts when the old one has ended, so with a hung cluster that takes up to `poll_timeout` per namespace.
  - **Any other edit of aw.toml** lists again at once, as before, but keeps the Loops on screen meanwhile. It used to drop them, which now would show `loading` for a second at each edit.
  - **Old Loops have no mark while they are refreshed.** A list runs at every poll, so a mark would blink every 15s. A cluster that doesn't answer shows as `loops unavailable` after `poll_timeout`, as in D213, and isn't asked again before the next poll.
- **Tests:** TestTUIBackendLoopsDontBlock, TestTUIBackendLoopsAfterSwitch, TestTUIBackendLoopsConfigEdit (CLI, with a kubectl that answers when the test says so). TestLoopsStage, TestLoopsLoadingViews, TestLoopsStageSwitch (ui). The older Loop tests' `load` waits for the list; TestTUIBackendLoops also has a cluster that comes back.
- **Mutants caught:** 27: Loops of another context kept, or its late answer; Loops dropped by any edit or by an error; an error kept after a list that worked; two lists, or two waits, at once; the poll counted from the start; a failed first list still `loading`; the list back in Load; no wait after a load or a switch; an old project's wait taken for the new one's; each `loading` text left out. One survived that changes nothing: the drop also resets the poll, which the reload that comes with it has done already.
- **Not measured** on coxswain: the load was 55 to 81 each time I looked. The under-1s targets of T-4 and T-5 are still open; a run with this change waits for a quiet machine. Seen live on agent-watch at load 70, with a kubectl slowed to 6.8s: agents after 2.1s with `Loops: loading…`, the Loops 0.6s after kubectl answered, and nothing changing on screen at the next poll. It has no Loops now, so rows of old Loops during a refresh weren't seen live.
- **Left for later:** after an approve or a reject, `:loops` shows the old phase until the next poll, as before.

## Cycle 130: STATUS says (fallback) or (switched) when RUNTIME is hidden (D229, T-20)

- **Why.** Since D223 a narrow `:agents` has no RUNTIME, and `(fallback)` and `(switched)` went with it: nothing said that an agent runs on another runtime than configured.
- **D229.**
  - **The word moves.** While RUNTIME is dropped, the same word is the last note in STATUS: `busy (switched)`, `busy (burning, fallback)`. While it is shown, STATUS is as before, so it is never said twice; RUNTIME stays dropped even if it would fit again after the wider STATUS drops more. It is only how the row is drawn: sorting and `/` see the cells as before.
  - **Where both don't fit, the other note wins**: burning, the watcher's alert or `approve plan`. Both are shown only where nothing has to be cut for them. With T-17's team, one agent fallen back and burning, and two switched, that is **from 83 columns; from 60 to 82 it says only `(burning)`**. An agent with no other note says its word at every width from 60.
  - **STATUS is cut last** on `:agents`: the other columns go down to 6 cells first, NAME and MODEL in practice. Before, `busy (burning)` was itself cut below about 75 columns. This holds for teams without a switch too.
  - **What it costs.** The order of dropping and the meter's 20 cells are D223's. With that team ACTIVITY shows from 104 columns instead of 95, from 104 instead of 103 when the agent that burns isn't the one with the word, and from 113 when it has both. At 80 columns nothing is cut.
- **Tests:** TestRuntimeNote (every width from 60 to 220, column and auto, ascii; every tenth in truecolor), TestRuntimeNoteColumns, TestRuntimeNoteRemote, TestRuntimeNoteFilterAndSort, TestRuntimeNoteOnceWithWidePersona, TestRuntimeNoteLeavesNothing, TestLongStatusLeavesNames. Both `:agents` goldens changed: `- (fallback)` and AGE in, PERSONA out. TestSelectedRowInAscii expects STATE after NAME, for the same reason.
- **Mutants caught:** 11: RUNTIME back beside the note, the note beside RUNTIME, both notes where they don't fit, STATUS cut like the others or never, one word only, the word first, widths or cells left from before. Four of them only after tests were added.

## Cycle 131: the real version of aw (D230, T-22)

- **Why.** The header said v0.1.0 whatever build was running, from a constant nobody changed. There were no tags and no `aw --version`.
- **D230.**
  - **The git tag is the only source.** `make build` stamps `git describe --tags --match 'v[0-9]*' --always --dirty` and the full commit into internal/version. `aw --version` prints both, the header the version. A `VERSION` given to make doesn't change what a build says.
  - **Without a stamp** it is the commit from Go's build info, with `-dirty`, or `dev`. Go's own module version (v0.0.0-date-commit) isn't used: it looks like a release and isn't one. Go counts an untracked file as a change, `git describe` doesn't.
  - **In the header** the whole version shows where the last line has room beside the key hints. Else it is short: `v0.2.0+3*` is 3 commits after v0.2.0, with changes. No hint is dropped for it, so on one terminal a view with few hints can show it whole and another short. As before, it goes with the logo: not under 59 columns or with `logoless`.
- **Tests:** TestOf, TestShort, TestHeaderVersion (widths 40 to 200, with colours and in ascii), TestVersion. TestBuildVersion runs the real Makefile in a throwaway repo; it isn't in `make test-short`.
- **Mutants caught:** 8: tags that aren't versions, only annotated tags, no `-dirty` from git or from the build info, no commit, a version over a hint, never whole, cut instead of shortened.
- **Left for later:** the release command and docs/RELEASING.md. The strategy came while this was being built, and is too much for one review with it.

## Cycle 132: make release, with the release strategy built in (D231, T-23)

- **Why.** The human asked for versioned releases on GitHub that follow a strategy. The strategy is in docs/RELEASING.md; the command enforces what it can of it.
- **D231.**
  - **A Go program, `go run ./scripts/release`,** behind `make release`, with only the standard library. The shell script of the first draft had no good place for comparing versions and counting reverts. It isn't an `aw` command, since it is about this repo only and is the human's: it refuses when `AW_AGENT` is set, in a dry run too.
  - **The version** is `BUMP=minor|patch` from the newest final tag, or `VERSION`, which must be higher than the newest tag of either kind. So with v0.3.0-rc.1 out, `BUMP=patch` from v0.2.0 is refused.
  - **Origin is asked, not the tracking refs,** with `git ls-remote`: they may be old, and a dry run shouldn't fetch. A release tag that isn't the same here and there stops it, also one that is only here, which an interrupted run leaves.
  - **Notes** count merges and reverts per task, so a task merged twice and reverted once still ships. Reverts nest: git writes `Revert "Revert "Merge …` or `Reapply "Merge …`, `aw merge` writes `Reapply T-n: …`, and a revert of any of those takes the task out again, so each `Revert` around a subject turns its sign. A task of an earlier release that was reverted since is under `Taken out again`: the amendment doesn't ask for it, but it would ship unmentioned. `<` and `@` in titles are escaped, since GitHub would drop a `<loop>` and notify an `@name`.
  - **The tag comes before the build,** so that the build says it, and is pushed after it. A failure before the push deletes the local tag. When a push reports an error, origin is asked whether it has the tag; if it can't be asked, the tag is kept.
  - **Finishing** is the same command with `VERSION` and the tag on main's commit. It runs the tests and the build again, and takes over a draft that a failed `gh release create` left.
  - **`make build` on a commit with a final and a candidate** stamps the final. `git describe` alone takes the newer annotated tag.
  - **`DRY_RUN` and `YES`** take 1 or 0 (yes, no, true, false too); anything else is refused.
- **Tests:** TestParseAndOrder, TestChoose, TestPrevious, TestNotes. In throwaway repos with the real Makefile, a bare origin and a stub gh: TestFirstRelease, TestReleaseInTurn, TestReleaseRefuses (23 refusals), TestReleaseNotForAgents, TestUncheckedTasks, TestReleaseAsks (on a pty), TestFinishRelease, TestReleasePushUnclear, and TestBuildVersion for the stamp. Those aren't in `make test-short`.
- **Mutants caught:** 20, in each refusal that protects a tag, the push, the draft, the prerelease mark, the questions, the notes and the stamp. One only after a test was added: a `y` from a pipe confirmed the release when the terminal check was gone.
- **Rehearsed** as a dry run in a clone of this repo with a scratch origin and a stub gh: v0.2.0 would list the 22 tasks merged so far, and every earlier commit under `Other commits`. Against GitHub only `gh release view` was run, by hand, for the words it uses when there is no release. **No tag, release or push was made.**
- **Left to the human:** whether a change breaks something, and so needs a minor and an upgrade note. The command can't tell.

## Cycle 133: mail that moves a task goes to whoever acts next (D232, T-24)

- **Why.** The human asked for less mail per task (0896767e24). Every approved, merged, qa-passed and accepted mail also went to people with nothing to do: in pixme the orchestrator gets 38% of all copies, and 22 of 400 qa-passed mails reached the product-owner. Persona text alone didn't settle who gets what.
- **D232.**
  - **aw picks who gets it.** approved: `merge`. merged: `qa`. qa-passed: `accept`. changes-requested: the owner. qa-failed, rejected, blocked: `task.manage`. accepted: nobody. `Task.Movers` says whose move a state is, for the watcher's ⏰ (D51) and for this, so the two can't differ; `Task.Hears` is the rule, `project.route` applies it to a send.
  - **Whomever the sender names.** Other agents in to or cc don't get the mail, and the output says so: `sent … to devops (not to builder-1: aw mails approved only to whoever acts next)`. `<to>` can be left out for these kinds. It isn't refused, because an agent would only send it again. allow_from isn't asked: the sender didn't choose. review-request still goes where it is addressed.
  - **The human** gets every copy they are named on. Their own mail reaches all they name, and whoever acts next.
  - **Nobody to act:** the human, not the managers. Also when the owner has left the team. Never the sender: an orchestrator that blocks a task mails nobody. The move is recorded, and the sender keeps the sent copy.
  - **Merges by rules** (D174, D175). A remote builder's approved task with no merge holder mails nobody, since the watcher merges it. With no qa, `merged` tells the human that nothing is left to do, and the watcher's own qa-passed and accepted mail nobody. A failed check before merging goes to the owner, without the copy to the managers.
  - **`aw task list --changed`** is how the manager follows the rest: the tasks others changed since it last asked, each with what happened (`approved by reviewer; in-qa by devops`). A command and not a line in a digest: it costs no wake-up, and is as fresh as the moment it is run. Each agent and the human have their own memory (`.aw/state/task-seen/`), by number of events and not by time, so nothing is missed. A filter marks only what it showed.
  - The builtin personas, the protocol and the skill say the same. The orchestrator no longer sends `done` to the product-owner for a task that passed QA: qa's mail gets there by itself.
- **What it costs.** A builder isn't told of its approval, nor of notes in it: what they must act on is changes-requested. The manager isn't woken when a builder comes free. It sees it when something else wakes it; new tasks still remind it (⏰), and a dry board still asks for work (D205).
- **Existing projects** with their own copies of the personas keep the old text until they are edited. The routing holds for them anyway.
- **Tests:** TestHears, TestRoute (mail), TestRouteFullTeam (each kind, without an address and with extra to and cc), TestRouteNoHolder, TestRouteSenderActsNext, TestRouteHuman, TestRouteOnlyMoves, TestRouteRemoteBuilder, TestRouteLocalBuilderWithRules, TestTaskListChanged. TestMerge expects the merged mail at qa alone, and TestAutoMergeCheck checks who hears with no qa.
- **Mutants caught:** 14: review-request routed too, accepted or rejected to the wrong people, the managers in place of the human, mail back to its sender, the human's copies or own mail cut, the watcher's qa-passed sent to somebody, rules for a local owner or with a merge holder, an owner that is gone, `--changed` with one's own changes or with finished tasks the first time, mail with no address.

## Cycle 134: the merged mail waits for the push (D233, T-25)

- **Why.** qa was woken by merges that were only local. T-336 in pixme passed QA on the local merge, and the product-owner refused it because origin/main didn't have it (lesson L-7).
- **D233.**
  - **`[settings] merged_after_push`, off by default.** On, `aw merge` records the merge on the task (`unpushed`: the commit, who merged, whether by rules) and says how to push. The task stays `approved`. The `merged` mail, from whoever merged, and the move to in-qa follow once the integration branch's remote-tracking ref has the commit. That ref is the upstream, else the same branch on the only remote or on origin. git push moves it locally, so nothing asks the network.
  - **Who notices:** the watcher at the start of each pass, so the 📬 can go in the same pass, or the next `aw task`, `mail`, `merge`, `queue` or `review`. `aw status` doesn't: runtime hooks run it every turn.
  - **It shows as `merged, not pushed`** in `aw task show` (with the push command), `list`, `mine`, `--changed` and the TUI's `:tasks` and list. `--json` keeps `approved` and adds `unpushed`, so `--state approved` still finds it. A second `aw merge` says so and exits 0.
  - **Once per task.** The record is in the task's file, so it outlives the watcher. One process announces at a time, and the mail clears the record under the board's lock. The board refuses `merged` sent by hand before the push, except from the human.
  - **Undone before the push:** a merge that is off the branch, or that a standing `This reverts commit …` names, is forgotten, and the task is `approved` again. A revert that was reverted doesn't count. Where aw's rules would merge it straight back, the task is blocked and the human told.
  - **The build breaks before the push:** devops sends the task back and drops the merge with `git reset --keep <merge>^1`, then merges later tasks again. The persona and the merge reference said to revert it (found in review). Git takes reverted commits as merged, so after a fix on the same branch `aw merge` brought in the fix alone. That hole in `aw merge` is there without the setting too, and is T-32's.
  - **Checks and rules as before:** the record comes after `after_merge_check`, a failed one reverts and blocks as it did, and with no qa agent the watcher passes and accepts after the push.
  - **Blocked meanwhile:** the mail waits for the unblock. Sent back: the merge is forgotten.
  - **Turned off again,** the watcher announces what still waits. A merger who left the team: the watcher sends the mail.
- **Also:** `aw merge` re-applies a merge that was re-applied and reverted again. It said there was nothing to merge.
- **A refused merge that a person then merged** no longer stays in `aw decisions` while it waits for the push.
- **Not covered:** a revert whose message was rewritten isn't recognised. ⏰ still says that an approved task waits for devops, which is true but doesn't name the push: the reminders are T-27's.
- **Tests:** TestMergedWaitsForPush, TestPushNoticedByNextCommand, TestPushSeveralMerges, TestPushAfterRevertOrDrop, TestDropBrokenMerge, TestPushAfterRevertedRevert, TestPushRevertedOnRemote, TestMergeAfterRevertedReapply, TestMergedByHandBeforePush, TestPushWhileElsewhere, TestPushNoUpstream, TestMergedAfterPushOff, TestAutoMergeWaitsForPush, TestPushMergerGone (throwaway repos with a local bare remote), TestHold, TestUnpushedShown, TestMergedAfterPushSetting, TestCurrent.
- **Mutants caught:** 20, in when it is announced, by whom and how often, in what counts as undone, and in who looks.

## Cycle 135: progress on a task is a note, not mail (D234, T-26)

- **Why.** Agents sent about 2,300 copies of `status` mail in pixme, mostly to say something about a task that nobody had to act on (the human's request 0896767e24, item 3).
- **D234.**
  - **`aw task note T-n -m "…"`** puts a line on an open task. No mail, no wake. For its owner, its reviewer, the holders of task.manage, merge, qa and accept, and the human.
  - **It is a list of its own in the task's file** (`notes`), not events in `history`. A lot of code asks for the last event or `updated`: what a task waits for, ⏰ and stale tasks, grooming, cleanup, remote retries. None of it sees a note, so a builder that writes notes and doesn't move is still found, and a wait goes on.
  - **Where it shows:** whole and in its place in the history in `aw task show` and the TUI's describe. Cut to a line in `aw task list --changed`, where the manager follows the board, and in a NOTE column with the last one on `:tasks`, which goes first when the table is narrow.
  - **The text** may have several lines. Escapes and other control characters are taken out, as a terminal would obey them. An empty one is refused.
  - **`status` mail between agents about a task** is delivered, and its sender told that a note would do. Not when only the human gets it, when the task is finished, or when the sender may not write a note.
  - The protocol, the builder and orchestrator personas and the skill say it: progress is a note; a question, a request and status for the human are mail.
- **`aw task list --changed` after a first look with a filter** (T-24's review): the tasks the filter hid came with their whole history the next time, finished ones too. They have their first look then: where each open one stands. A task made since then is news as before.
- **Also:** the builder persona and tasks.md said that `aw task mine` shows where an accepted task is. It lists open tasks only: they name `aw task show T-n`.
- **Limits.** An aw from before this version that moves a task drops its notes, as it doesn't know the field: restart the watcher after updating. Projects with their own copies of the personas keep the old text until they are edited.
- **Tests:** TestNote, TestNoteText, TestNotePermissions, TestConcurrentNotes, TestSince, TestNotesNotShared, TestTaskNote, TestTaskNoteChanged, TestTaskListChangedFirstFiltered, TestStatusHint, TestNotesDontHideStale (the watcher, with and without notes), TestTasksNoteColumn.
- **Mutants caught:** 23, in who may write one, the clocks, the text, the order, what `--changed` has shown, the hint and the column.

## Cycle 136: fewer reminders, and only to someone who can act (D235, T-27)

- **Why.** The human asked for less mail per task (0896767e24); reminders were about 450 copies in pixme (lesson L-8). New tasks were reminded of while every builder was busy, each kind of reminder came on top of the last, and on 2026-12-28 a team without a qa agent got 15 "has been in-qa for 1h00m" within 7 seconds.
- **D235.**
  - **A builder is free** when it runs and has no task that is assigned, in progress, sent back or in review. Approved, blocked or in QA doesn't hold it. A remote builder has `max_loops` places.
  - **New tasks while every running builder has one** give no ⏰, no escalation and no mail. The hour of `task_stale` counts from when a builder freed up. With no builder running nothing is held back.
  - **When a builder frees up** and there are new tasks with no owner, the managers get one mail in that pass: who is free, the new tasks, and those that wait for another task with the state of that task. It goes out as urgent, since status mail doesn't wake anyone (D204). Waits for the human or a release aren't listed. The state file keeps how many places each builder had, so a restart neither repeats it nor misses a builder that freed up meanwhile. A watcher with no such state only learns who is free: the ⏰ covers those.
  - **Rolling reminders.** A message can have a topic (`X-Aw-Topic`, set by the watcher only). A new one retires the unread ones with the same sender and topic from that recipient's inbox. All reminders about a task share one, and so do the dry-board mails, the free-builder mails and the mail about tasks nobody can move. Flagged and answered mail stays.
  - **Replacing a file that may be being read.** The new message is delivered first, so there is always one. The old one is then renamed to `trash/`, from the name it was listed under. Reading is also one rename from that name, so exactly one wins: if the reader was first the name is gone, and the message stays as it is. If the watcher was first, the reader gets the newer message, also by the old ID (a 📬 may have named it). A reader that has opened the file keeps its content. Listing starts again when a file it saw has moved; before, that was an error.
  - **Tasks nobody can move** (`movers()` is empty) are one line in the human's summary: `Nobody on the team can move (15): T-6 in-qa (2h00m), …`. The summary is off by default outside auto mode; then it is one mail to the human for all of them, replaced while unread. A task that waits (`aw task wait`) is not reminded of, and not in that line: `aw groom` lists the old ones.
- **Still reported:** an assigned task that doesn't move, an agent that ignores its ⏰, a new task left for an hour with a free builder, blocked tasks, stuck agents.
- **What it costs.** A builder freed by a manager's own act (closing its task) is told to that manager too. An unread free-builder mail can be out of date by the time it is read.
- **Tests:** TestNoNewReminderWhileBuildersBusy, TestFreeBuilderSignal, TestTwoBuildersFree (one pass, one after the other, after a restart), TestFreeRemoteBuilder, TestRollingReminder (across kinds and a restart, read and unread), TestNobodysMove; TestTopicReplacesUnread, TestReadReplaced, TestReplaceRace (mail). TestStaleTasks, TestRefill and TestRefillEndsAndStartsOver expect the unread mail replaced.
- **Mutants caught:** 23: approved holding a builder or in review not, one place for a remote builder, nothing told apart from everybody busy, the hour counted from the update, a signal at the first look, told only once ever, not waking, not rolling, tasks that wait for the human listed, each kind of reminder without its topic, another sender's or flagged mail replaced, a read message as an error, no second try, no way from an old ID to the new message. Two of them only after tests were added.

## Cycle 137: a clean task costs 6 mail copies, none to the orchestrator (T-28)

- **Why.** The acceptance for the set that cuts mail per task (D232 to D235, the human's request 0896767e24): at most 8 copies for a task that passes everything the first time, and none to the orchestrator.
- **The run.** The real aw in a full team of shell personas: orchestrator, builder, reviewer, devops, qa, product-owner. Each agent reads its mail and does its part in its own pane, as its persona says, from assign to accepted. The watcher makes a pass after each step. Then every file in `.aw/mail/*/{cur,new}` is counted.
- **Result: 6 copies**, with `merged_after_push` on and off: `task` to the builder, `review-request` to the reviewer, `approved` to devops, `merged` to qa, `qa-passed` to the product-owner, and `accepted` to the human, whom the product-owner names when a feature is complete.
- **With changes requested once: 8**, on and off: `changes-requested` and a second `review-request`. Reported by `go test -v`, without a limit.
- **Not counted:** what a team sends of its own accord (questions, designs, status), and the watcher's mail that comes with time, such as stale tasks, a dry board or the daily summary. The run takes seconds.
- **Tests:** TestE2EMailPerTask, TestE2EMailPerTaskWithChanges. The first fails with the list of copies when the limit is 5, or when `approved` goes to the managers too.

## Cycle 138: a bug's fix leaves a regression test behind (D236, T-29)

- **Why.** 121 of pixme's 519 tasks are bugs that qa found after the merge (the human's request 01f16ec676). A fix with no test lets the same bug come back.
- **D236.**
  - **The rule,** the same in the builder, reviewer and qa personas and in tasks.md, review.md, qa.md and bugs.md: a task of type bug is delivered with a test that fails without the fix and passes with it, and the review-request names it. Without one the reviewer sends it back. The one exception is a bug that truly can't be tested, and the approval says why in one line. For a remote builder a line in the `checks` block that does the same counts. It isn't in persona/protocol.md: every agent carries that text, and only three roles need the rule.
  - **`aw task report --check "command"`** (repeatable) puts the failing test or command in the bug's text, as what has to pass once it is fixed. aw stored only the title and the text of `-m` before. It doesn't run the command. It is plain text and not a `checks` block: a remote Loop runs that block instead of its template's own checks, so one command from a report would have switched off the project's build and tests.
  - **A review-request for a bug whose branch changes no file that looks like a test** gets one line at its end, in the same mail. It compares with the integration branch, by path only. What was merged and reverted counts as the branch's (D239), a deleted test doesn't. The patterns cover the usual names in Go, Python, JavaScript, TypeScript, Ruby, the JVM and .NET languages, Swift, PHP, C, C++, Objective-C, shell and Gherkin, and are listed in review.md. Nothing here stops the send: no branch, or one that git can't read, means no line.
- **Also:** a tab in a note is a space in `aw task list --changed`, where it shifted the row (T-26's review).
- **Limits.** The line goes by names: it doesn't see a test inside a source file (Rust), nor that a changed test has nothing to do with the bug. The reviewer judges. Projects with their own copies of the personas keep the old text until they are edited.
- **Tests:** TestTestFile, TestReviewRequestForBug, TestReviewRequestForBugSends, TestReviewRequestForBugReverted, TestReviewRequestForBugOwnerLeft, TestTaskReportCheck, TestChangedNoteTab.
- **Mutants caught:** 15: tasks flagged, every remote builder let off, a local one for its checks block, an empty block counted, deleted tests, names that git quotes, the integration branch's own changes, reverted work, other kinds of mail, the case of a directory, markdown, a check with a line break or a comma, an empty one, the tab. Three of them only after tests were changed.

## Cycle 139: a plain list of the open tasks under :agents, and no timeline (D237, T-30)

- **Why.** The human found the timeline of Cycles 127 and 128 too complex: its marks and shades had to be learned, and it didn't say who has the next move. They chose this list on 2026-12-28; it overrules Q4 to Q7 and §2 of the spec, which now describes the list.
- **D237.**
  - **A line per open task:** icon, ID, title, a word for the state, who has the next move, the time in this state. The states, their groups and their words are in one place, `groupOf` in internal/ui/tasklist.go. The word is always there, so neither the icon nor the colour has to be known.
  - **Who** is the watcher's `movers`, worked out from the snapshot's personas, and the human where nobody on the team has the capability. In this team that is `merge`, `qa` and `accept`.
  - **A task that waits for something is under waiting,** whatever its state, and says for what. But what is stuck stays stuck, and what is in QA is only counted.
  - **A title and what a task waits for are made one line,** without escapes: agents write them, and a line break in one made the frame higher than the terminal.
  - **Rejected isn't stuck,** although the task said so: it is a finished state, nobody can move it on, and it would stay on the list for ever.
  - **The table comes first.** The list has the lines the table leaves but one, which a filter or a prompt is typed on, so nothing moves then. The strip took at least 3 lines, whatever the table needed. It shows on narrow terminals too; the strip needed 90 columns.
  - **Settings.** `[ui] task_list = auto|off` is new. The old ones still load: `timeline = "off"` turns the list off too unless `task_list` is set, `timeline_window` and the skin's `timeline.*`, `slice.*` and `loop.*` do nothing, and `default_view = "timeline"` is `:agents`. The list has the `status.*` colours, so a skin needs no new keys.
- **Removed:** the strip, `:timeline` and `:tl`, their keys (`J` `K` `[` `]` `+` `-` `W`), the renderer, and the resource fields only it used. enter and d on `:agents` are the table's alone.
- **Tests:** TestTaskStates (every state, with and without a wait), TestTaskListOrder, TestTaskListRoom (40 to 8 lines, with and without header and crumbs), TestTaskListWidths (24 to 200 columns), TestTaskListOneLine, TestTaskListEmpty, TestTaskListNoKeys, TestTaskListColours, TestTaskListGolden, TestSkinTimelineKeys, TestUIOptionsTaskList, and the settings in TestUISettings. Both `:agents` goldens have the list now.
- **Mutants caught:** 27, in the groups, who moves, the order, the counts, the room, the widths and the old settings.
- **Seen live** on this project's board at 60, 80 and 160 columns.

## Cycle 140: told when a waiting task can go on, and of a review with no reviewer (D238, T-31)

- **Why.** Two gaps from the review of T-27 (f641c738ff). The free-builder mail came only when a builder freed up, so a task waiting for T-n, with the builders free already, stood still after T-n was merged. And a task in review with no reviewer was only in the human's daily line, though a manager can give it one.
- **D238.**
  - **A wait is over** when every T-n in its text (`aw task wait --until`) is approved or further, or merged or further when the text has the word merged, whatever else it says. That goes for new and blocked tasks. A T-n that was closed or rejected, or that doesn't exist, won't come any more, so it holds nothing up; the mail gives each one's state, for the manager to judge. A text without a T-n, or that begins with the human, gives no mail. aw starts and assigns nothing.
  - **Once per wait**, also when T-n goes back to its builder and is approved again. A new `aw task wait` is a new wait. The state file keeps which were told. After the update to this version, waits that are over already are told once.
  - **One mail with T-27's.** It has the free-builder mail's topic, so an unread one is replaced. It always lists everything there is to set going at that moment, not only what is new, so replacing it loses nothing: `builder-1 is free: T-4 can go on, 1 new task to assign`. New tasks with no owner are listed only when a builder is free.
  - **In review with no reviewer** for `task_stale`: one mail to the managers with the command that sets a reviewer. With no manager it stays with the human, as in D235.
- **Limits.** The text isn't understood: "T-3 approved, T-4 merged" waits for both to be merged, and any T-n mentioned in passing counts.
- **Tests:** TestWaitOver (26 waits, each new and blocked, each with a watcher restart), TestWaitOverRolling, TestWaitOverThenFree, TestReviewWithoutReviewer. TestFreeBuilderSignal has the new subject.
- **Mutants caught:** 15: approved enough for merged, one of several enough, closed or missing tasks waited for, Merged with a capital, the human's waits, a task waiting for itself, told again after going back or never for a new wait, a restart, new tasks listed with nobody free, a freed builder with only such tasks, the reviewer mail missing, without a manager, or in the summary too. Two of them only after tests were added.

## Cycle 141: a reverted task that got a fix comes back whole (D239, T-32)

- **Why.** Found by the reviewer in T-25, from reading, and shown by a test on 91d89ab: merge, revert, sent back, a new commit, `aw merge`. Git counts the reverted commits as merged, so only the fix came in, with no conflict and no message, and qa was told that the task was merged. D190 re-applied only a branch with nothing new on it.
- **D239.**
  - **aw puts the reverted work back first,** then merges the new commits. All of it is one merge commit, `Merge T-n: …`, with the integration branch and the task's branch as its parents. So one revert takes all of it out, `after_merge_check` judges and reverts all of it, and the release notes count one merge.
  - **The message names each revert it undoes,** in git's words (`This reverts commit …`), as D233 reads them. A second revert therefore needs only the newest one undone. The re-apply of D190 goes the same way and says so too.
  - **What counts as out:** a merge or re-apply of the task whose revert stands, on the integration branch and on the task's branch together, and whose work the branch still has. A revert reverted by hand, on either, leaves nothing to put back. Nor does work put back by hand without git's message. A later merge of a branch made anew replaces the old work.
  - **Done in a worktree of aw's own** (`.aw/state/merge/T-n.tree`, removed afterwards). The main checkout only moves on to the finished commit, so a conflict, or an untracked file in the way, leaves it as it was. A merge with nothing to put back runs in the main checkout as before.
  - **A conflict** goes back to the owner as before, with the `git merge` and `git revert` that put the work back on their branch. That goes for a conflicting re-apply too, which was only an error.
  - **By rules:** the check before merging runs on the whole of it, and `protect` covers the files that are put back, also in a re-apply. A file that was moved counts under both names, in the branch's own diff too: git named only one, so a move into a protected path (put back) or out of one (on the branch) went past it.
  - **A revert the builder made on the branch** isn't undone, also after it was merged: there the builder took the work out.
- **The devops persona and the merge reference** still say to drop an unpushed merge, now for the history's sake, and that `aw merge` puts reverted work back.
- **My choice, open to the reviewer:** a branch that took the revert in with main gets the work back as well. Its own checkout doesn't have it, but nothing in the diff the reviewer sees says so. Who wants the old work gone makes the branch anew.
- **Limits.** Only reverts of the task's merge are seen, not reverts of its single commits. Work of a reverted task inside another task's branch isn't put back by merging that other task. The release notes count a revert of a revert that was made on a branch as a merge of its own: after a conflict solved that way, a task that is merged and then reverted once more is still listed.
- **Tests:** TestMergeFixAfterRevert (the regression test; three rounds and a re-apply), TestMergeFixPushed, TestMergeFixNothingToPutBack, TestMergeFixAfterTakingMainIn, TestMergeFixAfterPlainMerge, TestMergeFixConflict, TestMergeFixOldMessages, TestMergeNothingNewPutBackByHand, TestMergeFixFileInTheWay, TestAutoMergeFixAfterRevert, TestAutoMergeFixProtected, TestAutoMergeFixProtectedRename, TestMergeBackedOutOnBranch, and three cases in TestNotes.
- **Mutants caught:** 14: renames followed in either diff, the builder's own reverts undone before or after they were merged, nothing put back, work the branch doesn't have, replaced work, older reverts undone again, the reverts not named, old and rewritten messages not read, protected paths, the trial merge, an empty re-apply. Two of them only after tests were added.

## Cycle 142: a running git checkout isn't reported as an edit (D240, T-33)

- **Why.** The watcher told the orchestrator that the reviewer had changed six files of T-32 (3c799d7c0d), and nineteen of T-5 the day before (469dcf4186). Both mails have the second of a `git checkout` in the reviewer's reflog, and the worktree was clean. git writes the files first and moves HEAD last, so `git status` shows those written so far as changed. The regression test does it with a checkout that is stopped between files.
- **D240.** An agent's files outside its writes count once two passes in a row find the same list. A checkout that gets on changes the list from one pass to the next; an edit stays. The last list is in the watcher's state, so a restart in between loses nothing. It goes the other way too: files that are gone for one look only aren't forgotten, and aren't mailed again when they are back (D18).
- **What it costs.** An edit is reported one pass later (2s), or once the list has stood still for a pass.
- **Limits.** A checkout that gets no further than about one file between two passes, on a stalled disk or in one huge file, looks like an edit and is still reported. `aw check` looks once, so it can still show a checkout that is running.
- **Tests:** TestCheckoutIsNoWrite (the regression test: a real checkout, stopped at each file, with no edit, one from before it and one right after), TestWriteViolationsLooksInARow, TestWriteViolationsReportedOnce (two looks, a restart in between, gone for one look).
- **Mutants caught:** 5: one look enough, the looks not in a row, the last list never renewed or not saved, reported files forgotten too early. One of them only after a test was added.

## Cycle 143: TestTUIBackendRemote waits for the Loops (D241, T-34)

- **Why.** It failed once in a full `make test` (24de48cf25): the remote agent's status was `…`, not `idle`. Since D228 a Load only starts kubectl and shows `…` until the first list is in. The test did one Load, so it passed only when the fake kubectl answered before Load's other reads were done. With a stub that takes a second it fails every time.
- **D241.** Only the test was wrong. A test that checks what comes from the Loops uses `load`, which waits for the list under way and loads again, as the TUI does. The TUI doesn't keep the `…`: TestLoopsStage and TestTUIBackendLoopsDontBlock cover that already.
- **Others with the same assumption:** none found. With every list of Loops in the backend delayed by 2s, all of internal/cli passes except this test.

## Cycle 144: make test has a time limit of its own (D242, T-35)

- **Why.** go test stops a package after 10 minutes when nothing else is said. With -race, internal/cli took 500 s once on the loaded team machine, so a slow moment would have turned a good run red.
- **D242.** Every Makefile target that runs go test, and scripts/mutate.sh, says `-timeout 20m`. That is per package, and 2.4 times the slowest run seen. A test that hangs is still found, after 20 minutes. `make test TEST_TIMEOUT=40m` changes it. There is no CI in the repo that runs go test.
- **Where the time goes** (go test -json and a CPU profile, 350 s): 224 tests, one after the other. The ten slowest are 140 s, half of the tests make up 95%. The CPU was busy for 40% of it. The rest is waiting: for git, the disk and other programs on the machine. The same test took 30 s in one run and 9 s in the next. There is no fixed sleep worth cutting.
- **Cheaper:** the cases of six table tests run in parallel, each in a project of its own: TestRouteFullTeam, TestMailPurgeCriteria, TestPushAfterRevertOrDrop, TestReviewRequestForBug, TestMergeFixNothingToPutBack, TestMergeFixConflict. No other test runs meanwhile, and nothing they check has changed. Tests that set `checkGrace`, which the whole package shares, stay as they were.
- **Measured** in turns, four times, at load 25 to 44 on 16 cores: those six took 44 to 80 s one after the other and 16 to 35 s in parallel. The whole package: 350 s before (load 26 to 28) and 305 s after (load 53 to 32).
- **Left for later:** each command a test runs parses all personas, the built-in ones too, which is about 30% of the CPU time. Running whole tests in parallel needs `checkGrace` and `checkTimeout` to be the project's and not the package's.

## Cycle 145: whole tests of internal/cli run in parallel (D243, T-36)

- **Why.** Most of the package's time is waiting (Cycle 144), but its tests ran one after the other: `checkGrace` and `checkTimeout` were variables of the package, and some tests set them.
- **D243.** Both limits are fields of the project now. `loadHome` sets the defaults, 30 minutes and 2 seconds as before, and only tests change them. aw behaves as it did, and aw.toml has no new setting.
- **In parallel:** 218 of the 225 tests. None of them changes an environment variable, the working directory or a variable of the package, and those that need a project have their own. **One after the other,** with the reason above each test:
  - TestTUICommand, TestTUIColorProfile, TestTUISkinAndUI and TestTUIUsageSaved: `aw tui` sets the skin and the colours, which the package shares.
  - TestTUIBackendLoopsTimeout and TestExecRunner: they write a script and run it. A test that forks at that moment can still have it open for writing, and then it doesn't run (ETXTBSY).
  - TestAutoMergeBeforeCheck: it sets environment variables for the check to read.
- **A longer grace in four tests** (TestAutoMergeCheck, TestAutoMergeAfterRevert, TestAutoMergeWaitsForPush, TestAutoMergeFixAfterRevert): they expect the check's result on the same tick, and 2 seconds can be too short for that on a loaded machine. They give the check a minute. It is a limit, not a wait: a check that is done goes on at once.
- **Measured** with -race on 16 cores, load in brackets: 362 s before (36 to 59); 160 s (59 to 76), 164 s (76 to 67), 143 s (67 to 61) after. All three green.
- **Test:** TestCheckLimitsPerProject: the defaults, and one project's limit doesn't stop another's check.

## Cycle 146: b on a blocked task shows why it is blocked and the ways on (D244, T-38)

- **Why.** The human asked for it: `b` unblocked a blocked task at once, without a word on why it was blocked, where it went or what else could be done. The task's own page had no such key.
- **D244. This changes D37's unblock without a question.** `b` on a blocked task opens a dialog, in `:tasks` and on the task's page. Unblock is the first option and the selected one, so `b` and then enter is the old unblock. The others are answer and unblock, give to someone else, say what it waits for, and close. `b` on any other task in `:tasks` still asks for a reason and blocks.
  - **The reason is the blocked mail's text** where a mail blocked the task. The history has only its subject, and for a remote agent's task that is the title. Looking marks no mail as read.
  - **Where unblock goes** comes from `Task.UnblocksTo`, which `Unblock` uses too (D188). What aw does next with a remote task is `Dispatcher.AfterUnblock`, beside the rules it repeats. Its test runs the dispatcher on the same Loops and compares. When the Loops aren't known, or a Loop runs and may be stuck, it says nothing.
  - **A task that changed since the dialog opened is left alone.** Amend, assign and close work on a task that isn't blocked too, so the board checks first that the task is still blocked with the same history, under the same lock (`Board.If`). A progress note is no change.
  - **An answer is two steps,** the amendment and its mail, then the unblock, which has to be the last event (D122, D130, D186). If the first fails the task stays blocked. If somebody gets in between, it stays as they left it, and the message says that the answer was added.
  - **Giving it away leaves it blocked.** That is what `aw task assign` does with a blocked task; the state table is as it was.
- **Room.** The reason gives way first and scrolls with pgup and pgdn, then the empty line, the ends of long options and the wait. All options and the keys show down to 16 lines.
- **Also:** the task's page is read again when the task changes. Before, it went on showing the old state.
- **Limits.** The mail is found by sender, subject and time (a minute), in the newest `mail_list_cap` mails of each mailbox. Without it the history's reason shows.
- **Tests:** TestBlockedDialog (goldens at 80 and 160 columns), TestBlockedDialogSays, TestBlockedDialogLongReason (60 to 160 columns, 16 to 40 lines), TestBlockedDialogLowWait, TestBlockedDialogOptions, TestBlockedDialogOnPage, TestTUIFromBlocked, TestTUIFromBlockedChanged, TestTUIAnswerFails, TestTUIFromBlockedBugs, TestTUIBlockReason, TestTUIAfterUnblock, TestAfterUnblock, TestAfterUnblockRounds, TestAfterUnblockReview, TestUnblocksTo, TestBlockedBy, TestIf.
- **Mutants caught:** 25, in the checks for a changed task, where unblock goes, the rounds, which mail is the reason, the room and the scrolling, and the page's keys. Nine only after tests were added or the mutant was made to compile.
- **Seen live** in a scratch project at 80 and 160 columns: a reason of several paragraphs, an answer from the task's page, and a second TUI whose dialog was older than that answer, which changed nothing.

## Cycle 147: aw usage shows cold starts (D245, T-39)

- **Why.** A provider drops a cached prompt after a time without use, and the next turn writes it again at a higher price. The human asked for a cache warmer; this is the measure for before and after it.
- **D245.**
  - **The lifetime comes from the transcript,** per turn: Claude Code says how much it wrote for 1 hour and for 5 minutes, pi only how much for 1 hour. Nothing said is `unknown`, never a default. A turn with some of each counts as the longer. A turn that wrote nothing keeps the lifetime of the one before it, if the model is the same.
  - **A rebuild** is a turn that found less than half of what the turn before it had in the cache, and for which less than half of its own prompt came from the cache. The start of the prompt is often still there, as other sessions share it (about 11k tokens here).
  - **A cold start** is a rebuild that came later than the lifetime after the turn before it, and wrote at least half of the earlier context again. Any other rebuild has the cause `compaction` (the transcript records it), `model` (switched), or `unknown`: too early, a lifetime that isn't known, or a much smaller context with no compaction recorded. Compaction and a switched model come first, also after the lifetime: the context would have been written again anyway.
  - **Written again** are the tokens that were cached and had to be written once more, not what was new in that turn.
  - **Turns that don't count:** Claude Code's `<synthetic>` messages, which no model wrote and which are most of the messages in some transcripts, and sub-agents' turns in the same file. The first turn of a session has nothing to compare with.
  - **Shown** in a second table of `aw usage`, by agent, as the first one is nearly 80 columns wide already. `--json` has `cache_lifetimes`, `cold_starts` (null when no lifetime is known), `cold_tokens` and `rebuilds` with every `--by`. A cold start counts in the period of its own turn.
  - `usage-offsets.json` has a new version, so the TUI reads the transcripts once in full after the update.
- **Limits.** The time is that of the first line of each reply, not of the request, so a cold start within a minute or so of the lifetime can come out as `unknown`. The TUI doesn't show any of this.
- **Tests:** TestColdStarts (24 transcripts), TestColdStartsPerSession, TestPiCacheLife, TestColdStartsAfterRestore (stopped after every line), TestSumCache, TestUsageColdStarts.
- **Mutants caught:** 22, three of them only after tests were added.

## Cycle 148: TestHealthCommand on a full disk (D246, T-42)

- **Why.** The test ran `aw health` with the default `disk_min` (5GB) against the real disk, so `make test` was red on any branch while the temp dir had less than that free.
- **D246.** Only the test was wrong. It sets `disk_min = "1B"`, so the free space is still read and shown, but doesn't decide the result. The levels themselves are tested in TestChecks with a free space of its own, and the default in internal/config. No other test runs the health checks on the real disk.

## Cycle 149: a terminal in the TUI (D247, T-41)

- **Why.** The human asked for it: a shell in the window of `aw tui`, and ctrl-q or exit to come back.
- **D247.** `!`, `:terminal` and `:sh` open the human's shell in place of the TUI, from every view. While something is typed or asked, `!` is a character like any other. It works as attach does: ctrl-q comes back and the shell goes on; exit or ctrl-d ends it, and the next `!` starts another. The TUI loads again after both.
  - **The session is `terminal`** on the project's own server. Agents' sessions start with `aw-`, so no agent can have its name, and what lists agents (aw who, :agents, the watcher, aw down's list) doesn't see it. aw cleanup doesn't touch sessions at all.
  - **The human's shell.** It runs `$SHELL` in the project's root, or bash or sh when that isn't set. A `$SHELL` that isn't there is an error, not a reason to open another. The variables aw gives agents (`agent.EnvKeys`) are taken out: a server started from an agent's session passes them on to everything in it. They are taken out of the session too, for windows the human opens in it with tmux's own keys.
  - **The status line** says `C-q: back to aw`. It is turned on for this session, and the shell's pane isn't kept when it ends, whatever ~/.tmux.conf says.
  - **aw down** closes it, unless something runs in it, in the background too. Then it stays, and aw down names what runs and how to close it. The human's work isn't aw's to end. Every window and pane of the session counts, not only the one shown (found by the reviewer). A process under the shell counts, so a shell with helpers of its own (some zsh prompts) is left open too.
  - **AW_TERMINAL** is set in it, to the server's name. `aw tui` started in there won't open the terminal in itself, and `aw doctor` doesn't take a lost server with only this shell for a lost team, which --fix would stop.
- **Limits.** The rest of the environment is the tmux server's, not that of `aw tui`: after a server start from an agent's session, that includes what its harness set. ctrl-q never reaches a program in the shell. aw down doesn't see a job whose parent has ended, as after `(make &)`: it closes the terminal, and the job goes on. More windows run tmux's default shell, not `$SHELL`. In `aw tui` run inside the terminal, ctrl-q from an attached agent leaves the terminal, not the agent.
- **Tests:** TestTerminalKey (every view, a pane, the help), TestTerminalCommand, TestTerminalHelp, TestTerminalError, TestTerminalKeyWhileTyping, TestTUITerminal, TestTUITerminalErrors, TestTerminalIsNoAgent, TestDownTerminal, TestDoctorTerminal, TestEnvKeys, and with real tmux TestE2ETUITerminal: a server with an agent's environment and an unhelpful ~/.tmux.conf.
- **Mutants caught:** 12: agents' variables left in, SHELL not set, ended panes kept, no status line, no exec, the name of an agent's session, any process taken for one in the shell, the doctor's two checks, the terminal as a default view, only the active pane looked at, agents' variables in a second window. One only after the test was changed.

## Cycle 150: an idle TUI uses little CPU (D248, T-44)

- **Why.** An open `aw tui` on coxswain used 90 to 94% of a core all the time. main did it too: 74.4% over 5 minutes on a copy of that project, plus 23.6% in the tmux processes it started.
- **The cause,** from a CPU profile: each second all 69,562 turns were copied, sorted, attributed to wakes and tasks (31%) and put in buckets for the rates (12%), and the garbage of that collected (22%). The task files and `typed.jsonl` were parsed twice and the mailboxes listed twice per refresh, and tmux was started about 17 times.
- **D248.** The TUI still refreshes each second, but does again only what has changed.
  - **Files:** `fsutil.Stamp` says whether a file or directory is as it was: same time, size and inode, and older than 2 seconds when it was read, since two changes can fall in one tick of the file system's clock. `fsutil.Cache`, `mail.Lister` and `task.Lister` read again only what isn't. This holds for mailboxes, tasks, wakes, session records, plan directories and Claude Code's project directories.
  - **Turns:** `Reader.Attributed` keeps the turns before the first one that changed and builds the next slice in the one before the last. With nothing new it returns the same slice. Callers mustn't change the turns, or keep them past the second call after.
  - **tmux** is asked once per refresh, and every agent's state comes from that answer.
  - **Drawing:** a tick and turns that are the same don't draw again; the load between them does. Today's sums are kept until there are new turns or a new day.
  - `usage-offsets.json` is written after 8 MB of new transcript instead of 1 MB. After a crash that much is read again; a normal exit still saves.
- **Result,** old and new at the same time for 5 minutes on that copy, while its agents wrote transcripts: 74.4% → 6.8% of a core in the TUI, 23.6% → 5.6% in its child processes. Both screens showed the same.
- **Limits.** What is left in the child processes is mostly one `tmux list-sessions` a second. The first read after a start costs what it did. A file changed without a new time, size or inode isn't noticed.
- **Found in review:** turns restored from `usage-offsets.json` weren't marked as new, so after a restart an idle agent's turns could vanish when an older turn of another agent changed. The random test never restarted the reader; now it does.
- **Tests:** TestTUIRefreshWork (the guard: a refresh with nothing new asks tmux once and reads nothing again, and what is new shows in the next one), TestAttributedAsAfresh (random changes and restarts against a fresh reader), TestAttributedAfterRestore, TestAttributedWork, BenchmarkAttributed, TestRedraw, TestLister in mail and task, TestScanSeesChanges, TestSourcesAppear, TestStamp, TestRates.

## Cycle 151: the cache warmer, for Claude Code (D249, T-40)

- **Why.** The human asked for it: a provider drops a prompt from its cache some time after its last use, and an idle agent's next turn then pays for its whole context again. A small request in time keeps it. This is part 1: the settings, the watcher's rules and Claude Code. T-46 has pi, local endpoints and cold starts by a lifetime from aw.toml.
- **D249.** `[cache_warmer]`, off by default. An endpoint's table wins over the project's, and an agent's over both. `cache_life` on an endpoint or agent wins over the lifetime in the transcript.
  - **When:** the agent is idle, its context is between `min_context` and `max_context`, it has open work in the team, and less than `margin` of the lifetime is left. Not when it is over: that would only pay for the context. One heartbeat for each turn, so a lost one isn't sent again and again.
  - **The lifetime counts from the request,** by the provider's documentation. The transcript has the time of the answer, so the time of the line before it is used (`Turn.Began`).
  - **Defaults go by the lifetime.** Margin: a twelfth of it, 1 to 5 minutes, at most half. In a row: 3 from an hour up, else 10. A pass of the watcher took 3 to 5 s at load 58 to 81 (12 passes), so a minute is enough.
  - **Claude Code's idle compaction** (on by default, 1-hour lifetime, from 200,000 tokens, after about an hour; code.claude.com/docs/en/settings-reference, read 2026-12-29) would be kept from happening. So without `max_context` those agents get none. It goes by the cache Claude Code has, by the transcript, and not by a `cache_life` set over it. Its settings aren't read: they come from several files, and a wrong answer would cost more than one line in aw.toml.
  - **It isn't work.** The hooks report busy and idle for it as for any turn. The watcher puts the idle clock back to where it was. When the turns show that the agent used a tool or went on, it was work, and the clock starts anew. With a hand-off asked for, no report is taken for a heartbeat's.
  - **In the usage** it is the wake `heartbeat`, for one turn and no task. What the agent does by itself after that belongs to the wake before. The lessons digest, "last wake" in the TUI the ACTIVITY meter and `burn_alert` leave heartbeats out.
  - **The runtime says how** (`Adapter.Warming`): the line, how to see that something is typed, and where it compacts by itself. Claude Code shows a suggestion in an empty input line; it is dim, and doesn't count as typed. pi and shell say why they can't.
  - **When it is on and can't work,** the human gets one mail that says why.
- **Measured** on test sessions with a 5-minute lifetime. `claude -p`, 19.6k tokens: with a heartbeat after 4 minutes (19,576 read, 36 written) the turn at 8 minutes wrote 26; without one, 16,789. A test team with this code: two heartbeats, 4 minutes after the request before; 40,639 and 40,744 read, 105 and 64 written, 4 out each; then none, by `max_beats = 2`.
- **Seen on that team:** a 📬 whose Enter was lost stood in the input line, and no heartbeat was typed over it. That a lost Enter isn't noticed for a 📬 is as before (only a session's first line is checked, D141).
- **With T-44's turns** (D248), of which only those from the first change on are attributed again: whether a heartbeat has its answer is looked up in the turns before those, a compaction marks the turn it changes, and `usage.Rates` leaves heartbeats out like `Rate`. TestAttributedAsAfresh has heartbeats and compactions too, and TestAttributedHeartbeat shows both by hand.
- **Limits.** Mail that comes while a heartbeat is being answered waits for it, about two seconds. What an agent's table says is checked by itself when aw.toml is read; together with the endpoint's and the project's only by the watcher. `usage-offsets.json` has a new version, so the TUI reads the transcripts once in full.
- **Tests:** TestCacheWarmer* and TestClusterRefusesCacheKeys (config), TestHeartbeatOwnsOneTurn and TestLastTurn (usage), TestClaudeCodeWarming, TestClaudeCodeDraft and TestOthersSayTheyCantWarm (runtime), and in internal/watch/warm_test.go each condition, the cap, 5 minutes and 1 hour, mail and reminders first, the clocks, work on a heartbeat, a lost one before a hand-off, and the mail to the human.
- **Mutants caught:** 22, five of them only after tests were added.

## Cycle 152: a hand-off written just before the request counts (D250, T-45)

- **Why.** qa wrote its hand-off and went idle 1.3 seconds before the watcher asked for one. It answered that nothing had changed, and the watcher went on waiting, since only notes changed after the request counted. The agent got no nudges, and there would have been no restart until its notes changed.
- **D250.** Notes written before the request count when all of this holds. It is the same for a full context (D131), a harness switch (D136, D137) and a failed compaction (D206).
  - **They are at most 5 minutes older than the request.** The watcher asks at the first idle pass after the turn that filled the context, so a hand-off which that turn wrote is seconds old, or a few minutes when it did something more after it. Older notes may lack the latest work.
  - **This session wrote them:** they changed after the watcher first saw it.
  - **The agent has finished a turn since:** it is idle by another report than the one the request was typed on. The end of the turn before, which can come during the pass that asks, is no answer. When a busy agent is asked (`nudge = "always"`), its next idle report may be of the turn it was in, so then only notes changed after the request count, as before.
  - **The request says so too:** "Already there? Check it's current, and add the time." A typed line is cut at 300 characters, and with a long path or harness name a request lost its end, "Then stop". So each request now has first where to write, to stop, and what aw does then. Only what to put in can be cut.
  - **With the cache warmer** (D249): when the answer to a heartbeat is still to come as the hand-off is asked for, that answer is none to the request. Then only notes changed after the request count.
- **Limits.** The watcher doesn't read the notes. Any change to them in those 5 minutes counts as the hand-off, as any change after the request always has.
- **Tests:** TestHandoffWrittenBefore (each of the three: just before, at the limit, past it, from an earlier session, and no turn yet), TestHandoffWrittenByLastSession, TestHandoffOldTurnIsNoAnswer, TestHandoffAskedWhileBusy, TestHeartbeatIsNoHandoffAnswer, TestHandoffRequestsKeepTheirEnd. In TestContextHandoff, TestCompactFailedHandoff and TestSwitchHandoff the old notes were 0 to 2 minutes old at the request, which now counts. The clock moves on after them; what the tests check is unchanged.
- **Mutants caught:** 11.

## Cycle 153: a typed line whose Enter is lost is sent (D251, T-47)

- **Why.** A 📬 stood in an agent's input for 5 minutes, typed but not sent, and the mail counted as told. Only a session's first line was looked at again (D141).
- **The cause,** as far as found: Claude Code drops an Enter for a moment after it has reported the end of a turn. Three throwaway sessions (Claude Code 2.1.358, haiku) at a load of 90 to 130 got 21 lines typed as aw types them, 150 ms before the Enter. 6 kept the text and lost the Enter, all of them among the 11 typed within 0.3 s of the Stop hook; none of the 7 typed 1 to 8 s after it did, nor the 3 first lines. A later Enter sent each of them. The one that started this was typed 8 s after the end of the turn, by the watcher's log, so the moment can be longer than seen here. It isn't the 150 ms: with the harness stopped (SIGSTOP) while the line and its Enter came, Claude Code and pi 1.12.0 both took it. A lost Enter was not seen on pi. What happens inside Claude Code was not looked at.
- **D251.** Every line the watcher types is looked at until the harness has taken it: 👋, 🔁, 📬, ⏰, 🧠, 🔀 and 💓.
  - **Taken** is what D141 said: a hook report other than the idle one the line was typed on. That report is now read right before typing, since a turn can end during the pass, which is when Enters are lost. For a line typed into a busy agent (`nudge = "always"`) the end of that turn says nothing, so there only the input counts.
  - **Enter only for the line alone.** D141 looked for the line's first 24 characters anywhere on the screen. Now the runtime finds the input line (`Adapter.Input`), and all of its text, white space aside, must be the line. With a person's text before or after it, Enter is never pressed. The heartbeat's check for an empty input line uses the same; `Warming.Draft` is gone. A shell's prompt isn't known, so a line there gets no second Enter.
  - **Three tries,** 10 s apart, as before. Then the managers get one mail (the human, when it is the manager's own line), which says what to do. It is urgent, so it wakes an idle manager: status mail alone doesn't, and the stuck agent hears of nothing until someone acts (found by the reviewer). Other text in the input counts as a try too, unless a person is attached.
  - **Nothing else is typed while the line stands there.** A second line would end up behind it, and its Enter would send both, with a person's text if there is any. This holds after the mail as well, until the input changes or the harness reports. It holds for the first 10 s too when the line isn't there and no report has come, as a slow harness may not have drawn it yet.
  - **In the usage** an Enter is no wake of its own any more: the turn is that of the line it sent. "Last wake" in the TUI leaves it out too.
- **Limits.** Mail still counts as told once typed. If someone clears the line from the input, there is no second 📬 for that mail; the next ⏰ or 📬 doesn't count it either. aw can't tell that from a harness whose hooks report late, and typing again then would repeat it every few seconds. Between the look and the Enter there are some milliseconds in which a person could type. Prompts sent with `aw prompt` or from the TUI aren't looked at.
- **Tests:** TestLostEnter (each kind of line, on Claude Code and pi), TestLineTakenGetsNoEnter, TestLostEnterGivesUp (with a watcher restart), TestLostEnterOfTheManager, TestNoEnterOnAPersonsText, TestPersonAtTheLine, TestLostEnterAsATurnEnds, TestLostEnterWhileBusy, TestWholeTurnBetweenPasses, TestLineNotInTheInput, TestNothingTypedBeforeTheLineIsDrawn, TestStuckLineWakesTheManager, TestClaudeCodeInput, TestPiInput, TestShellHasNoInputLine, TestEnterIsNoWake. They replace TestFirstLineEnterAgain and TestClaudeCodeDraft, whose cases are all in them.
- **Mutants caught:** 29, four of them only after tests were added.

## Cycle 154: the cache warmer for pi and local endpoints (D252, T-46)

- **Why.** The human wants the cache warmer for any harness and provider, not only Claude. This is part 2 of T-40 (D249).
- **D252.** pi agents get heartbeats too, by a `cache_life` in aw.toml for the provider or agent. Conditions and defaults are part 1's.
  - **pi's input line** stands between the last two rules on the screen, with a cursor that pi draws itself (1.12.0). Text between them, or a rule that says `↑ 3 more`, is typed text; so is a selector, which takes the same place. Two rules without the cursor are no input line. This is `Input` of pi (D251), so it holds for a lost Enter too: with lines scrolled away none is pressed. pi compacts by size only (its docs/compaction.md, read 2026-12-29), so there is no upper limit by default.
  - **The set lifetime has its own field** (`Turn.CacheSet`) and wins over the transcript's (`CacheLife`), the agent's over the endpoint's. The transcript's is kept, as Claude Code's idle compaction goes by the real one. pi names the provider in each turn, so turns from before a switch go by their own provider. When a set lifetime changes, the transcripts are read again: whether a turn was cold depends on the one before it.
  - **Cold starts without reported writes.** OpenAI-style endpoints report only what was read. Once an endpoint has reported reads in a transcript, and never a write, the whole prompt counts as cached: a turn that then reads less than half of it is a rebuild. An endpoint that reports neither shows none, rather than every turn as cold.
  - **pi's own warmer** (`cacheWarming`, on by default, up to 30 minutes idle, only for models whose lifetime pi knows) leaves `cache_warm` lines in the transcript. The lifetime counts from the last of them (`Turn.Warmed`), so aw's heartbeats don't pay for the same stretch and begin where pi's stop.
  - **A local endpoint without `cache_life`** gets none. The one mail about it says that this is mostly right for a local server.
- **How servers drop their caches,** read 2026-12-29. vLLM (docs.vllm.ai/en/latest/design/prefix_caching): no time limit, least recently used first, when a new request needs the room. llama.cpp (tools/server/README.md on master): idle slots go to a RAM cache of limited size; by time only with `--sleep-idle-seconds`, off by default. OpenAI (developers.openai.com/api/docs/guides/prompt-caching): GPT-5.6 and later 30 minutes from the last use, or 12 hours if asked for; earlier models 5 to 10 minutes. DeepSeek (api-docs.deepseek.com/guides/kv_cache): "usually within a few hours to a few days".
- **Measured** with a real pi agent on qwen4-5060, a local endpoint that reports cached tokens, with `cache_life = "90s"` and `margin = "60s"`: two heartbeats, typed 34 s after the last request and 34 s after the first one's. 8,365 tokens read from the cache, 694 new and 39 out; then 9,097, 49 and 59. `aw usage --by wake` shows them as `heartbeat`. That server keeps a prompt without them too, so this shows that heartbeats work through pi, not that they save anything there. No pi heartbeat was sent to a hosted provider: the one in pi's auth.json here, github-copilot, runs on the human's subscription.
- **Found in that run:** a heartbeat went out 5 seconds behind a ⏰. pi reports busy only when its extensions have let a line through, which took about 25 seconds there, so the agent still looked idle. Now there is no heartbeat after mail or a reminder until a turn has come (`agentState.Woken`). It holds for every harness.
- **Limits.** A line typed with `aw prompt` isn't looked at for that. The tokens of pi's own cache warming aren't in `aw usage`, as before. A session's first cold start isn't seen on an endpoint that reports no writes and hadn't reported a read yet. An extension of pi's can hold a typed line back before its request goes out: 24 to 30 seconds in the measurement, so a margin of half a minute or less is risky there. `usage-offsets.json` has a new version, so the TUI reads the transcripts once in full.
- **Tests:** TestPiWarming, TestPiInput, TestShellSaysItCantWarm (runtime); TestSetLives, TestSetLivesChange, TestColdStartsWithoutWrites, TestCacheUsed, more in TestSumCache and TestAttributedAsAfresh (usage); TestCacheLives (config); TestPiHeartbeat (hosted, another provider's own lifetime, local), TestNoPiHeartbeat (a full endpoint, typed text, off, pi's own warming), TestPiWithoutLifetime, more in TestReminderGoesBeforeTheHeartbeat, TestHeartbeatAfterALostEnter (watch); TestUsagePiCache (cli).
- **Mutants caught:** 28, one of them only after a test was changed.

## Cycle 155: one reminder for all tasks that haven't moved (D253, T-50)

- **Why.** On 2026-12-29 the watcher sent one recipient 13 mails at once, for 13 tasks in QA. Reminders rolled per recipient and task (D235), not across tasks.
- **D253.** Tasks that reach `task_stale` in the same pass are one mail per recipient: the subject has the count and the states, the body a line per task with its title, state, age and whose move it is. One due task gives the mail it always gave.
  - **When the set changes.** Only a newly due task sends a mail. It replaces the recipient's unread one and takes over the tasks in that which still haven't moved; one that moved on, was blocked or closed, or is another recipient's now is left out. So no task is dropped, and none is in two unread ones. When a task only leaves, nothing is sent, and the unread mail still lists it until the next one.
  - **What was read, flagged or answered** stays, and its tasks aren't said again. Each recipient's mail goes by what that one has read.
  - **How.** `X-Aw-Topic` can hold several topics, with spaces between them; a mail replaces the sender's unread ones that share one with it. A combined mail has `stale` and `task:T-n` for each task.
  - **Other reminders about one task** (an escalation, a review with no reviewer) replace an unread mail that lists it, by D235. The other tasks in that are first said again in a mail of their own.
  - **Not more often.** What was reported is kept per task in `watcher.json`, as before, so a restart sends nothing again. What is unread is read from the mailbox.
- **Tests:** TestStaleTasksInOneMail (13 tasks, a restart), TestOneStaleTaskAsBefore, TestStaleTasksPerRecipient, TestStaleTasksRoll (each case also over a restart), TestStaleTasksRollPerManager, TestBlockedTaskLeavesTheHumansMail, TestOtherReminderLeavesTheRest, TestOtherReminderLeavesTheMail (watch); TestSeveralTopics (mail). TestRollingReminder now expects its two tasks in one first mail.
- **Mutants caught:** 14, three of them only after tests were added. Two more showed conditions that did nothing, which are gone.

## Cycle 156: the personas name only commands that exist (D254, T-51)

- **Why.** The orchestrator's persona told it to run `aw team request scale builder <n>`. PLAN.md plans `aw team`, but nobody has built it.
- **D254.** The orchestrator mails the human instead (`--kind question`), with how many builders it wants and why. The human sets the number in aw.toml. The check that every named command and flag exists, which the skills have had since D211, now also reads the built-in personas and the protocol every agent gets. It found nothing else. It is a little stricter too: a word after a command that has subcommands must be one of them, also when that command runs by itself (`aw schedule`).
- **Limits.** Only what stands in backticks or on a line of a code block is read. A project's own `.aw/personas` aren't: `aw init` copies the built-ins there, so such a copy keeps the old line until someone changes it. The capability `team.scale` stays, though nothing uses it yet.
- **Tests:** TestPersonasNameRealCommands, red on the old line; TestSkillsCoverEveryCommand uses the same check.

## Cycle 157: accept tasks with one command (D255, T-52)

- **Why.** The only way to accept a task was `aw mail send --kind accepted --task T-n` with a subject and a body, once per task. The human had to ask how.
- **D255.** `aw task accept T-n... [-m "why"]`. It sends that same mail through the mail store, so the state rule, the accept capability, the history entry and D232's "nobody hears of accepted" are the ones that were there. Each id is on its own: one that can't be accepted is named with the reason, the others go through, and the command fails.
- **What the history says.** Mail leaves its subject there, not its body. The command's subject is "T-n accepted", and with `-m` "T-n accepted: " and the first line of it. All of `-m` is the body, in the sender's sent box.
- **Limits.** An agent's rate limit counts each id as a message, as it would by mail. The same id twice is accepted once and then refused as finished, so the command fails.
- **Tests:** TestTaskAccept, TestTaskAcceptHistory (against the mail form), TestTaskAcceptSeveral, TestTaskAcceptRefused.
- **Mutants caught:** 5.

## Cycle 158: a line from aw prompt or the TUI is sent, or the sender hears that it wasn't (D256, T-54)

- **Why.** D251 looks after the lines the watcher types. A line from `aw prompt` or the TUI's prompt can lose its Enter the same way, just after a turn ends, and aw reported success.
- **D256.** Both now type through one function, which then looks at the agent's input. A line that stands there alone for 3 s gets Enter again, up to 3 times. If it stays, or other text stands there with it, `aw prompt` says so and exits 1, and the TUI shows it in red. Nobody is mailed. The TUI goes on meanwhile and says "sending to <agent>…".
  - **One set of rules.** How a line is typed, what a hook report says about it and whether it stands alone in the input are in `internal/watch/line.go`, for the watcher too. The watcher still looks from pass to pass, 10 s apart.
  - **A busy agent** queues the line. Seen with Claude Code 2.1.358 and pi 1.12.0: within 0.2 s it leaves the input and stands above it, as `Queued` or `Steering:`. So an input without the line means that it was taken. Claude Code then shows a dim "Press up to edit queued messages" in the input, which `Input` used to read as typed text.
  - **What stands in the input counts more than a report.** pi's report can come many seconds late and be the line's before. Found live: the check took such a report for this line's, though it stood in the input. For a line that isn't there, a report ends the wait at once.
  - **Text that isn't shown whole.** Claude Code shows a long text as `[Pasted text #1]`, and pi scrolls it. aw can't see that nothing else stands there, so it presses no Enter and says that the line wasn't sent.
- **Limits.** Without a report or a sight of the line, `aw prompt` waits the whole 3 s: mostly for pi and for busy agents. Where the screen shows no input line, such as in a dialog, nothing is known and it reports success, as before. A shell isn't looked at. The watcher still takes a report for its own line's without looking at the input, so a late one of pi's can hide a lost Enter there: left alone, as the task says.
- **Live,** with Claude Code (Haiku) and pi (qwen4), at load 48 to 128: 58 prompts sent as soon as the agent was idle, none reported as lost. With a tmux that drops Enters: one dropped, the line went through after the second Enter; all dropped, exit 1 after 3 more, in about 20 s at load 124.
- **Tests:** TestPromptLostEnter, TestPromptTaken, TestPromptReported, TestPromptReportOfTheLineBefore, TestPromptDrawnLate, TestPromptGivesUp, TestPromptBesideAPersonsText, TestPromptLongText, TestPromptBusyAgent (each for both ways and both harnesses), TestPromptShell (cli); TestPromptWaits (ui); more in TestClaudeCodeInput.
- **Mutants caught:** 12, one of them only after a change: the check forgot between tries that it had seen the line.

## Cycle 160: the header names the release, never the commit (D258, T-56)

- **Why.** Where there was room, the header under the logo showed `v0.1.1-2-g8870731`, or only a hash for a build without a tag. The human wants the release there.
- **D258,** which changes D230 for the header. It always shows `version.Short`, at any width: `v0.1.1` on the release's commit, `v0.1.1+2` for a build 2 commits after it, so that this isn't taken for the release, and `*` behind it with changed files. A version that doesn't begin with v and a digit names no release, and is `dev` or `dev*`. The choice by width (`versionIn`) is gone. `aw --version` still has the whole version and the commit.
- **Limits.** A version too long for the free cells is still cut, with `…`, rather than covering a hint (D230). A release candidate has room at every width that shows the logo; a build many commits after a long tag may not.
- **Red:** TestShort said `abc1234` for `dev`; TestHeaderVersion found the hash from 59 columns on.
- **Tests:** TestShort (candidates, hashes, a hash of digits only, nothing at all); TestHeaderVersion (`:agents` and `:usage`, 40 to 200 columns, with colours and in ascii); TestVersion.
- **Mutants caught:** 7: a hash kept, only a plain tag taken as a release, no `+N`, no `*`, the whole version in the header, cut to the logo's width, no look at the room.

## Cycle 161: a late report isn't the next line's, and an unsent prompt is no wake (D259, T-57)

- **Why.** Two points from the review of D256, and the limit it named for the watcher. Each was shown with a failing test first.
- **D259, late reports.** pi can report a line many seconds after it was typed. When the next line was typed before that, the report passed for this one's, and a lost Enter stayed hidden: always for the watcher's lines, and for `aw prompt` and the TUI while the line wasn't drawn yet. Now aw notes when it types a line (`state/<agent>.typed`). If the last one is newer than the agent's last report, that line's reports may still come: until the end of a turn is reported they say nothing about the new line, and only its input does. The turn that a busy agent is in counts the same way. This is in `TypeLine` and `reported`, for all three. If the note can't be written, the line is typed all the same, and counts as one typed after such a line.
- **D259, unsent prompts.** `aw prompt` logs its line when it types it, since the turn must come after the wake. If the line stays unsent, a record of kind `unsent` with the same time follows, and `ReadWakes` gives neither. So the lessons digest and `aw usage` don't count it. Where aw can't see whether it was sent, the prompt stays.
- **Limits.** One turn is skipped, not one for each line: of two lines sent before pi has reported either, the second's late report can still pass for a third's. A line that someone typed by hand isn't known. A prompt that someone sends later by pressing Enter in the pane isn't counted. After a line that brought no report, such as one that stayed unsent, the next `aw prompt` can take the full 3 s.
- **Tests:** TestLateReportOfTheLineBefore (watch); TestPromptLateReportBeforeTheLineIsDrawn, TestUnsentPromptIsNoWake, TestPromptWithoutTheNote (cli, both ways and both harnesses). Those of D251 and D256 are unchanged.
- **Found by a test:** the first version trusted no report at all after such a line. The watcher then held the agent up to 10 s longer, and TestHeartbeatIsNoHandoffAnswer (D250) failed.
- **Mutants caught:** 11, one of them only after a test was changed. The order of the two reads in `TypeLine` has no test: the report would have to land between them. A comment there says why it matters.

## Cycle 162: a light theme, and [ui] theme (D260, T-58)

- **Why.** The TUI's colours were made for a dark background: on white, idle's cyan is at 1.3:1. The spec left a light theme for when someone asked (Q8), and the human did.
- **D260.**
  - **`light`** is the third built-in theme. Text is at 4.5:1 or better on white. Every colour is one of the 256 palette's, so it is the same there. aw doesn't paint or detect the background. Waiting is purple and not yellow or brown, dialogs too: the dark yellows become ANSI yellow on 16 colours, which is unreadable on white. The meter goes grey, green, purple, red.
  - **`[ui] theme`** is `dark` (the default), `light` or `high-contrast`; another name is refused when the config loads. A skin file's `extends` wins over it, its keys go over it. Q9 had kept all colour in skin.yaml; single colours still are.
  - **One list of names,** `config.Themes`, for the config check, `extends` and both error texts. internal/ui has the colours, and a test holds the two together.
- **What wasn't a skin key** needed nothing: the selected row is the row's colour reversed, so its text is the terminal's background on it; bars and gauges use the meter's and body's colours; the block for a Loop to approve is black on yellow; the rest is in the terminal's own text colour.
- **Limits.** On 16 colours the terminal picks the shades. xterm's own green, for busy, is pale on white (2.2:1); the row's words say busy too. Like the skin, the theme is read when `aw tui` starts, and switching projects in it keeps it.
- **Looked at** as pictures only: `:agents`, `:tasks`, the harness dialog and the command list in light, drawn by a browser on white in truecolor and in 16 colours with xterm's shades. Not in a real light terminal. The first picture in 16 colours showed yellow and cyan nobody could read, which the test had passed: it reckoned with termenv's darker shades. It uses xterm's now, and the colours were changed for it.
- **Tests:** TestThemeOrder, TestLightColours (contrast, meter levels and states apart in truecolor, 256 and 16), TestLightOnScreen (every colour drawn on ten screens at three widths in all four profiles, and dark's text), TestDefaultThemeIsDark, more in TestThemes and TestSkinRefuses (ui); more in TestUISettings (config); TestTUITheme (cli).
- **Mutants caught:** 12, among them `extends` ignored, any name accepted, the built-in theme itself changed, a colour too pale, two states alike, brown for waiting, and the setting not passed on.

## Cycle 163: the watcher hands out ready tasks (D261)

- **Why.** Nothing gave a new task to a builder but a person or an LLM orchestrator. A project of Loops only has no orchestrator, so its human had to assign each task after each merge.
- **D261.** `[auto] assign = "rules"`: see docs/specs/auto-loops.md, A2a. Tasks have an `after` list (`aw task new|amend --after`), and `aw task next` shows what is ready and why the rest is held. The rules are in `internal/assign`, which changes nothing; the watcher and the command share them.
- **In the pass,** it comes before the managers hear of free builders (D235), so an orchestrator isn't asked to assign the same task. Each task is checked again under the board's lock: one that somebody took meanwhile is left alone.
- **Limits.** A stopped local builder gets a task too, and finds it when it starts. Two tasks that touch the same files can go to two builders at once: say so with `--after`. A blocked task frees its builder, so with many independent tasks a fault that blocks them all goes through the board. `--after` isn't in the TUI.
- **Tests:** TestHeld, TestWaitingIsHeld, TestRoomAndOrder (assign); TestAfter (task); TestAutoAssign (config); TestAssignReady, TestAssignReport, TestTaskNext (cli); TestAssignBeforeFree (watch).

## Cycle 164: dark mode (D262)

- **Why.** After D261 a project of Loops only still stopped at each plan, as only a person or a local orchestrator could approve one, and at the push.
- **D262.** `[auto] dark`, `approve = "rules"`, `push = "rules"`, `max_blocked` and `unprotect`: see docs/specs/auto-loops.md, A2b. Merging is D174's, unchanged.
- **Approving** is also done on the watcher's first look and without `approval` among the alerts; a plan that waited while the watcher was down would otherwise wait for ever.
- **Limits.** The rules read a plan's words, not its sense: the reviewer and the merge check judge the work. The push takes along whatever commits a person left on the integration branch. The reviewer and the builder can be the same model.
- **Tests:** TestDarkFactory (three tasks through a fake coxswain, one sent back once, one stopped), TestWatcherApprovesByRules, TestRulesWaitForBudget, TestPushByRules (cli); TestApproveByRules, TestPushFailureMail (watch); TestDark (config); TestMaxBlocked (assign).

## Cycle 165: background jobs load their own project (D263)

- **Why.** `make test` before v0.3.0 found a data race: the watcher's pass writes each agent's runtime into the config (`ApplyOverrides`, D137) while a built-in job (health, groom, lessons, review, cleanup) reads it. It is older than dark mode; TestDarkFactory is the first test to run both at once.
- **D263.** Each run of a built-in job loads the project afresh, so it shares no memory with the pass. It sees aw.toml as it is then, not as it was when the watcher started.
- **Red:** TestDarkFactory with `-race`. The runs before the merge were without it.

## Cycle 166: aw init --dark [--local] (D264)

- **Why.** The human wants a dark factory from one command, on the cluster or on this machine.
- **D264.** See docs/specs/auto-loops.md, A2b. `aw init` finds the repo, the branch, kubectl's context and the test command, and refuses with what is missing instead of writing a team that `aw up` refuses.
- **Local builders** were refused by dark mode. An agent merges their work, and only its persona told it to run the tests, so `aw merge` runs `before_merge_check` itself in dark mode.
- **Limits.** Nothing makes tasks of a plan's slices: `aw plan task` does, one at a time.
- **Tests:** TestInitDark, TestInitDarkLocal, TestInitDarkRefuses, TestDarkLocalMergeIsChecked (cli); more in TestDark (config).

## Cycle 167: the task list in task order (D265, issue 32)

- **Why.** On :agents a team of Loops only had every new task above the one being built: with nobody to assign, a new task counted as the human's to move. The rest changed places as tasks moved.
- **D265.** Stuck and the human's first, then all others, each by number. A new task is aw's to move with `assign = "rules"`, and an approved one with `merge = "rules"` when nobody on the team merges.
- **Limits.** An approved task that the merge rules refused also says aw; the decisions have it.
- **Tests:** TestTaskListInOrder, TestTaskListOrder.

## Cycle 168: no "tasks to assign" mail while aw assigns (D266)

- **Why.** On moneymanager, T-1 approved and not merged yet left its builder free, so D235's mail asked the human to assign the 11 tasks held behind it.
- **D266.** With `assign = "rules"` a free builder is news only once no task moves. The slot count isn't raised meanwhile, so the mail still comes then.
- **Tests:** TestFreeWhileAwAssigns.

## Cycle 169: conflicts that a Loop can resolve (D267)

- **Why.** On moneymanager, T-6 was approved twice and conflicted with main both times. It had been handed out while T-3 was approved and not merged. Told to merge main, its Loop started from its old branch and could only add commits to it, so it conflicted again, and would have until max_rounds.
- **D267.** See docs/specs/auto-loops.md, A2a and A5. aw makes the merge commit with `git merge-tree` (git 2.38), without a worktree.
- **The mail** that the Loops can't be counted waits until it has lasted 10 minutes: a loaded machine sent it five times in an hour.
- **Limits.** A task whose merge the rules refuse holds its builder until a person merges it. Of a file changed on one side and deleted on the other, git leaves one version and no marker.
- **Tests:** TestRoundAfterConflict (remote), TestRoomAndOrder (assign), TestClusterMailWaits (watch).

## Cycle 170: how far a Loop's task is (D268)

- **Why.** The human asked for a progress indicator for coxswain builds: `aw loop list` shows that a Loop lives, not how far its task is.
- **D268.** `internal/progress` takes a task's stage from its state and its newest Loop. The TUI's task list and `aw progress` show it, with the round, the model calls (`status.budget.requests`) and a bar of the tasks merged. No percentage for a Loop: its step limit isn't its length, and a review can start a new round.
- **Limits.** A failed Loop doesn't say in which phase it failed. The TUI's stages are as old as its last list of Loops.
- **Tests:** TestOf, TestBar (progress), TestProgress (cli), TestTaskListProgress (ui).
