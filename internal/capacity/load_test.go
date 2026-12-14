package capacity

import (
	"errors"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/config"
)

const metricsA = `# HELP vllm:num_requests_waiting Number of requests waiting.
vllm:num_requests_running{engine="0",model_name="q"} 2.0
vllm:num_requests_waiting{engine="0",model_name="q"} 0.0
vllm:num_requests_waiting_by_reason{engine="0",reason="capacity"} 0.0
vllm:kv_cache_usage_perc{engine="0",model_name="q"} 0.25
`

func TestParseMetrics(t *testing.T) {
	l, err := ParseMetrics(metricsA)
	if err != nil || l.Running != 2 || l.Waiting != 0 || l.KV != 0.25 {
		t.Fatalf("%+v %v", l, err)
	}
	if _, err := ParseMetrics("# nothing here\n"); err == nil {
		t.Fatal("no vLLM metrics, no load")
	}
}

type fakeServers struct {
	pages map[string]string
	gets  int
	err   error
}

func (f *fakeServers) get(url string) (string, error) {
	f.gets++
	if f.err != nil {
		return "", f.err
	}
	return f.pages[url], nil
}

func gateFx() (*Gate, *fakeServers, *time.Time) {
	clk := time.Date(2026, 12, 14, 21, 0, 0, 0, time.UTC)
	srv := &fakeServers{pages: map[string]string{"a": metricsA, "b": metricsA}}
	g := NewGate("qwen-gpus", config.Group{Metrics: []string{"a", "b"}, MaxKV: 0.9, Burst: 2, Window: config.Duration{D: 30 * time.Second}})
	g.Get, g.Now = srv.get, func() time.Time { return clk }
	return g, srv, &clk
}

// D180: the load across servers is the sum of their queues and the fullest KV cache; it's read
// at most once per TTL.
func TestGateLoad(t *testing.T) {
	g, srv, clk := gateFx()
	srv.pages["b"] = strings.Replace(metricsA, "kv_cache_usage_perc{engine=\"0\",model_name=\"q\"} 0.25", "kv_cache_usage_perc{engine=\"0\",model_name=\"q\"} 0.5", 1)
	l, err := g.Load()
	if err != nil || l.Running != 4 || l.KV != 0.5 {
		t.Fatalf("%+v %v", l, err)
	}
	g.Load()
	if srv.gets != 2 {
		t.Fatalf("re-read within the TTL: %d gets", srv.gets)
	}
	*clk = clk.Add(10 * time.Second)
	g.Load()
	if srv.gets != 4 {
		t.Fatalf("not re-read after the TTL: %d gets", srv.gets)
	}
}

// D180: full on queued requests, a full KV cache or a spent burst; priority work goes ahead of
// reserved capacity; unreadable metrics fall back to slots.
func TestGateFull(t *testing.T) {
	g, srv, clk := gateFx()
	if why, full, live := g.Full(Normal, 0); full || !live {
		t.Fatalf("idle: %q %v %v", why, full, live)
	}
	g.Start()
	if _, full, _ := g.Full(Normal, 1); !full {
		t.Fatal("one start left in the burst, reserved for urgent work: a Loop waits")
	}
	if _, full, _ := g.Full(Urgent, 1); full {
		t.Fatal("the urgent work itself may start")
	}
	g.Start()
	why, full, _ := g.Full(Urgent, 0)
	if !full || !strings.Contains(why, "2 new turns in the last 30s") {
		t.Fatalf("burst: %q %v", why, full)
	}
	*clk = clk.Add(31 * time.Second)
	if _, full, _ := g.Full(Normal, 0); full {
		t.Fatal("the window passed")
	}
	srv.pages["a"] = strings.Replace(metricsA, `waiting{engine="0",model_name="q"} 0.0`, `waiting{engine="0",model_name="q"} 3.0`, 1)
	*clk = clk.Add(10 * time.Second)
	if why, full, _ := g.Full(Urgent, 0); !full || !strings.Contains(why, "3 requests waiting") {
		t.Fatalf("queue: %q", why)
	}
	srv.pages["a"] = strings.Replace(metricsA, "0.25", "0.93", 1)
	*clk = clk.Add(10 * time.Second)
	if why, full, _ := g.Full(Urgent, 0); !full || !strings.Contains(why, "KV cache 93%") {
		t.Fatalf("kv: %q", why)
	}
	srv.err = errors.New("connection refused")
	*clk = clk.Add(10 * time.Second)
	if _, _, live := g.Full(Normal, 0); live {
		t.Fatal("unreadable metrics: the caller counts slots")
	}
}

// D180: a ledger with a live gate on a group ignores the slot counts of the group and of its
// endpoints; reserved capacity holds Loops and normal work back in slot mode too.
func TestLedgerGate(t *testing.T) {
	g, srv, _ := gateFx()
	groups := map[string]config.Group{"qwen-gpus": {Endpoints: []string{"vllm"}, Slots: 2}}
	l := New(map[string]int{"vllm": 2}, groups)
	l.Gates = map[string]*Gate{"qwen-gpus": g}
	l.Add("vllm", 5)
	if why, full := l.FullFor("vllm", Normal); full {
		t.Fatalf("live gate, idle servers: %q", why)
	}
	l.Start("vllm", Normal)
	l.Start("vllm", Normal)
	if why, full := l.FullFor("vllm", Urgent); !full || !strings.Contains(why, "qwen-gpus") {
		t.Fatalf("burst spent: %q", why)
	}
	srv.err = errors.New("down")
	g.at = time.Time{}
	l2 := New(map[string]int{"vllm": 9}, map[string]config.Group{"qwen-gpus": {Endpoints: []string{"vllm"}, Slots: 3}})
	l2.Gates = map[string]*Gate{"qwen-gpus": g}
	l2.Add("vllm", 2)
	l2.Reserve("vllm", 1)
	if why, full := l2.FullFor("vllm", Loop); !full || !strings.Contains(why, "3 slots") {
		t.Fatalf("slot mode with a reservation: %q %v", why, full)
	}
	if _, full := l2.FullFor("vllm", Urgent); full {
		t.Fatal("the reserved work may start")
	}
	if _, full := l2.Full("vllm"); !full {
		t.Fatal("Full is FullFor Normal")
	}
}

// D180: a Loop starting counts against the group's burst like a turn.
func TestStartLoopCountsBurst(t *testing.T) {
	g, _, _ := gateFx()
	l := New(nil, map[string]config.Group{"qwen-gpus": {Endpoints: []string{"vllm"}}})
	l.Gates = map[string]*Gate{"qwen-gpus": g}
	l.StartLoop("vllm")
	l.StartLoop("vllm")
	if why, full := l.FullFor("vllm", Loop); !full || !strings.Contains(why, "2 new turns") {
		t.Fatalf("%q %v", why, full)
	}
}
