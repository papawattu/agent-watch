package cli

import (
	"testing"

	"agent-watch/internal/config"
	"agent-watch/internal/version"
)

// D230: aw --version works outside a project, and the header shows the same version.
func TestVersion(t *testing.T) {
	e := newEnv(t)
	if got, want := e.run("", "--version"), version.Get().String()+"\n"; got != want || got == "\n" {
		t.Errorf("aw --version: %q, want %q", got, want)
	}
	o, err := uiOptions(config.UI{ActivityWindow: "30m", TimelineWindow: "24h"})
	if err != nil {
		t.Fatal(err)
	}
	if o.Version != version.Get().Version {
		t.Errorf("the header's version: %q, want %q", o.Version, version.Get().Version)
	}
}
