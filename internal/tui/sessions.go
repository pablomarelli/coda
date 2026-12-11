package tui

import (
	"fmt"
	"sort"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/pablomarelli/coda/internal/rex"
	"github.com/pablomarelli/coda/internal/tracker"
)

type sessionGroupMode int

const (
	groupByStatus sessionGroupMode = iota
	groupByTracker
	groupBySession
)

func (g sessionGroupMode) Label() string {
	switch g {
	case groupByTracker:
		return "by tracker"
	case groupBySession:
		return "by session"
	default:
		return "by status"
	}
}

type sessionRowKind int

const (
	srowGroupHeader sessionRowKind = iota
	srowPane
)

type sessionRow struct {
	kind      sessionRowKind
	icon      string
	groupName string
	count     int
	pane      rex.Pane
}

func (m *Model) rexSessionList() []string {
	seen := map[string]struct{}{}
	var names []string
	for _, p := range m.panes {
		if p.IsSelf || p.SessionLabel == "" {
			continue
		}
		if _, ok := seen[p.SessionLabel]; !ok {
			seen[p.SessionLabel] = struct{}{}
			names = append(names, p.SessionLabel)
		}
	}
	sort.Strings(names)
	return append([]string{"All"}, names...)
}

func (m *Model) activeSessionFilter() string {
	names := m.rexSessionList()
	if m.sessionFilterIdx < 0 || m.sessionFilterIdx >= len(names) {
		return "All"
	}
	return names[m.sessionFilterIdx]
}

func (m *Model) buildSessionRows() ([]sessionRow, int) {
	sessFilter := m.activeSessionFilter()
	query := strings.ToLower(strings.TrimSpace(m.searchQuery))

	var filtered []rex.Pane
	for _, p := range m.panes {
		if p.IsSelf {
			continue
		}
		if m.agentsOnly && !p.IsAgent() {
			continue
		}
		if sessFilter != "All" && !strings.EqualFold(p.SessionLabel, sessFilter) {
			continue
		}
		if query != "" && !paneMatchesQuery(p, query) {
			continue
		}
		filtered = append(filtered, p)
	}

	issueByKey := m.issueMap()
	var rows []sessionRow

	switch m.sessionGroupBy {
	case groupByTracker:
		type bucket struct {
			name string
			icon string
			list []rex.Pane
		}
		buckets := []bucket{
			{name: "In Progress", icon: statusIcon(tracker.StatusInProgress)},
			{name: "In Review", icon: statusIcon(tracker.StatusInReview)},
			{name: "Todo", icon: statusIcon(tracker.StatusTodo)},
			{name: "Done", icon: statusIcon(tracker.StatusDone)},
			{name: "Unlinked", icon: styleMuted.Render("·")},
		}
		for _, p := range filtered {
			idx := 4
			if iss, ok := issueByKey[p.IssueKey]; ok {
				switch iss.StatusCategory {
				case tracker.StatusInProgress:
					idx = 0
				case tracker.StatusInReview:
					idx = 1
				case tracker.StatusTodo:
					idx = 2
				case tracker.StatusDone:
					idx = 3
				}
			}
			buckets[idx].list = append(buckets[idx].list, p)
		}
		for _, b := range buckets {
			if len(b.list) == 0 {
				continue
			}
			rows = append(rows, sessionRow{kind: srowGroupHeader, icon: b.icon, groupName: b.name, count: len(b.list)})
			for _, p := range b.list {
				rows = append(rows, sessionRow{kind: srowPane, pane: p})
			}
		}

	case groupBySession:
		bySess := map[string][]rex.Pane{}
		var keys []string
		for _, p := range filtered {
			lbl := p.SessionLabel
			if lbl == "" {
				lbl = "Misc"
			}
			if _, ok := bySess[lbl]; !ok {
				keys = append(keys, lbl)
			}
			bySess[lbl] = append(bySess[lbl], p)
		}
		sort.Strings(keys)
		for _, k := range keys {
			list := bySess[k]
			rows = append(rows, sessionRow{kind: srowGroupHeader, icon: styleMuted.Render("·"), groupName: k, count: len(list)})
			for _, p := range list {
				rows = append(rows, sessionRow{kind: srowPane, pane: p})
			}
		}

	default: // groupByStatus
		type bucket struct {
			name string
			icon string
			list []rex.Pane
		}
		buckets := []bucket{
			{name: "Working", icon: styleAgentWorking.Render("●")},
			{name: "Done", icon: styleAgentDone.Render("✓")},
			{name: "Idle", icon: styleAgentIdle.Render("○")},
			{name: "Other", icon: styleMuted.Render("·")},
		}
		for _, p := range filtered {
			switch {
			case p.State == rex.StateWorking:
				buckets[0].list = append(buckets[0].list, p)
			case p.State == rex.StateDone:
				buckets[1].list = append(buckets[1].list, p)
			case p.State == rex.StateIdle:
				buckets[2].list = append(buckets[2].list, p)
			default:
				buckets[3].list = append(buckets[3].list, p)
			}
		}
		for _, b := range buckets {
			if len(b.list) == 0 {
				continue
			}
			rows = append(rows, sessionRow{kind: srowGroupHeader, icon: b.icon, groupName: b.name, count: len(b.list)})
			for _, p := range b.list {
				rows = append(rows, sessionRow{kind: srowPane, pane: p})
			}
		}
	}

	return rows, len(filtered)
}

