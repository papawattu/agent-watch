Bug: photos added after startup never join a duplicate group

The dedup indexer's `Backfill` (content hash) and `PerceptualBackfill` (perceptual hash) run once at
startup, and nothing else writes `image_hashes`. Photos uploaded, imported or scanned after a deploy
never appear in an exact or near-duplicate group until the next restart. On UAT a seeded near-duplicate
pair added after the deploy returned 0 groups.

Keep the hashes up to date while the server runs. Add to `internal/dedup`:

    func (ix *Indexer) RunPeriodic(ctx context.Context, interval time.Duration)

It re-runs both backfills every `interval` until `ctx` is cancelled, then returns promptly. An interval
of 0 (or less) disables it: the call returns immediately. `main` should start it after the startup pass.
The in-memory hash store must be safe to use while this runs in the background alongside HTTP handlers.

Make the interval configurable: a new `DedupReindexSeconds int` field on the config, read from the
`DEDUP_REINDEX_SECONDS` environment variable by `LoadConfig`. It defaults to 300 when unset or empty, and
an explicit `0` must give 0 (disabled), not the default. Add tests.
