package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agent-watch/internal/agent"
	"agent-watch/internal/watch"
)

// H5 (D131): a model's context window: [context_windows] first, then pi's models.json, then
// claude-code's: 1M for a [1m] model and the ones Claude Code runs at 1M (D225), else 200k; else
// unknown.
func TestContextWindow(t *testing.T) {
	t.Parallel()
	pi := t.TempDir()
	os.WriteFile(filepath.Join(pi, "models.json"), []byte(`{"providers":{
		"vllm":{"models":[{"id":"qwen3.8-27b","contextWindow":131072},{"id":"small"}]},
		"vllm-pi8":{"models":[{"id":"qwen3.8-27b","contextWindow":65536}]}}}`), 0o644)
	over := map[string]int64{"claude-opus-5-5": 500_000, "claude-opus-5[1m]": 300_000}
	for _, c := range []struct {
		runtime, model string
		want           int64
	}{
		{"pi", "vllm/qwen3.8-27b", 131072},
		{"pi", "vllm-pi8/qwen3.8-27b", 65536},
		{"pi", "vllm/small", 0},
		{"pi", "vllm/nope", 0},
		{"pi", "qwen3.8-27b", 0},
		{"claude-code", "claude-opus-5-6", 1_000_000},
		{"claude-code", "claude-haiku-5-5", 1_000_000},
		{"claude-code", "claude-haiku-4-5-20251001", 200_000},
		{"claude-code", "claude-opus-4-6", 200_000}, // 1M on the API, but in Claude Code only with [1m]
		{"claude-code", "claude-opus-4-6[1m]", 1_000_000},
		{"claude-code", "claude-opus-9", 200_000}, // not in the table
		{"claude-code", "opus", 200_000},
		{"claude-code", "", 200_000},
		{"claude-code", "claude-sonnet-5-5[1m]", 1_000_000},
		{"claude-code", "claude-opus-5-5", 500_000}, // the override wins over the table, and over [1m]
		{"claude-code", "claude-opus-5[1m]", 300_000},
		{"codex", "gpt", 0},
		{"codex", "claude-opus-5-6", 0},
	} {
		if got := contextWindow(agent.Effective{Runtime: c.runtime, Model: c.model}, over, pi); got != c.want {
			t.Errorf("%s %s: %d, want %d", c.runtime, c.model, got, c.want)
		}
	}
	if got := contextWindow(agent.Effective{Runtime: "pi", Model: "vllm/qwen3.8-27b"}, nil, t.TempDir()); got != 0 {
		t.Errorf("no models.json: %d", got)
	}
}

// H6 (D131): the watcher gets the hand-off settings, and reads usage for them alone.
func TestHandoffWiring(t *testing.T) {
	t.Parallel()
	e := gitProject(t)
	os.WriteFile(filepath.Join(e.root, ".aw", "aw.toml"), []byte("[team]\norchestrator = 1\n"+
		"[settings]\ncontext_handoff = 70\nhandoff_wait = \"7m\"\n"), 0o644)
	d := e.deps("", &bytes.Buffer{}, &bytes.Buffer{}, "")
	p, err := d.load()
	if err != nil {
		t.Fatal(err)
	}
	w := p.watcher(d)
	if w.ContextHandoff != 70 || w.HandoffWait != 7*time.Minute || w.ContextWindow == nil || w.Usage == nil {
		t.Fatalf("handoff %d, wait %v, window set %v, usage set %v", w.ContextHandoff, w.HandoffWait, w.ContextWindow != nil, w.Usage != nil)
	}
	os.WriteFile(filepath.Join(e.root, ".aw", "aw.toml"), []byte("[team]\norchestrator = 1\n[settings]\ncontext_handoff = 0\n"), 0o644)
	if p, err = d.load(); err != nil {
		t.Fatal(err)
	}
	if w := p.watcher(d); w.ContextHandoff != 0 || w.Usage != nil || w.ContextWindow != nil {
		t.Fatalf("off: handoff %d, usage set %v, window set %v", w.ContextHandoff, w.Usage != nil, w.ContextWindow != nil)
	}
}

func TestPrintHandoff(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	printReport(&b, watch.Report{Handoff: map[string]string{"qa": "asked 83%", "devops": "restarted", "reviewer": "late"}})
	for _, want := range []string{
		"context: asked qa for a hand-off (83% full)",
		"context: restarted devops with a fresh context",
		"context: reviewer hasn't written its hand-off (human notified)",
	} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("no %q in:\n%s", want, b.String())
		}
	}
}

// D132: the watcher prints a state file it repaired.
func TestPrintState(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	printReport(&b, watch.Report{State: "repaired watcher.json: dropped trailing data after the state"})
	if want := "state: repaired watcher.json"; !strings.Contains(b.String(), want) {
		t.Errorf("no %q in:\n%s", want, b.String())
	}
}

// D136: a switch's hand-off and the switch itself have their own report lines, not the
// context hand-off's "N% full".
func TestPrintReportSwitch(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	printReport(&b, watch.Report{Handoff: map[string]string{"builder-2": "asked for switch", "qa": "switched"}})
	out := b.String()
	for _, want := range []string{"switch: asked builder-2 for a hand-off before its harness switch", "switch: moved qa to its new harness"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in %q", want, out)
		}
	}
	if strings.Contains(out, "full") {
		t.Fatalf("context wording: %q", out)
	}
}

// D176: the watch line shows what after_accept did.
func TestPrintReportAfterAccept(t *testing.T) {
	t.Parallel()
	var b bytes.Buffer
	printReport(&b, watch.Report{AfterAccept: "after_accept ran for T-2 T-3"})
	if !strings.Contains(b.String(), "after_accept ran for T-2 T-3") {
		t.Fatalf("%q", b.String())
	}
}
