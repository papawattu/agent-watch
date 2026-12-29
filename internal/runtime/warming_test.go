package runtime

import (
	"strings"
	"testing"
	"time"
)

func TestClaudeCodeWarming(t *testing.T) {
	w, err := claudeCode{}.Warming()
	if err != nil {
		t.Fatal(err)
	}
	if len([]rune(w.Line)) > 200 || strings.Contains(w.Line, "\n") || !strings.Contains(w.Line, "aw watcher") {
		t.Errorf("line = %q", w.Line)
	}
	if n := w.CompactsAt(time.Hour); n != 200_000 {
		t.Errorf("on 1h it compacts at %d", n)
	}
	if n := w.CompactsAt(5 * time.Minute); n != 0 {
		t.Errorf("on 5m it compacts at %d", n)
	}
}

func TestOthersSayTheyCantWarm(t *testing.T) {
	for _, name := range []string{"pi", "shell"} {
		a, err := For(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.Warming(); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}
