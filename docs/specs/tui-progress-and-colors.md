# Spec: TUI progress views, timelines and full-RGB colours

**Status:** built and merged into main (9c9bade, 2026-12-28) in T-4 to T-13, T-17 and T-18. The human ruled
Q1–Q10 on 2026-12-28 (see Decisions). The under-1s targets for the first view and the project switch (§0,
build order) are not confirmed: they are still targets. The status stripe (§1 C) is not built, and whether
it is still wanted is open for the human. The `light` theme (Q8) and `[ui] theme` (Q9) are not built either.
Author: pi (review request from the human).
Builds on [token observability](token-observability.md) (turns, rates), the task history events, the plan
scanner's slice/task links and the watcher's hook statuses. Everything here renders from data the TUI
already loads, except where noted — the performance work in §0 is the prerequisite that makes the rest
affordable.

## Decisions (human, 2026-12-28)
- **Q1:** the meter doubles as the burn alert — the ramp turns red at `burn_alert` and the bar clips
  at full. **No pulse.** Display only: the watcher's mail escalation and the STATUS note are unchanged.
- **Q2:** cap at 240 cells; keep the 24h window with adaptive buckets (1m for windows ≤ 4h, 6m for 24h).
- **Q3:** the panel claims its columns first and the table re-renders narrower through the existing
  `optional` drop machinery. Never an overlay. Below 120 columns `auto` falls back to the sparkline column.
- **Q4:** task lanes on the strip; agent grouping is the `g` toggle in `:timeline`.
- **Q5:** the strip is keyboard-only (`[`/`]` pan, `+`/`-` zoom, `enter` opens the task on the
  aligned row); `:timeline` is a first-class view with a cursor.
  - *Note, 2026-12-28 — as built (T-12), agreed by the orchestrator, for the human to overrule:* `enter`
    on `:agents` still opens the agent's pane. `J`/`K` select a lane of the strip, and then `enter` opens
    that lane. No lane is tied to the table's row.
- **Q6:** KISS — the plan lane is the plan with the most linked tasks; `:plans` for the rest.
- **Q7:** closed tasks stay for the full window, dimmed; the lane-count cap handles overflow.
- **Q8:** build the `extends:` mechanism now; ship `dark` + `high-contrast`; light when someone asks.
- **Q9:** `skin.yaml` only — one place for colour; no brand colour in `[ui]`.
- **Q10:** ramp unit tests + one forced-truecolor golden for `:agents`.

## 0. Prerequisite: make the first view and project switches fast

Measured on this machine (2026-12-28, `aw tui` inside tmux, pipe-pane timestamps):

| Action | Time to first real content |
|---|---|
| `aw tui` in `agent-watch` (3 tasks, 93 mail) | ~0.7s after first frame |
| `aw tui` in `coxswain` (161 tasks, 9,743 mail, 565MB transcripts) | **19.2s** |
| `:projects` switch `agent-watch` → `coxswain` | **15.3s** (spinner the whole time) |
| `:projects` switch `coxswain` → `agent-watch` | ~0.3s |
| `aw usage` alone (pure transcript parse, coxswain) | 16.2s |

Causes, in order of cost:

1. **`Load()` parses every transcript on the cold path.** `p.turns()` → `usage.Reader.Read` reads all
   193 claude-code transcripts (565MB) line by line. The first frame renders empty tables; the data
   lands as one lump when the whole snapshot finishes.
2. **A project switch throws every cache away.** `tuiBackend.use()` builds a fresh `usage.Reader`
   (full re-parse), a fresh `plan.Scanner`, resets `loopsAt` (kubectl again), `problemsAt` (doctor +
   /proc scan again), `projectsAt` (`projectRows` = a full `loadHome` + `tmux ls` per remembered
   project again).
3. **The first `Store.List` per box reads and parses every mail file.** 9.7k files (coxswain),
   18.6k (pixme). `parsedCache` makes later refreshes cheap, but every new TUI process pays it once.
4. **`cx.List()` (kubectl) and `projectRows` run before the first frame** and have no timeout:
   `execRunner.Run` is a bare `exec.Command().Output()`. A hung API server stalls the load
   indefinitely (the UI goroutine is free, but the table stays empty).
