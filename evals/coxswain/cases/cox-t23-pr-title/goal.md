deliverytitle: cut an over-long PR title at a word boundary, not mid-word (retry of T-22)

Re-filed from T-22. T-22's Loop ran out of memory: the sandbox has 512Mi of memory and 350Mi of scratch, so compiling the controller package or the whole repo is killed.

**Run Go commands only on this package:** `go test ./internal/deliverytitle/` and `go vet ./internal/deliverytitle/`. Do not run `go build ./...`, `go test ./...` or `go test ./internal/controller/`. The controller tests' long input has no spaces, so they are unaffected by this change; don't run them.

Delivery PR titles are cut mid-word. PR #593's goal line was longer than 72 runes, and its title became "coxswain: T-18: aw remote smoke test (retry of T-17): add docs/aw-remote-smoke.md…". The cut fell after an arbitrary rune.

Change `Title` in internal/deliverytitle/title.go so an over-long first line is cut at a word boundary:

1. When the trimmed first line is longer than titleMaxRunes (72) runes, take its first 71 runes (as now).
2. If rune 72 of the line is whitespace, keep all 71 runes. Otherwise drop back to the last whitespace inside those 71 runes, but only if at least 40 runes remain before it. If there is no such whitespace, keep the hard 71-rune cut (today's behaviour, so a line with no spaces is unchanged).
3. Trim trailing whitespace from the kept text, then append "…".
4. Lines of 72 runes or fewer, the empty fallback, first-line selection and special characters behave exactly as today.

Update the doc comment on Title to describe the new rule. Add cases to TestTitle in internal/deliverytitle/title_test.go:
- a long line with spaces is cut at the last space and ends with "…", with no space before the "…";
- a line whose 72nd rune is a space keeps all 71 runes;
- a long line whose only space comes before rune 40 is hard-cut at 71 runes.

Keep every existing case passing. Change only the two files in internal/deliverytitle/. The controller tests call Title and must not need changes: their long input has no spaces.

```checks
go test ./internal/deliverytitle/
go vet ./internal/deliverytitle/
```
