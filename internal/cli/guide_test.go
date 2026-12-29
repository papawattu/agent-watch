package cli

import (
	"strings"
	"testing"
)

// D191: aw guide prints a reference on demand: an agent sees the ones its capabilities allow,
// the human sees them all, and no topic lists them.
func TestGuide(t *testing.T) {
	t.Parallel()
	e := initialised(t)
	if out := e.run("qa", "guide", "test-strategy"); !strings.Contains(out, "qa/test-map.json") {
		t.Fatalf("qa:\n%.300s", out)
	}
	if out := e.run("qa", "guide"); !strings.Contains(out, "test-strategy\n") || strings.Contains(out, "merge\n") {
		t.Fatalf("qa's topics:\n%s", out)
	}
	e.fails("builder-1", "no guide", "guide", "test-strategy")
	if out := e.run("", "guide"); !strings.Contains(out, "merge\n") || !strings.Contains(out, "test-strategy\n") {
		t.Fatalf("the human's topics:\n%s", out)
	}
}
