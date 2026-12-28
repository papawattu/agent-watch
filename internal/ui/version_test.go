package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// D230: the header's version never costs a hint or a line's width. Where the whole one has no
// room it is shortened: v0.2.0+3* is 3 commits after v0.2.0, with changes.
func TestHeaderVersion(t *testing.T) {
	const long = "v0.2.0-3-gabc1234-dirty"
	header := func(w int, v string) []string {
		h := newH(t, w, 24)
		h.a.opts.Version = v
		return strings.Split(ansi.Strip(strings.Join(h.a.header(), "\n")), "\n")
	}
	for _, colours := range []termenv.Profile{termenv.TrueColor, termenv.Ascii} {
		restore := SetColorProfile(colours)
		for w := 40; w <= 200; w++ {
			plain := header(w, "")
			for _, v := range []string{"v0.2.0", "abc1234", "abc1234-dirty", long, "v10.20.30-1234-gabc1234567-dirty"} {
				got := header(w, v)
				if len(got) != len(plain) {
					t.Fatalf("%d columns, %s: %d lines", w, v, len(got))
				}
				for i, l := range got {
					if ansi.StringWidth(l) > w {
						t.Errorf("%d columns, %s: line %d is %d wide: %q", w, v, i, ansi.StringWidth(l), l)
					}
					if before := strings.TrimRight(strings.TrimSuffix(strings.TrimRight(plain[i], " "), "-"), " "); !strings.HasPrefix(l, before) {
						t.Errorf("%d columns, %s: line %d lost something:\n%q\n%q", w, v, i, l, before)
					}
				}
			}
		}
		if l := header(80, "v0.2.0")[3]; !strings.HasSuffix(strings.TrimRight(l, " "), " v0.2.0") {
			t.Errorf("a tag at 80 columns: %q", l)
		}
		if l := header(80, long)[3]; !strings.Contains(l, " v0.2.0+3*") && !strings.Contains(l, " "+long) {
			t.Errorf("a long one at 80 columns: %q", l)
		}
		if l := header(200, long)[3]; !strings.HasSuffix(l, " "+long) {
			t.Errorf("a long one at 200 columns: %q", l)
		}
		restore()
	}
}
