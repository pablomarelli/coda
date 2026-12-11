package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var (
	colorBright  = lipgloss.Color("#eef1f7")
	colorText    = lipgloss.Color("#cbd2e0")
	colorSubtle  = lipgloss.Color("#7c8599")
	colorMuted   = lipgloss.Color("#525b70")
	colorDivider = lipgloss.Color("#2f3545")
	colorSelect  = lipgloss.Color("#252b3b")
	colorAmber   = lipgloss.Color("#f5b942")
	colorBlue    = lipgloss.Color("#6cb6ff")
	colorGreen   = lipgloss.Color("#7ee787")
	colorRed     = lipgloss.Color("#f87171")
	colorPurple  = lipgloss.Color("#c084fc")

	styleTabActive   = lipgloss.NewStyle().Foreground(colorBright).Bold(true)
	styleTabInactive = lipgloss.NewStyle().Foreground(colorSubtle)
	styleBrand       = lipgloss.NewStyle().Foreground(colorBright).Bold(true)

	stylePillActive   = lipgloss.NewStyle().Foreground(colorBright).Bold(true).Underline(true)
	stylePillInactive = lipgloss.NewStyle().Foreground(colorSubtle)

	styleHint    = lipgloss.NewStyle().Foreground(colorSubtle)
	styleMuted   = lipgloss.NewStyle().Foreground(colorMuted)
	styleDivider = lipgloss.NewStyle().Foreground(colorDivider)

	styleGroupHeader = lipgloss.NewStyle().Foreground(colorSubtle).Bold(true)
	styleKey         = lipgloss.NewStyle().Foreground(colorSubtle)
	styleKeySelected = lipgloss.NewStyle().Foreground(colorText).Bold(true)
	styleTitle       = lipgloss.NewStyle().Foreground(colorText)
	styleTitleSel    = lipgloss.NewStyle().Foreground(colorBright).Bold(true)
	styleProject     = lipgloss.NewStyle().Foreground(colorSubtle)
	styleDate        = lipgloss.NewStyle().Foreground(colorMuted)

	styleRowSelected = lipgloss.NewStyle().Background(colorSelect)

	styleStatusProgress = lipgloss.NewStyle().Foreground(colorAmber)
	styleStatusReview   = lipgloss.NewStyle().Foreground(colorBlue)
	styleStatusTodo     = lipgloss.NewStyle().Foreground(colorSubtle)
	styleStatusDone     = lipgloss.NewStyle().Foreground(colorGreen)

	styleAgentWorking = lipgloss.NewStyle().Foreground(colorBright).Bold(true)
	styleAgentDone    = lipgloss.NewStyle().Foreground(colorGreen)
	styleAgentIdle    = lipgloss.NewStyle().Foreground(colorSubtle)
	stylePRMerged     = lipgloss.NewStyle().Foreground(colorPurple)
	stylePROpen       = lipgloss.NewStyle().Foreground(colorBlue)

	styleFooterTitle = lipgloss.NewStyle().Foreground(colorBright).Bold(true)
	styleFooterMeta  = lipgloss.NewStyle().Foreground(colorSubtle)
	styleFooterOK    = lipgloss.NewStyle().Foreground(colorGreen)
	styleFooterErr   = lipgloss.NewStyle().Foreground(colorRed)
	styleFooterWarn  = lipgloss.NewStyle().Foreground(colorAmber)
)

func truncate(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	if ansi.StringWidth(s) <= maxWidth {
		return s
	}
	if maxWidth == 1 {
		return "…"
	}
	return ansi.Truncate(s, maxWidth, "…")
}

func padRight(s string, width int) string {
	w := ansi.StringWidth(s)
	if w >= width {
		return s
	}
	return s + strings.Repeat(" ", width-w)
}

func padLeft(s string, width int) string {
	w := ansi.StringWidth(s)
	if w >= width {
		return s
	}
	return strings.Repeat(" ", width-w) + s
}

func joinHorizontalSpread(left, right string, width int) string {
	lw := ansi.StringWidth(left)
	rw := ansi.StringWidth(right)
	gap := width - lw - rw
	if gap < 1 {
		avail := width - rw - 1
		if avail < 0 {
			return truncate(right, width)
		}
		return truncate(left, avail) + " " + right
	}
	return left + strings.Repeat(" ", gap) + right
}

func horizontalRule(width int) string {
	if width <= 0 {
		return ""
	}
	return styleDivider.Render(strings.Repeat("─", width))
}
