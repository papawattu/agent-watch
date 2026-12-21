# testdata provenance (T-114)

Captured byte-for-byte from the live eval target cluster (`EVAL_KUBE_CONTEXT=default`,
namespace `aw-coxswain`, hermes K3s) on 2026-12-21, while the T-107 rerun Loops
were still in-cluster:

- `loop-proxy-pod-list.json` — exact output of
  `kubectl --context default -n aw-coxswain get pod -l coxswain.io/proxy-for=eval-t107b-base-cox-t28-step-limit -o json`
  (kind: List, one item). This is the shape `loop_placement()` reads when the
  proxy pod is looked up by label.
- `loop-proxy-pod.json` — exact output of
  `kubectl --context default -n aw-coxswain get pod eval-t107b-base-cox-t28-step-limit-proxy -o json`
  (kind: Pod). Same pod, single-doc shape.

Captured at agent-watch HEAD cd6fa51605d4cb444461c7cb57694b67cd17f84c
(eval-peek-node-pin branch, before the T-114 commit); coxswain origin/main 0c2f172.
The pod: `eval-t107b-base-cox-t28-step-limit-proxy`, nodeName `cox3`,
spec.nodeSelector `{"coxswain.io/sandbox": "true"}`, tolerations
`coxswain.io/sandbox` (NoSchedule) + the two API-server-injected
`node.kubernetes.io/not-ready` / `node.kubernetes.io/unreachable` (NoExecute).
No Secret values are in the captures (volumes reference Secret names only).

These are REAL captured outputs (R49 I220), not hand-written: the unit test's
parse assertions run against this byte-for-byte data.
