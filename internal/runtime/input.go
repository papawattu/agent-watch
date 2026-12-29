package runtime

import (
	"regexp"
	"strings"
)

var (
	// claudeGhost is text Claude Code shows in an empty input line, a suggestion: it is dim. The cursor
	// may stand on its first letter.
	claudeGhost = regexp.MustCompile(`(?:\x1b\[7m[^\x1b]\x1b\[(?:0|27)m)?\x1b\[2m[^\x1b\n]*`)
	sgr         = regexp.MustCompile(`\x1b\[[0-9;:]*m`)
)

// Input of Claude Code is the last "❯" that has a rule above it, down to the rule below it. Without
// the rules it is an earlier prompt, or the arrow of a dialog.
func (claudeCode) Input(screen string) (text string, seen bool) {
	text, _ = lastBox(claudeGhost.ReplaceAllString(screen, ""))
	if text, seen = strings.CutPrefix(text, "❯"); !seen {
		return "", false
	}
	return text, true
}

// Input of pi stands between two rules, with nothing before it.
func (pi) Input(screen string) (text string, seen bool) { return lastBox(screen) }

// Input of a shell: aw doesn't know its prompt.
func (shell) Input(string) (text string, seen bool) { return "", false }

// lastBox is what stands between the last two rules on a screen, without colours.
func lastBox(screen string) (text string, seen bool) {
	lines := strings.Split(sgr.ReplaceAllString(screen, ""), "\n")
	below := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if !strings.HasPrefix(strings.TrimSpace(lines[i]), "──") {
			continue
		}
		if below >= 0 {
			return strings.TrimSpace(strings.Join(lines[i+1:below], "\n")), true
		}
		below = i
	}
	return "", false
}
