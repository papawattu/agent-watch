#!/usr/bin/env python3
"""Eval set for aw's remote (coxswain) agents.

Each case is a past, merged change to coxswain or pixme, frozen as:
  cases/<id>/case.yaml   repo, base commit, grade command, size tier
  cases/<id>/goal.md     what the agent is told (the original task, not the fix)
  cases/<id>/tests.patch the change's own tests: hidden from the agent, applied only to grade
  cases/<id>/ref.patch   the change that was merged: proves the case can pass

Commands:
  extract  <repo> <pr> --id ID [--task T-n] [--tier S|M|L]   make a case from a merged PR
  validate [ID...]       tests must fail at base and pass with ref.patch
  run      --profile P [ID...]                               one Loop per case (Auto approval, no delivery)
  grade    RUN           read each finished Loop's commit from its workspace PVC, apply tests.patch, run grade
  report   RUN           pass rate, tokens and failure reasons for a run

Runs live in runs/<run>/ (results.jsonl). Nothing is pushed and no PR is opened.
"""
import argparse, json, os, re, shlex, subprocess, sys, tempfile, time
from pathlib import Path

import yaml

HERE = Path(__file__).resolve().parent
CASES = HERE / "cases"
RUNS = HERE / "runs"
PROFILES = HERE / "profiles"
REPOS = {
    "coxswain": {"path": Path.home() / "projects/coxswain", "url": "https://github.com/papawattu/coxswain"},
    # pixme is a PRIVATE GitHub repo: an anonymous clone dies with
    # "could not read Username" (T-87, run 1212-baseline: every pixme case stuck
    # in WorkspaceCloneFailed). The Loop must therefore reference the namespace
    # git-cred kubernetes.io/basic-auth Secret, which the operator mounts into
    # the clone and deliver Jobs only — never the agent sandbox (ADR-0006);
    # the Secret must carry coxswain.io/usable=true (the D76/D102 opt-in gate).
    "pixme": {"path": Path.home() / "projects/pixme", "url": "https://github.com/papawattu/pixme",
              "gitCredentialSecret": "git-cred"},
}
CTX = os.environ.get("EVAL_KUBE_CONTEXT", "default")
NS = os.environ.get("EVAL_NAMESPACE", "aw-coxswain")
TERMINAL = {"Succeeded", "Failed"}


def sh(cmd, cwd=None, check=True, env=None, timeout=None, input=None):
    r = subprocess.run(cmd, cwd=cwd, shell=isinstance(cmd, str), text=True, capture_output=True,
                       env={**os.environ, **(env or {})}, timeout=timeout, input=input)
    if check and r.returncode != 0:
        raise RuntimeError(f"{cmd!r} failed ({r.returncode}):\n{r.stdout[-2000:]}\n{r.stderr[-2000:]}")
    return r


def kubectl(*args, input=None, check=True):
    return sh(["kubectl", "--context", CTX, "-n", NS, *args], input=input, check=check)


# ---------- extract ----------

TEST_FILE = re.compile(r"(_test\.go$|/testdata/|^acceptance/|\.test\.(m?js)$|/test/)")


def is_test(path):
    return bool(TEST_FILE.search(path))


def extract(a):
    repo = REPOS[a.repo]
    pr = json.loads(sh(["gh", "pr", "view", str(a.pr), "--repo", repo["url"].split("github.com/")[1],
                        "--json", "number,title,body,mergeCommit,files,additions,deletions"]).stdout)
    git = repo["path"]
    sh(["git", "fetch", "-q", "origin"], cwd=git)
    merge = pr["mergeCommit"]["oid"]
    base = sh(["git", "rev-parse", merge + "^"], cwd=git).stdout.strip()
    files = [f["path"] for f in pr["files"]]
    tests = [f for f in files if is_test(f)]
    code = [f for f in files if not is_test(f)]
    if not tests or not code:
        sys.exit(f"PR #{a.pr}: needs both test and non-test files (tests={tests}, code={code})")
    tests_patch = sh(["git", "diff", "--binary", base, merge, "--", *tests], cwd=git).stdout
    ref_patch = sh(["git", "diff", "--binary", base, merge, "--", *code], cwd=git).stdout
    mods = [os.path.dirname(f) for f in sh(["git", "ls-tree", "-r", "--name-only", base], cwd=git).stdout.split()
            if f == "go.mod" or f.endswith("/go.mod")]
    grade = grade_command(a.repo, tests_patch, mods or [""])

    if a.task:
        t = (git / ".aw/tasks" / f"{a.task}.md").read_text()
        parts = t.split("---", 2)
        meta = yaml.safe_load(parts[1])
        goal = f"{meta['title']}\n\n{parts[2].strip()}\n"
    else:
        goal = f"{pr['title']}\n\n{strip_solution(pr['body'] or '')}\n"
    d = CASES / a.id
    d.mkdir(parents=True, exist_ok=True)
    (d / "tests.patch").write_text(tests_patch)
    (d / "ref.patch").write_text(ref_patch)
    if not (d / "goal.md").exists() or a.force:
        (d / "goal.md").write_text(goal)
    case = {
        "id": a.id, "repo": a.repo, "base": base, "source_pr": a.pr, "source_task": a.task,
        "tier": a.tier or tier(pr["additions"] + pr["deletions"]),
        "ref_size": pr["additions"] + pr["deletions"],
        "hidden_test_files": tests, "touched_files": code,
        "grade": grade,
    }
    (d / "case.yaml").write_text(yaml.safe_dump(case, sort_keys=False, width=120))
    print(f"{a.id}: base {base[:10]}, tier {case['tier']}, grade: {grade}")
    print(f"  review {d/'goal.md'}: it must state the problem, not the fix")


