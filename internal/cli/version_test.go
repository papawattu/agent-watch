package cli

import (
	"testing"

	"agent-watch/internal/config"
	"agent-watch/internal/version"
)

// D230: aw --version works outside a project, and the TUI gets the same version, which its header shortens (D258).
func TestVersion(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if got, want := e.run("", "--version"), version.Get().String()+"\n"; got != want || got == "\n" {
		t.Errorf("aw --version: %q, want %q", got, want)
	}
	o, err := uiOptions(config.UI{ActivityWindow: "30m"})
	if err != nil {
		t.Fatal(err)
	}
	if o.Version != version.Get().Version {
		t.Errorf("the TUI's version: %q, want %q", o.Version, version.Get().Version)
	}
}
