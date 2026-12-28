// Package noquery keeps a program that links bubbletea from asking the terminal for its background
// colour as it starts (D220). bubbletea's init does that through lipgloss, and waits 5s for the
// answer on a terminal that gives none, before main can prevent it.
//
// It works by running first. Go initializes the packages whose imports are ready in the order of
// their import paths, so this one, which needs only lipgloss, goes before
// github.com/charmbracelet/bubbletea. Keep it free of other imports, and of a path that sorts
// after "github.com". TestStartupAsksTerminalNothing (internal/ui) fails if it stops working.
package noquery

import "github.com/charmbracelet/lipgloss"

func init() {
	// The skin has no colour that depends on the background, so what is set here is never used.
	lipgloss.SetHasDarkBackground(true)
}