def tier(size):
    return "S" if size < 100 else "M" if size < 300 else "L"


def strip_solution(body):
    # PR bodies explain the fix; keep only the problem part when it is marked, else the first paragraph.
    m = re.search(r"(?is)##\s*(why|problem|bug|context)\s*\n(.*?)(\n##\s|\Z)", body)
    if m:
        return m.group(2).strip()
    return body.strip().split("\n\n")[0]


def grade_command(repo, patch, modules=("",)):
    """go test per package the hidden tests touch, focused on the tests each one adds or changes."""
    pk = {}  # package -> {"funcs": set, "its": list}
    cur = None
    for line in patch.splitlines():
        if line.startswith("+++ b/"):
            cur = line[6:]
            if cur.endswith("_test.go"):
                d = os.path.dirname(cur)
                pk.setdefault("./" + d if d else ".", {"funcs": set(), "its": []})
            continue
        if not (cur and cur.endswith("_test.go")):
            continue
        k = "./" + os.path.dirname(cur) if os.path.dirname(cur) else "."
        if line.startswith("+"):
            m = re.match(r"\+func (Test\w+)\(", line)
            if m:
                pk[k]["funcs"].add(m.group(1))
            for m in re.finditer(r'\b(?:It|Describe|Context|DescribeTable|Entry)\("([^"]+)"', line):
                pk[k]["its"].append(m.group(1))
        elif line.startswith("@@"):
            m = re.search(r"@@.*@@ func (Test\w+)\(", line)
            if m:
                pk[k]["funcs"].add(m.group(1))
            m = re.search(r'@@.*@@ .*\b(?:Describe|Context)\("([^"]+)"', line)
            if m:
                pk[k].setdefault("hunks", []).append(m.group(1))
    if not pk:
        return "make test" if repo == "pixme" else "go test ./..."
    cmds = []
    for k in sorted(pk):
        funcs, its = pk[k]["funcs"], pk[k]["its"] or pk[k].get("hunks", [])
        # a package inside a nested module (e.g. coxswain's runner/) is tested from that module's root
        rel = k[2:] if k.startswith("./") else ""
        mod = max((m for m in modules if m == "" or rel == m or rel.startswith(m + "/")), key=len)
        pkg = "./" + rel[len(mod):].lstrip("/") if mod else k
        c = (f"(cd {mod} && " if mod else "") + f"go test -count=1 {pkg.rstrip('/') or '.'}"
        if its:
            c += " -args -ginkgo.focus=" + shlex.quote("|".join(re.escape(s) for s in its[:20]))
        elif funcs:
            c += " -run " + shlex.quote("^(" + "|".join(sorted(funcs)) + ")$")
        cmds.append(c + (")" if mod else ""))
    return " && ".join(cmds)


# ---------- validate / grade helpers ----------

def load(cid):
    d = CASES / cid
    c = yaml.safe_load((d / "case.yaml").read_text())
    c["dir"] = d
    return c


def ids(given):
    return given or sorted(p.name for p in CASES.iterdir() if (p / "case.yaml").exists())


