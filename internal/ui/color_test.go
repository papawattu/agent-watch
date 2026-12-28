package ui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

// P2 (D220)
func TestColorProfile(t *testing.T) {
	for _, c := range []struct {
		setting string
		env     map[string]string
		want    termenv.Profile
	}{
		{"auto", map[string]string{"TERM": "xterm-256color", "COLORTERM": "truecolor"}, termenv.TrueColor},
		{"", map[string]string{"TERM": "tmux-256color", "COLORTERM": "truecolor"}, termenv.TrueColor},
		{"auto", map[string]string{"TERM": "xterm-kitty"}, termenv.TrueColor},
		{"auto", map[string]string{"TERM": "tmux-256color"}, termenv.ANSI256},
		{"auto", map[string]string{"TERM": "xterm"}, termenv.ANSI},
		{"auto", map[string]string{"TERM": "tmux"}, termenv.ANSI}, // no word on colours: 16
		{"auto", map[string]string{"TERM": "dumb"}, termenv.Ascii},
		{"auto", nil, termenv.Ascii},
		{"auto", map[string]string{"TERM": "tmux", "NO_COLOR": "1"}, termenv.Ascii},
		{"auto", map[string]string{"TERM": "xterm-256color", "COLORTERM": "truecolor", "NO_COLOR": "1"}, termenv.Ascii},
		// The setting wins over the environment, NO_COLOR too.
		{"truecolor", map[string]string{"TERM": "xterm", "NO_COLOR": "1"}, termenv.TrueColor},
		{"256", map[string]string{"COLORTERM": "truecolor"}, termenv.ANSI256},
		{"16", map[string]string{"COLORTERM": "truecolor"}, termenv.ANSI},
		{"ascii", map[string]string{"COLORTERM": "truecolor"}, termenv.Ascii},
	} {
		if got := ColorProfile(c.setting, func(k string) string { return c.env[k] }); got != c.want {
			t.Errorf("%q %v: %s, want %s", c.setting, c.env, got.Name(), c.want.Name())
		}
	}
}

// P3 (D220): on 256 and 16 colours the RGB defaults are the palette colours they replaced, but for
// the three greys on 256: termenv gives the nearest of the colour cube, never of the grey ramp.
func TestDefaultsDowngrade(t *testing.T) {
	was := map[string]struct {
		style lipgloss.Style
		index string
	}{
		"idle": {styles["idle"], "51"}, "busy": {styles["busy"], "46"}, "waiting": {styles["waiting"], "226"},
		"error": {styles["error"], "196"}, "stopped": {styles["stopped"], "244"}, "body": {styles[""], "252"},
		"frame": {frameStyle, "39"}, "title": {titleStyle, "51"}, "header": {headerStyle, "255"}, "key": {keyStyle, "33"},
		"label": {labelStyle, "208"}, "logo": {logoStyle, "208"}, "flash": {flashStyle, "51"}, "flashErr": {flashErr, "196"},
		"dialog": {dialogStyle, "226"},
	}
	grey := map[string]string{"244": "102", "252": "188", "255": "231"}
	for name, w := range was {
		c, ok := w.style.GetForeground().(lipgloss.Color)
		if !ok || !hexColour.MatchString(string(c)) {
			t.Errorf("%s: %v is not #rrggbb", name, w.style.GetForeground())
		}
		for _, p := range []termenv.Profile{termenv.ANSI256, termenv.ANSI, termenv.Ascii} {
			index := w.index
			if g := grey[index]; g != "" && p == termenv.ANSI256 {
				index = g
			}
			if got, want := p.Color(string(c)), p.Color(index); got != want {
				t.Errorf("%s in %s: %v, want %v", name, p.Name(), got, want)
			}
		}
	}
	for name, w := range map[string]struct {
		style lipgloss.Style
		index string
	}{"crumb": {crumbStyle, "208"}, "attn": {attnStyle, "226"}} {
		if fg := w.style.GetForeground(); fg != lipgloss.Color("#000000") {
			t.Errorf("%s text: %v", name, fg)
		}
		bg := string(w.style.GetBackground().(lipgloss.Color))
		for _, p := range []termenv.Profile{termenv.ANSI256, termenv.ANSI} {
			if !hexColour.MatchString(bg) || p.Color(bg) != p.Color(w.index) {
				t.Errorf("%s background in %s: %s", name, p.Name(), bg)
			}
		}
	}
}

// P4 (D220): each profile draws the same screen, with no more colours than it has.
func TestProfilesDrawTheSameScreen(t *testing.T) {
	h := newWith(t, fixture(), 120, 30)
	ascii := h.view()
	plain := strings.Replace(ascii, "│>", "│ ", 1) // ascii marks the selected row with a > (D221)
	for _, c := range []struct {
		p         termenv.Profile
		rgb, c256 bool
	}{{termenv.TrueColor, true, false}, {termenv.ANSI256, false, true}, {termenv.ANSI, false, false}} {
		restore := SetColorProfile(c.p)
		v := h.view()
		restore()
		if ansi.Strip(v) != plain {
			t.Errorf("%s changes the text:\n%s", c.p.Name(), v)
		}
		if !strings.Contains(v, "\x1b[") || strings.Contains(v, "8;2;") != c.rgb || strings.Contains(v, "8;5;") != c.c256 {
			t.Errorf("%s: wrong kind of colours: %q", c.p.Name(), v)
		}
	}
	if h.view() != ascii || strings.Contains(ascii, "\x1b[") {
		t.Error("SetColorProfile's restore, or ascii with colours")
	}
	// Skins from before D220 work as they did, in both forms.
	defer ApplySkin(Skin{"logo": "21", "key": "#123456"})()
	defer SetColorProfile(termenv.TrueColor)()
	if v := h.view(); !strings.Contains(v, "38;5;21m") || !strings.Contains(v, "38;2;18;52;86m") {
		t.Errorf("skin colours: %q", v)
	}
}

// P5 (D220)
func TestColorsInFooter(t *testing.T) {
	h := newOpts(t, fixture(), 120, 30, Options{Colors: "256"})
	h.has("Colors: 256")
	newOpts(t, fixture(), 120, 30, Options{}).lacks("Colors:")
}