5. **Latent 5s startup stall outside tmux.** bubbletea v1.3.11's `init()` calls
   `lipgloss.HasDarkBackground()`, which queries the terminal (OSC 11 + DSR) and waits
   `termenv.OSCTimeout = 5s` for a reply. tmux replies, so inside tmux it costs nothing; a terminal
   (or wrapper) that doesn't reply makes *every* `aw tui` start take 5s. Measured in a raw pty with
   no responder: exactly 5.02s before the first byte of frame.

### Proposed changes (P = prerequisite for §1–§3)

- **P1 — staged snapshot.** Split `Load()` into two messages: `loadedMsg` (agents, tasks, mail,
  loops, nudges, problems — everything cheap) renders immediately; `turnsMsg` (the transcript parse)
  arrives later and fills the TOKENS/COST columns, the burn notes and the activity meters. The first
  view shows the team in under a second on any project size; token numbers fade in.
- **P2 — keep readers across switches.** `tuiBackend` holds `map[home]*usage.Reader` and
  `map[home]*plan.Scanner` instead of one of each, so switching away and back reuses parsed turns
  and offsets. Persist per-file byte offsets, and the turns read up to them, to
  `.aw/state/usage-offsets.json` so even a cold `aw tui` resumes incrementally; the first ever run is
  the only full parse. The file is written after a read once 1 MB of new transcript has come in since the
  last write, and when the TUI ends. `usage.Reader` gains a `Since` so old turns are skipped by file
  mtime before being read; only `aw usage` sets it, the TUI reads every turn.
- **P3 — timeouts on cluster calls.** `execRunner.Run` uses `exec.CommandContext` with a
  `[coxswain] poll_timeout` (default 10s); a timeout marks `loopsErr` and the view shows
  "loops unavailable", never a stalled load.