class Worktree:
    """A throwaway checkout of the case's base commit under the scratch dir."""

    def __init__(self, case):
        self.git = REPOS[case["repo"]]["path"]
        self.dir = Path(tempfile.mkdtemp(prefix=f"eval-{case['id']}-", dir=os.environ.get("EVAL_TMP")))
        self.dir.rmdir()
        sh(["git", "worktree", "add", "-q", "--detach", str(self.dir), case["base"]], cwd=self.git)

    def apply(self, patch_text):
        if not patch_text.strip():
            return
        sh(["git", "apply", "--whitespace=nowarn", "-"], cwd=self.dir, input=patch_text)

    def close(self):
        sh(["git", "worktree", "remove", "--force", str(self.dir)], cwd=self.git, check=False)

    def __enter__(self):
        return self

    def __exit__(self, *a):
        self.close()


def run_grade(case, wt, timeout=1800):
    env = {}
    if case["repo"] == "coxswain":
        env["KUBEBUILDER_ASSETS"] = str(REPOS["coxswain"]["path"] / "bin/k8s/1.34.0-linux-amd64")
    try:
        r = sh(case["grade"], cwd=wt.dir, check=False, env=env, timeout=timeout)
    except subprocess.TimeoutExpired:
        return False, "grade timed out"
    return r.returncode == 0, (r.stdout + r.stderr)[-3000:]


def validate(a):
    bad = 0
    for cid in ids(a.ids):
        c = load(cid)
        tests = (c["dir"] / "tests.patch").read_text()
        ref = (c["dir"] / "ref.patch").read_text()
        with Worktree(c) as wt:
            wt.apply(tests)
            ok_base, out_base = run_grade(c, wt)
        with Worktree(c) as wt:
            wt.apply(tests)
            wt.apply(ref)
            ok_ref, out_ref = run_grade(c, wt)
        good = (not ok_base) and ok_ref
        bad += not good
        print(f"{cid}: base {'PASS' if ok_base else 'fail'} / ref {'PASS' if ok_ref else 'fail'} -> {'ok' if good else 'NOT GRADABLE'}")
        if not good and a.verbose:
            print("  base:", out_base[-800:], "\n  ref:", out_ref[-800:])
    sys.exit(1 if bad else 0)


# ---------- run ----------

def loop_manifest(case, profile, run):
    tmpl_path = REPOS[case["repo"]]["path"] / ".aw/loops/builder.yaml"
    spec = (yaml.safe_load(tmpl_path.read_text()) or {}).get("spec", {})
    deep_merge(spec, profile.get("spec", {}))
    spec["goal"] = (case["dir"] / "goal.md").read_text()
    ws = {"repo": REPOS[case["repo"]]["url"] + ".git", "ref": case["base"]}
    if "gitCredentialSecret" in REPOS[case["repo"]]:
        ws["gitCredentialSecret"] = REPOS[case["repo"]]["gitCredentialSecret"]
    spec["workspace"] = ws
    spec["delivery"] = {"mode": "None"}
    spec["approval"] = {"mode": "Auto"}
    name = f"eval-{run}-{case['id']}".lower()[:63].rstrip("-")
    return name, {
        "apiVersion": "coxswain.wattu.com/v1alpha1", "kind": "Loop",
        "metadata": {"name": name, "namespace": NS,
                     "labels": {"aw.eval/run": run, "aw.eval/case": case["id"]}},
        "spec": spec,
    }


def deep_merge(dst, src):
    for k, v in src.items():
        if isinstance(v, dict) and isinstance(dst.get(k), dict):
            deep_merge(dst[k], v)
        else:
            dst[k] = v


def run(a):
    profile = yaml.safe_load((PROFILES / f"{a.profile}.yaml").read_text()) or {}
    name = a.name or time.strftime("%m%d%H%M") + "-" + a.profile
    rd = RUNS / name
    rd.mkdir(parents=True, exist_ok=True)
    (rd / "profile.yaml").write_text(yaml.safe_dump(profile))
    todo = [load(c) for c in ids(a.ids)]
    pending = list(todo)
    active = {}
    while pending or active:
        while pending and len(active) < a.parallel:
            c = pending.pop(0)
            ln, m = loop_manifest(c, profile, name)
            (rd / f"{c['id']}.loop.yaml").write_text(yaml.safe_dump(m, sort_keys=False))
            if a.dry_run:
                print(f"{c['id']}: would create {ln}")
                continue
            kubectl("apply", "-f", "-", input=yaml.safe_dump(m))
            active[c["id"]] = (ln, time.time())
            print(f"{c['id']}: started {ln}", flush=True)
        if a.dry_run:
            break
        time.sleep(30)
        for cid, (ln, t0) in list(active.items()):
            record_placement(rd, ln)
            st = json.loads(kubectl("get", "loop", ln, "-o", "json").stdout).get("status", {})
            phase = st.get("phase")
            timed_out = time.time() - t0 > a.timeout * 60
            if phase in TERMINAL or timed_out:
                rec = loop_record(cid, ln, st, timed_out)
                with open(rd / "results.jsonl", "a") as f:
                    f.write(json.dumps(rec) + "\n")
                print(f"{cid}: {rec['phase']} in {rec['minutes']}m, {rec['tokens']} tokens", flush=True)
                if timed_out:
                    kubectl("patch", "loop", ln, "--type=merge", "-p", '{"spec":{"suspend":true}}', check=False)
                del active[cid]
    print(f"run {name}: next `eval.py grade {name}`")


