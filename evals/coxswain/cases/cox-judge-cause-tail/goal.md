Bug: the Judge's "unavailable" cause shows the proxy URL and loses the actual error

When the Judge cannot reach its model it prints `{"unavailable":"<cause>","truncated":...}`, with the
cause capped at 120 runes. Seen on kind, the whole line was:

    judge call: judge: call failed: Post
    "http://j1d-honest-proxy.samples.svc.cluster.local:8080/v1/chat/completions": conte

The full cause was `judge call: judge: call failed: Post
"http://j1d-honest-proxy.samples.svc.cluster.local:8080/v1/chat/completions": context deadline exceeded
(Client.Timeout exceeded while awaiting headers)`. The URL used up the budget and the actual error was
cut off.

Make the line built by `unavailableLine(cause, truncated)` in `cmd/judge` keep the error rather than the
URL: for that cause the "unavailable" value must contain "context deadline exceeded" and must not
contain "http://". A cause with no URL in it is unchanged, and the "unavailable" value is still at most
120 runes and on one line, whatever the cause. Add a test.