- **P4 — mail listing budget.** First List per box stays synchronous, but the TUI lists boxes in
  snapshot order with a cap (`[settings] mail_list_cap`, default 2,000 newest per box, older via
  the `:mail` view's own fetch). Refreshes after the first keep using `parsedCache` + ReadDir only.
- **P5 — kill the OSC stall.** `internal/noquery` tells lipgloss that the background is dark, in an
  `init()` that runs before bubbletea's, so the terminal is never queried (D220). Setting the colour
  profile before `tea.NewProgram` would be too late: bubbletea asks before `main` starts, and for the
  background, not the profile. The skin has no colour that depends on the background. Built with §3 A.

Not in scope: fsnotify-driven refresh. PLAN.md §2 advertises fsnotify ("The TUI picks up new mail at
once") but it was never implemented (no dependency, no watcher); the poll model works and the fix
above is cheaper than adding a file-watch layer. PLAN.md should stop claiming it.

## 1. Agent activity meters (btop-style)

### Problem

`:agents` says *what* an agent is (state, status, task, tokens today) but not *how hard it is
working right now*. The human watches tmux panes or `aw who` to tell a looping agent from a
thinking one. btop solves the same problem for CPUs: one bar per core, intensity = recent activity,
instantly comparable across cores.

### Data (all already in the snapshot after P1/P2)

- `usage.Turn{Time, Agent, In, Out, CacheWrite, CacheRead}` — the activity signal. Tokens per
  minute per agent over a window is the "CPU %": it is what the agent is actually doing.
- `AgentRow.Status` (hook: busy/idle/waiting/error) and `AgentRow.Activity` (last pane activity) —
  the current state, for colouring and the label.
- Context fill: the watcher already computes `contextPct` (watch.go) for hand-offs. The TUI can
  derive the same number cheaply from the agent's latest turn in this session: every token of it
  (`In + Out + CacheWrite + CacheRead`) against the model's context window. Both call the same code for
  the number (`usage.ContextPct`) and for the window (`contextWindow`: `[context_windows]` first, then
  aw's own defaults for claude-code, or pi's `models.json`).
- `burn_alert` (tokens/min) — the natural "100%" reference for the bar, already a config value the
  human sets per team.

### Design

**A. Meter column in `:agents` (default on, `[ui] activity = "auto"`).**
A new optional column `ACTIVITY`, part of the existing `optional` machinery. When width is tight the
columns go in this order (T-17): AGE, RESTARTS, COST, RUNTIME, ACTIVE, PERSONA, ACTIVITY, TOKENS. The
column the table is sorted by stays, but ACTIVITY goes rather than be cut below its minimum. A dropped
column that fits again after a wider one went comes back:

```
NAME          PERSONA      STATE    STATUS   TASK    ACTIVITY (last 60m)        TOKENS
cox-builder-1 builder      running  busy     T-148   ▁▂▂▃▅▇█▇▅▃▂▂▁▁▂▃▅▃▂▁▁▁     28.5M
orchestrator  orchestrator running  idle     -       ▁▁▁▁▁▁▁▁▁▁▂▁▁▁▁▁▁▁▁▁▁▁     15.5M
```

- 20–40 cells (adaptive to width) over the window (`[ui] activity_window`, default `1h`), but 15 for
  the `15m` window, which has only 15 one-minute buckets. A cell that covers several buckets shows the
  highest. Each cell is a block char (`▁▂▃▄▅▆▇█`, 8 levels). A full bar is the highest rate any agent of
  the team had in the window, one scale for all so that they compare, or `burn_alert` when
  `[ui] activity_scale = "burn"` — burning agents then clip at full bar, which is the point.
- Cell colour ramps with intensity (see §3 for the palette): cool grey → team accent → warning. Error
  red is only for a cell at or over `burn_alert`: below it the ramp stops at warning, and without a
  `burn_alert` no cell is ever red. An agent over `burn_alert` now (the last 10 minutes) gets the row's
  existing "burning" note, and its newest cell is full and red even if that minute was lower — one
  glance says "this one is the problem".
- Pure function of `snap.Turns` at recompute time: bucket turns per agent per minute, no new
  backend state, no ring buffer to desync across refreshes. Turns older than the window are not
  bucketed (P2's `Since` keeps this cheap).
- `T` keeps sorting by TOKENS; add `B` to sort by current rate (tokens/min over the last 10
  minutes, reusing `usage.Rate` per agent).

**B. Right-hand activity panel (when width allows, `[ui] activity = "panel"`).**
btop's real estate use: a fixed right panel (28 columns, hidden below 120 columns). From 120 columns
`auto` shows the panel and not the column; below 120, `auto` falls back to the column, and `panel` shows
neither. One line per agent, beside its row in the table, so the panel has no names:

```
┌──────── Activity ────────┐
│ TOKENS/MIN    CONTEXT    │
│ ██████  2.00M ▓▓▓░  90%! │
│ ░░░░░░      0 ▓░░░  25%  │
│ ▸ Verifying        1.20M │
└──────────────────────────┘
```

- Bar 1: tokens/min over the last 10 minutes, scaled to the team's max (or `burn_alert`).
- Bar 2: context fill %, from every token of the latest turn vs the model's window; the number turns
  warning colour, with a `!` after it, at the `context_handoff` threshold — the same number the watcher
  acts on, visible before it acts.
- Rows follow the table's cursor (the panel is a view of the same snapshot, not a second state).
- Remote agents (coxswain) show their Loop's phase and `Tokens` instead, as in the last line above. The
  cost isn't shown: it doesn't fit.

**C. Status stripe (always, cheap) — not built.**
*Not built as of 9c9bade (D222 and D224 left it for later). Whether it is still wanted is open for the
human. The design, as proposed:*

The STATE column already colours the row. Add a one-cell prefix glyph per agent reflecting hook
status (● busy ◐ idle ○ waiting ✕ error) so the meter column's meaning is unambiguous even when the
row is scrolled off. This is the "is it alive" layer; the meter is the "how hard" layer.

### Config

```toml
[ui]
activity        = "auto"   # off | column | panel (nothing when w < 120) | auto (panel when w ≥ 120, else column)
activity_window = "1h"     # 15m | 1h | 6h | 24h
activity_scale  = "peak"   # peak (100% = the team's highest rate) | burn (100% = burn_alert)
```

### Questions (ruled 2026-12-28 — see Decisions)

- Q1: Should the meter double as the burn alert display (red pulse when over `burn_alert`), or stay
  strictly informational and leave alerts to the STATUS column's note? **→ a, no pulse.**
- Q2: `activity_window` bucketing at 24h needs 1,440 cells — cap at 240 cells (6-min buckets) or
  drop the 24h option? **→ cap 240, adaptive buckets, keep 24h.**
- Q3: Panel mode competes with the table for width; should the table re-render narrower (it already
  drops optional columns) or should the panel overlay? **→ re-render narrower, never overlay.**

## 2. Task and plan timelines

### Problem

Progress is legible per item but not as a whole: `:tasks` is a list, `:plans` is a list, and "where
is the team in the plan this week" requires opening views and squinting at STATUS columns. The
human wants a btop-like *temporal* picture on the main page: what happened, what is happening, what
is next — without leaving `:agents`.

### Data (all already parsed)

- `task.Event{At, By, From, To, Note}` — every state transition with a timestamp. A task's history
  is a segment timeline for free.
- `usage.Window` / `taskWindows()` (cli/usage.go) — per-task ownership windows, already computed
  for attribution; the same windows drive the timeline's "worked on" shading.
- `plan.Plan.Slices` + `Plan.Linked(tasks, id)` via `Task.Spec == "<plan path>#<slice id>"` —
  slice → task links already exist (`aw plan task`); `Plan.Progress` already counts done slices.
- `coxswain.Loop{Created, Active, Phase, Iteration, Tokens}` — remote agents' timelines.

### Design

**A. Timeline strip under the `:agents` table (default on when space allows).**
A 3–5 line strip between the table and the crumbs line, shown when body height ≥ 14 and width ≥ 90
(`[ui] timeline = "auto"`, same optional-column philosophy: it is the first thing dropped when the
terminal shrinks):

```
 T-3                                                n░░░░░a░░p░░░░░░░░░░░░░r░░░░░░░█░▏ in-review · reviewer · 3h
 T-2               n░░░░░░░░░░░░░░░░░░░░░░░░░a░░░░░░░░░░░░░░░░░░░p░░░░░░░░░░░░░░░░░░█▏ in-progress · cox-builder-1 · 6h
 T-1  n░░░░░░░░░░░░a░░░░░p░░░░░░░░░░░░░░░░░░░r░░░░░░░░░░░░░░░░░░░■                   ▏ accepted · cox-builder-1 · 6h
 PLAN B1▰▰▰▰▰▰▰▰▰ B2▓▓▓▓▓▓▓▓▓ B3▱▱▱▱▱▱▱▱▱                                            ▏ 1/3 PLAN-BETA
      10:00              16:00               22:00               04:00            now  24h
```

- **Time axis:** the strip covers a window ending "now" at the right edge (`[ui] timeline_window`,
  default `24h`; `12h`/`48h`/`7d`). Tick labels every quarter of the width. The right edge is the
  now marker; the strip pans with `[`/`]` and zooms with `-`/`+` (keys free on the agents view).
- **Task lanes:** one line per task, capped at the available height: the open tasks first, then the
  finished ones that were last updated in the window (Q7), each group most recently updated first. How
  many tasks and Loops don't show is on the axis line, after the window: `24h · +3 more`. Each lane
  draws its history as coloured segments between event timestamps: new (grey), assigned (blue),
  in-progress (green/busy), in-review and in-qa (yellow), changes-requested/QA-failed/blocked (red),
  approved and QA-passed (bright), accepted/closed/rejected (dim: the whole lane is, up to its final
  mark).
- **Marks:** the first cell of a segment has its state's mark, so it reads without colours: `n` new, `a`
  assigned, `p` in progress, `r` in review, `c` changes requested, `q` in QA, `f` QA failed, `b` blocked,
  `✓` approved or QA passed, `■` accepted or closed, `✗` rejected.
- **Waiting:** the other cells say whether whoever the task waits on had a turn then: `█` they did, `░`
  they didn't, `▒` not known (a remote agent, someone who isn't on the team and has no turns, or turns
  not read yet). `█` and `▒` have the state's colour; `░` in an open task's lane is always
  `timeline.waiting` (grey by default), not a dimmed owner's colour. A task waits on its owner when
  assigned, in progress, changes requested or QA failed, and on its reviewer in review. In QA it waits on
  whoever ended the QA, so while the QA goes on, on nobody. A new, approved, QA-passed or blocked task
  waits on nobody in particular, so its cells are all `░`.
- **Task → agent binding:** the lane is labelled with the current owner; when ownership changes
  mid-window the lane splits into per-owner segments (the history events carry `By`).
- **Plan lane:** the plan with the most linked tasks (Q6, KISS) gets a final lane: slices as
  fixed-width cells, `▰` done (linked task accepted/closed), `▓` started (linked task in progress, in
  review, changes requested, approved, in QA, QA passed, QA failed or blocked), `▱` pending (no linked
  task, or it is new, assigned or rejected), with `B<id>` on hover-width terminals (≥ 6 cells per slice)
  and the `done/total` count always. Enter on the plan lane opens `:plans` → the plan's slices (existing view).
- **Loop lane (remote agents):** when the project has remote agents, each running Loop gets a lane
  from `Created` to now, in one colour: that of its phase now (`loop.build`, `loop.verify` or
  `loop.deliver`, else `loopStyle`'s). The snapshot doesn't have the earlier phases or when they were, so
  the lane isn't segmented. Its first cell is `▸`, the rest `▒`, `iteration n` labelled where it fits.
  This makes cox-builder-1's remote work visible on the same axis as local tasks.
- **Interaction:** `J`/`K` select a lane; then `enter` opens it (a task's text view, the plan's slices,
  the pane of a Loop's agent) and `d` opens a task's diff (existing action). `esc`, or moving in the table,
  lets go of the lane. With none selected, `enter` opens the agent's pane, as before (see the note under
  Q5). The strip is drawn from the snapshot, so it updates with every refresh like the table.

**B. `:timeline` full view (the same renderer, full height).**
The strip's renderer is factored into `internal/ui/timeline.go` with a `(lines, width, from, to)`
contract; `:timeline` (alias `:tl`) renders it full-body with all tasks (not capped), per-agent
grouping toggle (`g`: lanes by agent instead of by task), and the week view (`W`). This is where
the 7d/24h windows live without crowding the main page. The agents-view strip and `:timeline`
share one code path, one palette, one set of glyphs.

**C. What it must not do.**
No new watcher state, no new files, no polling of anything new: the timeline is a pure rendering of
`snap.Tasks`, `snap.Plans`, `snap.Loops` and (for the waiting-shading) `snap.Turns`. If P1/P2 land,
it costs one recompute per refresh like any table.

### Questions (ruled 2026-12-28 — see Decisions)

- Q4: Task lanes vs agent lanes as the default grouping? **→ task lanes on the strip; agent
  grouping one `g` away in `:timeline`.**
- Q5: Focus model for the strip — is it a first-class stack view (tab cycles table → strip →
  panel), or keyboard-only via `[`/`]`/`+`/`-`/enter-on-row-mapping? **→ keyboard-only on the
  strip; first-class view in `:timeline`.**
- Q6: Plan lane when the project has several plans (coxswain has PLAN.md + specs): show the plan
  with the most open linked tasks, or all plans as stacked cells? **→ KISS: the plan with the most
  linked tasks; `:plans` for the rest.**
- Q7: Should closed tasks age off the strip (e.g. done > 2h ago) to keep lanes readable, or stay
  for the full window? **→ stay, dimmed; the lane-count cap handles overflow.**

## 3. Full-RGB colours and themes

### Problem

The default skin is 256-color palette indices (`style.go`: 51, 46, 226, 196, …). On a truecolor
terminal (kitty, wezterm, alacritty, foot, iTerm2, and tmux ≥ 3.3 with an RGB outer terminal) the
UI looks dated next to the agents it supervises, and the new meters/timelines need a ramp of
intensities (8 levels of green, burn reds) that the 16 fixed skin keys can't express. `skin.yaml`
already accepts `#rrggbb` (skin.go's hex regex) and lipgloss v1.1.0 converts RGB down for lower
profiles — the mechanism exists, the design doesn't.

### Design

**A. Truecolor-first defaults, automatic downgrade.**
- Rewrite `style.go`'s defaults as `#rrggbb`, each the exact RGB value of the palette index it replaces,
  so no hue changes: busy `#00ff00`, idle `#00ffff`, waiting `#ffff00`, error `#ff0000`, frame `#00afff`,
  crumbs `#ff8700`. lipgloss/termenv convert to 256/16/ascii automatically per the detected profile —
  no dual palettes to maintain.
- `[ui] color_profile = "auto" | "truecolor" | "256" | "16" | "ascii"`: `auto` is resolved at startup
  from `COLORTERM=truecolor` → truecolor, `TERM=*-256color` → 256, else 16; `NO_COLOR`, `TERM=dumb` or
  no `TERM` → ascii. The resolved profile is set on lipgloss before `tea.NewProgram` runs. That isn't
  what fixes the 5s OSC stall: `internal/noquery` is (§0 P5). A profile that is set, not `auto`, shows
  in the footer (`Colors: 256`).
- tmux note for docs: inside tmux the app's RGB is rendered by tmux itself; tmux ≥ 3.3 passes RGB
  through when the outer terminal supports it. No `terminal-overrides` needed for the app's own
  colours; only the user's tmux `default-terminal` matters for key handling.

**B. Skins grow from keys to themes.**
- `skin.yaml` keeps working unchanged (all 16 base keys, both colour forms). Add:
  - `extends: <name>` — built-in themes (`dark` = today's defaults re-based on RGB, and
    `high-contrast`) overridden by the file's own keys. `light` is not built (Q8): it is refused as an
    unknown theme.
  - New keys for the new UI, all optional, all falling back to the base styles:
    `meter.low/.mid/.high/.burn` (activity ramp), `timeline.new/.assigned/.progress/.review/.failed/
    .done/.waiting`, `slice.done/.pending/.active`, `loop.build/.verify/.deliver`.
  - `[ui] theme`, to select a built-in from `aw.toml`, is not built: colour is set in `skin.yaml` only
    (Q9), with `extends`.
- Validation keeps refusing unknown keys and bad colours (same error messages), extended with the
  new key names.

**C. Ramp rendering.**
Meters and timeline segments colour per cell: the ramp functions live in `style.go` as
`ramp(level int, n int) lipgloss.Style` over the theme's four meter colours, so a theme changes the
whole visual language at once. 8-level block chars × 4 colours = 32 styles max, built once per
theme load, not per frame (the current `styles` map pattern, extended).

**D. What stays.**
Row styles remain keyed by name (`agentStyle`, `taskStyle`, `loopStyle`, `planStyle`) so tests can
assert them (D20's golden tests run with `termenv.Ascii` — unchanged). No colour in semantics that
isn't also carried by a glyph or a word: state is never colour-only (accessibility + the ascii
profile still reads).

### Questions (ruled 2026-12-28 — see Decisions)

- Q8: Light theme now or later? **→ `extends:` mechanism now; ship `dark` + `high-contrast`;
  light when someone asks.**
- Q9: Should `[ui] color_profile` also accept a hex "brand" colour that tints frames/crumbs
  (k9s-ish personalisation), or is `skin.yaml` enough? **→ `skin.yaml` only — one place for
  colour.**
- Q10: Golden tests: add truecolor goldens (profile forced) alongside the ascii ones, or keep
  colour assertions to unit tests of the ramp functions? **→ ramp unit tests + one forced-
  truecolor golden for `:agents`.**

## Suggested build order

1. **Cycle A (P1–P3):** staged snapshot, reader retention + offsets, kubectl timeouts. Measurable:
   first content < 1s on coxswain; switch < 1s both ways after first run. This cycle alone fixes
   the human's complaint and is testable without new UI.
2. **Cycle B (§3 A + C):** RGB defaults, profile config, ramps. Visual, low risk, unblocks the
   palettes the other features use.
3. **Cycle C (§1):** activity meters (column first, panel second).
4. **Cycle D (§2):** timeline strip + `:timeline`.

Each cycle keeps the D-decision and TDD-log conventions. Q1–Q10 were ruled on 2026-12-28 (Decisions
above). Cycles A–D are built and merged (see Status); Cycle A's two under-1s measures are not confirmed.