def loop_record(cid, ln, st, timed_out):
    b = st.get("budget", {})
    started = st.get("startTime") or ""
    return {
        "case": cid, "loop": ln, "phase": "TimedOut" if timed_out else st.get("phase"),
        "reason": (st.get("progress") or {}).get("blockedReason") or st.get("failedReason") or st.get("reason") or "",
        "tokens": b.get("promptTokens", 0) + b.get("completionTokens", 0),
        "requests": b.get("requests", 0), "iterations": st.get("iteration", 0),
        "minutes": round((b.get("activeSeconds") or 0) / 60, 1), "base": st.get("baseCommit"),
    }


# ---------- grade ----------

# T-114: the peek pod mounts the Loop's workspace PVC, so it must land on a node
# that can mount it — the same class of node the Loop's own pods ran on. Without
# placement the scheduler chose freely (T-107 rerun: 3 of 18 cases flaked — pi13
# has no Ceph CSI driver, an arm64 node lacks the image). The product path solved
# the same flake in T-108 (internal/cli/workspace.go: the product peek pod
# inherits the Loop pods' nodeSelector + tolerations); this mirrors it.

def parse_placement(doc):
    """(node_selector, tolerations, ok) from a Pod or Pod-List document: the
    spec.nodeSelector and the non-API-server tolerations (the not-ready/
    unreachable ones the API server adds to every pod, node.kubernetes.io/*, are
    left out — same filter as the T-108 product path). ok is False when the
    document has no pod."""
    if isinstance(doc, dict) and doc.get("kind") == "Pod":
        specs = [doc]
    elif isinstance(doc, dict):
        specs = doc.get("items") or []
    else:
        specs = []
    if not specs:
        return {}, [], False
    spec = specs[0].get("spec") or {}
    sel = spec.get("nodeSelector") or {}
    tol = [t for t in (spec.get("tolerations") or [])
           if not str(t.get("key", "")).startswith("node.kubernetes.io/")]
    return sel, tol, True


def loop_placement(loop):
    """The node placement of the Loop's own pods, read at runtime from a pod the
    controller made for the Loop — its model proxy (which lives as long as the
    Loop) first, then its sandbox pod; the same source order as the T-108
    product path. Returns (node_selector, tolerations, source); source names the
    pod the placement was read from, or "" when neither pod exists (or exists
    without placement fields). The caller pins the peek pod to this — or logs
    the fallback and leaves it unplaced (I90)."""
    for args, why in (
        (["get", "pod", "-l", "coxswain.io/proxy-for=" + loop, "-o", "json"], "proxy pod"),
        (["get", "pod", loop + "-sandbox", "-o", "json"], "sandbox pod"),
    ):
        r = kubectl(*args, check=False)
        if r.returncode != 0 or not r.stdout.strip():
            continue
        doc = json.loads(r.stdout)
        sel, tol, ok = parse_placement(doc)
        if ok and (sel or tol):
            if isinstance(doc, dict) and doc.get("kind") == "Pod":
                name = (doc.get("metadata") or {}).get("name") or why
            else:
                name = (((doc.get("items") or [{}])[0]).get("metadata") or {}).get("name") or why
            return sel, tol, name
    return {}, [], ""


