package ui

import (
	"io"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	_ "agent-watch/internal/noquery" // before bubbletea's init: the terminal is asked nothing (D220)
)

// ColorProfile is the colours to draw with: what [ui] color_profile names, or for "auto" (or "")
// what the environment says the terminal can do (D220). NO_COLOR gives ascii, and a terminal that
// says nothing gets 16 colours.
func ColorProfile(setting string, getenv func(string) string) termenv.Profile {
	switch setting {
	case "truecolor":
		return termenv.TrueColor
	case "256":
		return termenv.ANSI256
	case "16":
		return termenv.ANSI
	case "ascii":
		return termenv.Ascii
	}
	o := termenv.NewOutput(io.Discard, termenv.WithEnvironment(environ(getenv)), termenv.WithTTY(true))
	p := o.EnvColorProfile()
	if t := getenv("TERM"); p == termenv.Ascii && !o.EnvNoColor() && t != "" && t != "dumb" {
		return termenv.ANSI
	}
	return p
}

// SetColorProfile makes the TUI draw with p and returns a function that puts the last one back.
func SetColorProfile(p termenv.Profile) func() {
	last := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(p)
	return func() { lipgloss.SetColorProfile(last) }
}

// hasColours says whether styles show at all: in ascii termenv drops them, bold and reverse too.
func hasColours() bool { return lipgloss.ColorProfile() != termenv.Ascii }

// environ is a getenv function as a termenv.Environ.
type environ func(string) string

func (e environ) Getenv(k string) string { return e(k) }
func (e environ) Environ() []string      { return nil }
