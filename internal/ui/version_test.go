package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// The header names the release, never the commit (D258), and that never costs a hint or a line's
// width (D230): v0.2.0+3* is 3 commits after v0.2.0, with changes.
func TestHeaderVersion(t *testing.T) {
	const hash = "abc1234567"
	versions := []struct{ v, want string }{
		{"v0.2.0", "v0.2.0"},
		{"v0.2.0-rc.1", "v0.2.0-rc.1"},
		{"v0.2.0-3-g" + hash, "v0.2.0+3"},
		{"v0.2.0-dirty", "v0.2.0*"},
		{"v0.2.0-3-g" + hash + "-dirty", "v0.2.0+3*"},
		{hash, "dev"},
		{hash + "-dirty", "dev*"},
		{"dev", "dev"},
		{"v10.20.30-1234-g" + hash + "-dirty", ""}, // too long for some widths
	}
	at := func(w int, view string) *harness {
		h := newH(t, w, 24)
		h.cmd(view)
		return h
	}
	header := func(h *harness, v string) []string {
		h.a.opts.Version = v
		return strings.Split(ansi.Strip(strings.Join(h.a.header(), "\n")), "\n")
	}
	for _, colours := range []termenv.Profile{termenv.TrueColor, termenv.Ascii} {
		restore := SetColorProfile(colours)
		for _, view := range []string{"agents", "usage"} { // :usage has the longest last line of hints
			for w := 40; w <= 200; w++ {
				h := at(w, view)
				plain := header(h, "dev")
				for _, c := range versions {
					got := header(h, c.v)
					if len(got) != len(plain) {
						t.Fatalf("%s, %d columns, %s: %d lines", view, w, c.v, len(got))
					}
					for i, l := range got {
						if ansi.StringWidth(l) > w {
							t.Errorf("%s, %d columns, %s: line %d is %d wide: %q", view, w, c.v, i, ansi.StringWidth(l), l)
						}
						if before := strings.TrimRight(strings.TrimSuffix(strings.TrimRight(plain[i], " "), "dev"), " "); !strings.HasPrefix(l, before) {
							t.Errorf("%s, %d columns, %s: line %d lost something:\n%q\n%q", view, w, c.v, i, l, before)
						}
						if strings.Contains(l, hash[:4]) {
							t.Errorf("%s, %d columns, %s: a commit hash: %q", view, w, c.v, l)
						}
					}
					// Under 59 columns there is no logo, and no version with it.
					if last := strings.TrimRight(got[3], " "); w >= 59 && c.want != "" && !strings.HasSuffix(last, " "+c.want) {
						t.Errorf("%s, %d columns, %s: want %s at the end of %q", view, w, c.v, c.want, last)
					}
				}
			}
		}
		if l := header(at(200, "agents"), "v10.20.30-1234-g"+hash+"-dirty")[3]; !strings.HasSuffix(l, " v10.20.30+1234*") {
			t.Errorf("a long one at 200 columns: %q", l)
		}
		restore()
	}
}
