package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"agent-watch/internal/task"
)

// The dark default skin (PLAN §7.4). Row styles are named so tests can check them (D20). Each colour
// is one of the 256-colour palette's, so terminals with fewer colours get what they always had, but
// for the greys on 256 colours: termenv never picks the palette's grey ramp, so they are a step lighter (D220).
var (
	styles = map[string]lipgloss.Style{
		"idle":    lipgloss.NewStyle().Foreground(lipgloss.Color("#00ffff")),
		"busy":    lipgloss.NewStyle().Foreground(lipgloss.Color("#00ff00")),
		"waiting": lipgloss.NewStyle().Foreground(lipgloss.Color("#ffff00")),
		"error":   lipgloss.NewStyle().Foreground(lipgloss.Color("#ff0000")),
		"stopped": lipgloss.NewStyle().Foreground(lipgloss.Color("#808080")),
		"":        lipgloss.NewStyle().Foreground(lipgloss.Color("#d0d0d0")),
	}
	frameStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#00afff"))
	titleStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#00ffff")).Bold(true)
	headerStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#eeeeee")).Bold(true)
	keyStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("#0087ff"))
	labelStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#ff8700"))
	logoStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("#ff8700"))
	crumbStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#000000")).Background(lipgloss.Color("#ff8700"))
	flashStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("#00ffff"))
	flashErr    = lipgloss.NewStyle().Foreground(lipgloss.Color("#ff0000")).Bold(true)
	dialogStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#ffff00"))
	// attnStyle is for what waits on the human, such as a Loop plan to approve (D140).
	attnStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#000000")).Background(lipgloss.Color("#ffff00")).Bold(true)
)

// agentStyle names the style of an agent row (V2): the session state wins over the hook status.
func agentStyle(r AgentRow) (style string, bold bool) {
	bold = r.Unread > 0
	switch r.State {
	case "exited", "orphan":
		return "error", bold
	case "stopped":
		return "stopped", bold
	}
	switch r.Status {
	case "busy", "waiting", "error":
		return r.Status, bold
	}
	return "idle", bold
}

// taskStyle names the style of a task row (V2).
func taskStyle(state string) string {
	switch state {
	case task.ChangesRequested, task.QAFailed, task.Blocked:
		return "error"
	case task.InReview, task.InQA:
		return "waiting"
	case task.Accepted, task.Rejected, task.Closed:
		return "stopped"
	case task.InProgress:
		return "busy"
	}
	return "idle"
}

// mailBold says whether a mail row is drawn bold (unread).
func mailBold(r MailRow) bool { return !r.Seen }

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func age(now, t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := now.Sub(t)
	switch {
	case d < 0:
		return "0s"
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// fit pads or truncates s (which may hold ANSI codes) to exactly w cells.
func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if ansi.StringWidth(s) > w {
		s = ansi.Truncate(s, w, "…")
		if strings.Contains(s, "\x1b") {
			s += "\x1b[0m"
		}
	}
	return s + strings.Repeat(" ", w-ansi.StringWidth(s))
}

// clip truncates s to at most w cells without padding.
func clip(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if ansi.StringWidth(s) > w {
		s = ansi.Truncate(s, w, "…")
		if strings.Contains(s, "\x1b") {
			s += "\x1b[0m"
		}
	}
	return s
}
