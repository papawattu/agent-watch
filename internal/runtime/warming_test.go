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

func TestPiWarming(t *testing.T) {
	w, err := pi{}.Warming()
	if err != nil {
		t.Fatal(err)
	}
	if w.Line != heartbeatLine {
		t.Errorf("line = %q", w.Line)
	}
	for _, life := range []time.Duration{5 * time.Minute, time.Hour} { // it compacts by size only
		if n := w.CompactsAt(life); n != 0 {
			t.Errorf("on %s it compacts at %d", life, n)
		}
	}
}

func TestShellSaysItCantWarm(t *testing.T) {
	if _, err := (shell{}).Warming(); err == nil || !strings.Contains(err.Error(), "shell") {
		t.Errorf("err = %v", err)
	}
}