func paneMatchesQuery(p rex.Pane, q string) bool {
	return strings.Contains(strings.ToLower(p.DisplayName()), q) ||
		strings.Contains(strings.ToLower(p.SessionLabel), q) ||
		strings.Contains(strings.ToLower(p.WindowLabel), q) ||
		strings.Contains(strings.ToLower(p.IssueKey), q) ||
		strings.Contains(strings.ToLower(p.CWD), q) ||
		strings.Contains(strings.ToLower(p.App), q)
}

func (m *Model) selectableSessionRows(rows []sessionRow) []int {
	var indices []int
	for i, r := range rows {
		if r.kind == srowPane {
			indices = append(indices, i)
		}
	}
	return indices
}

func (m *Model) selectedPane() (rex.Pane, bool) {
	rows, _ := m.buildSessionRows()
	sel := m.selectableSessionRows(rows)
	if len(sel) == 0 {
		return rex.Pane{}, false
	}
	idx := m.sessionCursor
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sel) {
		idx = len(sel) - 1
	}
	return rows[sel[idx]].pane, true
}

func (m *Model) renderSessionsView(bodyHeight int) string {
	width := max(m.width, 60)
	sessions := m.rexSessionList()
	activeSess := m.activeSessionFilter()

	var pills []string
	for _, s := range sessions {
		if s == activeSess {
			pills = append(pills, stylePillActive.Render(s))
		} else {
			pills = append(pills, stylePillInactive.Render(s))
		}
	}
	pillLine := " " + strings.Join(pills, "  ")
	groupRight := styleHint.Render(m.sessionGroupBy.Label()+" · s") + " "
	header1 := joinHorizontalSpread(pillLine, groupRight, width)

	rows, total := m.buildSessionRows()
	selIndices := m.selectableSessionRows(rows)
	if m.sessionCursor >= len(selIndices) && len(selIndices) > 0 {
		m.sessionCursor = len(selIndices) - 1
	}
	if m.sessionCursor < 0 {
		m.sessionCursor = 0
	}

	agentHint := "a agents only"
	if m.agentsOnly {
		agentHint = "a all panes"
	}
	hintParts := []string{
		fmt.Sprintf("%d panes", total),
		"←→ session",
		"s group",
		agentHint,
		"enter jump",
		"x close",
		"/ filter",
	}
	if m.searchQuery != "" {
		hintParts = append(hintParts, fmt.Sprintf("filter:%q", m.searchQuery))
	}
	header2 := " " + styleHint.Render(truncate(strings.Join(hintParts, " · "), width-2))

	listHeight := bodyHeight - 3
	if listHeight < 1 {
		listHeight = 1
	}

	var lines []string
	lines = append(lines, header1, header2, "")

	if m.loadingPanes && len(m.panes) == 0 {
		lines = append(lines, "  "+styleHint.Render("Loading Rex sessions..."))
		return padVertical(lines, bodyHeight)
	}
	if len(rows) == 0 {
		msg := "No matching Rex panes."
		if m.panesErr != nil {
			msg = "Failed to query Rex: " + m.panesErr.Error()
		}
		lines = append(lines, "  "+styleHint.Render(truncate(msg, width-4)))
		return padVertical(lines, bodyHeight)
	}

	selectedRowIdx := -1
	if len(selIndices) > 0 {
		selectedRowIdx = selIndices[m.sessionCursor]
	}

	issueByKey := m.issueMap()

	type renderedLine struct {
		text   string
		rowIdx int
	}
	var all []renderedLine
	for i, r := range rows {
		switch r.kind {
		case srowGroupHeader:
			if i > 0 {
				all = append(all, renderedLine{text: "", rowIdx: -1})
			}
			all = append(all, renderedLine{
				text:   fmt.Sprintf("  %s %s %s", r.icon, styleGroupHeader.Render(r.groupName), styleMuted.Render(fmt.Sprintf("%d", r.count))),
				rowIdx: i,
			})
		case srowPane:
			isSel := i == selectedRowIdx
			all = append(all, renderedLine{
				text:   renderPaneRow(r.pane, issueByKey[r.pane.IssueKey], width, isSel),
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
	start := m.sessionScroll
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
	if start > 0 && selLineIdx == start && all[start-1].rowIdx >= 0 && rows[all[start-1].rowIdx].kind == srowGroupHeader {
		start--
	}
	m.sessionScroll = start

	end := min(len(all), start+listHeight)
	for _, rl := range all[start:end] {
		lines = append(lines, rl.text)
	}
	return padVertical(lines, bodyHeight)
}

func renderPaneRow(p rex.Pane, linkedIssue tracker.Issue, width int, selected bool) string {
	cursor := " "
	if selected {
		cursor = styleTitleSel.Render(">")
	}

	sessColWidth := 18
	issueColWidth := 20
	stateColWidth := 9
	if width < 96 {
		sessColWidth = 14
		issueColWidth = 15
	}
	if width < 76 {
		issueColWidth = 0
	}

	var rightCols []string
	rightCols = append(rightCols, padRight(styleProject.Render(truncate(p.SessionLabel, sessColWidth)), sessColWidth))

	if issueColWidth > 0 {
		issueCol := ""
		if p.IssueKey != "" {
			if linkedIssue.Key != "" {
				issueCol = styleKey.Render(p.IssueKey) + "  " + styleMuted.Render(truncate(linkedIssue.Status, issueColWidth-len(p.IssueKey)-2))
			} else {
				issueCol = styleKey.Render(p.IssueKey)
			}
		}
		rightCols = append(rightCols, padRight(truncate(issueCol, issueColWidth), issueColWidth))
	}

	rightCols = append(rightCols, padRight(formatPaneState(p), stateColWidth))
	rightBlock := strings.Join(rightCols, "  ")
	rightWidth := lipgloss.Width(rightBlock)

	prefix := fmt.Sprintf(" %s  ", cursor)
	nameAvail := width - lipgloss.Width(prefix) - rightWidth - 3
	if nameAvail < 12 {
		nameAvail = 12
	}
	nameText := truncate(p.DisplayName(), nameAvail)
	if selected {
		nameText = styleTitleSel.Render(nameText)
	} else {
		nameText = styleTitle.Render(nameText)
	}

	line := joinHorizontalSpread(prefix+nameText, rightBlock+" ", width)
	if selected {
		return styleRowSelected.Width(width).Render(line)
	}
	return line
}
