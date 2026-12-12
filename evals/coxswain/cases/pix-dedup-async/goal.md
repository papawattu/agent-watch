Bug: startup can crash-loop while the dedup indexer does its first pass

The dedup indexer's startup pass (content-hash `Backfill`, then `PerceptualBackfill`) runs synchronously
before the HTTP server starts listening. On UAT the first pass logged 707 failures over about 50 seconds;
the server wasn't listening for that time, the readiness probe failed and the pod was restarted, so it
never got past startup.

Make the server start listening straight away and do the indexing in the background. Add

    func (ix *Indexer) Run(ctx context.Context, interval time.Duration)

in `internal/dedup`: it runs an initial pass immediately (it must not wait for `interval` first), then
keeps running the periodic pass every `interval`, and returns promptly when `ctx` is cancelled. `main`
should start it in a goroutine. Per-image hash failures are expected on real libraries; don't log a
WARN line per image on every pass. Add a test.