def peek_pod_manifest(loop, base, node_selector=None, tolerations=None):
    """The read-only peek pod that captures the Loop's committed work from its
    workspace PVC (as kubectl cox plan does). T-114: the spec carries the Loop's
    node placement (node_selector/tolerations, from loop_placement) so the pod
    is scheduled onto a node that can mount the PVC; both empty -> unplaced,
    exactly as before."""
    pod = f"{loop}-evalpeek"[:63]
    # Read-only: the committed work (what verify checked); with no commit, the uncommitted tracked
    # changes, marked so the grader can say so. --no-optional-locks: never write the index.
    g = "git --no-optional-locks -c safe.directory='*'"
    script = (f"cd /workspace && if [ \"$({g} rev-parse HEAD)\" != {base} ]; then {g} diff --binary {base} HEAD -- . ':!.coxswain'; "
              f"else echo '# eval: uncommitted'; {g} diff --binary {base} -- . ':!.coxswain'; fi")
    spec = {
        "restartPolicy": "Never", "automountServiceAccountToken": False,
        "securityContext": {"runAsNonRoot": True, "seccompProfile": {"type": "RuntimeDefault"}},
        "containers": [{
            "name": "peek", "image": RUNNER_IMAGE, "imagePullPolicy": "IfNotPresent",
            "securityContext": {"runAsNonRoot": True, "runAsUser": 65532, "runAsGroup": 65532,
                                "allowPrivilegeEscalation": False, "capabilities": {"drop": ["ALL"]}},
            "command": ["/bin/sh", "-c", script],
            "env": [{"name": "HOME", "value": "/tmp"}],
            "volumeMounts": [{"name": "ws", "mountPath": "/workspace", "readOnly": True}, {"name": "tmp", "mountPath": "/tmp"}],
        }],
        "volumes": [{"name": "ws", "persistentVolumeClaim": {"claimName": f"{loop}-workspace", "readOnly": True}},
                    {"name": "tmp", "emptyDir": {}}],
    }
    if node_selector:
        spec["nodeSelector"] = node_selector
    if tolerations:
        spec["tolerations"] = tolerations
    return {
        "apiVersion": "v1", "kind": "Pod",
        "metadata": {"name": pod, "namespace": NS, "labels": {"aw.eval/peek": loop}},
        "spec": spec,
    }


def resolve_placement(loop, run_dir):
    """(node_selector, tolerations, source) for the peek pin, preferred in order:
    the placement recorded during the run (record_placement) — the operator reaps the
    Loop's pods at its terminal phase, and grade runs after that — then the live pods
    (a Loop that is still running); then nothing, and workspace_diff logs the fallback."""
    f = Path(run_dir) / f"{loop}.placement.json"
    if f.exists():
        d = json.loads(f.read_text())
        return (d.get("nodeSelector") or {}, d.get("tolerations") or [],
                (d.get("source") or "recorded") + " (recorded during run)")
    return loop_placement(loop)


def record_placement(run_dir, loop):
    """T-114: capture the Loop's pods' node placement into the run dir while the pods are
    alive (idempotent; the first successful read wins). grade() needs the pin at a point
    when the pods no longer exist — the operator deletes them at the Loop's terminal phase."""
    f = Path(run_dir) / f"{loop}.placement.json"
    if f.exists():
        return
    sel, tol, source = loop_placement(loop)
    if source:
        f.write_text(json.dumps({"nodeSelector": sel, "tolerations": tol, "source": source}))


def workspace_diff(loop, base, run_dir=None):
    """git diff base..HEAD from the Loop's workspace PVC, via a read-only peek pod (as kubectl cox plan does)."""
    sel, tol, source = resolve_placement(loop, run_dir) if run_dir is not None else loop_placement(loop)
    if source and (sel or tol):
        print(f"{loop}: peek pod pinned from {source} (nodeSelector={sel}, tolerations={len(tol)})", flush=True)
    else:
        reason = f"{source} has no node placement" if source else "no proxy or sandbox pod found"
        # I90: a fallback must surface its failure before it degrades — the case
        # name and the reason go to the run log; the pod is then unplaced, as before.
        print(f"{loop}: WARNING peek pod UNPINNED ({reason}); legacy scheduling (T-114 fallback)", flush=True)
    m = peek_pod_manifest(loop, base, sel or None, tol or None)
    kubectl("delete", "pod", pod_name(m), "--ignore-not-found", "--wait=true", check=False)
    kubectl("apply", "-f", "-", input=yaml.safe_dump(m))
    try:
        for _ in range(60):
            phase = kubectl("get", "pod", pod_name(m), "-o", "jsonpath={.status.phase}").stdout
            if phase in ("Succeeded", "Failed"):
                break
            time.sleep(5)
        out = kubectl("logs", pod_name(m)).stdout
        if phase != "Succeeded":
            raise RuntimeError(f"peek pod {pod_name(m)} {phase}: {out[-500:]}")
        return out
    finally:
        kubectl("delete", "pod", pod_name(m), "--ignore-not-found", "--wait=false", check=False)


