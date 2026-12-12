package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"agent-watch/internal/task"
)

// The dark default skin (PLAN §7.4). Row styles are named so tests can check them (D20).
var (
	styles = map[string]lipgloss.Style{
		"idle":    lipgloss.NewStyle().Foreground(lipgloss.Color("51")),
		"busy":    lipgloss.NewStyle().Foreground(lipgloss.Color("46")),
		"waiting": lipgloss.NewStyle().Foreground(lipgloss.Color("226")),
		"error":   lipgloss.NewStyle().Foreground(lipgloss.Color("196")),
		"stopped": lipgloss.NewStyle().Foreground(lipgloss.Color("244")),
		"":        lipgloss.NewStyle().Foreground(lipgloss.Color("252")),
	}
	frameStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("39"))
	titleStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("51")).Bold(true)
	headerStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("255")).Bold(true)
	keyStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("33"))
	labelStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("208"))
	logoStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("208"))
	crumbStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("0")).Background(lipgloss.Color("208"))
	flashStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("51"))
	flashErr    = lipgloss.NewStyle().Foreground(lipgloss.Color("196")).Bold(true)
	dialogStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("226"))
	// attnStyle is for what waits on the human, such as a Loop plan to approve (D140).
	attnStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("0")).Background(lipgloss.Color("226")).Bold(true)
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
