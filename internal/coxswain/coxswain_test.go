package coxswain

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func byName(ls []Loop) map[string]Loop {
	m := map[string]Loop{}
	for _, l := range ls {
		m[l.Name] = l
	}
	return m
}

// X1: the real cluster's output, and the states it doesn't have yet.
func TestDecode(t *testing.T) {
	ls, err := Decode(fixture(t, "loops.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(ls) != 8 {
		t.Fatalf("%d loops", len(ls))
	}
	m := byName(ls)
	c := m["i284a-clone"]
	if c.Namespace != "i284a-kind" || c.Phase != "Succeeded" || c.Tokens != 24403 || !strings.Contains(c.Goal, "") ||
		!c.Active.Equal(time.Date(2026, 11, 30, 22, 38, 46, 0, time.UTC)) || c.Created.IsZero() {
		t.Fatalf("i284a-clone: %+v", c)
	}
	if f := m["f48b-mount"]; f.Phase != "Failed" || f.FailedReason != "SandboxFailed" {
		t.Fatalf("f48b-mount: %+v", f)
	}
	if g := m["loop-fix-failing-test"]; !strings.HasPrefix(g.Goal, "Fix Round in round.go") || g.Repo == "" {
		t.Fatalf("goal/repo: %+v", g)
	}
	if s := m["loop-fix-failing-test"]; s.FailedReason != "" || s.Delivered || s.Suspicious {
		t.Fatalf("a succeeded loop with conditions False isn't failed, delivered or suspicious: %+v", s)
	}

	ls, err = Decode(fixture(t, "states.json"))
	if err != nil {
		t.Fatal(err)
	}
	m = byName(ls)
	if a := m["awaiting"]; a.Phase != "AwaitingApproval" || a.PlanAttempt != 2 || a.Rejection != "too broad" || a.Waiting() != "approval" {
		t.Fatalf("awaiting: %+v (waiting %q)", a, a.Waiting())
	}
	if p := m["paused"]; p.PausedFrom != "Implementing" || p.PausedReason != "BudgetExceeded" || p.Waiting() != "blocked: token budget" || p.PhaseLabel() != "Paused←Implementing" {
		t.Fatalf("paused: %+v (%q, %q)", p, p.Waiting(), p.PhaseLabel())
	}
	if d := m["delivered"]; !d.Delivered || d.Branch != "aw/cox-builder-1/delivered" || d.PR != "http://gitea/pr/7" ||
		d.Cost != "0.42" || d.Judge != "looks right" || d.Tokens != 1200 || d.Labels["agent-watch/task"] != "T-9" {
		t.Fatalf("delivered: %+v", d)
	}
	if s := m["suspicious"]; !s.Suspicious || s.Namespace != "other" {
		t.Fatalf("suspicious: %+v", s)
	}
	if f := m["fresh"]; f.Phase != "Pending" || f.Iteration != 0 {
		t.Fatalf("no status: %+v", f)
	}
	// D128: a failed delivery, and when it happened.
	if ls, _ := Decode([]byte(`{"items":[{"metadata":{"name":"df"},"status":{"phase":"Succeeded","conditions":[
		{"type":"Verifying","status":"False","reason":"DeliveryFailed","lastTransitionTime":"2026-12-06T15:44:20Z"},
		{"type":"Delivered","status":"False","reason":"DeliveryFailed","lastTransitionTime":"2026-12-06T15:44:21Z"}]}}]}`)); len(ls) != 1 ||
		!ls[0].DeliveryFailed || ls[0].Delivered || !ls[0].DeliveryAt.Equal(time.Date(2026, 12, 6, 15, 44, 21, 0, time.UTC)) {
		t.Fatalf("delivery failed: %+v", ls)
	}
	// D150: a failure's reason, message and time.
	if ls, _ := Decode([]byte(`{"items":[{"metadata":{"name":"f"},"status":{"phase":"Failed","conditions":[
		{"type":"Ready","status":"True","reason":"X","message":"not this","lastTransitionTime":"2026-12-06T15:40:00Z"},
		{"type":"Failed","status":"True","reason":"SandboxFailed","message":"no phase claim","lastTransitionTime":"2026-12-06T15:44:21Z"}]}}]}`)); len(ls) != 1 ||
		ls[0].FailedReason != "SandboxFailed" || ls[0].FailedMessage != "no phase claim" || !ls[0].FailedAt.Equal(time.Date(2026, 12, 6, 15, 44, 21, 0, time.UTC)) {
		t.Fatalf("failed: %+v", ls)
	}
	if ls, _ := Decode([]byte(`{"items":[{"metadata":{"name":"r"},"status":{"phase":"Implementing","conditions":[
		{"type":"Failed","status":"False","reason":"Retried","message":"m","lastTransitionTime":"2026-12-06T15:44:21Z"}]}}]}`)); ls[0].FailedReason+ls[0].FailedMessage != "" || !ls[0].FailedAt.IsZero() {
		t.Fatalf("a Failed condition that isn't True isn't a failure: %+v", ls)
	}
	if ls, _ := Decode([]byte(`{"items":[{"metadata":{"name":"rd"},"status":{"phase":"Succeeded","conditions":[
		{"type":"Delivered","status":"Unknown","reason":"DeliveryFailed"}]}}]}`)); ls[0].DeliveryFailed {
		t.Fatalf("a Delivered condition that isn't False isn't a failure: %+v", ls)
	}
	if d := m["delivered"]; d.DeliveryFailed {
		t.Fatalf("delivered isn't a failed delivery: %+v", d)
	}
	if ls, _ := Decode([]byte(`{"items":[{"metadata":{"name":"new"},"status":{}}]}`)); len(ls) != 1 || ls[0].Phase != "Pending" {
		t.Fatalf("an empty status is Pending: %+v", ls)
	}
	if _, err := Decode([]byte("not json")); err == nil {
		t.Fatal("junk is an error")
	}
}

type fakeRun struct {
	calls [][]string
	out   map[string][]byte
	err   error
}

func (f *fakeRun) Run(argv []string) ([]byte, error) {
	f.calls = append(f.calls, argv)
	if f.err != nil {
		return nil, f.err
	}
	return f.out[strings.Join(argv, " ")], nil
}

// X2 (D94)
func TestList(t *testing.T) {
	raw, _ := os.ReadFile("testdata/states.json")
	f := &fakeRun{out: map[string][]byte{
		"kubectl --context kc get loops.coxswain.wattu.com -n samples -o json": raw,
		"kubectl --context kc get loops.coxswain.wattu.com -n other -o json":   []byte(`{"items":[]}`),
	}}
	c := &Client{Context: "kc", Namespaces: []string{"samples", "other"}, KubectlBin: "kubectl", CoxBin: "kubectl-cox", Run: f}
	ls, err := c.List()
	if err != nil || len(ls) != 5 || len(f.calls) != 2 {
		t.Fatalf("list: %d loops, %v, calls %q", len(ls), err, f.calls)
	}
	f.calls = nil
	c.Namespaces, c.Selector = nil, "team=aw"
	c.List()
	if got := strings.Join(f.calls[0], " "); got != "kubectl --context kc get loops.coxswain.wattu.com -A -l team=aw -o json" {
		t.Fatalf("all namespaces: %s", got)
	}
	f.err = errors.New(`error: context "kc" does not exist`)
	if _, err := c.List(); err == nil || !strings.Contains(err.Error(), "kc") {
		t.Fatalf("runner error: %v", err)
	}
	f.err, f.calls = nil, nil
	c.Namespaces = []string{"samples"}
	c.Cox("samples", "approve", "awaiting")
	if got := strings.Join(f.calls[0], " "); got != "kubectl-cox --context kc -n samples approve awaiting" {
		t.Fatalf("cox argv: %s", got)
	}
}

// X3
func TestValidName(t *testing.T) {
	for _, bad := range []string{"", "-rf", "a;b", "A", "a b", strings.Repeat("a", 64), "1abc", "abc-"} {
		if ValidName(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	for _, good := range []string{"f70-fork", "a", "cox-builder-1-t-1-1"} {
		if err := ValidName(good); err != nil {
			t.Errorf("%q: %v", good, err)
		}
	}
}

// R3 (cycle 24, D108)
func TestAgentStatus(t *testing.T) {
	at := func(h int) time.Time { return time.Date(2026, 12, 6, h, 0, 0, 0, time.UTC) }
	mine := map[string]string{"agent-watch/agent": "cox-1"}
	other := map[string]string{"agent-watch/agent": "cox-2"}
	for name, c := range map[string]struct {
		loops []Loop
		want  string
	}{
		"none":         {nil, "idle"},
		"done":         {[]Loop{{Phase: "Succeeded", Labels: mine, Created: at(1)}}, "idle"},
		"working":      {[]Loop{{Phase: "Succeeded", Labels: mine}, {Phase: "Implementing", Labels: mine}}, "busy"},
		"approval":     {[]Loop{{Phase: "AwaitingApproval", Labels: mine}}, "waiting"},
		"busy beats":   {[]Loop{{Phase: "Paused", Labels: mine}, {Phase: "Verifying", Labels: mine}}, "busy"},
		"failed last":  {[]Loop{{Phase: "Succeeded", Labels: mine, Created: at(1)}, {Phase: "Failed", Labels: mine, Created: at(2)}}, "error"},
		"failed first": {[]Loop{{Phase: "Failed", Labels: mine, Created: at(1)}, {Phase: "Succeeded", Labels: mine, Created: at(2)}}, "idle"},
		"not mine":     {[]Loop{{Phase: "Implementing", Labels: other}, {Phase: "Failed", Labels: nil}}, "idle"},
	} {
		if got := AgentStatus(c.loops, "cox-1", nil); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

// D143: a failed Loop is an error only while its task is still the agent's to do.
func TestAgentStatusFailedTaskMoved(t *testing.T) {
	at := func(h int) time.Time { return time.Date(2026, 12, 12, h, 0, 0, 0, time.UTC) }
	loops := []Loop{
		{Phase: "Succeeded", Labels: map[string]string{AgentLabel: "cox-1", TaskLabel: "T-64"}, Created: at(1)},
		{Phase: "Failed", Labels: map[string]string{AgentLabel: "cox-1", TaskLabel: "T-66"}, Created: at(2)},
	}
	still := func(id string) bool { return id == "T-66" }
	gone := func(id string) bool { return id == "T-64" } // T-66 moved, closed or done
	if got := AgentStatus(loops, "cox-1", still); got != "error" {
		t.Fatalf("its failed task is still its own: want error, got %s", got)
	}
	if got := AgentStatus(loops, "cox-1", gone); got != "idle" {
		t.Fatalf("its failed task is no longer its own: want idle, got %s", got)
	}
	loops = append(loops, Loop{Phase: "AwaitingApproval", Labels: map[string]string{AgentLabel: "cox-1", TaskLabel: "T-70"}, Created: at(3)})
	if got := AgentStatus(loops, "cox-1", gone); got != "waiting" {
		t.Fatalf("a Loop waiting on the human still shows: want waiting, got %s", got)
	}
}

// K2 (D130): the agent containers' restarts and last termination, by Loop, from one pod list.
func TestAgentRestarts(t *testing.T) {
	argv := "kubectl --context kc -n ns get pods -l app.kubernetes.io/component=agent,coxswain.io/loop -o json"
	f := &fakeRun{out: map[string][]byte{argv: []byte(`{"items":[
		{"metadata":{"labels":{"coxswain.io/loop":"a"}},"status":{"containerStatuses":[
			{"name":"agent","restartCount":6,"lastState":{"terminated":{"reason":"OOMKilled","exitCode":137}}},
			{"name":"fence","restartCount":9,"lastState":{"terminated":{"reason":"Error","exitCode":1}}}]}},
		{"metadata":{"labels":{"coxswain.io/loop":"b"}},"status":{"containerStatuses":[{"name":"agent","restartCount":0,"lastState":{}}]}}]}`)}}
	c := &Client{Context: "kc", KubectlBin: "kubectl", CoxBin: "kubectl-cox", Run: f}
	got, err := c.AgentRestarts("ns")
	if err != nil {
		t.Fatal(err)
	}
	if a := got["a"]; a.Count != 6 || a.Reason != "OOMKilled" || a.ExitCode != 137 {
		t.Fatalf("a: %+v", a)
	}
	if b, ok := got["b"]; !ok || b.Count != 0 || b.Reason != "" {
		t.Fatalf("b: %+v %v", b, ok)
	}
	f.err = errors.New("forbidden")
	if _, err := c.AgentRestarts("ns"); err == nil {
		t.Fatal("a failed list is an error")
	}
}

// F0 (D150): each Failed reason coxswain sets falls in one class, and only infra is retried.
func TestClassify(t *testing.T) {
	for reason, want := range map[string]string{
		"SandboxFailed": "infra", "VerifyInfraFailed": "infra", "WorkspaceLost": "infra",
		"BudgetExceeded": "budget", "MaxIterationsExceeded": "budget", "Stalled": "budget", "PhaseBlocked": "budget",
		"TamperedVerify": "integrity", "SubvertedVerify": "integrity", "TestsRemoved": "integrity", "PinNotDescendant": "integrity",
		"PodUnschedulable": "setup", "CheckpointUnavailable": "setup", "VerifyToolchainMismatch": "setup",
		"": "unknown", "SomethingNew": "unknown",
	} {
		c := Classify(reason)
		if c.Name != want || c.Retry != (want == "infra") || (want != "unknown") != (c.Hint != "") {
			t.Errorf("%q: %+v, want %s", reason, c, want)
		}
	}
}

// D179: a review Loop's verdict comes back in the passing verify's check outputs (coxswain
// T-73), and the branch it reviewed is its workspace ref.
func TestDecodeRefAndCheckOutputs(t *testing.T) {
	raw := `{"items":[{"metadata":{"name":"r-t-1-1"},"spec":{"goal":"g","workspace":{"repo":"x","ref":"aw/b/t-1-1-abc"}},
		"status":{"phase":"Succeeded","verify":{"checkOutputs":[{"check":"check-0","state":"Complete","output":"{\"verdict\":\"approved\"}\n"}]}}}]}`
	ls, err := Decode([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if ls[0].Ref != "aw/b/t-1-1-abc" || len(ls[0].CheckOutputs) != 1 || ls[0].CheckOutputs[0] != "{\"verdict\":\"approved\"}\n" {
		t.Fatalf("%+v", ls[0])
	}
}

// D209: the last failed check, from a real stalled review Loop's stallHistory.
func TestDecodeLastFailure(t *testing.T) {
	raw, err := os.ReadFile("testdata/stalled-review.json")
	if err != nil {
		t.Fatal(err)
	}
	ls, err := Decode(raw)
	want := CheckFailure{Check: "check-0", Hash: "v1:d9155881bba11d21d81472435b93e9fef973aa2d96047e642e18b9e64b046666", Iteration: 3, Job: "reviewer-t-295-2-verify-3"}
	if err != nil || len(ls) != 1 || ls[0].LastFailure != want || ls[0].FailedReason != "Stalled" {
		t.Fatalf("%+v %v", ls, err)
	}
}
