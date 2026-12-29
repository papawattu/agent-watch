package ui

import (
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// L1 (D260): the file's extends, else [ui] theme, and the file's own keys over either.
func TestThemeOrder(t *testing.T) {
	light, hc := themes["light"], themes["high-contrast"]
	with := func(s Skin, k, v string) Skin {
		out := Skin{k: v}
		for k2, v2 := range s {
			if k2 != k {
				out[k2] = v2
			}
		}
		return out
	}
	for name, c := range map[string]struct {
		project, user, theme string
		want                 Skin
	}{
		"nothing set":                 {"", "", "dark", Skin{}},
		"theme alone":                 {"", "", "light", light},
		"keys over the theme":         {"body: \"21\"\n", "", "light", with(light, "body", "21")},
		"extends beats the theme":     {"extends: high-contrast\nbody: \"21\"\n", "", "light", with(hc, "body", "21")},
		"extends dark, too":           {"extends: dark\n", "", "light", Skin{}},
		"the user's file":             {"", "body: \"21\"\n", "light", with(light, "body", "21")},
		"the project's file, alone":   {"key: \"22\"\n", "extends: high-contrast\nbody: \"21\"\n", "light", with(light, "key", "22")},
		"an empty file":               {"# nothing yet\n", "", "light", light},
		"keys over the default theme": {"body: \"21\"\n", "", "dark", Skin{"body": "21"}},
	} {
		home, user := t.TempDir(), t.TempDir()
		if err := os.Mkdir(filepath.Join(user, "aw"), 0o755); err != nil {
			t.Fatal(err)
		}
		for p, doc := range map[string]string{filepath.Join(home, "skin.yaml"): c.project, filepath.Join(user, "aw", "skin.yaml"): c.user} {
			if doc == "" {
				continue
			}
			if err := os.WriteFile(p, []byte(doc), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		was := maps.Clone(light)
		got, err := LoadSkin(home, user, c.theme)
		if err != nil || !maps.Equal(got, c.want) {
			t.Errorf("%s: %v %v, want %v", name, got, err, c.want)
		}
		if got != nil {
			got["body"] = "99"
		}
		if !maps.Equal(light, was) {
			t.Fatalf("%s: the built-in theme itself was changed", name)
		}
	}
}

// lab is a colour in CIE L*a*b* (D65), where distance is about how different two colours look.
func lab(t *testing.T, hex string) (out [3]float64) {
	t.Helper()
	var c [3]float64
	for i := range c {
		n, err := strconv.ParseUint(hex[1+2*i:3+2*i], 16, 8)
		if err != nil {
			t.Fatal(err)
		}
		if c[i] = float64(n) / 255; c[i] <= 0.04045 {
			c[i] /= 12.92
		} else {
			c[i] = math.Pow((c[i]+0.055)/1.055, 2.4)
		}
	}
	f := func(r, g, b, white float64) float64 {
		v := (r*c[0] + g*c[1] + b*c[2]) / white
		if v > 0.008856 {
			return math.Cbrt(v)
		}
		return 7.787*v + 16.0/116
	}
	x, y, z := f(0.4124, 0.3576, 0.1805, 0.95047), f(0.2126, 0.7152, 0.0722, 1), f(0.0193, 0.1192, 0.9505, 1.08883)
	return [3]float64{116*y - 16, 500 * (x - y), 200 * (y - z)}
}

// L2 (D260): every colour of light is text at 4.5:1 or better on white (WCAG AA), but for the crumbs',
// which is a background under black. The meter's levels, and the states, are told apart in every profile.
func TestLightColours(t *testing.T) {
	light := themes["light"]
	for k := range skinKeys {
		c, ok := light[k]
		switch {
		case !ok:
			t.Errorf("light leaves %s out", k)
		case k == "frame.crumbs":
			if r := contrast(t, "#000000", c); r < 4.5 {
				t.Errorf("black on %s %s: %.1f:1", k, c, r)
			}
		default:
			if r := contrast(t, c, "#ffffff"); r < 4.5 {
				t.Errorf("%s %s: %.1f:1 on white", k, c, r)
			}
		}
	}
	defer ApplySkin(light)()
	for name, st := range map[string]lipgloss.Style{"crumbs": crumbStyle, "attn": attnStyle} { // text on a colour of its own
		if r := contrast(t, string(st.GetForeground().(lipgloss.Color)), string(st.GetBackground().(lipgloss.Color))); r < 4.5 {
			t.Errorf("%s: %.1f:1", name, r)
		}
	}
	for _, group := range [][]string{meterKeys[:], {"idle", "busy", "waiting", "error", "stopped", ""}} {
		for i, a := range group {
			for _, b := range group[i+1:] {
				x, y := string(fg(a).(lipgloss.Color)), string(fg(b).(lipgloss.Color))
				p, q := lab(t, x), lab(t, y)
				if d := math.Sqrt(math.Pow(p[0]-q[0], 2) + math.Pow(p[1]-q[1], 2) + math.Pow(p[2]-q[2], 2)); d < 25 {
					t.Errorf("%q %s and %q %s look alike: %.0f", a, x, b, y, d)
				}
				for _, pr := range []termenv.Profile{termenv.ANSI256, termenv.ANSI} {
					if pr.Color(x) == pr.Color(y) {
						t.Errorf("%q and %q are both %v in %s", a, b, pr.Color(x), pr.Name())
					}
				}
			}
		}
	}
}

var sgr = regexp.MustCompile(`\x1b\[([0-9;]*)m`)

// green is xterm's, of the first 16: pale on white, but no other of them says busy. Terminals with a
// light background of their own mostly have a darker one.
const green = "#00cd00"

// xterm is a colour of the 256 palette. Terminals choose the first 16 themselves; these are xterm's own,
// where yellow, cyan and green are paler than termenv reckons.
func xterm(n int) string {
	if n < 16 {
		return [...]string{"#000000", "#cd0000", green, "#cdcd00", "#0000ee", "#cd00cd", "#00cdcd", "#e5e5e5",
			"#7f7f7f", "#ff0000", "#00ff00", "#ffff00", "#5c5cff", "#ff00ff", "#00ffff", "#ffffff"}[n]
	}
	if n >= 232 {
		v := 8 + 10*(n-232)
		return fmt.Sprintf("#%02x%02x%02x", v, v, v)
	}
	at := func(i int) int { return [...]int{0, 95, 135, 175, 215, 255}[i%6] }
	n -= 16
	return fmt.Sprintf("#%02x%02x%02x", at(n/36), at(n/6), at(n))
}

// drawn is every pair of text and background colour that v draws with on a white terminal whose own
// text is black, with a piece of the text drawn so.
func drawn(t *testing.T, v string) map[[2]string]string {
	t.Helper()
	out := map[[2]string]string{}
	at := sgr.FindAllStringSubmatchIndex(v, -1)
	fore, back, reverse := "#000000", "#ffffff", false
	for i, m := range at {
		var codes []int
		for _, s := range strings.Split(v[m[2]:m[3]], ";") {
			n, _ := strconv.Atoi(s) // "" is 0
			codes = append(codes, n)
		}
		for len(codes) > 0 {
			c, rest := codes[0], codes[1:]
			switch {
			case c == 0:
				fore, back, reverse = "#000000", "#ffffff", false
			case c == 7:
				reverse = true
			case c == 1: // bold
			case c == 38 || c == 48:
				hex := ""
				if rest[0] == 2 {
					hex, rest = fmt.Sprintf("#%02x%02x%02x", rest[1], rest[2], rest[3]), rest[4:]
				} else {
					hex, rest = xterm(rest[1]), rest[2:]
				}
				if c == 38 {
					fore = hex
				} else {
					back = hex
				}
			case c >= 30 && c <= 37:
				fore = xterm(c - 30)
			case c >= 90 && c <= 97:
				fore = xterm(c - 82)
			case c >= 40 && c <= 47:
				back = xterm(c - 40)
			case c >= 100 && c <= 107:
				back = xterm(c - 92)
			default:
				t.Fatalf("unknown code %d", c)
			}
			codes = rest
		}
		end := len(v)
		if i+1 < len(at) {
			end = at[i+1][0]
		}
		if text := strings.TrimSpace(v[m[1]:end]); text != "" {
			pair := [2]string{fore, back}
			if reverse {
				pair = [2]string{back, fore}
			}
			out[pair] = text
		}
	}
	return out
}

// L3 (D260): what is really on the screen is readable on white, whatever drew it, in each profile.
// The text and the widths are dark's.
func TestLightOnScreen(t *testing.T) {
	screens := map[string]func(*harness){
		"agents":       func(h *harness) {},
		"command list": func(h *harness) { h.keys(":") },
		"filter":       func(h *harness) { h.keys("/b") },
		"dialog":       func(h *harness) { h.keys("h") },
		"error":        func(h *harness) { h.cmd("nonsense") },
		"flash":        func(h *harness) { h.a.setFlash("done", false) },
		"tasks":        func(h *harness) { h.cmd("tasks"); h.keys("j") },
		"empty":        func(h *harness) { h.cmd("tasks"); h.keys("/nothing-like-it"); h.send(nil) },
		"mail":         func(h *harness) { h.cmd("mail") },
		"help":         func(h *harness) { h.keys("?") },
	}
	for name, open := range screens {
		for _, w := range []int{60, 100, 160} {
			h := newWith(t, teamFixture(), w, 30)
			open(h)
			dark := h.view()
			restore := ApplySkin(themes["light"])
			for p, least := range map[termenv.Profile]float64{termenv.TrueColor: 4.5, termenv.ANSI256: 4.5, termenv.ANSI: 3.9, termenv.Ascii: 21} {
				back := SetColorProfile(p)
				v := h.view()
				back()
				if got := strings.ReplaceAll(ansi.Strip(v), "│>", "│ "); got != strings.ReplaceAll(dark, "│>", "│ ") {
					t.Errorf("%s, %d columns, %s: not dark's text:\n%s\n%s", name, w, p.Name(), got, dark)
				}
				for pair, text := range drawn(t, v) {
					if r := contrast(t, pair[0], pair[1]); r < least && (p != termenv.ANSI || pair[0] != green && pair[1] != green) {
						t.Errorf("%s, %d columns, %s: %q is %s on %s, %.1f:1", name, w, p.Name(), text, pair[0], pair[1], r)
					}
				}
			}
			restore()
		}
	}
}

// L4 (D260): with nothing set the TUI draws as it did: the truecolor golden is from before.
func TestDefaultThemeIsDark(t *testing.T) {
	s, err := LoadSkin(t.TempDir(), "", "dark")
	if err != nil || len(s) != 0 {
		t.Fatalf("%v %v", s, err)
	}
	h := newH(t, 100, 20)
	defer ApplySkin(s)()
	defer SetColorProfile(termenv.TrueColor)()
	golden(t, "agents-truecolor", h.view())
	if fg("idle") != lipgloss.Color("#00ffff") {
		t.Errorf("idle: %v", fg("idle"))
	}
}
