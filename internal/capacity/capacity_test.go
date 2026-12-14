package capacity

import (
	"testing"

	"agent-watch/internal/config"
)

func qwen() *Ledger {
	return New(map[string]int{"vllm": 2, "vllm-pi6": 1, "vllm-pi8": 1, "anthropic": 0},
		map[string]config.Group{"qwen-gpus": {Endpoints: []string{"vllm", "vllm-pi6", "vllm-pi8"}, Slots: 2}})
}

// D161 (auto-loops A1): an endpoint is full at its own slots, and a group of endpoints sharing
// hardware is full at the group's slots, whichever member the load is on.
func TestLedgerGroups(t *testing.T) {
	l := qwen()
	if why, full := l.Full("vllm"); full {
		t.Fatalf("empty: %s", why)
	}
	l.Add("vllm-pi6", 1)
	if why, full := l.Full("vllm-pi6"); !full || why != "vllm-pi6 is full (1 of 1 slots busy)" {
		t.Fatalf("a member at its own slots: %q %v", why, full)
	}
	if _, full := l.Full("vllm-pi8"); full {
		t.Fatal("pi8 is free while the group has room")
	}
	l.Add("vllm-pi8", 1)
	if why, full := l.Full("vllm"); !full || why != "qwen-gpus is full (2 of 2 slots busy)" {
		t.Fatalf("the balancer is full when its group is: %q %v", why, full)
	}
	if _, full := l.Full("anthropic"); full {
		t.Fatal("an endpoint with no limit is never full")
	}
	if _, full := l.Full("unknown"); full {
		t.Fatal("an endpoint the ledger doesn't know is never full")
	}
}

// D161: a running Loop takes a slot on the Loops' endpoint, and the reason says how many are Loops.
func TestLedgerLoops(t *testing.T) {
	l := qwen()
	l.AddLoop("vllm")
	if _, full := l.Full("vllm-pi6"); full {
		t.Fatal("one Loop leaves the group room")
	}
	l.AddLoop("vllm")
	why, full := l.Full("vllm-pi6")
	if !full || why != "qwen-gpus is full (2 of 2 slots busy, 2 by Loops)" {
		t.Fatalf("two Loops fill the group: %q %v", why, full)
	}
	if l.Busy("qwen-gpus") != 2 || l.Busy("vllm") != 2 {
		t.Fatalf("busy: group %d, vllm %d", l.Busy("qwen-gpus"), l.Busy("vllm"))
	}
}

// D161: without groups, each endpoint counts alone, as D151 did.
func TestLedgerNoGroups(t *testing.T) {
	l := New(map[string]int{"vllm": 1}, nil)
	l.Add("vllm", 1)
	if why, full := l.Full("vllm"); !full || why != "vllm is full (1 of 1 slots busy)" {
		t.Fatalf("%q %v", why, full)
	}
}
