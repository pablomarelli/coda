package tui

import (
	"fmt"
	"sort"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/pablomarelli/coda/internal/rex"
	"github.com/pablomarelli/coda/internal/tracker"
	"github.com/pablomarelli/coda/internal/workspace"
)

type issueRowKind int

const (
	rowGroupHeader issueRowKind = iota
	rowIssue
	rowSubtask
)

type issueRow struct {
	kind      issueRowKind
	category  tracker.StatusCategory
	groupName string
	count     int
	issue     tracker.Issue
	subtask   tracker.Subtask
}

func (m *Model) projectList() []string {
	seen := map[string]struct{}{}
	var projects []string
	for _, iss := range m.issues {
		if iss.ProjectKey == "" {
			continue
		}
		if _, ok := seen[iss.ProjectKey]; !ok {
			seen[iss.ProjectKey] = struct{}{}
			projects = append(projects, iss.ProjectKey)
		}
	}
	sort.Strings(projects)
	return append([]string{"All"}, projects...)
}

func (m *Model) activeProjectFilter() string {
	projects := m.projectList()
	if m.projectIdx < 0 || m.projectIdx >= len(projects) {
		return "All"
	}
	return projects[m.projectIdx]
}

func (m *Model) buildIssueRows() ([]issueRow, int) {
	projFilter := m.activeProjectFilter()
	query := strings.ToLower(strings.TrimSpace(m.searchQuery))

	grouped := map[tracker.StatusCategory][]tracker.Issue{}
	total := 0
	for _, iss := range m.issues {
		if !m.showDone && iss.StatusCategory == tracker.StatusDone {
			continue
		}
		if projFilter != "All" && !strings.EqualFold(iss.ProjectKey, projFilter) {
			continue
		}
		if query != "" && !issueMatchesQuery(iss, query) {
			continue
		}
		grouped[iss.StatusCategory] = append(grouped[iss.StatusCategory], iss)
		total++
	}

	order := []struct {
		cat  tracker.StatusCategory
		name string
	}{
		{tracker.StatusInProgress, "In Progress"},
		{tracker.StatusInReview, "In Review"},
		{tracker.StatusTodo, "Todo"},
	}
	if m.showDone {
		order = append(order, struct {
			cat  tracker.StatusCategory
			name string
		}{tracker.StatusDone, "Done"})
	}

	var rows []issueRow
	for _, g := range order {
		items := grouped[g.cat]
		if len(items) == 0 {
			continue
		}
		rows = append(rows, issueRow{
			kind:      rowGroupHeader,
			category:  g.cat,
			groupName: g.name,
			count:     len(items),
		})
		for _, iss := range items {
			rows = append(rows, issueRow{
				kind:  rowIssue,
				issue: iss,
			})
			if m.expanded[iss.Key] && len(iss.Subtasks) > 0 {
				for _, st := range iss.Subtasks {
					rows = append(rows, issueRow{
						kind:    rowSubtask,
						issue:   iss,
						subtask: st,
					})
				}
			}
		}
	}
	return rows, total
}

func issueMatchesQuery(iss tracker.Issue, q string) bool {
	if strings.Contains(strings.ToLower(iss.Key), q) ||
		strings.Contains(strings.ToLower(iss.Title), q) ||
		strings.Contains(strings.ToLower(iss.Status), q) ||
		strings.Contains(strings.ToLower(iss.ProjectKey), q) ||
		strings.Contains(strings.ToLower(iss.ProjectName), q) ||
		strings.Contains(strings.ToLower(iss.ParentKey), q) {
		return true
	}
	for _, lbl := range iss.Labels {
		if strings.Contains(strings.ToLower(lbl), q) {
			return true
		}
	}
	return false
}

func (m *Model) selectableIssueRows(rows []issueRow) []int {
	var indices []int
	for i, r := range rows {
		if r.kind == rowIssue {
			indices = append(indices, i)
		}
	}
	return indices
}

func (m *Model) selectedIssue() (tracker.Issue, bool) {
	rows, _ := m.buildIssueRows()
	sel := m.selectableIssueRows(rows)
	if len(sel) == 0 {
		return tracker.Issue{}, false
	}
	idx := m.issueCursor
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sel) {
		idx = len(sel) - 1
	}
	return rows[sel[idx]].issue, true
}

