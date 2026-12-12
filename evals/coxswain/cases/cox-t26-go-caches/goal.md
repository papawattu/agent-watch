Agent sandbox: put Go's build and module caches in /tmp (sized by tmpSizeLimit), not the 350Mi scratch

The agent container's HOME is the 350Mi scratch volume (/scratch), so Go's build cache and module cache land there. Building anything bigger than a small package fills it and the pod is evicted ("Usage of EmptyDir volume scratch exceeds the limit 350Mi", seen on T-22's Loop). The tmp volume is sized by spec.agent.tmpSizeLimit (default 1Gi), so the caches belong there.

Change: in the agent container's env (internal/controller/loop_controller.go, where the agent env is built, near GOTMPDIR), set GOCACHE=/tmp/go-build and GOMODCACHE=/tmp/go-mod. Don't override a value the Loop sets itself, if the code already allows Loop-provided env (follow how GOTMPDIR is handled). Add or extend a controller unit test asserting both env vars are on the agent container. Document it in one sentence where the agent's volumes are documented (grep docs/ for tmpSizeLimit).

You can't compile the controller package in this sandbox: it has 512Mi of memory. Keep the change small and mechanical, and run only `gofmt -l` on the files you touch. CI on the PR compiles and tests it.

```checks
sh -c 'test -z "$(gofmt -l internal cmd api)"'
grep -q 'GOCACHE' internal/controller/loop_controller.go
grep -q 'GOMODCACHE' internal/controller/loop_controller.go
sh -c 'grep -rq "GOMODCACHE" internal/controller/*_test.go'
```

## Where to look (read these; don't search the whole package)
- `internal/controller/loop_controller.go:2315-2326`: the comment about HOME=/scratch, and the GOTMPDIR env var. Add GOCACHE and GOMODCACHE next to it.
