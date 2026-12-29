package runtime

import (
	"errors"
	"regexp"
	"strings"
	"time"
)

// Warming is how the cache warmer keeps a harness's prompt cache from running out (D249). What the
// cache holds, and for how long, is in the harness's transcript: usage.LastTurn.
type Warming struct {
	Line string // the heartbeat, typed into the agent's pane
	// Draft looks for the input line on a screen captured with its colours. typed: something stands in
	// it that a heartbeat would mix with. seen: there is one; without, the screen shows something else,
	// such as a dialog, and nothing may be typed.
	Draft func(screen string) (typed, seen bool)
	// CompactsAt is the context in tokens from which the harness itself summarizes a conversation left
	// idle, on a cache of this lifetime; 0 = it doesn't. A heartbeat would keep that from happening.
	CompactsAt func(life time.Duration) int64
}

const heartbeatLine = "💓 Heartbeat from the aw watcher, only to keep your prompt cache warm. Reply with just: ok. Use no tools, and don't start or go on with any work."

func (claudeCode) Warming() (Warming, error) {
	return Warming{Line: heartbeatLine, Draft: claudeDraft, CompactsAt: func(life time.Duration) int64 {
		// "Idle compaction", on by default, on the one-hour lifetime only
		// (code.claude.com/docs/en/settings-reference#idlecompaction, read 2026-12-29).
		if life == time.Hour {
			return 200_000
		}
		return 0
	}}, nil
}

func (pi) Warming() (Warming, error) {
	// pi compacts by the size of the context only, never because time has passed
	// (docs/compaction.md of pi 1.12.0, read 2026-12-29).
	return Warming{Line: heartbeatLine, Draft: piDraft, CompactsAt: func(time.Duration) int64 { return 0 }}, nil
}

func (shell) Warming() (Warming, error) {
	return Warming{}, errors.New("runtime shell has no transcript that says what its cache holds")
}

var (
	// claudeGhost is text Claude Code shows in an empty input line, a suggestion: it is dim. The cursor
	// may stand on its first letter.
	claudeGhost = regexp.MustCompile(`(?:\x1b\[7m[^\x1b]\x1b\[(?:0|27)m)?\x1b\[2m[^\x1b\n]*`)
	// piRule is a rule above or below pi's input; with a count when lines of the text are scrolled away.
	piRule = regexp.MustCompile(`^(?:─{3,}|─{3,} [↑↓] (\d+) more[ ─.]*)$`)
	sgr    = regexp.MustCompile(`\x1b\[[0-9;:]*m`)
)

// claudeDraft is Claude Code's Draft. Its input is the last "❯" on the screen, down to the rule
// below it.
func claudeDraft(screen string) (typed, seen bool) {
	lines := strings.Split(screen, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		first, ok := strings.CutPrefix(plain(lines[i]), "❯")
		if !ok {
			continue
		}
		if strings.TrimSpace(first) != "" {
			return true, true
		}
		for _, l := range lines[i+1:] {
			l = strings.TrimSpace(plain(l))
			if strings.HasPrefix(l, "──") {
				break
			}
			if l != "" {
				return true, true
			}
		}
		return false, true
	}
	return false, false
}

// piDraft is pi's Draft. Its input stands between the last two rules on the screen, with a drawn
// cursor. A selector or a question takes its place there: that has text, or no cursor.
func piDraft(screen string) (typed, seen bool) {
	lines := strings.Split(screen, "\n")
	rules := 0
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(sgr.ReplaceAllString(lines[i], ""))
		if m := piRule.FindStringSubmatch(l); m != nil {
			rules++
			typed = typed || m[1] != ""
			if rules == 2 {
				return typed, typed || seen
			}
			continue
		}
		if rules == 1 {
			typed = typed || l != ""
			seen = seen || strings.Contains(lines[i], "\x1b[7m")
		}
	}
	return false, false
}

// plain is a line without its suggestion and colours.
func plain(l string) string {
	return sgr.ReplaceAllString(claudeGhost.ReplaceAllString(l, ""), "")
}
