package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/pablomarelli/coda/internal/activity"
)

type activityRowKind int

const (
	arowDayHeader activityRowKind = iota
	arowEvent
)

type activityRow struct {
	kind    activityRowKind
	dayName string
	count   int
	event   activity.Event
}

func (m *Model) buildActivityRows() ([]activityRow, int) {
	query := strings.ToLower(strings.TrimSpace(m.searchQuery))
	var filtered []activity.Event
	for _, ev := range m.events {
		if query != "" && !eventMatchesQuery(ev, query) {
			continue
		}
		filtered = append(filtered, ev)
	}

	now := time.Now()
	var rows []activityRow
	var curDay string
	var dayIdx int

	for _, ev := range filtered {
		label := dayLabel(ev.Time, now)
		if label != curDay {
			curDay = label
			dayIdx = len(rows)
			rows = append(rows, activityRow{
				kind:    arowDayHeader,
				dayName: label,
				count:   0,
			})
		}
		rows[dayIdx].count++
		rows = append(rows, activityRow{
			kind:  arowEvent,
			event: ev,
		})
	}
	return rows, len(filtered)
}

func eventMatchesQuery(ev activity.Event, q string) bool {
	return strings.Contains(strings.ToLower(ev.Key), q) ||
		strings.Contains(strings.ToLower(ev.Title), q) ||
		strings.Contains(strings.ToLower(ev.Project), q) ||
		strings.Contains(strings.ToLower(ev.Action), q) ||
		strings.Contains(strings.ToLower(ev.Detail), q)
}

func dayLabel(t, now time.Time) string {
	ty, tm, td := t.In(now.Location()).Date()
	ny, nm, nd := now.Date()
	if ty == ny && tm == nm && td == nd {
		return "Today"
	}
	yy, ym, yd := now.AddDate(0, 0, -1).Date()
	if ty == yy && tm == ym && td == yd {
		return "Yesterday"
	}
	return t.In(now.Location()).Format("Mon Jan 02")
}

func (m *Model) selectableActivityRows(rows []activityRow) []int {
	var out []int
	for i, r := range rows {
		if r.kind == arowEvent {
			out = append(out, i)
		}
	}
	return out
}

func (m *Model) selectedActivity() (activity.Event, bool) {
	rows, _ := m.buildActivityRows()
	sel := m.selectableActivityRows(rows)
	if len(sel) == 0 {
		return activity.Event{}, false
	}
	idx := m.activityCursor
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sel) {
		idx = len(sel) - 1
	}
	return rows[sel[idx]].event, true
}

func (m *Model) openPRCount() int {
	n := 0
	seen := map[int]struct{}{}
	for _, pr := range m.prs {
		if strings.EqualFold(pr.State, "OPEN") {
			if _, ok := seen[pr.Number]; !ok {
				seen[pr.Number] = struct{}{}
				n++
			}
		}
	}
	return n
}

