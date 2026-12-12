Housekeeping: stale '4KB' PLAN.md cap wording + doubled doc comment (post-T-29)

From the PO's T-29 acceptance (53778c03bb). T-29 made the PLAN.md cap configurable (spec.loop.planMaxBytes, default 16384) with a cut marker. Some wording still describes the old fixed 4KB cap.
Acceptance:
- runner/phase.go:31 and docs/TDD-PLAN-PHASE1.md:36 and :998 no longer describe a fixed 4KB cap. They describe the configurable cap (planMaxBytes / COX_PLAN_MAX_BYTES, default 16384) and the marker. Grep first to confirm the lines.
- The doubled doc comment at runner/phase.go:1200-1209 is reduced to one.
- In the PR, paste a grep for '4 *KB|4 *KiB|4096' across runner/ internal/ docs/ with a positive control (R39 D88).
- Comments and docs only. make test and make lint green.
