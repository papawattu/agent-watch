Bug: perceptual hashes with the high bit set are never stored

In production every perceptual backfill pass logs:

    dedup perceptual backfill: some images could not be hashed  skipped=11207
    first_error="sql: converting argument $3 type: uint64 values with high bit set are not supported"

About half of all 64-bit perceptual hashes are 2^63 or above. Those photos never get a perceptual
hash, so they are missing from near-duplicate groups, and every pass decodes them again and fails again.

Fix the SQLite hash store so any `uint64` perceptual hash (including 0xFFFFFFFFFFFFFFFF, 0x8000000000000000
and 0) can be saved with `UpsertHash` and read back unchanged with `GetHash`. Rows already stored must
keep reading back correctly. Add a test.
