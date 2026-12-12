Bug: PolicyBlocked is True when nothing was blocked

With a healthy audit stream and no blocked action, the operator writes the Loop condition
`PolicyBlocked=True`, reason `BlocksObserved`, message "0 action(s) blocked". A True condition named
PolicyBlocked reads as a block that never happened. Seen live on the homelab test Loops.

When the audit stream is healthy and the blocked count is 0, the operator must instead write
`PolicyBlocked=False` with reason `NoBlocksObserved`, held in a new unexported constant in
`internal/controller`:

    const policyNoBlocksObservedReason = "NoBlocksObserved"

and a message that does not contain "0 action(s) blocked" but does contain the text
"no action has been blocked" (for example "no action has been blocked for this Loop; the engine's audit
stream is healthy"). `status.policy.blockedCount` is still published as 0. Once a block arrives
(count above 0) it is unchanged: `True`, reason `BlocksObserved` (`policyBlocksObservedReason`), message
starting "N action(s) blocked". The Unknown and absent states are unchanged. Update the F62 state table
in `docs/TROUBLESHOOTING.md`. Add a test.
