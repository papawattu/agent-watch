package runtime

import (
	"regexp"
	"slices"
	"strings"
)

var (
	// claudeGhost is text Claude Code shows in an empty input line, a suggestion or, with a line queued,
	// a hint: it is dim. The cursor may stand on its first letter.
	claudeGhost = regexp.MustCompile(`(?:\x1b\[7m[^\x1b]\x1b\[(?:0|27)m)?\x1b\[2m(?:\x1b\[39m)?[^\x1b\n]*`)
	// piRule is a rule above or below pi's input.
	piRule  = regexp.MustCompile(`^─{3,}(?: ([↑↓] \d+ more)[ ─.]*)?$`)
	inverse = regexp.MustCompile(`\x1b\[(?:\d;)*7(?:;\d)*m`)
	sgr     = regexp.MustCompile(`\x1b\[[0-9;:]*m`)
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

// Input of pi stands between the last two rules, with a cursor that pi draws. Without the cursor
// something else took its place, such as a question. A rule counts the lines scrolled away behind it:
// that count is given with the text, so that a part is never taken for all of it.
func (pi) Input(screen string) (text string, seen bool) {
	var box []string
	rules := 0
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(sgr.ReplaceAllString(lines[i], ""))
		if m := piRule.FindStringSubmatch(l); m != nil {
			box = append(box, m[1])
			if rules++; rules == 2 {
				break
			}
		} else if rules == 1 {
			box = append(box, l)
			seen = seen || inverse.MatchString(lines[i])
		}
	}
	if rules < 2 || !seen {
		return "", false
	}
	slices.Reverse(box)
	return strings.TrimSpace(strings.Join(box, "\n")), true
}

// Input of a shell: aw doesn't know its prompt.
func (shell) Input(string) (text string, seen bool) { return "", false }

func (claudeCode) ShowsInput() bool { return true }
func (pi) ShowsInput() bool         { return true }
func (shell) ShowsInput() bool      { return false }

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