func (m *Model) renderActivityView(bodyHeight int) string {
	width := max(m.width, 60)
	stats := activity.TodayStats(m.events, time.Now())

	summaryLeft := " " +
		stylePillActive.Render("Today") + "  " +
		styleTitle.Render(fmt.Sprintf("%d launched", stats.Launched)) + styleMuted.Render(" · ") +
		styleAgentDone.Render(fmt.Sprintf("%d done", stats.Done)) + styleMuted.Render(" · ") +
		styleFooterMeta.Render(fmt.Sprintf("%d created", stats.Created))
	summaryRight := styleFooterMeta.Render(fmt.Sprintf("%d active · %d open PRs", m.workingCount(), m.openPRCount())) + " "
	header1 := joinHorizontalSpread(summaryLeft, summaryRight, width)

	rows, total := m.buildActivityRows()
	selIndices := m.selectableActivityRows(rows)
	if m.activityCursor >= len(selIndices) && len(selIndices) > 0 {
		m.activityCursor = len(selIndices) - 1
	}
	if m.activityCursor < 0 {
		m.activityCursor = 0
	}

	hintParts := []string{
		fmt.Sprintf("%d events", total),
		"enter focus/view",
		"/ filter",
		"r refresh",
	}
	if m.searchQuery != "" {
		hintParts = append(hintParts, fmt.Sprintf("filter:%q", m.searchQuery))
	}
	header2 := " " + styleHint.Render(truncate(strings.Join(hintParts, " · "), width-2))

	listHeight := bodyHeight - 3
	if listHeight < 1 {
		listHeight = 1
	}

	lines := []string{header1, header2, ""}
	if len(rows) == 0 {
		lines = append(lines, "  "+styleHint.Render("No activity recorded yet. Create, launch, move, or clean up a ticket to see it here."))
		return padVertical(lines, bodyHeight)
	}

	selectedRowIdx := -1
	if len(selIndices) > 0 {
		selectedRowIdx = selIndices[m.activityCursor]
	}

	type renderedLine struct {
		text   string
		rowIdx int
	}
	var all []renderedLine
	for i, r := range rows {
		switch r.kind {
		case arowDayHeader:
			if i > 0 {
				all = append(all, renderedLine{text: "", rowIdx: -1})
			}
			all = append(all, renderedLine{
				text:   fmt.Sprintf("  %s %s", styleGroupHeader.Render(r.dayName), styleMuted.Render(fmt.Sprintf("%d", r.count))),
				rowIdx: i,
			})
		case arowEvent:
			isSel := i == selectedRowIdx
			all = append(all, renderedLine{
				text:   renderActivityEventRow(r.event, width, isSel),
				rowIdx: i,
			})
		}
	}

	selLineIdx := 0
	for i, rl := range all {
		if rl.rowIdx == selectedRowIdx {
			selLineIdx = i
			break
		}
	}
	start := m.activityScroll
	if selLineIdx < start {
		start = selLineIdx
	}
	if selLineIdx >= start+listHeight {
		start = selLineIdx - listHeight + 1
	}
	if start < 0 {
		start = 0
	}
	if maxStart := len(all) - listHeight; maxStart >= 0 && start > maxStart {
		start = maxStart
	}
	if start > 0 && selLineIdx == start && all[start-1].rowIdx >= 0 && rows[all[start-1].rowIdx].kind == arowDayHeader {
		start--
	}
	m.activityScroll = start

	end := min(len(all), start+listHeight)
	for _, rl := range all[start:end] {
		lines = append(lines, rl.text)
	}
	return padVertical(lines, bodyHeight)
}

func renderActivityEventRow(ev activity.Event, width int, selected bool) string {
	cursor := " "
	if selected {
		cursor = styleTitleSel.Render(">")
	}
	ts := styleDate.Render(ev.Time.Local().Format("15:04"))
	badge := formatActionBadge(ev.Action)
	keyStr := padRight(truncate(ev.Key, 10), 10)
	if selected {
		keyStr = styleKeySelected.Render(keyStr)
	} else {
		keyStr = styleKey.Render(keyStr)
	}

	right := ""
	if ev.Detail != "" {
		right = styleFooterMeta.Render(truncate(ev.Detail, max(width/3, 18))) + " "
	}
	leftPrefix := fmt.Sprintf(" %s  %s  %s  %s  ", cursor, ts, badge, keyStr)
	titleAvail := width - lipgloss.Width(leftPrefix) - lipgloss.Width(right) - 2
	if titleAvail < 12 {
		titleAvail = 12
	}
	title := truncate(ev.Title, titleAvail)
	if selected {
		title = styleTitleSel.Render(title)
	} else {
		title = styleTitle.Render(title)
	}
	line := joinHorizontalSpread(leftPrefix+title, right, width)
	if selected {
		return styleRowSelected.Width(width).Render(line)
	}
	return line
}

func formatActionBadge(action string) string {
	switch action {
	case activity.ActionLaunched:
		return padRight(styleStatusProgress.Render("▶ launched"), 10)
	case activity.ActionCreated:
		return padRight(stylePROpen.Render("+ created"), 10)
	case activity.ActionTransitioned:
		return padRight(styleStatusReview.Render("→ moved"), 10)
	case activity.ActionCleanedUp:
		return padRight(styleAgentDone.Render("✓ cleaned"), 10)
	case activity.ActionEdited:
		return padRight(styleFooterMeta.Render("✎ edited"), 10)
	case activity.ActionDeleted:
		return padRight(styleFooterErr.Render("✕ deleted"), 10)
	default:
		return padRight(styleMuted.Render(action), 10)
	}
}
