The model proxy's audit line should name the request path

The metering model proxy writes one JSON audit line per request (to `Config.Audit`), with the model,
token counts, `status` and `usagePresent`. It does not say which endpoint was called, so a reader cannot
tell an unmetered 200 that is expected (e.g. a `GET /v1/models` listing, which has no usage object) from
a completion call that lost its usage. A check that reads these logs needs to apply the rule "every 200
on a completion path is metered".

Add a `"path"` field to the audit line: the request path as the agent sent it to the proxy, without the
query string, and not the path after it is joined onto the upstream's base path. For example, with the
upstream set to `http://host/base`, an agent request to `/v1/responses?x=1` gives `"path":"/v1/responses"`
(while the upstream receives `/base/v1/responses`). The other fields and the one-line-per-request
behaviour are unchanged. Add a test.
