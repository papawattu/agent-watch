"""Unit proof for T-114: the eval harness peek pod is pinned to the Loop's node placement.

AC2: a test asserts the generated peek pod spec pins the node read from the
Loop's pod; with a positive control (I92): the same assertion fails when the
pin is absent. The parse assertions run against REAL captured pod JSON
(testdata/, byte-for-byte — see testdata/README.md), not hand-written shapes.
"""
import json
from pathlib import Path

import eval as ev

HERE = Path(__file__).resolve().parent
REAL_POD = json.loads((HERE / "testdata/loop-proxy-pod.json").read_text())
REAL_LIST = json.loads((HERE / "testdata/loop-proxy-pod-list.json").read_text())

REAL_SEL = {"coxswain.io/sandbox": "true"}  # as in testdata (the operator's C2/D101 pin)
REAL_TOL = [{"effect": "NoSchedule", "key": "coxswain.io/sandbox", "operator": "Equal", "value": "true"}]


def test_parse_placement_single_pod():
    sel, tol, ok = ev.parse_placement(REAL_POD)
    assert ok
    assert sel == REAL_SEL
    assert tol == REAL_TOL  # the two node.kubernetes.io/* tolerations are filtered out


def test_parse_placement_list():
    sel, tol, ok = ev.parse_placement(REAL_LIST)
    assert ok
    assert sel == REAL_SEL
    assert tol == REAL_TOL


def test_parse_placement_empty_list_has_no_pod():
    assert ev.parse_placement({"kind": "List", "items": []}) == ({}, [], False)
    assert ev.parse_placement({"kind": "Pod", "spec": {}})[2] is True  # a pod with no placement fields: found, empty


def test_peek_pod_manifest_carries_pin():
    """AC2: the generated peek pod spec pins the placement read from the Loop's pod."""
    sel, tol, _ = ev.parse_placement(REAL_LIST)
    m = ev.peek_pod_manifest("eval-x-cox-t1", "abc123", sel, tol)
    assert m["spec"]["nodeSelector"] == REAL_SEL
    assert m["spec"]["tolerations"] == REAL_TOL
    assert m["metadata"]["name"] == "eval-x-cox-t1-evalpeek"
    assert m["spec"]["volumes"][0]["persistentVolumeClaim"]["claimName"] == "eval-x-cox-t1-workspace"


def test_peek_pod_manifest_unpinned_positive_control():
    """I92 positive control: the pin assertion from test_peek_pod_manifest_carries_pin
    must FAIL here — with no placement the manifest is unplaced, exactly as before."""
    m = ev.peek_pod_manifest("eval-x-cox-t1", "abc123")
    assert "nodeSelector" not in m["spec"]
    assert "tolerations" not in m["spec"]


def test_pin_only_adds_placement():
    """Out-of-scope guard (spec: no change to the peek pod's script, args, image).
    The pin must only add nodeSelector/tolerations; everything else is identical."""
    base = ev.peek_pod_manifest("eval-x-cox-t1", "abc123")
    pinned = ev.peek_pod_manifest("eval-x-cox-t1", "abc123", REAL_SEL, REAL_TOL)
    for m in (base, pinned):
        m["spec"].pop("nodeSelector", None)
        m["spec"].pop("tolerations", None)
    assert base == pinned


def test_resolve_placement_prefers_recorded_file(tmp_path, monkeypatch):
    """The operator reaps the Loop's pods at the Loop's terminal phase; grade runs after
    that — so the placement recorded during the run must win over the (now empty) live lookup."""
    (tmp_path / "eval-x-cox-t1.placement.json").write_text(json.dumps({
        "nodeSelector": REAL_SEL, "tolerations": REAL_TOL, "source": "eval-x-cox-t1-proxy"}))

    def no_cluster(*a, **kw):
        raise AssertionError("live kubectl must not be called when the recorded file exists")
    monkeypatch.setattr(ev, "kubectl", no_cluster)
    sel, tol, source = ev.resolve_placement("eval-x-cox-t1", tmp_path)
    assert (sel, tol) == (REAL_SEL, REAL_TOL)
    assert "eval-x-cox-t1-proxy" in source and "recorded during run" in source


def test_resolve_placement_falls_back_to_live(tmp_path, monkeypatch):
    """No recorded file (e.g. a Loop still running, or a pre-T-114 run dir) -> live lookup."""
    def fake_kubectl(*args, **kw):
        assert args[:2] == ("get", "pod")
        import types
        return types.SimpleNamespace(returncode=0, stdout=json.dumps(REAL_LIST), stderr="")
    monkeypatch.setattr(ev, "kubectl", fake_kubectl)
    sel, tol, source = ev.resolve_placement("eval-x-cox-t1", tmp_path)
    assert (sel, tol) == (REAL_SEL, REAL_TOL)
    assert source == "eval-t107b-base-cox-t28-step-limit-proxy"


def test_resolve_placement_absent_everywhere_is_empty(tmp_path, monkeypatch):
    import types
    monkeypatch.setattr(ev, "kubectl", lambda *a, **kw: types.SimpleNamespace(returncode=1, stdout="", stderr="NotFound"))
    assert ev.resolve_placement("eval-x-cox-t1", tmp_path) == ({}, [], "")