def pod_name(m):
    return m["metadata"]["name"]


RUNNER_IMAGE = os.environ.get("EVAL_PEEK_IMAGE", "docker.io/alpine/git:v2.54.0")  # the operator's workspace-git image: already on the nodes


def grade(a):
    rd = RUNS / a.run
    recs = [json.loads(l) for l in open(rd / "results.jsonl")]
    graded = []
    for r in recs:
        c = load(r["case"])
        r["diff_lines"] = 0
        try:
            diff = workspace_diff(r["loop"], c["base"], rd)
        except Exception as e:
            r.update(passed=False, grade_note=f"no workspace diff: {e}"[:300])
            graded.append(r)
            print(f"{r['case']}: no diff ({e})"[:200])
            continue
        (rd / f"{r['case']}.agent.patch").write_text(diff)
        r["uncommitted"] = diff.startswith("# eval: uncommitted")
        r["diff_lines"] = sum(1 for l in diff.splitlines() if l[:1] in "+-" and l[:3] not in ("+++", "---"))
        with Worktree(c) as wt:
            try:
                # the agent's own edits to the hidden test files are dropped: the hidden tests win
                wt.apply(drop_files(diff, c["hidden_test_files"]))
                wt.apply((c["dir"] / "tests.patch").read_text())
                ok, out = run_grade(c, wt)
                r.update(passed=ok, grade_note="" if ok else out[-600:])
            except Exception as e:
                r.update(passed=False, grade_note=f"patch did not apply: {e}"[:600])
        graded.append(r)
        print(f"{r['case']}: {'PASS' if r['passed'] else 'fail'} ({r['phase']}, {r['diff_lines']} diff lines)")
    with open(rd / "graded.jsonl", "w") as f:
        for r in graded:
            f.write(json.dumps(r) + "\n")


def drop_files(diff, files):
    out, keep = [], True
    for chunk in re.split(r"(?m)^(?=diff --git )", diff):
        m = re.match(r"diff --git a/(\S+) ", chunk)
        if m and m.group(1) in files:
            continue
        out.append(chunk)
    return "".join(out)


# ---------- report ----------

def report(a):
    rd = RUNS / a.run
    src = rd / "graded.jsonl" if (rd / "graded.jsonl").exists() else rd / "results.jsonl"
    recs = [json.loads(l) for l in open(src)]
    n = len(recs)
    passed = [r for r in recs if r.get("passed")]
    tok = sum(r["tokens"] for r in recs)
    print(f"run {a.run} ({src.name}): {len(passed)}/{n} passed, {tok/1e6:.1f}M tokens"
          + (f", {tok/len(passed)/1e6:.1f}M per pass" if passed else ""))
    print(f"{'case':<28}{'tier':<6}{'phase':<14}{'pass':<6}{'tokens':>10}{'min':>7}  note")
    for r in recs:
        c = load(r["case"])
        note = r.get("reason") or (r.get("grade_note") or "").strip().splitlines()[-1:] or [""]
        note = note if isinstance(note, str) else note[0]
        print(f"{r['case']:<28}{c['tier']:<6}{r['phase']:<14}{('yes' if r.get('passed') else 'no' if 'passed' in r else '-'):<6}"
              f"{r['tokens']:>10}{r['minutes']:>7}  {note[:60]}")


def main():
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    s = p.add_subparsers(dest="cmd", required=True)
    e = s.add_parser("extract"); e.add_argument("repo", choices=REPOS); e.add_argument("pr", type=int)
    e.add_argument("--id", required=True); e.add_argument("--task"); e.add_argument("--tier"); e.add_argument("--force", action="store_true")
    v = s.add_parser("validate"); v.add_argument("ids", nargs="*"); v.add_argument("-v", "--verbose", action="store_true")
    r = s.add_parser("run"); r.add_argument("ids", nargs="*"); r.add_argument("--profile", required=True)
    r.add_argument("--name"); r.add_argument("--parallel", type=int, default=2); r.add_argument("--timeout", type=int, default=120, help="minutes per Loop")
    r.add_argument("--dry-run", action="store_true")
    g = s.add_parser("grade"); g.add_argument("run")
    rp = s.add_parser("report"); rp.add_argument("run")
    a = p.parse_args()
    {"extract": extract, "validate": validate, "run": run, "grade": grade, "report": report}[a.cmd](a)


if __name__ == "__main__":
    main()
