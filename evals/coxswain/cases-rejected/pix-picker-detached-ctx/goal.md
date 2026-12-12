Bug: a picked-media import dies as soon as it starts

The owner's first real Google Photos pick on prod imported nothing. The log showed "Picked import
starting" and then, 0ms later:

    list picked media: ... context canceled

The import endpoint calls `SyncManager.StartImportPicked(ctx, conn, sessionID)` with the HTTP request's
context and responds 202 straight away; the import itself runs in the background. Existing tests pass
because they call it with `context.Background()`.

Make the background import started by `StartImportPicked` run to completion even after the caller's
context is cancelled the moment it returns: the picker session ends in state "done", the picked items
are imported, and the connection stays "active" with no last error. A background import should still not
be able to run forever. Add a test.