func (m *Model) renderIssuesView(bodyHeight int) string {
	width := max(m.width, 60)
	projects := m.projectList()
	activeProj := m.activeProjectFilter()

	var pills []string
	for _, p := range projects {
		if p == activeProj {
			pills = append(pills, stylePillActive.Render(p))
		} else {
			pills = append(pills, stylePillInactive.Render(p))
		}
	}
	pillLine := " " + strings.Join(pills, "  ")
	rightHint := ""
	if m.showDone {
		rightHint = styleHint.Render("showing done · D") + " "
	} else {
		rightHint = styleHint.Render("D show done") + " "
	}
	header1 := joinHorizontalSpread(pillLine, rightHint, width)

	rows, total := m.buildIssueRows()
	selIndices := m.selectableIssueRows(rows)
	if m.issueCursor >= len(selIndices) && len(selIndices) > 0 {
		m.issueCursor = len(selIndices) - 1
	}
	if m.issueCursor < 0 {
		m.issueCursor = 0
	}

	hintParts := []string{
		fmt.Sprintf("%d issues", total),
		"←→ proj",
		"↵ launch",
		"R repo",
		"v view",
		"S split",
		"b bg",
		"n new",
		"t move",
		"c clean",
		"o open",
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

	if m.loadingIssues && len(m.issues) == 0 {
		lines = append(lines, "  "+styleHint.Render("Loading issues..."))
		return padVertical(lines, bodyHeight)
	}
	if len(rows) == 0 {
		msg := "No matching issues."
		if m.issuesErr != nil {
			msg = "Failed to load issues: " + m.issuesErr.Error()
		}
		lines = append(lines, "  "+styleHint.Render(truncate(msg, width-4)))
		return padVertical(lines, bodyHeight)
	}

	selectedRowIdx := -1
	if len(selIndices) > 0 {
		selectedRowIdx = selIndices[m.issueCursor]
	}

	keyColWidth := 7
	hasAnySubtasks := false
	for _, r := range rows {
		if r.kind == rowIssue {
			if l := len(r.issue.Key); l > keyColWidth {
				keyColWidth = l
			}
			if len(r.issue.Subtasks) > 0 {
				hasAnySubtasks = true
			}
		}
	}
	if keyColWidth > 12 {
		keyColWidth = 12
	}

	// Render every row into lines (adding a blank line between groups).
	type renderedLine struct {
		text   string
		rowIdx int
	}
	var all []renderedLine
	for i, r := range rows {
		switch r.kind {
		case rowGroupHeader:
			if i > 0 {
				all = append(all, renderedLine{text: "", rowIdx: -1})
			}
			all = append(all, renderedLine{
				text:   renderStatusGroupHeader(r.category, r.groupName, r.count),
				rowIdx: i,
			})
		case rowIssue:
			isSel := i == selectedRowIdx
			all = append(all, renderedLine{
				text:   m.renderIssueRow(r.issue, width, keyColWidth, hasAnySubtasks, isSel),
				rowIdx: i,
			})
		case rowSubtask:
			all = append(all, renderedLine{
				text:   renderSubtaskRow(r.subtask, width),
				rowIdx: i,
			})
		}
	}

	// Scroll window around selected rendered line.
	selLineIdx := 0
	for i, rl := range all {
		if rl.rowIdx == selectedRowIdx {
			selLineIdx = i
			break
		}
	}
	start := m.issueScroll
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
	// Keep the group header directly above the top visible item when possible.
	if start > 0 && selLineIdx == start && all[start-1].rowIdx >= 0 && rows[all[start-1].rowIdx].kind == rowGroupHeader {
		start--
	}
	m.issueScroll = start

	end := min(len(all), start+listHeight)
	for _, rl := range all[start:end] {
		lines = append(lines, rl.text)
	}
	return padVertical(lines, bodyHeight)
}

func renderStatusGroupHeader(cat tracker.StatusCategory, name string, count int) string {
	icon := statusIcon(cat)
	return fmt.Sprintf("  %s %s %s", icon, styleGroupHeader.Render(name), styleMuted.Render(fmt.Sprintf("%d", count)))
}

func statusIcon(cat tracker.StatusCategory) string {
	switch cat {
	case tracker.StatusInProgress:
		return styleStatusProgress.Render("◑")
	case tracker.StatusInReview:
		return styleStatusReview.Render("◎")
	case tracker.StatusDone:
		return styleStatusDone.Render("✓")
	default:
		return styleStatusTodo.Render("○")
	}
}

func (m *Model) renderIssueRow(iss tracker.Issue, width, keyColWidth int, showSubtaskCol, selected bool) string {
	cursor := " "
	if selected {
		cursor = styleTitleSel.Render(">")
	}

	prefix := fmt.Sprintf(" %s  ", cursor)
	if showSubtaskCol {
		arrow := " "
		if len(iss.Subtasks) > 0 {
			if m.expanded[iss.Key] {
				arrow = styleSubtleOrSel(selected, "▾")
			} else {
				arrow = styleSubtleOrSel(selected, "▸")
			}
		}
		prefix = fmt.Sprintf(" %s %s ", cursor, arrow)
	}

	projColWidth := 6
	metaColWidth := 11
	agentColWidth := 10
	dateColWidth := 6

	if width < 96 {
		projColWidth = 5
		metaColWidth = 9
		agentColWidth = 9
	}
	if width < 76 {
		projColWidth = 0
		dateColWidth = 0
	}

	// Build right-hand fixed columns.
	var rightCols []string
	if projColWidth > 0 {
		projText := truncate(iss.ProjectKey, projColWidth)
		rightCols = append(rightCols, padRight(styleProject.Render(projText), projColWidth))
	}

	metaStr := formatIssueMeta(iss, m.prs[iss.Key])
	rightCols = append(rightCols, padRight(truncate(metaStr, metaColWidth), metaColWidth))

	agentStr := m.formatIssueAgentStatus(iss.Key)
	rightCols = append(rightCols, padRight(truncate(agentStr, agentColWidth), agentColWidth))

	if dateColWidth > 0 {
		dateStr := ""
		if !iss.UpdatedAt.IsZero() {
			dateStr = iss.UpdatedAt.Format("Jan 02")
		}
		rightCols = append(rightCols, padLeft(styleDate.Render(dateStr), dateColWidth))
	}

	rightBlock := strings.Join(rightCols, "  ")
	rightWidth := lipgloss.Width(rightBlock)

	keyRendered := padRight(truncate(iss.Key, keyColWidth), keyColWidth)
	if selected {
		keyRendered = styleKeySelected.Render(keyRendered)
	} else {
		keyRendered = styleKey.Render(keyRendered)
	}

	titleAvail := width - lipgloss.Width(prefix) - keyColWidth - 2 - rightWidth - 3
	if titleAvail < 12 {
		titleAvail = 12
	}
	titleText := truncate(iss.Title, titleAvail)
	if selected {
		titleText = styleTitleSel.Render(titleText)
	} else {
		titleText = styleTitle.Render(titleText)
	}

	left := prefix + keyRendered + "  " + titleText
	line := joinHorizontalSpread(left, rightBlock+" ", width)
	if selected {
		return styleRowSelected.Width(width).Render(line)
	}
	return line
}

func renderSubtaskRow(st tracker.Subtask, width int) string {
	icon := statusIcon(st.StatusCategory)
	left := fmt.Sprintf("      %s %s  %s", icon, styleKey.Render(padRight(st.Key, 10)), styleTitle.Render(truncate(st.Title, max(width-36, 16))))
	right := styleMuted.Render(truncate(st.Status, 14)) + " "
	return joinHorizontalSpread(left, right, width)
}

func formatIssueMeta(iss tracker.Issue, pr workspace.PR) string {
	var parts []string
	if len(iss.Subtasks) > 0 {
		done := 0
		for _, st := range iss.Subtasks {
			if st.StatusCategory == tracker.StatusDone {
				done++
			}
		}
		parts = append(parts, styleMuted.Render(fmt.Sprintf("%d/%d", done, len(iss.Subtasks))))
	}
	if pr.Number > 0 {
		switch strings.ToUpper(pr.State) {
		case "MERGED":
			parts = append(parts, stylePRMerged.Render(fmt.Sprintf("✓ #%d", pr.Number)))
		case "OPEN":
			if pr.ReviewDecision == "APPROVED" {
				parts = append(parts, styleAgentDone.Render(fmt.Sprintf("✓ #%d", pr.Number)))
			} else if pr.IsDraft {
				parts = append(parts, styleMuted.Render(fmt.Sprintf("draft #%d", pr.Number)))
			} else {
				parts = append(parts, stylePROpen.Render(fmt.Sprintf("PR #%d", pr.Number)))
			}
		}
	}
	return strings.Join(parts, " · ")
}

func (m *Model) paneForIssue(key string) (rex.Pane, bool) {
	var best rex.Pane
	found := false
	for _, p := range m.panes {
		if p.IsSelf || !strings.EqualFold(p.IssueKey, key) {
			continue
		}
		if !found || panePriority(p) > panePriority(best) {
			best = p
			found = true
		}
	}
	return best, found
}

func panePriority(p rex.Pane) int {
	score := 0
	if p.IsAgent() {
		score += 10
	}
	switch p.State {
	case rex.StateWorking:
		score += 4
	case rex.StateDone:
		score += 3
	case rex.StateIdle:
		score += 2
	default:
		score += 1
	}
	return score
}

func (m *Model) formatIssueAgentStatus(key string) string {
	if p, ok := m.paneForIssue(key); ok {
		return formatPaneState(p)
	}
	if _, ok := m.worktrees[key]; ok {
		return styleMuted.Render("· worktree")
	}
	return ""
}

func formatPaneState(p rex.Pane) string {
	switch p.State {
	case rex.StateWorking:
		return styleAgentWorking.Render("● working")
	case rex.StateDone:
		return styleAgentDone.Render("✓ done")
	case rex.StateIdle:
		return styleAgentIdle.Render("○ idle")
	default:
		return styleMuted.Render("○ open")
	}
}

func styleSubtleOrSel(selected bool, s string) string {
	if selected {
		return styleTitleSel.Render(s)
	}
	return styleMuted.Render(s)
}

func padVertical(lines []string, height int) string {
	for len(lines) < height {
		lines = append(lines, "")
	}
	if len(lines) > height {
		lines = lines[:height]
	}
	return strings.Join(lines, "\n")
}
