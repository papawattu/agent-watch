Bug: Google Photos cloud imports silently stop about an hour after connecting

A new Google Photos connection imports fine on its first poll, but about an hour later (when the access
token expires) every poll fails with 401 on the stale token, and the connection stays dead until someone
calls the manual `POST /connections/{id}/refresh` endpoint. The periodic sync never refreshes the stored
provider token.

Make `SyncManager.SyncConnection` refresh the connection's provider token, via the connector's
`Refresh`, when it has expired or is about to, and hand the fresh token to the connector's `List` /
`Download` calls. A token that is not close to expiry must be used as stored, without calling the
provider.

Google rotates the refresh token on every refresh and invalidates the old one, so the refreshed token
must be saved to the connection store (`ConnectionStore.SetToken`, encrypted as usual) before it is used.
If saving it fails, the sync must return an error whose message contains `persist refreshed token`, and
must not go on to call `List`. If the refresh call itself fails (e.g. a network error), fall back to the
stored token for this poll. Add tests.
