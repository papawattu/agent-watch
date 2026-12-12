The AgentFailed "Recovered" wording claims more than the code checks

When a Loop's sandbox pod fails without a claim, the operator sets the `AgentFailed` condition True. On
a later reconcile pass it is set to `False`, reason `Recovered`, with the message:

    the agent recovered from the sandbox failure (a fresh phase claim arrived)

That is not what the code checks. The condition is cleared on the first reconcile pass after it went
True (other than Paused/Succeeded/Failed), whether or not any claim exists, and is set True again in the
same pass if the failure is still detected. So False/Recovered only means the failure check found no
failure on that pass (the failed pod may simply be gone, with no replacement having done any work). It
does not mean a claim arrived or that the agent made progress.

Make the wording match the behaviour, without changing the behaviour (reason `Recovered` and the status
logic stay as they are). The condition message becomes exactly:

    the sandbox failure is no longer detected

Also fix the comments that describe this: the `AgentFailedCondition` doc in `api/v1alpha1/loop_types.go`,
the comment on the clear in `advancePhaseFromClaim` and the `sandboxFailedCondition` comment in
`internal/controller/loop_s4_phase.go`, and the F6 recovery envtest's comment and spec text, which should
read "clears the AgentFailed condition to False/Recovered when the failure is no longer detected (the
recovery)". In `docs/RELEASE-NOTES-v0.3.0.md`, the `r2-across` line that says the sandbox "failed once"
should say "failed at least once"; it keeps quoting the old message, since that is what the run showed.
